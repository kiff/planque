package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// The owner's own Chrome as a browser grant's worker (tafs docs/chrome.md,
// "Steps"): each session call is one step, signed and sent over the relay
// (chrome_relay.go), and its answer is the page the Chrome signed. planque's
// guard runs before a step leaves, as for the hosted worker, and again on
// the page that comes back: the extension's own checks are the second guard,
// never the only one.

// DriverExtension is a browser grant whose browser is the owner's paired
// Chrome, through the tafs extension. Without it, the grant's browser is the
// hosted worker.
const DriverExtension = "extension"

// The codes planque adds for the owner's Chrome. The extension's own codes
// (docs/chrome.md, "What the extension refuses") pass through as they are.
const (
	// CodeChromeOffline: no proven connection from the grant's Chrome when
	// the step was due, so nothing was sent.
	CodeChromeOffline = "chrome_offline"
	// CodeURLNotRead: the URL isn't a listed site's start page or a link from
	// this grant's latest read; a taf never writes an address of its own.
	CodeURLNotRead = "url_not_read"
	// CodeSitesUnsigned: the grant has no site list signed by the owner's
	// phone, which the extension needs before it runs any step.
	CodeSitesUnsigned = "sites_unsigned"
	// CodeChromeUnpaired: the grant's Chrome isn't paired to this account any
	// more, or the owner's Chrome isn't offered to it.
	CodeChromeUnpaired = "chrome_unpaired"
	// CodeChromeBuildNoFull: a full-scope grant's Chrome runs a build the
	// builds list doesn't mark "full", so nothing was sent; the owner's
	// Chrome runs it once it updates.
	CodeChromeBuildNoFull = "chrome_build_no_full"
)

// chromeWait bounds how long a step waits for its signed result. planque's
// call has 30 s in all (its function's timeout), so a step that found the
// Chrome connected waits at most this long, and the call stops sending once
// its own budget, chromeCallBudget, is spent.
const (
	chromeWait       = 20 * time.Second
	chromeCallBudget = 25 * time.Second
	chromePoll       = 150 * time.Millisecond
)

// chromeWaitFor is chromeWait, shorter in tests.
var chromeWaitFor = chromeWait

// afterResultCheck runs, in tests only, between a step's look for its result
// and its look at the connection.
var afterResultCheck func()

// latestReadKept is how long a grant's latest read stays the one its links
// come from: as long as a run's window (docs/chrome.md, "Runs").
const latestReadKept = 2 * time.Hour

// chromeCodeRe is the shape of a code the extension may send back; anything
// else is read as browser_unavailable.
var chromeCodeRe = regexp.MustCompile(`^[a-z_]{1,40}$`)

// chromeNotRun are the extension's codes for a step it refused before doing
// anything: the page is as it was.
var chromeNotRun = map[string]bool{
	"bad_step": true, "bad_url": true, "address_private": true, "site_not_listed": true, "site_blocked": true,
	"needs_site_permission": true, "page_changed": true, "ref_unknown": true, "not_visible": true, "secret_field": true,
	"payment_step": true, "dialog_open": true, "paused_by_owner": true, "paused_failures": true, "paused_no_progress": true, "stopped": true,
	"option_unknown": true, "disabled": true, "no_page": true, "no_back": true, "given_back": true,
	// A step handed to the person is open: the extension reads and does nothing in the run until they answer.
	"hand_open": true,
	// After the person's Done on a page that takes a payment, the extension reads no structure of it until it moves on.
	"payment_page": true,
	// The extension never runs a step whose turn came after planque stopped waiting.
	"step_expired": true,
	// A consent banner holds or covers the act's element: nothing was clicked or typed.
	browser.CodeConsentWall: true,
	// A sealed fill the extension refused before typing anything (chrome_sealed.go): the release or a seal
	// didn't hold, the tab is on another origin or the release's read was spent, a field was filled before,
	// or a field can't be typed into.
	CodeSealInvalid: true, "seal_origin": true, "sealed_field": true, "read_only": true,
}

// chromeRefusal is a step the Chrome answered with an error: its code, and
// the dialog that blocked the page, when one did.
type chromeRefusal struct {
	Code   string
	Detail string
	Dialog *chromeDialog
	// unsent: the hosted worker refused the step and vouches nothing of it
	// was sent (browser.StepRefusedError).
	unsent bool
	// Why is a site_refused answer's reason, one of browser.RefusedReason's
	// four, or "" when the Chrome sent none or another.
	Why string
	// Wall is a consent_wall's banner name, as the page gives it (masked,
	// cut: browser.WallName), "" when it gives none: the page's words, said
	// to the taf only inside the page-words fence (consentWallWhy).
	Wall string
}

func (r *chromeRefusal) Error() string {
	if r.Detail != "" {
		return r.Code + ": " + r.Detail
	}
	return r.Code
}

// NotRun says the extension refused the step before doing anything.
func (r *chromeRefusal) NotRun() bool { return chromeNotRun[r.Code] || r.unsent }

type chromeDialog struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// errChromeNoAnswer: the step was sent, and no signed result came in time.
var errChromeNoAnswer = errors.New("the Chrome didn't answer in time")

// errPageDropped: the Chrome signed that the step ran, and that the page after
// it was too large to send (ok, no page, page_dropped "page_too_large"). The
// step is done; only its page is missing, so the taf reads again before any
// other step, and never repeats this one.
var errPageDropped = errors.New("the step ran; the page after it was too large to send")

// chromeSitesSigned is the phone's signature over the grant's sites
// (tafs-chrome/sites/v1 over {chrome_id, grant, sites}), relayed as the
// phone made it: the extension checks it with the phone key it pinned when
// it was paired.
type chromeSitesSigned struct {
	// V and Scope: 2 and "full" for a full-scope grant, whose Sites are its
	// named sites with their kinds of write ([]namedSite) and whose Sig is
	// the phone's tafs-chrome/sites/v2 over {chrome_id, grant, scope,
	// sites}; absent for v1, whose Sites are the grant's list ([]string).
	V     int    `json:"v,omitempty"`
	Scope string `json:"scope,omitempty"`
	Sites any    `json:"sites"`
	Sig   string `json:"sig"`
	// Carried: no signature of its own; the extension's pairing carried these
	// sites for the grant ("Your Chrome" 1) and it checks them against those.
	Carried bool `json:"carried,omitempty"`
}

// chromeAct is one act of a step, as the extension runs it.
type chromeAct struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref,omitempty"`
	Value string `json:"value,omitempty"`
	// Keys types a fill's value one key at a time.
	Keys bool `json:"keys,omitempty"`
	// Fields are a sealed fill's fields and parts (chrome_sealed.go): the
	// release that comes with the step carries one seal for each.
	Fields []browser.SavedField `json:"fields,omitempty"`
}

// chromePage is the page a step's result carries: planque's browser.Page,
// plus the extension's read id and a dialog that blocked the page.
type chromePage struct {
	browser.Page
	ReadID string        `json:"read_id"`
	Dialog *chromeDialog `json:"dialog,omitempty"`
	// More and NextOffset page a long read's text (op "read" with offset).
	More       bool `json:"more,omitempty"`
	NextOffset int  `json:"next_offset,omitempty"`
	// The structured read's (op "read_page", "find" or "view";
	// chrome_tree.go): the tree, decoded strictly, where the next read goes
	// on from, find's matches, and whether a view act changed the address.
	Tree      []browser.Node `json:"-"`
	NextRef   string         `json:"-"`
	NextPrint string         `json:"-"`
	Matches   []browser.Node `json:"-"`
	InAddress *bool          `json:"-"`
	// Look is a look step's answer (chrome_look.go).
	Look *chromeLookAnswer `json:"-"`
}

// chromeSession is a call's run in the owner's Chrome: its own tab group,
// opened by the first step. It's the grant's run, shared by the calls that
// follow one another (chrome_run.go, held), or, when another call holds that
// one, the call's own, closed with it.
type chromeSession struct {
	s      *Server
	tenant string
	chrome string
	grant  string
	run    string
	taf    string
	sites  []string
	// agentRun is the call's permit's run (Permit.Run): each step it sends
	// carries it (chromeStep.AgentRun).
	agentRun string
	// shots is whether the grant was approved with the pictures sentence
	// (BrowserRequest.Shots): an act is pictured only then.
	shots    bool
	signed   chromeSitesSigned
	deadline time.Time
	n        int
	readID   string
	// treeRead and tree are the latest structured read's id and tree, which
	// a view act is checked against (chrome_tree.go); empty after anything
	// else.
	treeRead string
	tree     []browser.Node
	// version is the paired Chrome's extension version, as it paired:
	// the structured read is asked of one that has it (treeVersion).
	version string
	sent    bool
	// kept: a hand-over left the run open for the person, so the call's end
	// doesn't close it (chrome_hand.go).
	kept bool
	// held: the grant's run this call holds (chrome_run.go); nil for a run of
	// the call's own. url is the address the run's tab shows after the call's
	// last step, and ended says the run can't go on (stopped, dropped, or
	// with no answer).
	held  *heldRun
	url   string
	ended bool
	// worked: this call's run is marked as worked in this Chrome
	// (chrome_runs.go), once, under the grant's taf (its KIFF agent).
	worked bool
	agent  string
}

// startChrome is a grant's session in its paired Chrome, for the operation
// op: the pairing and the offer are read again here, on every call, so a
// Chrome unpaired or an account no longer offered stops the next step.
func (s *Server) startChrome(ctx context.Context, g *Grant, op, taf, agentRun string) (*chromeSession, string, string) {
	b := g.Request.Browser
	if b == nil || b.Driver != DriverExtension || b.Chrome == "" {
		return nil, CodeChromeUnpaired, "this connection names no paired Chrome"
	}
	if !s.relayOn() || !s.chromeOnFor(g.Tenant) {
		return nil, CodeChromeUnpaired, "the owner's own Chrome isn't offered to this account now"
	}
	var c Chrome
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skChrome(b.Chrome), &c); errors.Is(err, errNotFound) {
		return nil, CodeChromeUnpaired, "the Chrome this connection names isn't paired to this account any more"
	} else if err != nil {
		return nil, CodeRecordUnavailable, "planque could not read the Chrome's pairing"
	}
	// A full-scope grant is carried by no pairing: only the phone's v2
	// signature over its scope and named sites proves it.
	carried := !fullScoped(g) && g.ChromeSitesSig == "" && g.ChromeSitesCarried != "" && g.ChromeSitesCarried == b.Chrome
	if g.ChromeSitesSig == "" && !carried {
		return nil, CodeSitesUnsigned, "the owner's phone hasn't signed this connection's sites, so the Chrome would run nothing"
	}
	// A full-scope grant runs only on a build marked "full", checked on every
	// call against the build the Chrome last proved it runs: an older one, or
	// one from before its fence was whole, runs none of its steps.
	if fullScoped(g) && !s.buildTakesFull(c) {
		return nil, CodeChromeBuildNoFull, "this Chrome runs a build that doesn't take a connection without a site list: nothing was sent; it runs once the Chrome updates"
	}
	// What the Chrome can do is its running build's: one updated since it was
	// paired reads pages as a tree without pairing again.
	version, _ := c.runs()
	return &chromeSession{s: s, tenant: g.Tenant, chrome: b.Chrome, version: version, grant: g.ID, run: op, taf: taf, sites: b.Sites, agentRun: agentRun, agent: g.Request.Agent, shots: signedRecord(g),
		signed: sitesSignedOf(g, carried), deadline: time.Now().Add(chromeCallBudget)}, "", ""
}

func (c *chromeSession) ID() string { return c.run }

// Open sends an open step for u and returns the page the Chrome read.
func (c *chromeSession) Open(ctx context.Context, u string) (browser.Page, error) {
	return c.step(ctx, chromeStep{Op: "open", URL: u})
}

// Do sends one act, on the read it was planned from.
func (c *chromeSession) Do(ctx context.Context, st browser.Step) (browser.Page, error) {
	act := chromeAct{}
	switch {
	case st.Fill != "":
		act = chromeAct{Kind: "fill", Ref: st.Fill, Value: st.Value, Keys: st.Keys}
	case st.Select != "":
		act = chromeAct{Kind: "select", Ref: st.Select, Value: st.Option}
	case st.Click != "":
		act = chromeAct{Kind: "click", Ref: st.Click}
	case st.Tick != "":
		act = chromeAct{Kind: "check", Ref: st.Tick}
	case st.Press != "":
		act = chromeAct{Kind: "press", Ref: st.Press, Value: st.Key}
	case st.Scroll != "" && browser.ScrollPage(st.Scroll):
		act = chromeAct{Kind: "scroll", Value: st.Scroll}
	case st.Scroll != "":
		act = chromeAct{Kind: "scroll", Ref: st.Scroll}
	case st.Back:
		act = chromeAct{Kind: "back"}
	default:
		return browser.Page{}, &chromeRefusal{Code: CodeBadArguments, Detail: "a step names nothing to do"}
	}
	raw, _ := json.Marshal(act)
	return c.step(ctx, chromeStep{Op: "act", ReadID: c.readID, Act: raw})
}

// Screenshot: the owner's Chrome sends none on request. Its pictures of its
// acts come from the extension itself (chrome_screenshot.go).
func (c *chromeSession) Screenshot(context.Context) ([]byte, error) {
	return nil, errors.New("the owner's Chrome sends no screenshots on request")
}

// Input and Frame are the hosted sign-in view's: in the owner's Chrome, the
// owner signs in themselves.
func (c *chromeSession) Input(context.Context, browser.Input) error {
	return errors.New("the owner's Chrome has no live view: sign in there")
}

func (c *chromeSession) Frame(context.Context) ([]byte, error) {
	return nil, errors.New("the owner's Chrome has no live view")
}

// Close ends the run's tab group, without waiting: closing only takes power
// away. Nothing is kept for planque to seal: the sign-ins are the Chrome's. The
// grant's run isn't closed: it's handed back for the next call (releaseRun).
func (c *chromeSession) Close(ctx context.Context) ([]byte, error) {
	if c.held != nil {
		c.s.releaseRun(ctx, c)
		return nil, nil
	}
	if c.sent && !c.kept {
		c.n++
		_ = c.s.sendChromeStep(ctx, c.tenant, c.base(chromeStep{Op: "close"}))
	}
	return nil, nil
}

// base fills in what every step of the run carries.
func (c *chromeSession) base(st chromeStep) chromeStep {
	st.ID = chromeStepID(c.run, c.n)
	st.ChromeID, st.Run, st.Taf, st.Grant, st.Sites, st.AgentRun = c.chrome, c.run, c.taf, c.grant, c.sites, c.agentRun
	st.Shots = c.shots
	signed := c.signed
	st.SitesSigned = &signed
	return st
}

// chromeStepID names a run's nth step, within the relay's 64 characters.
func chromeStepID(run string, n int) string {
	id := fmt.Sprintf("%s.%d", run, n)
	if len(id) <= 64 {
		return id
	}
	h := sha256.Sum256([]byte(run))
	return fmt.Sprintf("op_%s.%d", hex.EncodeToString(h[:])[:40], n)
}

// step sends st and waits for the Chrome's signed result: the page, or a
// chromeRefusal. A Chrome with no proven connection is errChromeOffline,
// with nothing sent; a sent step with no answer in time is errChromeNoAnswer.
func (c *chromeSession) step(ctx context.Context, st chromeStep) (browser.Page, error) {
	p, err := c.stepPage(ctx, st)
	return p.Page, err
}

// stepPage is step, with the page's paging.
func (c *chromeSession) stepPage(ctx context.Context, st chromeStep) (chromePage, error) {
	if time.Now().After(c.deadline) {
		return chromePage{}, errChromeNoAnswer
	}
	c.n++
	st = c.base(st)
	// A wake's wait for the connection stays inside the call's own budget.
	sendCtx, cancel := context.WithDeadline(ctx, c.deadline)
	err := c.s.sendChromeStep(sendCtx, c.tenant, st)
	cancel()
	if err != nil {
		c.ended = true
		return chromePage{}, err
	}
	c.sent = true
	if !c.worked {
		c.worked = true
		c.s.markChromeWorked(ctx, c.tenant, c.chrome, c.agentRun, c.agent, c.grant)
	}
	until := time.Now().Add(min(chromeWaitFor, time.Until(c.deadline)))
	for {
		// The result first: one the Chrome signed for this step and filed
		// before its connection ended still stands.
		if p, found, err := c.result(ctx, st.ID, st.Op); found || err != nil {
			c.after(p, err)
			return p, err
		}
		if afterResultCheck != nil {
			afterResultCheck()
		}
		// Then the connection: one that ended won't answer, so the step
		// stops now rather than at its timeout. A result filed just before
		// it ended still wins.
		if live, err := c.s.chromeLive(ctx, c.tenant, c.chrome); err == nil && !live {
			if p, found, err := c.result(ctx, st.ID, st.Op); found || err != nil {
				c.after(p, err)
				return p, err
			}
			c.ended = true
			return chromePage{}, errChromeDropped
		}
		if time.Now().After(until) {
			c.ended = true
			return chromePage{}, errChromeNoAnswer
		}
		select {
		case <-ctx.Done():
			c.ended = true
			return chromePage{}, errChromeNoAnswer
		case <-time.After(chromePoll):
		}
	}
}

// after keeps what a step's answer says of the run: the address its tab shows,
// or that the run ended (the person stopped it).
func (c *chromeSession) after(p chromePage, err error) {
	var r *chromeRefusal
	switch {
	case err == nil && p.URL != "":
		c.url = p.URL
	case errors.As(err, &r) && (r.Code == "stopped" || r.Code == "given_back"):
		// The person stopped the run, or took back the tab of theirs it worked in.
		c.ended = true
	}
}

// result is step id's signed result, once the Chrome filed one. A hand
// step's answer carries no page: it is "handed", and the run's read stays
// the one it was handed on.
func (c *chromeSession) result(ctx context.Context, id, op string) (chromePage, bool, error) {
	body, found, err := c.s.chromeResult(ctx, c.chrome, id)
	if err != nil || !found {
		return chromePage{}, false, err
	}
	if op == "hand" {
		return chromePage{}, true, readHandedResult(body)
	}
	if op == "look" {
		p, err := readChromeLook(body)
		c.after(p, err)
		return p, true, err
	}
	if treeOps[op] {
		p, err := readChromeTree(body, op)
		c.afterTree(p, err)
		return p, true, err
	}
	p, err := readChromeResult(body)
	switch {
	case err == nil:
		c.readID = p.ReadID
	case errors.Is(err, errPageDropped):
		// The step ran: the read it was planned from isn't the page any more.
		c.readID = ""
	}
	return p, true, err
}

// readHandedResult is a hand step's signed result: nil when the Chrome says
// it handed the step to the person (ok, handed), its refusal when it didn't,
// and a failure for an ok that doesn't say handed, since what the step did
// isn't known.
func readHandedResult(body map[string]json.RawMessage) error {
	var ok, handed bool
	_ = json.Unmarshal(body["ok"], &ok)
	if !ok {
		_, err := readChromeResult(body)
		return err
	}
	if json.Unmarshal(body["handed"], &handed) != nil || !handed {
		return &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the Chrome's answer to a hand-over didn't say it was handed"}
	}
	return nil
}

// readChromeResult is a signed result's page, or its refusal.
func readChromeResult(body map[string]json.RawMessage) (chromePage, error) {
	var ok bool
	_ = json.Unmarshal(body["ok"], &ok)
	if !ok {
		var e struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
			Why    string `json:"why"`
			Wall   string `json:"wall"`
		}
		_ = json.Unmarshal(body["error"], &e)
		if !chromeCodeRe.MatchString(e.Code) {
			e.Code = browser.CodeBrowserDown
		}
		r := &chromeRefusal{Code: e.Code, Detail: e.Detail}
		// A site's refusal names why from the closed list the hosted browser
		// uses, or nothing: the Chrome's own words never reach the taf.
		if e.Code == browser.CodeSiteRefused && browser.RefusedReason(e.Why) {
			r.Why = e.Why
		}
		if e.Code == browser.CodeConsentWall {
			r.Wall = browser.WallName(e.Wall)
		}
		if e.Code == "dialog_open" {
			var p chromePage
			if json.Unmarshal(body["page"], &p) == nil && p.Dialog != nil {
				r.Dialog = p.Dialog
			}
		}
		return chromePage{}, r
	}
	var p chromePage
	if err := json.Unmarshal(body["page"], &p); err != nil || p.URL == "" {
		// A step that ran and whose page was too large to send says so, signed:
		// done, with no page. Any other answer with no page isn't a page: what
		// the step did isn't known.
		var dropped string
		if string(body["page"]) == "null" && json.Unmarshal(body["page_dropped"], &dropped) == nil && dropped == "page_too_large" {
			return chromePage{}, errPageDropped
		}
		return chromePage{}, &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the Chrome's answer carried no page"}
	}
	if p.Dialog != nil {
		return chromePage{}, &chromeRefusal{Code: "dialog_open", Dialog: p.Dialog}
	}
	return p, nil
}

// chromeSigRe is the shape of a phone's signature: ECDSA P-256's raw r‖s,
// base64url, as the phones sign every tafs-chrome label.
var chromeSigRe = regexp.MustCompile(`^[A-Za-z0-9_-]{86}$`)

// chromeApprovable says why an approval of g can't carry sig, or "": only an
// extension grant takes the phone's signature over its sites, it needs one,
// and its Chrome must still be paired to the account and offered to it.
func (s *Server) chromeApprovable(ctx context.Context, g *Grant, sig string) string {
	b := g.Request.Browser
	if b == nil || b.Driver != DriverExtension {
		return "chrome_sites_sig is only for a grant that uses the owner's own Chrome"
	}
	if !chromeSigRe.MatchString(sig) {
		return "a grant that uses the owner's own Chrome is approved with chrome_sites_sig, the phone's signature over its sites: nothing was granted"
	}
	if !s.relayOn() || !s.chromeOnFor(g.Tenant) {
		return "the owner's own Chrome isn't offered to this account: nothing was granted"
	}
	var c Chrome
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skChrome(b.Chrome), &c); err != nil {
		return "the Chrome this grant names isn't paired to this account any more: nothing was granted"
	}
	return ""
}

// pickChrome is the paired Chrome a browser grant asked with none uses: the
// only one paired, or with several the one named (as the owner named it when
// pairing). Never a guess: several and no name, or a name that matches none
// or more than one, is a message saying which names there are.
func (s *Server) pickChrome(ctx context.Context, tenant, name string) (string, string, error) {
	items, err := s.KV.Query(ctx, tenantPK(tenant), "CHROME#")
	if err != nil {
		return "", "", err
	}
	var all []Chrome
	for _, it := range items {
		var c Chrome
		if json.Unmarshal(it.Doc, &c) == nil && chromeIDRe.MatchString(c.ID) {
			all = append(all, c)
		}
	}
	if len(all) == 0 {
		return "", "no Chrome is paired to this account: the owner pairs one on the phone first", nil
	}
	names := make([]string, 0, len(all))
	for _, c := range all {
		names = append(names, label(c.Name))
	}
	name = strings.TrimSpace(name)
	if name == "" {
		if len(all) == 1 {
			return all[0].ID, "", nil
		}
		return "", "several Chromes are paired: name the one this taf uses in browser.chrome_name (" + strings.Join(names, ", ") + ")", nil
	}
	found := ""
	for _, c := range all {
		if strings.EqualFold(label(c.Name), name) {
			if found != "" {
				return "", "two paired Chromes have that name: the owner renames one on the phone first", nil
			}
			found = c.ID
		}
	}
	if found == "" {
		return "", "no paired Chrome has that name (" + strings.Join(names, ", ") + ")", nil
	}
	return found, "", nil
}
