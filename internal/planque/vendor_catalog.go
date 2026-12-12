package planque

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/kiff/planque/internal/appconfig"
	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/profile"
)

// CatalogEntry is an operator-installed, reviewed connection definition.
// It holds public protocol facts, never credentials. Revisions are immutable:
// changing operations or access requires a new id and owner approval.
type CatalogEntry struct {
	ID     string `json:"-"`
	Vendor string `json:"vendor"`
	Title  string `json:"title"`
	// Titles is Title in other languages, by language tag ("de", "pt-br"):
	// what Connect apps shows a person who asks in that language. English
	// stays in Title, and a language with none reads Title (TitleIn).
	Titles        map[string]string `json:"titles,omitempty"`
	Icon          string            `json:"icon,omitempty"`
	Kind          string            `json:"kind,omitempty"`
	Server        string            `json:"server,omitempty"`
	Application   string            `json:"application,omitempty"`
	API           *apiAsk           `json:"api,omitempty"`
	VersionHeader string            `json:"version_header,omitempty"`
	// TestOnly keeps an entry (a sandbox's test data) from every account but the test accounts
	// (PLANQUE_MANAGED_TEST_TENANTS): not listed, not found, and its grant not accepted.
	TestOnly bool `json:"test_only,omitempty"`
	// Withdrawn keeps an entry from every account, the test accounts included: not listed, not
	// found, and a new grant for it not accepted. The entry stays, so a grant made before keeps
	// working until it's ended. For a way to connect an app that is no longer offered.
	Withdrawn         bool            `json:"withdrawn,omitempty"`
	DescriptionSHA256 string          `json:"description_sha256,omitempty"`
	Tools             []ToolRequest   `json:"tools"`
	Profile           json.RawMessage `json:"profile"`
}

// entryOffered says whether tenant may see and ask for e: every account for a reviewed entry, the test
// accounts alone for a TestOnly one, and no account for a Withdrawn one.
func (s *Server) entryOffered(tenant string, e CatalogEntry) bool {
	if e.Withdrawn {
		return false
	}
	// A published entry on Qonto's domain (by key, by its server, or a
	// registered app's) is Qonto: offered only where Qonto is available.
	if s.entryIsQonto(e) && s.qontoUnavailable(tenant) {
		return false
	}
	return !(e.TestOnly || s.Applications[e.Application].TestOnly) || s.ManagedTestTenants[tenant]
}

var catalogID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}@[1-9][0-9]{0,8}$`)

// titleLang is a Titles key: a language, with a region or script after a
// hyphen when that language is written two ways ("pt-br").
var titleLang = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})?$`)

// TitleIn is the entry's title in lang, a language tag as an app sends it
// ("pt-BR", "de-CH", "zh_Hant"): that tag's own title, else its language's,
// else Title (English).
func (e CatalogEntry) TitleIn(lang string) string {
	return inLanguage(e.Titles, lang, e.Title)
}

// inLanguage is titles' line for lang (its tag, then its language), else
// fallback.
func inLanguage(titles map[string]string, lang, fallback string) string {
	tag := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(lang)), "_", "-")
	if t, ok := titles[tag]; ok && tag != "" {
		return t
	}
	if base, _, _ := strings.Cut(tag, "-"); base != "" {
		if t, ok := titles[base]; ok {
			return t
		}
	}
	return fallback
}

// catalogLang is the language a catalog read is shown in: its lang
// parameter, else the first language its Accept-Language names.
func catalogLang(r *http.Request) string {
	if lang := strings.TrimSpace(r.URL.Query().Get("lang")); lang != "" {
		return lang
	}
	first, _, _ := strings.Cut(r.Header.Get("Accept-Language"), ",")
	tag, _, _ := strings.Cut(first, ";")
	return strings.TrimSpace(tag)
}

// maxCatalogEntries is how many apps one catalog read lists.
const maxCatalogEntries = 300

// AppsFirst are the apps people connect first, by slug: the apps Explore
// shows, then the launched countries' top apps (the country launch
// tracker's Top apps column, the ones on most countries' rows first). The
// guides index lists them first, and Connect apps keeps them past its cap.
// A slug the provider doesn't offer matches nothing.
var AppsFirst = []string{"gmail", "googlesheets", "stripe", "github", "linkedin", "qonto",
	"googlecalendar", "googledrive", "googledocs", "outlook", "slack", "notion", "hubspot", "shopify", "calendly", "trello", "asana", "airtable",
	"microsoft_teams", "whatsapp", "zoom", "webex", "sumup", "xero", "sage", "odoo", "bexio", "personio", "fortnox"}

// firstRank is an entry's place in AppsFirst, by its vendor's slug, or past
// the end for any other.
func firstRank(e catalogEntryView) int {
	if i := slices.Index(AppsFirst, strings.ToLower(e.Vendor)); i >= 0 {
		return i
	}
	return len(AppsFirst)
}

// capCatalog is entries cut to maxCatalogEntries, and how many it left out:
// the ones the account has a connection to (any state but "available") stay,
// whatever their place, then AppsFirst in its order, then the rest in the
// order given. So a list the managed apps grow past the cap never drops the
// apps people connect first.
func capCatalog(entries []catalogEntryView) ([]catalogEntryView, int) {
	if len(entries) <= maxCatalogEntries {
		return entries, 0
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if own, other := entries[i].State != "available", entries[j].State != "available"; own != other {
			return own
		}
		return firstRank(entries[i]) < firstRank(entries[j])
	})
	return entries[:maxCatalogEntries], len(entries) - maxCatalogEntries
}

// DecodeCatalog validates the entire configuration before serving it. No
// client request can install a catalog entry or replace its profile.
func DecodeCatalog(raw []byte, apps map[string]appconfig.Application) (map[string]CatalogEntry, error) {
	if len(raw) > openapi.MaxBytes {
		return nil, errors.New("vendor catalog exceeds 16 MB")
	}
	var entries map[string]CatalogEntry
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&entries) != nil || dec.Decode(new(any)) != io.EOF || entries == nil || len(entries) > 500 {
		return nil, errors.New("vendor catalog must be an object of at most 500 documented entries")
	}
	for id, entry := range entries {
		entry.ID = id
		if err := entry.validate(apps); err != nil {
			return nil, fmt.Errorf("vendor catalog %s: %w", id, err)
		}
		entries[id] = entry
	}
	return entries, nil
}

func catalogHTTPS(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func (e CatalogEntry) validate(apps map[string]appconfig.Application) error {
	if !catalogID.MatchString(e.ID) || label(e.Vendor) != e.Vendor || e.Vendor == "" || label(e.Title) != e.Title || e.Title == "" {
		return errors.New("a catalog entry needs a versioned id, vendor and title")
	}
	for tag, t := range e.Titles {
		if !titleLang.MatchString(tag) || label(t) != t || t == "" {
			return errors.New("a catalog entry's titles are by language tag (\"de\", \"pt-br\"), each a label")
		}
		// Connect apps shows the vendor as the row's name and the rest of the
		// title under it, which works only when the title starts with it.
		if strings.HasPrefix(e.Title, e.Vendor) && !strings.HasPrefix(t, e.Vendor) {
			return fmt.Errorf("a catalog entry's %s title must start with its vendor, as its English one does", tag)
		}
	}
	if e.Icon != "" && !catalogHTTPS(e.Icon) {
		return errors.New("a catalog icon must be a fixed HTTPS URL")
	}
	p, err := profile.Parse(e.Profile)
	if err != nil {
		return err
	}
	if p.Source != "catalog" || p.CatalogEntry != e.ID || p.Vendor != e.Vendor || p.TestProven {
		return errors.New("the reviewed profile must name this catalog entry and vendor; test evidence is recorded separately")
	}
	if len(e.Tools) == 0 {
		return errors.New("a catalog entry must supply its operations before approval")
	}
	raw, _ := json.Marshal(e.Tools)
	var tools []ToolRequest
	_ = json.Unmarshal(raw, &tools)
	if _, err := deriveProfileFields(e.Profile, tools, true); err != nil {
		return err
	}
	if r := checkTools("catalog", tools); r != nil {
		return errors.New(r.Msg)
	}
	if msg := oneOfWithoutKey(e.Kind, tools); msg != "" {
		return errors.New(msg)
	}
	server, header := e.Server, e.VersionHeader
	var api *APIRequest
	switch {
	case e.Application != "":
		app, ok := apps[e.Application]
		if !ok || app.Validate() != nil || e.Kind != "" && e.Kind != app.Kind || e.Server != "" && e.Server != app.Server || e.API != nil || e.DescriptionSHA256 != "" {
			return errors.New("a catalog application must use its configured endpoints and operations")
		}
		if e.VersionHeader != "" {
			return errors.New("an application supplies its own reviewed version header")
		}
		server, header = app.Server, app.VersionHeader
		if app.Kind == appconfig.REST {
			api = &APIRequest{}
			if r := apiToolsCheck(app.Snapshot, tools); r != nil {
				return errors.New(r.Msg)
			}
		}
	case e.Kind == KindAPIKey:
		if e.API == nil || !catalogHTTPS(e.API.URL) || e.Server != "" && e.Server != e.API.Base {
			return errors.New("a key catalog entry needs fixed API source and base URLs")
		}
		switch {
		case len(e.API.Bases) > 0:
			// A closed list of regions, the owner picking one: each a fixed address, with no base beside them.
			if e.API.Base != "" || len(e.API.Bases) < 2 || len(e.API.Bases) > 8 {
				return errors.New("a key catalog entry's regions are 2 to 8 fixed addresses, with no base beside them")
			}
			for i, b := range e.API.Bases {
				if !catalogHTTPS(b) || accountTemplate(b) || slices.Contains(e.API.Bases[:i], b) {
					return errors.New("each of a key catalog entry's regions is a distinct fixed HTTPS address")
				}
			}
		case accountTemplate(e.API.Base):
			if !templateValid(e.API.Base) {
				return errors.New("a key catalog entry's account template is https://{account}.<the vendor's own domain>[/path]: the variable once, alone in the first label, and the domain written out")
			}
		case !catalogHTTPS(e.API.Base):
			return errors.New("a key catalog entry needs fixed API source and base URLs")
		}
		sum, err := hex.DecodeString(e.DescriptionSHA256)
		if err != nil || len(sum) != 32 || e.DescriptionSHA256 != strings.ToLower(e.DescriptionSHA256) {
			return errors.New("a key catalog entry needs the reviewed description's SHA-256")
		}
		if e.API.Auth.Check() != nil {
			return errors.New("a key catalog entry must say where the key goes")
		}
		if strings.ContainsAny(e.API.Auth.User, "{}") && (e.API.Auth.In != "basic" || !loginUserValid(e.API.Auth.User)) {
			return errors.New("a key catalog entry's Basic username is fixed, or {login} or {login}/token, the owner's own login")
		}
		server, api = e.API.Base, &APIRequest{}
		if len(e.API.Bases) > 0 {
			server = e.API.Bases[0]
		}
		if accountTemplate(server) {
			server = sampleBase(server)
		}
		// Every region keeps the pinned path the profile reviewed.
		for _, b := range e.API.Bases {
			if err := bindProfileTransport(e.Profile, &APIRequest{}, b, header); err != nil {
				return err
			}
		}
	case e.Kind == "":
		if !catalogHTTPS(server) || e.API != nil || e.DescriptionSHA256 != "" {
			return errors.New("an MCP catalog entry needs its fixed server")
		}
	default:
		return errors.New("unsupported catalog connection kind")
	}
	return bindProfileTransport(e.Profile, api, server, header)
}

type catalogEntryView struct {
	Entry  string `json:"entry"`
	Vendor string `json:"vendor"`
	Title  string `json:"title"`
	Icon   string `json:"icon,omitempty"`
	How    string `json:"how"`
	// Managed: the vendor has an active managed mark and every endpoint the
	// entry has is on the mark's hosts.
	Managed bool `json:"managed,omitempty"`
	// Account: the entry is at an account's address, as this template; the
	// grant asks for the owner's account. Regions: the entry is at one of
	// these, the grant asks which.
	Account string   `json:"account,omitempty"`
	Regions []string `json:"regions,omitempty"`
	// Login: the grant asks for the owner's login at the vendor, an email.
	Login bool   `json:"login,omitempty"`
	State string `json:"state"`
	Grant string `json:"grant,omitempty"`
	// Proved: the app connects today this entry's way, as a check connected
	// it, since when and where that's recorded (proved.json). None for an
	// app no check has connected this way.
	Proved *Proof `json:"proved,omitempty"`
}

// vendorCatalog combines configured entries with paginated provider discovery.
// Connection state is read only for the authenticated account.
func (s *Server) vendorCatalog(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	if _, err := s.agentKey(r, tenant); err != nil {
		s.fail(w, r, err)
		return
	}
	states, err := s.entryStates(r.Context(), tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	entries := []catalogEntryView{}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	lang := catalogLang(r)
	for id, e := range newestRevisions(s.catalogEntries()) {
		// A withdrawn entry is still listed, under its own state, to an account that holds a live grant on it, so
		// that connection stays among the account's own with its Disconnect. It's never listed as available.
		if _, held := states[id]; !s.entryOffered(tenant, e) && !(e.Withdrawn && held) {
			continue
		}
		title := e.TitleIn(lang)
		if q != "" && !strings.Contains(strings.ToLower(e.Vendor+" "+e.Title+" "+title), q) {
			continue
		}
		v := catalogEntryView{Entry: id, Vendor: e.Vendor, Title: title, Icon: e.Icon, How: reviewedHow(e), State: "available"}
		v.Managed = s.entryManaged(e)
		if e.API != nil {
			if accountTemplate(e.API.Base) {
				v.Account = e.API.Base
			}
			v.Regions = e.API.Bases
			v.Login = loginTemplate(e.API.Auth)
		}
		if state, ok := states[id]; ok {
			v.State, v.Grant = state.State, state.Grant
		}
		entries = append(entries, v)
	}
	// The browser (kiff/planque#86): planque's own entry, asked for with
	// POST …/catalog/browser/grants, or POST …/grants with kind browser.
	browserTitle := inLanguage(useWebsites, lang, "Use websites")
	if s.browserOnFor(tenant) && (q == "" || strings.Contains(strings.ToLower(browserVendor+" use websites "+browserTitle), q)) {
		v := catalogEntryView{Entry: BrowserEntry, Vendor: browserVendor, Title: browserTitle, How: KindBrowser, State: "available"}
		if state, ok := states[BrowserEntry]; ok {
			v.State, v.Grant = state.State, state.Grant
		}
		entries = append(entries, v)
	}
	// Stripe: planque's own entry, a direct sign-in to Stripe's MCP server
	// with test mode (stripe_refunds.go), listed on every page as the
	// reviewed entries are: a later page that lists a managed Stripe the
	// account connected before still has this route beside it, so an app
	// that keeps one row per app never loses the direct one.
	if q == "" || strings.Contains(strings.ToLower(stripeVendor), q) {
		v := catalogEntryView{Entry: StripeEntry, Vendor: stripeVendor, Title: stripeVendor, Icon: stripeIcon, How: "oauth", State: "available"}
		if state, ok := states[StripeEntry]; ok {
			v.State, v.Grant = state.State, state.Grant
		}
		entries = append(entries, v)
	}
	// Qonto: planque's own entry, a direct sign-in to Qonto's MCP server
	// with reviewed scopes (qonto.go), listed on every page, as Stripe's.
	if !s.qontoUnavailable(tenant) && (q == "" || strings.Contains(strings.ToLower(qontoVendor), q)) {
		v := catalogEntryView{Entry: QontoEntry, Vendor: qontoVendor, Title: qontoVendor, Icon: qontoIcon, How: "oauth", State: "available"}
		if state, ok := states[QontoEntry]; ok {
			v.State, v.Grant = state.State, state.Grant
		}
		entries = append(entries, v)
	}
	providerID := r.URL.Query().Get("provider")
	if providerID == "" {
		providerID = s.defaultProvider()
	}
	next := ""
	skipped := 0
	partial := false
	if providerID != "" {
		provider := s.connectorFor(providerID, tenant)
		if provider == nil {
			writeErr(w, http.StatusBadRequest, "no such catalog provider")
			return
		}
		page, err := provider.Catalog(r.Context(), r.URL.Query().Get("q"), r.URL.Query().Get("cursor"))
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, "the connection catalog is unavailable")
			return
		}
		next = page.Next
		skipped = page.Skipped
		partial = page.Partial
		for _, app := range page.Items {
			id := "connector:" + providerID + ":" + app.Slug
			// The managed connector's Stripe and Qonto aren't offered: each is
			// a direct entry above, Stripe's the one with test mode, Qonto's
			// the one with reviewed scopes. Nor is an app this account can't
			// connect through it (managedAllowed), so Connect never offers
			// what it would then refuse. A connection made to one before
			// stays listed, so it can be disconnected.
			if _, made := states[id]; (directEntryFor(app.Slug) != "" || !s.managedAllowed(tenant, app.Slug)) && !made {
				continue
			}
			v := catalogEntryView{Entry: id, Vendor: app.Slug, Title: label(app.Name), Icon: app.Icon, How: "oauth", State: "available"}
			// An app that needs an operator's own credentials first is listed,
			// said as such, and not started (kiff/planque#87).
			if app.Setup == connector.SetupNeedsSetup {
				v.State = "needs_setup"
			}
			if state, ok := states[id]; ok {
				v.State, v.Grant = state.State, state.Grant
			}
			entries = append(entries, v)
		}
	}
	// At most maxCatalogEntries, the ones the account has a connection to
	// first so none of its own drops out, then the rest in the provider's
	// order; "more" says how many were left out (a search finds the others).
	entries, more := capCatalog(entries)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Entry < entries[j].Entry })
	proved := s.provedMap(r.Context())
	for i := range entries {
		entries[i].Proved = proofOf(proved, entries[i].Entry, entries[i].How)
	}
	// Every proof, by app: an app proved by key with no key entry (Stripe's,
	// Shippo's) is proved on by_key, the way it was run, and on no entry.
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "by_key": true, "proved": proved, "provider": providerID, "next_cursor": next, "skipped": skipped, "partial": partial, "more": more})
}

// entryStates is each catalog entry the tenant has a connection to, with its
// state and the grant that says so: the catalog and the tool search mark an
// app the same way. connected, else needs_reconnect, else signed_in: a
// sign-in planque holds that no taf's tools are in KIFF for yet (listed, its
// confirm still to come, or reused while its tools wait for the owner). The
// owner's list shows signed_in under their own apps, so a sign-in nothing uses
// can always be found and disconnected.
func (s *Server) entryStates(ctx context.Context, tenant string) (map[string]catalogEntryView, error) {
	items, err := s.liveGrants(ctx, tenant)
	if err != nil {
		return nil, err
	}
	states := map[string]catalogEntryView{}
	for _, it := range items {
		var g Grant
		if json.Unmarshal(it.Doc, &g) != nil || g.Tenant != tenant {
			continue
		}
		// Any connection to the app counts, a Coach-started one included.
		entry := s.appEntry(&g)
		if entry == "" {
			continue
		}
		state := ""
		switch {
		case len(g.TriggerIDs) > 0 && g.SignedIn && g.Status != StatusDisconnected && g.Status != StatusFailed && g.Status != StatusNeedsReconnect, g.Status == StatusConnected || g.Status == StatusPending && len(g.Connected) > 0:
			state = "connected"
		case g.Status == StatusNeedsReconnect:
			state = "needs_reconnect"
		case g.Status == StatusListed || g.Status == StatusSignedIn || g.Status == StatusPending && g.SignedIn:
			state = "signed_in"
		}
		if state == "" {
			continue
		}
		// The strongest state stands, and between two the same, the older grant.
		previous, had := states[entry]
		if had && (entryStateRank[previous.State] > entryStateRank[state] ||
			previous.State == state && previous.Grant < g.ID) {
			continue
		}
		states[entry] = catalogEntryView{State: state, Grant: g.ID}
	}
	return states, nil
}

// entryStateRank orders an app's states when it has more than one connection.
var entryStateRank = map[string]int{"signed_in": 1, "needs_reconnect": 2, "connected": 3}

func (s *Server) requestCatalogGrant(w http.ResponseWriter, r *http.Request) {
	// Authenticate before revealing whether the entry exists.
	if _, err := s.agentKey(r, r.PathValue("tenant")); err != nil {
		s.fail(w, r, err)
		return
	}
	id := r.PathValue("entry")
	if id == StripeEntry {
		// A direct sign-in to Stripe's MCP server, connected first: its
		// tools are chosen from what the server lists.
		s.requestGrantFrom(w, r, &CatalogEntry{ID: StripeEntry, Vendor: stripeVendor, Title: stripeVendor, Server: stripeServer, Tools: []ToolRequest{}})
		return
	}
	if id == QontoEntry {
		if s.qontoUnavailable(r.PathValue("tenant")) {
			writeQontoUnavailable(w)
			return
		}
		// A direct sign-in to Qonto's MCP server, connected first: its tools
		// are chosen from what the server lists.
		s.requestGrantFrom(w, r, &CatalogEntry{ID: QontoEntry, Vendor: qontoVendor, Title: qontoVendor, Server: qontoServer, Tools: []ToolRequest{}})
		return
	}
	if id == BrowserEntry || id == BrowserEntry+"@1" {
		// "browser@1" is the catalog's own form (<id>@<version>), as Coach's
		// a-browser-taf asks and the browser's profile records. Whether a
		// browser is here is the request's to say: the hosted one needs
		// planque's worker, the owner's own Chrome doesn't.
		s.requestGrantFrom(w, r, &CatalogEntry{ID: BrowserEntry, Vendor: browserVendor, Title: "Use websites", Kind: KindBrowser})
		return
	}
	entry, ok := s.catalogEntries()[id]
	if ok && s.entryIsQonto(entry) && s.qontoUnavailable(r.PathValue("tenant")) {
		writeQontoUnavailable(w)
		return
	}
	if ok && !s.entryOffered(r.PathValue("tenant"), entry) {
		ok = false
	}
	if !ok {
		if provider, toolkit, match := connectorEntry(id); match {
			switch directEntryFor(toolkit) {
			case StripeEntry:
				// A proof test account connects Stripe only by a test key.
				if a := s.testTenantManaged(r.PathValue("tenant"), toolkit); a != nil {
					writeTestTenant(w, a.onlyByTestKey())
					return
				}
				writeErr(w, http.StatusConflict, "Stripe connects directly, with test mode: ask for catalog entry "+StripeEntry)
				return
			case QontoEntry:
				writeErr(w, http.StatusConflict, "Qonto connects directly, with reviewed scopes: ask for catalog entry "+QontoEntry)
				return
			}
			s.requestConnectorGrant(w, r, provider, toolkit)
			return
		}
		writeErr(w, http.StatusNotFound, "no such catalog entry")
		return
	}
	entry.ID = id
	if err := entry.validate(s.Applications); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "that catalog entry is not configured for this installation")
		return
	}
	// Grant naming and profile derivation mutate their inputs. Freeze a new
	// copy so requests and concurrent accounts never mutate installed facts.
	raw, err := json.Marshal(entry)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var frozen CatalogEntry
	if err := json.Unmarshal(raw, &frozen); err != nil {
		s.fail(w, r, err)
		return
	}
	frozen.ID = id
	s.requestGrantFrom(w, r, &frozen)
}

// reviewedHow is how a reviewed entry connects, in the catalog's words: "key"
// for a key entry, else "oauth".
func reviewedHow(e CatalogEntry) string {
	if e.Kind == KindAPIKey {
		return "key"
	}
	return "oauth"
}
