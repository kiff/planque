package planque

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// searchDown is a provider whose tool search is down.
type searchDown struct{ fakeCatalogProvider }

func (searchDown) Search(context.Context, string, []string, string) (connector.Search, error) {
	return connector.Search{}, errors.New("down")
}

// Coach finds apps only by the tool search, so a reviewed entry is found
// there too, on the first page: first when a word names its app, after the
// provider's apps when a word names only one of its tools. Pipedrive (the
// shipped catalog) comes first for its name, after the rest for "deals".
func TestTheToolSearchFindsReviewedEntries(t *testing.T) {
	conf, err := os.ReadFile("../../deploy/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	e := newInProcessEnv(t)
	e.enrol()
	if e.s.CatalogEntries, err = DecodeCatalog(conf, shippedApps(t)); err != nil {
		t.Fatal(err)
	}
	// This is about one app's entries: another vendor's tools that share a word
	// ("deals") would move its counts, whatever else the catalog holds.
	for id := range e.s.CatalogEntries {
		if !strings.HasPrefix(id, "pipedrive-key@") {
			delete(e.s.CatalogEntries, id)
		}
	}
	// A newer revision of it stands beside the first.
	newer := e.s.CatalogEntries["pipedrive-key@1"]
	newer.ID = "pipedrive-key@2"
	e.s.CatalogEntries[newer.ID] = newer
	e.s.Connectors = map[string]connector.Provider{"fake": fakeCatalogProvider{}}
	search := func(query string) (int, []map[string]any, map[string]any) {
		t.Helper()
		st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?"+query, nil, nil, "k_setup")
		var tools []map[string]any
		if list, ok := out["tools"].([]any); ok {
			for _, x := range list {
				tools = append(tools, x.(map[string]any))
			}
		}
		return st, tools, out
	}
	reviewed := func(tools []map[string]any) (n int) {
		for _, x := range tools {
			if e, _ := x["entry"].(string); strings.HasPrefix(e, "pipedrive-key@") {
				n++
			}
		}
		return n
	}

	st, tools, out := search("q=Pipedrive")
	// The newest revision only (newestRevisions), first: @1 isn't offered
	// beside it.
	if st != 200 || reviewed(tools) != 8 || reviewed(tools[:8]) != 8 {
		t.Fatalf("by the app's name: %d %v", st, out)
	}
	// A reviewed entry's tool says no class before the sign-in: planque holds only its name until its vendor lists it,
	// and a class read from a name could differ from KIFF's after. It's never guessed.
	for _, x := range tools[:8] {
		if x["class"] != nil || x["floor"] != nil || x["unknown"] != nil || x["by_itself"] != nil {
			t.Errorf("a reviewed entry's tool says a class before the sign-in: %v", x)
		}
	}
	for _, x := range tools[:8] {
		adds := x["slug"] == "addPerson" || x["slug"] == "addActivity"
		if x["entry"] != "pipedrive-key@2" || !strings.HasPrefix(x["app_title"].(string), "Pipedrive") || x["app_state"] != "available" || x["read_only"] != !adds || x["slug"] == "" || x["name"] == "" {
			t.Fatalf("a reviewed tool as found: %v", x)
		}
	}
	// By a tool's words alone: only the tools they name, and after the
	// provider's apps. A word as generic as "deals" doesn't put a reviewed
	// entry ahead of the app the person may use.
	if st, tools, out := search("q=deals"); st != 200 || reviewed(tools) != 1 || reviewed(tools[len(tools)-1:]) != 1 {
		t.Fatalf("by the tools' words: %d %v", st, out)
	}
	// The app's name and a tool's words: the app's name puts it first.
	if st, tools, out := search("q=pipedrive%20deals"); st != 200 || reviewed(tools) != 8 || reviewed(tools[:1]) != 1 {
		t.Fatalf("by the app's name and the tools' words: %d %v", st, out)
	}
	// Words that name nothing reviewed, short words, a next page, or apps
	// named: the provider's alone.
	for _, query := range []string{"q=refund", "q=to%20a", "q=Pipedrive&cursor=c2", "q=Pipedrive&apps=desk_demo"} {
		if st, tools, out := search(query); st != 200 || reviewed(tools) != 0 {
			t.Fatalf("%s: %d %v", query, st, out)
		}
	}

	// The provider's search down: the reviewed entries found are said, as partial.
	e.s.Connectors = map[string]connector.Provider{"fake": searchDown{}}
	if st, tools, out := search("q=Pipedrive"); st != 200 || reviewed(tools) != 8 || out["partial"] != true {
		t.Fatalf("provider down, reviewed found: %d %v", st, out)
	}
	if st, _, out := search("q=refund"); st != 503 {
		t.Fatalf("provider down, nothing reviewed: %d %v", st, out)
	}
}

// A managed app is never said to be unproved, whatever proof is or isn't
// recorded for it: keeping the provider's connections working is the
// provider's job, so Coach asks a new taf's rules for it as for any app.
func TestTheToolSearchNeverSaysAManagedAppIsUnproved(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.Connectors = map[string]connector.Provider{"fake": fakeCatalogProvider{}}
	desk := func() map[string]any {
		t.Helper()
		st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?q=list", nil, nil, "k_setup")
		if st != 200 {
			t.Fatalf("search: %d %v", st, out)
		}
		for _, x := range out["tools"].([]any) {
			if m := x.(map[string]any); m["app"] == "desk_demo" {
				return m
			}
		}
		t.Fatalf("desk_demo not found: %v", out)
		return nil
	}
	for _, proved := range []map[string]Proof{
		{},
		{"deskdemo": {At: "2026-11-20", How: "oauth", Route: "own"}},
		{"deskdemo": {At: "2026-11-20", How: "key"}},
	} {
		e.s.Proved = proved
		if got := desk(); got["unproved"] != nil {
			t.Fatalf("proofs %v: %v", proved, got)
		}
	}
}

// planque's own sign-in entries (stripe) have no tools until the owner
// signs in, so the search finds them by the vendor's name, first, as the app
// itself, ahead of the same vendor's key entries: found after them, Coach
// asked the owner for a key.
func TestTheToolSearchFindsAVendorsOwnSignInFirst(t *testing.T) {
	conf, err := os.ReadFile("../../deploy/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	e := newInProcessEnv(t)
	e.enrol()
	if e.s.CatalogEntries, err = DecodeCatalog(conf, shippedApps(t)); err != nil {
		t.Fatal(err)
	}
	byKey := e.s.CatalogEntries["pipedrive-key@1"]
	byKey.ID, byKey.Vendor, byKey.Title = "stripe-key@1", "Stripe", "Stripe by key"
	e.s.CatalogEntries[byKey.ID] = byKey
	e.s.Connectors = map[string]connector.Provider{"fake": fakeCatalogProvider{}}
	search := func(query string) []map[string]any {
		t.Helper()
		st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?"+query, nil, nil, "k_setup")
		if st != 200 {
			t.Fatalf("%s: %d %v", query, st, out)
		}
		var tools []map[string]any
		for _, x := range out["tools"].([]any) {
			tools = append(tools, x.(map[string]any))
		}
		return tools
	}
	own := func(tools []map[string]any, entry string) (at int) {
		for i, x := range tools {
			if x["entry"] == entry {
				if x["sign_in"] != true || x["slug"] != "" || x["app_state"] != "available" || !strings.Contains(x["description"].(string), `request {entry: "`+entry+`"}`) {
					t.Fatalf("an own sign-in as found: %v", x)
				}
				return i
			}
		}
		return -1
	}
	// Its own sign-in, first, ahead of its key entries.
	tools := search("q=Stripe%20account%20balance")
	if own(tools, StripeEntry) != 0 || tools[0]["app_title"] != "Stripe" {
		t.Fatalf("by Stripe's name: %v", tools)
	}
	keys := 0
	for _, x := range tools[1:] {
		if strings.HasPrefix(x["entry"].(string), "stripe-key@") {
			keys++
		}
	}
	if keys == 0 {
		t.Fatalf("the key entries are still found, after it: %v", tools)
	}
	// The name with punctuation or a possessive is still the name.
	for _, query := range []string{"q=Stripe%27s%20balance", "q=stripe%3F", "q=%22Stripe%22%20invoices", "q=Stripe%E2%80%99s%20payments"} {
		if tools := search(query); own(tools, StripeEntry) != 0 {
			t.Fatalf("%s: %v", query, tools)
		}
	}
	// Asked as an app, with other words: found too, alone of the reviewed.
	if tools := search("q=balance&apps=stripe"); own(tools, StripeEntry) != 0 {
		t.Fatalf("with apps [stripe]: %v", tools)
	}
	// A proof test account connects Stripe only by a test key: its own sign-in isn't offered there.
	e.s.ProofTestTenants = map[string]bool{tenant: true}
	if tools := search("q=stripe"); own(tools, StripeEntry) != -1 {
		t.Fatalf("a proof test account: %v", tools)
	}
	e.s.ProofTestTenants = nil
	// Words that don't name it, a word too short to name anything, or a next page: none.
	// A word only part of a vendor's name names it not: "strip".
	for _, query := range []string{"q=invoices", "q=st", "q=Stripe&cursor=c2", "q=Combien%20de%20factures%20ont%20%C3%A9t%C3%A9%20pay%C3%A9es%20%3F",
		"q=strip%20the%20rows", "q=str%20tri%20rip", "q=strip"} {
		if tools := search(query); own(tools, StripeEntry) != -1 {
			t.Fatalf("%s: %v", query, tools)
		}
	}
}

// mailSearch is a provider whose search answers one mail app, whatever is asked.
type mailSearch struct{ fakeCatalogProvider }

func (mailSearch) Search(context.Context, string, []string, string) (connector.Search, error) {
	return connector.Search{
		Tools: []connector.Tool{{Slug: "MAIL_DEMO_FETCH_EMAILS", Name: "Fetch emails", Description: "Fetches emails from the mailbox.", Toolkit: "mail_demo", ReadOnly: true}},
		Apps:  map[string]connector.App{"mail_demo": {Slug: "mail_demo", Name: "Mail demo"}},
	}, nil
}

// A job's own words name no app: "read email" isn't asking for the entries whose title says what they read ("bexio: read
// invoices…"). With the whole shipped catalog, they came first, and filled the answer before any mail app (23 Dec: a
// parent who asked for their email was shown an accounting app's guide). An app is named by its name alone.
func TestAJobsWordsNeverPutAReviewedEntryBeforeTheAppsThatDoIt(t *testing.T) {
	conf, err := os.ReadFile("../../deploy/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	e := newInProcessEnv(t)
	e.enrol()
	if e.s.CatalogEntries, err = DecodeCatalog(conf, shippedApps(t)); err != nil {
		t.Fatal(err)
	}
	e.s.Connectors = map[string]connector.Provider{"fake": mailSearch{}}
	search := func(q string) (entries []string) {
		t.Helper()
		st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?q="+url.QueryEscape(q), nil, nil, "k_setup")
		list, _ := out["tools"].([]any)
		if st != 200 || len(list) == 0 {
			t.Fatalf("%s: %d %v", q, st, out)
		}
		for _, x := range list {
			entries = append(entries, x.(map[string]any)["entry"].(string))
		}
		return entries
	}
	for _, q := range []string{"read email", "read my mail", "send an invoice", "list orders", "add a row", "find a person", "a note for the team"} {
		if got := search(q); got[0] != "connector:fake:mail_demo" {
			t.Errorf("%q: %d found, first %s, the app that does it at %d", q, len(got), got[0], slices.Index(got, "connector:fake:mail_demo"))
		}
	}
	// Its name still puts an entry first, said alone or among a job's words, with punctuation or a possessive.
	for q, want := range map[string]string{"bexio": "bexio-key@1", "read my bexio invoices": "bexio-key@1", "Zendesk's tickets": "zendesk-key@1", "add a row in Google Sheets.": "googlesheets@1",
		"lexoffice invoices": "lexoffice-key@1", "Lexware Office": "lexoffice-key@1", "slack": "slack-key@1"} {
		if got := search(q); got[0] != want {
			t.Errorf("%q: first %s, not %s", q, got[0], want)
		}
	}
	// The same in any language: what an entry does names nothing, and its name does.
	for q, want := range map[string]string{"leer mis correos": "connector:fake:mail_demo", "enviar una factura": "connector:fake:mail_demo", "lees mijn e-mail": "connector:fake:mail_demo",
		"stuur een factuur": "connector:fake:mail_demo", "leer mis facturas de bexio": "bexio-key@1", "mijn facturen uit Moneybird": "moneybird-key@1"} {
		if got := search(q); got[0] != want {
			t.Errorf("%q: first %s, not %s", q, got[0], want)
		}
	}
	// A name that's also a word ("slack") brings its app first, and it alone: the app that does the job comes right after it.
	got := search("find some slack in my week")
	for i, e := range got[:slices.Index(got, "connector:fake:mail_demo")] {
		if e != "slack-key@1" {
			t.Errorf("a name in another sense: %s at %d, before the app that does the job", e, i)
		}
	}
	// One word of a longer name isn't the name: Google's calendar isn't its sheets.
	if got := search("google calendar"); got[0] != "connector:fake:mail_demo" {
		t.Errorf("google calendar: first %s", got[0])
	}
}

// noToolsProvider is a catalog whose search finds nothing, in any app.
type noToolsProvider struct{ fakeCatalogProvider }

func (noToolsProvider) Search(_ context.Context, q string, apps []string, cursor string) (connector.Search, error) {
	// A tool it couldn't read, or more that matched than it answers: it didn't see them all.
	switch {
	case strings.Contains(q, "unread"):
		return connector.Search{Skipped: 1}, nil
	case strings.Contains(q, "plenty"):
		return connector.Search{More: 12}, nil
	}
	// Notion asked beside Gmail matches on the first of two pages; nothing matches anywhere else.
	if cursor == "" && slices.Contains(apps, "gmail") {
		return connector.Search{Tools: []connector.Tool{{Slug: "NOTION_SEARCH", Toolkit: "notion", Name: "Search"}},
			Apps: map[string]connector.App{"notion": {Slug: "notion", Name: "Notion", Setup: connector.SetupReady}}, Next: "c2"}, nil
	}
	return connector.Search{}, nil
}

// App is an app this catalog has, and none other.
func (noToolsProvider) App(_ context.Context, id string) (connector.App, error) {
	for _, a := range []string{"notion", "pipedrive", "asana", "gmail", stripeToolkit} {
		if id == a {
			return connector.App{Slug: a, Name: a, Setup: connector.SetupReady}, nil
		}
	}
	if id == "zoho_desk" {
		return connector.App{Slug: id, Name: id, Setup: connector.SetupNeedsSetup}, nil
	}
	return connector.App{}, connector.ErrNotSetUp
}

// A search in one app whose words fit none of its tools says that app is there to connect, for any app, and an empty list
// never reads as no such app. An app that can't be connected isn't said to be, and one found isn't said twice.
//
// Fails when a search in one app that matched nothing answers an empty list alone.
func TestASearchInAnAppThatMatchesNothingSaysTheAppIsThere(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.Connectors = map[string]connector.Provider{"fake": noToolsProvider{}}
	e.s.ManagedApps, e.s.ManagedTestTenants = map[string]bool{provedKey("notion"): true, provedKey("pipedrive"): true,
		provedKey("gmail"): true, provedKey("notoin"): true, provedKey("zoho_desk"): true}, map[string]bool{}
	search := func(query string) map[string]any {
		t.Helper()
		st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?"+query, nil, nil, "k_setup")
		if st != 200 {
			t.Fatalf("%s: %d %v", query, st, out)
		}
		return out
	}
	// Two apps with nothing in common, each asked alone with words that fit none of its tools.
	for _, app := range []string{"notion", "pipedrive"} {
		out := search("q=share%20the%20weekly%20plan&apps=" + app)
		u, _ := out["unmatched"].([]any)
		if len(u) != 1 {
			t.Fatalf("%s: %v", app, out)
		}
		m := u[0].(map[string]any)
		if m["app"] != app || m["entry"] != "connector:fake:"+app || m["why"] != unmatchedWhy || len(out["tools"].([]any)) != 0 {
			t.Fatalf("%s: %v", app, m)
		}
	}
	// An app that can't be connected here, one the catalog doesn't have, the managed Stripe (whatever an account may try),
	// a search of several pages (which may have found the app on another) and a search naming no app: nothing said.
	e.s.ManagedExcept = map[string]bool{}
	e.s.ManagedApps = nil
	// Nor of one that needs an operator's setup first, nor where the search didn't see every tool: one it couldn't read, or
	// more that matched than it answers.
	for _, q := range []string{"q=share&apps=asana", "q=share&apps=notoin", "q=share&apps=stripe", "q=share&apps=gmail,notion",
		"q=share&apps=gmail,notion&cursor=c2", "q=share", "q=share&apps=zoho_desk", "q=share%20unread&apps=notion",
		"q=share%20plenty&apps=notion"} {
		if q == "q=share&apps=asana" {
			e.s.ManagedExcept = map[string]bool{provedKey("asana"): true}
		} else {
			e.s.ManagedExcept = map[string]bool{}
		}
		if out := search(q); out["unmatched"] != nil {
			t.Fatalf("%s: %v", q, out)
		}
	}
	// A proof test account is offered no own sign-in to Stripe: the managed Stripe is still never said in its place.
	e.s.ProofTestTenants = map[string]bool{tenant: true}
	if out := search("q=share&apps=stripe"); out["unmatched"] != nil {
		t.Fatalf("a test account's search for Stripe: %v", out)
	}
}

// oneToSetUp finds, beside fakeCatalogProvider's apps, one that only an operator's own developer app could sign in to,
// and one that nobody connects through the provider.
type oneToSetUp struct{ fakeCatalogProvider }

func (p oneToSetUp) Search(ctx context.Context, q string, apps []string, cursor string) (connector.Search, error) {
	found, err := p.fakeCatalogProvider.Search(ctx, q, apps, cursor)
	found.Tools = append(found.Tools, connector.Tool{Slug: "OWN_LIST", Toolkit: "own_app", Name: "List"})
	found.Apps["own_app"] = connector.App{Slug: "own_app", Name: "Own app", Setup: connector.SetupNeedsSetup}
	// And one this account can't connect through the provider: somebody's own money, which nothing opens.
	found.Tools = append(found.Tools, connector.Tool{Slug: "PLAID_LIST", Toolkit: "plaid", Name: "List"})
	found.Apps["plaid"] = connector.App{Slug: "plaid", Name: "Plaid", Setup: connector.SetupOnDemand}
	return found, err
}

// App answers the provider's record of an app it can connect, as the search asks of one that matched no tool.
func (oneToSetUp) App(_ context.Context, slug string) (connector.App, error) {
	return connector.App{Slug: slug, Name: slug, Setup: connector.SetupOnDemand, Managed: true}, nil
}

// A search of the catalog says, in planque's log, what Coach was told of each app it found, so a person told an app
// "can't be connected" can be answered later by what planque said; the line names no account and none of the words.
func TestASearchOfTheCatalogSaysEachAppsStateInTheLog(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.Connectors = map[string]connector.Provider{"fake": oneToSetUp{}}
	var l logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&l, nil))
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?q=secretword", nil, nil, "k_setup"); st != 200 {
		t.Fatalf("search: %d %v", st, out)
	}
	var line string
	for _, b := range strings.Split(l.String(), "\n") {
		if strings.Contains(b, `"msg":"a search of the catalog"`) {
			line = b
		}
	}
	var m struct {
		Apps    map[string]string `json:"apps"`
		NotHere *int              `json:"not_connectable_here"`
	}
	if line == "" || json.Unmarshal([]byte(line), &m) != nil {
		t.Fatalf("no line for the search: %s", l.String())
	}
	if m.Apps["desk_demo"] != "available" || m.Apps["own_app"] != "needs_setup" || m.Apps["plaid"] != "" || m.NotHere == nil || *m.NotHere != 1 {
		t.Fatalf("the search's line: %s", line)
	}
	if strings.Contains(line, tenant) || strings.Contains(line, "secretword") {
		t.Fatalf("the search's line names the account or the search's words: %s", line)
	}

	// Asked by name: one found, one there with no tool that matched, and somebody's own money, which is closed.
	l.Reset()
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?q=secretword&apps=desk_demo,quiet_app,plaid", nil, nil, "k_setup"); st != 200 {
		t.Fatalf("search by name: %d %v", st, out)
	}
	var named struct {
		Asked     []string `json:"asked"`
		Unmatched []string `json:"unmatched"`
		Closed    []string `json:"closed"`
	}
	for _, b := range strings.Split(l.String(), "\n") {
		if strings.Contains(b, `"msg":"a search of the catalog"`) {
			_ = json.Unmarshal([]byte(b), &named)
		}
	}
	if !slices.Equal(named.Asked, []string{"desk_demo", "quiet_app", "plaid"}) || !slices.Equal(named.Unmatched, []string{"quiet_app"}) || len(named.Closed) != 1 {
		t.Fatalf("the line of a search by name: %s", l.String())
	}
}
