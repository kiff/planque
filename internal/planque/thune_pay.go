package planque

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/cardfill"
	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/payjob"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// A purchase's payment runs in planque-pay, one task per payment (the threat
// model's T3): planque mints an assignment, starts one task
// whose overrides carry the assignment's id alone, and the task fetches the
// rest with its own IAM identity. The assignment answers once, to the first
// task that claims it, within assignmentLife of being made; the task's result
// comes back once, with the report token minted beside it, for that case only.
// What the task pays against is KIFF's lease, carried as KIFF returned it,
// never planque's own copy of the case.

// assignmentLife is how long an assignment waits to be claimed.
const assignmentLife = 2 * time.Minute

// assignmentKept is how long an assignment's record stays after it ends,
// for the pull that reads its result.
const assignmentKept = 24 * time.Hour

func skAssignment(id string) string { return "PAYASSIGN#" + id }

// assignmentRecord is the assignment as kept: who claimed it and when, the
// report token's hash, and the result once reported.
type assignmentRecord struct {
	payjob.Assignment
	// Grant is the browser grant whose pay minted it: the only relay that
	// may read its outcome (planque/purchase_result).
	Grant     string            `json:"grant"`
	Made      time.Time         `json:"made"`
	ClaimedBy string            `json:"claimed_by,omitempty"`
	ClaimedAt time.Time         `json:"claimed_at,omitempty"`
	TokenHash string            `json:"token_hash,omitempty"`
	Result    *payjob.PayResult `json:"result,omitempty"`
	// Closed: the pull found it unclaimed past assignmentLife and closed it,
	// in a write conditional on what it read, before answering not_started:
	// a claim that read it earlier then fails its own write.
	Closed bool `json:"closed,omitempty"`
}

// Errors an assignment answers with. ErrAssignmentGone is the 410: unknown,
// expired, already claimed by another task, or already reported.
var (
	ErrAssignmentGone = errors.New("the payment assignment is gone: unknown, expired, claimed or reported")
	ErrReportToken    = errors.New("the report token isn't this assignment's")
	ErrPayOutcome     = errors.New("the outcome is ordered, not_ordered, issuer_check or unknown")
)

// mintAssignment keeps a new assignment for a and returns its id: the only
// value run-task's overrides carry.
func (s *Server) mintAssignment(ctx context.Context, grant string, a payjob.Assignment) (string, error) {
	id, err := randomHex(16)
	if err != nil {
		return "", err
	}
	a.ID = id
	now := s.now().UTC()
	rec := assignmentRecord{Assignment: a, Grant: grant, Made: now}
	it := store.Item{PK: pkIssuing, SK: skAssignment(id), Ver: 1, TTL: now.Add(assignmentKept).Unix()}
	if err := putDoc(ctx, s.KV, it, rec, store.Cond{NotExists: true}); err != nil {
		return "", err
	}
	return id, nil
}

// claimAssignment gives the assignment to task, the first task that asks,
// within assignmentLife of its making, and the report token made now:
// returned this once, to that task alone, and kept only as its hash.
func (s *Server) claimAssignment(ctx context.Context, id, task string) (payjob.Assignment, string, error) {
	if id == "" || task == "" {
		return payjob.Assignment{}, "", ErrAssignmentGone
	}
	var rec assignmentRecord
	it, err := getDoc(ctx, s.KV, pkIssuing, skAssignment(id), &rec)
	if errors.Is(err, errNotFound) {
		return payjob.Assignment{}, "", ErrAssignmentGone
	} else if err != nil {
		return payjob.Assignment{}, "", err
	}
	now := s.now().UTC()
	if rec.ClaimedBy != "" || rec.Result != nil || rec.Closed || now.After(rec.Made.Add(assignmentLife)) {
		return payjob.Assignment{}, "", ErrAssignmentGone
	}
	// Paused by KIFF's switch: the assignment isn't claimed, so no task runs
	// the shop's pages; unclaimed past its life, it ends not_started.
	if s.hostedPaused(ctx, rec.Lease.Tenant) {
		return payjob.Assignment{}, "", errHostedPaused
	}
	if s.claimRead != nil {
		s.claimRead()
	}
	token, err := randomHex(32)
	if err != nil {
		return payjob.Assignment{}, "", err
	}
	rec.ClaimedBy, rec.ClaimedAt, rec.TokenHash = task, now, hashOf(token)
	ver := it.Ver
	it.Ver = ver + 1
	if err := putDoc(ctx, s.KV, it, rec, store.Cond{Ver: &ver}); err != nil {
		if errors.Is(err, store.ErrCondition) {
			return payjob.Assignment{}, "", ErrAssignmentGone
		}
		return payjob.Assignment{}, "", err
	}
	return rec.Assignment, token, nil
}

// reportPay keeps the task's result, once, from the task that claimed the
// assignment, with its report token.
func (s *Server) reportPay(ctx context.Context, id, task, token string, r payjob.PayResult) error {
	switch r.Outcome {
	case "ordered", "not_ordered", "issuer_check", "unknown":
	default:
		return ErrPayOutcome
	}
	var rec assignmentRecord
	it, err := getDoc(ctx, s.KV, pkIssuing, skAssignment(id), &rec)
	if errors.Is(err, errNotFound) {
		return ErrAssignmentGone
	} else if err != nil {
		return err
	}
	if rec.ClaimedBy == "" || rec.ClaimedBy != task || rec.Result != nil {
		return ErrAssignmentGone
	}
	if subtle.ConstantTimeCompare([]byte(hashOf(token)), []byte(rec.TokenHash)) != 1 {
		return ErrReportToken
	}
	// Why it didn't order, only as a step's name on the list and only on
	// not_ordered: anything else is dropped and logged without its value, so
	// a report never carries page or error text toward KIFF and the taf.
	if r.Ended != "" && (r.Outcome != "not_ordered" || !payjob.Ended[r.Ended]) {
		s.log().WarnContext(ctx, "pay: a report's ended isn't a step on the list, dropped", slog.String("outcome", r.Outcome), slog.String("ended", ":x"))
		r.Ended = ""
	}
	rec.Result = &r
	ver := it.Ver
	it.Ver = ver + 1
	if err := putDoc(ctx, s.KV, it, rec, store.Cond{Ver: &ver}); err != nil {
		if errors.Is(err, store.ErrCondition) {
			return ErrAssignmentGone
		}
		return err
	}
	// Known to have clicked nothing: the case's single-use card is canceled
	// at once (3 Dec, a test purchase: a pay ended not_ordered when its
	// checkout differed, and its card stayed active until the sweep found it
	// past its window), so no later call of the case starts a pay on it
	// (caseCardRefusal), and the checkout's mark is cleared, so it can be read
	// again and paid under a case approved again. A card that couldn't be
	// canceled is logged, and the window's sweep cancels it. Ordered is a
	// known end too: the pay's mark says so, and only then its checkout can be
	// read and paid again, by a pay read and asked for since. After
	// issuer_check or unknown the order or the card's hold may exist, and the
	// marks stay.
	switch r.Outcome {
	case "not_ordered":
		l := rec.Lease
		s.endCaseCard(ctx, l.Tenant, l.Case, l.Version, cardEndedNotOrdered)
		s.unarm(ctx, rec)
	case "ordered":
		if s.markBought(ctx, rec.Lease.Tenant, rec.Grant, leaseKey(rec.Lease)) {
			s.unarmCheckout(ctx, rec)
		}
	}
	return nil
}

// unmark ends the mark of a's pay on its checkout (payMark): its outcome is
// known. One that can't be cleared is logged, and stops a late yes there.
func (s *Server) unmark(ctx context.Context, a assignmentRecord) {
	if _, _, err := s.KV.Delete(ctx, tenantPK(a.Lease.Tenant), skPayMark(a.Grant, leaseKey(a.Lease))); err != nil {
		s.log().WarnContext(ctx, "pay: the pay's own mark wasn't cleared", slog.String("grant", a.Grant), logerr.Err(err))
	}
}

// leaseKey names a case's pay on the checkout it arms: the case, its version
// and the lease's holder (the invocation that pays it).
func leaseKey(l payjob.Lease) string {
	return l.Case + "/" + strconv.Itoa(l.Version) + "/" + l.Holder
}

// unarm clears the unknown mark a case's pay put on its checkout once that
// pay is known to have clicked nothing (not_ordered, or never started), so a
// failed pay doesn't leave the cart unbuyable. Only the arm this case set, on
// the record as it was armed: a read since, another case's arm, or a direct
// pay's (no ArmedFor, which no leaseKey equals) is left as it is. An unknown or issuer_check
// outcome never comes here, since the order may exist; an ordered one clears the checkout alone (markBought).
func (s *Server) unarm(ctx context.Context, a assignmentRecord) {
	s.unmark(ctx, a)
	s.unarmCheckout(ctx, a)
}

// unarmCheckout clears a's arm on its checkout (unarm).
func (s *Server) unarmCheckout(ctx context.Context, a assignmentRecord) {
	var rec checkoutRecord
	it, err := getDoc(ctx, s.KV, tenantPK(a.Lease.Tenant), skCheckout(a.Grant, a.Checkout), &rec)
	if err != nil {
		if !errors.Is(err, errNotFound) {
			s.log().WarnContext(ctx, "pay: the checkout's unknown mark wasn't read to clear", slog.String("grant", a.Grant), logerr.Err(err))
		}
		return
	}
	if rec.UnknownAt.IsZero() || rec.ArmedFor != leaseKey(a.Lease) {
		return
	}
	rec.UnknownAt, rec.ArmedFor = time.Time{}, ""
	ver := it.Ver
	it.Ver = ver + 1
	if err := putDoc(ctx, s.KV, it, rec, store.Cond{Ver: &ver}); err != nil && !errors.Is(err, store.ErrCondition) {
		s.log().WarnContext(ctx, "pay: the checkout's unknown mark wasn't cleared", slog.String("grant", a.Grant), logerr.Err(err))
	}
}

// payResultOf is the case's result as the pull reads it: the outcome the
// task reported, or unknown when none came (still running, or lost).
func (s *Server) payResultOf(ctx context.Context, id string) (payjob.PayResult, error) {
	var rec assignmentRecord
	if _, err := getDoc(ctx, s.KV, pkIssuing, skAssignment(id), &rec); errors.Is(err, errNotFound) {
		return payjob.PayResult{}, ErrAssignmentGone
	} else if err != nil {
		return payjob.PayResult{}, err
	}
	if rec.Result == nil {
		return payjob.PayResult{Outcome: "unknown"}, nil
	}
	return *rec.Result, nil
}

// caseCardRefusal says why pa's card isn't the single-use card planque made
// for its lease's case version, or "": the record issue_card kept, by
// tenant, case and version, naming exactly this card, for this account and
// case, not past its case's window, and not canceled by planque. A card
// planque didn't make, made for another case or version, or ended, is
// refused, and nothing is armed or started.
func (s *Server) caseCardRefusal(ctx context.Context, pa *purchaseArg) (issuedCard, string) {
	var card issuedCard
	_, err := getDoc(ctx, s.KV, pkIssuing, skCaseCard(pa.Lease.Tenant, pa.Lease.Case, pa.Lease.Version), &card)
	switch {
	case errors.Is(err, errNotFound):
		return card, "planque made no card for this case: nothing was paid"
	case err != nil:
		return card, cardUnread
	case subtle.ConstantTimeCompare([]byte(card.Card), []byte(pa.CardID)) != 1 || card.Tenant != pa.Lease.Tenant || card.Case != pa.Lease.Case || card.Version != pa.Lease.Version:
		return card, "the purchase's card isn't the one planque made for this case: nothing was paid"
	// A record with no window never passes: issuing always writes the case's
	// own (issuing.Case.Check refuses a case without one), so none means the
	// record isn't one planque wrote as it should, and it fails closed.
	case card.Ends.IsZero():
		return card, "the case's card has no window: nothing was paid"
	case s.now().After(card.Ends):
		return card, "the case's card is past its window: nothing was paid"
	// Canceled by planque (a pay that clicked nothing, one never started, a
	// refusal for good, or its window): no pay is started on it, so the
	// checkout isn't armed for a pay that can't be paid.
	case !card.EndedAt.IsZero():
		return card, "the case's card was canceled: nothing was paid. A new pay needs the case approved again"
	}
	return card, ""
}

// cardUnread is caseCardRefusal's answer when the card's record couldn't be
// read: a retry may get past it, so it isn't a refusal for good.
const cardUnread = "planque couldn't read the case's card: nothing was paid"

// markCardPaying writes on both of the case card's records that a pay of it
// was handed toward planque-pay (issuedCard.PayingAt), once; false when it
// couldn't be written.
func (s *Server) markCardPaying(ctx context.Context, card issuedCard) bool {
	if !card.PayingAt.IsZero() {
		return true
	}
	card.PayingAt = s.now().UTC()
	ttl := card.Ends.Add(cardKept).Unix()
	for _, sk := range []string{skCaseCard(card.Tenant, card.Case, card.Version), skIssuedCard(card.Card)} {
		if err := putDoc(ctx, s.KV, store.Item{PK: pkIssuing, SK: sk, TTL: ttl}, card, store.Cond{}); err != nil {
			return false
		}
	}
	return true
}

// cancelCaseCard cancels the single-use card planque made for lease's case
// version, if it made one; false when one exists and couldn't be canceled.
func (s *Server) cancelCaseCard(ctx context.Context, l payjob.Lease) bool {
	return s.endCaseCard(ctx, l.Tenant, l.Case, l.Version, cardEndedNotStarted)
}

// Why planque canceled a case's card, as its records keep it (issuedCard.Ended).
const (
	cardEndedNotStarted = "pay_not_started" // its assignment was never claimed in time
	cardEndedRefused    = "pay_refused"     // its case's pay was refused for good before planque-pay started
	cardEndedNotOrdered = "pay_not_ordered" // its case's pay task reported it clicked nothing (reportPay)
	cardEndedWindow     = "window_passed"   // its case's window passed (sweepCards)
	// its account was deleted from KIFF's dashboard, and the halt canceled it (kiff_deletion.go)
	cardEndedAccountDeleted = "account_deleted"
)

// endCaseCard cancels the single-use card planque made for a case version,
// if it made one, and keeps on its records when and why: true when there is
// none, or it's canceled now or was before; false when it couldn't be.
func (s *Server) endCaseCard(ctx context.Context, tenant, caseID string, version int, why string) bool {
	var card issuedCard
	if _, err := getDoc(ctx, s.KV, pkIssuing, skCaseCard(tenant, caseID, version), &card); errors.Is(err, errNotFound) {
		return true
	} else if err != nil {
		return false
	}
	if !card.EndedAt.IsZero() {
		return true
	}
	// A pay of this card is under way (or was handed over): a later call's
	// refusal never ends it. Its own end is the task's report, the not-started
	// check, or the window.
	if why == cardEndedRefused && !card.PayingAt.IsZero() {
		return true
	}
	if s.Issuing == nil {
		return false
	}
	if err := s.cardsOn(card.Account).Cancel(ctx, card.Card); err != nil {
		s.log().WarnContext(ctx, "pay: the case's card couldn't be canceled", slog.String("case", caseID))
		return false
	}
	s.keepCardEnded(ctx, card, why)
	return true
}

// endPayingCard ends the card a case's pay was armed with, whose outcome isn't
// known. No such pay starts without its card's record (markCardPaying), so one
// that isn't there says nothing of the card, which could still be charged.
func (s *Server) endPayingCard(ctx context.Context, tenant, caseID string, version int) bool {
	var card issuedCard
	if _, err := getDoc(ctx, s.KV, pkIssuing, skCaseCard(tenant, caseID, version), &card); err != nil {
		s.log().WarnContext(ctx, "pay: an armed case's card has no record that could be read", slog.String("case", caseID), logerr.Err(err))
		return false
	}
	return s.endCaseCard(ctx, tenant, caseID, version, cardEndedNotOrdered)
}

// keepCardEnded writes on both of a canceled card's records when and why it
// was canceled. A write that fails is logged: the card is canceled at Stripe
// all the same, and the sweep finds no active card to cancel again.
func (s *Server) keepCardEnded(ctx context.Context, card issuedCard, why string) {
	card.EndedAt, card.Ended = s.now().UTC(), why
	ttl := card.Ends.Add(cardKept).Unix()
	for _, sk := range []string{skIssuedCard(card.Card), skCaseCard(card.Tenant, card.Case, card.Version)} {
		if err := putDoc(ctx, s.KV, store.Item{PK: pkIssuing, SK: sk, TTL: ttl}, card, store.Cond{}); err != nil {
			s.log().WarnContext(ctx, "issuing: a canceled card's record wasn't updated", slog.String("card", card.Card), slog.String("why", why), logerr.Err(err))
		}
	}
	s.log().InfoContext(ctx, "issuing: case card canceled", slog.String("card", card.Card), slog.String("case", card.Case), slog.Int("version", card.Version), slog.String("why", why))
}

// casePay is a case's pay: its describe (payDescribed), then purchasePay.
// Refused for good before planque-pay started (the checkout changed or was
// never described, no approval, planque-pay off, a call that isn't the
// case's, a card past its window), the case's single-use card is canceled at
// once and its records say so (30 Nov, a test purchase: an approved case's
// pay was refused, and its unused card stayed active past its window until
// canceled by hand). A refusal a retry of the same call can get past (the
// browser busy or down, a record unread, the permit expired) keeps it: KIFF's
// lease holder may send it again within the case's window, and the sweep
// ends it after.
func (s *Server) casePay(ctx context.Context, g *Grant, p permit.Permit, a browserArgs, rec checkoutRecord, ver int64) (string, any) {
	op, out := s.purchasePayDescribed(ctx, g, p, a, rec, ver)
	if op == OpNotSent && finalCaseRefusal(out) && a.Purchase.Lease.Tenant == g.Tenant {
		l := a.Purchase.Lease
		if s.endCaseCard(ctx, l.Tenant, l.Case, l.Version, cardEndedRefused) {
			s.noteRefused(ctx, l, refusalCode(out))
		}
	}
	return op, out
}

// purchasePayDescribed is purchasePay behind the case's describe.
func (s *Server) purchasePayDescribed(ctx context.Context, g *Grant, p permit.Permit, a browserArgs, rec checkoutRecord, ver int64) (string, any) {
	if !s.payDescribed(rec, p, a) && rec.UnknownAt.IsZero() {
		return OpNotSent, browserRefusal(browser.CodeCheckoutChanged, "this pay wasn't described on the checkout as it was last read (read again since?): nothing was paid", false)
	}
	return s.purchasePay(ctx, g, p, a, rec, ver)
}

// finalCaseRefusal says a case pay's answer is a refusal no retry of the same
// call gets past. Anything else, an answer with no code included, isn't.
func finalCaseRefusal(out any) bool {
	switch refusalCode(out) {
	case browser.CodeCheckoutChanged, browser.CodePayNotApproved, CodePayOff, CodeBadArguments:
		return true
	}
	return false
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// PayRunner starts the one planque-pay task for an assignment. Nil, no
// payment runs.
type PayRunner interface {
	Run(ctx context.Context, assignment string) error
}

// ECSRunner starts planque-pay's task in ECS (RunTask): Fargate, on private
// subnets, in the pay task's own security group, no public address, and one
// override only, the assignment's id (PAY_ASSIGNMENT). ECS's API and
// CloudTrail see the request, so nothing else of the payment is in it: no
// case, no card id, no token.
type ECSRunner struct {
	API            JSONAPI
	Cluster        string
	TaskDefinition string
	Container      string
	Subnets        []string
	SecurityGroups []string
}

// JSONAPI is an AWS JSON API (awsapi.Client).
type JSONAPI interface {
	Do(ctx context.Context, action string, in, out any) error
}

// runTaskRequest is RunTask's request, as the runner sends it.
type runTaskRequest struct {
	Cluster              string `json:"cluster"`
	TaskDefinition       string `json:"taskDefinition"`
	LaunchType           string `json:"launchType"`
	Count                int    `json:"count"`
	StartedBy            string `json:"startedBy"`
	NetworkConfiguration struct {
		AwsvpcConfiguration struct {
			Subnets        []string `json:"subnets"`
			SecurityGroups []string `json:"securityGroups"`
			AssignPublicIP string   `json:"assignPublicIp"`
		} `json:"awsvpcConfiguration"`
	} `json:"networkConfiguration"`
	Overrides struct {
		ContainerOverrides []containerOverride `json:"containerOverrides"`
	} `json:"overrides"`
}

type containerOverride struct {
	Name        string    `json:"name"`
	Environment []envPair `json:"environment"`
}

type envPair struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Run starts the task for assignment; an answer that started none is an error.
func (r *ECSRunner) Run(ctx context.Context, assignment string) error {
	if r == nil || r.API == nil || assignment == "" {
		return errors.New("planque-pay isn't configured")
	}
	var req runTaskRequest
	req.Cluster, req.TaskDefinition, req.LaunchType, req.Count, req.StartedBy = r.Cluster, r.TaskDefinition, "FARGATE", 1, "planque"
	req.NetworkConfiguration.AwsvpcConfiguration.Subnets = r.Subnets
	req.NetworkConfiguration.AwsvpcConfiguration.SecurityGroups = r.SecurityGroups
	req.NetworkConfiguration.AwsvpcConfiguration.AssignPublicIP = "DISABLED"
	req.Overrides.ContainerOverrides = []containerOverride{{Name: r.Container, Environment: []envPair{{Name: "PAY_ASSIGNMENT", Value: assignment}}}}
	var out struct {
		Tasks    []struct{ TaskArn string } `json:"tasks"`
		Failures []struct{ Reason string }  `json:"failures"`
	}
	if err := r.API.Do(ctx, "RunTask", req, &out); err != nil {
		return err
	}
	if len(out.Tasks) != 1 {
		why := "no task started"
		if len(out.Failures) > 0 {
			why = out.Failures[0].Reason
		}
		return errors.New("planque-pay: " + why)
	}
	return nil
}

// The pay task's two routes, on planque's AWS_IAM function URL only: the
// task fetches its assignment, then reports its result. Both check the
// signed caller themselves, whatever URL the call came through: no IAM
// caller (the public URL) is a 404, any role but planque-pay's a 403.

// payCaller is the task's identity when the signed caller is planque-pay's
// task role (PayRole, the role's ARN), any session; "" otherwise.
func (s *Server) payCaller(r *http.Request) (string, int) {
	caller := lambda.IAMCaller(r.Context())
	if caller == "" {
		return "", http.StatusNotFound
	}
	if s.PayRole == "" || !assumedRoleOf(caller, s.PayRole) {
		return "", http.StatusForbidden
	}
	return caller, 0
}

// assumedRoleOf says whether caller, an STS assumed-role ARN
// (arn:aws:sts::ACCOUNT:assumed-role/NAME/SESSION), is a session of role
// (arn:aws:iam::ACCOUNT:role/NAME): the same account and the exact name.
func assumedRoleOf(caller, role string) bool {
	rest, ok := strings.CutPrefix(role, "arn:aws:iam::")
	if !ok {
		return false
	}
	account, name, ok := strings.Cut(rest, ":role/")
	if !ok || account == "" || name == "" || strings.Contains(name, "/") {
		return false
	}
	session, ok := strings.CutPrefix(caller, "arn:aws:sts::"+account+":assumed-role/"+name+"/")
	return ok && session != "" && !strings.Contains(session, "/")
}

// payTaskLife bounds how long after its claim a pay task's sites are
// served: past the longest deadline paytask takes (10 minutes).
const payTaskLife = 11 * time.Minute

// sessionOf is an assumed-role ARN's session name: for an ECS task role,
// the task's id.
func sessionOf(caller string) string {
	i := strings.LastIndex(caller, "/")
	if i < 0 {
		return ""
	}
	return caller[i+1:]
}

// paySites gives the pay proxy one pay task's sites: the case's shop host
// from planque's own assignment record, never what the task says, and only
// while the task (ECS's task id, the session it claimed with) holds the
// claim, unreported, within payTaskLife. The proxy's role alone may ask.
func (s *Server) paySites(w http.ResponseWriter, r *http.Request) {
	caller := lambda.IAMCaller(r.Context())
	if caller == "" {
		http.NotFound(w, r)
		return
	}
	if s.PayProxyRole == "" || !assumedRoleOf(caller, s.PayProxyRole) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	var in struct {
		Assignment string `json:"assignment"`
		Task       string `json:"task"`
	}
	if s.decodeKnown(w, r, 1<<10, &in) != nil || in.Assignment == "" || in.Task == "" {
		http.Error(w, "the body is {assignment, task}", http.StatusBadRequest)
		return
	}
	var rec assignmentRecord
	if _, err := getDoc(r.Context(), s.KV, pkIssuing, skAssignment(in.Assignment), &rec); errors.Is(err, errNotFound) {
		http.Error(w, http.StatusText(http.StatusGone), http.StatusGone)
		return
	} else if err != nil {
		http.Error(w, "the assignment couldn't be read", http.StatusServiceUnavailable)
		return
	}
	if rec.ClaimedBy == "" || sessionOf(rec.ClaimedBy) != in.Task || rec.Result != nil ||
		s.now().UTC().After(rec.ClaimedAt.Add(payTaskLife)) || rec.Lease.Host == "" {
		http.Error(w, http.StatusText(http.StatusGone), http.StatusGone)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": []string{strings.ToLower(rec.Lease.Host)}})
}

func (s *Server) payClaim(w http.ResponseWriter, r *http.Request) {
	task, status := s.payCaller(r)
	if status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	var in struct {
		Assignment string `json:"assignment"`
	}
	if s.decodeKnown(w, r, 1<<10, &in) != nil {
		http.Error(w, "the body is {assignment}", http.StatusBadRequest)
		return
	}
	a, token, err := s.claimAssignment(r.Context(), in.Assignment, task)
	if errors.Is(err, errHostedPaused) {
		s.log().WarnContext(r.Context(), "pay: claim refused, the hosted browser is paused", slog.String("task", task))
		http.Error(w, "the hosted browser is paused", http.StatusServiceUnavailable)
		return
	}
	if errors.Is(err, ErrAssignmentGone) {
		s.log().WarnContext(r.Context(), "pay: assignment refused", slog.String("task", task))
		http.Error(w, http.StatusText(http.StatusGone), http.StatusGone)
		return
	} else if err != nil {
		http.Error(w, "the assignment couldn't be read", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"assignment": a, "token": token})
}

func (s *Server) payReport(w http.ResponseWriter, r *http.Request) {
	task, status := s.payCaller(r)
	if status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	var in struct {
		Assignment string           `json:"assignment"`
		Token      string           `json:"token"`
		Result     payjob.PayResult `json:"result"`
	}
	if s.decodeKnown(w, r, 4<<10, &in) != nil {
		http.Error(w, "the body is {assignment, token, result}", http.StatusBadRequest)
		return
	}
	switch err := s.reportPay(r.Context(), in.Assignment, task, in.Token, in.Result); {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ErrAssignmentGone):
		http.Error(w, http.StatusText(http.StatusGone), http.StatusGone)
	case errors.Is(err, ErrReportToken):
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
	case errors.Is(err, ErrPayOutcome):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, "the result couldn't be kept", http.StatusServiceUnavailable)
	}
}

// purchaseArg is browse_pay's purchase argument, as KIFF's gateway signs it:
// the lease (KIFF's Lease, verbatim), the case's approved checkout and
// delivery address, and the case's issued card's id.
type purchaseArg struct {
	Lease    payjob.Lease     `json:"lease"`
	Checkout browser.Checkout `json:"checkout"`
	Delivery cardfill.Address `json:"delivery"`
	CardID   string           `json:"card_id"`
}

// purchasePay starts a Thune case's pay in planque-pay: only on the owner's
// approval, or their Card's where KIFF signed that it decided this purchase
// (permit.PaysACase), with planque-pay configured, at a checkout never ended unknown,
// whose kept read is the case's approved checkout. The checkout is armed
// (marked unknown) before the task starts, so no second pay of it is sent,
// by any operation; the outcome comes from the task's report, which KIFF
// pulls. It answers submitted, as unknown: the pay may now happen.
func (s *Server) purchasePay(ctx context.Context, g *Grant, p permit.Permit, a browserArgs, rec checkoutRecord, ver int64) (string, any) {
	pa := a.Purchase
	// A site that refused the hosted browser is never paid at, whoever calls.
	if r := refusedSite(g, a.URL); r != nil {
		return OpNotSent, refusedBySite(*r, false, false, "")
	}
	switch {
	case !p.PaysACase():
		return OpNotSent, browserRefusal(browser.CodePayNotApproved, "a purchase is paid once its owner approved it, or their Card decided it, and this call's permit says neither: nothing was paid", false)
	case s.Pay == nil:
		return OpNotSent, browserRefusal(CodePayOff, "planque-pay isn't configured, so nothing was paid", false)
	case pa.CardID == "" || pa.Lease.Case == "" || pa.Lease.Holder == "" || pa.Lease.Amount <= 0 || pa.Lease.Currency == "" || pa.Lease.Host == "":
		return OpNotSent, browserRefusal(CodeBadArguments, "the purchase names no complete lease and card: nothing was paid", false)
	case pa.Lease.Tenant != g.Tenant:
		return OpNotSent, browserRefusal(CodeBadArguments, "the purchase is another account's: nothing was paid", false)
	case !strings.EqualFold(browser.Site(a.URL), pa.Lease.Host):
		return OpNotSent, browserRefusal(CodeBadArguments, "the checkout isn't on the case's shop: nothing was paid", false)
	case !rec.UnknownAt.IsZero():
		return OpNotSent, browserRefusal(browser.CodeOutcomeUnknown, "an earlier pay on this checkout ended without a known outcome, so it is not placed again: check the account for the order before a new call", false)
	case !pa.Checkout.Same(rec.Checkout):
		return OpNotSent, browserRefusal(browser.CodeCheckoutChanged, "the checkout planque read isn't the case's approved checkout: read it again", false)
	case !approvedTotal(pa.Checkout, p):
		return OpNotSent, browserRefusal(browser.CodeCheckoutChanged, "the case's total isn't the amount the owner approved: nothing was paid", false)
	}
	// The card is the one planque made for this case version (issue_card),
	// never one the call names: a caller's card id reaches no task.
	card, why := s.caseCardRefusal(ctx, pa)
	if why == cardUnread {
		return OpNotSent, browserRefusal(CodeRecordUnavailable, why, false)
	}
	if why != "" {
		return OpNotSent, browserRefusal(CodeBadArguments, why, false)
	}
	// The case's card is marked as paying before the pay is armed: a later
	// call of the same case refused for good (a re-read since, say, as a page
	// often changes once a pay is placed) then never cancels the card under
	// this pay (endCaseCard). Not marked, nothing starts, and a retry may.
	if !s.markCardPaying(ctx, card) {
		return OpNotSent, browserRefusal(CodeRecordUnavailable, "planque couldn't mark the case's card as paying: nothing was paid", false)
	}
	if refusal, ok := s.armPay(ctx, g, a.URL, rec, ver, &pa.Lease, pa.Lease.Holder); !ok {
		return OpNotSent, refusal
	}
	id, err := s.mintAssignment(ctx, g.ID, payjob.Assignment{Lease: pa.Lease, Checkout: a.URL, Approved: pa.Checkout, Delivery: pa.Delivery, CardID: pa.CardID, CardAccount: card.Account})
	if err != nil {
		// Armed but never started: unknown stands, and KIFF's pull settles it.
		return OpUnknown, toolResult("The pay couldn't be handed to planque-pay; planque will not place it again. Check the account before a new call.", true)
	}
	if err := s.Pay.Run(ctx, id); err != nil {
		s.log().WarnContext(ctx, "pay: planque-pay didn't start", slog.String("grant", g.ID), logerr.Err(err))
		return OpUnknown, toolResult("The pay was handed over, but planque-pay didn't start; planque will not place it again. Check the account before a new call.", true)
	}
	// Handed over is not bought: the task may still end not_ordered (nothing
	// clicked) or unknown, and only its report, which KIFF pulls, says which.
	// The answer says so, in words and as its outcome, so a taf never tells its
	// owner a purchase went through when only the hand-over did (1 Dec, a test
	// purchase: the taf said it had bought the pens, and the pay had ended
	// not_ordered).
	return OpUnknown, browserAnswer(map[string]any{"submitted": true, "outcome": "pending", "words": paySubmittedWords,
		"assignment": id, "site": rec.Site, "total": pa.Checkout.Total, "currency": pa.Checkout.Currency})
}

// paySubmittedWords is what a handed-over pay answers: handed over, not sent
// and not bought. The pay step opens the page after this answer and may
// still stop there, the checkout changed (3 Dec, a test purchase: the taf
// passed on "Sent" for a pay the step then ended not_ordered), so the taf
// never says it went to the shop.
const paySubmittedWords = "Handed to the pay step. Nothing is bought until the shop's page confirms the order, and the pay step may still stop if the checkout changed. The result comes later: don't tell the owner it's sent or bought."

// errOutcomeNotFound answers every purchase_result that doesn't match: an
// unknown assignment, another grant's or account's, another holder. All look
// the same, so a caller learns nothing about assignments it doesn't hold.
var errOutcomeNotFound = errors.New("no such purchase for this lease")

// purchaseResult is the relay's planque/purchase_result (KIFF's pull): the
// outcome of g's assignment for the lease holder, as the task reported it;
// before a report, what planque knows: not_started when no task claimed it
// within assignmentLife (it can't be claimed after, so nothing was paid),
// unknown when the task that claimed it ran past payTaskLife without a
// report, submitted otherwise. Only the outcome, last four, order reference
// and, on not_ordered, the step it ended at (payjob.Ended): never a card id,
// key, number or page text. It reads, and starts nothing.
func (s *Server) purchaseResult(ctx context.Context, g *Grant, assignment, holder string) (map[string]string, error) {
	if assignment == "" || holder == "" {
		return nil, errOutcomeNotFound
	}
	var rec assignmentRecord
	it, err := getDoc(ctx, s.KV, pkIssuing, skAssignment(assignment), &rec)
	if errors.Is(err, errNotFound) {
		return nil, errOutcomeNotFound
	} else if err != nil {
		return nil, err
	}
	if rec.Grant != g.ID || rec.Lease.Tenant != g.Tenant || subtle.ConstantTimeCompare([]byte(rec.Lease.Holder), []byte(holder)) != 1 {
		return nil, errOutcomeNotFound
	}
	if rec.Result == nil {
		now := s.now().UTC()
		switch {
		case rec.Closed:
			return map[string]string{"outcome": "not_started"}, nil
		case rec.ClaimedBy == "" && now.After(rec.Made.Add(assignmentLife)):
			// The case's single-use card is canceled before anything final
			// is said: a card that can't be canceled leaves the answer at
			// submitted, and the pull asks again.
			if !s.cancelCaseCard(ctx, rec.Lease) {
				return map[string]string{"outcome": "submitted"}, nil
			}
			// Closed first, on the version read: a claim that read it before
			// the deadline then fails its own conditional write. If the claim
			// wrote first, this write fails, and the pull reads it again.
			rec.Closed = true
			ver := it.Ver
			it.Ver = ver + 1
			if err := putDoc(ctx, s.KV, it, rec, store.Cond{Ver: &ver}); errors.Is(err, store.ErrCondition) {
				return s.purchaseResult(ctx, g, assignment, holder)
			} else if err != nil {
				return nil, err
			}
			// Never claimed, so never clicked: the checkout can be paid again.
			s.unarm(ctx, rec)
			return map[string]string{"outcome": "not_started"}, nil
		case rec.ClaimedBy != "" && now.After(rec.ClaimedAt.Add(payTaskLife)):
			return map[string]string{"outcome": "unknown"}, nil
		}
		return map[string]string{"outcome": "submitted"}, nil
	}
	out := map[string]string{"outcome": rec.Result.Outcome}
	if rec.Result.Last4 != "" {
		out["last4"] = rec.Result.Last4
	}
	if rec.Result.OrderRef != "" {
		out["order_ref"] = rec.Result.OrderRef
	}
	// The step a not_ordered pay ended at, as kept (reportPay keeps only a
	// step on the list), checked again here: KIFF and the taf may say why
	// nothing was bought ("the checkout changed"), never more.
	if e := rec.Result.Ended; e != "" && rec.Result.Outcome == "not_ordered" && payjob.Ended[e] {
		out["ended"] = e
	}
	return out, nil
}

// decodeKnown reads a pay worker's body into v: one JSON value whose every
// key is written once, with no two the same but for case (plainKeys), so it
// can't be read two ways. A field v doesn't have is taken, unread: the pay
// task image and planque are deployed apart, so one side may know a field the
// other doesn't yet. Such a field's name is logged (never its value), so a
// skew shows. Only the pay routes read with it (a test keeps it so).
func (s *Server) decodeKnown(w http.ResponseWriter, r *http.Request, limit int64, v any) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return err
	}
	if !plainKeys(raw) {
		return errors.New("the body can be read two ways")
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return err
	}
	probe := reflect.New(reflect.TypeOf(v).Elem()).Interface()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(probe); err != nil {
		if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			name = strings.Trim(name, `"`)
			if len(name) > 64 {
				name = name[:64]
			}
			s.log().InfoContext(r.Context(), "pay: a worker's body has a field planque doesn't read yet", slog.String("path", r.URL.Path), slog.String("field", name))
		}
	}
	return nil
}
