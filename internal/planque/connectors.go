package planque

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/jcs"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// ConnectorRequest is part of the device-signed grant. Once tools are chosen,
// the exact account and concrete versioned definitions are covered by its digest.
type ConnectorRequest struct {
	Provider string `json:"provider"`
	Toolkit  string `json:"toolkit"`
	// Title is the app's name for people ("Gmail"), as the provider lists it:
	// the words the owner reads and signs. Empty on grants made before it.
	Title string `json:"title,omitempty"`
	// AuthConfig and AuthScheme freeze the hosted sign-in setup and wording.
	// Omitted on older grants so their existing digests and words stay valid.
	AuthConfig string           `json:"auth_config,omitempty"`
	AuthScheme string           `json:"auth_scheme,omitempty"`
	Account    string           `json:"account,omitempty"`
	Tools      []connector.Tool `json:"tools,omitempty"`
	// AskedTools are the provider's tools the taf named when it asked for
	// the connection (gap 5 of kiff/tafs#476). Its sign-in asks for what
	// they need (Scopes), or for the app's usual access (UsualAccess).
	AskedTools []string `json:"asked_tools,omitempty"`
	// Scopes are what the sign-in asks the vendor for, narrowed to
	// AskedTools: the tools bound later are among AskedTools.
	Scopes []string `json:"scopes,omitempty"`
	// UsualAccess: the sign-in asks for the app's usual access, more than
	// AskedTools need, since the provider couldn't narrow it. The words say
	// so, and a later narrowing may replace it.
	UsualAccess bool `json:"usual_access,omitempty"`
}

// MaxAskedTools is the most tools a connection may be asked for with: a
// grant binds at most as many.
const MaxAskedTools = 20

// errOutsideSignIn refuses a tool its connection's narrowed sign-in didn't ask for.
func errOutsideSignIn(app, tool string) error {
	return apiError{http.StatusConflict, app + "'s sign-in for this taf asks only for what its tools need, and " + tool +
		" isn't among them: ask for a new connection with it, so the owner signs in for it"}
}

// ConnectorState is private server state, never an agent-selected identity.
// Vendor credentials remain at the configured connection provider.
type ConnectorState struct {
	User       string                `json:"user"`
	Session    string                `json:"session"`
	Account    string                `json:"account"`
	Tools      []connector.Tool      `json:"tools,omitempty"`
	Revocation *connector.Revocation `json:"revocation,omitempty"`
	// AccountName is the vendor account's name as the provider shows it.
	AccountName string `json:"account_name,omitempty"`
	// VendorAccount is the vendor's own id for the account, as its account read gives it (Stripe's "acct_…"), read once with
	// the name (nameAccount): what a yes over the account binds, since two accounts can share a name. Empty where the app's
	// read gives none.
	VendorAccount string `json:"vendor_account,omitempty"`
	// Granted are the scopes the vendor granted the sign-in, as the
	// provider last reported them; empty when it doesn't.
	Granted []string `json:"granted,omitempty"`
	// ScopesRefused: the vendor refused a call on this sign-in for too little
	// access ("insufficient authentication scopes"), so what Granted and the
	// asked scopes say is not believed: the sign-in is never reused for a
	// tool that writes, and its scopes are unknown.
	ScopesRefused bool `json:"scopes_refused,omitempty"`
	// Mode is the vendor account's mode, "live" or "test", as the objects
	// permitted calls returned said it (their "livemode"), and when: live
	// wins, so once any live object is seen it stays live. Empty is
	// unknown, which every reader treats as live. Outside a permit planque
	// asks the vendor only once, at a sign-in's confirm, with the app's own
	// reviewed read for it where the sign-in covers it (readMode), as it
	// names the account (nameAccount): never a taf's call, never on a Card.
	Mode       string    `json:"mode,omitempty"`
	ModeSeenAt time.Time `json:"mode_seen_at,omitzero"`
}

// ModeUnknown is what a grant says before a permitted call has shown its
// account's mode; it is treated as live.
const ModeUnknown = "unknown"

// modeWords say a grant's mode to the owner, the same in every app.
var modeWords = map[string]string{
	"live":      "Live",
	"test":      "Test",
	ModeUnknown: "Mode not known: treated as live",
}

// modeOf reads the "livemode" a vendor's answer carries, at its top and in
// the objects it lists, at most three levels down: "live" if any object
// read is live, "test" only if every one read is not, "" when none says (an
// empty list says nothing). Live wins, so a test object never hides a live
// one.
func modeOf(data json.RawMessage) string {
	var v any
	if json.Unmarshal(data, &v) != nil {
		return ""
	}
	live, test := false, false
	var walk func(any, int)
	walk = func(v any, depth int) {
		if depth > 3 || live {
			return
		}
		switch x := v.(type) {
		case map[string]any:
			if b, ok := x["livemode"].(bool); ok {
				if b {
					live = true
					return
				}
				test = true
			}
			for _, k := range []string{"data", "response_data", "object", "result"} {
				walk(x[k], depth+1)
			}
		case []any:
			for _, e := range x {
				walk(e, depth+1)
			}
		}
	}
	walk(v, 0)
	switch {
	case live:
		return "live"
	case test:
		return "test"
	}
	return ""
}

// noteAccount keeps on the grant what a call showed of its account: the
// provider's name for it, and its mode, where live wins: a live answer sets
// live whatever was there, a test answer counts only while the mode is
// unknown, so a test reading never hides a live one. Best effort: a grant
// changed meanwhile keeps its version, and the next call notes it again.
func (s *Server) noteAccount(ctx context.Context, g *Grant, r connector.Result) {
	if g.Connector == nil {
		return
	}
	mode := ""
	if !r.Refused && !r.Unknown {
		switch seen := modeOf(r.Data); {
		case seen == "live" && g.Connector.Mode != "live":
			mode = "live"
		case seen == "test" && g.Connector.Mode == "":
			mode = "test"
		}
	}
	name := r.AccountName
	if mode == "" && (name == "" || name == g.Connector.AccountName) {
		return
	}
	if mode != "" {
		g.Connector.Mode, g.Connector.ModeSeenAt = mode, s.now()
	}
	if name != "" {
		g.Connector.AccountName = name
	}
	_ = s.saveGrant(ctx, g)
}

func connectorEntry(id string) (string, string, bool) {
	p := strings.Split(id, ":")
	if len(p) != 3 || p[0] != "connector" || p[1] == "" || p[2] == "" {
		return "", "", false
	}
	return p[1], p[2], true
}

// onDemandADay is the most apps an account sets up on demand in one day
// (kiff/planque#87): each is a sign-in the provider sets up for everyone,
// counted against its allowance, so a runaway stops here.
const onDemandADay = 10

var errSettingUp = errors.New("the app's sign-in is being set up")
var errAllowance = errors.New("the account's on-demand set-ups for the day are used")

// setUpRecord is the sign-in set up on demand for an app, one per provider
// and app: the lock two owners picking the app at once take once, what it
// made, and which account's pick made it. An unfinished one, older than a
// minute, is taken over.
type setUpRecord struct {
	Toolkit    string `json:"toolkit"`
	Tenant     string `json:"tenant"`
	AuthConfig string `json:"auth_config,omitempty"`
	AuthScheme string `json:"auth_scheme,omitempty"`
	StartedAt  string `json:"started_at"`
	MadeAt     string `json:"made_at,omitempty"`
}

func setUpPK(provider string) string { return "CONNECTOR#" + provider + "#SETUP" }

// setUpOf is the sign-in set up on demand for the app, if one was.
func (s *Server) setUpOf(ctx context.Context, providerID, toolkit string) (setUpRecord, bool, error) {
	it, ok, err := s.KV.Get(ctx, setUpPK(providerID), toolkit)
	if err != nil || !ok {
		return setUpRecord{}, false, err
	}
	var held setUpRecord
	if json.Unmarshal(it.Doc, &held) != nil {
		return setUpRecord{}, false, nil
	}
	return held, true, nil
}

// allowance is an account's on-demand set-ups so far one day, by the day
// in UTC: one record, bumped under its version before a set-up starts, so
// picks arriving together never pass the day's allowance between them.
type allowance struct {
	Count int `json:"count"`
}

func allowanceSK(day string) string { return "ONDEMAND#" + day }

// takeAllowance takes one of the day's set-ups for the account, or says the
// allowance is used (errAllowance). Contended five times, it gives up as a
// set-up in progress.
func (s *Server) takeAllowance(ctx context.Context, tenant string) error {
	return s.adjustAllowance(ctx, tenant, 1)
}

// giveBackAllowance returns a set-up that didn't happen.
func (s *Server) giveBackAllowance(ctx context.Context, tenant string) {
	_ = s.adjustAllowance(ctx, tenant, -1)
}

func (s *Server) adjustAllowance(ctx context.Context, tenant string, by int) error {
	now := s.now().UTC()
	key := store.Item{PK: tenantPK(tenant), SK: allowanceSK(now.Format("2006-01-02")), TTL: now.Add(48 * time.Hour).Unix()}
	for range 5 {
		it, ok, err := s.KV.Get(ctx, key.PK, key.SK)
		if err != nil {
			return err
		}
		var a allowance
		if ok && json.Unmarshal(it.Doc, &a) != nil {
			a = allowance{}
		}
		if by > 0 && a.Count >= onDemandADay {
			return errAllowance
		}
		a.Count = max(a.Count+by, 0)
		cond := store.Cond{NotExists: true}
		if ok {
			ver := it.Ver
			cond = store.Cond{Ver: &ver}
			key.Ver = it.Ver + 1
		}
		err = putDoc(ctx, s.KV, key, a, cond)
		if errors.Is(err, store.ErrCondition) {
			continue
		}
		return err
	}
	return errSettingUp
}

// setUpApp sets up the sign-in for an on-demand app once across every
// instance. A record that holds the sign-in made answers from it, so the
// provider is asked once and the day's allowance isn't touched; otherwise
// one of the allowance is taken first, then the record under its key is the
// lock: one still being made says so, unless it is stale, which is taken
// over. A set-up that fails gives the lock and the allowance back.
func (s *Server) setUpApp(ctx context.Context, p connector.Provider, providerID, tenant string, app connector.App) (connector.App, error) {
	if held, ok, err := s.setUpOf(ctx, providerID, app.Slug); err != nil {
		return app, err
	} else if ok && held.AuthConfig != "" {
		app.AuthConfig, app.AuthScheme, app.Setup = held.AuthConfig, held.AuthScheme, connector.SetupReady
		return app, nil
	}
	if err := s.takeAllowance(ctx, tenant); err != nil {
		return app, err
	}
	key := store.Item{PK: setUpPK(providerID), SK: app.Slug}
	now := s.now().UTC()
	record := setUpRecord{Toolkit: app.Slug, Tenant: tenant, StartedAt: now.Format(time.RFC3339)}
	err := putDoc(ctx, s.KV, key, record, store.Cond{NotExists: true})
	if errors.Is(err, store.ErrCondition) {
		it, ok, getErr := s.KV.Get(ctx, key.PK, key.SK)
		if getErr != nil {
			s.giveBackAllowance(ctx, tenant)
			return app, getErr
		}
		var held setUpRecord
		if ok && json.Unmarshal(it.Doc, &held) == nil && held.AuthConfig != "" {
			// Made meanwhile by another pick: taken as it is, and no set-up of ours.
			s.giveBackAllowance(ctx, tenant)
			app.AuthConfig, app.AuthScheme, app.Setup = held.AuthConfig, held.AuthScheme, connector.SetupReady
			return app, nil
		}
		started, _ := time.Parse(time.RFC3339, held.StartedAt)
		if ok && now.Sub(started) < time.Minute {
			s.giveBackAllowance(ctx, tenant)
			return app, errSettingUp
		}
		// Stale: a set-up that never finished. Take it over at its version.
		ver := it.Ver
		key.Ver = it.Ver + 1
		if err := putDoc(ctx, s.KV, key, record, store.Cond{Ver: &ver}); err != nil {
			s.giveBackAllowance(ctx, tenant)
			return app, errSettingUp
		}
	} else if err != nil {
		s.giveBackAllowance(ctx, tenant)
		return app, err
	}
	made, err := p.SetUp(ctx, app.Slug)
	if err != nil {
		_, _, _ = s.KV.Delete(ctx, key.PK, key.SK)
		s.giveBackAllowance(ctx, tenant)
		return app, err
	}
	record.AuthConfig, record.AuthScheme, record.MadeAt = made.AuthConfig, made.AuthScheme, s.now().UTC().Format(time.RFC3339)
	if err := putDoc(ctx, s.KV, key, record, store.Cond{}); err != nil {
		return app, err
	}
	return made, nil
}

func (s *Server) connectorIdentity(g *Grant) connector.Identity {
	sum := sha256.Sum256([]byte(s.BaseURL + "\n" + g.Tenant))
	return connector.Identity{User: "planque_" + hex.EncodeToString(sum[:]), Toolkit: g.Request.Connector.Toolkit, AuthConfig: g.Request.Connector.AuthConfig}
}
func (s *Server) provider(g *Grant) (connector.Provider, error) {
	if g.Request.Connector == nil {
		return nil, connector.ErrDefinition
	}
	p := s.connectorFor(g.Request.Connector.Provider, g.Tenant)
	if p == nil || p.Platform().URL != g.Request.Server {
		return nil, connector.ErrUnavailable
	}
	return p, nil
}
func (s *Server) checkConnector(ctx context.Context, g *Grant) error {
	if moneyAccountOf(g) != "" {
		return errMoneyAccount
	}
	p, err := s.provider(g)
	if err != nil {
		return err
	}
	if g.Connector == nil || g.Connector.Revocation != nil && g.Connector.Revocation.Disabled {
		return connector.ErrAccount
	}
	id := s.connectorIdentity(g)
	// A reconnect's new sign-in is on a new provider account until it's confirmed (reconnectConnector).
	if id.User != g.Connector.User || g.Connector.Account == "" || !g.Reconnect && g.Request.Connector.Account != "" && g.Request.Connector.Account != g.Connector.Account {
		return connector.ErrAccount
	}
	a, err := p.Account(ctx, g.Connector.Account)
	if err != nil {
		return err
	}
	if a.ID != g.Connector.Account || !a.Matches(id) {
		return connector.ErrAccount
	}
	if len(a.Scopes) > 0 {
		g.Connector.Granted = a.Scopes
	}
	if a.Name != "" && g.Connector.AccountName == "" {
		g.Connector.AccountName = a.Name
	}
	return nil
}

// grantedScopes are the scopes g's sign-in has: those the vendor granted,
// when the provider reports them, else those a narrowed sign-in asked for;
// nil when neither is known (the app's usual access).
func grantedScopes(g *Grant) []string {
	if g.Connector != nil && g.Connector.ScopesRefused {
		return nil
	}
	if g.Connector != nil && len(g.Connector.Granted) > 0 {
		return g.Connector.Granted
	}
	if g.Request.Connector != nil {
		return g.Request.Connector.Scopes
	}
	return nil
}

// uncoveredWords says, in plain words, why t can't run on g's sign-in.
func uncoveredWords(g *Grant, t connector.Tool) string {
	return vendorName(g) + " is only partly signed in: " + label(t.Name) + " needs access its sign-in didn't give, so it can't be used on this connection"
}

func (s *Server) requestConnectorGrant(w http.ResponseWriter, r *http.Request, providerID, toolkit string) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := s.connectorFor(providerID, tenant)
	if p == nil {
		writeErr(w, http.StatusNotFound, "no such catalog provider")
		return
	}
	// Only an app the subprocessors page names (managed_apps.go): checked
	// before anything, a held sign-in's reuse included, reaches the platform.
	if !s.managedOK(w, tenant, toolkit) {
		return
	}
	body, err := readBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var ask struct {
		Agent string `json:"agent"`
		// AgentName is the taf's name for people ("Refunds"), optional: the
		// grant's words name the taf by it instead of the agent id.
		AgentName string `json:"agent_name"`
		// Tools, optional, are the provider's tools the taf will use, as the
		// tools search names them: the sign-in asks only for what they need.
		Tools []string `json:"tools"`
		// SetupReads, optional, are the provider's reads Setup will make
		// to set the taf up, as a server connect names them: on an app's
		// entry they're planned tools like the rest, so the sign-in covers
		// them and they can be bound later (14 Nov: refused as an unknown
		// field, and Coach's retry left the tools out, so the sign-in asked
		// for full mail).
		SetupReads []string `json:"setup_reads"`
		// NewSignIn (forWhom) asks for a sign-in of its own even when the
		// account holds one to this app: another account at the app, say.
		forWhom
		// ReuseGrant, optional, names the grant whose sign-in is reused,
		// when the account holds sign-ins to two accounts at the app: with
		// none named, planque never picks between them.
		ReuseGrant string `json:"reuse_grant"`
		// Session is the chat that asked for it, as the agents runtime's
		// runner names it (never the model): kept beside the grant, outside
		// its Request (AskedIn), so a chat's delete can end what it asked.
		Session string `json:"session"`
	}
	if err := decodeStrict(body, &ask); err != nil {
		s.fail(w, r, err)
		return
	}
	if !askedInOK(ask.Session) {
		writeErr(w, http.StatusBadRequest, askedInWant)
		return
	}
	// Provider slugs are upper case: one asked in lower case is the same tool.
	for i, t := range ask.Tools {
		ask.Tools[i] = strings.ToUpper(strings.TrimSpace(t))
	}
	for _, t := range ask.SetupReads {
		if t = strings.ToUpper(strings.TrimSpace(t)); !slices.Contains(ask.Tools, t) {
			ask.Tools = append(ask.Tools, t)
		}
	}
	if msg := checkAskedTools(ask.Tools); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	if r := checkTools(ask.Agent, nil); r != nil {
		writeRefusal(w, r)
		return
	}
	if ask.AgentName != "" && label(ask.AgentName) != ask.AgentName {
		writeErr(w, http.StatusBadRequest, "agent_name is the taf's name, on one line, at most "+strconv.Itoa(MaxLabel)+" characters")
		return
	}
	// An app the account already holds a sign-in to, covering what the taf
	// asks for: that sign-in is reused, with no browser and no new sign-in.
	// The new connection is listed with no tools, and gets only those the
	// owner approves for the new taf, never the other connection's.
	takeUp := func(held *Grant) bool {
		return s.takeUpSignIn(w, r, tenant, me, ask.Agent, ask.AgentName, ask.Session, held, ask.SetupReads)
	}
	var usual *Grant
	if !ask.NewSignIn {
		var held *Grant
		if held, usual, err = s.heldSignIn(r.Context(), tenant, providerID, toolkit, ask.Tools, ask.ReuseGrant, ask.Person); err != nil {
			s.fail(w, r, err)
			return
		}
		if held != nil && takeUp(held) {
			return
		}
		// Connected another way, by a key or at the app's own page.
		want := &Grant{Tenant: tenant, Request: Request{Agent: ask.Agent, Connector: &ConnectorRequest{Provider: providerID, Toolkit: toolkit}}}
		if refused, err := s.alreadyConnected(r.Context(), tenant, me, ask.Person, want); err != nil {
			s.fail(w, r, err)
			return
		} else if refused != nil {
			writeRefusal(w, refused)
			return
		}
	}
	// Setup's reads on a new sign-in are each one of the app's reads, as on a reused one (reuseSetupReads): said now, to
	// whoever asks, and never first after the person's yes, when the sign-in is done and the connection can only fail.
	if len(ask.SetupReads) > 0 {
		if _, msg, err := s.reuseSetupReads(r.Context(), tenant, providerID, toolkit, ask.SetupReads); err != nil {
			s.fail(w, r, err)
			return
		} else if msg != "" {
			writeRefusal(w, &toolRefusal{Code: CodeCoachRequest, Field: "setup_reads", Msg: strings.Replace(msg, "nothing was reused", "nothing was asked for", 1)})
			return
		}
	}
	app, err := p.App(r.Context(), toolkit)
	if errors.Is(err, connector.ErrNotSetUp) {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	platform := p.Platform()
	if app.Slug != toolkit || !catalogHTTPS(platform.URL) || label(platform.Name) == "" {
		writeErr(w, http.StatusServiceUnavailable, "the catalog provider is not configured")
		return
	}
	// An app the provider can sign people in to by itself is set up on the
	// owner's pick, once; one that needs our own developer credentials waits
	// for an operator (kiff/planque#87).
	onDemand := false
	switch app.Setup {
	case connector.SetupNeedsSetup:
		writeErr(w, http.StatusConflict, "This app needs setting up first. Ask tafs to enable it.")
		return
	case connector.SetupOnDemand:
		if app, err = s.setUpApp(r.Context(), p, providerID, tenant, app); err != nil {
			switch {
			case errors.Is(err, errAllowance):
				writeErr(w, http.StatusTooManyRequests, "You've set up "+strconv.Itoa(onDemandADay)+" new apps today. Try again tomorrow.")
			case errors.Is(err, errSettingUp):
				writeErr(w, http.StatusServiceUnavailable, "This app is being set up. Try again in a moment.")
			default:
				// The provider's cause, kept here: the person reads only that it can't be set up.
				s.log().WarnContext(r.Context(), "app set-up failed", append([]any{slog.String("toolkit", toolkit)}, errAttrs(err)...)...)
				writeErr(w, http.StatusServiceUnavailable, "This app can't be set up right now. Try again later.")
			}
			return
		}
		onDemand = true
	case connector.SetupReady:
		// A sign-in set up on an owner's pick, whenever: every grant on it is on demand.
		held, ok, err := s.setUpOf(r.Context(), providerID, toolkit)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		onDemand = ok && held.AuthConfig != "" && held.AuthConfig == app.AuthConfig
	}
	conn := &ConnectorRequest{Provider: providerID, Toolkit: toolkit, Title: label(app.Name), AuthConfig: app.AuthConfig, AuthScheme: app.AuthScheme}
	{
		// The narrowest sign-in for the taf's tools (gap 5 of kiff/tafs#476).
		// The Card stays the boundary: a taf calls only the tools its Card
		// grants, whatever the scopes. So when the provider can't narrow the
		// sign-in, or the account's set-ups for the day are used, it asks for
		// the app's usual access, and says so.
		if len(ask.Tools) > 0 {
			conn.AskedTools = slices.Clone(ask.Tools)
		}
		budget := connector.Allowance{
			Take:     func(ctx context.Context) error { return s.takeAllowance(ctx, tenant) },
			GiveBack: func(ctx context.Context) { s.giveBackAllowance(ctx, tenant) },
		}
		scoped, err := p.Scope(r.Context(), app, ask.Tools, budget)
		// The usual sign-in would ask for personal data the taf doesn't use,
		// and none without it can be set up now: nothing is asked (the owner,
		// 14 Nov: "very intrusive"). It isn't the usual sign-in instead.
		if errors.Is(err, connector.ErrPersonal) {
			s.log().WarnContext(r.Context(), "sign-in not set up without personal data", append([]any{slog.String("toolkit", toolkit)}, errAttrs(err)...)...)
			if errors.Is(err, errAllowance) {
				writeErr(w, http.StatusTooManyRequests, "You've set up "+strconv.Itoa(onDemandADay)+" new apps today, and "+label(app.Name)+" can't be connected without asking for personal data this taf doesn't use. Try again tomorrow.")
				return
			}
			writeErr(w, http.StatusServiceUnavailable, label(app.Name)+" can't be connected right now without asking for personal data this taf doesn't use. Try again later.")
			return
		}
		if err == nil {
			conn.AuthConfig, conn.Scopes = scoped.AuthConfig, scoped.Scopes
			// Wide: the app's usual access less personal data, still more
			// than the tools use, and said so; it covers the app's tools as
			// the usual one does.
			conn.UsualAccess = scoped.Wide
		} else {
			conn.UsualAccess = true
			if !errors.Is(err, connector.ErrUnscoped) {
				s.log().WarnContext(r.Context(), "sign-in not narrowed", append([]any{slog.String("toolkit", toolkit)}, errAttrs(err)...)...)
			}
		}
	}
	// The very sign-in that stands: asked again it would bring nothing, so it's taken up as it is.
	if usual != nil && usual.Request.Connector.sameSignIn(conn) && takeUp(usual) {
		return
	}
	id := "grt_" + oauth.Random(12)
	g := &Grant{ID: id, Tenant: tenant, Status: StatusPending, VendorName: label(app.Name), OnDemand: onDemand, AskedIn: ask.Session,
		Request: Request{Version: "planque.grant.v1", Grant: id, Tenant: tenant, Server: platform.URL, SignInAt: platform.URL,
			Agent: ask.Agent, AgentName: ask.AgentName, Tools: []ToolRequest{}, AskedBy: me.AgentID, CreatedAt: s.now().UTC().Format(time.RFC3339), Kind: "connector",
			CatalogEntry: r.PathValue("entry"), Connector: conn,
			API: &APIRequest{URL: platform.URL, Base: platform.URL, SourceKind: "connector"}},
		Audience: s.BaseURL + "/mcp/" + url.PathEscape(tenant) + "/" + id}
	if g.Request.AskedBy == "" {
		g.Request.AskedBy = askedByAccountKey
	}
	g.says(saidAsked)
	g.Digest, err = digest(g.Request)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g.event(s.now(), "connection requested")
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"grant": s.view(r, g), "needs_key": false})
}

// takeUpSignIn makes a taf's connection on held's sign-in, with no browser and no second sign-in, and says whether it
// answered the request: not where the sign-in can't be used now.
func (s *Server) takeUpSignIn(w http.ResponseWriter, r *http.Request, tenant string, me kiff.Me, agent, agentName, session string, held *Grant, setupReads []string) bool {
	// Checked with the provider first: one that doesn't answer ACTIVE now, or can't be checked, isn't
	// reused (fail closed), and the owner is asked to sign in, never told "no second sign-in" over a
	// sign-in the vendor no longer takes. One the provider says is gone is marked so (sign in again).
	if err := s.checkConnector(r.Context(), held); err != nil {
		s.log().WarnContext(r.Context(), "held sign-in not reused", append([]any{slog.String("grant", held.ID)}, errAttrs(err)...)...)
		if errors.Is(err, connector.ErrAccount) {
			s.signInRefused(r.Context(), held, vendorName(held)+" no longer accepts this sign-in")
		}
		return false
	}
	// Setup's reads asked with it are kept on the new grant, each one
	// the app lists as a read, and join the taf's tools when they're
	// chosen (keptSetupReads): one the app doesn't list, or that
	// isn't a read, is refused here, never dropped.
	reads, msg, err := s.reuseSetupReads(r.Context(), tenant, held.Request.Connector.Provider, held.Request.Connector.Toolkit, setupReads)
	if err != nil {
		s.fail(w, r, err)
		return true
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return true
	}
	s.reuseConnector(w, r, tenant, me, agent, agentName, session, false, held, true, reads...)
	return true
}

func (s *Server) approveConnector(w http.ResponseWriter, r *http.Request, sr signedRequest, g *Grant) {
	p, err := s.provider(g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if g.SignedIn && g.Status == StatusPending {
		if err := s.checkConnector(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
		if g.Request.Connector.Account != g.Connector.Account || len(g.Request.Connector.Tools) == 0 {
			writeErr(w, http.StatusConflict, "choose the connection's concrete tools before approving")
			return
		}
		if g.Connected != nil {
			if s.managedClosed(g) {
				writeErr(w, http.StatusForbidden, errAppClosed)
				return
			}
			err = s.addTools(r.Context(), g, sr.approval)
		} else {
			// A new connection: only to an app the published list names now.
			if !s.managedOK(w, g.Tenant, g.Request.Connector.Toolkit) {
				return
			}
			a := sr.approval
			g.Approval = &a
			g.event(s.now(), "tools approved "+a.Who())
			err = s.connect(r.Context(), g, "")
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	// A sign-in under way that never came back to the app: the approving
	// device asks again, and planque asks the provider (kiff/planque#87).
	if g.Connector != nil && (!g.SignedIn || g.Reconnect) && (g.Status == StatusApproved || g.Status == StatusSignedIn) {
		if !s.managedOK(w, g.Tenant, g.Request.Connector.Toolkit) {
			return
		}
		s.resumeConnectorSignIn(w, r, sr, g, p)
		return
	}
	// Signed out (the vendor no longer takes its sign-in): Sign in again on the
	// connection itself. A new sign-in for this same grant, which keeps its
	// tools, its registration in KIFF and the taf's Card; confirmed only on the
	// same vendor account (reconnectConnector).
	if g.Connector != nil && g.Status == StatusNeedsReconnect {
		prev := g.signedOutOf()
		// The provider shows no vendor id, only the account's name: with no
		// name kept, no new sign-in could be shown to be the same account.
		if prev.AccountName == "" {
			s.log().InfoContext(r.Context(), "sign in again refused: no account name kept", slog.String("grant", g.ID))
			s.fail(w, r, reconnectRefusal(r, g, errAccountUnknown, ""))
			return
		}
		g.Reconnect, g.ReconnectName, g.Reason = true, prev.AccountName, ""
		s.startConnectorSignIn(w, r, sr.approval, g, p, "a new sign-in was approved "+sr.approval.Who()+" to reconnect")
		return
	}
	// A replacement account always needs a fresh grant and tool approval.
	// Never swap accounts underneath an already approved profile.
	if g.Connector != nil {
		writeErr(w, http.StatusConflict, "this connection already has a sign-in; finish it or disconnect and request a new grant")
		return
	}
	// A grant asked before the app left the published list (or before the
	// list) starts no sign-in at the platform now.
	if !s.managedOK(w, g.Tenant, g.Request.Connector.Toolkit) {
		return
	}
	s.startConnectorSignIn(w, r, sr.approval, g, p, "sign-in approved "+sr.approval.Who())
}

// startConnectorSignIn opens a sign-in at the provider for g and answers
// with its link, for the approving device: g waits approved until the
// sign-in's deadline. app_name is the app the owner signs in to, as people
// name it ("Google Sheets"), so the app's card says that and never the
// provider's host the link goes through. It says whether it did; when not, it answered why.
func (s *Server) startConnectorSignIn(w http.ResponseWriter, r *http.Request, a Approval, g *Grant, p connector.Provider, what string) bool {
	if s.AppReturn == "" {
		writeErr(w, http.StatusServiceUnavailable, "sign-in confirmation is not configured")
		return false
	}
	state := oauth.Random(24)
	exp := s.now().Add(signInTTL)
	if err := putDoc(r.Context(), s.KV, store.Item{PK: pkSignIn(state), SK: "-", TTL: exp.Unix()}, pendingSignIn{Tenant: g.Tenant, Grant: g.ID, Expires: exp}, store.Cond{NotExists: true}); err != nil {
		s.fail(w, r, err)
		return false
	}
	id := s.connectorIdentity(g)
	// Each attempt names its connection afresh: the provider keeps a name
	// once a link is made, so an attempt that failed after that point must
	// not block the next one.
	auth, err := p.Authorize(r.Context(), id, g.ID+"_"+oauth.Random(6), s.BaseURL+"/connectors/callback?state="+url.QueryEscape(state))
	if err != nil {
		_, _, _ = s.KV.Delete(r.Context(), pkSignIn(state), "-")
		s.fail(w, r, err)
		return false
	}
	if g.Reconnect {
		g.keepSignedOut()
	}
	g.Connector = &ConnectorState{User: id.User, Session: auth.Session, Account: auth.Account}
	g.Approval, g.Status = &a, StatusApproved
	g.HeldUntil = exp.UTC()
	g.Account, g.ConfirmHash, g.ConfirmBy = "", "", time.Time{}
	askedWordsBack(g)
	g.event(s.now(), what)
	if err := s.saveGrant(r.Context(), g); err != nil {
		_, _ = p.Revoke(r.Context(), id, auth.Account)
		s.fail(w, r, err)
		return false
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": g.statusSaid(), "sign_in_url": auth.URL, "app_name": s.appName(g), "expires_at": exp.UTC()})
	return true
}

// resumeConnectorSignIn answers the approving device asking again about a
// sign-in under way: the provider's redirect never reached the callback
// (its page, or the browser closing first), or the callback's never reached
// the app (kiff/planque#87). The code goes to that device only over words
// it signed that name the account the provider says the sign-in is in, as
// for a vendor's own sign-in: never on the device alone, which would hand a
// sign-in finished with someone else's account to whoever approves again.
//   - Signed in at the provider while approved: planque finishes it as the
//     callback does, naming the account in the words, and answers 409
//     words_changed with no code and no link: the app reads the words again,
//     and the owner's next approval of them gets the code.
//   - Signed in here, those exact words approved before confirm_by: a new
//     code (the old one no longer confirms).
//   - Anything else (no account named, other words, not signed in at the
//     provider): the unfinished sign-in is revoked at the provider and a
//     new link given for this same grant.
//
// Another device is refused, and nothing changes, but where the sign-in was opened by a tap of the same person's: it starts
// again on the device they're on (goesOnElsewhere).
func (s *Server) resumeConnectorSignIn(w http.ResponseWriter, r *http.Request, sr signedRequest, g *Grant, p connector.Provider) {
	if g.goesOnElsewhere(sr.approval) {
		s.restartConnectorSignIn(w, r, sr, g, p, "sign-in started again "+sr.approval.Who()+", on another device of theirs")
		return
	}
	if g.Approval == nil || !g.Approval.SameSigner(sr.approval) {
		if g.sameSubjectElsewhere(sr.approval) {
			s.signInAgainHere(w, r, sr, g, p)
			return
		}
		writeWorded(w, http.StatusForbidden, CodeSignInByAnother, "this connection's sign-in was started by someone else: only they finish it, or it's removed and connected again; nothing changed",
			words.SignInByAnotherIn(askedLang(r, g)))
		return
	}
	text := sr.approval.Text
	if g.Status == StatusSignedIn {
		if accountLabel(g) != "" && text != "" && text == namesAccount(g, sr.approval.Lang) && s.now().Before(g.ConfirmBy) {
			code := oauth.Random(24)
			sum := sha256.Sum256([]byte(code))
			g.ConfirmHash = hex.EncodeToString(sum[:])
			g.event(s.now(), "the approving device approved again before confirming, naming the account "+accountLabel(g)+": the sign-in was kept, with a new code for that device")
			if err := s.saveGrant(r.Context(), g); err != nil {
				s.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"status": g.Status, "account": accountLabel(g), "confirm": code, "confirm_by": g.ConfirmBy})
			return
		}
		s.restartConnectorSignIn(w, r, sr, g, p, "an unconfirmed sign-in was revoked "+sr.approval.Who()+": the words approved didn't name its account")
		return
	}
	err := s.checkConnector(r.Context(), g)
	switch {
	case err == nil && accountLabel(g) == "":
		// The provider names no account: nothing for the owner to see and
		// approve, so no resume.
		s.restartConnectorSignIn(w, r, sr, g, p, "sign-in started again "+sr.approval.Who()+": the provider named no account for the first")
	case err == nil:
		if _, _, err := s.signedInConnector(r.Context(), g, "signed in, as the provider says, to the account "+accountLabel(g)+": its sign-in page never came back; the words now name that account, for the approving device to approve again"); err != nil {
			s.fail(w, r, err)
			return
		}
		s.fail(w, r, apiCoded{apiError{http.StatusConflict, "the sign-in finished, to the account " + accountLabel(g) + ": the words now name that account, so read them again and approve them to confirm"}, CodeWordsChanged, ""})
	case errors.Is(err, connector.ErrAccount):
		s.restartConnectorSignIn(w, r, sr, g, p, "sign-in started again "+sr.approval.Who()+": the first never finished")
	default:
		// The provider couldn't say: nothing changed, and asking again later can.
		s.fail(w, r, err)
	}
}

// CodeWordsChanged: a re-approval found the sign-in finished, and the words
// now name its account; the app reads them again, and the next approval of
// them confirms.
const CodeWordsChanged = "words_changed"

// restartConnectorSignIn gives the approving device a new link for this
// same grant and revokes the unfinished sign-in at the provider, so no
// account it made stays live there unbound.
func (s *Server) restartConnectorSignIn(w http.ResponseWriter, r *http.Request, sr signedRequest, g *Grant, p connector.Provider, what string) {
	old := *g.Connector
	if !s.startConnectorSignIn(w, r, sr.approval, g, p, what) {
		return
	}
	if old.Account != "" && old.Account != g.Connector.Account {
		if _, err := p.Revoke(r.Context(), s.connectorIdentity(g), old.Account); err != nil {
			s.log().WarnContext(r.Context(), "unfinished sign-in not revoked", append([]any{slog.String("grant", g.ID)}, errAttrs(err)...)...)
		}
	}
}

// CodeSignInByAnother: a yes on a connection whose unfinished sign-in another person started; it names nobody.
const CodeSignInByAnother = "sign_in_by_another"

// sameSubjectElsewhere says that a, a yes signed by a device KIFF verified (never a tap, which takes no signature's place), is
// the same person's as the one that started g's
// unfinished sign-in, on another device of theirs. The person is KIFF's record of each signing device, never the request's.
func (g *Grant) sameSubjectElsewhere(a Approval) bool {
	return g.Approval != nil && g.Approval.Subject != "" && a.Subject == g.Approval.Subject && a.DeviceID != "" && !a.Tap && !g.Approval.SameSigner(a)
}

// signInAgainHere ends g's unfinished sign-in, started on another device of the same person's, and starts this device's own:
// in planque first, so the first link connects nothing from here on (SignInsAfter, cancelledBefore), and at the provider,
// before this device's link is given. The grant moves by its version, so a callback of the first link that lands at the same
// moment either finished before (and this yes meets a sign-in that's no longer unfinished) or is refused after.
func (s *Server) signInAgainHere(w http.ResponseWriter, r *http.Request, sr signedRequest, g *Grant, p connector.Provider) {
	old := *g.Connector
	// Ended in planque first, by the grant's version: a callback of the first link saved since makes this save fail, and
	// nothing is revoked or started; one that lands after is refused (cancelledBefore).
	g.SignInsAfter = s.now().UTC()
	g.event(s.now(), "the unfinished sign-in started "+g.Approval.Who()+" was ended "+sr.approval.Who()+", who started their own")
	if err := s.saveGrant(r.Context(), g); err != nil {
		if errors.Is(err, store.ErrCondition) {
			writeErr(w, http.StatusConflict, "this connection changed meanwhile: read it again")
			return
		}
		s.fail(w, r, err)
		return
	}
	if old.Account != "" {
		if _, err := p.Revoke(r.Context(), s.connectorIdentity(g), old.Account); err != nil {
			s.log().WarnContext(r.Context(), "unfinished sign-in not revoked", append([]any{slog.String("grant", g.ID)}, errAttrs(err)...)...)
		}
	}
	s.startConnectorSignIn(w, r, sr.approval, g, p, "sign-in started again "+sr.approval.Who()+", on another device of theirs")
}

// errNoAppReturn: planque has no app to send a finished sign-in's code to.
var errNoAppReturn = errors.New("sign-in confirmation is not configured")

// signedInConnector finishes g's sign-in as the provider's redirect does:
// the account is the grant's, and only the approving device may confirm it,
// with the code, by ConfirmBy. It answers the app's return link carrying the
// code, and the code.
func (s *Server) signedInConnector(ctx context.Context, g *Grant, what string) (*url.URL, string, error) {
	u, err := url.Parse(s.AppReturn)
	if err != nil || u.Scheme == "" {
		return nil, "", errNoAppReturn
	}
	code := oauth.Random(24)
	sum := sha256.Sum256([]byte(code))
	g.Account, g.ConfirmHash, g.ConfirmBy = g.Connector.Account, hex.EncodeToString(sum[:]), s.now().Add(signInTTL).UTC()
	g.Status = StatusSignedIn
	// From here the words the phone signs name the account the provider
	// says this sign-in is in, so a resume covers it (resumeConnectorSignIn).
	nameAccountInWords(g)
	g.HeldUntil = time.Time{}
	g.event(s.now(), what)
	if err := s.saveGrant(ctx, g); err != nil {
		return nil, "", err
	}
	q := u.Query()
	q.Set("tenant", g.Tenant)
	q.Set("grant", g.ID)
	q.Set("confirm", code)
	u.RawQuery = q.Encode()
	return u, code, nil
}

func (s *Server) connectorCallback(w http.ResponseWriter, r *http.Request) {
	// A person's browser lands here, so every answer is a page in their
	// language, as the vendor sign-in's callback answers: never JSON.
	state := r.URL.Query().Get("state")
	if state == "" {
		lang, l := speech(r, nil)
		s.page(w, lang, http.StatusBadRequest, l.NotConnected, l.MissingState)
		return
	}
	it, ok, err := s.KV.Delete(r.Context(), pkSignIn(state), "-")
	if err != nil {
		s.failPage(w, r, nil, err)
		return
	}
	var pending pendingSignIn
	if !ok {
		s.spentLink(w, r, state)
		return
	}
	if json.Unmarshal(it.Doc, &pending) != nil || !s.now().Before(pending.Expires) {
		lang, l := speech(r, nil)
		s.page(w, lang, http.StatusBadRequest, l.NotConnected, l.LinkUnknown)
		return
	}
	s.keepUsedLink(r.Context(), state, pending)
	g, err := s.loadGrant(r.Context(), pending.Tenant, pending.Grant)
	if err != nil {
		s.failPage(w, r, nil, err)
		return
	}
	lang, l := speech(r, g)
	if g.Request.Connector == nil || g.Status != StatusApproved {
		s.page(w, lang, http.StatusConflict, l.NotConnected, l.LinkUsed)
		return
	}
	if cancelledBefore(g, pending) {
		s.callbackRefused(r, g.ID, "cancelled")
		s.page(w, lang, http.StatusConflict, l.NotConnected, l.LinkUsed)
		return
	}
	// Callback parameters never choose an account or establish authentication.
	// No active account for this sign-in: it was cancelled or not finished at
	// the provider, and nothing was granted.
	if err := s.checkConnector(r.Context(), g); errors.Is(err, connector.ErrAccount) {
		g.event(s.now(), "the provider sign-in was not completed")
		_ = s.saveGrant(r.Context(), g)
		s.page(w, lang, http.StatusBadRequest, l.NotConnected, l.NotCompleted(vendorName(g)))
		return
	} else if err != nil {
		s.failPage(w, r, g, err)
		return
	}
	u, _, err := s.signedInConnector(r.Context(), g, "signed in; waiting for the approving device to confirm")
	if errors.Is(err, errNoAppReturn) {
		s.page(w, lang, http.StatusServiceUnavailable, l.NotConnected, l.CantConfirm)
		return
	}
	if err != nil {
		s.failPage(w, r, g, err)
		return
	}
	s.returnToApp(w, r, lang, l, g.Approval, vendorName(g), u)
}

func (s *Server) connectorTools(ctx context.Context, g *Grant) ([]mcpTool, mcp.Server, error) {
	_, err := s.provider(g)
	if err != nil {
		return nil, mcp.Server{}, err
	}
	if err := s.checkConnector(ctx, g); err != nil {
		return nil, mcp.Server{}, err
	}
	definitions := g.Request.Connector.Tools
	if len(g.Request.Tools) == 0 {
		return nil, mcp.Server{Name: g.VendorName}, nil
	}
	listed := make([]mcpTool, 0, len(definitions))
	aliases := map[string]bool{}
	for _, t := range definitions {
		if t.Validate() != nil || t.Toolkit != g.Request.Connector.Toolkit || aliases[t.Alias()] {
			return nil, mcp.Server{}, connector.ErrDefinition
		}
		aliases[t.Alias()] = true
		// The mark KIFF gave at approval (markReads): KIFF classes the tool again at connect, on its rules as they stand.
		annotations, _ := json.Marshal(map[string]bool{"readOnlyHint": t.ReadOnly})
		listed = append(listed, mcpTool{Name: t.Alias(), Title: label(t.Name), Description: t.Description, InputSchema: t.InputSchema, Annotations: annotations})
	}
	return listed, mcp.Server{Name: g.VendorName}, nil
}

// Tool discovery pages are separate records. A catalog with thousands of
// actions never makes a grant exceed the store's per-item size limit.
// reuseSetupReads are the Setup reads a request on a held sign-in asked
// for, as the app lists them, or why one can't be: each must be one of the
// app's tools and a read (16 Dec: a reuse dropped Coach's read of the
// boards with no word, so KIFF had no Card for it).
func (s *Server) reuseSetupReads(ctx context.Context, tenant, providerID, toolkit string, asked []string) ([]connector.Tool, string, error) {
	var slugs []string
	for _, t := range asked {
		if t = strings.ToUpper(strings.TrimSpace(t)); !slices.Contains(slugs, t) {
			slugs = append(slugs, t)
		}
	}
	if len(slugs) == 0 {
		return nil, "", nil
	}
	slices.Sort(slugs)
	definitions, err := s.toolDefinitions(ctx, tenant, providerID, toolkit, slugs)
	if err != nil {
		return nil, "", err
	}
	reads := make([]connector.Tool, 0, len(slugs))
	for _, slug := range slugs {
		d, ok := definitions[slug]
		switch {
		case !ok:
			return nil, "setup_reads names the app's own reads: it lists no tool named " + slug + ", so nothing was reused; ask for the reads its catalog lists", nil
		case !d.ReadOnly:
			return nil, "setup_reads is only for a read: " + slug + " isn't one, so nothing was reused", nil
		}
		reads = append(reads, d)
	}
	return reads, "", nil
}

// keptSetupReads marks, among the taf's tools chosen on a reused sign-in,
// the Setup reads asked with it (Request.SetupReads): the owner approves
// them once, with the taf's tools, and that approval asks KIFF for Setup's
// read Card (setupReads). A kept read left out of the tools is refused with
// its name, never dropped: the request names it, with the rest, in its
// profile.
func keptSetupReads(toolkit string, tools []ToolRequest, slugs []string) *toolRefusal {
	var missing []string
	for _, slug := range slugs {
		alias := connector.Tool{Toolkit: toolkit, Slug: slug}.Alias()
		i := slices.IndexFunc(tools, func(t ToolRequest) bool { return connectorToolName(toolkit, t.Tool) == alias })
		if i < 0 {
			missing = append(missing, slug)
			continue
		}
		tools[i].ReadOnly, tools[i].SetupReads = true, true
	}
	if len(missing) > 0 {
		return &toolRefusal{Code: refSetupReadsLeftOut, Field: "tools", Want: "the Setup reads asked with the reused sign-in, among the taf's tools",
			Msg: "this connection reused a sign-in with Setup's reads " + strings.Join(missing, ", ") + ": add them to the taf's tools, marked setup_reads, so the owner approves them with its Card"}
	}
	return nil
}

func connectorToolKey(g *Grant, alias string) string { return "CONNECTOR#" + g.ID + "#" + alias }
func (s *Server) connectorCatalog(w http.ResponseWriter, r *http.Request, g *Grant) {
	if !g.SignedIn || g.Status == StatusFailed || g.Status == StatusDisconnected {
		writeErr(w, http.StatusConflict, "confirm this connection before reading its tool catalog")
		return
	}
	if err := s.checkConnector(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	p, err := s.provider(g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page, err := p.Tools(r.Context(), g.Request.Connector.Toolkit, r.URL.Query().Get("cursor"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tools := make([]CatalogTool, 0, len(page.Items))
	// A tool the sign-in's scopes don't let run is never offered: it's
	// listed apart, with why, so the taf's Card never grants it.
	type unusable struct {
		Name  string `json:"name"`
		Slug  string `json:"slug,omitempty"`
		Title string `json:"title"`
		Why   string `json:"why"`
	}
	unusables := []unusable{}
	granted := grantedScopes(g)
	// Read-only only where KIFF classes it a read (markReads), as listed and as kept; none listed without its answer.
	classes, answered := s.markReads(r.Context(), g.Tenant, page.Items)
	if !answered {
		s.fail(w, r, errNoKIFFClasses)
		return
	}
	for i, t := range page.Items {
		if t.Validate() != nil || t.Toolkit != g.Request.Connector.Toolkit {
			s.fail(w, r, connector.ErrDefinition)
			return
		}
		// Kept either way, so a tool chosen that it can't run is refused with why.
		if err := putDoc(r.Context(), s.KV, store.Item{PK: tenantPK(g.Tenant), SK: connectorToolKey(g, t.Alias()), TTL: s.now().Add(holdTTL).Unix()}, t, store.Cond{}); err != nil {
			s.fail(w, r, err)
			return
		}
		if !t.Covered(granted) {
			unusables = append(unusables, unusable{Name: t.Alias(), Slug: t.Slug, Title: label(t.Name), Why: uncoveredWords(g, t)})
			continue
		}
		tools = append(tools, CatalogTool{Name: t.Alias(), Slug: t.Slug, Title: label(t.Name), Description: t.Description, InputSchema: t.InputSchema, ReadOnly: t.ReadOnly, Returns: returnsOf(t.Output), RunsWith: classes[i].RunsWith, ToolKind: toolKindOf(classes[i])})
	}
	writeJSON(w, http.StatusOK, map[string]any{"grant": g.ID, "server": g.Request.Server, "account": g.Account, "tools": tools, "unusable": unusables, "next_cursor": page.Next, "skipped": page.Skipped})
}

// connectorToolName is a managed app's tool as planque names it: a name
// from its catalog as it is, or its provider's slug (GMAIL_FETCH_EMAILS, as
// its guide and a search give it) as the name the catalog lists it by.
func connectorToolName(toolkit, name string) string {
	if strings.HasPrefix(name, "connector_") || !connectorTool.MatchString(name) {
		return name
	}
	return connector.Tool{Toolkit: toolkit, Slug: strings.ToUpper(name)}.Alias()
}

// chosenDefinitions are the app's definitions of the tools asked, by the name planque gives each: as its catalog kept them for
// this connection, and for the rest as the provider lists them now, kept the same way. planque reads what it lacks by itself,
// so whoever asks needs no look at the catalog first. asked is each tool as its asker named it, in the same order: one the app
// doesn't list is refused by that name, with every other one like it, beside the definitions of the rest.
func (s *Server) chosenDefinitions(ctx context.Context, g *Grant, tools []ToolRequest, asked []string) (map[string]connector.Tool, *toolRefusal, error) {
	toolkit := g.Request.Connector.Toolkit
	out, missing := map[string]connector.Tool{}, map[string]bool{}
	for _, ask := range tools {
		var d connector.Tool
		_, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), connectorToolKey(g, ask.Tool), &d)
		if err != nil && !errors.Is(err, errNotFound) {
			return nil, nil, err
		}
		if err != nil || d.Alias() != ask.Tool || d.Toolkit != toolkit {
			missing[ask.Tool] = true
			continue
		}
		out[ask.Tool] = d
	}
	if len(missing) == 0 {
		return out, nil, nil
	}
	p, err := s.provider(g)
	if err != nil {
		return nil, nil, err
	}
	var read []connector.Tool
	take := func(page connector.Page[connector.Tool]) {
		for _, d := range page.Items {
			if missing[d.Alias()] && d.Toolkit == toolkit && d.Validate() == nil {
				read = append(read, d)
				delete(missing, d.Alias())
			}
		}
	}
	// By its slug a tool is read in one request, however many the app has; by planque's own name for it, from the app's list.
	whole := true // nothing the app lists was left unread, or was read and couldn't be used
	var slugs []string
	for i, ask := range tools {
		if slug := strings.ToUpper(asked[i]); missing[ask.Tool] && slug != "" && (connector.Tool{Toolkit: toolkit, Slug: slug}).Alias() == ask.Tool && !slices.Contains(slugs, slug) {
			slugs = append(slugs, slug)
		}
	}
	byList := len(missing) > len(slugs)
	if len(slugs) > 0 {
		page, err := p.ToolsNamed(ctx, toolkit, slugs)
		if err != nil {
			return nil, nil, err
		}
		take(page)
		whole = page.Skipped == 0
	}
	for cursor, pages := "", 0; byList && len(missing) > 0; pages++ {
		if pages == definitionPages {
			whole = false
			break
		}
		page, err := p.Tools(ctx, toolkit, cursor)
		if err != nil {
			return nil, nil, err
		}
		take(page)
		whole = whole && page.Skipped == 0
		if cursor = page.Next; cursor == "" {
			break
		}
	}
	// Read-only only where KIFF classes it a read (markReads), as the catalog lists and keeps it; none chosen without its answer.
	if _, answered := s.markReads(ctx, g.Tenant, read); !answered {
		return nil, nil, errNoKIFFClasses
	}
	for _, d := range read {
		if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: connectorToolKey(g, d.Alias()), TTL: s.now().Add(holdTTL).Unix()}, d, store.Cond{}); err != nil {
			return nil, nil, err
		}
		out[d.Alias()] = d
	}
	var unknown []string
	for i, ask := range tools {
		if _, ok := out[ask.Tool]; !ok && !slices.Contains(unknown, asked[i]) {
			unknown = append(unknown, asked[i])
		}
	}
	if len(unknown) > 0 {
		// That the app hasn't got it is said only of a list that was read whole.
		why := vendorName(g) + " lists no tool named " + strings.Join(unknown, ", ") + ": choose from its catalog, by a tool's name or slug as it stands there"
		if !whole {
			why = "planque found no definition it can use at " + vendorName(g) + " for " + strings.Join(unknown, ", ") + ": ask for it by its slug, as a search gives it, or choose another tool"
		}
		return out, &toolRefusal{Code: CodeCoachRequest, Field: "tool", Msg: why}, nil
	}
	return out, nil, nil
}

// definitionPages is the most pages of an app's tools read for the definitions of the few a taf asks.
const definitionPages = 10

// selectConnectorTools reads the definitions of tools into g's catalog, and says everything that keeps them from being asked
// for by what their app says of them. The error is a state of the connection, or a read that failed.
func (s *Server) selectConnectorTools(ctx context.Context, g *Grant, tools []ToolRequest, asked []string) (*toolRefusal, error) {
	if err := s.checkConnector(ctx, g); err != nil {
		return nil, err
	}
	var refused faults
	definitions, unlisted, err := s.chosenDefinitions(ctx, g, tools, asked)
	if err != nil {
		return nil, err
	}
	refused.add(unlisted)
	g.Catalog = nil
	g.Connector.Tools = nil
	for _, t := range tools {
		definition, ok := definitions[t.Tool]
		if !ok {
			continue
		}
		if !definition.Covered(grantedScopes(g)) {
			return nil, apiError{http.StatusConflict, uncoveredWords(g, definition) + ": choose the tools its catalog offers"}
		}
		// What KIFF scopes the Card on is checked against the vendor's schema here, as the API-key path does, not
		// first at approve: there it failed after the owner's fingerprint, as "could not complete" (a Moneybird
		// administration_id, an integer, 21 Nov).
		refused.add(resourceOutsideSchema(t, definition.InputSchema))
		g.Connector.Tools = append(g.Connector.Tools, definition)
		g.Catalog = append(g.Catalog, CatalogTool{Name: t.Tool, Slug: definition.Slug, Title: label(definition.Name), Description: definition.Description, InputSchema: definition.InputSchema, ReadOnly: definition.ReadOnly})
	}
	return refused.refusal(), nil
}

func bindConnectorTools(g *Grant, requested []ToolRequest) error {
	if g.Connector == nil {
		return connector.ErrAccount
	}
	definitions := make([]connector.Tool, 0, len(requested))
	seen := map[string]bool{}
	for _, ask := range requested {
		if seen[ask.Tool] {
			continue
		}
		seen[ask.Tool] = true
		var found *connector.Tool
		for _, existing := range g.Tools {
			if existing.Tool == ask.Tool && existing.Connector != nil {
				copy := *existing.Connector
				found = &copy
				break
			}
		}
		if found == nil {
			for _, candidate := range g.Connector.Tools {
				if candidate.Alias() == ask.Tool {
					copy := candidate
					found = &copy
					break
				}
			}
		}
		if found == nil || found.Validate() != nil || found.Toolkit != g.Request.Connector.Toolkit {
			return connector.ErrDefinition
		}
		// A sign-in narrowed to the tools the taf asked for serves only those.
		if c := g.Request.Connector; len(c.Scopes) > 0 && !c.UsualAccess && !slices.Contains(c.AskedTools, found.Slug) {
			return errOutsideSignIn(c.Title, found.Name)
		}
		// Nor one its scopes don't let run: the Card would grant a tool the vendor refuses.
		if !found.Covered(grantedScopes(g)) {
			return apiError{http.StatusConflict, uncoveredWords(g, *found) + ": choose the tools its catalog offers"}
		}
		definitions = append(definitions, *found)
	}
	raw, err := json.Marshal(definitions)
	if err != nil {
		return err
	}
	if len(raw) > 64<<10 {
		return apiError{http.StatusBadRequest, "the selected tool definitions exceed 64 KB; select fewer actions"}
	}
	g.Connector.Tools = nil
	g.Request.Connector.Tools = definitions
	g.Request.Connector.Account = g.Connector.Account
	b, err := json.Marshal(definitions)
	if err != nil {
		return err
	}
	g.Request.API.Digest, err = jcs.SHA256(b)
	return err
}

func (s *Server) callConnector(ctx context.Context, g *Grant, t GrantedTool, args json.RawMessage, live func() bool) (string, map[string]any) {
	if g.signingInAgain() {
		// The person said yes to a new sign-in, and it isn't done: signed out still, whichever account that one is in.
		return OpNotSent, refusal(CodeSignedOut, signedOutErr(g).Error())
	}
	p, err := s.provider(g)
	if err != nil || t.Connector == nil || g.Connector == nil || g.Request.Connector.Account != g.Connector.Account || g.Connector.User != s.connectorIdentity(g).User || g.Connector.Revocation != nil && g.Connector.Revocation.Disabled {
		return OpNotSent, refusal(CodeConnectionDown, "Not sent: the approved connector definition or account is unavailable.")
	}
	// A sign-in marked never to be used isn't called, by any grant on its
	// account; its state can't be read, so nothing is sent either.
	never, err := s.neverUsedAccounts(ctx, g.Tenant)
	if err != nil {
		return OpNotSent, refusal(CodeConnectionDown, "Not sent: planque couldn't read whether this sign-in may be used.")
	}
	if never[g.Connector.Account] {
		return OpNotSent, refusal(CodeSignedOut, "Not sent: this sign-in is marked never to be used. Sign in again with the account meant for this taf.")
	}
	// The app was taken off the published list: a connection made while it was on is closed.
	if s.managedClosed(g) {
		return OpNotSent, refusal(CodeAppClosed, errAppClosed)
	}
	result, err := p.Execute(ctx, s.connectorIdentity(g), g.Request.Connector.Account, *t.Connector, args, live)
	end := endingOf(ctx)
	if err == nil && result.Refused && result.Status == http.StatusUnauthorized {
		// The vendor refused the access while the provider still calls the sign-in active. A 401 ran nothing, and
		// the provider holds and renews that access, so the call is made once more, the account read again first,
		// before every connection on the sign-in ends for good. Outlook, 17 Dec: renewed two hours after its
		// sign-in, then refused four hours later with Graph's generic "AuthenticationException", which an expired
		// token also gets. Refused again, it ends, as before. The vendor's words are logged both times.
		s.log().InfoContext(ctx, "vendor refused the access: one more try", slog.String("grant", g.ID), slog.String("vendor_said", end.out.words(result.Reason)))
		result, err = p.Execute(ctx, s.connectorIdentity(g), g.Request.Connector.Account, *t.Connector, args, live)
	}
	if changed := new(connector.ChangedError); errors.As(err, &changed) {
		// The provider's definition of an approved tool was read and changed:
		// the grant is paused until the owner approves it again
		// (kiff/planque#71). A definition that couldn't be read or checked
		// (ErrDefinition alone) pauses nothing: it's "Not sent" below.
		_, why := s.pauseGrant(ctx, g, t.Name, pauseChanged, changed.Field, vendorName(g)+" changed "+t.Name+" since you approved it")
		return OpNotSent, refusal(CodeOperationChanged, "Not sent: "+why+".")
	}
	if errors.Is(err, connector.ErrAccount) {
		// The provider says the sign-in isn't active now (expired, revoked): every connection on it signs in again.
		s.signInRefused(ctx, g, vendorName(g)+" no longer accepts this sign-in")
	}
	if err != nil {
		// Every error here is before the provider ran the action: a refusal
		// with its code, so KIFF never reads it as the vendor's.
		code := CodeConnectionDown
		switch {
		case errors.Is(err, connector.ErrPermit):
			code = CodePermitExpired
		case errors.Is(err, connector.ErrDefinition):
			code = CodeDefinitionUnread
		case errors.Is(err, connector.ErrAccount):
			code = CodeSignedOut // the provider says the sign-in isn't active: the owner signs in again
		case errors.Is(err, connector.ErrUnavailable):
			code = CodeVendorUnreachable
		}
		return OpNotSent, refusal(code, "Not sent: "+err.Error())
	}
	s.noteAccount(ctx, g, result)
	end.status = result.Status
	end.signedOut = result.Refused && result.Status == http.StatusUnauthorized
	if result.Refused && result.Status == http.StatusUnauthorized {
		// The vendor refused the sign-in itself (401) behind a status the provider still calls active: an
		// access its refresh can't renew. Every connection on that sign-in signs in again, and it's never reused.
		// The person reads plain words; the vendor's own body stays in the log.
		s.log().WarnContext(ctx, "vendor refused the sign-in", slog.String("grant", g.ID), slog.String("vendor_said", end.out.words(result.Reason)))
		s.signInRefused(ctx, g, vendorName(g)+" no longer accepts this sign-in")
		end.refused = saidNo(result)
		return OpDone, toolResult(signInExpiredWords(vendorName(g)), true)
	}
	if result.Refused && result.Status == http.StatusForbidden && insufficientScopes(result.Reason) {
		// The vendor refused for too little access on a sign-in planque believed covered the tool: its scopes are
		// unknown from now on, on every connection of that account, and it's never reused for a tool that writes.
		s.scopesRefused(ctx, g)
		return OpDone, toolResult(tooLittleAccess(vendorName(g), result, *t.Connector), true)
	}
	if result.Unknown {
		return OpUnknown, answerLost("The connector did not return a confirmed result" + providerSaid(result) + ". This operation will not be sent again.")
	}
	if result.Refused {
		words := refusedWords(vendorName(g), result) + " No claim is made about whether an effect occurred."
		if !result.ByVendor {
			end.none = CodeServiceRefused
			return OpDone, toolResult(words, true)
		}
		end.refused = saidNo(result)
		return OpDone, toolResult(words, true)
	}
	if result.Withheld {
		s.log().WarnContext(ctx, "answer withheld: its file's link couldn't be taken out", slog.String("grant", g.ID), slog.String("tool", t.Connector.Slug))
		end.none = CodeAnswerWithheld
		return OpDone, unreadAnswer(vendorName(g))
	}
	// What an answer holds that lets its reader in leaves it on its way out (way_out.go), so one that can't be read isn't passed on.
	end.out.was.args = args
	if !end.out.reads(result.Data) {
		s.log().WarnContext(ctx, "answer withheld: its links couldn't be taken out", slog.String("grant", g.ID), slog.String("tool", t.Connector.Slug))
		end.none = CodeAnswerWithheld
		return OpDone, toolResult(vendorName(g)+" answered, but planque couldn't read the answer to take out the links it holds, so it isn't passed on. Nothing was changed; try the read again.", true)
	}
	return OpDone, withFile(toolResult(string(result.Data), false), result.File)
}

// saidNo is a managed app's refusal, for refusedByApp. Whether the service read the app's answer whole isn't known, so it
// never proves that nothing happened (contract.AppRefused.NothingHappened).
func saidNo(r connector.Result) *appsNo {
	return &appsNo{contract.AppRefused{Status: r.SaidStatus}, r.Code}
}

// refusedWords says who refused a connector call and why, so the taf can
// tell the owner: the vendor's own answer ("Stripe refused it: No such
// invoice: 'in_1'.") or the connection provider's ("The connection provider
// refused it (it answered 403): …"). planque's own refusals are "Not sent: …" and
// KIFF's never reach here, so the three read apart.
func refusedWords(vendor string, r connector.Result) string {
	if r.ByVendor {
		// Its status as KIFF's gateway reads one ("answered 403"), when the
		// provider passed it on: a refused key, or a missing item, and so what
		// the owner can do about it (kiff/tafs#476, gap 10).
		said := ""
		if r.Status != 0 {
			said = fmt.Sprintf(" (it answered %d)", r.Status)
		}
		if r.Reason == "" {
			return vendor + " refused it" + said + " and gave no reason."
		}
		return vendor + " refused it" + said + ": " + sentence(r.Reason)
	}
	return "The connection provider refused it" + providerSaid(r) + "."
}

// providerSaid is the provider's status and reason, when it gave them, in
// the form KIFF's gateway reads a status from ("answered 403").
func providerSaid(r connector.Result) string {
	out := ""
	if r.Status != 0 {
		out = fmt.Sprintf(" (it answered %d)", r.Status)
	}
	if r.Reason != "" {
		out += ": " + strings.TrimRight(r.Reason, ".")
	}
	return out
}

func sentence(s string) string {
	if strings.HasSuffix(s, ".") || strings.HasSuffix(s, "…") {
		return s
	}
	return s + "."
}

func (s *Server) revokeConnector(ctx context.Context, g *Grant) error {
	triggerErr := s.stopTriggers(ctx, g)
	if g.Connector == nil {
		return triggerErr
	}
	if g.Connector.Revocation != nil && g.Connector.Revocation.Disabled {
		return triggerErr
	}
	p, err := s.provider(g)
	if err != nil {
		return errors.Join(triggerErr, err)
	}
	if g.Connector.User != s.connectorIdentity(g).User {
		return errors.Join(triggerErr, connector.ErrAccount)
	}
	receipt, err := p.Revoke(ctx, s.connectorIdentity(g), g.Connector.Account)
	if err != nil {
		return errors.Join(triggerErr, err)
	}
	g.Connector.Revocation = &receipt
	if !receipt.Disabled {
		return errors.New("the connector did not confirm that access was disabled")
	}
	return triggerErr
}

// holdsSignIn says whether g holds a connector sign-in another taf may
// reuse: the owner's sign-in, confirmed on the phone, on an account at the
// provider, and g either connected or its tools still waiting for the
// owner's approval within their day (16 Dec: the owner signed in for one taf,
// went to the next before approving, and was asked to sign in again). The
// next taf's tools still need their own approval; the provider is asked
// that the account is active before it's reused.
func (g *Grant) holdsSignIn(now time.Time) bool {
	if !g.SignedIn || g.Connector == nil || g.Connector.Account == "" {
		return false
	}
	switch g.Status {
	case StatusConnected:
		return true
	case StatusListed, StatusPending:
		return g.HeldUntil.IsZero() || now.Before(g.HeldUntil)
	}
	return false
}

// signInHasScopes says whether c's sign-in carries scopes, so its usual
// access may be less than a tool needs: OAuth 2, or a scheme not kept.
// Any other (OAuth 1, an API key, a basic sign-in) is the account's whole
// access at the app.
func signInHasScopes(c *ConnectorRequest) bool {
	return c.AuthScheme == "" || c.AuthScheme == "OAUTH2"
}

// sameSignIn says a new sign-in, as asked, would be c's own: the same sign-in
// set up at the provider, of the same kind, for the app's usual access as c's
// is. Nothing more could come of it.
func (c *ConnectorRequest) sameSignIn(asked *ConnectorRequest) bool {
	return asked.UsualAccess && asked.AuthConfig != "" && c.AuthConfig == asked.AuthConfig && c.AuthScheme == asked.AuthScheme
}

// scopeWords is what the sign-in asks the vendor for, when the taf named its
// tools (gap 5 of kiff/tafs#476): only what they need, or, when that couldn't
// be narrowed, more, said with why. Nothing otherwise. The tools aren't named
// here: the asked ones are the provider's names ("Fetch message by thread
// id"), and the actions to approve come next, by the titles the taf gives them.
func scopeWords(w words.Approval, c *ConnectorRequest) string {
	if c == nil || len(c.AskedTools) == 0 || c.Title == "" {
		return ""
	}
	if c.UsualAccess {
		return fmt.Sprintf(w.MoreAccessF, c.Title)
	}
	return fmt.Sprintf(w.OnlyWhatItUsesF, c.Title)
}

// checkAskedTools says what's wrong with the tools a connection is asked for
// with, or "": each a provider's tool name, at most MaxAskedTools, each once.
func checkAskedTools(tools []string) string {
	if len(tools) > MaxAskedTools {
		return "tools names at most " + strconv.Itoa(MaxAskedTools) + " of the app's tools"
	}
	for i, t := range tools {
		if !connectorTool.MatchString(t) || slices.Contains(tools[:i], t) {
			return "tools are the app's tools as the tools search names them (its slug), each once"
		}
	}
	return ""
}

// connectorTool is a provider's tool slug.
var connectorTool = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_]{0,127}$`)

// legacySignInThenChoose ends the words of a grant made before titles, as
// they were signed.
const legacySignInThenChoose = " Sign in and confirm on this device, then choose the actions to approve. No actions are granted yet."

// connectorText is what the owner reads and signs for a managed connection.
// A grant made with the app's title names the app and the taf in a person's
// words, and no connection provider; one made before keeps the words it was
// signed with.
func connectorText(w words.Approval, q Request) string { return connectorTextSaid(w, q, false) }

// connectorTextSaid is connectorText; reusedSaid: the words before it
// already say the sign-in is reused (the account's line, "no second
// sign-in"), so a reused sign-in's own sentence doesn't say it twice.
func connectorTextSaid(w words.Approval, q Request, reusedSaid bool) string {
	c := q.Connector
	if c.Title == "" {
		// Made before titles: kept as signed, for the agent it was asked
		// for, in the English it was signed in.
		text := "Connect " + c.Toolkit + " through " + c.Provider + " for " + q.Agent + ". This connection provider holds the vendor credentials."
		if len(q.Tools) == 0 {
			return text + legacySignInThenChoose
		}
		text += " Use only connected account " + c.Account + ". Approve these exact versioned actions:"
		for _, t := range c.Tools {
			text += " " + t.Name + " (" + t.Slug + ", " + t.Version + ")."
		}
		return text
	}
	taf := tafWords(w, q)
	text := fmt.Sprintf(w.ConnectTitledF, c.Title, taf)
	if q.Reuse != "" {
		// Another taf's sign-in, reused: no second sign-in or key (kiff/tafs#476, gap 2),
		// said once (14 Nov: the owner's card said "no second sign-in" twice).
		if !reusedSaid {
			text = fmt.Sprintf(w.ConnectReusedF, c.Title, taf)
		}
		// Nothing more is asked of the app: the held sign-in's own tools, or a
		// wider ask, aren't this taf's, so they're never listed as if they were.
		if len(q.Tools) == 0 {
			return text + w.ReusedNext
		}
	} else {
		text += scopeWords(w, c)
	}
	if q.Reuse == "" {
		switch c.AuthScheme {
		case "API_KEY":
			text = fmt.Sprintf(w.EnterKeyF, c.Title, taf) + scopeWords(w, c)
		case "BEARER_TOKEN":
			text = fmt.Sprintf(w.EnterTokenF, c.Title, taf) + scopeWords(w, c)
		}
	}
	if len(q.Tools) == 0 {
		return text + w.SignInThenChoose
	}
	// Each action is named as people name it (kiff/tafs#476): its exact version
	// is in the request the phone signs.
	text += fmt.Sprintf(w.OnlyYourAccountF, c.Title)
	// Each action by the title the taf's request gives it, in the owner's
	// words, the same the card's own lines use: one list, from one source.
	// A definition with no matching titled tool keeps the provider's name.
	for i, t := range c.Tools {
		name := t.Name
		if i < len(q.Tools) && q.Tools[i].Tool == t.Alias() && strings.TrimSpace(q.Tools[i].Title) != "" {
			name = label(q.Tools[i].Title)
		}
		text += " " + name + "."
	}
	return text + setupReadWords(w, setupReadTitles(q))
}

// heldSignIn is the account's grant to the provider's app that holds a
// sign-in (holdsSignIn) covering the tools asked, the latest asked if
// several, or nil. usual is the latest passed over for one reason alone: it's
// the app's usual access, and a tool asked writes. Whoever asks for a new
// sign-in instead takes it up where that would be the same one (sameSignIn). A
// sign-in narrowed to some tools covers only those: asked with none, a
// narrowed one isn't reused, since what the taf needs isn't known. Its
// scopes granted, when known, must let each tool asked run.
//
// The live index only finds the candidates: it's eventually consistent, so
// a grant just disconnected or narrowed may still read there as it was.
// Each candidate is read again from its own record, and checked as that.
func (s *Server) heldSignIn(ctx context.Context, tenant, providerID, toolkit string, asked []string, named, person string) (best, usual *Grant, err error) {
	items, err := s.liveGrants(ctx, tenant)
	if err != nil {
		return nil, nil, err
	}
	never, err := s.neverUsedAccounts(ctx, tenant)
	if err != nil {
		return nil, nil, err
	}
	accounts := map[string]bool{}
	var definitions map[string]connector.Tool
	for _, it := range items {
		var g Grant
		if json.Unmarshal(it.Doc, &g) != nil {
			continue
		}
		if c := g.Request.Connector; c == nil || c.Provider != providerID || c.Toolkit != toolkit {
			continue
		}
		// Only the grant named, when one is.
		if named != "" && g.ID != named {
			continue
		}
		current, ok, err := s.KV.Get(ctx, tenantPK(tenant), skGrant(g.ID))
		if err != nil {
			return nil, nil, err
		}
		g = Grant{}
		if !ok || json.Unmarshal(current.Doc, &g) != nil || g.Tenant != tenant {
			continue
		}
		c := g.Request.Connector
		if c == nil || c.Provider != providerID || c.Toolkit != toolkit || !g.holdsSignIn(s.now()) {
			continue
		}
		// Somebody else's on the account isn't used for this person's taf, nor said to be there.
		if g.isSomebodyElses(person) {
			continue
		}
		// A sign-in marked never to be used is never reused, by any grant on
		// its account.
		if never[g.Connector.Account] {
			continue
		}
		// Every account held at the app counts, before the checks below pick
		// the candidate: a second account whose sign-in doesn't cover the
		// tools asked still means planque mustn't pick between them.
		accounts[g.Connector.Account] = true
		if !(c.UsualAccess || len(c.AskedTools) == 0) {
			if len(asked) == 0 || slices.ContainsFunc(asked, func(t string) bool { return !slices.Contains(c.AskedTools, t) }) {
				continue
			}
		}
		// A sign-in whose scopes aren't known to be what the vendor granted (the
		// app's usual access, the provider reporting its auth config's scopes
		// rather than the vendor's grant, or a call the vendor refused for too
		// little access) isn't trusted for a tool that writes: a new sign-in is
		// asked for up front, never "no second sign-in" and then a refusal
		// (20 Nov, Google Calendar: a read sign-in reused to create an event),
		// but where a new one would be this very one (usual).
		// An app whose sign-in carries no scopes (Trello's OAuth 1, an API
		// key) has one access, the account's: its usual access covers a write
		// as a new sign-in would (16 Dec: a second Trello account for one person).
		untrusted := c.UsualAccess && signInHasScopes(c) || g.Connector.ScopesRefused
		// What the vendor granted, when known, must let each tool asked run:
		// a sign-in granted less isn't reused for a tool it can't serve.
		if len(asked) > 0 && (untrusted || len(g.Connector.Granted) > 0) {
			if definitions == nil {
				if definitions, err = s.toolDefinitions(ctx, tenant, providerID, toolkit, asked); err != nil {
					return nil, nil, err
				}
			}
			short, writes := false, false
			for _, slug := range asked {
				d, ok := definitions[slug]
				short = short || !ok || len(g.Connector.Granted) > 0 && !g.Connector.ScopesRefused && !d.Covered(g.Connector.Granted)
				writes = writes || !d.ReadOnly
			}
			if short {
				continue
			}
			if untrusted && writes {
				if !g.Connector.ScopesRefused && (usual == nil || g.Request.CreatedAt > usual.Request.CreatedAt) {
					usual = &g
				}
				continue
			}
		}
		if best == nil || g.Request.CreatedAt > best.Request.CreatedAt {
			best = &g
		}
	}
	// Sign-ins to two or more accounts at the app, none named: planque
	// doesn't pick one, since the latest may be an account the taf isn't
	// meant for. A new sign-in is asked for, where the owner picks the
	// account at the app itself.
	if len(accounts) > 1 {
		s.log().WarnContext(ctx, "held sign-in not reused: sign-ins to more than one account", slog.String("tenant", tenant), slog.String("toolkit", toolkit), slog.Int("accounts", len(accounts)))
		return nil, nil, nil
	}
	return best, usual, nil
}

// neverUsedAccounts are the accounts at the provider behind tenant's grants
// marked never to be used (NeverUse): any grant on one of them is refused,
// not only the grant marked.
func (s *Server) neverUsedAccounts(ctx context.Context, tenant string) (map[string]bool, error) {
	out := map[string]bool{}
	for id := range s.NeverUse {
		var g Grant
		if _, err := getDoc(ctx, s.KV, tenantPK(tenant), skGrant(id), &g); errors.Is(err, errNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		if g.Tenant == tenant && g.Connector != nil && g.Connector.Account != "" {
			out[g.Connector.Account] = true
		}
	}
	return out, nil
}

// NeverUseFrom reads PLANQUE_NEVER_USE: "grants:<id>[,<id>]", the grants
// whose sign-ins are never used, by any grant on the same account at the
// app (one no taf is meant to reach); empty, none.
func NeverUseFrom(v string) (map[string]bool, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return map[string]bool{}, nil
	}
	list, ok := strings.CutPrefix(v, "grants:")
	if !ok {
		return nil, errors.New("PLANQUE_NEVER_USE must be grants:<id>[,<id>]")
	}
	out := map[string]bool{}
	for _, id := range strings.Split(list, ",") {
		id = strings.TrimSpace(id)
		if !neverUseGrantRe.MatchString(id) {
			return nil, fmt.Errorf("PLANQUE_NEVER_USE: %q isn't a grant id", id)
		}
		out[id] = true
	}
	return out, nil
}

var neverUseGrantRe = regexp.MustCompile(`^grt_[A-Za-z0-9_-]{16}$`)

// toolDefinitions are the provider's definitions of the app's tools named,
// by slug, read from its tool list (at most ten pages); one it doesn't list
// is left out. Each is read-only only where KIFF classes it a read.
func (s *Server) toolDefinitions(ctx context.Context, tenant, providerID, toolkit string, slugs []string) (map[string]connector.Tool, error) {
	out, err := s.providerDefinitions(ctx, tenant, providerID, toolkit, slugs)
	if err != nil {
		return nil, err
	}
	// Read-only only where KIFF classes it a read (markReads); none served without its answer.
	defs := slices.Collect(maps.Values(out))
	if _, answered := s.markReads(ctx, tenant, defs); !answered {
		return nil, errNoKIFFClasses
	}
	for _, d := range defs {
		out[d.Slug] = d
	}
	return out, nil
}

// providerDefinitions are toolDefinitions as the provider lists them, with
// its own read-only tag: for planque's own calls, never a taf's.
func (s *Server) providerDefinitions(ctx context.Context, tenant, providerID, toolkit string, slugs []string) (map[string]connector.Tool, error) {
	p := s.connectorFor(providerID, tenant)
	if p == nil {
		return nil, connector.ErrUnavailable
	}
	out := map[string]connector.Tool{}
	cursor := ""
	for range 10 {
		page, err := p.Tools(ctx, toolkit, cursor)
		if err != nil {
			return nil, err
		}
		for _, t := range page.Items {
			if slices.Contains(slugs, t.Slug) && t.Toolkit == toolkit {
				out[t.Slug] = t
			}
		}
		if len(out) == len(slugs) || page.Next == "" {
			break
		}
		cursor = page.Next
	}
	return out, nil
}

// insufficientScopes says a vendor's reason for a 403 is "too little access":
// Google's "Request had insufficient authentication scopes", or its reason
// code insufficientPermissions.
func insufficientScopes(reason string) bool {
	r := strings.ToLower(reason)
	return strings.Contains(r, "insufficient") && (strings.Contains(r, "scope") || strings.Contains(r, "permission"))
}

// scopesRefused marks every connected grant on g's provider account (on g's
// account) ScopesRefused. Best effort, as signInRefused: a grant that can't be
// saved stays as it was, and the next refused call marks it again.
func (s *Server) scopesRefused(ctx context.Context, g *Grant) {
	if g.Connector == nil || g.Connector.Account == "" {
		return
	}
	items, err := s.KV.Query(ctx, tenantPK(g.Tenant), "GRANT#")
	if err != nil {
		s.log().WarnContext(ctx, "scopes refused: the account's connections couldn't be read", slog.String("grant", g.ID), logerr.Err(err))
		return
	}
	for _, it := range items {
		var seen Grant
		if json.Unmarshal(it.Doc, &seen) != nil || seen.Connector == nil || seen.Connector.Account != g.Connector.Account || seen.Connector.ScopesRefused {
			continue
		}
		// Loaded afresh, with the version it's saved against.
		other, err := s.loadGrant(ctx, g.Tenant, seen.ID)
		if err == nil && other.Connector != nil {
			other.Connector.ScopesRefused = true
			err = s.saveGrant(ctx, other)
		}
		if err != nil && !errors.Is(err, store.ErrCondition) {
			s.log().WarnContext(ctx, "scopes refused: a connection wasn't marked", slog.String("grant", seen.ID), logerr.Err(err))
		}
	}
	g.Connector.ScopesRefused = true
}

// signInRefused marks every connected grant on g's managed sign-in (the same
// provider account, on g's account) signed out: the owner signs in again,
// Connect apps says so instead of "Connected", the held sign-in is never
// reused, and KIFF is told, as for a vendor that refused a refresh. Best
// effort: a grant that can't be saved stays as it was, for the next call.
func (s *Server) signInRefused(ctx context.Context, g *Grant, why string) {
	if g.Connector == nil || g.Connector.Account == "" {
		return
	}
	items, err := s.KV.Query(ctx, tenantPK(g.Tenant), "GRANT#")
	if err != nil {
		s.log().WarnContext(ctx, "sign-in refused: the account's connections couldn't be read", slog.String("grant", g.ID), logerr.Err(err))
		return
	}
	for _, it := range items {
		var other Grant
		if json.Unmarshal(it.Doc, &other) != nil || other.Connector == nil || other.Connector.Account != g.Connector.Account || other.Status != StatusConnected {
			continue
		}
		// signOut answers the signed-out error the caller returns even when it marked the grant: only another error
		// means it wasn't (the 21 Nov log read "wasn't marked" for two grants that were).
		var so signedOutError
		if err := s.signOut(ctx, &other, why, CauseRefreshRefused); err != nil && !errors.As(err, &so) {
			s.log().WarnContext(ctx, "sign-in refused: a connection wasn't marked", slog.String("grant", other.ID), logerr.Err(err))
		}
	}
}

// errOtherAccount: a reconnect's sign-in was to another vendor account.
var errOtherAccount = apiError{http.StatusConflict, "that sign-in is to another account than this connection's: sign in again to the same account, or remove access and connect the other one"}

// errAccountUnknown: a reconnect whose account can't be compared, because
// the provider showed no name for this connection's account or the new one.
var errAccountUnknown = apiError{http.StatusConflict, "this sign-in can't be shown to be on this connection's own account, so it can't sign in again here: remove access and connect the app again"}

// reconnectConnector finishes a signed-out managed connection's new sign-in,
// once the approving device confirmed it: only on the same vendor account,
// the grant is bound to the new provider account and connected again, with
// its tools, its registration in KIFF and the taf's Card as they were.
// Fail closed: the provider shows no vendor id, only the account's name, so
// a sign-in whose name is missing (or was never kept for this connection)
// is refused like another account's. Refused, that sign-in is revoked and
// the connection waits signed out.
// Codes the apps act on, for a refused new sign-in on a signed-out connection.
const (
	CodeOtherAccount   = "other_account"
	CodeAccountUnknown = "account_unknown"
)

// reconnectRefusal is a refused reconnect as the owner's app reads it: a
// code, and words in the owner's language naming the account to sign in
// with, the connection's own (theirs, kept on the grant). signedAs is the
// account the refused sign-in was to, when the provider named it.
func reconnectRefusal(r *http.Request, g *Grant, why error, signedAs string) error {
	lang := "en"
	if r != nil {
		lang = words.Pick("", r.Header.Get("Accept-Language"))
	}
	c := words.Connection(lang)
	// The account to use is only ever the one kept for this connection when
	// it was signed out, never the refused sign-in's.
	app, want := vendorName(g), label(g.ReconnectName)
	switch {
	case why == errAccountUnknown && want == "":
		return apiCoded{errAccountUnknown, CodeAccountUnknown, fmt.Sprintf(c.CantSignInAgainF, app, app)}
	case label(signedAs) != "":
		return apiCoded{errOtherAccount, CodeOtherAccount, fmt.Sprintf(c.OtherAccountF, app, label(signedAs), want)}
	}
	return apiCoded{errAccountUnknown, CodeAccountUnknown, fmt.Sprintf(c.OtherAccountAnyF, app, want)}
}

// cantSignInAgain is the refusal of a sign-in again whose name matched but whose account's id or login didn't show it to
// be the same account: no name can tell its person which account to use, so they're told to remove access and connect
// the app again, in their language. The code says which it was.
func cantSignInAgain(r *http.Request, g *Grant, why error) error {
	lang := "en"
	if r != nil {
		lang = words.Pick("", r.Header.Get("Accept-Language"))
	}
	code, e := CodeAccountUnknown, errAccountUnknown
	if why == errOtherAccount {
		code, e = CodeOtherAccount, errOtherAccount
	}
	app := vendorName(g)
	return apiCoded{e, code, fmt.Sprintf(words.Connection(lang).CantSignInAgainF, app, app)}
}

// connectFreshConnector starts a new sign-in for a signed-out managed
// connection whose account can't be compared, because its name was never
// kept: "sign in again" is refused for it before any sign-in. The new
// sign-in isn't held to the old account, so it is offered only where no
// comparison could have been made; a connection that has its account's name
// signs in again on that account, never on another. Confirmed
// (freshConnector), it connects this grant and every signed-out one on the
// old account.
func (s *Server) connectFreshConnector(w http.ResponseWriter, r *http.Request, sr signedRequest, g *Grant, moves []freshMove) {
	was := g.signedOutOf()
	switch {
	case g.Request.Connector == nil:
		writeErr(w, http.StatusConflict, "only an app that signs in through a connection provider signs in fresh")
		return
	case g.Status != StatusNeedsReconnect || was == nil || was.Account == "":
		writeErr(w, http.StatusConflict, "this connection is "+g.Status+": there is no signed-out sign-in to replace")
		return
	case !freshOnly(g):
		writeErr(w, http.StatusConflict, "this connection's account is known: sign in again to that account, or remove access and connect the other one")
		return
	}
	p, err := s.provider(g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.managedOK(w, g.Tenant, g.Request.Connector.Toolkit) {
		return
	}
	from := was.Account
	g.Reconnect, g.ReconnectName, g.FreshFrom, g.Reason = true, "", from, ""
	g.FreshList = nil
	for _, m := range moves {
		g.FreshList = append(g.FreshList, m.ID)
	}
	if !s.startConnectorSignIn(w, r, sr.approval, g, p, "a fresh sign-in was approved "+sr.approval.Who()+" to connect again") {
		g.Reconnect, g.FreshFrom, g.FreshList = false, "", nil
	}
}

// freshConnector confirms a connect-fresh sign-in: g is connected again on
// the new sign-in with the tools it had, in KIFF as they were, and so is
// every other signed-out connection of the tenant that was on the same old
// provider account, each with its own tools, registration and Card as they
// were, where it's the same person's who signed this yes and the new sign-in
// covers its tools by the check an ordinary reuse makes (heldSignIn). It
// answers their ids, g's first. A connection that can't be saved, that's
// somebody else's, or that the new sign-in covers less stays signed out, for
// its own sign-in.
func (s *Server) freshConnector(r *http.Request, g *Grant) ([]string, error) {
	ctx := r.Context()
	from, given := g.FreshFrom, g.FreshList
	g.Request.Connector.Account = g.Connector.Account
	var err error
	if g.Digest, err = digest(g.Request); err != nil {
		return nil, err
	}
	g.Status, g.Reconnect, g.FreshFrom, g.ReconnectName, g.Reason, g.HeldUntil = StatusConnected, false, "", "", "", time.Time{}
	g.FreshList = nil
	g.SignedOutAt, g.SignedOutCause = time.Time{}, ""
	g.signedInAgain()
	g.event(s.now(), "connected again on a fresh sign-in with the same tools and Card")
	if err := s.saveGrant(ctx, g); err != nil {
		return nil, err
	}
	s.toldAgain(ctx, g)
	ids := []string{g.ID}
	items, err := s.KV.Query(ctx, tenantPK(g.Tenant), "GRANT#")
	if err != nil {
		s.log().WarnContext(ctx, "fresh sign-in: the account's other connections couldn't be read", slog.String("grant", g.ID), logerr.Err(err))
		return ids, nil
	}
	// Whose yes it was: only their own connections go over with it. Where that isn't known, none does.
	person := ""
	if g.Approval != nil {
		person = g.Approval.Subject
	}
	// And only those its yes was given for: one signed out since was on no list its person saw.
	onOld := func(o *Grant) bool {
		return movesFresh(g, o, from, person) && (len(given) == 0 || slices.Contains(given, o.ID))
	}
	for _, it := range items {
		var seen Grant
		if json.Unmarshal(it.Doc, &seen) != nil || !onOld(&seen) {
			continue
		}
		// Read again, for its version: a grant someone else just changed isn't moved.
		o, err := s.loadGrant(ctx, g.Tenant, seen.ID)
		if err != nil || !onOld(o) {
			continue
		}
		if !s.joinsAgain(ctx, o, g, person) {
			o.event(s.now(), "not moved to the fresh sign-in of "+g.ID+": it covers less than this connection's tools; it signs in again by itself")
			if err := s.saveGrant(ctx, o); err != nil {
				s.log().WarnContext(ctx, "fresh sign-in: a connection it covers less wasn't marked", slog.String("grant", o.ID), logerr.Err(err))
			}
			continue
		}
		o.Connector = &ConnectorState{User: g.Connector.User, Session: g.Connector.Session, Account: g.Connector.Account, Tools: o.Connector.Tools,
			AccountName: g.Connector.AccountName, VendorAccount: g.Connector.VendorAccount, Granted: g.Connector.Granted, Mode: g.Connector.Mode,
			ModeSeenAt: g.Connector.ModeSeenAt}
		o.Request.Connector.Account = g.Connector.Account
		if o.Digest, err = digest(o.Request); err != nil {
			s.log().WarnContext(ctx, "fresh sign-in: a connection wasn't moved", slog.String("grant", o.ID), logerr.Err(err))
			continue
		}
		o.Status, o.Reason, o.HeldUntil, o.SignedOutAt, o.SignedOutCause = StatusConnected, "", time.Time{}, time.Time{}, ""
		o.event(s.now(), "connected again on the fresh sign-in of "+g.ID+": its tools are as they were")
		if err := s.saveGrant(ctx, o); err != nil {
			s.log().WarnContext(ctx, "fresh sign-in: a connection wasn't moved", slog.String("grant", o.ID), logerr.Err(err))
			continue
		}
		ids = append(ids, o.ID)
	}
	// The others it moved are told by the pass, round again for them, not here: the sign-in waits on no more writes to KIFF,
	// and a call of theirs before it goes as before (pinsTaken), telling KIFF itself.
	if len(ids) > 1 {
		s.passAgain(ctx)
	}
	return ids, nil
}

// movesFresh says o goes over with g's fresh sign-in from the provider account from, signed by person: another signed-out
// connection with no sign-in of its own under way, of the same app and provider, on that account with no name kept, and that
// person's own. Whether the new sign-in covers its tools is asked once it's made (freshConnector).
func movesFresh(g, o *Grant, from, person string) bool {
	return o.ID != g.ID && o.Status == StatusNeedsReconnect && !o.Reconnect && o.Request.Connector != nil && o.Connector != nil &&
		o.Connector.Account == from && o.Connector.AccountName == "" && o.Request.Connector.Provider == g.Request.Connector.Provider &&
		o.Request.Connector.Toolkit == g.Request.Connector.Toolkit && isTheirs(o, person)
}

// freshMove is one connection a fresh yes would bring back, and the taf that uses it ("" for none).
type freshMove struct {
	ID  string `json:"id"`
	Taf string `json:"taf"`
}

// CodeFreshListChanged: the connections a fresh yes brings back aren't the list it signed.
const CodeFreshListChanged = "fresh_list_changed"

// CodeFreshListUnsigned: the connections a fresh yes would bring back couldn't be read, and the yes names no list it was
// shown (Server.FreshListSigned), so it can't be said to be this connection alone: nothing was granted, try again.
const CodeFreshListUnsigned = "fresh_list_unsigned"

// CodeFreshListNeedsUpdate: a fresh yes that would bring back other connections names no list it was shown, which only
// an app from before the signed list sends (Server.FreshListSigned): its person updates the app, then says yes again.
const CodeFreshListNeedsUpdate = "fresh_list_needs_update"

// freshMovesSHA256 is the hash a fresh yes signs of the connections it brings back: sha256, in lowercase hex, of each one's
// id, a tab, its taf's name and a line break, in the list's order, as UTF-8. A taf's name is a label, which holds no control
// character, so no tab or line break of one can stand for another entry. Every phone writes it so, from the list it drew
// (testdata/fresh-moves.json).
func freshMovesSHA256(moves []freshMove) string {
	h := sha256.New()
	for _, m := range moves {
		h.Write([]byte(m.ID + "\t" + m.Taf + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// freshMovesFor are the connections g's fresh yes would bring back, g first: its person's own, by movesFresh. A read that
// fails gives g alone, which is what moves for certain.
func (s *Server) freshMovesFor(ctx context.Context, g *Grant) []freshMove {
	out, _ := s.freshMovesRead(ctx, g)
	return out
}

// freshMovesRead is freshMovesFor with the error of a list that couldn't be read: then only g itself, as a view shows
// it, and a yes that rests on the list is refused.
func (s *Server) freshMovesRead(ctx context.Context, g *Grant) ([]freshMove, error) {
	out := []freshMove{{ID: g.ID, Taf: label(g.Request.AgentName)}}
	was := g.signedOutOf()
	if was == nil {
		return out, nil
	}
	items, err := s.KV.Query(ctx, tenantPK(g.Tenant), "GRANT#")
	if err != nil {
		return out, err
	}
	for _, it := range items {
		var o Grant
		if json.Unmarshal(it.Doc, &o) != nil || !movesFresh(g, &o, was.Account, g.signedInBy()) {
			continue
		}
		out = append(out, freshMove{ID: o.ID, Taf: label(o.Request.AgentName)})
	}
	return out, nil
}

func (s *Server) reconnectConnector(r *http.Request, g *Grant) error {
	ctx := r.Context()
	refused := error(nil)
	by := accountGo
	byID := false // refused by the account's id or login after the names matched: no name tells the person which to use
	switch {
	case g.ReconnectName == "" || g.Connector.AccountName == "":
		refused = errAccountUnknown
	case !strings.EqualFold(g.Connector.AccountName, g.ReconnectName):
		// Without regard to case: a name now comes from a vendor's own answer
		// ("Carolina@kiff.dev" for "carolina@kiff.dev" is the same account).
		refused = errOtherAccount
	default:
		// A name alike isn't the same account: where the app's read tells its accounts apart, that decides, with the switch
		// on or off. One that can't be shown either way is held for its person's yes only once phones draw that yes
		// (Server.FreshLanded); until then it's not reconnected, and its person connects the app again.
		switch by = sameAccountBy(g); {
		case by == accountByName && s.FreshLanded:
			// No yes can bind to a name, which two accounts can share: as a fresh sign-in whose account can't be named
			// (holdFresh), nothing moves, and its person connects the app again.
			by, refused, byID = accountNone, errAccountUnknown, true
		case by == accountByName:
			by = accountGo
		case by == accountOther:
			refused, byID = errOtherAccount, true
		case by == accountNone, by == accountAsk && !s.FreshLanded:
			refused, byID = errAccountUnknown, true
		}
	}
	if refused != nil {
		// Said to the owner with a code and their words, and logged: never a
		// refusal the app can only read as "it changed". The log names the
		// grant and the code, never an account.
		answer := reconnectRefusal(r, g, refused, g.Connector.AccountName)
		if byID {
			answer = cantSignInAgain(r, g, refused)
		}
		code := CodeAccountUnknown
		if refused == errOtherAccount {
			code = CodeOtherAccount
		}
		s.log().InfoContext(ctx, "sign in again refused", slog.String("grant", g.ID), slog.String("code", code))
		if p, err := s.provider(g); err == nil {
			if _, err := p.Revoke(ctx, s.connectorIdentity(g), g.Connector.Account); err != nil {
				s.log().WarnContext(ctx, "reconnect refused: its sign-in not revoked", append([]any{slog.String("grant", g.ID)}, errAttrs(err)...)...)
			}
		}
		g.backToSignedOut()
		g.event(s.now(), "the new sign-in couldn't be shown to be on this connection's account; not reconnected")
		if err := s.saveGrant(ctx, g); err != nil {
			return err
		}
		return answer
	}
	if by == accountAsk {
		return s.holdSame(ctx, g)
	}
	return s.signedInAgainOn(ctx, g)
}

// signedInAgainOn connects g again on the sign-in it was just given, with the same tools and Card: its account was shown
// to be the one it had, or its person said yes over it (connectLanded).
func (s *Server) signedInAgainOn(ctx context.Context, g *Grant) error {
	g.Request.Connector.Account = g.Connector.Account
	var err error
	if g.Digest, err = digest(g.Request); err != nil {
		return err
	}
	g.Status, g.Reconnect, g.ReconnectName, g.Reason, g.HeldUntil = StatusConnected, false, "", "", time.Time{}
	g.SignedOutAt, g.SignedOutCause = time.Time{}, ""
	g.signedInAgain()
	g.event(s.now(), "signed in again on "+g.Connector.AccountName+": connected with the same tools and Card")
	if err := s.saveGrant(ctx, g); err != nil {
		return err
	}
	s.toldAgain(ctx, g)
	return nil
}

// tooLittleAccess is what a call refused for its sign-in's access says: who refused it and why, the access it lacks where
// the app names it, and where its person gives it. Nothing is told as done.
func tooLittleAccess(vendor string, r connector.Result, t connector.Tool) string {
	needs := ""
	if len(t.Scopes) > 0 {
		needs = " (" + strings.Join(t.Scopes, " or ") + ")"
	}
	return refusedWords(vendor, r) + " This taf's sign-in to " + vendor + " doesn't have the access that " + label(t.Name) + " needs" + needs +
		". Don't say it was done. Its person asks Coach to connect " + vendor + " to this taf again, and signs in there once more, giving that access."
}

// signInExpiredWords is what a call refused for its sign-in says, in plain
// words, for the taf to tell the owner: what happened, that nothing was done,
// and where to sign in again. Never the vendor's own error body.
func signInExpiredWords(vendor string) string {
	return vendor + "'s sign-in has expired (it answered 401), so nothing was done. The owner taps Connect again on this taf to sign in to " + vendor + " again."
}

// errAttrs is err for a log line, and, when a provider answered it with a
// reason of its own, that reason as "reason": Reason has already made it
// one line with its secrets redacted. The provider's cause is then in the
// log, never in what the person reads (14 Nov: a sign-in set-up the
// provider answered 403 was logged with no reason, and no one could say
// why).
func errAttrs(err error) []any {
	attrs := []any{logerr.Err(err)}
	if ce := (*connector.CallError)(nil); errors.As(err, &ce) && ce.Message != "" {
		attrs = append(attrs, slog.String("reason", logerr.Mask(ce.Message)))
	}
	return attrs
}

// reuseSignInWorks checks, before a managed app's sign-in is reused, that the vendor still takes it. The provider's
// account can read active while the vendor has ended its token (21 Nov: Google Calendar's 18 Nov sign-in read
// "Connected", was reused at 10:24 and refused at its first call). One read, planque's own, never shown and never
// counted against a Card: the app's "who am I" (whoAmI), and only when the sign-in covers it. It names the account and
// reads no content (a review on #330: a content read, outside any Card, on another taf's approval, is a wider
// precedent). The vendor refusing the sign-in (401), or the provider calling the account inactive, signs every
// connection on it out (signInRefused) and is errSignInRefused. Anything else lets the reuse go on, as it did: no such
// read (Calendar on events alone; its first call's 401 marks it then), a slow or unreachable vendor, another refusal.
func (s *Server) reuseSignInWorks(ctx context.Context, g *Grant) error {
	if g.Connector == nil || g.Request.Connector == nil || g.Connector.Account == "" {
		return nil
	}
	t, ok := s.livenessRead(ctx, g)
	if !ok {
		return nil
	}
	p, err := s.provider(g)
	if err != nil {
		return nil
	}
	call, cancel := context.WithTimeout(ctx, whoAmITimeout)
	defer cancel()
	result, err := p.Execute(call, s.connectorIdentity(g), g.Connector.Account, t, json.RawMessage(`{}`), func() bool { return call.Err() == nil })
	if !errors.Is(err, connector.ErrAccount) && (err != nil || !result.Refused || result.Status != http.StatusUnauthorized) {
		return nil
	}
	s.log().WarnContext(ctx, "reuse: vendor refused the sign-in", slog.String("grant", g.ID), slog.String("read", t.Slug))
	s.signInRefused(ctx, g, vendorName(g)+" no longer accepts this sign-in")
	return errSignInRefused
}

// livenessRead is the read reuseSignInWorks asks: the app's "who am I" (whoAmI), when the sign-in covers it. None
// otherwise: never a read of the owner's content.
func (s *Server) livenessRead(ctx context.Context, g *Grant) (connector.Tool, bool) {
	ask, ok := whoAmI[strings.ToLower(g.Request.Connector.Toolkit)]
	if !ok {
		return connector.Tool{}, false
	}
	// planque's own read, as the account's naming is (providerDefinitions).
	defs, err := s.providerDefinitions(ctx, g.Tenant, g.Request.Connector.Provider, g.Request.Connector.Toolkit, ask.Tools)
	if err != nil {
		return connector.Tool{}, false
	}
	granted := grantedScopes(g)
	for _, slug := range ask.Tools {
		if t, ok := defs[slug]; ok && t.ReadOnly && t.Covered(granted) {
			return t, true
		}
	}
	return connector.Tool{}, false
}

// resourceOutsideSchema says why a tool not narrowed can't scope its Card on its resource_argument: KIFF reads a
// string, and the vendor's schema gives that argument another type, or none. Nil when it can. A narrowed tool's
// arguments are its own, and checkNarrowing holds them to the same rule.
func resourceOutsideSchema(t ToolRequest, schema json.RawMessage) *toolRefusal {
	path := cmp.Or(t.ResourcePath, t.ResourceArg)
	if path == "" || t.narrowed() || schemaType(schema, path) == "string" {
		return nil
	}
	strs := opArgNames(schema, "string")
	return &toolRefusal{Code: refResourceArgument, Tool: refTool(t), Field: "resource_argument", Want: strs,
		Msg: "resource_argument " + path + " must be one of " + t.Tool + "'s string arguments (" + strs + "): leave it out when none names what the call acts on, and limit the tool by calls a day"}
}
