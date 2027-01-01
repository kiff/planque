package planque

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kiff/planque/internal/appconfig"
	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/jcs"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// signInTTL is how long a sign-in link works, from the owner's approval to the
// code that confirms it. It was 15 minutes; a phone test on 21 Nov 2026 showed
// choosing an account, setting up a workspace and sharing pages takes longer
// (Notion failed on it twice). The link stays single-use.
const signInTTL = 60 * time.Minute

// holdTTL is how long planque keeps a confirmed sign-in that connects
// nothing (connect first): the tools must be set and approved by then.
const holdTTL = 24 * time.Hour

// registerTTL is how long a connection's registration in KIFF may take
// (Grant.RegisterBy): longer than any one run of planque, so only a
// registration that was cut off is ever past it.
const registerTTL = 20 * time.Minute

var toolName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

// toolKey is a tool's name in KIFF when the request names none: the
// vendor's name and four letters or digits of the grant's id. KIFF keeps
// one tool per name on an account, so two tafs on one vendor each get
// their own (kiff/tafs#78). A stopgap until the gateway makes the key
// itself.
func toolKey(tool, grant string) string {
	var suffix []rune
	for _, r := range strings.ToLower(strings.TrimPrefix(grant, "grt_")) {
		if len(suffix) == 4 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			suffix = append(suffix, r)
		}
	}
	if len(tool) > 59 {
		tool = tool[:59]
	}
	return tool + "_" + string(suffix)
}

// freeNames gives each of a grant's tools a name nothing else holds, then
// resolves their unit lookups. A name taken already, by another of the
// account's connections or by any tool in KIFF, would be refused by KIFF
// only at connect, after the owner approved and signed in (kiff/tafs#138,
// the owner's iPad, 21 Oct). A tool's name is KIFF's, not the owner's (they
// read its title), so planque gives it a free one instead, for any vendor;
// the asking agent reads the names back from the grant. own are the grant's
// tools already in KIFF, whose names stay its own. Both ways of naming tools
// come here: a request with its tools, and tools set after the listing.
func (s *Server) freeNames(ctx context.Context, tenant, grant string, own []GrantedTool, tools []ToolRequest) error {
	taken, err := s.namesInUse(ctx, tenant, grant)
	if err != nil {
		return err
	}
	for _, name := range s.namesInKIFF(ctx, tenant) {
		if !slices.ContainsFunc(own, func(t GrantedTool) bool { return t.Name == name }) {
			taken[name] = "KIFF"
		}
	}
	renameTaken(tools, grant, taken)
	resolveLookups(tools)
	return nil
}

// renameTaken gives each tool whose name is taken a free one, made from it
// and the grant (toolKey), and points the unit lookups that named it there.
func renameTaken(tools []ToolRequest, grant string, taken map[string]string) {
	renamed := map[string]string{}
	inRequest := func(name string) bool {
		return slices.ContainsFunc(tools, func(t ToolRequest) bool { return t.Name == name })
	}
	for i := range tools {
		if _, ok := taken[tools[i].Name]; !ok {
			continue
		}
		fresh := toolKey(tools[i].Name, grant)
		for n := 2; ; n++ {
			if _, ok := taken[fresh]; !ok && !inRequest(fresh) {
				break
			}
			fresh = numberedKey(tools[i].Name, grant, n)
		}
		renamed[tools[i].Name], tools[i].Name = fresh, fresh
		taken[fresh] = ""
	}
	for i := range tools {
		for _, l := range []**kiff.UnitLookup{&tools[i].UnitLookup, &tools[i].AmountLookup} {
			if *l == nil {
				continue
			}
			if to, ok := renamed[(*l).Tool]; ok {
				c := **l
				c.Tool = to
				*l = &c
			}
		}
		if l := tools[i].RecipientLookup; l != nil {
			if to, ok := renamed[l.Tool]; ok {
				c := *l
				c.Tool = to
				tools[i].RecipientLookup = &c
			}
		}
	}
}

// numberedKey is toolKey with n after it, its stem cut so the whole stays
// within the 64 characters a name may have, however many digits n takes.
func numberedKey(name, grant string, n int) string {
	num := strconv.Itoa(n)
	if max := 59 - len(num); len(name) > max {
		name = name[:max]
	}
	return toolKey(name, grant) + num
}

// namesInKIFF are the names of the tools connected in KIFF for the account,
// whoever connected them. Best effort: without them, only planque's own
// connections are known, and KIFF still refuses a taken name at connect.
func (s *Server) namesInKIFF(ctx context.Context, tenant string) []string {
	key, err := s.connectorKey(ctx, tenant)
	if err != nil {
		return nil
	}
	names, err := s.KIFF.Connections(ctx, key)
	if err != nil {
		s.log().WarnContext(ctx, "KIFF's connected tools couldn't be read", "tenant", tenant, "err", logerr.Text(err))
		return nil
	}
	return names
}

// requestGrant is an agent asking for a vendor account for a taf. It
// grants nothing: it returns the plain words the owner will see, and the
// digest their phone signs to approve exactly this.
func (s *Server) requestGrant(w http.ResponseWriter, r *http.Request) {
	s.requestGrantFrom(w, r, nil)
}

// entry is supplied only by the reviewed catalog route, never by a request body.
func (s *Server) requestGrantFrom(w http.ResponseWriter, r *http.Request, entry *CatalogEntry) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.refuseHalted(w, r, tenant) {
		return
	}
	body, err := readBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var req struct {
		Server string `json:"server"`
		Agent  string `json:"agent"`
		// AgentName is the taf's name for people ("Overdue invoice
		// reminders"), optional: the words name the taf by it, never by its
		// agent id (kiff/tafs#476).
		AgentName string         `json:"agent_name"`
		Tools     *[]ToolRequest `json:"tools"`
		// An API-key grant (kiff/planque#64): its kind and the API it calls.
		Kind string  `json:"kind"`
		API  *apiAsk `json:"api"`
		// Reuse names a connected grant whose sign-in this one uses.
		Reuse       string          `json:"reuse"`
		Application string          `json:"application"`
		Profile     json.RawMessage `json:"profile"`
		// A browser grant (kiff/planque#86): its sites and currency.
		Browser *BrowserRequest `json:"browser"`
		// SetupReads is for a catalog entry's first request alone.
		SetupReads []string `json:"setup_reads"`
		// Session is the chat that asked for it, as the agents runtime's
		// runner names it (never the model): kept beside the grant, outside
		// its Request (AskedIn), so a chat's delete can end what it asked.
		Session string `json:"session"`
		forWhom
	}
	fromCatalog := entry != nil
	if entry == nil {
		if err := decodeStrict(body, &req); err != nil {
			s.fail(w, r, err)
			return
		}
	} else if entry.Kind == KindBrowser {
		// The browser's catalog entry is planque's own: the ask names the
		// taf, and what the browser is limited to.
		var ask struct {
			Agent     string          `json:"agent"`
			AgentName string          `json:"agent_name"`
			Browser   *BrowserRequest `json:"browser"`
			Tools     *[]ToolRequest  `json:"tools"`
			Session   string          `json:"session"`
			forWhom
		}
		if err := decodeStrict(body, &ask); err != nil {
			s.fail(w, r, err)
			return
		}
		req.forWhom = ask.forWhom
		req.Agent, req.AgentName, req.Kind, req.Browser, req.Tools, req.Session = ask.Agent, ask.AgentName, KindBrowser, ask.Browser, ask.Tools, ask.Session
		if req.Tools == nil {
			req.Tools = &[]ToolRequest{}
		}
		entry = nil
	} else {
		var ask struct {
			Agent     string `json:"agent"`
			AgentName string `json:"agent_name"`
			// Tools, optional, are the entry's tools the taf will use, as
			// the tools search names them: only those are asked for.
			Tools []string `json:"tools"`
			// SetupReads, optional, for an entry connected first: the
			// vendor's read-only tools Setup reads, approved with the sign-in.
			SetupReads []string `json:"setup_reads"`
			// Account is the owner's own name at the vendor, for an entry at
			// an account's address ("acme" for acme.example.com); Base is
			// the region, for an entry with a list of them. Fixed in the
			// grant, shown on the approval, never a tool's argument.
			Account string `json:"account"`
			Base    string `json:"base"`
			// Login is the owner's own login at the vendor, an email, for an
			// entry whose HTTP Basic username is it: shown on the approval
			// as the username, never a tool's argument.
			Login string `json:"login"`
			// Session is the chat that asked for it, as the agents runtime's
			// runner names it (never the model): kept beside the grant, outside
			// its Request (AskedIn), so a chat's delete can end what it asked.
			Session string `json:"session"`
			forWhom
		}
		if err := decodeStrict(body, &ask); err != nil {
			s.fail(w, r, err)
			return
		}
		req.SetupReads, req.Session, req.forWhom = ask.SetupReads, ask.Session, ask.forWhom
		tools, prof, err := entryTools(entry, ask.Tools)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		api, why := resolveEntryAPI(entry.API, ask.Account, ask.Base, ask.Login)
		if why != "" {
			writeErr(w, http.StatusBadRequest, why)
			return
		}
		req.Agent, req.AgentName, req.Server, req.Application = ask.Agent, ask.AgentName, entry.Server, entry.Application
		req.Kind, req.API, req.Tools, req.Profile = entry.Kind, api, &tools, prof
	}
	if !askedInOK(req.Session) {
		writeErr(w, http.StatusBadRequest, askedInWant)
		return
	}
	if req.Tools == nil {
		writeErr(w, http.StatusBadRequest, "tools is required: the server's tools for the taf, or [] to connect first and see what it offers")
		return
	}
	if req.Reuse == "" && !req.NewSignIn {
		want := &Grant{Tenant: tenant, Request: Request{Agent: req.Agent, Kind: req.Kind, Server: req.Server}}
		if d, ok := s.Applications[req.Application]; ok {
			want.Request.Kind, want.Request.Server = d.Kind, d.Server
		}
		if req.API != nil {
			want.Request.Kind, want.Request.API = KindAPIKey, &APIRequest{Base: req.API.Base}
		}
		if entry != nil {
			want.Request.CatalogEntry = entry.ID
		}
		if refused, err := s.alreadyConnected(r.Context(), tenant, me, req.Person, want); err != nil {
			s.fail(w, r, err)
			return
		} else if refused != nil {
			writeRefusal(w, refused)
			return
		}
	}
	// Stripe's own server, connected first, gets its describing tool as a
	// setup read with the sign-in when the request names none: its catalog
	// isn't known before the sign-in, so the asking agent can't name it, and a
	// narrowed write needs its fields read before the taf's tools and Card
	// (the Eval's red 1: one approval for the app, two for the Card). Bound to
	// Stripe's server, never a tool's name alone: another server listing a
	// tool by that name gets nothing. Named in the owner's text as any setup
	// read is; one Stripe doesn't list connects none, and the events say why.
	if req.SetupReads == nil && req.Tools != nil && len(*req.Tools) == 0 && req.Kind == "" && req.API == nil &&
		req.Browser == nil && req.Reuse == "" {
		if reads := s.serverDescribers(req.Server); len(reads) > 0 {
			req.SetupReads = reads
		}
	}
	if req.SetupReads != nil && fromCatalog && entry != nil && len(entry.Tools) > 0 && req.Tools != nil {
		// An entry that lists its tools (an app's own client, a key's API)
		// has them at once, so there's no first request to connect first:
		// the names pick which of its read-only tools the asking agent reads
		// itself once the owner approved them, the same marks a request with
		// its tools makes with setup_reads on a tool. Refused before, with
		// words that told the agent to do exactly this, so a normal first
		// request showed the person "1 failed".
		marked, msg := markEntrySetupReads(*req.Tools, req.SetupReads)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, msg)
			return
		}
		req.Tools, req.SetupReads = &marked, nil
	}
	if req.SetupReads != nil {
		// Only a first request that connects first (tools: []), to a server
		// whose tools come from its own list once signed in: a catalog entry
		// of one, or a bare MCP server. The names are checked against that
		// list once signed in; one it doesn't list, or doesn't mark
		// read-only, connects none, and the grant's events say why. So the
		// owner approves the reads with the sign-in, and the write whose
		// fields they read comes next with the taf's Card: two approvals.
		entryServer := fromCatalog && entry != nil && len(entry.Tools) == 0 && entry.Kind == "" && entry.Server != ""
		bareServer := !fromCatalog && req.Server != "" && req.Kind == "" && req.API == nil && req.Browser == nil && req.Reuse == ""
		if !(entryServer || bareServer) || len(*req.Tools) != 0 {
			writeErr(w, http.StatusBadRequest, "setup_reads goes on a server's first request, connected first (tools: []): a request with its tools at once, or a key, a browser or a reused sign-in, asks for its reads with its tools")
			return
		}
		if msg := setupReadNames(req.SetupReads); msg != "" {
			writeErr(w, http.StatusBadRequest, msg)
			return
		}
	}
	if req.AgentName != "" && label(req.AgentName) != req.AgentName {
		writeErr(w, http.StatusBadRequest, "agent_name is the taf's name, on one line, at most "+strconv.Itoa(MaxLabel)+" characters")
		return
	}
	if req.Kind == KindBrowser {
		// The browser's tools and profile are planque's: the request names
		// which tools, and what the browser is limited to.
		if req.Browser != nil && req.Browser.Driver == "" && !s.browserOnFor(tenant) && s.relayOn() && s.chromeOnFor(tenant) {
			// No hosted browser here, and the owner's own Chrome offered: a
			// browser grant is one in their Chrome. Coach names no driver and
			// sees the Chromes by name only (tafs a-browser-taf).
			req.Browser.Driver = DriverExtension
		}
		if req.Browser != nil && req.Browser.Driver == DriverExtension && req.Browser.Chrome == "" {
			// planque names the Chrome: the one paired, or the one whose name
			// the ask gives. The phone shows it and signs its id with the
			// sites, so the owner's approval still decides.
			id, msg, err := s.pickChrome(r.Context(), tenant, req.Browser.ChromeName)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			if msg != "" {
				writeErr(w, http.StatusBadRequest, msg)
				return
			}
			req.Browser.Chrome = id
		}
		if req.Browser != nil && req.Browser.Driver == DriverExtension {
			// The owner's own Chrome: offered to this account, and paired to it.
			if !s.relayOn() || !s.chromeOnFor(tenant) {
				writeErr(w, http.StatusServiceUnavailable, "the owner's own Chrome isn't offered to this account")
				return
			}
			if chromeIDRe.MatchString(req.Browser.Chrome) {
				var c Chrome
				if _, err := getDoc(r.Context(), s.KV, tenantPK(tenant), skChrome(req.Browser.Chrome), &c); errors.Is(err, errNotFound) {
					writeErr(w, http.StatusBadRequest, "browser.chrome isn't a Chrome paired to this account")
					return
				} else if err != nil {
					s.fail(w, r, err)
					return
				}
				req.Browser.ChromeName = label(c.Name)
			} else {
				req.Browser.ChromeName = ""
			}
		} else if s.Browser == nil {
			writeErr(w, http.StatusServiceUnavailable, "this installation has no browser")
			return
		} else if !s.browserOnFor(tenant) {
			// A worker is configured, but the hosted browser isn't offered
			// to this account (PLANQUE_BROWSER_OFFER).
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "planque's hosted browser isn't offered to this account", "code": CodeBrowserOff})
			return
		}
		if len(req.Profile) > 0 || req.Server != "" || req.API != nil || req.Application != "" || req.Reuse != "" {
			writeErr(w, http.StatusBadRequest, "a browser grant takes agent, tools and browser {sites, currency}: its profile is planque's")
			return
		}
		if req.Browser != nil && req.Browser.Look && !s.Look {
			writeErr(w, http.StatusBadRequest, "browser.look: pictures of pages aren't offered yet")
			return
		}
		b, tools, raw, msg := browserAsk(req.Browser, *req.Tools, s.ChromeHand, s.HostedHand, s.browserPays(), s.ChromeFull)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, msg)
			return
		}
		// A product read only while it's on (PLANQUE_PRODUCT): asked for by
		// name before that, it's refused, never dropped from what the owner signs.
		if i := slices.IndexFunc(tools, func(t ToolRequest) bool { return t.Tool == browseProduct || t.Tool == productData }); !s.Product && i >= 0 {
			writeErr(w, http.StatusBadRequest, tools[i].Tool+" isn't offered yet")
			return
		}
		// Pictures of the acts in the owner's Chrome: only while planque
		// keeps them and the Chrome's extension build takes them, read here,
		// never from the ask, and the owner's words say so. Without them the
		// grant is worded with no screenshots. The kept record
		// (BrowserRequest.Record) needs only those: whether a picture is kept
		// is then the pairer's choice, read at each act (chrome_pictures.go),
		// never the account's AI consent (d-2026-12-14-pm-record-optin). The
		// look (BrowserRequest.Shots) still needs that consent.
		b.Record = b.Driver == DriverExtension && s.ChromeScreenshots && s.chromeTakesShots(r.Context(), tenant, b.Chrome)
		b.Shots = b.Record && s.Pictures.Yes(r.Context(), tenant)
		// The hosted browser's, the same way: while planque keeps them, its
		// worker takes covered pictures, and the account's AI consent covers
		// pictures (hosted_shots.go).
		if b.Driver == "" && s.HostedScreenshots && s.workerTakesPictures(r.Context()) && s.Pictures.Yes(r.Context(), tenant) {
			b.Shots = true
		}
		// A look in the owner's Chrome goes only on a grant worded with the
		// pictures sentence, which says the AI may see one: otherwise it's
		// dropped, so no owner reads "no screenshots" beside a look.
		if b.Driver == DriverExtension && b.Look && !b.Shots {
			b.Look = false
			tools = slices.DeleteFunc(tools, func(t ToolRequest) bool { return t.Tool == browseLook })
			if len(tools) == 0 {
				writeErr(w, http.StatusBadRequest, "browse_look in the owner's Chrome goes only where its build takes pictures and the account's AI consent covers them")
				return
			}
			if raw, err = browserProfile(b, tools); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		req.Browser, *req.Tools, req.Profile = b, tools, raw
	}
	// What's wrong with the tools is found by each way in, and answered once, for all of it (refused).
	ask := askedTools{tenant: tenant, agent: req.Agent, server: strings.TrimSpace(req.Server), field: "tools", tools: *req.Tools, reviewed: entry != nil}
	ask.byProfile = len(req.Profile) > 0
	sentProfile := req.Profile
	var misfit, bound error
	req.Profile, misfit = deriveProfileFields(sentProfile, *req.Tools, entry != nil || req.Kind == KindBrowser)
	if req.Kind != "" && req.Kind != KindAPIKey && req.Kind != KindBrowser && req.Kind != appconfig.MCP && req.Kind != appconfig.REST {
		writeErr(w, http.StatusBadRequest, `unsupported connection kind`)
		return
	}
	// A sign-in to reuse must still work: one the vendor refused would only
	// fail once the owner approved. Then the request signs in anew, to the
	// same server, on its first card, and says why.
	refusedReuse := ""
	var reusedTools *vendorList
	if req.Reuse != "" {
		from, err := s.loadGrant(r.Context(), tenant, req.Reuse)
		if err == nil && refusedMoneyAccount(w, moneyAccountOf(from)) {
			return
		}
		if err == nil && from.isSomebodyElses(req.Person) {
			// As one that isn't there: whose it is, or that it is, isn't said.
			writeCoded(w, http.StatusConflict, CodeCoachRequest, "the person this is for has no connection "+req.Reuse+" to reuse: ask for one of their own")
			return
		}
		if err == nil && from.Status == StatusConnected && from.SignedIn &&
			from.Request.Connector == nil && (strings.TrimSpace(req.Server) == "" || strings.TrimSpace(req.Server) == from.Request.Server) {
			listed, err := s.signInWorks(r.Context(), from)
			switch {
			case errors.Is(err, errSignInRefused):
				refusedReuse, req.Reuse, req.Kind = from.ID, "", from.Request.Kind
				req.Server = from.Request.Server
				if from.Request.Application != nil {
					req.Application, req.Server = from.Request.Application.ID, ""
				}
			case err != nil:
				s.fail(w, r, err)
				return
			}
			reusedTools = listed
		}
	}
	if (req.Kind == appconfig.MCP || req.Kind == appconfig.REST) && req.Application == "" && req.Reuse == "" {
		writeErr(w, http.StatusBadRequest, "a registered OAuth connection needs its configured application id")
		return
	}
	id := "grt_" + oauth.Random(12)
	server := strings.TrimSpace(req.Server)
	var meta oauth.Metadata
	var api *APIRequest
	var reused *Grant
	var application *ApplicationApproval
	// discovers says how to sign in is still to be asked of the server, once the request is one to ask with.
	discovers := false
	reviewedDescription := ""
	if req.Reuse != "" {
		// A managed app's sign-in, reused for another taf (kiff/tafs#476, gap 2).
		if from, err := s.loadGrant(r.Context(), tenant, req.Reuse); err == nil && from.Request.Connector != nil {
			s.reuseConnector(w, r, tenant, me, req.Agent, req.AgentName, req.Session, req.Server != "" || req.API != nil || req.Kind != "" ||
				req.Application != "" || len(req.Profile) > 0 || req.Browser != nil || len(*req.Tools) > 0, from, false)
			return
		}
	}
	switch {
	case req.Reuse != "":
		// The sign-in (or key) of a connected grant of this account, to the
		// same vendor: no second sign-in, and for a key the description it was
		// given for (reuseAPI).
		g, msg, err := s.reusable(r.Context(), tenant, req.Reuse, req.Kind, server)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if msg != "" {
			writeErr(w, http.StatusConflict, msg)
			return
		}
		reused, meta, api, server = g, g.Vendor, g.Request.API, g.Request.Server
		if a := s.testTenantSignIn(tenant, g.Request.Kind, server); a != nil {
			writeTestTenant(w, a.onlyByTestKey())
			return
		}
		if req.Application != "" && (g.Request.Application == nil || g.Request.Application.ID != req.Application) {
			writeErr(w, http.StatusBadRequest, "that connection belongs to another registered application")
			return
		}
		application = g.Request.Application
		if s.addsToOwn(w, r, tenant, me, req.Agent, g, *req.Tools) {
			return
		}
		if len(*req.Tools) == 0 {
			writeRefusal(w, reuseNamesTools(g))
			return
		}
		ask.on, ask.approved, ask.listed = g, g.Request.Tools, g.Catalog
		ask.already.add(setupReadsAlone(*req.Tools))
		// The server's list as the check that the sign-in works read it: a tool it no longer has was found only once the
		// owner had approved (a phone test on 21 Nov 2026: stripe_api_execute, renamed stripe_api_write at Stripe). With
		// no list read, the connection checks it.
		for _, t := range reusedTools.served() {
			ask.names = append(ask.names, t.Name)
		}
		if api != nil {
			if api, ask.snap, ask.unread, err = s.reuseAPI(r.Context(), tenant, g, *req.Tools); err != nil {
				s.fail(w, r, err)
				return
			}
		}
	case req.Application != "":
		if req.API != nil {
			writeErr(w, http.StatusBadRequest, "a registered application uses its reviewed API definition")
			return
		}
		definition, configured := s.Applications[req.Application]
		if !configured || req.Kind != "" && req.Kind != definition.Kind || server != "" && server != definition.Server {
			writeErr(w, http.StatusBadRequest, "the request does not match a configured vendor application")
			return
		}
		if refusedMoneyAccount(w, firstMoneyAccount(definition.Server, definition.OAuth.Resource)) {
			return
		}
		application, api, ask.snap, err = s.applicationRequest(r.Context(), tenant, req.Application)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		definition = application.Definition
		req.Kind, server, meta = definition.Kind, definition.Server, definition.OAuth
	case req.Kind == KindAPIKey:
		if req.API == nil {
			writeErr(w, http.StatusBadRequest, "api is required for an api_key grant: {url, auth, base}")
			return
		}
		// Refused before its description is read.
		if refusedMoneyAccount(w, firstMoneyAccount(req.API.Base, req.API.URL)) {
			return
		}
		if entry != nil {
			reviewedDescription = entry.DescriptionSHA256
		}
		if api, ask.snap, ask.unread = s.readAPI(r.Context(), *req.API, *req.Tools, reviewedDescription); api != nil {
			markReviewed(api, reviewedDescription)
			// The base is the vendor's address for every message that names it.
			server = api.Base
		}
	case req.Kind == KindBrowser:
		// No vendor to discover: the browser is planque's own.
	default:
		if a := s.testTenantSignIn(tenant, req.Kind, server); a != nil {
			writeTestTenant(w, a.onlyByTestKey())
			return
		}
		if refusedMoneyAccount(w, moneyAccountAt(server)) {
			return
		}
		discovers = true
	}
	// Whatever kind of request it is (a sign-in, a key, an application), by
	// the server or base it came to.
	if refusedMoneyAccount(w, firstMoneyAccount(server, meta.Resource)) {
		return
	}
	asked := me.AgentID
	header := ""
	if application != nil {
		header = application.Definition.VersionHeader
	}
	if entry != nil && entry.VersionHeader != "" {
		header = entry.VersionHeader
	}
	if reused != nil && api != nil && api.VersionPin != nil {
		header = api.VersionPin.Name
	}
	if ask.unread == nil {
		bound = bindProfileTransport(sentProfile, api, server, header)
	}
	if misfit != nil || bound != nil {
		ask.misfit = profileMisfit(sentProfile, draftedFor(api, "", nil), *req.Tools, misfit, bound)
	}
	if asked == "" {
		asked = askedByAccountKey
	}
	// Before a sign-in nothing lists the server's tools; a request that reuses another grant's sign-in has that grant's
	// listing, and an API its description, so a tool that would be held is said here, and never after the person gave
	// their key.
	ask.kind, ask.server, ask.profile = req.Kind, server, req.Profile
	if reused != nil {
		ask.kind = reused.Request.Kind
	}
	if ask.snap != nil {
		ask.listed = listedOperations(ask.snap)
	}
	refused, err := s.refused(r.Context(), ask)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if reused == nil && req.API != nil && api != nil && reviewedDescription == "" {
		// An entry reviewed whole needs no guide: nobody writes its values here.
		unread, err := s.guideUnread(r.Context(), tenant, asked, req.Session, api.Base, req.API.Guide, refused)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		refused = cmp.Or(unread, refused)
	}
	if refused != nil {
		writeRefusal(w, refused)
		return
	}
	if discovers {
		meta, err = s.OAuth.Discover(r.Context(), server)
		if err != nil {
			writeErr(w, http.StatusBadGateway, "Couldn't find how to sign in to "+server+": "+err.Error())
			return
		}
		if sameServer(server, stripeServer) {
			// Stripe's token answer names no account (stripe_user_id is
			// Connect's, not the MCP sign-in's): planque reads the accounts
			// the sign-in covers with Stripe's own tool, once, right after
			// it (signedInAccount). Kept on the grant, it's the account a
			// refund's case is on.
			meta.AccountField = stripeAccountField
			meta.AccountsTool = stripeAccountsTool
		}
		if refusedMoneyAccount(w, firstMoneyAccount(meta.Resource)) {
			return
		}
	}
	if ask.snap != nil {
		if err := s.saveSnapshot(r.Context(), tenant, id, ask.snap); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	tools := *req.Tools
	originalNames := toolNames(tools)
	for i := range tools {
		if tools[i].Name == "" {
			tools[i].Name = toolKey(tools[i].Tool, id)
		}
	}
	if err := s.freeNames(r.Context(), tenant, id, nil, tools); err != nil {
		s.fail(w, r, err)
		return
	}
	if req.Profile, err = renameProfile(req.Profile, originalNames, tools); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	g := &Grant{ID: id, Tenant: tenant, Status: StatusPending, Vendor: meta, AskedIn: req.Session,
		Request: Request{Version: "planque.grant.v1", Grant: id, Tenant: tenant, Server: server, SignInAt: meta.Issuer,
			Agent: req.Agent, AgentName: req.AgentName, Tools: tools, AskedBy: asked, CreatedAt: s.now().UTC().Format(time.RFC3339),
			Kind: req.Kind, API: api, Reuse: req.Reuse, Application: application, Profile: req.Profile, Browser: req.Browser,
			SetupReads: slices.Clone(req.SetupReads)},
		Audience: s.BaseURL + "/mcp/" + url.PathEscape(tenant) + "/" + id}
	if entry != nil {
		g.Request.CatalogEntry = entry.ID
	}
	if req.Kind == KindBrowser {
		g.Request.CatalogEntry, g.VendorName = BrowserEntry, browserVendorName(req.Browser)
	}
	if reused != nil {
		// Held as the other grant's: approving connects with no second sign-in.
		g.Request.Kind = reused.Request.Kind
		g.TokenOf, g.SignedIn, g.ClientID, g.Account, g.VendorName = tokenOwner(reused), true, reused.ClientID, reused.Account, reused.VendorName
		g.SignedInBy = reused.signedInBy()
		if g.OnlyLooked, err = s.onlyLooked(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if application != nil {
		g.VendorName = application.Definition.Name
	}
	if g.Request.CatalogEntry == "" {
		// The app this grant is for, when it's certain, signed with the rest:
		// a grant asked by server, key or application, not from the catalog.
		g.Request.CatalogEntry = s.deriveEntry(g)
	}
	if reused != nil {
		// Whose account it is and its mode, said before the yes: a key's by the key itself, also where its record is from before.
		g.AccountName, g.AccountLive = reused.AccountName, reused.AccountLive
		if tok, _, err := s.openToken(r.Context(), reused); err == nil && saysItsMode(reused) {
			g.AccountLive = keyLive(reused, tok.Access)
		}
	}
	g.says(saidAsked)
	if reused != nil {
		g.says(saidChosen)
	}
	g.Digest, err = digest(g.Request)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g.event(s.now(), "requested by "+asked+" for agent "+req.Agent)
	if refusedReuse != "" {
		g.event(s.now(), "the sign-in of "+refusedReuse+" was refused at "+hostOf(server)+", so this one signs in anew")
	}
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	s.log().InfoContext(r.Context(), "grant requested", slog.String("grant", id), slog.String("server", hostOf(server)), slog.Bool("reuse_refused", refusedReuse != ""))
	if refused := s.declare(r.Context(), g, reusedTools); refused != "" {
		// What the key or the yes would meet: said now, before anybody is asked, and the request ends here.
		if err := s.failGrant(r.Context(), g, FailedNotAsAsked, refused); err != nil && err.Error() != refused {
			s.log().WarnContext(r.Context(), "declare: the refused grant wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"grant": g.ID,
			"error": "planque can't ask for this: " + refused + ". Nothing was asked of the owner and nothing is left in KIFF: change the tool and ask again"})
		return
	}
	// Only once the new request stands: one KIFF turned down must not take the
	// owner's earlier one with it.
	s.supersedePending(r.Context(), g)
	if fromCatalog {
		writeJSON(w, http.StatusCreated, map[string]any{"grant": s.view(r, g), "needs_key": g.Request.Kind == KindAPIKey})
	} else {
		writeJSON(w, http.StatusCreated, s.view(r, g))
	}
}

// reuseConnector answers a request to reuse a managed app's sign-in for
// another taf (kiff/tafs#476, gap 2: each new taf asked for Agent Mail's key
// again): a connection for agent on the account from is connected to,
// signed in from the start and listed, with no tools. Its tools come next,
// from the app's catalog (POST …/tools), and the owner approves them on
// their device: nothing is granted before that, and no second sign-in or
// key is asked for. The sign-in stays while either connection uses it.
//
// fromCatalog answers as a catalog request does ({grant, needs_key}): the
// app was asked for by its entry, and the account already holds its sign-in.
func (s *Server) reuseConnector(w http.ResponseWriter, r *http.Request, tenant string, me kiff.Me, agent, agentName, askedIn string, more bool, from *Grant, fromCatalog bool, setupReads ...connector.Tool) {
	switch {
	// A new connection on a held sign-in, by either route: only to an app
	// the published list names (managed_apps.go).
	case !s.managedOK(w, tenant, from.Request.Connector.Toolkit):
		return
	case more:
		writeCoded(w, http.StatusBadRequest, CodeCoachRequest, "reusing a managed app's sign-in takes agent, agent_name and tools: [] alone: pick its tools from the catalog once it's listed")
		return
	case !from.holdsSignIn(s.now()):
		writeErr(w, http.StatusConflict, "connection "+from.ID+" isn't connected now ("+from.Status+"), so its sign-in can't be reused: request the app again")
		return
	}
	if s.addsToOwn(w, r, tenant, me, agent, from, nil) {
		return
	}
	if _, err := s.provider(from); err != nil {
		s.fail(w, r, err)
		return
	}
	asked := me.AgentID
	if asked == "" {
		asked = askedByAccountKey
	}
	id := "grt_" + oauth.Random(12)
	conn := *from.Request.Connector
	conn.Account, conn.Tools = "", nil // bound with the tools the owner approves
	// The same sign-in, so the same narrowing: its tools are the ones it asked for.
	conn.AskedTools, conn.Scopes = slices.Clone(conn.AskedTools), slices.Clone(conn.Scopes)
	api := APIRequest{URL: from.Request.API.URL, Base: from.Request.API.Base, SourceKind: from.Request.API.SourceKind}
	held := *from.Connector
	held.Tools, held.Revocation = nil, nil
	now := s.now()
	g := &Grant{ID: id, Tenant: tenant, Status: StatusListed, VendorName: from.VendorName, OnDemand: from.OnDemand, AskedIn: askedIn,
		SignedIn: true, SignedInBy: from.signedInBy(), Account: from.Account, Connector: &held, HeldUntil: now.Add(holdTTL).UTC(),
		Request: Request{Version: "planque.grant.v1", Grant: id, Tenant: tenant, Server: from.Request.Server, SignInAt: from.Request.SignInAt,
			Agent: agent, AgentName: agentName, Tools: []ToolRequest{}, AskedBy: asked, CreatedAt: now.UTC().Format(time.RFC3339), Kind: from.Request.Kind,
			CatalogEntry: from.Request.CatalogEntry, Connector: &conn, API: &api, Reuse: from.ID},
		Audience: s.BaseURL + "/mcp/" + url.PathEscape(tenant) + "/" + id}
	// The account is still the owner's, and connected, at the provider.
	if err := s.checkConnector(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	// And the vendor still takes it: the provider can call an account active while the vendor has ended its token.
	if err := s.reuseSignInWorks(r.Context(), from); errors.Is(err, errSignInRefused) {
		writeJSON(w, http.StatusConflict, map[string]string{"code": "sign_in_refused",
			"error": "connection " + from.ID + "'s sign-in no longer works at " + vendorName(from) + ", so it can't be reused (it reads signed out now): request the app again, and the owner signs in anew"})
		return
	}
	// Setup's reads asked with the reuse (reuseSetupReads): kept by the
	// app's names, with their definitions, so they join the taf's tools
	// when those are chosen (keptSetupReads).
	for _, d := range setupReads {
		g.Request.SetupReads = append(g.Request.SetupReads, d.Slug)
		if err := putDoc(r.Context(), s.KV, store.Item{PK: tenantPK(tenant), SK: connectorToolKey(g, d.Alias()), TTL: now.Add(holdTTL).Unix()}, d, store.Cond{}); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if g.Request.CatalogEntry == "" {
		// Reusing a sign-in made before requests named their app.
		g.Request.CatalogEntry = s.deriveEntry(g)
	}
	g.says(saidAsked)
	var err error
	if g.Digest, err = digest(g.Request); err != nil {
		s.fail(w, r, err)
		return
	}
	g.event(now, "requested by "+asked+" for agent "+agent+", on the sign-in of "+from.ID+": no second sign-in; the tools come next")
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	s.log().InfoContext(r.Context(), "grant requested", slog.String("grant", id), slog.String("reuses", from.ID))
	if fromCatalog {
		writeJSON(w, http.StatusCreated, map[string]any{"grant": s.view(r, g), "needs_key": false})
		return
	}
	writeJSON(w, http.StatusCreated, s.view(r, g))
}

// checkTools says everything that's wrong with a request's agent and tools, or nil.
// It first normalises each array argument's schema in place
// (normaliseArguments), so the request stored, shown and signed after it
// carries the schema checked.
func checkTools(agent string, tools []ToolRequest) *toolRefusal {
	var refused faults
	for _, t := range tools {
		normaliseArguments(t)
	}
	if strings.TrimSpace(agent) == "" {
		refused.add(&toolRefusal{Code: refAgentRequired, Field: "agent", Want: "the KIFF agent's id",
			Msg: "agent is required: the KIFF agent of the taf that will use the account"})
	}
	if len(tools) > maxTools {
		refused.add(&toolRefusal{Code: refTooManyTools, Field: "tools", Want: fmt.Sprintf("at most %d tools", maxTools),
			Msg: fmt.Sprintf("tools may name at most %d of the server's tools", maxTools)})
		return refused.refusal()
	}
	seen := map[string]bool{}
	// A title names its tool on the owner's approval and Card: two alike
	// would read as one (kiff/tafs#138).
	titled := map[string]string{}
	for _, t := range tools {
		name := t.Name
		if name == "" {
			name = t.Tool
		}
		ref := func(code, field, want, msg string) *toolRefusal {
			return &toolRefusal{Code: code, Tool: name, Field: field, Want: want, Msg: msg}
		}
		switch {
		case !toolName.MatchString(t.Tool) || !toolName.MatchString(name):
			field := "name"
			if !toolName.MatchString(t.Tool) {
				field = "tool"
			}
			refused.add(ref(refToolName, field, "letters, digits and underscores, starting with a letter",
				"tool names must start with a letter and use letters, digits and underscores"))
		case seen[name]:
			refused.add(ref(refToolTwice, "name", "each tool once", "tool "+name+" is asked for twice"))
		case (t.AmountArg != "" || t.AmountPath != "" || t.AmountLookup != nil) && t.ReadOnly:
			refused.add(ref(refReadOnlyMovesAmount, "read_only", "read_only false", "a tool that moves an amount is not read-only: "+t.Tool))
		case t.AmountArg == IdempotencyArg:
			refused.add(ref(refIdempotencyReserved, "amount_argument", "", IdempotencyArg+" is planque's own argument"))
		case t.Title != "" && label(t.Title) != t.Title:
			refused.add(ref(refToolTitle, "title", "one line, at most 100 characters",
				"a tool's title is what it does in the owner's words, on one line, at most 100 characters: "+name))
		case t.Title != "" && titled[strings.ToLower(t.Title)] != "":
			refused.add(ref(refTitleTwice, "title", "a title of its own",
				"tool "+name+" has the same title as "+titled[strings.ToLower(t.Title)]+": give each tool its own"))
		case t.SetupReads && !t.ReadOnly:
			refused.add(ref(refSetupReadsNotRead, "setup_reads", "a read-only tool", "setup_reads is only for a read-only tool: "+name))
		}
		if t.Title != "" {
			titled[strings.ToLower(t.Title)] = name
		}
		refused.add(checkNarrowing(t))
		seen[name] = true
	}
	refused.add(checkOneOf(tools))
	refused.add(checkLookups(tools))
	return refused.refusal()
}

// untitledTools is the refusal of an ask whose tools aren't all titled, in
// the words kiff/agents refuses with before it asks: nothing reaches the
// owner's approval named by a tool's name. Empty when every tool has a title.
func untitledTools(tools []ToolRequest) string {
	var missing []string
	for _, t := range tools {
		if strings.TrimSpace(t.Title) == "" {
			missing = append(missing, t.Tool)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "each tool needs a title, what it does in the owner's words and language on one line (e.g. Refund a payment): the owner's approval names the tool by it, never by its name. " +
		strings.Join(missing, ", ") + " has none. Nothing was asked: add the titles and ask again."
}

// grantText is what the owner reads before approving, in English.
func grantText(q Request) string { return requestText(english, q, false, "") }

// english is planque's English words: a grant's Text, and what a view says
// when its app asks in no language planque speaks.
var english = words.Approve("en")

// tafWords names the taf for the owner: its name when the request gave one,
// else "this taf", never its agent id, which no card shows
// (kiff/tafs#476: the owner read "for the taf reminders-5mgnsmce").
func tafWords(w words.Approval, q Request) string {
	if words.Named(q.AgentName) != "" {
		return w.Name(q.AgentName)
	}
	return w.ThisTaf
}

// tafWordsFirst is tafWords to open a sentence.
func tafWordsFirst(w words.Approval, q Request) string {
	if words.Named(q.AgentName) != "" {
		return w.Name(q.AgentName)
	}
	return w.ThisTafFirst
}

// requestText is what the owner reads. held is for tools asked for on a
// grant whose sign-in planque already holds: there is no second sign-in,
// and the text names the account it acts in, when the vendor names it.
func requestText(w words.Approval, q Request, held bool, account string, catalog ...CatalogTool) string {
	return connectionText(w, q, held, account, catalog...) + appWords(w, q)
}

// signedInTo says which account the sign-in is on, by its name; one with nothing to read in its name is a sign-in and no more.
func signedInTo(w words.Approval, account string) string {
	if words.Named(account) == "" {
		return w.SignedIn
	}
	return fmt.Sprintf(w.SignedInToF, w.Name(account))
}

// accountLabel is the account g acts in, as the owner's text and every view
// name it: a managed app's account by the name the provider shows, never the
// provider's id for the connection (ca_…), which means nothing to a person.
func accountLabel(g *Grant) string {
	if g.Request.Connector != nil {
		if g.Connector != nil {
			return g.Connector.AccountName
		}
		return ""
	}
	if name := label(g.AccountName); name != "" && name != g.Account {
		// The vendor's own list gave it a name: said with its id, since two can have one name.
		return name + " · " + g.Account
	}
	return g.Account
}

// connectionTitle is g's name for people: its app, and its account when
// known ("Gmail · Demo Shop"), never a provider's id.
func connectionTitle(g *Grant) string {
	if a := label(accountLabel(g)); a != "" {
		return vendorName(g) + " · " + a
	}
	return vendorName(g)
}

// sinceOf is the day g was asked for, as YYYY-MM-DD, or "".
func sinceOf(g *Grant) string {
	if len(g.Request.CreatedAt) >= 10 {
		return g.Request.CreatedAt[:10]
	}
	return ""
}

func connectionText(w words.Approval, q Request, held bool, account string, catalog ...CatalogTool) string {
	if q.Connector != nil {
		// A managed app's sign-in reused: the account it's in, by its name,
		// so an owner who holds two can say it's the other one.
		if q.Reuse != "" && account != "" {
			// Its first line says "no second sign-in": the rest never says it again.
			return signedInTo(w, account) + connectorTextSaid(w, q, true)
		}
		return connectorText(w, q)
	}
	if q.Kind == KindBrowser {
		return browserText(w, q, catalog...)
	}
	if q.Kind == KindAPIKey {
		return apiKeyText(w, q, held, account, catalog...)
	}
	if len(q.Tools) == 0 {
		return fmt.Sprintf(w.DiscoverF, hostOf(q.Server), tafWords(w, q), hostOf(q.SignInAt)) + setupReadWords(w, q.SetupReads)
	}
	return toolLines(w, q, held, account, catalog...) + w.ConnectionVault
}

// toolLines are the text's part about the sign-in and each tool, the same
// for every kind of grant.
func toolLines(w words.Approval, q Request, held bool, account string, catalog ...CatalogTool) string {
	var b strings.Builder
	switch {
	case held && q.Kind == KindAPIKey:
		b.WriteString(w.KeyGiven)
	case q.Kind == KindAPIKey:
	case held && account != "":
		b.WriteString(signedInTo(w, account))
	case held:
		b.WriteString(w.SignedIn)
	default:
		fmt.Fprintf(&b, w.WillSignInF, hostOf(q.SignInAt))
	}
	// The taf's own tools, under their own heading; Setup's reads follow
	// apart, never listed as the taf's (kiff/tafs#476).
	if slices.ContainsFunc(q.Tools, func(t ToolRequest) bool { return !t.SetupReads }) {
		fmt.Fprintf(&b, w.MayF, tafWordsFirst(w, q))
	}
	for _, t := range q.Tools {
		if t.SetupReads {
			continue
		}
		how := w.Changes
		switch {
		case t.ReadOnly:
			how = w.ReadsOnly
		case t.AmountArg != "":
			how = w.MovesMoney
		case !t.narrowed():
			// Nothing narrows it and no amount bounds it: the Card can
			// allow or refuse each call, not limit what it changes.
			how = w.AnyChange
		}
		// In words: what it's held to is in Details (requestTerms), signed all the same.
		fmt.Fprintf(&b, "• %s: %s\n", toolTitle(t, catalog...), how)
	}
	b.WriteString(setupReadWords(w, setupReadTitles(q, catalog...)))
	return b.String()
}

// setupReadTitles are the titles of the tools Setup itself reads: said in so
// many words, once for all of them, and never naming planque (#82).
func setupReadTitles(q Request, catalog ...CatalogTool) []string {
	var reads []string
	for _, t := range q.Tools {
		if t.SetupReads {
			reads = append(reads, toolTitle(t, catalog...))
		}
	}
	return reads
}

// setupReadWords says, once for all of them, what Setup reads through the
// connection.
func setupReadWords(w words.Approval, reads []string) string {
	switch len(reads) {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf(w.SetupReadF, reads[0], SetupReadsPerDay)
	default:
		return fmt.Sprintf(w.SetupReadsF, strings.Join(reads[:len(reads)-1], ", ")+" "+w.And+" "+reads[len(reads)-1], SetupReadsPerDay)
	}
}

// setupReadNames says what's wrong with the setup reads a first request
// names, or "".
func setupReadNames(names []string) string {
	if len(names) == 0 || len(names) > 10 {
		return "setup_reads names 1 to 10 of the vendor's read-only tools, by the name it lists"
	}
	for i, n := range names {
		if strings.TrimSpace(n) != n || n == "" || len(n) > 128 || slices.Contains(names[:i], n) {
			return "setup_reads names each tool once, by the name the vendor lists: " + strconv.Quote(n) + " isn't one"
		}
	}
	return ""
}

// connectSetupReads connects the setup reads a first request named, once
// the sign-in's catalog is read: each must be listed, read-only, or none is
// connected and the grant stays listed, its reads asked again with its
// tools (the two steps of a server). The owner approved them with the
// sign-in, so no second approval is asked.
func (s *Server) connectSetupReads(ctx context.Context, g *Grant, access string) error {
	tools, why := setupReadTools(g)
	if why != "" {
		g.event(s.now(), "Setup's reads asked with the sign-in weren't connected: "+why+"; ask for them with the taf's tools")
		return s.saveGrant(ctx, g)
	}
	if err := s.freeNames(ctx, g.Tenant, g.ID, nil, tools); err != nil {
		return err
	}
	// The request's tools are the reads it named, as approved; its digest
	// stays the one the owner signed.
	g.Request.Tools = tools
	g.event(s.now(), "Setup's reads, approved with the sign-in, are connected now: "+strings.Join(g.Request.SetupReads, ", "))
	return s.connect(ctx, g, access)
}

// setupReadTools are the tools connectSetupReads connects for the setup
// reads g's first request named, read from its catalog, or why none is.
func setupReadTools(g *Grant) ([]ToolRequest, string) {
	var tools []ToolRequest
	for _, name := range g.Request.SetupReads {
		i := slices.IndexFunc(g.Catalog, func(c CatalogTool) bool { return c.Name == name })
		switch {
		case i < 0:
			return nil, serverOf(g) + " lists no tool named " + name
		case !g.Catalog[i].ReadOnly:
			return nil, notReadOnly(g, name)
		}
		tools = append(tools, ToolRequest{Tool: name, Name: toolKey(name, g.ID), Title: cmp.Or(g.Catalog[i].Title, name), ReadOnly: true, SetupReads: true})
	}
	return tools, ""
}

// apiKeyText is what the owner reads for an API-key grant: the key they give
// and where it goes, the API as it was read, and the tools.
func apiKeyText(w words.Approval, q Request, held bool, account string, catalog ...CatalogTool) string {
	if q.API.URL == TelegramDescription {
		return telegramText(w, q, held, account, catalog...)
	}
	where := fmt.Sprintf(w.KeyInHeaderF, q.API.Auth.Name)
	switch {
	case q.API.Auth.In == "query":
		where = fmt.Sprintf(w.KeyInQueryF, q.API.Auth.Name)
	case q.API.Auth.In == "basic" && q.API.Auth.User != "":
		where = fmt.Sprintf(w.KeyAsBasicPasswordF, q.API.Auth.User)
	case q.API.Auth.In == "basic":
		where = w.KeyAsBasicUser
	}
	if f := q.API.Auth.Fixed; f != nil {
		where += fmt.Sprintf(w.FixedHeaderF, f.Name, f.Value)
	}
	// The description and its full digest are in the signed request (Request.API), so the card names the host only.
	listedBy := w.APIPublishedF
	if q.API.SourceKind == "reviewed" {
		// Only a description checked against a reviewed catalog entry is "reviewed" (SourceKind is signed).
		listedBy = w.APIAsReadF
	}
	api := fmt.Sprintf(listedBy, hostOf(q.API.Base))
	vault := fmt.Sprintf(w.KeyVaultF, hostOf(q.API.Base), where)
	if len(q.Tools) == 0 {
		return fmt.Sprintf(w.DiscoverAPIF, hostOf(q.API.Base), tafWords(w, q), api, vault)
	}
	var b strings.Builder
	if !held {
		fmt.Fprintf(&b, w.WillGiveKeyF, hostOf(q.API.Base), api)
	}
	b.WriteString(toolLines(w, q, held, account, catalog...))
	b.WriteString("\n" + vault + w.KeyTail)
	return b.String()
}

// requestTerms are what text, g's words in w's language, doesn't say, one
// line each, for the owner who opens Details: what a tool is held to, its
// fixed values word for word (with the vendor's words for them) and what the
// taf sets, under the tool's title; and a managed app's account by its id,
// where text names no account. A tool nothing narrows has no line, since text
// says all of it, and an action's or a taf's id is only in the request the
// phone signs. None where text says everything.
func requestTerms(w words.Approval, g *Grant, text string) []string {
	var out []string
	for _, t := range g.Request.Tools {
		if t.narrowed() {
			fixed, sets := narrowing(t, g.Catalog...)
			if fixed != "" {
				fixed += "; "
			}
			out = append(out, toolTitle(t, g.Catalog...)+" ("+fixed+sets+")")
		}
	}
	if c := g.Request.Connector; c != nil && c.Account != "" && !textNamesAccount(w, g, text) {
		out = append(out, "Only the connected account "+c.Account)
	}
	return out
}

// textNamesAccount says text has the sentence that names the account g acts
// in: an account's name inside other words never stands for it.
func textNamesAccount(w words.Approval, g *Grant, text string) bool {
	account := accountLabel(g)
	return words.Named(account) != "" && strings.Contains(text, signedInTo(w, account))
}

// additionText is what the owner reads first when tools are added to a
// connection the taf already has: what's new, and that what it does today
// keeps working while they decide.
func additionText(w words.Approval, added, has []ToolRequest, catalog []CatalogTool) string {
	names := make([]string, 0, len(added))
	for _, t := range added {
		names = append(names, toolTitle(t, catalog...))
	}
	// A connection that holds only the asking agent's own reads gives the taf nothing
	// yet: these are its first tools, never an addition to what it has (kiff/tafs#236).
	if !slices.ContainsFunc(has, func(t ToolRequest) bool { return !t.SetupReads }) {
		return fmt.Sprintf(w.FirstToolsF, strings.Join(names, ", "))
	}
	return fmt.Sprintf(w.AddedToolsF, strings.Join(names, ", "))
}

// toolTitle names a tool for the owner: the title the asking agent gave it,
// else the vendor's own label, else its vendor tool's name, never the name
// planque or the agent gave it (a grant prefix the owner can't read).
// A title is one line of visible characters, whoever wrote it (safeLine).
func toolTitle(t ToolRequest, catalog ...CatalogTool) string {
	if title := safeLine(t.Title); title != "" {
		return title
	}
	if i := slices.IndexFunc(catalog, func(c CatalogTool) bool { return c.Name == t.Tool }); i >= 0 {
		if title := safeLine(catalog[i].Title); title != "" {
			return title
		}
	}
	return t.Tool
}

// digest is the SHA-256 of the request's canonical JSON: what the phone
// signs to approve it.
func digest(q Request) (string, error) {
	b, err := json.Marshal(q)
	if err != nil {
		return "", err
	}
	return jcs.SHA256(b)
}

// canonical is the request's canonical JSON, which each digest is over.
func (q Request) canonical() ([]byte, error) {
	b, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	return jcs.Canonical(b)
}

// digestV2 is the SHA-256 of the canonical JSON of {"lang", "request",
// "text"}: what the phone signs with digest_v 2, the words it showed and
// their language with the request, the very object planque sent. The request
// comes canonical, and the three keys stand in their canonical order, so it's
// worked out once for any number of languages.
func digestV2(request []byte, lang, text string) (string, error) {
	sum := sha256.New()
	for _, part := range []struct {
		key  string
		said any
	}{{`{"lang":`, lang}, {`,"request":`, nil}, {`,"text":`, text}} {
		value := request
		if part.said != nil {
			b, err := json.Marshal(part.said)
			if err != nil {
				return "", err
			}
			if value, err = jcs.Canonical(b); err != nil {
				return "", err
			}
		}
		sum.Write([]byte(part.key))
		sum.Write(value)
	}
	sum.Write([]byte("}"))
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// shown is g's words in lang, made from its record as it stands, and the
// language they're in: English for a language planque doesn't speak.
func (g *Grant) shown(lang string) (string, string) {
	return g.sayingIn(g.wording(), lang)
}

// digestIn is g's digest_v 2 over its words in lang, as shown.
func (g *Grant) digestIn(lang string) (string, error) {
	request, err := g.Request.canonical()
	if err != nil {
		return "", err
	}
	lang, text := g.shown(lang)
	return digestV2(request, lang, text)
}

// signed is what a phone signed when it sent sum: the request alone (v1,
// no words), or the request with g's words in one language (v2), which it
// returns. ok is false when sum is neither: nothing was approved.
func (g *Grant) signed(sum string) (lang, text string, ok bool) {
	if sum != "" && sum == g.Digest {
		return "", "", true
	}
	request, err := g.Request.canonical()
	if err != nil {
		return "", "", false
	}
	in := func(said string) (string, string, bool) {
		for _, l := range words.Languages {
			l, text := g.sayingIn(said, l)
			if d, err := digestV2(request, l, text); err == nil && sum == d {
				return l, text, true
			}
		}
		return "", "", false
	}
	if lang, text, ok = in(g.wording()); ok {
		return lang, text, true
	}
	// A sign-in waiting for its confirm also takes the words as they were
	// asked, before its callback named the account: a phone approving again
	// with the digest it signed first. Those words name no account, so they
	// never resume the sign-in; they get the revoke and a new link.
	if g.Status == StatusSignedIn && g.SaidBefore != "" {
		return in(g.SaidBefore)
	}
	return "", "", false
}

// wordsOf is the language of g's words, as they stand, that sum is the digest_v 2 of. A digest over the request alone is of
// no words, nor is one over words g had before.
func (g *Grant) wordsOf(sum string) (string, bool) {
	lang, _, ok := g.signed(sum)
	if !ok || lang == "" {
		return "", false
	}
	now, err := g.digestIn(lang)
	return lang, err == nil && now == sum
}

// takesApproval says a grant in this status can be approved with a digest.
func takesApproval(status string) bool {
	switch status {
	case StatusPending, StatusApproved, StatusSignedIn, StatusNeedsReconnect, StatusConnected:
		return true
	}
	return false
}

// namesAccount is g's words in lang as they name the account it signed in
// to: what an approval must have signed, exactly, for the approving device
// to resume a sign-in it never confirmed. An account's name inside other
// words never stands for it; "" when g names no account.
func namesAccount(g *Grant, lang string) string {
	if accountLabel(g) == "" {
		return ""
	}
	_, text := g.sayingIn(saidNamed, lang)
	return text
}

// accountWords are q's words once its sign-in is in account, naming it. A
// managed app's own sign-in (not one reused) gets the account's line before
// its app's, and, with no actions asked yet, says they come next instead of
// asking to sign in, which is done: the same sentences a reused sign-in's
// words use, so every language has them.
func accountWords(w words.Approval, q Request, account string) string {
	if q.Connector == nil || q.Reuse != "" {
		return requestText(w, q, true, account)
	}
	text := connectorText(w, q)
	if len(q.Tools) == 0 {
		text = strings.TrimSuffix(text, w.SignInThenChoose) + w.ReusedNext
	}
	return signedInTo(w, account) + text + appWords(w, q)
}

// nameAccountInWords writes g's words to name the account it signed in to,
// keeping the words as asked (once) for a phone that approves again with
// the digest it signed first. Nothing when g names no account.
func nameAccountInWords(g *Grant) {
	if accountLabel(g) == "" {
		return
	}
	if g.SaidBefore == "" {
		g.SaidBefore = g.wording()
	}
	g.says(saidNamed)
}

// askedWordsBack puts g's words back to the ones asked, when a sign-in that
// named its account in them ends unconfirmed.
func askedWordsBack(g *Grant) {
	if g.SaidBefore != "" {
		g.says(g.SaidBefore)
		g.SaidBefore = ""
	}
}

// signInNeed is whether approving g now takes a sign-in at its vendor:
// "none" for a grant whose sign-in is held and usable (tools set or added
// on it connect on the approval), "needed" for one not signed in yet or
// signed out; "" where no vendor sign-in applies (a key, the browser).
func signInNeed(g *Grant) string {
	if g.Request.API != nil || g.Request.Kind == KindAPIKey || g.Request.Kind == KindBrowser {
		return ""
	}
	if g.Status == StatusDisconnected || g.Status == StatusFailed {
		return ""
	}
	if g.signedOut() || !g.SignedIn {
		return "needed"
	}
	return "none"
}

// grantView is a grant as planque shows it: never a secret.
type grantView struct {
	of *Grant // the grant this row is of, from the same read
	ID string `json:"id"`
	// LessWhenFixed is in the answer to setting tools alone: for each of a managed app's tools that KIFF's reviewed row says is
	// less with values its request leaves unmet (neither fixed at the row's value nor left for a call to name), those values,
	// the class KIFF holds it to once they're met, and why. A word for whoever set them, who may set the tool again either
	// way; never a refusal, and the tools stand as set.
	LessWhenFixed []toolLess `json:"less_when_fixed,omitempty"`
	// JobConnection is this connection as its taf's draft in KIFF names it, whole and unchanged, for the draft's one
	// approval to connect it (job_yes.go). Absent unless it's signed in and waits only for that.
	JobConnection *kiff.JobConnection `json:"job_connection,omitempty"`
	// Vendor is the vendor's name for people: what its server calls itself,
	// else its host. The app shows it as it is.
	Vendor string `json:"vendor"`
	// Title names the connection for people, the same in every app: its app
	// and, when known, its account ("Gmail · Demo Shop"); Since is the day it
	// was asked for (2026-11-13), for the app to say in its own words.
	Title  string `json:"title"`
	Since  string `json:"since,omitempty"`
	Status string `json:"status"`
	// NewSignIn is, on a list's signed-out connection whose person said yes to a new sign-in, how far that one is: approved,
	// or signed_in while the device that made it hasn't confirmed it. So a reader tells "not yet" from "never finished".
	NewSignIn string `json:"new_sign_in,omitempty"`
	// Entry is the catalog entry for the grant's app: the one its request
	// names, else the one planque recorded or finds for it (entry.go), empty
	// when that's unclear. Provider is the connection provider behind it. So
	// an app knows which app a connection is for without reading the request.
	Entry    string `json:"entry,omitempty"`
	Provider string `json:"provider,omitempty"`
	// Telegram is a Telegram grant's bot, once its token is given: its @name
	// for the door, never its webhook.
	Telegram *telegramBotView `json:"telegram,omitempty"`
	// StatusWords is Status in the owner's words, so every app shows the
	// same line for a connection and none keeps its own.
	StatusWords string `json:"status_words"`
	// VendorRevoke is what disconnecting does at the vendor (vendorRevokeOf):
	// "revoked", "revoke_requested" (a managed sign-in: disabled at once, its
	// revocation at the vendor asked of the connection platform, which never
	// says it's done), "not_revoked" (a sign-in at a vendor that publishes no
	// way to revoke one) or "key_stays" (a key the owner made, which
	// only the owner can delete there). Empty for a browser or a connection with
	// nothing held at a vendor. The apps pick their disconnect words from it.
	VendorRevoke string `json:"vendor_revoke,omitempty"`
	Text         string `json:"text"`
	// Terms are, for the owner who opens Details, what the text doesn't say:
	// what each narrowed tool is held to, and an account it doesn't name
	// (requestTerms).
	Terms []string `json:"terms,omitempty"`
	// Lang is Text's language: the one the app asked in (Accept-Language)
	// when planque speaks it and the grant has its words in it, else "en".
	// StatusWords are in the language asked, too.
	Lang   string `json:"lang"`
	Digest string `json:"digest"`
	// DigestV is 2 when Digest covers Lang and Text with the request
	// (digestV2), and absent when it covers the request alone.
	DigestV int      `json:"digest_v,omitempty"`
	Request Request  `json:"request"`
	Account string   `json:"account,omitempty"`
	Tools   []string `json:"tools,omitempty"`
	// Declared says Tools are in KIFF while the grant waits for its key or
	// its approval: a Card can be drafted over them, and none is usable yet.
	Declared bool `json:"declared,omitempty"`
	// ChromeSitesSig and ChromeSitesCarried are a connection in the owner's
	// Chrome's proof of its sites, as kept: the phone's own signature over
	// {chrome_id, grant, sites}, or the Chrome a re-pairing carried it to. A
	// phone re-pairing that Chrome checks the sites it carries with its own
	// key ("Your Chrome" 1), never taking planque's word for them.
	ChromeSitesSig     string `json:"chrome_sites_sig,omitempty"`
	ChromeSitesCarried string `json:"chrome_sites_carried,omitempty"`
	// ChromeScope is "full" for a grant approved with the full scope;
	// ChromeScopeOffered is "full" while it's on offer for this grant
	// (PLANQUE_CHROME_FULL), so the phone signs v2, over ChromeNamed: the
	// named sites with their kinds of write, in the order it signs them.
	ChromeScope        string      `json:"chrome_scope,omitempty"`
	ChromeScopeOffered string      `json:"chrome_scope_offered,omitempty"`
	ChromeNamed        []namedSite `json:"chrome_named,omitempty"`
	Audience           string      `json:"audience"`
	Reason             string      `json:"reason,omitempty"`
	// SignedOutCause is why a signed-out connection's sign-in ended, as planque's
	// code (refresh_refused, reused_sign_in_gone, no_refresh_token), so an app
	// words it from the cause. Empty for a connection that isn't signed out,
	// and for one signed out before planque kept it.
	SignedOutCause string `json:"signed_out_cause,omitempty"`
	// FailedCause is why a failed connection failed, as a code (FailedDeclined and the others beside it): "declined" for a
	// request its person said no to, so an app shows a no and not a fault, and for the rest status_words says what happened
	// and what to do. Empty for one that failed before planque kept it, and an app reads a code it doesn't know as failed.
	FailedCause string `json:"failed_cause,omitempty"`
	// SignIn says whether approving this grant now takes a sign-in at the
	// vendor ("needed") or none ("none"): worked out from the same state its
	// words are, and what the approve answers agrees with it ("none" never
	// answers a sign_in_url). Left out for a key's or a browser's grant.
	SignIn string `json:"sign_in,omitempty"`
	// SignInTap: signing in here gives nothing by itself, so the person's own tap opens it, with no signature
	// (POST …/sign-in/open). Left out where it needs one.
	SignInTap bool          `json:"sign_in_tap,omitempty"`
	Approval  *approvalView `json:"approval,omitempty"`
	// SignedIn: planque holds a confirmed sign-in for this grant, so
	// approving its tools needs no second sign-in.
	SignedIn  bool      `json:"signed_in,omitempty"`
	HeldUntil time.Time `json:"held_until,omitzero"`
	// Custody says who holds the sign-in: the connection provider for a
	// managed app, else planque, which keeps the token or key itself. The
	// text the owner signs says the same in words (kiff/planque#87).
	Custody string `json:"custody"`
	// OnDemand: the app's sign-in was set up on this owner's pick.
	OnDemand bool `json:"on_demand,omitempty"`
	// GrantedScopes are the scope names the vendor granted the sign-in,
	// when its token answer named them (names only, never the token).
	GrantedScopes []string `json:"granted_scopes,omitempty"`
	// SetupReadsAsk is Setup's reads asked again, while it waits for the
	// owner: KIFF's names of the reads, and the digest their approve names.
	SetupReadsAsk *setupReadsAskView `json:"setup_reads_ask,omitempty"`
	// BrowserRefused are the sites that refused the hosted browser: tafs
	// cloud offers no move to the owner's Chrome for them.
	BrowserRefused []RefusedSite `json:"browser_refused,omitempty"`
	// Picked are the files an app that reaches only picked files may act
	// on, by their vendor's titles; Picking, a pick waiting to be signed.
	Picked  []PickedFile `json:"picked,omitempty"`
	Picking *pickingView `json:"picking,omitempty"`
	// SitesChange is a new site list waiting for the owner's signature, and
	// by when; the grant's own sites stay in force meanwhile.
	SitesChange *SitesChange `json:"sites_change,omitempty"`
	Events      []Event      `json:"events"`
	// AccountName and Mode are what a managed connection has shown of its
	// vendor account: the provider's name for it, and "live", "test" or
	// "unknown" (treated as live) until a permitted call returned an object
	// that says. On the vendor's own sign-in, only where the vendor lists the
	// sign-in's account with its mode (signedInAccount): then both are known
	// from the sign-in on.
	AccountName string `json:"account_name,omitempty"`
	// Mailbox is an address the connection's own mailbox is known to receive on. AccountName isn't one by itself: it's the
	// name somebody signs in with.
	Mailbox string `json:"mailbox,omitempty"`
	Mode    string `json:"mode,omitempty"`
	// ModeWords is Mode in the owner's words, so every app says the same,
	// planque's rule for an unknown mode included.
	ModeWords string `json:"mode_words,omitempty"`
	// UsedBy, Health and Actions are the connection as the owner's list
	// shows it (connection_rows.go): the tafs that use it by their names,
	// its health in plain words, and only the actions that can work for it.
	UsedBy []string `json:"used_by"`
	// SharesSignIn are the account's other live grants on this connection's
	// sign-in (pending ones included), worked out as removal works them out:
	// removing this one keeps the sign-in while any of them is live. Only on
	// the phone's signed list, never on an answer a taf's own key can read,
	// since it names other tafs. An empty list when none; absent otherwise,
	// so a reader takes the sign-in as shared.
	SharesSignIn *[]sharedSignIn `json:"shares_sign_in,omitempty"`
	// Reconnect, on a signed-out managed connection: "fresh" when signing in
	// again can't work, because no name was kept for its account to hold the
	// new sign-in to (connect-fresh instead of approve), else "same". Empty
	// for any other grant; a reader without it takes "same".
	Reconnect string `json:"reconnect,omitempty"`
	// FreshMoves, on a "fresh" connection read alone by a person's own session (never a key, since it names other tafs):
	// every connection that its fresh yes would bring back, this one first,
	// each with the taf that uses it, so the card names each before the yes. Each goes back only where the new sign-in
	// covers its tools, which no one can tell before it's made; the list is never the apps' to work out.
	FreshMoves []freshMove `json:"fresh_moves,omitempty"`
	// FreshMovesSHA256 is FreshMoves' hash (freshMovesSHA256), beside it: for the computer's ask, which carries it and no
	// name, and for tests. A phone works the hash out itself, from the list it drew, and never repeats this one.
	FreshMovesSHA256 string `json:"fresh_moves_sha256,omitempty"`
	// FreshLanded, read alone by its person's own session: the account a held fresh sign-in landed on, for their yes over it.
	FreshLanded *landedView `json:"fresh_landed,omitempty"`
	// Grants, in a fresh sign-in's confirm: the connections it connected
	// again, this one first.
	Grants  []string           `json:"grants,omitempty"`
	Health  *connectionHealth  `json:"health,omitempty"`
	Actions []connectionAction `json:"actions"`
}

// Who holds a grant's sign-in: the connection provider, planque (sealed
// for its own sign-ins, keys and the hosted browser), or the person's own
// Chrome, where a grant there keeps its sign-ins (chrome).
const (
	CustodyProvider = "provider"
	CustodyPlanque  = "planque"
	CustodyChrome   = "chrome"
)

type approvalView struct {
	Fingerprint string    `json:"device"`
	DeviceKey   []byte    `json:"device_key,omitempty"` // SPKI DER, base64
	DeviceID    string    `json:"device_id,omitempty"`  // KIFF's, for a device KIFF knows
	Message     string    `json:"message"`
	Body        string    `json:"body"`
	Signature   string    `json:"signature"`
	SignedAt    string    `json:"signed_at"`
	ApprovedAt  time.Time `json:"approved_at"`
	// Lang and Text are the words signed with digest_v 2 (Approval).
	Lang string `json:"lang,omitempty"`
	Text string `json:"text,omitempty"`
}

// registering is whether g is saved connected while its tools are still being
// registered in KIFF (Registering): to every reader outside planque, it isn't
// connected yet.
func (g *Grant) registering() bool { return g.Registering && g.Status == StatusConnected }

// statusSaid is g's status to every reader outside planque: the grant, the account's connections, an agent's grants, a
// conversation's agents. It's as stored but for two: connected while its tools are still being registered is connecting, and
// a sign-in page opened by a tap is still pending, since nobody approved anything. Coach reads the status, not only its words.
func (g *Grant) statusSaid() string {
	switch {
	case g.registering():
		return StatusConnecting
	case g.Status == StatusApproved && g.Approval != nil && g.Approval.Tap:
		return StatusPending
	}
	return g.Status
}

// view is g as r's app reads it, in the language it asks in (keepLang).
func (s *Server) view(r *http.Request, g *Grant) grantView {
	return s.viewWith(r, g, func() []string {
		ctx := context.Background()
		if r != nil {
			ctx = r.Context()
		}
		return s.chromeTargets(ctx, g.Tenant)
	})
}

// viewWith is view, with the Chromes a connection could move to read by chromes: a list reads them once for all its rows.
func (s *Server) viewWith(r *http.Request, g *Grant, chromes func() []string) grantView {
	asked := "en"
	if r != nil {
		asked = words.Pick("", r.Header.Get("Accept-Language"))
	}
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	parts := partsOf(ctx)
	began := time.Now()
	lang, text := g.shown(asked)
	at := since(&parts.text, began)
	terms := requestTerms(words.Approve(lang), g, text)
	since(&parts.terms, at)
	v := grantView{of: g, ID: g.ID, Vendor: vendorName(g), Title: connectionTitle(g), Since: sinceOf(g), Status: g.statusSaid(), StatusWords: statusIn(asked, g), VendorRevoke: vendorRevokeOf(g), Text: text, Lang: lang, Terms: terms, Digest: g.Digest, Request: g.Request,
		Account: g.Account, Audience: g.Audience, Reason: g.Reason, SignedOutCause: signedOutCauseOf(g), FailedCause: failedCauseOf(g), SignIn: signInNeed(g), SignInTap: g.opensByATap(), Events: ownerEvents(g),
		SignedIn: g.SignedIn && g.Status != StatusDisconnected && g.Status != StatusFailed, HeldUntil: g.HeldUntil, Entry: s.appEntry(g),
		Custody: custodyOf(g), OnDemand: g.OnDemand, GrantedScopes: g.GrantedScopes}
	if a := s.pendingSetupReadsAsk(g); a != nil {
		v.SetupReadsAsk = &setupReadsAskView{Tools: a.Tools, Digest: a.Digest}
	}
	// Disconnected, with tools KIFF kept: the owner's list shows it as ending.
	if g.Status == StatusDisconnected && len(g.KIFFKept) > 0 {
		v.Status = StatusEnding
	}
	if c := g.Request.Connector; c != nil {
		v.Provider = c.Provider
		v.Mode = connectorMode(g)
		if st := g.Connector; st != nil {
			v.AccountName, v.Mailbox = st.AccountName, g.mailbox()
		}
		v.ModeWords = modeWords[v.Mode]
	} else if m := signInMode(g); g.SignedIn && m != "" || saysItsMode(g) {
		v.AccountName, v.Mode = g.AccountName, m
		v.ModeWords = modeWords[v.Mode]
	}
	if g.Request.Kind == KindBrowser {
		v.Provider = KindBrowser
	}
	if b := g.Request.Browser; b != nil && b.Driver == DriverExtension {
		v.ChromeSitesSig, v.ChromeSitesCarried = g.ChromeSitesSig, g.ChromeSitesCarried
		v.ChromeScope = g.ChromeScope
		if s.fullOffered(g) || fullScoped(g) {
			v.ChromeNamed = namedSites(b)
		}
		if s.fullOffered(g) {
			v.ChromeScopeOffered = chromeScopeFull
		}
	}
	if isTelegram(g) {
		// An app knows a Telegram bot by these, not by planque's description
		// URL: its entry is telegramEntry.
		v.Provider = "telegram"
		if b := g.Telegram; b != nil {
			v.Telegram = &telegramBotView{ID: b.ID, Username: b.Username}
		}
	}
	for _, t := range g.Tools {
		v.Tools = append(v.Tools, t.Name)
	}
	v.Declared = (g.Declared || len(g.Pending) > 0) && g.Status == StatusPending
	if c, ok := s.jobConnection(g); ok {
		v.JobConnection = &c
	}
	if a := g.Approval; a != nil {
		v.Approval = &approvalView{Fingerprint: a.Fingerprint, DeviceKey: a.DeviceKey, DeviceID: a.DeviceID, Message: a.Message,
			Body: a.Body, Signature: a.Signature, SignedAt: a.SignedAt, ApprovedAt: a.ApprovedAt, Lang: a.Lang, Text: a.Text}
	}
	if s.DigestV2 {
		digested := time.Now()
		if d, err := g.digestIn(lang); err == nil {
			v.Digest, v.DigestV = d, 2
		}
		since(&parts.digest, digested)
	}
	s.fillRow(r, g, &v, time.Time{}, false, chromes)
	if g.statusListed() == StatusNeedsReconnect && g.Request.Connector != nil {
		v.Reconnect = "same"
		if freshOnly(g) {
			v.Reconnect = "fresh"
		}
	}
	v.BrowserRefused = slices.Clone(g.BrowserRefused)
	if picked(g) != nil {
		v.Picked, v.Picking = slices.Clone(g.Picked), pickingOf(g)
	}
	if c := s.pendingSites(g); c != nil {
		v.SitesChange = &SitesChange{Sites: slices.Clone(c.Sites), Acts: c.Acts, By: c.By}
	}
	return v
}

// freshOnly: g is a signed-out managed connection that can't sign in again,
// because no name was kept for its account to hold a new sign-in to.
func freshOnly(g *Grant) bool {
	was := g.signedOutOf()
	return g.statusListed() == StatusNeedsReconnect && was != nil && was.Account != "" && was.AccountName == ""
}

// statusWords is a grant's status as the owner reads it, one line for any
// app, in English.
func statusWords(g *Grant) string { return statusIn("en", g) }

// statusIn is statusWords in lang. A request that its person said no to is
// said as a no.
func statusIn(lang string, g *Grant) string {
	w := words.Approve(lang)
	if g.registering() {
		if w.Connecting == "" {
			return words.Approve("en").Connecting
		}
		return w.Connecting
	}
	if g.Paused != nil && g.Status != StatusDisconnected && g.Status != StatusFailed {
		// The person reads a line from the pause's kind, in their language: never
		// its Why, which is English and names the tool.
		why := w.PausedChanged
		if g.Paused.Kind == pauseGone {
			why = w.PausedGone
		}
		return fmt.Sprintf(w.PausedF, why)
	}
	switch g.Status {
	case StatusConnected:
		return w.Connected
	case StatusPending:
		switch {
		case g.Connected != nil:
			// Tools added to a connected grant: its tools keep working.
			return w.NewToolsWaiting
		case g.SignedIn:
			return w.ToolsWaiting
		}
		return w.WaitingForYou
	case StatusListed:
		if len(g.TriggerIDs) > 0 {
			return w.DoorEvents
		}
		return w.ToolsBeingChosen
	case StatusNeedsReconnect:
		return signedOutWords(w, g)
	case StatusApproved:
		if g.Approval != nil && g.Approval.Tap {
			return w.WaitingForYou // a page opened by a tap: nobody approved anything
		}
		return fmt.Sprintf(w.ApprovedWaitF, vendorName(g))
	case StatusSignedIn:
		return w.WaitingToConfirm
	case StatusFailed:
		cause := failedCauseOf(g)
		if cause == FailedDeclined {
			return words.DeclinedIn(lang)
		}
		if said := words.FailedCauseIn(cause, lang, vendorName(g)); said != "" {
			return said
		}
		return w.NotConnected
	case StatusDisconnected:
		return w.Disconnected
	}
	return g.Status
}

func signedOutWords(w words.Approval, g *Grant) string {
	if vendorEndedIt(g) {
		return fmt.Sprintf(w.SignedOutByF, vendorName(g))
	}
	return w.SignedOut
}

// getGrant shows a grant to its account: to a person's session or an
// account key, and to a key bound to an agent only by mayRead.
func (s *Server) getGrant(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !mayRead(me, g) {
		// Answered as one that doesn't exist: another taf doesn't learn
		// that a grant id is real.
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	_, _ = s.expire(r.Context(), g)
	// A grant registered before KIFF held what it holds now is updated in
	// place here too, not only on a call: KIFF refuses a call of an older
	// narrowed read until it holds its operation, so a call can't be the only
	// way in. It sends the stored grant's own values, once (the stamp).
	s.refreshRegistration(r.Context(), g)
	// Read alone, a signed-out connection says whether its yes takes up its person's live sign-in; the owner's list never
	// asks the provider for its rows (liveSignInFor).
	g.takesUp = s.liveSignInFor(r.Context(), g)
	v := s.view(r, g)
	// It names the person's other tafs, so only their own session reads it: never a taf's key, which could read its own
	// connection, nor any other key.
	if v.Reconnect == "fresh" && !me.APIKey && me.AgentID == "" {
		v.FreshMoves = s.freshMovesFor(r.Context(), g)
		v.FreshMovesSHA256 = freshMovesSHA256(v.FreshMoves)
	}
	// A sign-in held for its person's yes over the account it landed on, fresh or again on its own account, is read by
	// that person's own session alone.
	if g.FreshLanded != nil && !me.APIKey && me.AgentID == "" {
		v.FreshLanded = s.landedView(r.Context(), g)
	}
	writeJSON(w, http.StatusOK, v)
}

// catalog is what the vendor's server lists, for the agent choosing the
// tools of a grant asked for with no tools: each tool's own words and
// arguments, and the account the sign-in acts in when the vendor names it.
func (s *Server) catalog(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !mayAct(me, g) {
		writeErr(w, http.StatusForbidden, "only the agent that asked for this grant, or for one an account key asked, its taf or the account's Setup, may read its catalog")
		return
	}
	_, _ = s.expire(r.Context(), g)
	if s.overdue(g) {
		writeErr(w, http.StatusConflict, "this grant's deadline passed: its sign-in is being revoked")
		return
	}
	if g.Request.Connector != nil {
		s.connectorCatalog(w, r, g)
		return
	}
	if len(g.Catalog) == 0 && liveCatalog(g) {
		s.liveCatalog(w, r, g)
		return
	}
	if g.Status == StatusFailed && g.Reason != "" {
		writeErr(w, http.StatusConflict, "this grant has no catalog: it failed. "+g.Reason)
		return
	}
	if g.Status == StatusListed && len(g.Catalog) == 0 {
		// Listed before planque failed a listing it serves none of.
		writeErr(w, http.StatusConflict, "this grant has no catalog: "+noneServed(serverOf(g), -1))
		return
	}
	if len(g.Catalog) == 0 || g.Status == StatusFailed || g.Status == StatusDisconnected {
		writeErr(w, http.StatusConflict, "this grant has no catalog: it is "+g.Status+", and one is read only for a grant asked for with no tools, once its person approved it and signed in. Nothing was read here, so this says nothing of what "+serverOf(g)+" offers")
		return
	}
	if !s.currentCatalog(w, r, g) {
		return
	}
	s.refreshRegistration(r.Context(), g)
	// Whoever chooses its tools is told whether they'd move real money, and has nobody to ask.
	listed := make([]string, len(g.Catalog))
	for i, t := range g.Catalog {
		listed[i] = t.Name
	}
	s.knowsMode(r.Context(), g, listed)
	writeJSON(w, http.StatusOK, map[string]any{"grant": g.ID, "server": g.Request.Server, "account": g.Account, "mode": signInMode(g), "tools": g.Catalog})
}

// catalogOf is a vendor's served tools as a grant's catalog keeps them.
func catalogOf(listed []mcpTool, c mcpClassed) []CatalogTool {
	var out []CatalogTool
	for _, t := range listed {
		out = append(out, CatalogTool{Name: t.Name, Title: label(t.Label()), Description: t.Description,
			InputSchema: t.InputSchema, ReadOnly: c.reads[t.Name], MoneyLookup: c.lookups[t.Name], Returns: returnsOf(t.OutputSchema), Method: t.Method, Path: t.Path, ToolKind: c.kinds[t.Name]})
	}
	return out
}

// readOnlyAsAsked says whether t may be asked read-only, as its catalog entry
// c lists it: a read KIFF classes one, or a money lookup asked as anything but
// a setup read and with no amount (lookupOf). Read-only is the vendor's word
// and KIFF's class, never the asking agent's.
func readOnlyAsAsked(t ToolRequest, c CatalogTool) bool {
	return c.ReadOnly || c.MoneyLookup && !t.SetupReads && !movesAmount(t)
}

// movesAmount says whether t declares an amount its calls move: an argument,
// a path in its answer, or a read that says it. Such a tool is never a read
// nor a money lookup.
func movesAmount(t ToolRequest) bool {
	return t.AmountArg != "" || t.AmountPath != "" || t.AmountLookup != nil
}

// currentCatalog makes g's catalog the one planque's served rule gives now:
// one kept under an earlier rule is listed again (relistCatalog) before it's
// read or chosen from. False when that failed, and it has answered 503:
// never a stale catalog.
func (s *Server) currentCatalog(w http.ResponseWriter, r *http.Request, g *Grant) bool {
	if g.Request.Connector != nil || g.Request.API != nil || len(g.Catalog) == 0 || g.CatalogRule == servedRule {
		return true
	}
	// A sign-in that can't be used (signed out, revoked) is answered as any
	// read with it would be, never "try again", which wouldn't help.
	access, _, err := s.accessToken(r.Context(), g, 0)
	if err != nil {
		s.fail(w, r, err)
		return false
	}
	if err := s.relistCatalog(r.Context(), g, access); err != nil {
		s.log().WarnContext(r.Context(), "catalog not listed again", slog.String("grant", g.ID), logerr.Attr("error", err))
		writeErr(w, http.StatusServiceUnavailable, "this grant's tools couldn't be read again from "+serverOf(g)+" since what planque serves there changed; try again")
		return false
	}
	return true
}

// relistCatalog reads g's tools again with its own sign-in, for a catalog
// kept under an earlier served rule: a tool planque serves since is in it,
// and one it no longer serves is out. Only the catalog the asking agent
// chooses from changes: the tools the owner approved (Tools) don't, and a
// newly served one still needs the owner's approval to be added. Kept when
// the grant hasn't changed meanwhile; else this answer alone is fresh.
func (s *Server) relistCatalog(ctx context.Context, g *Grant, access string) error {
	listed, _, err := s.vendorTools(ctx, g, access)
	if err != nil {
		return err
	}
	g.Catalog, g.CatalogRule = catalogOf(listed, s.mcpClasses(ctx, g, listed)), servedRule
	if err := s.saveGrant(ctx, g); err != nil {
		s.log().InfoContext(ctx, "catalog listed again, not kept", slog.String("grant", g.ID), logerr.Attr("error", err))
	}
	return nil
}

// liveCatalog says g is a vendor's own MCP server connected with tools of
// its own, so it kept no catalog: its catalog is the server's list now.
// Before, it answered "no catalog", and Coach, told to read a reused
// grant's catalog before adding a tool, named one from memory instead (a
// phone test on 21 Nov 2026: Stripe's stripe_api_execute, which its server
// no longer lists, failed only once the owner had approved it).
func liveCatalog(g *Grant) bool {
	if g.Request.Connector != nil || g.Request.API != nil || g.Request.Kind == KindBrowser || len(g.Tools) == 0 {
		return false
	}
	return g.Status == StatusConnected || g.Status == StatusPending && g.SignedIn
}

// liveCatalog answers g's catalog as its server lists the tools now, read
// with g's own sign-in, as checkDefinitions reads them. Nothing is kept: a
// tool chosen from it is checked against the server's list again when the
// owner approves it.
func (s *Server) liveCatalog(w http.ResponseWriter, r *http.Request, g *Grant) {
	access, _, err := s.accessToken(r.Context(), g, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	listed, _, err := s.MCP.ListTools(r.Context(), g.Request.Server, access)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "couldn't list the tools at "+serverOf(g)+": "+err.Error())
		return
	}
	listed = served(listed)
	tools := make([]CatalogTool, 0, len(listed))
	tools = append(tools, catalogOf(listed, s.mcpClasses(r.Context(), g, listed))...)
	writeJSON(w, http.StatusOK, map[string]any{"grant": g.ID, "server": g.Request.Server, "account": g.Account, "tools": tools})
}

// setTools is the asking agent choosing, from the catalog, the tools a
// listed grant gives the taf. The request, its text and its digest change,
// and the owner approves them on the phone; the sign-in is already held.
// askedAtOnce is the refusal of more tools on a browser: how to go on in one
// approval.
const askedAtOnce = "this grant was asked for with its tools at once, so it takes no more: ask one new request naming every tool the job needs, its writes too, with the taf's Card drafted in the same approval, never a request for one tool alone"

func (s *Server) setTools(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	body, err := readBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var req struct {
		Tools   []ToolRequest   `json:"tools"`
		Profile json.RawMessage `json:"profile"`
		// PersonWrote are the addresses that the tools are fixed to and that the person wrote or picked, as the agent's
		// program found them in its own record. Absent where the agent doesn't say (sentWhereNobodySaid).
		PersonWrote *[]string `json:"person_wrote"`
		// GaveAddress is true where the person gave any address in this chat, as that program found it: whether, and never
		// which. OpenTo is the agent's reason, by tool, for a mail tool that may write to anyone (unsaidWhoItReaches).
		GaveAddress bool              `json:"gave_address"`
		OpenTo      map[string]string `json:"open_to"`
	}
	if err := decodeStrict(body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !mayAct(me, g) {
		writeErr(w, http.StatusForbidden, "only the agent that asked for this grant, or for one an account key asked, its taf or the account's Setup, may set its tools")
		return
	}
	// Setup's own reads, if any, are its own: for a grant an account key
	// asked, the agent proposing the tools is who reads them.
	if g.Request.AskedBy == askedByAccountKey {
		g.Proposer = me.AgentID
	}
	_, _ = s.expire(r.Context(), g)
	if s.overdue(g) {
		writeErr(w, http.StatusConflict, "this grant's deadline passed: its sign-in is being revoked")
		return
	}
	// Listed, or tools set and not approved yet (the agent may revise them),
	// or connected: then the tools are added to those it has, so a taf
	// keeps one connection per vendor, and the owner approves the addition
	// once, with no second sign-in (kiff/tafs#138, the owner's retest).
	adding := g.Status == StatusConnected || (g.Status == StatusPending && g.Connected != nil)
	// A browser's tools are asked for at once, with no sign-in or catalog of
	// their own, so it never takes more, whatever its state: say that, not
	// that a connected grant isn't one (the hand-over test's red line).
	if g.Request.Browser != nil {
		writeCoded(w, http.StatusConflict, CodeCoachRequest, askedAtOnce)
		return
	}
	if !g.SignedIn || (g.Status != StatusListed && g.Status != StatusPending && g.Status != StatusConnected) {
		// Pending: the owner is already being asked, so it's the agent's to drop.
		// Any other state (failed, revoked, ended) is a real refusal, with no code.
		if g.Status == StatusPending {
			writeCoded(w, http.StatusConflict, CodeGrantPending, "only a listed or connected grant takes tools; this one is "+g.Status)
			return
		}
		writeErr(w, http.StatusConflict, "only a listed or connected grant takes tools; this one is "+g.Status)
		return
	}
	// Setup's reads alone are never an approval of their own (the Eval's
	// third tap): they come with the taf's tools.
	ask := askedTools{tenant: g.Tenant, agent: g.Request.Agent, kind: g.Request.Kind, server: g.Request.Server, field: "tool", on: g, classed: true}
	ask.already.add(setupReadsAlone(req.Tools))
	// A direct Stripe connection that asks for the refund takes planque's
	// whole request, its case reads and its reviewed profile: a refund's
	// money rules are never a model's draft (stripe_refunds.go).
	reviewed := false
	// The refund's request on a sign-in that holds only Setup's field read
	// (stripeRefundsFresh): planque's reviewed profile is its first.
	refundOnSetupRead := false
	if s.stripeRefundsFor(g.Tenant) && stripeRefundsGrant(g) && asksStripeRefund(req.Tools) {
		details, fresh := stripeRefundsFresh(g)
		if !fresh {
			writeCoded(w, http.StatusConflict, CodeCoachRequest, "refunds go on a connection of their own here: ask for them on this sign-in, with request {reuse: \""+g.ID+"\"}, the read of the charge and the refund with it in unit_lookup, or on a new Stripe connection")
			return
		}
		if req.Tools, req.Profile, err = stripeRefundsAsk(req.Tools, req.Profile, g.Account, g.AccountLive, g.ID, vendorName(g)); err != nil {
			s.fail(w, r, err)
			return
		}
		if details != nil {
			// The sign-in connected Setup's field read already: the refund's
			// request keeps that one, under its name, and asks the other four.
			// It replaces the request's own field read, which stripeRefundTools
			// puts first, and never anything else.
			if req.Tools, err = refundKeepsSetupRead(req.Tools, *details); err != nil {
				s.fail(w, r, err)
				return
			}
			if req.Profile, err = stripeRefundsProfile(req.Tools, vendorName(g)); err != nil {
				s.fail(w, r, err)
				return
			}
			req.Tools = req.Tools[1:]
			refundOnSetupRead = len(activeProfile(g)) == 0
		}
		reviewed = true
	}
	if g.Request.Connector != nil {
		// A reused sign-in's first tools take the Setup reads asked with it.
		if g.Status == StatusListed && g.Request.Reuse != "" && len(g.Request.SetupReads) > 0 {
			ask.already.add(keptSetupReads(g.Request.Connector.Toolkit, req.Tools, g.Request.SetupReads))
		}
		// A tool asked by its provider's slug is the one the catalog lists.
		asked := make([]string, len(req.Tools))
		for i := range req.Tools {
			asked[i] = label(req.Tools[i].Tool)
			req.Tools[i].Tool = connectorToolName(g.Request.Connector.Toolkit, req.Tools[i].Tool)
		}
		refused, err := s.selectConnectorTools(r.Context(), g, req.Tools, asked)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		ask.already.add(refused)
		ask.already.add(sentWhereNobodySaid(g, req.Tools, req.PersonWrote))
		if req.PersonWrote != nil || req.GaveAddress { // an agent that says what its person wrote, and so knows open_to
			ask.already.add(unsaidWhoItReaches(g, req.Tools, req.GaveAddress, openAsServed(g.Request.Connector.Toolkit, req.OpenTo)))
		}
	}
	// Chosen from the catalog planque's served rule gives now, never one kept
	// under an earlier rule.
	if !s.currentCatalog(w, r, g) {
		return
	}
	// One asked for with its tools at once kept no list: what its app lists now stands for it.
	listed := g.Catalog
	if g.Request.Connector == nil && g.Request.API == nil && len(listed) == 0 {
		if listed, err = s.listedNow(r.Context(), g); err != nil {
			s.log().WarnContext(r.Context(), "tools to add weren't listed", slog.String("grant", g.ID), logerr.Attr("error", err))
			writeErr(w, http.StatusBadGateway, "couldn't list the tools at "+serverOf(g)+": "+err.Error())
			return
		}
		if len(listed) == 0 {
			writeErr(w, http.StatusConflict, "nothing can be added to this grant: "+noneServed(serverOf(g), -1))
			return
		}
	}
	// What it has: on a connected grant, its tools; while an addition waits,
	// the tools it had before it (the addition is revised).
	var has []ToolRequest
	switch {
	case g.Status == StatusConnected:
		has = g.Request.Tools
	case adding:
		has = g.Connected
	}
	if len(req.Tools) == 0 || len(has)+len(req.Tools) > maxTools {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("tools must name 1 to %d of the catalog's tools", maxTools-len(has)))
		return
	}
	all := append(slices.Clone(has), req.Tools...)
	// Adding to a grant whose profile the owner approved: a profile of the
	// new operations alone is merged into the approved one, which stays as
	// it is. The caller never has the approved profile's bytes to repeat.
	if adding {
		req.Profile = withApprovedOperations(activeProfile(g), req.Profile, req.Tools)
	}
	ask.byProfile = len(req.Profile) > 0
	sentProfile := req.Profile
	var approved json.RawMessage
	if adding {
		approved = activeProfile(g)
	}
	var otherApp, misfit error
	vendor := ""
	if c := g.Request.Connector; c != nil {
		vendor, otherApp = c.Title, connectorProfileVendor(sentProfile, c.Title)
	}
	req.Profile, misfit = deriveProfileFields(sentProfile, all, reviewed)
	if misfit == nil {
		req.Profile, misfit = sayWhoReached(g, req.Profile, approved, all)
	}
	header := ""
	if g.Request.API != nil && g.Request.API.VersionPin != nil {
		header = g.Request.API.VersionPin.Name
	}
	if g.Request.Application != nil {
		header = g.Request.Application.Definition.VersionHeader
	}
	bound := bindProfileTransport(sentProfile, g.Request.API, g.Request.Server, header)
	if misfit != nil || otherApp != nil || bound != nil || g.Request.Connector != nil && len(sentProfile) == 0 {
		ask.misfit = profileMisfit(sentProfile, draftedFor(g.Request.API, vendor, approved), req.Tools, otherApp, misfit, bound)
	} else {
		for i := range has {
			if !sameToolSettings(has[i], all[i]) {
				writeErr(w, http.StatusConflict, "adding tools cannot change the existing tools' measurements")
				return
			}
		}
		req.Tools = all[len(has):]
	}
	originalNames := toolNames(req.Tools)
	moreOfAPI := false
	if pinnedAPI(g) {
		if ask.snap, moreOfAPI, ask.unread, err = s.widenAPI(r.Context(), g, has, req.Tools); err != nil {
			s.fail(w, r, err)
			return
		}
		if len(listed) == 0 {
			// Whether one only looks is its description's to say (apiToolsCheck).
			listed, ask.classed = listedOperations(ask.snap), false
		}
	}
	ask.already.add(hadAlready(has, req.Tools, g.ID))
	ask.tools, ask.approved, ask.listed, ask.profile = req.Tools, has, listed, req.Profile
	if len(ask.profile) == 0 {
		ask.profile = g.Request.Profile
	}
	for _, c := range listed {
		ask.names = append(ask.names, c.Name)
	}
	// A refund connection's fields are planque's own, checked before the refund is first sent.
	ask.fieldsLater = reviewed && stripeRefundsGrant(g)
	refused, err := s.refused(r.Context(), ask)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if refused != nil {
		writeRefusal(w, refused)
		return
	}
	for i := range req.Tools {
		if req.Tools[i].Name == "" {
			req.Tools[i].Name = toolKey(req.Tools[i].Tool, g.ID)
		}
	}
	if err := s.freeNames(r.Context(), tenant, g.ID, g.Tools, req.Tools); err != nil {
		s.fail(w, r, err)
		return
	}
	if req.Profile, err = renameProfile(req.Profile, originalNames, req.Tools); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if adding && !refundOnSetupRead && !unchangedProfile(activeProfile(g), req.Profile) {
		writeErr(w, http.StatusConflict, "adding tools cannot change or remove the existing profile")
		return
	}
	if adding && g.Status == StatusConnected {
		g.ConnectedProfile = slices.Clone(g.Request.Profile)
	}
	if len(has) > 0 {
		// The same widening as another connection's on this sign-in or key, said the same way, and once.
		g.OnlyLooked = false
		if !changing(has) {
			with := *g
			with.Request.Tools = all
			if g.OnlyLooked, err = s.onlyLooked(r.Context(), &with); err != nil {
				s.fail(w, r, err)
				return
			}
		}
	}
	// Tools revised before their approval: what was declared for them goes, and the new ones are declared below.
	// It goes before the grant is saved: if the save fails, the record still names tools KIFF no longer has,
	// which is harmless, since taking them out again treats KIFF's "not found" as done.
	if adding && g.Status == StatusPending {
		if err := s.undeclareAddition(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
	} else if g.Declared && g.SignedIn {
		if err := s.undeclare(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if g.Request.Connector != nil {
		if err := bindConnectorTools(g, all); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	g.Request.Profile = req.Profile
	if !adding {
		g.Request.Tools = req.Tools
		g.says(saidChosen)
		g.SignedInBy = g.signedInBy()
		g.Status, g.Approval = StatusPending, nil
		g.event(s.now(), "tools set by "+me.AgentID+"; waiting for the owner's approval")
	} else {
		if g.Status == StatusConnected {
			g.Connected = slices.Clone(g.Request.Tools)
		}
		g.Request.Tools = append(slices.Clone(g.Connected), req.Tools...)
		// The owner reads what's added first, then the whole connection, as
		// it will be: the approval signs all of it. The earlier approval
		// stays on the grant until this one replaces it.
		g.says(saidAdded)
		g.Status, g.HeldUntil = StatusPending, s.now().Add(holdTTL).UTC()
		g.event(s.now(), fmt.Sprintf("%d tools added by %s; waiting for the owner's approval; its %d tools keep working meanwhile", len(req.Tools), me.AgentID, len(g.Connected)))
	}
	if g.Digest, err = digest(g.Request); err != nil {
		s.fail(w, r, err)
		return
	}
	// Kept first: its tools are read from it as they're declared. An operation nobody was given yet is of no use to a call.
	if moreOfAPI {
		if err := s.saveSnapshot(r.Context(), tenant, g.ID, ask.snap); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	// The tools in KIFF while they wait, so the Card can be drafted over them and signed with this approval.
	if adding {
		s.declareAddition(r.Context(), g)
	} else {
		s.declareStanding(r.Context(), g)
	}
	v := s.view(r, g)
	if declares(g) {
		if _, err := s.connectorKey(r.Context(), tenant); errors.Is(err, errNotFound) {
			v.Reason = waitsForAPhone
		}
	}
	v.LessWhenFixed = lessWhenFixed(g, justSet(g, adding))
	writeJSON(w, http.StatusOK, v)
}

// toolLess is one tool of LessWhenFixed: its name as set, the provider's own for it, what KIFF's row says, the values of it
// the request leaves unmet, and the two ways to meet each.
type toolLess struct {
	Tool string `json:"tool"`
	Slug string `json:"slug"`
	connector.LessWhen
	Unmet []string `json:"unmet"`
	Ways  string   `json:"ways"`
}

// lessWays says the two ways to meet a value of LessWhenFixed.
const lessWays = "Set the tool again with each unmet value either fixed as given here, or left among the tool's arguments (KIFF then sets it itself, as given here). A value named nowhere is cut from the tool, and KIFF can't set it."

// justSet are the tools a call just set: on an addition, those after the connected ones it keeps; else all of them.
func justSet(g *Grant, adding bool) []ToolRequest {
	if adding && len(g.Connected) <= len(g.Request.Tools) {
		return g.Request.Tools[len(g.Connected):]
	}
	return g.Request.Tools
}

// lessWhenFixed is LessWhenFixed for the tools just set: each of a managed app's tools, by its definition in the request,
// that KIFF's reviewed row says is less with values it leaves unmet. The ones set before, on an addition, are named by
// nothing: what's said is about what was just asked.
func lessWhenFixed(g *Grant, set []ToolRequest) []toolLess {
	if g.Request.Connector == nil {
		return nil
	}
	var out []toolLess
	for _, t := range set {
		i := slices.IndexFunc(g.Request.Connector.Tools, func(d connector.Tool) bool { return d.Alias() == t.Tool })
		if i < 0 {
			continue
		}
		d := g.Request.Connector.Tools[i]
		open := func(name string) bool { _, ok := t.settable(name); return ok }
		if w, unmet := connector.KIFFLessWhen(d.Toolkit, d.Slug, t.Fixed, open); len(unmet) > 0 {
			out = append(out, toolLess{Tool: t.Name, Slug: d.Slug, LessWhen: w, Unmet: unmet, Ways: lessWays})
		}
	}
	return out
}

// expire ends a sign-in nobody confirmed in time: its token is revoked at
// the vendor and the grant fails. A sign-in that is never confirmed would
// otherwise keep a live token at the vendor, so every read of the grant
// (status, list, export) checks, as confirm does.
// expire ends g if its deadline passed: its tokens revoked at the vendor
// and dropped, then g saved as failed. ended says it did. An error leaves g
// as stored, its tokens kept until the vendor confirms revoking them, for
// the next sweep or read to try again (kiff/planque#23).
func (s *Server) expire(ctx context.Context, g *Grant) (ended bool, err error) {
	if g.registering() && !g.RegisterBy.IsZero() && s.now().After(g.RegisterBy) {
		// A registration in KIFF cut off mid-way (planque's run timed out or
		// stopped): what may be in KIFF leaves it, the sign-in is revoked, and
		// the grant fails, so it never reads as connecting for ever.
		var names []string
		for _, t := range g.Tools {
			names = append(names, t.Name)
		}
		err := s.undo(ctx, g, names, "its tools' registration in KIFF didn't finish; nothing stays connected")
		var failed connectFailed
		if err != nil && !errors.As(err, &failed) {
			return false, err
		}
		return true, nil
	}
	if g.renewing() && s.now().After(g.Renewal.By) {
		// A new sign-in for a connected grant that wasn't done in time: it
		// goes, and the one in use stays, with its tools.
		was := *g
		if err := s.dropRenewal(ctx, g); err != nil {
			*g = was
			return false, err
		}
		g.event(s.now(), "the new sign-in wasn't confirmed in time; the connection stays as it was")
		if err := s.saveGrant(ctx, g); err != nil {
			*g = was
			return false, err
		}
		return false, nil
	}
	if g.Status == StatusPending && g.Connected != nil && !g.HeldUntil.IsZero() && s.now().After(g.HeldUntil) {
		// Tools added to a connected grant and never approved: they go, and
		// the grant stays connected with what it had. Its sign-in is in use.
		// Unless what it had is Setup's reads alone: the owner approved those
		// for a draft, not a taf, so no taf is using the sign-in and it goes.
		if g.connectFirst() && onlySetupReads(g.Connected) {
			return s.endDraft(ctx, g, FailedToolsNotApprovedInTime, "its tools were not approved within a day; the sign-in was revoked")
		}
		if err := s.dropAddition(ctx, g, "the added tools were not approved within a day; what it had stays connected"); err != nil {
			return false, err
		}
		return false, nil
	}
	if g.abandonedDraft(s.now()) {
		return s.endDraft(ctx, g, FailedNoToolsAsked, "no tools were asked for within a week of Setup's reads; the sign-in was revoked")
	}
	if g.signingInAgain() && s.overdue(g) {
		// A new sign-in for a signed-out connection that wasn't finished, or never confirmed: it goes, and the connection
		// waits signed out as it was. It never fails: its tools and its Card weren't the new sign-in's to lose.
		return false, s.endNewSignIn(ctx, g, "the new sign-in wasn't finished in time; still waiting for the owner to sign in again")
	}
	var reason, cause string
	held := g.SignedIn && (g.Status == StatusListed || g.Status == StatusPending)
	switch {
	case g.Request.Connector != nil && g.Status == StatusApproved && !g.HeldUntil.IsZero() && s.now().After(g.HeldUntil):
		reason, cause = "the sign-in deadline passed; the connector was disabled", FailedNoSignInInTime
	case held && !g.HeldUntil.IsZero() && s.now().After(g.HeldUntil):
		reason, cause = "its tools were not approved within a day; the sign-in was revoked", FailedToolsNotApprovedInTime
	case g.Status == StatusSignedIn && s.now().After(g.ConfirmBy):
		reason, cause = "the sign-in was not confirmed in time; its token was revoked", FailedNoSignInInTime
	case g.waitsForSignIn() && s.overdue(g):
		// Approved and never signed in within pendingTTL: it holds no sign-in
		// or key to revoke, so it only ends, its record kept, and tools
		// declared for it leave KIFF first.
		if err := s.undeclare(ctx, g); err != nil {
			return false, err
		}
		was := *g
		g.HeldUntil = time.Time{}
		from := g.Status
		g.Status, g.FailedCause, g.Reason = StatusFailed, FailedNoSignInInTime, "nobody signed in within 7 days of the owner's approval"
		g.event(s.now(), "failed: "+g.Reason)
		if err := s.saveGrant(ctx, g); err != nil {
			*g = was
			return false, err
		}
		s.logEnded(ctx, g, from, "planque's sweep")
		s.log().InfoContext(ctx, "approved grant never signed in", slog.String("grant", g.ID))
		return true, nil
	case g.waitsForApproval() && s.overdue(g):
		// Nobody signed it within pendingTTL: it holds no sign-in or key of
		// its own, so it only ends, its record kept, and tools declared for
		// it leave KIFF first.
		if err := s.undeclare(ctx, g); err != nil {
			return false, err
		}
		if err := s.letGo(ctx, g); err != nil {
			return false, err
		}
		was := *g
		g.HeldUntil = time.Time{}
		from := g.Status
		g.Status, g.FailedCause, g.Reason = StatusFailed, FailedNoYesInTime, "not approved in time: nobody signed the request within 7 days"
		g.event(s.now(), "failed: "+g.Reason)
		if err := s.saveGrant(ctx, g); err != nil {
			*g = was
			return false, err
		}
		s.logEnded(ctx, g, from, "planque's sweep")
		s.log().InfoContext(ctx, "request not approved in time", slog.String("grant", g.ID))
		return true, nil
	default:
		return false, nil
	}
	// Tools declared while they waited leave KIFF before the sign-in goes.
	if err := s.undeclare(ctx, g); err != nil {
		return false, err
	}
	if err := s.revokeNow(ctx, g); err != nil {
		return false, err
	}
	if g.Request.Connector != nil {
		reason = "the connection deadline passed; provider access is disabled and upstream credential revocation is pending"
	}
	was := *g
	g.HeldUntil, g.ConfirmHash, g.ConfirmBy = time.Time{}, "", time.Time{}
	from := g.Status
	g.Status, g.FailedCause, g.Reason = StatusFailed, cause, reason
	g.event(s.now(), "failed: "+reason)
	if err := s.saveGrant(ctx, g); err != nil {
		*g = was
		return false, err
	}
	s.logEnded(ctx, g, from, "planque's sweep")
	s.log().InfoContext(ctx, "expired sign-in revoked", slog.String("grant", g.ID), slog.String("reason", reason))
	return true, nil
}

// onlySetupReads says every tool in ts is one of Setup's reads, and there is
// at least one: a connection nothing but the draft's own reads uses.
func onlySetupReads(ts []ToolRequest) bool {
	return len(ts) > 0 && !slices.ContainsFunc(ts, func(t ToolRequest) bool { return !t.SetupReads })
}

// connectFirst says g was asked for as a connection first: Setup's reads
// named on the request (grants.go connectSetupReads), the taf's tools to come
// later as an addition. Only that path keeps Request.SetupReads. A catalog
// entry that lists its tools marks the reads Setup uses on the taf's own
// grant (markEntrySetupReads) and clears it, so such a taf, a read-only one
// whose every tool is marked, is never taken for a draft.
func (g *Grant) connectFirst() bool { return len(g.Request.SetupReads) > 0 }

// draftOnReads says g is a connection first holding nothing but Setup's
// reads: connected, nothing waiting for the owner, no tool of the taf's own.
func (g *Grant) draftOnReads() bool {
	return g.connectFirst() && g.Status == StatusConnected && len(g.Pending) == 0 && len(g.Tools) > 0 &&
		!slices.ContainsFunc(g.Tools, func(t GrantedTool) bool { return !t.SetupReads })
}

// abandonedDraft says g is a draft that never asked for tools: a connection
// first holding Setup's reads alone (draftOnReads) a week past its request
// (pendingTTL: an app may be connected one evening and its taf set up the
// next). The week runs from the request, not from the sign-in, so activity
// can't extend it; a request is signed within minutes in practice. A
// connection with only the reads a week on belongs to a taf nobody built;
// the sign-in it holds is revoked.
func (g *Grant) abandonedDraft(now time.Time) bool {
	if !g.draftOnReads() {
		return false
	}
	asked, err := time.Parse(time.RFC3339, g.Request.CreatedAt)
	return err == nil && now.After(asked.Add(pendingTTL))
}

// endDraft ends a draft whose tools nobody approved within their day, when
// all its connection had was Setup's reads (kiff/planque#320's rule for
// the sign-in: a sign-in another connection still uses stays, kept for the
// sweep to revoke). The tools it declared and Setup's reads leave KIFF, the
// sign-in is revoked, and the grant fails; an error leaves g as stored, for
// the next sweep or read to try again.
func (s *Server) endDraft(ctx context.Context, g *Grant, cause, reason string) (ended bool, err error) {
	was := *g
	if err := s.undeclareAddition(ctx, g); err != nil {
		*g = was
		return false, err
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		*g = was
		return false, fmt.Errorf("open the KIFF connector key to take the reads out: %w", err)
	}
	for _, t := range g.Tools {
		if err := s.KIFF.Disconnect(ctx, key, t.Name); err != nil {
			*g = was
			return false, fmt.Errorf("KIFF kept %s: %w", t.Name, err)
		}
	}
	if err := s.revokeNow(ctx, g); err != nil {
		*g = was
		return false, err
	}
	from := g.Status
	g.Tools, g.Connected, g.Pending, g.Transport, g.Transports, g.PendingTransport, g.Declared = nil, nil, nil, "", nil, "", false
	g.HeldUntil = time.Time{}
	g.Status, g.FailedCause, g.Reason = StatusFailed, cause, reason
	g.event(s.now(), "failed: "+reason)
	if err := s.saveGrant(ctx, g); err != nil {
		*g = was
		return false, err
	}
	s.logEnded(ctx, g, from, "planque's sweep")
	s.log().InfoContext(ctx, "expired draft's sign-in revoked", slog.String("grant", g.ID))
	return true, nil
}

// revokeNow revokes g's tokens at the vendor, then drops them. A token
// planque can't open, or one the vendor didn't confirm revoking, is kept,
// so revoking can be tried again: dropping it would leave it live at the
// vendor with no way to revoke it.
func (s *Server) revokeNow(ctx context.Context, g *Grant) error {
	_, err := s.revokeUnlessUsed(ctx, g)
	return err
}

// letGo ends a request's use of another grant's sign-in or key: that one stays with the grants that use it, and is revoked
// where this request was the last to.
func (s *Server) letGo(ctx context.Context, g *Grant) error {
	if g.TokenOf == "" {
		return nil
	}
	return s.revokeNow(ctx, g)
}

// revokeUnlessUsed is revokeNow, and says whether it kept the sign-in for
// another grant instead of revoking it: kept is true only when nothing was
// revoked.
func (s *Server) revokeUnlessUsed(ctx context.Context, g *Grant) (kept bool, err error) {
	// A new sign-in still waiting for the phone's confirmation is g's own:
	// it's kept until the vendor confirms revoking it, and its error is
	// returned, but the sign-in in use is revoked all the same, never left
	// waiting on it.
	var renewal error
	if err := s.dropRenewal(ctx, g); err != nil {
		renewal = fmt.Errorf("revoke the new sign-in waiting for confirmation: %w", err)
	}
	// A sign-in another grant uses is theirs too: it stays, indexed so the
	// sweep revokes it once no live grant uses it.
	// A sign-in kept for another connection only because the two may be on one account is given back by the sweep once g has
	// ended. One that ends while g goes on (cancelled, or never confirmed in time) would wait there for nothing, so it's
	// revoked as before: only the same sign-in keeps it then.
	if users, err := s.signInUsers(ctx, g, !g.live()); err != nil {
		return false, errors.Join(renewal, fmt.Errorf("%w: %w", errUsersUnread, err))
	} else if len(users) > 0 {
		return true, errors.Join(renewal, s.markKept(ctx, g, users[0]))
	}
	return false, errors.Join(renewal, s.revokeUnused(ctx, g))
}

// revokeUnused revokes g's sign-in, which no other grant uses, at the vendor
// or the connection provider, and drops its token.
func (s *Server) revokeUnused(ctx context.Context, g *Grant) error {
	if g.Request.Connector != nil {
		return s.revokeConnector(ctx, g)
	}
	// A reused sign-in is the other grant's to revoke, unless that one is
	// gone and this is the last on it; a key has no revocation at the
	// vendor, so it's deleted here (kiff/planque#64).
	if g.TokenOf != "" {
		return s.revokeLastOnShared(ctx, g)
	}
	if g.Request.Kind == KindAPIKey {
		if _, _, err := s.KV.Delete(ctx, tenantPK(g.Tenant), skToken(g.ID)); err != nil {
			return fmt.Errorf("drop the key: %w", err)
		}
		return nil
	}
	tok, _, err := s.openToken(ctx, g)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open the sign-in's token to revoke it: %w", err)
	}
	for _, t := range []struct{ tok, hint string }{{tok.Refresh, "refresh_token"}, {tok.Access, "access_token"}} {
		if t.tok == "" {
			continue
		}
		if err := s.revokeToken(ctx, g, t.tok, t.hint); err != nil {
			return fmt.Errorf("the vendor did not confirm revoking the %s: %w", t.hint, err)
		}
	}
	if _, _, err := s.KV.Delete(ctx, tenantPK(g.Tenant), skToken(g.ID)); err != nil {
		return fmt.Errorf("drop the revoked token: %w", err)
	}
	return nil
}

// approve is the owner's Face ID on the phone: it signs this request,
// whose body names the grant's digest. Only then does planque register
// itself at the vendor and hand back the vendor's own sign-in link.
func (s *Server) approve(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	s.approveGrant(w, r, sr, false)
}

// connectFresh is approve for a signed-out managed connection whose account
// can't be compared (no name was kept): a new sign-in that isn't held to the
// old account, which the signed-out connections on that account share.
func (s *Server) connectFresh(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	s.approveGrant(w, r, sr, true)
}

// Codes for an approval planque refuses, so the app and Coach go by the code
// and the person reads the refusal's words (words.Refused) in their language,
// never planque's English. Nothing was approved under any of them.
const (
	CodeApprovalNotThis        = "approval_not_this"         // the signed approval isn't this grant's request as it stands
	CodeApprovalWordsUnsigned  = "approval_words_unsigned"   // tools added, signed over the request alone (digest_v 1)
	CodeApprovalNoTools        = "approval_no_tools"         // no tools set to approve yet
	CodeApprovalWithKey        = "approval_with_key"         // an API key's grant, approved with its key
	CodeApprovalProviderSignIn = "approval_provider_sign_in" // a connection provider's sign-in, signed in again by connecting anew
	CodeApprovalSharedSignIn   = "approval_shared_sign_in"   // it uses another connection's sign-in
	CodeApprovalConnected      = "approval_connected"        // already connected
	CodeApprovalRemoved        = "approval_removed"          // disconnected
	CodeApprovalFailed         = "approval_failed"           // its setup failed (see the grant's reason)
	CodeApprovalLate           = "approval_late"             // its deadline passed
	CodeApprovalNotNow         = "approval_not_now"          // any other state
)

// statusRefused is the code and the person's words for approving a grant
// in a status that can't be approved, never the status itself.
func statusRefused(status string, said words.Refused) (string, string) {
	switch status {
	case StatusConnected:
		return CodeApprovalConnected, said.Connected
	case StatusDisconnected, StatusEnding:
		return CodeApprovalRemoved, said.Removed
	case StatusFailed:
		return CodeApprovalFailed, said.Failed
	}
	return CodeApprovalNotNow, said.NotNow
}

// askedLang is the language of the app asking, for the words it shows the
// person: its Accept-Language, else the language g's app asked in.
func askedLang(r *http.Request, g *Grant) string {
	if a := r.Header.Get("Accept-Language"); a != "" {
		return words.Pick("", a)
	}
	return words.Pick(g.Lang, "")
}

func (s *Server) approveGrant(w http.ResponseWriter, r *http.Request, sr signedRequest, fresh bool) {
	var req struct {
		Digest  string          `json:"digest"`
		Profile *ProfileDigests `json:"kiff_profile,omitempty"`
		// ChromeSitesSig is the phone's signature over an extension grant's
		// sites (tafs-chrome/sites/v1), carried in this signed approval.
		ChromeSitesSig string `json:"chrome_sites_sig,omitempty"`
		// ChromeScope "full" is the owner's own choice, in their signed
		// approval, of the full scope for a grant in their Chrome
		// (chrome_full.go): ChromeSitesSig is then the phone's v2 signature.
		// Only here and in a site change's approval, never in an ask.
		ChromeScope string `json:"chrome_scope,omitempty"`
		// Kinds and KindsSaid are the person's "it only reads", by KIFF's
		// tool name, with the digest of the lines read for them by Card:
		// only on the approve of Setup's reads asked again, for KIFF to
		// judge (setup_reads_ask.go).
		Kinds     map[string]string `json:"kinds,omitempty"`
		KindsSaid map[string]string `json:"kinds_said,omitempty"`
		// WithSHA256 is, on a fresh yes alone, the hash of the list of connections it brings back as the phone drew it
		// (freshMovesSHA256): the yes goes on only where that list is still the one planque works out now.
		WithSHA256 string `json:"with_sha256,omitempty"`
	}
	if err := decodeStrict(sr.body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if sr.approval.Tap && !g.opensByATap() {
		s.fail(w, r, errNeedsSignature)
		return
	}
	if a := g.SetupReadsAsk; a != nil && req.Digest != "" && req.Digest == a.Digest {
		if req.Profile != nil || req.ChromeSitesSig != "" || req.ChromeScope != "" || fresh {
			writeErr(w, http.StatusBadRequest, "the approve of Setup's reads asked again is {digest, kinds?, kinds_said?}")
			return
		}
		s.approveSetupReadsAsk(w, r, sr, g, req.Kinds, req.KindsSaid)
		return
	}
	if req.WithSHA256 != "" && !fresh {
		writeErr(w, http.StatusBadRequest, "with_sha256 goes only on a fresh sign-in's approve: it's the list of connections that yes brings back")
		return
	}
	if req.Kinds != nil || req.KindsSaid != nil {
		writeErr(w, http.StatusBadRequest, "kinds go only on the approve of Setup's reads asked again on a connected grant: a first request's reads aren't at KIFF yet, so there's nothing to say they only read")
		return
	}
	said := words.ApproveRefused(askedLang(r, g))
	g.takesUp = s.liveSignInFor(r.Context(), g)
	lang, text, ok := g.signed(req.Digest)
	if !ok && g.takesUp != nil {
		// Signed over the words that say a new sign-in (the list's row, or before the live one was there): a new sign-in,
		// as they read.
		g.takesUp = nil
		lang, text, ok = g.signed(req.Digest)
	}
	if !ok {
		writeWorded(w, http.StatusConflict, CodeApprovalNotThis, "the signed digest is not this grant's: nothing was granted", said.NotThis)
		return
	}
	// Tools added to a connected grant widen what it reaches. Once the view
	// carries digest_v 2 (DigestV2), every app signs the words it showed, so a
	// signature over the request alone (v1, no words) proves nobody read them:
	// it adds nothing.
	if text == "" && s.DigestV2 && g.Connected != nil && g.Status == StatusPending {
		writeWorded(w, http.StatusConflict, CodeApprovalWordsUnsigned, "tools added to a connection are signed over the words shown with them (digest_v 2), not over the request alone: nothing was added", said.WordsUnsigned)
		return
	}
	sr.approval.Lang, sr.approval.Text = lang, text
	keepLang(r, g)
	if err := profileApproval(g.Request.Profile, req.Profile); err != nil {
		s.fail(w, r, err)
		return
	}
	if g.Status == StatusListed {
		writeWorded(w, http.StatusConflict, CodeApprovalNoTools, "this grant has no tools to approve yet", said.NoTools)
		return
	}
	// An API-key grant is approved with its key (POST …/key); once the key is
	// held, tools set on it are approved here, with no second key. A key is
	// replaced there too, once connected.
	if g.Request.Kind == KindAPIKey && g.TokenOf == "" && (!g.SignedIn || g.Status == StatusNeedsReconnect || g.Status == StatusConnected) {
		writeWorded(w, http.StatusConflict, CodeApprovalWithKey, "this grant is approved with its key: POST …/key, signed, with the key in "+KeyHeader, said.WithKey)
		return
	}
	if g.Status == StatusConnected {
		// Signing in again on a connected grant (gap 13 of kiff/tafs#476): a
		// sign-in of its own, at a vendor that signs in planque itself.
		switch {
		case g.Request.Connector != nil:
			writeWorded(w, http.StatusConflict, CodeApprovalProviderSignIn, "this app signs in through "+vendorName(g)+"'s connection provider, where planque can't tell which account a new sign-in is: to sign in again, disconnect it and connect it again", fmt.Sprintf(said.ProviderF, vendorName(g)))
			return
		case g.TokenOf != "":
			writeWorded(w, http.StatusConflict, CodeApprovalSharedSignIn, "this connection uses another connection's sign-in: sign in again on that one, and every connection that uses it gets the new sign-in", said.SharedSignIn)
			return
		case g.Request.Kind == KindBrowser || g.Request.Kind == KindAPIKey:
			code, worded := statusRefused(g.Status, said)
			writeWorded(w, http.StatusConflict, code, "this grant is "+g.Status, worded)
			return
		}
	} else if !takesApproval(g.Status) {
		code, worded := statusRefused(g.Status, said)
		writeWorded(w, http.StatusConflict, code, "this grant is "+g.Status, worded)
		return
	}
	_, _ = s.expire(r.Context(), g)
	if g.Status == StatusFailed {
		writeWorded(w, http.StatusConflict, CodeApprovalFailed, "this grant is failed: "+g.Reason, said.Failed)
		return
	}
	if s.overdue(g) {
		writeWorded(w, http.StatusConflict, CodeApprovalLate, "this grant's deadline passed: its sign-in is being revoked", said.Late)
		return
	}

	if g.waitsForItsPerson(sr.approval) {
		lang, _ := speech(r, g)
		writeWorded(w, http.StatusForbidden, CodeNotTheirSignIn, errNotTheirSignIn.Error(), words.NotYourSignInIn(lang))
		return
	}

	if g.signingInAgain() && !g.goesOnWith(sr.approval, fresh, s.now()) {
		// Another press while a new sign-in is under way, from this device or another: that one ends, and this yes starts
		// its own, as from signed out.
		if g.Approval == nil || !g.Approval.SameSigner(sr.approval) {
			g.SignInsAfter = s.now().UTC() // the other device's link connects nothing now
		}
		if err := s.endNewSignIn(r.Context(), g, "a new sign-in was asked for "+sr.approval.Who()+"; the unfinished one ended"); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if fresh && !g.signingInAgain() {
		// A fresh yes moves the connection's own person's other connections (freshConnector), and its card lists theirs: so
		// only that person gives it, and the list and the move always go by one person.
		if g.isSomebodyElses(sr.approval.Subject) {
			lang, _ := speech(r, g)
			writeWorded(w, http.StatusForbidden, CodeNotTheirSignIn, errNotTheirSignIn.Error(), words.NotYourSignInIn(lang))
			return
		}
		// The list the phone drew and signed is the one this yes moves, or nothing is: worked out again now, by the rule
		// that moves them (movesFresh), and refused where it moved since it was read.
		moves, readErr := s.freshMovesRead(r.Context(), g)
		// A yes that names no list moves only what its card can't have hidden: this connection alone. Any other it would
		// bring back was on a list its person had to be shown, and the yes says which by its hash. A list that can't be
		// read can't be said to be this connection alone.
		if req.WithSHA256 == "" && s.FreshListSigned && readErr != nil {
			writeWorded(w, http.StatusServiceUnavailable, CodeFreshListUnsigned, "the connections this yes would bring back couldn't be read: nothing was granted; try again", said.ListUnread)
			return
		}
		if req.WithSHA256 == "" && s.FreshListSigned && len(moves) > 1 {
			writeWorded(w, http.StatusConflict, CodeFreshListNeedsUpdate, "this yes doesn't say which connections it brings back, and others would come back with this one: nothing was granted; update the app and say yes again", said.UpdateApp)
			return
		}
		if req.WithSHA256 != "" && freshMovesSHA256(moves) != req.WithSHA256 {
			writeWorded(w, http.StatusConflict, CodeFreshListChanged, "the connections this yes brings back changed since they were read: nothing was granted", said.NotThis)
			return
		}
		s.connectFreshConnector(w, r, sr, g, moves)
		return
	}
	if g.takesUp != nil && !fresh && g.Status == StatusNeedsReconnect && !g.Reconnect {
		switch {
		case text == "":
			// Only over the words that say so: a yes to the request alone never takes a sign-in up.
			writeWorded(w, http.StatusConflict, CodeApprovalNotThis, "a yes that takes up a live sign-in is signed over its words (digest_v 2): nothing was granted", said.NotThis)
		case sr.approval.Subject == "" || sr.approval.Subject != g.takesUp.signedInBy():
			writeWorded(w, http.StatusForbidden, CodeNotTheirSignIn, errNotTheirSignIn.Error(), words.NotYourSignInIn(lang))
		default:
			s.takeUpLive(w, r, sr, g)
		}
		return
	}
	if g.Request.Connector != nil {
		s.approveConnector(w, r, sr, g)
		return
	}
	if extension := g.Request.Browser != nil && g.Request.Browser.Driver == DriverExtension; extension || req.ChromeSitesSig != "" {
		if msg := s.chromeApprovable(r.Context(), g, req.ChromeSitesSig); msg != "" {
			writeErr(w, http.StatusConflict, msg)
			return
		}
	}
	if msg := s.chromeScopeRefusal(g, req.ChromeScope); msg != "" {
		writeErr(w, http.StatusConflict, msg)
		return
	}
	if g.Request.Kind == KindBrowser && g.Status == StatusPending {
		// A browser grant has no vendor to sign in at: approving it
		// connects at once. A site's sign-in, when one is needed, is the
		// owner's own, later, in the live view (or in their own Chrome).
		a := sr.approval
		g.ChromeSitesSig, g.ChromeScope = req.ChromeSitesSig, req.ChromeScope
		g.Approval = &a
		g.event(s.now(), "approved "+a.Who())
		if err := s.connect(r.Context(), g, ""); err != nil {
			s.log().WarnContext(r.Context(), "connect failed", slog.String("grant", g.ID), logerr.Err(err))
			writeErr(w, http.StatusBadGateway, g.Reason)
			return
		}
		s.tellChromes(r.Context(), g.Tenant, chromeOf(g))
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	if g.SignedIn && g.Status == StatusPending {
		// Tools set on a grant whose sign-in is held: approving them
		// connects at once, with no second sign-in.
		a := sr.approval
		if g.Connected != nil {
			// The approval of the addition replaces the grant's only once it
			// connects: a failed one leaves the approval of what stays.
			if err := s.addTools(r.Context(), g, a); err != nil {
				s.log().WarnContext(r.Context(), "adding tools failed", slog.String("grant", g.ID), logerr.Err(err))
				writeErr(w, http.StatusBadGateway, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, s.view(r, g))
			return
		}
		g.Approval = &a
		g.event(s.now(), "tools approved "+a.Who())
		if err := s.connect(r.Context(), g, ""); err != nil {
			s.log().WarnContext(r.Context(), "connect failed", slog.String("grant", g.ID), logerr.Err(err))
			writeErr(w, http.StatusBadGateway, g.Reason)
			return
		}
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	if g.confirmsAgain(sr.approval, s.now()) {
		// (An app that reaches only picked files resumes once they're picked:
		// before, there's nothing to confirm, and the sign-in starts again.)
		// The device that approved approves again while the sign-in waits for
		// its confirm (the way back to the app never reached it), and the words
		// it signed name the account the sign-in is in: the sign-in is kept,
		// and a new one-use code goes to that device in this signed answer.
		// The old code no longer confirms. With no account named, or another
		// signer, the sign-in is revoked and a new link given, as before.
		code := oauth.Random(24)
		sum := sha256.Sum256([]byte(code))
		g.ConfirmHash = hex.EncodeToString(sum[:])
		g.event(s.now(), "the approving device approved again before confirming, naming the account "+g.Account+": the sign-in was kept, with a new code for that device")
		if err := s.saveGrant(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": g.Status, "account": g.Account, "confirm": code, "confirm_by": g.ConfirmBy})
		return
	}
	if g.Status == StatusSignedIn {
		// A new link replaces a sign-in nobody confirmed: its token goes.
		s.revoke(r.Context(), g)
		g.ConfirmHash, g.ConfirmBy, g.Picking = "", time.Time{}, nil
		// The words go back to the ones asked: the account they named is
		// no longer signed in, and the next sign-in names its own.
		askedWordsBack(g)
		g.event(s.now(), "an unconfirmed sign-in was revoked")
	}
	clientID := ""
	if g.Request.Application != nil {
		var registration []oauth.Registration
		registration, err = s.registration(r.Context(), g)
		if err == nil {
			clientID = registration[0].ClientID
		}
	} else {
		clientID, err = s.client(r.Context(), g.Vendor)
	}
	if err != nil {
		// Said once in the log, at the source: the vendor's host, its status and its error code, never its words.
		host := hostOf(g.Vendor.Issuer)
		var re *oauth.RegistrationError
		if errors.As(err, &re) {
			s.log().WarnContext(r.Context(), "client registration refused", slog.String("grant", g.ID), slog.String("host", host),
				slog.Int("status", re.Status), slog.String("code", re.Code))
		} else {
			s.log().WarnContext(r.Context(), "client registration failed", slog.String("grant", g.ID), slog.String("host", host), logerr.Err(err))
		}
		if re != nil && re.Refused() {
			// The vendor doesn't let planque's client sign in: nothing the owner can do now, and trying again won't help.
			s.fail(w, r, apiCoded{apiError{http.StatusBadGateway, host + " doesn't allow tafs to sign in yet, so nothing was connected. It isn't something you can change from here."}, "vendor_refused_client", ""})
			return
		}
		writeErr(w, http.StatusBadGateway, "Couldn't register with "+host+": "+err.Error())
		return
	}
	pkce := oauth.NewPKCE()
	state := oauth.Random(24)
	sealed, err := s.Sealer.Seal(r.Context(), []byte(pkce.Verifier), map[string]string{"tenant": g.Tenant, "grant": g.ID, "kind": "pkce"})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	exp := s.now().Add(signInTTL)
	err = putDoc(r.Context(), s.KV, store.Item{PK: pkSignIn(state), SK: "-", TTL: exp.Unix()},
		pendingSignIn{Tenant: g.Tenant, Grant: g.ID, Verifier: sealed, Expires: exp}, store.Cond{NotExists: true})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	a := sr.approval
	switch {
	case g.Status == StatusConnected:
		// A new sign-in while the one in use goes on working: confirmed, it
		// replaces it; an earlier one never confirmed goes first. This device
		// confirms it.
		if err := s.dropRenewal(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
		g.Renewal = &Renewal{Approval: a, ClientID: clientID, By: exp.UTC()}
		g.event(s.now(), "a new sign-in was approved "+a.Who()+"; until it's confirmed, the connection works with the one it has")
	case g.Status == StatusPending:
		g.Approval = &a
		g.event(s.now(), "approved "+a.Who())
	case g.Status == StatusNeedsReconnect:
		// The same tools, signed again: the sign-in that follows connects
		// the grant again, with no change in KIFF. This device confirms it.
		g.keepSignedOut()
		g.Approval, g.Reconnect = &a, true
		g.event(s.now(), "a new sign-in was approved "+a.Who()+" to reconnect")
	case g.goesOnElsewhere(a):
		g.Approval = &a
		g.event(s.now(), "sign-in started again "+a.Who()+", on another device of theirs")
	default:
		g.event(s.now(), "a new sign-in link was signed for "+a.Who())
	}
	if g.Status != StatusConnected {
		g.Status, g.ClientID = StatusApproved, clientID
		if g.Reconnect {
			g.HeldUntil = exp.UTC()
		}
	}
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": g.statusSaid(),
		"sign_in_url": oauth.AuthURL(g.Vendor, clientID, s.redirect(), state, pkce.Challenge), "app_name": s.appName(g), "expires_at": exp.UTC()})
}

// ClientName is the name a vendor shows the owner when it asks them to
// allow the sign-in: the app they are connecting, tafs, not planque
// (kiff/tafs#82).
const ClientName = "tafs"

// client returns planque's client_id at the vendor's authorization
// server, registering once per server and name: a new name registers
// again, so the vendor shows it.
func (s *Server) client(ctx context.Context, m oauth.Metadata) (string, error) {
	if m.ClientMetadata {
		doc, err := oauth.NewClientDocument(s.BaseURL+"/oauth/client-metadata.json", ClientName, s.redirect())
		if err != nil {
			return "", err
		}
		return doc.ClientID, nil
	}
	var c struct {
		ClientID string `json:"client_id"`
	}
	pk := pkClient(m.Issuer, s.redirect(), ClientName)
	if _, err := getDoc(ctx, s.KV, pk, "-", &c); err == nil && c.ClientID != "" {
		return c.ClientID, nil
	}
	id, err := s.OAuth.Register(ctx, m, ClientName, s.redirect())
	if err != nil {
		return "", err
	}
	c.ClientID = id
	if err := putDoc(ctx, s.KV, store.Item{PK: pk, SK: "-"}, c, store.Cond{}); err != nil {
		return "", err
	}
	return id, nil
}

// forgetClient drops planque's cached registration at g's vendor once the
// vendor said it no longer knows the client (invalid_client), and only when
// the cached one is g's: the next sign-in there registers again. A client
// planque doesn't cache (its own app's credentials, a client metadata
// document) is never touched.
func (s *Server) forgetClient(ctx context.Context, g *Grant) {
	pk := pkClient(g.Vendor.Issuer, s.redirect(), ClientName)
	var c struct {
		ClientID string `json:"client_id"`
	}
	if _, err := getDoc(ctx, s.KV, pk, "-", &c); err != nil || c.ClientID == "" || c.ClientID != g.ClientID {
		return
	}
	if _, _, err := s.KV.Delete(ctx, pk, "-"); err != nil {
		slog.WarnContext(ctx, "cached client not dropped", "grant", g.ID, "err", err)
	}
}

// callback is where the vendor sends the owner back. The state must be
// one planque issued and not yet used; the code is exchanged with the
// PKCE verifier and the exact redirect URI.
func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	if state == "" {
		s.callbackRefused(r, "", "no_state")
		lang, l := speech(r, nil)
		s.page(w, lang, http.StatusBadRequest, l.NotConnected, l.MissingState)
		return
	}
	// Taking the state deletes it: a link works once.
	it, ok, err := s.KV.Delete(r.Context(), pkSignIn(state), "-")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var p pendingSignIn
	if !ok {
		s.callbackRefused(r, "", "link_spent_or_unknown")
		s.spentLink(w, r, state)
		return
	}
	if json.Unmarshal(it.Doc, &p) != nil || s.now().After(p.Expires) {
		s.callbackRefused(r, p.Grant, "link_expired")
		lang, l := speech(r, nil)
		s.page(w, lang, http.StatusBadRequest, l.NotConnected, l.LinkUnknown)
		return
	}
	s.keepUsedLink(r.Context(), state, p)
	g, err := s.loadGrant(r.Context(), p.Tenant, p.Grant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	lang, l := speech(r, g)
	renew := g.renewing()
	if halted, err := s.deletionHalted(r.Context(), g.Tenant); halted || err != nil {
		s.callbackRefused(r, g.ID, "account_deleted")
		s.page(w, lang, http.StatusConflict, l.NotConnected, l.LinkUsed)
		return
	}
	if moneyAccountOf(g) != "" { // a sign-in begun while such an account could still be connected
		s.callbackRefused(r, g.ID, CodeAppClosed)
		s.page(w, lang, http.StatusConflict, l.NotConnected, l.LinkUsed)
		return
	}
	if g.Status != StatusApproved && !renew {
		s.callbackRefused(r, g.ID, "not_approved")
		s.page(w, lang, http.StatusConflict, l.NotConnected, l.LinkUsed)
		return
	}
	if cancelledBefore(g, p) {
		s.callbackRefused(r, g.ID, "cancelled")
		s.page(w, lang, http.StatusConflict, l.NotConnected, l.LinkUsed)
		return
	}
	if e := q.Get("error"); e != "" && renew {
		s.callbackRefused(r, g.ID, "vendor_ended_renewal")
		s.endRenewal(r.Context(), g, "the new sign-in at "+vendorName(g)+" ended: "+e)
		s.page(w, lang, http.StatusOK, l.NotSignedInAgain, l.NotCompletedRenew(hostOf(g.Vendor.Issuer)))
		return
	}
	if e := q.Get("error"); e != "" {
		s.callbackRefused(r, g.ID, "vendor_ended")
		g.event(s.now(), "the vendor sign-in ended: "+e)
		_ = s.saveGrant(r.Context(), g)
		s.page(w, lang, http.StatusOK, l.NotConnected, l.NotCompleted(hostOf(g.Vendor.Issuer)))
		return
	}
	// RFC 9207: when the server names itself, it must be the one we used,
	// and a server that says it always does must have.
	if iss := q.Get("iss"); (iss == "" && g.Vendor.IssParameter) || (iss != "" && iss != g.Vendor.Issuer) {
		s.callbackRefused(r, g.ID, "other_issuer")
		s.page(w, lang, http.StatusBadRequest, l.NotConnected, l.OtherServer)
		return
	}
	verifier, err := s.Sealer.Open(r.Context(), p.Verifier, map[string]string{"tenant": g.Tenant, "grant": g.ID, "kind": "pkce"})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	eg := g
	if renew {
		c := *g
		c.ClientID = g.Renewal.ClientID
		eg = &c
	}
	tok, err := s.exchangeToken(r.Context(), eg, q.Get("code"), string(verifier))
	if errors.Is(err, oauth.ErrInvalidClient) {
		s.forgetClient(r.Context(), eg)
	}
	if err != nil && renew {
		s.callbackRefused(r, g.ID, "code_refused")
		s.endRenewal(r.Context(), g, "the new sign-in's code was not accepted: "+err.Error())
		s.page(w, lang, http.StatusBadGateway, l.NotSignedInAgain, l.NotFinishedRenew(hostOf(g.Vendor.Issuer)))
		return
	}
	if err == nil {
		g.GrantedScopes = scopeNames(tok.Scope)
	}
	if renew {
		s.renewed(w, r, g, tok)
		return
	}
	if err != nil {
		s.callbackRefused(r, g.ID, "code_refused")
		s.signInFailed(r.Context(), g, "the sign-in code was not accepted: "+err.Error())
		s.page(w, lang, http.StatusBadGateway, l.NotConnected, l.NotFinished(hostOf(g.Vendor.Issuer)))
		return
	}
	if s.AppReturn == "" {
		s.callbackRefused(r, g.ID, "no_app_return")
		s.signInFailed(r.Context(), g, "planque has no app to confirm sign-ins with (PLANQUE_APP_RETURN)")
		s.page(w, lang, http.StatusInternalServerError, l.NotConnected, l.CantConfirm)
		return
	}
	// A vendor whose token answer names no account: planque asks it which
	// account the sign-in covers, once, itself, with the new token, never
	// from a caller's word (signedInAccount).
	if tok.Account == "" && g.Vendor.AccountsTool != "" {
		tok.Account, g.AccountName, g.AccountLive = s.signedInAccount(r.Context(), g, tok.Access)
	}
	if g.Reconnect {
		// Reconnecting acts in the same vendor account, or not at all: once
		// the vendor named the grant's account, a sign-in that names another,
		// or none, is refused.
		if g.Account != "" && tok.Account != g.Account {
			s.callbackRefused(r, g.ID, "other_account")
			for _, t := range []struct{ tok, hint string }{{tok.Refresh, "refresh_token"}, {tok.Access, "access_token"}} {
				if t.tok != "" {
					_ = s.revokeToken(r.Context(), g, t.tok, t.hint)
				}
			}
			refused, page := otherAccount(g, tok), otherAccountPage(l, g, tok)
			g.backToSignedOut()
			g.event(s.now(), refused+" was refused; still waiting for the owner to sign in again")
			_ = s.saveGrant(r.Context(), g)
			s.page(w, lang, http.StatusConflict, l.NotConnected, page+" "+l.SignInTafAccount)
			return
		}
		// The token the vendor ended goes; the new one takes its place.
		s.dropToken(r.Context(), g)
	}
	// The token is kept but not used: nothing is connected until the phone
	// that approved confirms with the code only this browser receives.
	if err := s.storeToken(r.Context(), g, tok, nil); err != nil {
		// planque's own fault, so it doesn't end the connection: what the vendor gave is given back, and the person signs in
		// again from the same card.
		s.log().ErrorContext(r.Context(), "sign-in callback refused", slog.String("grant", g.ID), slog.String("reason", "token_not_kept"), logerr.Err(err))
		s.revokeTokenPair(r.Context(), g, tok)
		if now, err := s.loadGrant(r.Context(), g.Tenant, g.ID); err == nil && now.Status == g.Status {
			// The write may have landed all the same: what was given back must not stand where the next sign-in is kept.
			s.dropToken(r.Context(), now)
			now.event(s.now(), "the sign-in couldn't be kept; it's to be done again")
			_ = s.saveGrant(r.Context(), now)
		}
		s.page(w, lang, http.StatusInternalServerError, l.NotConnected, l.NotKept+" "+l.StartAgainInTafs)
		return
	}
	if picked(g) != nil {
		// An app that reaches only picked files: the owner picks them first,
		// and the confirm code goes back to the app once they're picked.
		s.awaitPick(w, r, g, tok, lang, l)
		return
	}
	code := oauth.Random(24)
	sum := sha256.Sum256([]byte(code))
	g.Account, g.ConfirmHash, g.ConfirmBy = tok.Account, hex.EncodeToString(sum[:]), s.now().Add(signInTTL).UTC()
	g.Status, g.HeldUntil = StatusSignedIn, time.Time{}
	if g.Account != "" {
		// From here the words the phone signs name the account the sign-in
		// is in, so an approval before the confirm (a resume, when the way
		// back to the app was lost) covers it: never a sign-in finished with
		// someone else's account.
		nameAccountInWords(g)
	}
	g.event(s.now(), "Signed in to "+vendorName(g)+accountNote(g.Account)+"; waiting for the phone to confirm")
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.revoke(r.Context(), g)
		s.fail(w, r, err)
		return
	}
	u, err := url.Parse(s.AppReturn)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rq := u.Query()
	rq.Set("tenant", g.Tenant)
	rq.Set("grant", g.ID)
	rq.Set("confirm", code)
	u.RawQuery = rq.Encode()
	s.returnToApp(w, r, lang, l, g.Approval, vendorName(g), u)
}

// callbackRefused logs a vendor's sign-in coming back to planque and not
// taken, and why, in a word: the grant id when the link named one, never the
// link's state, the vendor's code or its error text. A callback taken shows
// as the grant's step to signed_in (logStage).
func (s *Server) callbackRefused(r *http.Request, grant, reason string) {
	s.log().InfoContext(r.Context(), "sign-in callback refused", slog.String("grant", grant), slog.String("reason", reason))
}

// confirm is the approving phone finishing a sign-in: it signs the code
// the vendor's sign-in handed to the owner's app. Only then are the tools
// registered and the grant connected. A link someone else opened hands
// its code to their browser, never to the phone that approved.
func (s *Server) confirm(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	var req struct {
		Confirm string `json:"confirm"`
		// Picked are the ids of the files picked for this sign-in, signed:
		// exactly those, for an app that reaches only picked files.
		Picked []string `json:"picked,omitempty"`
	}
	if err := decodeStrict(sr.body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if sr.approval.Tap && !g.opensByATap() {
		s.fail(w, r, errNeedsSignature)
		return
	}
	if g.renewing() {
		s.confirmRenewal(w, r, sr, g, req.Confirm)
		return
	}
	if g.Status != StatusSignedIn {
		writeErr(w, http.StatusConflict, "this grant is "+g.Status)
		return
	}
	if g.Approval == nil || !g.Approval.SameSigner(sr.approval) {
		writeErr(w, http.StatusForbidden, "only the device that approved this grant may confirm it")
		return
	}
	if s.now().After(g.ConfirmBy) {
		_, _ = s.expire(r.Context(), g)
		writeErr(w, http.StatusConflict, "the sign-in was not confirmed in time; it was revoked")
		return
	}
	sum := sha256.Sum256([]byte(req.Confirm))
	want, _ := hex.DecodeString(g.ConfirmHash)
	if req.Confirm == "" || subtle.ConstantTimeCompare(sum[:], want) != 1 {
		writeErr(w, http.StatusForbidden, "this is not the code of this grant's sign-in")
		return
	}
	if why := confirmPicked(g, req.Picked); why != "" {
		writeErr(w, http.StatusConflict, why)
		return
	}
	g.ConfirmHash, g.ConfirmBy = "", time.Time{}
	g.event(s.now(), "sign-in confirmed "+sr.approval.Who())
	if g.Request.Connector != nil {
		if err := s.checkConnector(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
		g.SignedIn, g.SignedInBy = true, sr.approval.Subject
		s.nameAccount(r.Context(), g)
		s.readMode(r.Context(), g)
		if g.Reconnect && g.FreshFrom != "" && s.FreshLanded {
			// A fresh sign-in keeps no account it had: held for its person's yes over the one it landed on.
			s.holdFresh(w, r, g)
			return
		}
		if g.Reconnect && g.FreshFrom != "" {
			// A fresh sign-in: not held to the old account, which the
			// signed-out connections on it share, so they come back with this one.
			ids, err := s.freshConnector(r, g)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			v := s.view(r, g)
			v.Grants = ids
			writeJSON(w, http.StatusOK, v)
			return
		}
		if g.Reconnect {
			// Signed in again: the same grant, connected with what it had.
			if err := s.reconnectConnector(r, g); errors.Is(err, errHeldForYes) {
				v := s.view(r, g)
				v.FreshLanded = s.landedView(r.Context(), g)
				writeJSON(w, http.StatusOK, v)
				return
			} else if err != nil {
				s.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, s.view(r, g))
			return
		}
		if err := s.list(r.Context(), g, ""); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	tok, _, err := s.openToken(r.Context(), g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g.SignedIn, g.SignedInBy = true, sr.approval.Subject
	if g.Reconnect {
		// Signed in again: the same tools, still in KIFF, now with this token.
		g.Reconnect, g.Reason, g.SignedOutOf = false, "", nil
		g.Status, g.HeldUntil = StatusConnected, time.Time{}
		g.event(s.now(), "connected again with the new sign-in; its tools are as they were")
		if err := s.saveGrant(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
		s.toldAgain(r.Context(), g)
		s.log().InfoContext(r.Context(), "grant reconnected", slog.String("grant", g.ID))
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	if len(g.Request.Tools) == 0 {
		// Connect first: the vendor's tools are listed for the asking agent
		// to choose from, and nothing is registered in KIFF.
		if err := s.list(r.Context(), g, tok.Access); err != nil {
			writeErr(w, http.StatusBadGateway, g.Reason)
			return
		}
		if len(g.Request.SetupReads) > 0 {
			if err := s.connectSetupReads(r.Context(), g, tok.Access); err != nil {
				s.log().WarnContext(r.Context(), "setup reads not connected", slog.String("grant", g.ID), logerr.Err(err))
				writeErr(w, http.StatusBadGateway, cmp.Or(g.Reason, err.Error()))
				return
			}
		}
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	if err := s.connect(r.Context(), g, tok.Access); err != nil {
		s.log().WarnContext(r.Context(), "connect failed", slog.String("grant", g.ID), logerr.Err(err))
		writeErr(w, http.StatusBadGateway, g.Reason)
		return
	}
	writeJSON(w, http.StatusOK, s.view(r, g))
}

// renewed finishes a connected grant's new sign-in at the vendor's redirect
// (gap 13 of kiff/tafs#476): its token is held apart from the one in use, in
// the same vendor account or not at all, and only the approving device may
// confirm it, with the code only this browser receives. Until then, and if
// it never is, the connection works with the sign-in it has.
func (s *Server) renewed(w http.ResponseWriter, r *http.Request, g *Grant, tok oauth.Token) {
	ctx := r.Context()
	lang, l := speech(r, g)
	refuse := func(status int, why, page string) {
		if err := s.revokeAt(ctx, g, g.Renewal.ClientID, tok); err != nil {
			s.log().WarnContext(ctx, "a refused new sign-in not revoked", slog.String("grant", g.ID), logerr.Err(err))
		}
		s.endRenewal(ctx, g, why)
		s.page(w, lang, status, l.NotSignedInAgain, page)
	}
	if g.Account != "" && tok.Account != g.Account {
		refuse(http.StatusConflict, otherAccount(g, tok)+" was refused",
			otherAccountPage(l, g, tok)+" "+l.SignInTafAccountRenew)
		return
	}
	u, err := url.Parse(s.AppReturn)
	if s.AppReturn == "" || err != nil || u.Scheme == "" {
		refuse(http.StatusInternalServerError, "planque has no app to confirm sign-ins with (PLANQUE_APP_RETURN)", l.CantConfirm+" "+l.NothingChanged)
		return
	}
	if err := s.storeRenewal(ctx, g, tok); err != nil {
		refuse(http.StatusInternalServerError, "the new sign-in's token could not be stored", l.NotKept+" "+l.NothingChanged)
		return
	}
	code := oauth.Random(24)
	sum := sha256.Sum256([]byte(code))
	g.Renewal.Account, g.Renewal.ConfirmHash, g.Renewal.By = tok.Account, hex.EncodeToString(sum[:]), s.now().Add(signInTTL).UTC()
	g.event(s.now(), "Signed in again to "+vendorName(g)+accountNote(tok.Account)+"; waiting for the phone to confirm")
	if err := s.saveGrant(ctx, g); err != nil {
		// The token held apart goes with the renewal, at its deadline.
		s.fail(w, r, err)
		return
	}
	q := u.Query()
	q.Set("tenant", g.Tenant)
	q.Set("grant", g.ID)
	q.Set("confirm", code)
	u.RawQuery = q.Encode()
	s.returnToApp(w, r, lang, l, &g.Renewal.Approval, vendorName(g), u)
}

// otherAccount names a new sign-in that isn't in g's account, for its event:
// in another account, or in one the vendor didn't name.
func otherAccount(g *Grant, tok oauth.Token) string {
	if tok.Account == "" {
		return "a sign-in at " + vendorName(g) + " that didn't say its account"
	}
	return "a sign-in to another account at " + vendorName(g)
}

// otherAccountPage says so to the person who signed in, in l.
func otherAccountPage(l words.Lines, g *Grant, tok oauth.Token) string {
	if tok.Account == "" {
		return l.OtherAccountUnknown(vendorName(g))
	}
	return l.OtherAccount(vendorName(g))
}

// endRenewal forgets g's new sign-in, saying why (in its events): the
// connection stays as it was.
func (s *Server) endRenewal(ctx context.Context, g *Grant, why string) {
	if err := s.dropRenewal(ctx, g); err != nil {
		s.log().WarnContext(ctx, "a new sign-in not dropped yet", slog.String("grant", g.ID), logerr.Err(err))
	}
	g.event(s.now(), why+"; the connection stays as it was")
	if err := s.saveGrant(ctx, g); err != nil {
		s.log().WarnContext(ctx, "a new sign-in's end not saved", slog.String("grant", g.ID), logerr.Err(err))
	}
}

// confirmRenewal is the approving device confirming a connected grant's new
// sign-in, with the code the vendor's sign-in handed the owner's app: its
// token then replaces the one in use, for every connection that uses it,
// and the old one is revoked at the vendor. The grant, its tools and KIFF
// stay as they were.
func (s *Server) confirmRenewal(w http.ResponseWriter, r *http.Request, sr signedRequest, g *Grant, code string) {
	ctx := r.Context()
	rn := g.Renewal
	if rn.ConfirmHash == "" {
		writeErr(w, http.StatusConflict, "the new sign-in hasn't come back from "+vendorName(g)+" yet")
		return
	}
	if !rn.Approval.SameSigner(sr.approval) {
		writeErr(w, http.StatusForbidden, "only the device that approved this sign-in may confirm it")
		return
	}
	if s.now().After(rn.By) {
		_, _ = s.expire(ctx, g)
		writeErr(w, http.StatusConflict, "the new sign-in was not confirmed in time; the connection stays as it was")
		return
	}
	sum := sha256.Sum256([]byte(code))
	want, _ := hex.DecodeString(rn.ConfirmHash)
	if code == "" || subtle.ConstantTimeCompare(sum[:], want) != 1 {
		writeErr(w, http.StatusForbidden, "this is not the code of this grant's sign-in")
		return
	}
	tok, err := s.openRenewal(ctx, g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The token in use is replaced at the version read: a refresh meanwhile
	// moves it on, and it's read once more.
	var old oauth.Token
	held, stored := false, false
	for range 2 {
		var prev *int64
		cur, it, err := s.openToken(ctx, g)
		switch {
		case err == nil:
			old, held, prev = cur, true, &it.Ver
		case errors.Is(err, errNotFound):
			old, held = oauth.Token{}, false
		default:
			s.fail(w, r, err)
			return
		}
		err = s.storeToken(ctx, g, tok, prev)
		if errors.Is(err, store.ErrCondition) {
			continue
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		stored = true
		break
	}
	if !stored {
		writeErr(w, http.StatusConflict, "the sign-in in use changed while this one was confirmed: confirm again")
		return
	}
	_, _, _ = s.KV.Delete(ctx, tenantPK(g.Tenant), skRenewal(g.ID))
	note := ""
	if held {
		if err := s.revokeAt(ctx, g, g.ClientID, old); err != nil {
			s.log().WarnContext(ctx, "a replaced sign-in not revoked", slog.String("grant", g.ID), logerr.Err(err))
			note = "; " + vendorName(g) + " didn't confirm revoking the one it replaced: remove that one there if it's still listed"
		}
	}
	if rn.ClientID != "" {
		g.ClientID = rn.ClientID
	}
	if rn.Account != "" {
		g.Account = rn.Account
	}
	g.Renewal, g.Reason, g.SignedInBy = nil, "", sr.approval.Subject
	g.event(s.now(), "signed in again "+sr.approval.Who()+": the new sign-in replaced the one in use, and its tools are as they were"+note)
	if err := s.saveGrant(ctx, g); err != nil {
		s.fail(w, r, err)
		return
	}
	s.log().InfoContext(ctx, "grant signed in again", slog.String("grant", g.ID))
	writeJSON(w, http.StatusOK, s.view(r, g))
}

// destructiveHint is the vendor's own MCP destructiveHint for t: true only
// when its server says so. KIFF raises a tool's class on it, never lowers.
func destructiveHint(t mcpTool) bool {
	var hints struct {
		Destructive bool `json:"destructiveHint"`
	}
	_ = json.Unmarshal(t.Annotations, &hints)
	return hints.Destructive
}

func notReadOnly(g *Grant, tool string) string {
	return tool + " isn't read-only at " + serverOf(g) + ": KIFF doesn't class it a read (the vendor doesn't mark it so, or it can change things: a GraphQL or custom document, a raw request), so it can't be granted as a read"
}

// list reads the vendor's tools into the grant's catalog, with the token
// of a confirmed sign-in, and keeps the sign-in: the grant is listed.
//
// A server that lists tools planque serves none of (each held by the money
// floor) fails, plainly, and the sign-in is revoked: there's nothing to ask
// for, and signing in again lists the same.
func (s *Server) list(ctx context.Context, g *Grant, access string) error {
	listed, all, server, err := s.listedTools(ctx, g, access)
	if err != nil {
		s.revoke(ctx, g)
		return s.failGrant(ctx, g, FailedAppUnreachable, "Couldn't list the tools at "+serverOf(g)+": "+err.Error())
	}
	if len(listed) == 0 && all > 0 {
		s.revoke(ctx, g)
		return s.failGrant(ctx, g, FailedToolNotOffered, noneServed(serverOf(g), all))
	}
	g.VendorName = s.serverVendorName(g, server)
	g.Catalog, g.CatalogRule = catalogOf(listed, s.mcpClasses(ctx, g, listed)), servedRule
	g.Status, g.HeldUntil = StatusListed, s.now().Add(holdTTL).UTC()
	g.event(s.now(), fmt.Sprintf("listed %d tools at %s; waiting for the tools the taf needs", len(g.Catalog), serverOf(g)))
	return s.saveGrant(ctx, g)
}

// noneServed says server listed tools planque serves none of, for this
// account, each held by the money floor (all < 0: a count not kept).
func noneServed(server string, all int) string {
	if all > 0 {
		return fmt.Sprintf("%s lists %d tools, and planque serves none of them on this account: each is held, with no reviewed row on this server. There's nothing to ask for on this connection, and signing in again lists the same", server, all)
	}
	return server + " lists no tool planque serves on this account, so there's nothing to ask for on this connection. Signing in again lists the same"
}

// connect reads the granted tools from the vendor with the stored token,
// and registers them in KIFF's gateway with the connector key. If any
// step fails, nothing stays connected and the token is revoked.
func (s *Server) connect(ctx context.Context, g *Grant, access string) error {
	if g.Approval != nil && g.Approval.Tap {
		return errors.New("nobody approved these tools: the sign-in was opened by a tap") // each caller signs first; this is the last to look
	}
	if g.Approval != nil && g.waitsForItsPerson(*g.Approval) {
		return errNotTheirSignIn // each caller says so first; this is the last to look
	}
	if g.Declared {
		return s.connectDeclared(ctx, g)
	}
	// With no token given (a sign-in held since an earlier confirm), the
	// held one is used as the relay uses it: refreshed when expired.
	var listed []mcpTool
	var server mcp.Server
	var err error
	if access == "" {
		listed, server, err = s.signedInVendorTools(ctx, g)
	} else {
		listed, server, err = s.vendorTools(ctx, g, access)
	}
	if err != nil {
		s.revoke(ctx, g)
		return s.failGrant(ctx, g, FailedAppUnreachable, "Couldn't list the tools at "+serverOf(g)+": "+err.Error())
	}
	if n := s.serverVendorName(g, server); n != "" {
		g.VendorName = n
	}
	g.Tools = nil
	for _, t := range g.Request.Tools {
		gt, why := granted(g, t, listed, s.requestRead(ctx, g, t, listed))
		if why != "" {
			s.revoke(ctx, g)
			return s.failGrant(ctx, g, FailedToolNotOffered, why)
		}
		g.Tools = append(g.Tools, gt)
	}
	transport := oauth.Random(32)
	sum := sha256.Sum256([]byte(transport))
	g.Transport = hex.EncodeToString(sum[:])
	// The relay must answer KIFF's probe before the registration returns,
	// so the grant is saved as connected first; a failure undoes it. Until
	// every tool is in KIFF it reads as connecting (Registering), so no agent
	// reads a tool KIFF doesn't know yet.
	g.Status, g.HeldUntil, g.Registering, g.RegisterBy = StatusConnected, time.Time{}, true, s.now().Add(registerTTL).UTC()
	if err := s.saveGrant(ctx, g); err != nil {
		s.revoke(ctx, g)
		return err
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		return s.undo(ctx, g, nil, "the KIFF connector key could not be opened")
	}
	var done, titles []string
	for _, t := range g.Tools {
		err := s.KIFF.Connect(ctx, key, s.kiffConnection(g, t, transport))
		if err != nil {
			return s.undo(ctx, g, done, "KIFF did not register "+t.Name+": "+err.Error())
		}
		done = append(done, t.Name)
		titles = append(titles, toolTitle(t.ToolRequest, CatalogTool{Name: t.Tool, Title: t.Title}))
	}
	if err := s.applyProfile(ctx, key, g); err != nil {
		return s.undo(ctx, g, done, "KIFF did not apply the approved profile: "+err.Error())
	}
	g.event(s.now(), "Connected in KIFF: "+strings.Join(titles, ", "))
	s.setupReads(ctx, key, g)
	g.Registering, g.RegisterBy = false, time.Time{}
	return s.saveGrant(ctx, g)
}

// granted is t as the vendor lists it, to register in KIFF; why says why it
// can't be.
func granted(g *Grant, t ToolRequest, listed []mcpTool, read bool) (GrantedTool, string) {
	i := slices.IndexFunc(listed, func(l mcpTool) bool { return l.Name == t.Tool })
	if i < 0 {
		names := make([]string, 0, len(listed))
		for _, l := range listed {
			names = append(names, l.Name)
		}
		return GrantedTool{}, serverOf(g) + " has no tool named " + t.Tool + "; it lists: " + strings.Join(names, ", ")
	}
	// A tool asked for as read-only connects only if KIFF lets it be signed
	// as a read as asked, its pinned operation and amount included
	// (requestRead; kiff/agents#139): the owner approved "reads only".
	if t.ReadOnly && !read {
		return GrantedTool{}, notReadOnly(g, t.Tool)
	}
	// KIFF's Card and record name it by the asking agent's title, else the vendor's label.
	title := t.Title
	if title == "" {
		title = label(listed[i].Label())
	}
	gt := GrantedTool{ToolRequest: t, Title: title, Description: listed[i].Description, InputSchema: listed[i].InputSchema,
		VendorSchemaSHA256: vendorSchemaSHA256(listed[i].InputSchema), DestructiveHint: destructiveHint(listed[i]), Method: listed[i].Method, Path: listed[i].Path}
	if g.Request.Connector != nil {
		for _, definition := range g.Request.Connector.Tools {
			if definition.Alias() == t.Tool {
				copy := definition
				gt.Connector = &copy
				break
			}
		}
		if gt.Connector == nil {
			return GrantedTool{}, "the connector tool is not in the approved snapshot"
		}
	}
	if err := profileVendorSchema(g, t.Name, listed[i].InputSchema); err != nil {
		return GrantedTool{}, err.Error()
	}
	if t.narrowed() {
		// The vendor's own schema, beside planque's narrowed one: the money floor judges the tool by it
		// (vendorSchema), since the narrowed one leaves out what's fixed.
		gt.VendorInputSchema = listed[i].InputSchema
		gt.InputSchema = t.schemaOver(listed[i].InputSchema)
		gt.Description = "Through planque: " + t.Tool + narrowingText(t) + "."
		if pinnedAPI(g) && t.UnitLookup == nil {
			gt.OwnCurrency = t.ownCurrency(CatalogTool{Name: t.Tool, InputSchema: listed[i].InputSchema, Path: listed[i].Path})
		}
		if pinnedAPI(g) {
			gt.OwnHold = ownHold(g.Request.Server, CatalogTool{Method: listed[i].Method, Path: listed[i].Path}, t)
		}
		if gt.Connector != nil {
			gt.Settings = plainSettings(t)
		}
	}
	if err := profileSchema(g, gt); err != nil {
		return GrantedTool{}, err.Error()
	}
	gt.Calls = vendorCallOf(g, t, gt.Method, gt.Path)
	return gt, ""
}

// addTools connects the tools added to a connected grant, once the owner
// approved them: only those are registered in KIFF, with a transport
// credential of their own, and the tools it had stay as they were. If
// anything fails, the grant goes back to connected with those alone, and
// its sign-in stays: an addition never takes a taf's tools away.
func (s *Server) addTools(ctx context.Context, g *Grant, a Approval) error {
	if g.waitsForItsPerson(a) {
		return errNotTheirSignIn // each caller says so first; this is the last to look
	}
	had, hadTools, hadTransports, hadApproval := g.Connected, g.Tools, g.Transports, g.Approval
	hadProfile, hadRevision := g.ConnectedProfile, g.ProfileRevision
	g.SignedInBy = g.signedInBy() // before another person's yes stands in its place
	g.Approval = &a
	g.event(s.now(), "added tools approved "+a.Who())
	back := func(registered []string, reason string) error {
		if key, err := s.connectorKey(ctx, g.Tenant); err == nil {
			for _, name := range registered {
				_ = s.KIFF.Disconnect(ctx, key, name)
			}
		}
		g.Request.Tools, g.Connected, g.Tools, g.Transports, g.Approval = had, nil, hadTools, hadTransports, hadApproval
		g.Request.Profile, g.ConnectedProfile, g.ProfileRevision = hadProfile, nil, hadRevision
		g.says(saidChosen)
		if d, err := digest(g.Request); err == nil {
			g.Digest = d
		}
		g.Status, g.HeldUntil = StatusConnected, time.Time{}
		g.event(s.now(), "the added tools weren't connected: "+reason+"; what it had stays connected")
		if err := s.saveGrant(ctx, g); err != nil {
			return err
		}
		return errors.New(reason)
	}
	// Declared while it waited (tools_and_cards): the same registration serves them now, as for a key grant.
	if pending, transport := g.Pending, g.PendingTransport; len(pending) > 0 && sameNames(pending, g.Request.Tools[len(had):]) {
		g.Tools = append(slices.Clone(hadTools), pending...)
		g.Transports = append(slices.Clone(hadTransports), transport)
		g.Pending, g.PendingTransport = nil, ""
		g.Connected, g.Status, g.HeldUntil = nil, StatusConnected, time.Time{}
		if err := s.saveGrant(ctx, g); err != nil {
			g.Connected, g.Tools, g.Transports, g.Approval, g.Pending, g.PendingTransport = had, hadTools, hadTransports, hadApproval, pending, transport
			return err
		}
		key, err := s.connectorKey(ctx, g.Tenant)
		if err != nil {
			return back(nil, "the KIFF connector key could not be opened")
		}
		if err := s.applyProfile(ctx, key, g); err != nil {
			return back(toolNamesOf(pending), "KIFF did not apply the approved profile: "+err.Error())
		}
		var titles []string
		for _, t := range pending {
			titles = append(titles, toolTitle(t.ToolRequest, CatalogTool{Name: t.Tool, Title: t.Title}))
		}
		g.ConnectedProfile = nil
		g.event(s.now(), "Added in KIFF: "+strings.Join(titles, ", ")+" (declared while it waited)")
		s.setupReads(ctx, key, g)
		return s.saveGrant(ctx, g)
	}
	// Declared for another set of tools than the one approved: that declaration goes first.
	if err := s.undeclareAddition(ctx, g); err != nil {
		return back(nil, err.Error())
	}
	listed, _, err := s.signedInVendorTools(ctx, g)
	if err != nil && g.signedOut() {
		// Its refresh was refused: it's signed out with what it had (signOut
		// took the addition back), so nothing here may write it back.
		return err
	} else if err != nil {
		return back(nil, "Couldn't list the tools at "+serverOf(g)+": "+err.Error())
	}
	var added []GrantedTool
	for _, t := range g.Request.Tools[len(had):] {
		gt, why := granted(g, t, listed, s.requestRead(ctx, g, t, listed))
		if why != "" {
			return back(nil, why)
		}
		added = append(added, gt)
	}
	transport := oauth.Random(32)
	sum := sha256.Sum256([]byte(transport))
	// As in connect: saved as connected with the new tools and credential
	// first, so the relay answers KIFF's probe while they're registered.
	g.Tools = append(slices.Clone(hadTools), added...)
	g.Transports = append(slices.Clone(hadTransports), hex.EncodeToString(sum[:]))
	g.Connected, g.Status, g.HeldUntil = nil, StatusConnected, time.Time{}
	if err := s.saveGrant(ctx, g); err != nil {
		g.Connected, g.Tools, g.Transports, g.Approval = had, hadTools, hadTransports, hadApproval
		return err
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		return back(nil, "the KIFF connector key could not be opened")
	}
	var done, titles []string
	for _, t := range added {
		err := s.KIFF.Connect(ctx, key, s.kiffConnection(g, t, transport))
		if err != nil {
			return back(done, "KIFF did not register "+t.Name+": "+err.Error())
		}
		done = append(done, t.Name)
		titles = append(titles, toolTitle(t.ToolRequest, CatalogTool{Name: t.Tool, Title: t.Title}))
	}
	if err := s.applyProfile(ctx, key, g); err != nil {
		return back(done, "KIFF did not apply the approved profile: "+err.Error())
	}
	g.ConnectedProfile = nil
	g.event(s.now(), "Added in KIFF: "+strings.Join(titles, ", "))
	s.setupReads(ctx, key, g)
	return s.saveGrant(ctx, g)
}

// setupReads asks KIFF for the Card the asking agent (Setup) reads g's
// setup_reads tools on, with the owner's signed approval of g, which KIFF
// checks itself (kiff/tafs#138). Its reads then go through KIFF's gateway
// like any call. Without that Card each read is refused, so a failure is
// on the grant's record; the connection itself stands.
func (s *Server) setupReads(ctx context.Context, key string, g *Grant) {
	var tools []string
	for _, t := range g.Tools {
		if t.SetupReads && t.ReadOnly {
			tools = append(tools, t.Name)
		}
	}
	// A job's one yes sets up none: Coach has drafted the taf already, and its own first look reads for itself.
	if len(tools) == 0 || g.Approval != nil && g.Approval.Draft != "" {
		return
	}
	if g.Approval == nil || g.Approval.DeviceID == "" {
		g.event(s.now(), "Setup's reads weren't set up in KIFF: no approval from a device KIFF knows")
		return
	}
	reader := g.Request.AskedBy
	if g.Proposer != "" {
		reader = g.Proposer
	}
	req := kiff.SetupReads{Agent: reader, Grant: g.ID, Tools: tools}
	req.Approval.DeviceID, req.Approval.Message, req.Approval.Body, req.Approval.Signature = g.Approval.DeviceID, g.Approval.Message, g.Approval.Body, g.Approval.Signature
	// Signed together with the Card (key_and_cards, tools_and_cards): the approve's own message, which the signed one names.
	req.Approval.Request = g.Approval.Request
	if err := s.KIFF.IssueSetupReads(ctx, key, req); err != nil {
		s.log().WarnContext(ctx, "setup reads not issued", slog.String("grant", g.ID), logerr.Err(err))
		g.event(s.now(), "Setup's reads weren't set up in KIFF: "+err.Error())
		return
	}
	g.event(s.now(), fmt.Sprintf("Setup reads through KIFF, on its own Card: at most %d reads a day", SetupReadsPerDay))
}

// dropAddition ends an addition nobody approved: its declared tools leave
// KIFF, and the grant is connected with what it had, its sign-in in use. An
// error leaves g as it was.
func (s *Server) dropAddition(ctx context.Context, g *Grant, why string) error {
	was := *g
	if err := s.undeclareAddition(ctx, g); err != nil {
		*g = was
		return err
	}
	g.Request.Tools, g.Connected = g.Connected, nil
	g.Request.Profile, g.ConnectedProfile = g.ConnectedProfile, nil
	if g.Request.Connector != nil {
		if err := bindConnectorTools(g, g.Request.Tools); err != nil {
			*g = was
			return err
		}
	}
	g.says(saidChosen)
	var err error
	if g.Digest, err = digest(g.Request); err != nil {
		*g = was
		return err
	}
	g.Status, g.HeldUntil = StatusConnected, time.Time{}
	g.event(s.now(), why)
	if err := s.saveGrant(ctx, g); err != nil {
		*g = was
		return err
	}
	return nil
}

// withdrawTools ends what waits for the owner's approval on a grant, when
// the owner declined it: at once, rather than after its days. An addition
// leaves the grant connected with what it had; first tools leave it listed;
// a request nobody signed in to ends. The person who says no ends it, or the
// agent that may set the grant's tools and heard the no. It takes away, never
// adds, so it needs no signature.
func (s *Server) withdrawTools(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !saysNo(me) && !mayAct(me, g) {
		writeErr(w, http.StatusForbidden, "only the agent that may set this grant's tools, or a person who connects this account's tools, in their own session, may withdraw them")
		return
	}
	if _, err := s.expire(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	switch {
	case g.Status == StatusPending && g.Connected != nil:
		if err := s.dropAddition(r.Context(), g, "the added tools were declined; what it had stays connected"); err != nil {
			s.fail(w, r, err)
			return
		}
	case g.waitsForApproval() || g.openedByATap():
		if err := s.declineRequest(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
	case g.Status == StatusPending && g.SignedIn:
		// A grant's first tools, declined: they leave KIFF, and the grant
		// is listed again with its sign-in held, for other tools or its end.
		if err := s.dropFirstTools(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
	default:
		writeErr(w, http.StatusConflict, "nothing waits for the owner's approval on this grant; it's "+g.Status)
		return
	}
	writeJSON(w, http.StatusOK, s.view(r, g))
}

// A failed connection's cause (failed_cause), which every app words by words.FailedCauseIn: what happened, and what to do.
// FailedDeclined is a request's cause once its person said no to it. declineRequest alone sets it.
const (
	FailedDeclined               = "declined"
	FailedNoYesInTime            = "no_yes_in_time"             // nobody approved the request in time
	FailedNoSignInInTime         = "no_sign_in_in_time"         // approved, and nobody signed in, or finished it, in time
	FailedNotAsAsked             = "not_as_asked"               // KIFF won't take a tool as it was asked
	FailedToolsNotApprovedInTime = "tools_not_approved_in_time" // Setup's reads held, and its tools never approved
	FailedNoToolsAsked           = "no_tools_asked"             // Setup's reads held, and no tool asked for
	FailedAppUnreachable         = "app_unreachable"            // the app's tools couldn't be listed
	FailedToolNotOffered         = "tool_not_offered"           // the app doesn't offer a tool as it was approved
	FailedSignInFailed           = "sign_in_failed"             // the sign-in came back and couldn't be kept
	FailedNotRegistered          = "not_registered"             // KIFF couldn't be told of its tools: ours
)

// failedCauseOf is g's cause for the view: only while it's failed.
func failedCauseOf(g *Grant) string {
	if g.Status != StatusFailed {
		return ""
	}
	return g.FailedCause
}

// declineRequest ends a request its owner said no to, before anybody signed
// in to it: tools declared for it leave KIFF, and a sign-in page opened by a
// tap connects nothing afterwards, at the provider either. No sign-in or key
// was given to it, so there's none of its own to revoke. An error leaves g as
// stored.
func (s *Server) declineRequest(ctx context.Context, g *Grant) error {
	declared := g.Declared
	if err := s.undeclare(ctx, g); err != nil {
		return err
	}
	if g.Status == StatusApproved {
		if err := s.revokeNow(ctx, g); err != nil {
			return err
		}
	} else if err := s.letGo(ctx, g); err != nil {
		return err
	}
	g.HeldUntil = time.Time{}
	from := g.Status
	g.Status, g.FailedCause, g.Reason = StatusFailed, FailedDeclined, "declined: the owner said no to this request"
	what := "failed: " + g.Reason
	if declared {
		what += "; its declared tools left KIFF"
	}
	g.event(s.now(), what)
	if err := s.saveGrant(ctx, g); err != nil {
		return err
	}
	s.logEnded(ctx, g, from, "the owner, who declined it")
	return nil
}

// dropFirstTools ends a signed-in grant's first tools, declined before the
// owner approved them: they leave KIFF, and the grant is listed again, its
// sign-in held until its deadline. An error leaves g as it was.
func (s *Server) dropFirstTools(ctx context.Context, g *Grant) error {
	was := *g
	if err := s.undeclare(ctx, g); err != nil {
		*g = was
		return err
	}
	g.Request.Tools, g.Request.Profile = []ToolRequest{}, nil
	if c := g.Request.Connector; c != nil {
		conn := *c
		conn.Tools, conn.Account = nil, ""
		g.Request.Connector = &conn
	}
	g.says(saidAsked)
	var err error
	if g.Digest, err = digest(g.Request); err != nil {
		*g = was
		return err
	}
	g.Status = StatusListed
	g.event(s.now(), "its tools were declined; it's listed again, its sign-in held")
	if err := s.saveGrant(ctx, g); err != nil {
		*g = was
		return err
	}
	return nil
}

// SetupReadsPerDay is what KIFF's Card for Setup's reads allows
// (KIFF keeps the same number), for the owner's text.
const SetupReadsPerDay = 50

func accountNote(a string) string {
	if a == "" {
		return ""
	}
	return " (account " + a + ")"
}

// revoke revokes g's tokens at the vendor (RFC 7009) and deletes them
// here, whatever the vendor answers. It returns what the vendor did not
// confirm.
func (s *Server) revoke(ctx context.Context, g *Grant) []string {
	// A new sign-in still waiting for the phone's confirmation is this
	// connection's own, whoever shares the one in use: it ends with it.
	problems := s.dropRenewalAtEnd(ctx, g)
	if g.Request.Kind == KindBrowser && g.Request.Browser != nil {
		// An ended browser connection keeps no images of its acts, in the
		// owner's Chrome (chrome_screenshot.go) or the hosted browser
		// (hosted_shots.go). None can be read from now on; one not deleted
		// is left to the hourly sweep, and said.
		if s.dropChromeShots(ctx, g.Tenant, shotsOf{Grant: g.ID}) != nil {
			where := "in the owner's Chrome"
			if g.Request.Browser.Driver != DriverExtension {
				where = "in the hosted browser"
			}
			problems = append(problems, "some images of its acts "+where+" could not be deleted yet: none can be read, and planque deletes them within the hour")
		}
	}
	return append(problems, s.revokeTokens(ctx, g)...)
}

// dropRenewalAtEnd revokes and drops g's new sign-in not yet confirmed, as
// g ends: deleted here whatever the vendor answers, as revoke deletes the
// sign-in in use, since nothing could revoke it later. It returns what the
// vendor did not confirm.
func (s *Server) dropRenewalAtEnd(ctx context.Context, g *Grant) []string {
	if g.Renewal == nil {
		return nil
	}
	err := s.dropRenewal(ctx, g)
	if err == nil {
		return nil
	}
	_, _, _ = s.KV.Delete(ctx, tenantPK(g.Tenant), skRenewal(g.ID))
	g.Renewal = nil
	return []string{"the vendor did not confirm revoking the new sign-in that was waiting for confirmation: " + err.Error()}
}

// revokeTokens is revoke's vendor half.
func (s *Server) revokeTokens(ctx context.Context, g *Grant) []string {
	// A sign-in another taf still uses stays: only this connection ends
	// (its tools are out of KIFF already). Disconnecting one taf never
	// signs another out.
	users, err := s.signInUsers(ctx, g, isRemoving(ctx))
	if err != nil {
		// Kept, and indexed: the sweep revokes it once no live grant uses it.
		if kerr := s.markKept(ctx, g, ""); kerr != nil {
			return []string{"the connections sharing its sign-in could not be read, so the sign-in was kept: " + err.Error(), kerr.Error()}
		}
		return []string{"the connections sharing its sign-in could not be read, so the sign-in was kept: " + err.Error()}
	}
	if len(users) > 0 {
		g.keptFor = len(users)
		// If they all end at once, each keeps it: the sweep revokes it then.
		if err := s.markKept(ctx, g, users[0]); err != nil {
			return []string{err.Error()}
		}
		if g.Request.Connector != nil {
			if err := s.stopTriggers(ctx, g); err != nil {
				return []string{err.Error()}
			}
		}
		return s.dropBrowser(ctx, g)
	}
	if g.Request.Connector != nil {
		if err := s.revokeConnector(ctx, g); err != nil {
			return []string{err.Error()}
		}
		if g.Connector != nil && g.Connector.Revocation != nil && g.Connector.Revocation.Pending {
			return []string{"the connection is disabled; upstream credential revocation is pending"}
		}
		return nil
	}
	var problems []string
	if g.TokenOf != "" {
		// The last connection on another grant's sign-in, which was
		// disconnected while this one still used it: revoked now.
		return s.revokeShared(ctx, g)
	}
	// A Telegram bot's webhook goes while its token can still delete it.
	problems = append(problems, s.dropTelegramHook(ctx, g)...)
	// A browser grant's sign-ins, read checkouts and screenshots go.
	problems = append(problems, s.dropBrowser(ctx, g)...)
	if tok, _, err := s.openToken(ctx, g); err == nil && g.Request.Kind != KindAPIKey {
		for _, t := range []struct{ tok, hint string }{{tok.Refresh, "refresh_token"}, {tok.Access, "access_token"}} {
			if t.tok == "" {
				continue
			}
			if err := s.revokeToken(ctx, g, t.tok, t.hint); err != nil {
				problems = append(problems, "the vendor did not confirm revoking the "+t.hint+": "+err.Error())
			}
		}
	}
	s.dropToken(ctx, g)
	return problems
}

// signInUsers are the account's other live grants on g's sign-in: those
// that reuse its token (TokenOf, kiff/planque#36), or for a provider's app,
// those that pin the same connected account. A disconnected or failed grant
// uses nothing, so only the living ones are read (livingGrants). With
// byAccount, those that may be on the same account at the vendor by their own
// sign-in count too (mayShareOwnAccount): only where g's connection ends.
func (s *Server) signInUsers(ctx context.Context, g *Grant, byAccount bool) ([]string, error) {
	all, err := s.livingGrants(ctx, g.Tenant)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, o := range all {
		// One ending in the same act (a taf's end, an account's deletion) keeps nothing only because it may be on the same
		// account: they all go. One on the same sign-in still does, so its last revokes it.
		if usesSignIn(g, o) && (sharesSignIn(g, o) || byAccount && !endsTogether(ctx, o.ID)) {
			out = append(out, o.ID)
		}
	}
	return out, nil
}

// removingKey marks a context with a removal: a person's Disconnect, or a taf's end.
type removingKey struct{}

// removing marks ctx as a removal of the connection it revokes for. Only a removal keeps a sign-in for another connection
// that may be on the same vendor account: the connection ends, and the sweep gives back what an ended one kept. A sign-in
// that ends while its connection goes on (cancelled, refused, never confirmed) is revoked as it always was, since nothing
// would ever give it back.
func removing(ctx context.Context) context.Context {
	return context.WithValue(ctx, removingKey{}, true)
}

// isRemoving: ctx is a removal's (removing).
func isRemoving(ctx context.Context) bool { r, _ := ctx.Value(removingKey{}).(bool); return r }

// endingTogetherKey marks a context with the connections that end in one act.
type endingTogetherKey struct{}

// endingTogether marks ctx with the connections ids, which end in one act: one of them never keeps another's sign-in at the
// vendor because the two may be on the same account, since neither will use it.
func endingTogether(ctx context.Context, ids []string) context.Context {
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	return context.WithValue(ctx, endingTogetherKey{}, set)
}

// endsTogether: id ends in the same act as the connection ctx is for (endingTogether).
func endsTogether(ctx context.Context, id string) bool {
	set, _ := ctx.Value(endingTogetherKey{}).(map[string]bool)
	return set[id]
}

// errUsersUnread: whether another connection uses a sign-in couldn't be read, so nothing was asked of its vendor.
var errUsersUnread = errors.New("read the connections sharing its sign-in")

// usesSignIn: o is a living connection that g's sign-in is kept for: one on the same sign-in, or one that may be on the same
// vendor account, however each was joined, since revoking one sign-in at a vendor can end every other of that account.
func usesSignIn(g, o *Grant) bool {
	return (sharesSignIn(g, o) || mayShareOwnAccount(g, o)) && !haltedForDeletion(o)
}

// mayShareOwnAccount is mayShareVendorAccount for apps joined by the vendor's own sign-in: a and b each signed in at the same
// vendor, and they may be on the same account there. The account is the one the vendor named in its answer to the sign-in;
// where it named none for either, the two are taken as possibly one account, as a provider's unnamed connection is. Two the
// vendor named differently don't share. A key, a bot's token or a browser has no sign-in that the vendor revokes, so none of
// them is counted. Like mayShareVendorAccount, it only keeps a sign-in from being revoked under another connection: it never
// lets one connection use the other's, and a connection's row still names only those on its own sign-in (sharesSignIn).
func mayShareOwnAccount(a, b *Grant) bool {
	if a.ID == b.ID || b.Status == StatusDisconnected || b.Status == StatusFailed || !revocableSignIn(a) || !revocableSignIn(b) || !holdsSignIn(b) {
		return false
	}
	if va := vendorOf(a); va == "" || va != vendorOf(b) {
		return false
	}
	return a.Account == "" || b.Account == "" || a.Account == b.Account
}

// revocableSignIn: g was joined by the vendor's own sign-in, whose tokens planque revokes at the vendor when it ends.
func revocableSignIn(g *Grant) bool {
	return ownSignIn(g) && g.Request.Kind != KindAPIKey && g.Telegram == nil
}

// providerFamily groups the apps whose sign-ins are one vendor account's
// grant to one OAuth client: revoking any one token of it ends them all, so a
// removal that revokes at the vendor signs the others out too (21 Nov: removing
// a Drive connection signed out another taf's Drive connection, made as its
// own sign-in, on the same Google account). An app not listed is its own family.
var providerFamily = map[string]string{
	"gmail": "google", "googlecalendar": "google", "googledocs": "google", "googledrive": "google",
	"googlemeet": "google", "googlephotos": "google", "googlesheets": "google", "googlesuper": "google",
	"googletasks": "google", "googlebigquery": "google", "youtube": "google",
	"outlook": "microsoft", "one_drive": "microsoft", "excel": "microsoft", "microsoft_teams": "microsoft", "dynamics365": "microsoft",
}

func familyOf(toolkit string) string {
	t := strings.ToLower(toolkit)
	if f, ok := providerFamily[t]; ok {
		return f
	}
	return t
}

// mayShareVendorAccount: a and b are connections of one provider, in one
// family of apps, and they may be on the same vendor account: their names
// (the account_name each shows) are the same without regard to case, or
// either has none, since a connection that can't say which account it is on
// is taken as possibly the other's. Two named different accounts don't share.
// It only keeps the connection provider's account from being revoked at the
// vendor under another: it never lets one grant use the other's sign-in.
func mayShareVendorAccount(a, b *Grant) bool {
	if a.Request.Connector == nil || b.Request.Connector == nil || a.Connector == nil || b.Connector == nil ||
		a.Request.Connector.Provider != b.Request.Connector.Provider ||
		familyOf(a.Request.Connector.Toolkit) != familyOf(b.Request.Connector.Toolkit) {
		return false
	}
	an, bn := a.Connector.AccountName, b.Connector.AccountName
	return an == "" || bn == "" || strings.EqualFold(an, bn)
}

// sameSignIn: a and b use one sign-in, the same token record, or the same
// provider's connected account.
func sameSignIn(a, b *Grant) bool {
	if a.Request.Connector != nil || b.Request.Connector != nil {
		return a.Request.Connector != nil && b.Request.Connector != nil && a.Connector != nil && b.Connector != nil &&
			a.Connector.Account != "" && a.Connector.Account == b.Connector.Account &&
			a.Request.Connector.Provider == b.Request.Connector.Provider
	}
	return tokenOwner(a) == tokenOwner(b)
}

// revokeShared revokes the sign-in g reused, once g is the last connection
// on it and the grant that signed in is gone: revoked at the vendor, then
// dropped, so a kept sign-in never outlives every taf that used it.
func (s *Server) revokeShared(ctx context.Context, g *Grant) []string {
	if err := s.revokeLastOnShared(ctx, g); err != nil {
		return []string{err.Error()}
	}
	return nil
}

// revokeLastOnShared is revokeShared for the disconnect and the expiry
// paths alike: an error when the vendor didn't confirm, so the token is
// kept and revoking is tried again, never dropped while live.
func (s *Server) revokeLastOnShared(ctx context.Context, g *Grant) error {
	owner, err := s.loadGrant(ctx, g.Tenant, g.TokenOf)
	if err == nil && owner.Status != StatusDisconnected && owner.Status != StatusFailed {
		return nil // the grant that signed in is still live: the sign-in is its
	}
	if err != nil && !errors.Is(err, errNotFound) {
		return fmt.Errorf("read the grant whose sign-in it used: %w", err)
	}
	if g.Request.Kind != KindAPIKey {
		tok, _, err := s.openToken(ctx, g)
		if err != nil && !errors.Is(err, errNotFound) {
			return fmt.Errorf("open the shared sign-in's token to revoke it: %w", err)
		}
		if err == nil {
			for _, t := range []struct{ tok, hint string }{{tok.Refresh, "refresh_token"}, {tok.Access, "access_token"}} {
				if t.tok == "" {
					continue
				}
				if err := s.revokeToken(ctx, g, t.tok, t.hint); err != nil {
					return fmt.Errorf("the vendor did not confirm revoking the %s: %w", t.hint, err)
				}
			}
		}
	}
	if _, _, err := s.KV.Delete(ctx, tenantPK(g.Tenant), skToken(g.TokenOf)); err != nil {
		return fmt.Errorf("drop the shared sign-in's token: %w", err)
	}
	g.revokedShared = true
	return nil
}

// undo removes what connect registered and revokes the token.
func (s *Server) undo(ctx context.Context, g *Grant, registered []string, reason string) error {
	if key, err := s.connectorKey(ctx, g.Tenant); err == nil {
		for _, name := range registered {
			_ = s.KIFF.Disconnect(ctx, key, name)
		}
	}
	s.revoke(ctx, g)
	g.Transport, g.Transports, g.Connected = "", nil, nil
	return s.failGrant(ctx, g, FailedNotRegistered, reason)
}

func (s *Server) failGrant(ctx context.Context, g *Grant, cause, reason string) error {
	from := g.Status
	g.Status, g.FailedCause, g.Reason, g.Registering, g.RegisterBy = StatusFailed, cause, reason, false, time.Time{}
	g.event(s.now(), "failed: "+reason)
	if err := s.saveGrant(ctx, g); err != nil {
		return err
	}
	s.logEnded(ctx, g, from, "planque, on a failed connect")
	return connectFailed(reason)
}

// connectFailed is a connect that ended failed, and why, in words for the asking agent: the approve answers with
// them, as the grant's reason says, never as "could not complete" (a resource type planque found only at approve,
// 21 Nov: Coach read nothing it could fix).
type connectFailed string

func (c connectFailed) Error() string { return string(c) }

// disconnect is the owner's signed act: the tools leave KIFF, the token
// is revoked at the vendor and deleted here.
func (s *Server) disconnect(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if g.Status == StatusDisconnected {
		// Removed already. With tools KIFF kept, this signed retry ends them.
		if len(g.KIFFKept) > 0 {
			if err := s.finishEnding(r.Context(), g, sr.approval.Who()); err != nil {
				s.fail(w, r, err)
				return
			}
		}
		s.answerEnded(w, r, g)
		return
	}
	if err := s.endGrant(r.Context(), g, "disconnected "+sr.approval.Who(), "the owner's signed disconnect"); err != nil {
		s.fail(w, r, err)
		return
	}
	s.answerEnded(w, r, g)
}

// answerEnded is a removal's answer: the grant as it is now, or, while KIFF
// keeps any of its tools (KIFFKept), 502 kiff_kept naming them, never 200,
// so no app reads a partly ended connection as removed. Access has stopped
// either way: the grant is disconnected, so planque serves no call on it.
func (s *Server) answerEnded(w http.ResponseWriter, r *http.Request, g *Grant) {
	if len(g.KIFFKept) == 0 {
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	lang := words.Pick("", r.Header.Get("Accept-Language"))
	c := words.Connection(lang)
	writeJSON(w, http.StatusBadGateway, map[string]any{
		"error": "the connection is disconnected, but KIFF kept " + strings.Join(g.KIFFKept, ", ") + ": remove it again to finish",
		"code":  "kiff_kept",
		"kept":  g.KIFFKept,
		"words": fmt.Sprintf(c.KIFFKeptF, c.List(keptTitles(g)), c.Remove),
	})
}

// keptTitles are the tools KIFF kept, each by its title as the owner's Card
// shows it, else its name.
func keptTitles(g *Grant) []string {
	out := make([]string, 0, len(g.KIFFKept))
	for _, name := range g.KIFFKept {
		title := name
		for _, t := range append(slices.Clone(g.Tools), g.Pending...) {
			if t.Name != name {
				continue
			}
			if t.Title != "" {
				title = t.Title
			} else if t.ToolRequest.Title != "" {
				title = t.ToolRequest.Title
			}
			break
		}
		out = append(out, title)
	}
	return out
}

// finishEnding retries, on a disconnected grant, the KIFF deletes it kept:
// each tool KIFF now deletes (or no longer knows) comes off KIFFKept, and
// what's left stays for the next signed retry. Only the owner's own act runs
// it, never a sweep: there's nothing left to revoke, and nothing calls
// through the grant meanwhile.
func (s *Server) finishEnding(ctx context.Context, g *Grant, who string) error {
	left, problems := s.kiffDelete(ctx, g.Tenant, g.KIFFKept)
	g.KIFFKept = left
	if len(left) == 0 {
		g.event(s.now(), "removal finished "+who+": KIFF removed its tools")
	} else {
		g.event(s.now(), "removal tried again "+who+": "+strings.Join(problems, "; "))
	}
	return s.saveGrant(ctx, g)
}

// kiffDelete deletes the named tools in KIFF, and answers those it kept and
// why. A connector key that won't open keeps them all.
func (s *Server) kiffDelete(ctx context.Context, tenant string, names []string) (kept, problems []string) {
	if len(names) == 0 {
		return nil, nil
	}
	key, err := s.connectorKey(ctx, tenant)
	if err != nil {
		return slices.Clone(names), []string{"the KIFF connector key could not be opened"}
	}
	for _, name := range names {
		if err := s.KIFF.Disconnect(ctx, key, name); err != nil {
			kept = append(kept, name)
			problems = append(problems, "KIFF kept "+name+": "+err.Error())
		}
	}
	return kept, problems
}

// endGrant disconnects g as the owner's disconnect does: KIFF's tools for
// it go, its sign-in or key is revoked where nothing else uses it, and its
// record says so. said begins its event ("disconnected by …"); by is why it
// ended, for the log.
func (s *Server) endGrant(ctx context.Context, g *Grant, said, by string) error {
	names := make([]string, 0, len(g.inKIFF()))
	for _, t := range g.inKIFF() {
		names = append(names, t.Name)
	}
	// What KIFF keeps is kept on the grant (KIFFKept): it's disconnected all
	// the same, so nothing calls through it, and the owner's list shows it as
	// ending until a signed retry ends the rest (finishEnding).
	kept, problems := s.kiffDelete(ctx, g.Tenant, names)
	g.KIFFKept = kept
	problems = append(problems, s.revoke(removing(ctx), g)...)
	from := g.Status
	g.Status, g.Transport, g.Transports, g.Connected, g.Declared = StatusDisconnected, "", nil, nil, false
	g.Pending, g.PendingTransport = nil, ""
	what := said + ": token deleted"
	if ended := signInEnded(g, true); ended != "" {
		what = said + ": " + ended
	} else if g.Request.Kind == KindBrowser {
		what = said + ": the browser's sign-ins and screenshots deleted"
	}
	if g.Request.API != nil {
		s.dropSnapshot(ctx, g.Tenant, g.ID)
	}
	if len(problems) > 0 {
		what += "; " + strings.Join(problems, "; ")
	}
	g.event(s.now(), what)
	if err := s.saveGrant(ctx, g); err != nil {
		return err
	}
	s.logEnded(ctx, g, from, by)
	return nil
}

// errGrantRepeated: the account's grants can't be listed each once.
var errGrantRepeated = apiCoded{apiError{http.StatusInternalServerError, "the account's grants can't be listed each once; nothing is listed"}, "grant_repeated", ""}

func (s *Server) grants(r *http.Request, tenant string) ([]grantView, error) {
	items, err := s.KV.Query(r.Context(), tenantPK(tenant), "GRANT#")
	if err != nil {
		return nil, err
	}
	gs, err := s.grantsOf(r.Context(), tenant, items)
	if err != nil {
		return nil, err
	}
	return s.grantViews(r, tenant, gs)
}

// grantsOf reads the records of an account's grants, each once: a record is
// kilobytes, and reading it is most of what a list costs.
func (s *Server) grantsOf(ctx context.Context, tenant string, items []store.Item) ([]*Grant, error) {
	return s.grantsAt(ctx, tenant, items, nil)
}

// grantsAt is grantsOf with the definitions at places put back alone (every place for none).
func (s *Server) grantsAt(ctx context.Context, tenant string, items []store.Item, places map[string]bool) ([]*Grant, error) {
	parts, began := partsOf(ctx), time.Now()
	seen := map[string]bool{}
	var out []*Grant
	for _, it := range items {
		var g Grant
		if json.Unmarshal(it.Doc, &g) != nil {
			continue
		}
		// Each grant once, under its own key: an app pairs each grant with
		// its entry by position, and a repeated id would let one grant's
		// digest stand for another's. A record that names another id than its
		// key, or one already read, lists nothing (loudly), never a repeat.
		if g.ID == "" || skGrant(g.ID) != it.SK || seen[g.ID] {
			s.log().ErrorContext(ctx, "a grant's record doesn't match its key, or repeats an id: nothing is listed", slog.String("tenant", tenant), slog.String("key", it.SK))
			return nil, errGrantRepeated
		}
		seen[g.ID] = true
		// Its deadline, step and closed sites as read, as loadGrant keeps them: what the list writes again (expire, recordEntry,
		// leaveKeptWords) is then never taken for a move nearer use, which a grant not put back whole can't make.
		g.ver, g.dueAt, g.stage, g.closed = it.Ver, g.deadline(), stageOf(&g), closedSites(&g)
		out = append(out, &g)
	}
	began = since(&parts.decode, began)
	err := s.putBackAt(ctx, tenantPK(tenant), places, out...)
	since(&parts.putBack, began)
	return out, err
}

// rowsShow are the places of a grant's definitions that the owner's list draws a row from: the request's, which each app
// checks the grant's digest over, and the catalog's, whose fields a request's terms are told by (narrowing). A tool already
// granted or waiting, and the account's own, are in a row by name alone, so the list leaves their definitions named, as
// stored, and one grant read by itself (the ask an approval signs, the relay, a sign-in) puts every one back.
var rowsShow = map[string]bool{"request": true, "catalog": true}

// grantViews are an account's grants as the owner reads them.
func (s *Server) grantViews(r *http.Request, tenant string, all []*Grant) ([]grantView, error) {
	ctx := r.Context()
	out := []grantView{}
	used := time.Now()
	uses := s.lastUses(ctx, tenant)
	since(&partsOf(ctx).uses, used)
	// The Chromes a connection could move to, read once for the list, and
	// only if a connection in the owner's Chrome asks.
	var targets []string
	looked := false
	chromes := func() []string {
		if !looked {
			targets, looked = s.chromeTargets(ctx, tenant), true
		}
		return targets
	}
	wrote := time.Now()
	for _, g := range all {
		_, _ = s.expire(ctx, g)
		// The backfill: a grant made before its request named its app gets
		// the entry recorded beside the request, never in it.
		s.recordEntry(ctx, g)
	}
	s.leaveKeptWords(ctx, all)
	s.moveOutside(ctx, all)
	if err := s.dropUnnamed(ctx, tenant); err != nil {
		s.log().InfoContext(ctx, "definitions that nobody names not taken away yet", slog.String("tenant", tenant), logerr.Err(err))
	}
	since(&partsOf(ctx).writes, wrote)
	// Each row's view once every grant is read, so a row names the others on
	// its sign-in from this one read, with no read of its own.
	rows := time.Now()
	defer func() { since(&partsOf(ctx).rows, rows) }()
	for _, g := range all {
		v := s.viewWith(r, g, chromes)
		if g.signingInAgain() {
			// Signed out until the new sign-in is done, and how far that one is.
			v.NewSignIn, v.Status, v.StatusWords = g.Status, StatusNeedsReconnect, signedOutWords(words.Approve(words.Pick("", r.Header.Get("Accept-Language"))), g)
		}
		s.fillRow(r, g, &v, uses[g.ID], true, chromes)
		shared := sharedSignInsOf(g, all)
		v.SharesSignIn = &shared
		out = append(out, v)
	}
	return out, nil
}

// namesInUse are the tool names the account's other grants hold, each with
// its vendor's host: a connected one's tools as registered in KIFF, and
// before that, at any step on the way (listed with tools set, pending,
// approved, signed in), the tools it asks for, which it registers next. A
// failed or disconnected grant holds none.
func (s *Server) namesInUse(ctx context.Context, tenant, except string) (map[string]string, error) {
	items, err := s.KV.Query(ctx, tenantPK(tenant), "GRANT#")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, it := range items {
		var g Grant
		if json.Unmarshal(it.Doc, &g) != nil || g.ID == except {
			continue
		}
		switch g.Status {
		case StatusFailed, StatusDisconnected:
		case StatusConnected:
			for _, t := range g.Tools {
				out[t.Name] = hostOf(g.Request.Server)
			}
		default:
			for _, t := range g.Request.Tools {
				out[t.Name] = hostOf(g.Request.Server)
			}
		}
	}
	return out, nil
}

// How a grant reaches its vendor (Setup's grant listings).
const (
	// KindVendorSignIn: the vendor's own MCP server, signed in on the
	// vendor's page.
	KindVendorSignIn = "vendor_sign_in"
	// KindProvider: a connection provider's managed app.
	KindProvider = "provider"
	// KindKey: the vendor's REST API, with a key the owner gave.
	KindKey = "key"
)

// connectionKind is how g reaches its vendor: KindVendorSignIn,
// KindProvider, KindKey or KindBrowser.
func connectionKind(g *Grant) string {
	switch {
	case g.Request.Connector != nil:
		return KindProvider
	case g.Request.Kind == KindBrowser:
		return KindBrowser
	case g.Request.API != nil:
		return KindKey
	}
	return KindVendorSignIn
}

// connectorMode is a provider's connection's mode: "live" or "test" once a
// permitted call showed it, else ModeUnknown (treated as live).
func connectorMode(g *Grant) string {
	if st := g.Connector; st != nil && st.Mode != "" {
		return st.Mode
	}
	return ModeUnknown
}

// signInMode is the mode of the account a vendor's own sign-in covers, "live"
// or "test", as the vendor lists it, or a key's as it says itself; "" when it never said, and ModeUnknown, which is treated as
// live, for a key whose app's say it.
func signInMode(g *Grant) string {
	switch {
	case g.AccountLive == nil && saysItsMode(g):
		return ModeUnknown
	case g.AccountLive == nil:
		return ""
	case *g.AccountLive:
		return "live"
	}
	return "test"
}

// mode is g's, however it's connected: what a permitted call showed, what the vendor lists, or what its key says; "" where
// nobody says one.
func (g *Grant) mode() string {
	if g.Request.Connector != nil {
		return connectorMode(g)
	}
	return signInMode(g)
}

// agentGrants are the grants the asking agent asked for a taf's agent, by
// its key: so Setup, improving a taf, finds the connection it already has
// to a vendor and adds to it, instead of asking for another (kiff/tafs#138).
// Only what Setup needs: no approval, no text.
func (s *Server) agentGrants(w http.ResponseWriter, r *http.Request) {
	s.askedGrants(w, r, r.PathValue("agent"))
}

// everyAskedGrant is every grant the asking agent asked for, for any taf's
// agent, each naming its agent: so Setup that lost a taf's agent id finds its
// own connection again instead of asking the owner to connect once more
// (kiff/planque#49).
func (s *Server) everyAskedGrant(w http.ResponseWriter, r *http.Request) {
	s.askedGrants(w, r, "")
}

// errSessionShape: ?session= isn't a conversation's id.
var errSessionShape = apiError{http.StatusBadRequest, "session must be the conversation's id (letters, digits, _ and -, at most 128)"}

// askedGrants lists the grants the asking agent asked for: for agent, or for
// any agent when it is empty. Each says whether it was asked in this
// conversation (?session=, the chat a request names as its session): a grant
// asked in another conversation is another job's sign-in, which the agent
// never takes on its own; it names it to the person, who picks it or signs in
// fresh (a parallel bench task took another task's sign-in as its own). With
// no session given, none is this conversation's.
func (s *Server) askedGrants(w http.ResponseWriter, r *http.Request, agent string) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	session := r.URL.Query().Get("session")
	if !askedInOK(session) {
		s.fail(w, r, errSessionShape)
		return
	}
	items, err := s.KV.Query(r.Context(), tenantPK(tenant), "GRANT#")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := []setupGrant{}
	for _, it := range items {
		var g Grant
		if json.Unmarshal(it.Doc, &g) != nil || (agent != "" && g.Request.Agent != agent) || !mayAct(me, &g) {
			continue
		}
		g.ver = it.Ver
		_, _ = s.expire(r.Context(), &g)
		if g.Status == StatusFailed || g.Status == StatusDisconnected {
			continue
		}
		v := s.setupGrantOf(&g)
		v.AskedHere = session != "" && g.AskedIn == session
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": out})
}

// setupGrantTool is one of a grant's tools as Setup reads it.
type setupGrantTool struct {
	Name     string `json:"name"`
	Tool     string `json:"tool"`
	Title    string `json:"title,omitempty"`
	ReadOnly bool   `json:"read_only,omitempty"`
	// SetupReads: one of Setup's own reads, on Setup's reader Card, never
	// the taf's: a check that the taf's Card covers its tools leaves it out.
	// Always sent, false too, so a reader can tell a listing that marks
	// them from one made before it did.
	SetupReads bool `json:"setup_reads"`
}

// grantAPI is the public facts of a key grant's API, to ask for the same
// again: the key itself is planque's and never here.
type grantAPI struct {
	URL  string       `json:"url"`
	Base string       `json:"base"`
	Auth openapi.Auth `json:"auth"`
}

// connection is how a grant reaches its vendor, so Setup offers a new taf
// the kind the account already uses for that vendor: its Kind, and what
// asks for the same again (Server for the vendor's own sign-in, Entry for a
// provider's app, API for a key). Mode and ModeWords: as the grant's own view
// says them, for a provider's connection, and a vendor's own sign-in whose
// vendor says its account's mode.
type connection struct {
	// Grant is the connection's grant id, for the account's own Settings →
	// Buying, where whoever manages billing picks the app the shop's
	// documents go to by it. Only accountConnections sets it, and only for a
	// person's own session holding billing.manage (seesGrantIDs): a taf's
	// key, an API key or a view-only Chrome never reads another grant's id
	// here.
	Grant string `json:"grant,omitempty"`
	Agent string `json:"agent"`
	// AgentName is the taf's name the request gave, so the caller can tell
	// two agents' connections apart by the taf they were asked for.
	AgentName string `json:"agent_name,omitempty"`
	Vendor    string `json:"vendor"`
	Title     string `json:"title"`
	Since     string `json:"since,omitempty"`
	Kind      string `json:"kind"`
	Server    string `json:"server,omitempty"`
	Entry     string `json:"entry,omitempty"`
	// Guide is the name of its app's guide (guideOf), whichever way it's connected: what GET …/catalog/{entry}/guide answers to.
	// Only accountConnections says it.
	Guide     string    `json:"guide,omitempty"`
	API       *grantAPI `json:"api,omitempty"`
	Status    string    `json:"status"`
	Mode      string    `json:"mode,omitempty"`
	ModeWords string    `json:"mode_words,omitempty"`
	// SignedOutAt is when its app signed it out, beside status needs_reconnect alone, from the record's own mark of it: what
	// waits on its person is dated by it, as every other thing that waits. Absent while it's signed in, and on one signed out
	// before planque kept the time.
	SignedOutAt time.Time `json:"signed_out_at,omitzero"`
	// OnDemand is the grant view's (grantView): an app set up on the owner's
	// pick. tafs cloud holds every change of it for the owner, so Coach
	// reusing this connection for a new taf asks no daily number for its
	// writes.
	OnDemand bool `json:"on_demand,omitempty"`
	// Custody is the grant view's (custodyOf): who holds the sign-in or key,
	// the connection provider, planque, or the person's own Chrome. Served so tafs cloud says who
	// keeps a connection from planque's word, never from its kind.
	Custody string `json:"custody"`
	// Sites are a browser connection's signed sites (BrowserRequest.Sites),
	// and AnySite says one was signed for any public site (no sites): tafs
	// cloud gives a taf the page the person sends with a message only when
	// its host is one of the sites, or AnySite. A browser connection says
	// exactly one of them; any other kind says neither, so an absent pair
	// is never read as "any site".
	Sites   []string `json:"sites,omitempty"`
	AnySite bool     `json:"any_site,omitempty"`
	// Driver is a browser connection's way, as its grant says it:
	// "extension" for the owner's own Chrome, absent for planque's hosted
	// browser. ChromeName is that Chrome's name as planque keeps it (a
	// label: capped, no control or direction characters), for the owner to
	// tell their Chromes apart; nothing else of the Chrome is said.
	Driver     string `json:"driver,omitempty"`
	ChromeName string `json:"chrome_name,omitempty"`
}

// custodyOf says who holds g's sign-in or key: the connection provider for a
// provider's connector, the person's own Chrome for a browser grant driven
// there (its sign-ins stay in that Chrome), planque for every other (its own
// sign-in, a key, the hosted browser). The grant view and the account's
// connections say it by this rule.
func custodyOf(g *Grant) string {
	switch {
	case g.Request.Connector != nil:
		return CustodyProvider
	case g.Request.Browser != nil && g.Request.Browser.Driver == DriverExtension:
		return CustodyChrome
	}
	return CustodyPlanque
}

func connectionOf(g *Grant) connection {
	c := connection{Agent: g.Request.Agent, AgentName: label(g.Request.AgentName), Vendor: vendorName(g), Title: connectionTitle(g), Since: sinceOf(g), Kind: connectionKind(g), Status: g.statusListed()}
	c.Custody = custodyOf(g)
	if c.Status == StatusNeedsReconnect {
		c.SignedOutAt = g.SignedOutAt
	}
	switch c.Kind {
	case KindVendorSignIn:
		c.Server, c.Mode = g.Request.Server, signInMode(g)
		c.ModeWords = modeWords[c.Mode]
	case KindProvider:
		p := g.Request.Connector
		c.Entry, c.Mode = g.Request.CatalogEntry, connectorMode(g)
		if c.Entry == "" {
			c.Entry = "connector:" + p.Provider + ":" + p.Toolkit
		}
		c.ModeWords = modeWords[c.Mode]
	case KindKey:
		if a := g.Request.API; a != nil {
			c.API = &grantAPI{URL: a.URL, Base: a.Base, Auth: a.Auth}
		}
		c.Mode = signInMode(g)
		c.ModeWords = modeWords[c.Mode]
	case KindBrowser:
		// As a call reads it (browser.Allowed): no list is any public site.
		if b := g.Request.Browser; b != nil && len(b.Sites) > 0 {
			c.Sites = slices.Clone(b.Sites)
		} else {
			c.AnySite = true
		}
		if b := g.Request.Browser; b != nil && b.Driver == DriverExtension {
			c.Driver, c.ChromeName = DriverExtension, shownName(b.ChromeName)
		}
	}
	return c
}

// setupGrant is a grant as Setup's listings show it: no approval, no text.
// Server is always the request's, as before kind was added.
type setupGrant struct {
	ID string `json:"id"`
	connection
	// Server shadows connection's on purpose: Setup's listings always gave
	// the request's server, whatever the kind, and still do.
	Server  string           `json:"server"`
	Account string           `json:"account,omitempty"`
	Created string           `json:"created,omitempty"`
	Tools   []setupGrantTool `json:"tools"`
	// AskedHere: the grant was asked in the conversation the listing names
	// (askedGrants' ?session=). Always sent, false too, so a reader can tell a
	// listing that marks it from one made before it did.
	AskedHere bool `json:"asked_here"`
	// JobConnection is the connection as the taf's draft names it, as on its view (grantView).
	JobConnection *kiff.JobConnection `json:"job_connection,omitempty"`
}

func (s *Server) setupGrantOf(g *Grant) setupGrant {
	v := setupGrant{ID: g.ID, connection: connectionOf(g), Server: g.Request.Server, Account: g.Account, Created: g.Request.CreatedAt, Tools: []setupGrantTool{}}
	for _, t := range g.Request.Tools {
		v.Tools = append(v.Tools, setupGrantTool{Name: t.Name, Tool: t.Tool, Title: t.Title, ReadOnly: t.ReadOnly, SetupReads: t.SetupReads})
	}
	if c, ok := s.jobConnection(g); ok {
		v.JobConnection = &c
	}
	return v
}

// holdsSignIn: the account has this connection, not only asked for it. A
// grant asked for and never signed in to is Setup's request, and offering it
// as one the account has would say it's connected when it isn't. The same set
// the apps call a taf's connections.
func holdsSignIn(g *Grant) bool {
	switch g.statusListed() {
	case StatusConnected, StatusConnecting, StatusListed, StatusNeedsReconnect:
		return true
	case StatusPending:
		return g.SignedIn
	}
	return false
}

// capManageBilling is what KIFF calls managing the account's billing, the
// buying profile included.
const capManageBilling = "billing.manage"

// seesGrantIDs says me may read each connection's grant id in the account's
// connections: a person, with their own session, who manages billing. Never
// an API key, never a key or session bound to an agent (a taf's own, or
// Setup's), never the tafs extension's view-only Chrome: any key of the
// account reads a grant's view by its id, so the ids stay with the people
// who choose among the account's connections. A device session whose
// platform KIFF doesn't name (its device record unread, or a phone signed
// in before KIFF kept one) could be that Chrome, whose capabilities follow
// its person's role, so it reads none either: closed, as KIFF's readers
// fall back.
func seesGrantIDs(me kiff.Me) bool {
	if me.APIKey || me.AgentID != "" || !slices.Contains(me.Capabilities, capManageBilling) {
		return false
	}
	if me.DeviceSession && (me.DevicePlatform == "" || me.DevicePlatform == "chrome") {
		return false
	}
	return me.DevicePlatform != "chrome"
}

// seesChromeIDs says whether me reads each paired Chrome's id beside its
// name: a person's own session, from any device, the account's own Chrome
// included, since tafs cloud keeps each Chrome's choices by it and sets one
// only when the caller's own list names it. Never a key, nor a key or
// session bound to an agent: a taf reads its account's Chromes by name
// alone, as before.
func seesChromeIDs(me kiff.Me) bool {
	return !me.APIKey && me.AgentID == ""
}

// mayRead says whether me reads g's view: a person's session or an account
// key, and a key bound to an agent only when it may act on g (mayAct) or g is
// its own taf's.
func mayRead(me kiff.Me, g *Grant) bool {
	return me.AgentID == "" || mayAct(me, g) || me.AgentID == g.Request.Agent
}

// listsFor says whether the connections list shows g to me: every one to a
// person's session, an account key or the account's Setup; to a key bound to
// another agent, only that agent's own.
func listsFor(me kiff.Me, g *Grant) bool {
	if me.AgentID == "" || slices.Contains(me.Roles, "setup_reader") {
		return true
	}
	return g.Request.Agent == me.AgentID || g.Request.AskedBy == me.AgentID
}

// accountConnections is how the account's tafs reach their vendors, for a
// person's session, an account key or the account's Setup, and for a key
// bound to an agent its own only (listsFor): each grant that holds
// a sign-in, with its taf agent, vendor, kind, what asks for the same again
// and its mode, with no approval, text or tool, and its grant id only for
// whoever manages billing (seesGrantIDs); and, while the owner's own Chrome
// is offered, the paired Chromes' names, with their ids for a person's own
// session (seesChromeIDs). tafs cloud gives it to Coach when a conversation
// starts, for the tafs the person may see, so a new taf
// is offered the kind of connection the account already uses for a vendor,
// and lists the app connections Settings → Buying may send documents to.
func (s *Server) accountConnections(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ids := seesGrantIDs(me)
	began := time.Now()
	// The records the owner's list reads: the ended ones hold no sign-in, so
	// they stay where they are, however many there are.
	items, err := s.listRecords(r.Context(), tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	queried, stored := time.Since(began), 0
	out := []connection{}
	for _, it := range items {
		stored += len(it.Doc)
		var g Grant
		if json.Unmarshal(it.Doc, &g) != nil || g.Request.Agent == "" {
			continue
		}
		g.ver = it.Ver
		_, _ = s.expire(r.Context(), &g)
		if !holdsSignIn(&g) || !listsFor(me, &g) {
			continue
		}
		c := connectionOf(&g)
		if ids {
			c.Grant = g.ID
		}
		// As the grant view says them, by the same rule.
		c.OnDemand = g.OnDemand
		c.Guide = s.guideOf(&g)
		out = append(out, c)
	}
	// The list only reads: an older grant is told to KIFF by planque's own pass (passRegistrations), where nobody waits, as
	// well as by its own read and its calls; never in a person's list.
	// As the owner's list says it: counts and times, and nobody's id.
	s.log().InfoContext(r.Context(), "the account's connections", slog.Int("records", len(items)), slog.Int("rows", len(out)), slog.Int("stored_bytes", stored),
		slog.Int64("query_ms", queried.Milliseconds()), slog.Int64("list_ms", time.Since(began).Milliseconds()))
	answer := map[string]any{"connections": out}
	// While the owner's own Chrome is offered, its paired Chromes by name, so
	// Coach offers a taf there only when one is paired, and says how to pair
	// one when none is. Nothing about them while it isn't offered to this
	// account.
	if s.chromeOnFor(tenant) {
		chromes, err := s.KV.Query(r.Context(), tenantPK(tenant), "CHROME#")
		if err != nil {
			s.fail(w, r, err)
			return
		}
		ids := seesChromeIDs(me)
		names := []map[string]string{}
		for _, it := range chromes {
			var c Chrome
			if json.Unmarshal(it.Doc, &c) == nil && c.ID != "" {
				row := map[string]string{"name": c.Name}
				if ids {
					row["chrome_id"] = c.ID
				}
				names = append(names, row)
			}
		}
		answer["chromes"] = names
	}
	// While planque's hosted browser is offered to this account
	// (PLANQUE_BROWSER_OFFER), whether it pays (PLANQUE_BROWSER_PAY), so Coach
	// drafts no payment rules a browser that can't pay would never use.
	// Nothing about it while it isn't offered.
	if s.browserOnFor(tenant) {
		answer["browser"] = map[string]bool{"pay": s.browserPays()}
	}
	writeJSON(w, http.StatusOK, answer)
}

// listGrants is the account's grants and their signed approvals, for the
// owner: those still in use, so the list doesn't grow with every
// connection ever made. A disconnected grant's record stays until the
// account ends (its vendor tokens are gone at disconnect), and
// ?include=disconnected lists it too, as the export does.
func (s *Server) listGrants(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	ctx, parts := withListParts(r.Context())
	q, began := r.URL.Query(), time.Now()
	ended := q.Get("include") == "disconnected"
	// The list puts back what its rows show; one grant asked for by itself is read whole, as everywhere else.
	places := rowsShow
	if q.Has("grant") || q.Has("digest") {
		places = nil
	}
	var queried time.Duration
	stored := 0
	read := func() (gs []*Grant, err error) {
		var items []store.Item
		asked := time.Now()
		if ended {
			items, err = s.KV.Query(ctx, tenantPK(sr.tenant), "GRANT#")
		} else {
			items, err = s.listRecords(ctx, sr.tenant)
		}
		queried, stored = time.Since(asked), 0
		for _, it := range items {
			stored += len(it.Doc)
		}
		if err != nil {
			return nil, err
		}
		return s.grantsAt(ctx, sr.tenant, items, places)
	}
	records, err := read()
	took := time.Since(began)
	if err == nil && s.lookUpAccounts(ctx, sr.tenant, records) {
		records, err = read()
	}
	lookups := time.Since(began) - took
	if err != nil {
		s.fail(w, r, err)
		return
	}
	viewed := time.Now()
	gs, err := s.grantViews(r.WithContext(ctx), sr.tenant, records)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views := time.Since(viewed)
	// How far rows name each other on a shared sign-in: the most one row names, and all of them together, which an answer
	// grows by with the square of the rows when most share one.
	most, named := 0, 0
	for _, v := range gs {
		if v.SharesSignIn != nil {
			most, named = max(most, len(*v.SharesSignIn)), named+len(*v.SharesSignIn)
		}
	}
	// What a person waits on, in its parts: counts and times, and nobody's id.
	s.log().InfoContext(ctx, "the owner's list", slog.Int("records", len(records)), slog.Bool("ended", ended), slog.Int("stored_bytes", stored), keptBytes(records),
		slog.Int("shares_most", most), slog.Int("shares_named", named),
		slog.Int64("query_ms", queried.Milliseconds()), slog.Int64("read_ms", took.Milliseconds()), slog.Int64("lookups_ms", lookups.Milliseconds()), slog.Int64("list_ms", time.Since(began).Milliseconds()),
		slog.Group("parts", slog.Int64("index_ms", parts.index.Milliseconds()), slog.Int64("records_ms", parts.records.Milliseconds()),
			slog.Int64("decode_ms", parts.decode.Milliseconds()), slog.Int64("put_back_ms", parts.putBack.Milliseconds()), slog.Int64("views_ms", views.Milliseconds()),
			slog.Int64("writes_ms", parts.writes.Milliseconds()), slog.Int("saves", int(parts.saves.Load())),
			slog.Int64("uses_ms", parts.uses.Milliseconds()), slog.Int64("rows_ms", parts.rows.Milliseconds()), slog.Int64("text_ms", parts.text.Milliseconds()),
			slog.Int64("terms_ms", parts.terms.Milliseconds()), slog.Int64("digest_ms", parts.digest.Milliseconds())))
	if q.Has("grant") || q.Has("digest") {
		s.grantByDigest(w, r, gs, q.Get("grant"), q.Get("digest"))
		return
	}
	if !ended {
		gs = slices.DeleteFunc(gs, func(g grantView) bool { return g.Status == StatusDisconnected })
	}
	answer, err := json.Marshal(map[string]any{"grants": gs})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sent := writePacked(w, r, answer)
	s.log().InfoContext(ctx, "the owner's list, sent", slog.Int("rows", len(gs)), slog.Int("bytes", len(answer)), slog.Int("sent", sent))
}

// CodeDigestNotThis: the digest is of no words this grant shows for an approval.
const CodeDigestNotThis = "digest_not_this"

// grantByDigest answers the one grant an app was asked to approve, in the words the digest it was asked with is of: a
// computer in French asks a phone in German, and the phone shows, and signs, what the computer asked. The words are
// planque's own for this grant, found by working their digest out again, never the asker's; the rest of the row is in the
// reader's language, as in the list. Every other digest is refused in one way, so nothing is shown in its place and the
// answer tells nobody which part didn't fit.
func (s *Server) grantByDigest(w http.ResponseWriter, r *http.Request, gs []grantView, id, sum string) {
	if i := slices.IndexFunc(gs, func(v grantView) bool { return v.ID == id && takesApproval(v.of.Status) }); i >= 0 {
		v := gs[i]
		lang, ok := v.of.wordsOf(sum)
		// The one connection asked for by its digest: a phone asked for the yes that takes up its person's live
		// sign-in reads those words, which the list's rows never look for (liveSignInFor).
		if !ok && v.of.Status == StatusNeedsReconnect && v.of.takesUp == nil {
			if v.of.takesUp = s.liveSignInFor(r.Context(), v.of); v.of.takesUp != nil {
				lang, ok = v.of.wordsOf(sum)
			}
		}
		if ok = ok && s.DigestV2; ok {
			v.Lang, v.Text = v.of.shown(lang)
			v.Digest, v.DigestV = sum, 2
		}
		if ok || sum != "" && sum == v.Digest {
			writeJSON(w, http.StatusOK, map[string]any{"grants": []grantView{v}})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "that digest is of no words of this grant waiting for an approval", "code": CodeDigestNotThis})
}

// export is the human-oversight record as a file: each grant, what the
// owner read, and the phone's signature with what is needed to check it
// without planque.
func (s *Server) export(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	gs, err := s.grants(r, sr.tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	triggers, err := s.accountTriggers(r.Context(), sr.tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ops, opsTruncated, err := s.exportOperations(r.Context(), sr.tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pics, token, until, picsTruncated, err := s.exportPictures(r.Context(), sr.tenant, sr.approval.Subject)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	answer := map[string]any{
		"format":                "planque.oversight.v1",
		"tenant":                sr.tenant,
		"exported_at":           s.now().UTC(),
		"how_to_verify":         howToVerify,
		"grants":                gs,
		"triggers":              triggers,
		"trigger_how_to_verify": triggerHowToVerify,
		"operations":            ops,
		"operations_truncated":  opsTruncated,
		"pictures":              pics,
		"pictures_truncated":    picsTruncated,
	}
	if token != "" {
		answer["picture_token"], answer["picture_token_until"] = token, until
		answer["pictures_how_to_read"] = picturesHowToRead
	}
	w.Header().Set("Content-Disposition", `attachment; filename="planque-oversight-`+s.now().UTC().Format("2006-01-02")+`.json"`)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, answer)
}

// picturesHowToRead says how the export's pictures are read.
const picturesHowToRead = "Each picture is GET /v1/accounts/{tenant}/export/pictures/{step}, with picture_token in the " +
	PictureTokenHeader + " header, until picture_token_until: {step, run, grant, taken_at, sha256, image}, the image a WebP in base64url whose SHA-256 is sha256."

// howToVerify and triggerHowToVerify say how to check an exported approval
// without planque, in the account's record and in a person's own.
const (
	howToVerify = "Each approval.message is the exact text the phone signed: its sixth line is the SHA-256 of approval.body, " +
		"whose digest is the SHA-256 of the RFC 8785 form of request. approval.signature is a DER ECDSA P-256 signature " +
		"over SHA-256(message), by the key of the device approval.device_id names, which KIFF keeps: KIFF checked it " +
		"when the approval was made, and checks it again on request (POST /v1/devices/verify). An approval made before " +
		"kiff/planque#12 may instead carry approval.device_key (SPKI DER), the key itself."
	triggerHowToVerify = "Trigger approvals cover the exact subscription body, including connected account, definition, configuration and allowed channels. Check SHA-256(approval.body) against approval.message and verify its device signature as above; the signed route names this grant and trigger operation."
)

// MaxLabel bounds a name for people that a vendor gives: a name, not a text.
const MaxLabel = 100

// label is a vendor-given name for people, on one line and bounded; "" when
// it has a control character or is too long, so the caller's fallback shows.
// shownName is a kept label as another reader shows it: a label still, with
// no format character (a direction mark, a zero-width joiner) that could
// reorder or hide the words around it.
func shownName(s string) string {
	return label(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s))
}

func label(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len([]rune(s)) > MaxLabel || strings.ContainsFunc(s, unicode.IsControl) {
		return ""
	}
	return s
}

// What disconnecting does at the vendor (grantView.VendorRevoke).
const (
	revokeAtVendor   = "revoked"
	revokeRequested  = "revoke_requested"
	revokeNotOffered = "not_revoked"
	revokeKeyStays   = "key_stays"
)

// vendorRevokeOf says what disconnecting g does at its vendor: a sign-in is
// revoked there when the vendor's OAuth metadata names a revocation endpoint
// (oauth.Client.Revoke), and only deleted here when it names none; a key the
// owner made stays valid there until the owner deletes it; a managed sign-in
// is disabled at its connection platform at once (revokeConnector), and its
// revocation at the vendor is asked of the platform, which does it later and
// never says it's done, so it's requested, never "revoked". A browser, or a
// grant that holds nothing at a vendor, says nothing.
func vendorRevokeOf(g *Grant) string {
	switch {
	case g.Request.Kind == KindAPIKey:
		return revokeKeyStays
	case g.Request.Kind == KindBrowser:
		return ""
	case g.Request.Connector != nil:
		return revokeRequested
	case g.Vendor.Token == "":
		return ""
	case g.Vendor.Revocation == "":
		return revokeNotOffered
	}
	return revokeAtVendor
}

// signInEnded says what ending g did with the sign-in or key it held, for
// its disconnect record, the same whichever door ended it (the owner's
// Disconnect, or its taf's end): kept for another connection, revoked, or
// only deleted here, and then what stays at the vendor. "" when g held
// none of these, and the caller says what it held. held: whether g held a
// sign-in of its own, so one that never signed in isn't said deleted.
func signInEnded(g *Grant, held bool) string {
	notOffered := vendorRevokeOf(g) == revokeNotOffered
	switch {
	case g.keptFor > 0:
		return "the sign-in stays, another taf's connection uses it"
	case g.revokedShared && g.Request.Kind == KindAPIKey:
		return "the key it shared was deleted here, no other connection used it; it stays valid at " + vendorName(g) + " until the owner deletes it there"
	case g.revokedShared && notOffered:
		return "the sign-in it shared was deleted here, no other connection used it; " + vendorName(g) + " offers no revocation, so the sign-in ends there only when the owner removes tafs's access there"
	case g.revokedShared:
		return "the sign-in it shared was revoked, no other connection used it"
	case g.TokenOf != "":
		return "the sign-in it used stays with the connection it came from"
	case g.Request.Kind == KindAPIKey:
		return "key deleted here; it stays valid at " + vendorName(g) + " until the owner deletes it there"
	case notOffered && held:
		return "token deleted here; " + vendorName(g) + " offers no revocation, so the sign-in ends there only when the owner removes tafs's access there"
	}
	return ""
}

// serverOf names where a grant's tools are, in words people and agents read (record lines, refusals, results): a
// browser grant's sites ("Websites" with none), never its worker's host, an address of planque's own infrastructure;
// any other grant's server host.
func serverOf(g *Grant) string {
	if g.Request.Browser != nil || g.Request.Kind == KindBrowser {
		return browserVendorName(g.Request.Browser)
	}
	return hostOf(g.Request.Server)
}

// vendorName is the vendor as the owner reads it: its own name, else the
// host of its server.
func vendorName(g *Grant) string {
	// A browser grant is called by its sites ("Websites" with none), never its
	// worker's host: an address of planque's own infrastructure means nothing
	// to the owner. Read here, so a grant whose stored name a listing
	// overwrote (with the worker server's empty name) reads right too.
	if g.Request.Browser != nil {
		return browserVendorName(g.Request.Browser)
	}
	// A vendor's own reviewed server is called by its app's name, a grant
	// stored with its server's own name ("stripe-mcp") too.
	// Its entry may be the one recorded beside an older request (Grant.Entry),
	// or none, on Stripe's own server.
	if n := grantVendor(g, entryOf(g)); n != "" {
		return n
	}
	if g.VendorName != "" {
		return g.VendorName
	}
	return serverOf(g)
}

// Events written before #16 named who signed by ids: "by user_… on device
// dev_…" (#11) or "on the phone ab12 cd34 ef56 7890". These match only
// those old words; new events never carry them.
var (
	legacyDevice = regexp.MustCompile(` by \S+ on device (dev_[a-z0-9]+)`)
	legacyPhone  = regexp.MustCompile(` on the phone [0-9a-f]{4}( [0-9a-f]{4}){3}`)
)

// ownerEvents is g's record as the owner reads it: an event written before
// #16 says who signed in today's words (the device's name from the grant's
// approval when it is that device, else the same fallbacks as Who), with the
// stored line kept beside it as Recorded. Storage is never rewritten.
func ownerEvents(g *Grant) []Event {
	out := make([]Event, len(g.Events))
	for i, e := range g.Events {
		what := legacyDevice.ReplaceAllStringFunc(e.What, func(m string) string {
			id := legacyDevice.FindStringSubmatch(m)[1]
			if a := g.Approval; a != nil && a.DeviceID == id && a.DeviceName != "" {
				return " on " + a.DeviceName
			}
			return " on a device signed in to KIFF"
		})
		what = legacyPhone.ReplaceAllString(what, " on the enrolled phone")
		out[i] = e
		if what != e.What {
			out[i].What, out[i].Recorded = what, e.What
		}
	}
	return out
}

// setupRead was the asking agent reading a setup_reads tool through
// planque itself (kiff/tafs#174), with no permit. Those reads go through
// KIFF's gateway now, on Setup's own read Card (kiff/tafs#138), so this
// answers 410.
func (s *Server) setupRead(w http.ResponseWriter, r *http.Request) {
	// Setup's reads go through KIFF's gateway now, decided on its own read
	// Card, and the relay sends them only with KIFF's permit (kiff/tafs#138).
	writeErr(w, http.StatusGone, "Setup reads through KIFF's gateway now: call the tool there, by the name the grant lists")
}

// askedByAccountKey is who asked a grant made with an account key, not an
// agent's: tafs cloud's Connect apps, for one.
const askedByAccountKey = "an account key"

// mayAct says whether me may list a grant, read its catalog and propose its
// tools: the agent that asked for it, or, for a grant an account key asked,
// the grant's own taf agent and the account's Setup (Coach), whose key KIFF
// gives the setup_reader role. Proposing grants nothing: the owner still
// approves each tool on the phone.
func mayAct(me kiff.Me, g *Grant) bool {
	if me.AgentID == "" {
		return false
	}
	if me.AgentID == g.Request.AskedBy {
		return true
	}
	if g.Request.AskedBy != askedByAccountKey {
		return false
	}
	return me.AgentID == g.Request.Agent || slices.Contains(me.Roles, "setup_reader")
}

// markEntrySetupReads is tools with SetupReads set on each of the entry's
// read-only tools the names pick, by the vendor's tool name or its own, and
// "" for the message when it can't: a name that isn't one of the tools asked
// for, or one that isn't a read, says which and what the reads are. The
// entry's own tools aren't changed: a copy is marked.
func markEntrySetupReads(tools []ToolRequest, names []string) ([]ToolRequest, string) {
	if msg := setupReadNames(names); msg != "" {
		return nil, msg
	}
	out := slices.Clone(tools)
	var reads []string
	for _, t := range out {
		if t.ReadOnly {
			reads = append(reads, t.Tool)
		}
	}
	for _, n := range names {
		i := slices.IndexFunc(out, func(t ToolRequest) bool { return t.Tool == n || t.Name == n })
		if i < 0 || !out[i].ReadOnly {
			return nil, "setup_reads names this entry's read-only tools: " + n + " isn't one; its reads are " + strings.Join(reads, ", ")
		}
		out[i].SetupReads = true
	}
	return out, ""
}

// markReviewed marks a key grant's API "reviewed" when its description was
// checked against a reviewed catalog entry's digest (expected), so the card may
// say its tools were reviewed. SourceKind is signed with the rest of the
// request. A key asked by its own description's URL (no entry, no expected
// digest) stays unmarked, and its card says what the published description lists.
func markReviewed(api *APIRequest, expected string) {
	if api != nil && expected != "" && api.SourceKind == "" {
		api.SourceKind = "reviewed"
	}
}

// logStep logs one line when a grant's sign-in moves (cancelled): its id, the
// step and its status, never a token, an account or a code, so a step is never
// invisible in the log.
func (s *Server) logStep(ctx context.Context, g *Grant, step string) {
	s.log().InfoContext(ctx, "grant sign-in step", slog.String("grant", g.ID), slog.String("step", step), slog.String("status", g.Status),
		slog.String("agent", g.Request.Agent))
}

// cancelledBefore says the owner cancelled a sign-in (SignInsAfter) after
// this link was issued: a link lives signInTTL from its issue.
func cancelledBefore(g *Grant, p pendingSignIn) bool {
	return !g.SignInsAfter.IsZero() && p.Expires.Add(-signInTTL).Before(g.SignInsAfter)
}

// cancelSignIn is the owner's Cancel on a sign-in under way, signed by the
// device key alone (it takes authority away, as a disconnect does): never more
// than starting the sign-in took. Every link issued before it is refused when
// the vendor sends the owner back (SignInsAfter). A grant waiting for its first
// sign-in goes back to waiting for the owner's approval; a token that came
// back and nobody confirmed is revoked; a connected grant's new sign-in
// (a renewal) is dropped, and the connection goes on with the sign-in it has.
// A connection that works is never cut here: a grant with nothing under way
// answers as it is.
func (s *Server) cancelSignIn(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	ctx := r.Context()
	g, err := s.loadGrant(ctx, sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g.SignInsAfter = s.now().UTC()
	who := sr.approval.Who()
	at := g
	if g.signingInAgain() {
		at = g.newSignIn()
	}
	switch {
	case g.renewing():
		s.endRenewal(ctx, g, "the owner cancelled the new sign-in "+who)
		s.logStep(ctx, g, "sign_in_cancelled")
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	case g.Status == StatusSignedIn:
		// Back from the vendor, never confirmed: its token goes now, not when its confirm would have lapsed.
		problems := s.revoke(ctx, at)
		g.ConfirmHash, g.ConfirmBy = "", time.Time{}
		askedWordsBack(g)
		what := "the owner cancelled the sign-in " + who + "; the sign-in nobody confirmed was revoked"
		if len(problems) > 0 {
			// As a disconnect says it: what couldn't be done, never "revoked" for a token the sweep still holds.
			what = "the owner cancelled the sign-in " + who + "; " + strings.Join(problems, "; ")
		}
		g.event(s.now(), what)
	case g.Status == StatusApproved:
		what := "the owner cancelled the sign-in " + who + "; its link no longer connects anything"
		// A managed connector's sign-in is a connection at the provider already: it's disabled there too, so a page
		// finished at the provider after Cancel grants nothing either.
		if g.Connector != nil {
			if err := s.revokeConnector(ctx, at); err != nil {
				what += "; the provider's connection could not be disabled yet: " + err.Error()
			}
		}
		g.event(s.now(), what)
	default:
		// Nothing under way: links issued before now are refused all the same.
		g.event(s.now(), "the owner cancelled a sign-in "+who+"; nothing was under way")
		if err := s.saveGrant(ctx, g); err != nil {
			s.fail(w, r, err)
			return
		}
		s.logStep(ctx, g, "sign_in_cancelled")
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	g.Approval, g.HeldUntil = nil, time.Time{}
	if g.Reconnect {
		g.backToSignedOut()
	} else {
		g.Status = StatusPending
		// A managed connector's sign-in that never connected is let go, so approving again starts a new one.
		if g.Connector != nil && !g.SignedIn {
			g.Connector = nil
		}
	}
	if err := s.saveGrant(ctx, g); err != nil {
		s.fail(w, r, err)
		return
	}
	s.logStep(ctx, g, "sign_in_cancelled")
	writeJSON(w, http.StatusOK, s.view(r, g))
}
