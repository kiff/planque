package planque

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/kiff/planque/internal/connector"
)

// A tool found by words, with its app as it stands (kiff/planque#87).
type foundTool struct {
	Entry       string `json:"entry"`
	App         string `json:"app"`
	AppTitle    string `json:"app_title"`
	AppState    string `json:"app_state"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ReadOnly    bool   `json:"read_only"`
	// ToolKind is KIFF's class of a managed tool, as its classing answered before any sign-in: what a first card can ask
	// about. None for a reviewed entry's tool, nor a vendor's own sign-in found as the app: planque holds no definition of
	// those that KIFF classes from until the vendor lists them, once connected, and a class read from a name alone could
	// differ from the one after. Never guessed.
	ToolKind
	// SignIn marks planque's own sign-in entry for a vendor (stripe):
	// it has no tools until the owner signs in, so it's found as the app
	// itself, with no slug, and asked for by its entry with no tools.
	SignIn bool `json:"sign_in,omitempty"`
}

// closedApp is an app a search names that nobody can connect, and why, so whoever searched can say it in place of looking on.
type closedApp struct {
	App string `json:"app"`
	Why string `json:"why"`
}

// closedApps are the money accounts that q names, by whole words, or that are among apps.
func closedApps(q string, apps []string) (out []closedApp) {
	for _, m := range moneyAccounts {
		if namesApp(q, "", m.Name) || slices.ContainsFunc(apps, func(a string) bool { return moneyAccountNamed(a) == m.Name }) {
			out = append(out, closedApp{App: m.Name, Why: moneyAccountRefusal(m.Name)})
		}
	}
	return out
}

// unmatchedApp is an app a search names that can be connected, and none of whose tools has the search's words: it's there
// all the same, so whoever searched isn't left to read an empty list as no such app.
type unmatchedApp struct {
	App   string `json:"app"`
	Entry string `json:"entry"`
	Why   string `json:"why"`
}

// unmatchedWhy is what an unmatched app says, the same for every app.
const unmatchedWhy = "it can be connected, and none of its tools has these words: search it again in other words, or read its guide"

// unmatchedWithin bounds the provider's answers on the apps a search named and found nothing of, all of them together.
const unmatchedWithin = 3 * time.Second

// unmatchedApps are the apps of apps that provider has, that can be connected through it as they stand (appState), and
// that have none of tools: each one once, in the order asked, by the provider's own slug. Never one it doesn't have or
// can't say it has within unmatchedWithin, one that needs an operator's setup first, the closed ones (left to closed), or
// its Stripe, which planque's own entry stands for. Said only of a search that saw every tool (searchTools): one page,
// none skipped, none past the bound.
func (s *Server) unmatchedApps(ctx context.Context, tenant, providerID string, provider connector.Provider, apps []string,
	tools []foundTool) (out []unmatchedApp) {
	ctx, cancel := context.WithTimeout(ctx, unmatchedWithin)
	defer cancel()
	seen := map[string]bool{}
	for _, t := range tools {
		seen[provedKey(t.App)] = true
	}
	for _, a := range apps {
		k := provedKey(a)
		if seen[k] || k == stripeToolkit || moneyAccountNamed(a) != "" || !s.managedAllowed(tenant, a) {
			continue
		}
		seen[k] = true
		app, err := provider.App(ctx, a)
		if err != nil || app.Slug == "" || provedKey(app.Slug) != k || appState(app) != "available" {
			continue
		}
		out = append(out, unmatchedApp{App: app.Slug, Entry: "connector:" + providerID + ":" + app.Slug, Why: unmatchedWhy})
	}
	return out
}

// withClosed is answer with the apps a search named that can't be connected, when there are any.
func withClosed(answer map[string]any, closed []closedApp) map[string]any {
	if len(closed) > 0 {
		answer["closed"] = closed
	}
	return answer
}

// ownSignIns are planque's own entries for a vendor's MCP server, signed in
// to directly (stripe_refunds.go). They list no tools before the
// sign-in, so the search finds them by the vendor's name.
var ownSignIns = []struct{ entry, vendor, server string }{{StripeEntry, stripeVendor, stripeServer}}

// vendorWord is a search word as a vendor's name: punctuation trimmed from
// both ends, and a possessive "'s" (straight or curly) dropped.
func vendorWord(w string) string {
	w = strings.TrimFunc(w, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, s := range []string{"'s", "\u2019s"} {
		w = strings.TrimSuffix(w, s)
	}
	return w
}

// ownSignInsFound is a row for each own sign-in entry a word of q, or an app
// in apps, names: first in the answer, ahead of the same vendor's key
// entries, since its own sign-in is the way to connect it and the guide's
// key route is only for an owner who already holds a key.
func (s *Server) ownSignInsFound(tenant, q string, apps []string, states map[string]catalogEntryView) []foundTool {
	var found []foundTool
	for _, o := range ownSignIns {
		// A proof test account connects a money app only by a test key, or not
		// at all: its own sign-in would be refused there (testTenantSignIn), so
		// it isn't offered.
		if s.testTenantSignIn(tenant, "", o.server) != nil {
			continue
		}
		name := strings.ToLower(o.vendor)
		named := slices.Contains(apps, name)
		for _, w := range strings.Fields(strings.ToLower(q)) {
			// The whole word is the vendor's name ("Stripe", "Stripe's", "stripe?"), never
			// a piece of it: "strip" doesn't name it.
			if vendorWord(w) == name {
				named = true
			}
		}
		if !named {
			continue
		}
		state := "available"
		if st, ok := states[o.entry]; ok {
			state = st.State
		}
		found = append(found, foundTool{Entry: o.entry, App: name, AppTitle: o.vendor, AppState: state,
			Name:        o.vendor + "'s own sign-in",
			Description: "Connect it by its entry, with no tools: request {entry: \"" + o.entry + "\"}. Its tools are listed once the owner signs in.",
			SignIn:      true})
	}
	return found
}

// What one search answers at most, whatever the provider and the reviewed
// entries return: the answer goes into Coach's prompt, and it must stay the
// same size when the catalog goes from 14 apps to hundreds. A word that
// names many apps gets its first tools of each, the rest said as "more"; a
// longer search narrows with apps.
const (
	maxFoundTools       = 60
	maxFoundPerApp      = 10
	maxFoundDescription = 240
)

// capFound is tools cut to the bounds above, in order, and how many it left
// out. A description is cut at a word's end, on a letter boundary.
func capFound(tools []foundTool) ([]foundTool, int) {
	kept := make([]foundTool, 0, min(len(tools), maxFoundTools))
	perApp := map[string]int{}
	for _, t := range tools {
		if len(kept) == maxFoundTools || perApp[t.Entry] == maxFoundPerApp {
			continue
		}
		perApp[t.Entry]++
		if r := []rune(t.Description); len(r) > maxFoundDescription {
			t.Description = strings.TrimSpace(string(r[:maxFoundDescription])) + "…"
		}
		kept = append(kept, t)
	}
	return kept, len(tools) - len(kept)
}

// appState is a catalog entry's state for an app as the provider lists it:
// what the owner can do with it before any grant exists.
func appState(app connector.App) string {
	if app.Setup == connector.SetupNeedsSetup {
		return "needs_setup"
	}
	return "available"
}

// searchTools finds tools across the catalog by words, for Coach to propose
// apps before connecting: GET /v1/accounts/{tenant}/catalog/tools
// ?q=…&apps=slug,slug&cursor=…. Coach's only way to find an app is this
// search, so the reviewed entries are in it, on the first page: first when a
// word of the search names their app (as "pipedrive" does), after the provider's
// apps when it names only one of their tools ("invoices"), since a reviewed
// entry is one app among those the person may use, not a default.
// Platform meta tools never come back.
func (s *Server) searchTools(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	if _, err := s.agentKey(r, tenant); err != nil {
		s.fail(w, r, err)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 200 {
		writeErr(w, http.StatusBadRequest, "q is the words to search tools by, at most 200 characters")
		return
	}
	providerID := r.URL.Query().Get("provider")
	if providerID == "" {
		providerID = s.defaultProvider()
	}
	provider := s.connectorFor(providerID, tenant)
	if provider == nil {
		writeErr(w, http.StatusBadRequest, "no such catalog provider")
		return
	}
	var apps []string
	for _, a := range strings.Split(r.URL.Query().Get("apps"), ",") {
		if a = strings.TrimSpace(a); a != "" {
			apps = append(apps, a)
		}
	}
	closed := closedApps(q, apps)
	tools, byTool := []foundTool{}, []foundTool{}
	if r.URL.Query().Get("cursor") == "" {
		states, err := s.entryStates(r.Context(), tenant)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		// A vendor's own sign-in first, by its name or as an app asked for.
		tools = append(tools, s.ownSignInsFound(tenant, q, apps, states)...)
		if len(apps) == 0 {
			var byApp []foundTool
			byApp, byTool = s.reviewedTools(tenant, q, states)
			tools = append(tools, byApp...)
		}
	}
	found, err := provider.Search(r.Context(), q, apps, r.URL.Query().Get("cursor"))
	if err != nil {
		if err == connector.ErrDefinition {
			writeErr(w, http.StatusBadRequest, "apps names at most 20 apps, as the catalog names them")
			return
		}
		// The reviewed entries found are said, with the provider's part missing.
		if tools = append(tools, byTool...); len(tools) > 0 || len(closed) > 0 {
			tools, more := capFound(tools)
			writeJSON(w, http.StatusOK, withClosed(map[string]any{"tools": tools, "provider": providerID, "partial": true, "more": more}, closed))
			return
		}
		writeErr(w, http.StatusServiceUnavailable, "the connection catalog is unavailable")
		return
	}
	// Read-only only where KIFF classes it a read (markReads); no managed tool offered without its answer.
	classes, answered := s.markReads(r.Context(), tenant, found.Tools)
	if !answered {
		s.fail(w, r, errNoKIFFClasses)
		return
	}
	notHere := map[string]bool{}
	for i, t := range found.Tools {
		app, ok := found.Apps[t.Toolkit]
		if ok && provedKey(t.Toolkit) != stripeToolkit && !s.managedAllowed(tenant, t.Toolkit) {
			notHere[t.Toolkit] = true
		}
		// The managed connector's Stripe isn't offered: planque's direct entry
		// is. Nor is an app this account can't connect
		// through it (managedAllowed: not on the published list, or reached
		// by the account's own client), so Coach never proposes an app the
		// connection would then refuse.
		if !ok || provedKey(t.Toolkit) == stripeToolkit || !s.managedAllowed(tenant, t.Toolkit) {
			continue
		}
		entry := "connector:" + providerID + ":" + t.Toolkit
		tools = append(tools, foundTool{Entry: entry, App: t.Toolkit, AppTitle: label(app.Name), AppState: appState(app),
			Slug: t.Slug, Name: label(t.Name), Description: t.Description, ReadOnly: t.ReadOnly, ToolKind: toolKindOf(classes[i])})
	}
	// A reviewed entry found by a tool's words alone comes after the provider's apps.
	tools = append(tools, byTool...)
	answer := map[string]any{"provider": providerID, "next_cursor": found.Next, "skipped": found.Skipped}
	var unmatched []unmatchedApp
	// An app asked for that matched nothing, and can be connected, is said to be there, where the search saw every tool:
	// one page, no tool it couldn't read, none past what it answers. Elsewhere nothing is said of it, never "none".
	if r.URL.Query().Get("cursor") == "" && found.Next == "" && found.Skipped == 0 && found.More == 0 {
		if unmatched = s.unmatchedApps(r.Context(), tenant, providerID, provider, apps, tools); len(unmatched) > 0 {
			answer["unmatched"] = unmatched
		}
	}
	tools, more := capFound(tools)
	answer["tools"], answer["more"] = tools, more+found.More
	// What Coach is told of each app it found, of each it asked for by name (found, there with no tool that matched,
	// closed, or none of these, which it's told nothing of), and how many apps it isn't told of since this account can't
	// connect them, so a "can't be connected" said to a person can be read again later. No account, and none of the
	// search's own words.
	states := map[string]string{}
	for _, t := range tools {
		if t.App != "" {
			states[t.App] = t.AppState
		}
	}
	there, shut := []string{}, []string{}
	for _, u := range unmatched {
		there = append(there, u.App)
	}
	for _, c := range closed {
		shut = append(shut, c.App)
	}
	s.log().InfoContext(r.Context(), "a search of the catalog", slog.Any("apps", states), slog.Any("asked", apps),
		slog.Any("unmatched", there), slog.Any("closed", shut), slog.Int("not_connectable_here", len(notHere)))
	writeJSON(w, http.StatusOK, withClosed(answer, closed))
}

// namesApp reports whether q says the entry's app by its name: its vendor's
// ("Google Sheets", every word of it), or the one its id carries
// ("lexoffice"). Whole words only, and never the title's, which says what the
// entry does ("bexio: read invoices…"): by that, "read email" named every
// reviewed entry, and they filled the answer before any mail app (23 Dec).
func namesApp(q, id, vendor string) bool {
	said := map[string]bool{}
	for _, w := range strings.Fields(strings.ToLower(q)) {
		said[vendorWord(w)] = true
	}
	all := func(name string) bool {
		words := strings.Fields(strings.ToLower(name))
		for _, w := range words {
			if !said[vendorWord(w)] {
				return false
			}
		}
		return len(words) > 0
	}
	name, _, _ := strings.Cut(id, "@")
	return all(vendor) || all(strings.TrimSuffix(name, "-key"))
}

// reviewedTools is each tool of the reviewed entries q finds: byApp, every
// tool of an entry whose app q names (namesApp); byTool, the tools of the
// others whose name or title a word names. Words shorter than three letters
// name no tool. Entries in id order, tools in the entry's.
func (s *Server) reviewedTools(tenant, q string, states map[string]catalogEntryView) (byApp, byTool []foundTool) {
	var words []string
	for _, w := range strings.Fields(strings.ToLower(q)) {
		if len([]rune(w)) >= 3 {
			words = append(words, w)
		}
	}
	names := func(text string) bool {
		text = strings.ToLower(text)
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	entries := newestRevisions(s.catalogEntries())
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		e := entries[id]
		if !s.entryOffered(tenant, e) {
			continue
		}
		app := namesApp(q, id, e.Vendor)
		state := "available"
		if st, ok := states[id]; ok {
			state = st.State
		}
		for _, t := range e.Tools {
			if !app && !names(t.Tool+" "+t.Name+" "+t.Title) {
				continue
			}
			found := foundTool{Entry: id, App: e.Vendor, AppTitle: e.Title, AppState: state,
				Slug: t.Tool, Name: cmp.Or(t.Title, t.Tool), ReadOnly: t.ReadOnly}
			if app {
				byApp = append(byApp, found)
			} else {
				byTool = append(byTool, found)
			}
		}
	}
	return byApp, byTool
}

// An app's event, for a listing (kiff/planque#87): what Coach reads to pick
// one as it picks an action. The config is the filters' schema the owner's
// approval names exactly.
type eventView struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version"`
	Config      any    `json:"config"`
	// Door: the event is one planque serves as a door (Slack messages),
	// approved by its channels; any other wakes a taf as an app event.
	Door bool `json:"door"`
}

func eventViews(page connector.Page[connector.TriggerType]) []eventView {
	views := []eventView{}
	for _, t := range page.Items {
		views = append(views, eventView{Slug: t.Slug, Name: label(t.Name), Description: t.Description, Version: t.Version, Config: t.Config, Door: supportedTrigger(t)})
	}
	return views
}

// catalogEvents lists an app's events before any connection exists:
// GET /v1/accounts/{tenant}/catalog/{entry}/events?cursor=….
func (s *Server) catalogEvents(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	if _, err := s.agentKey(r, tenant); err != nil {
		s.fail(w, r, err)
		return
	}
	providerID, toolkit, ok := connectorEntry(r.PathValue("entry"))
	if !ok {
		writeErr(w, http.StatusNotFound, "only a connection provider's app has events to list")
		return
	}
	provider := s.connectorFor(providerID, tenant)
	if provider == nil {
		writeErr(w, http.StatusNotFound, "no such catalog provider")
		return
	}
	events, ok := provider.(connector.EventProvider)
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "this provider does not support managed events")
		return
	}
	s.writeEvents(w, r, events, toolkit)
}

// grantEvents lists the events of a connection's app, for the agent that
// asked for it: GET /v1/accounts/{tenant}/grants/{id}/events?cursor=….
func (s *Server) grantEvents(w http.ResponseWriter, r *http.Request) {
	g, ok := s.agentsGrant(w, r)
	if !ok {
		return
	}
	if g.Request.Connector == nil {
		writeErr(w, http.StatusBadRequest, "this connection has no app events")
		return
	}
	p, err := s.eventProvider(g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeEvents(w, r, p, g.Request.Connector.Toolkit)
}

func (s *Server) writeEvents(w http.ResponseWriter, r *http.Request, p connector.EventProvider, toolkit string) {
	// The platform's own toolkit has no app behind it: never an app's events.
	if strings.EqualFold(toolkit, "composio") {
		writeErr(w, http.StatusBadRequest, "that isn't an app the catalog names")
		return
	}
	page, err := p.TriggerTypes(r.Context(), toolkit, r.URL.Query().Get("cursor"))
	if err != nil {
		if err == connector.ErrDefinition {
			writeErr(w, http.StatusBadRequest, "that isn't an app the catalog names")
			return
		}
		writeErr(w, http.StatusServiceUnavailable, "the connection catalog is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": eventViews(page), "next_cursor": page.Next, "skipped": page.Skipped})
}

// defaultProvider is the catalog provider a read names when it names none:
// the first by id, as the catalog read picks it.
func (s *Server) defaultProvider() string {
	if ids := s.openProviderIDs(); len(ids) > 0 {
		return ids[0]
	}
	return ""
}
