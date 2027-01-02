package planque

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/appconfig"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/profile"
)

// Every kind of connection, as it stands when it's asked for with its tools: whether they're in KIFF before the yes, so a
// taf's Card can be written over them, whether the job's one yes can name it, and what a call that comes too early waits
// for. A kind whose tools aren't there says why, so none is left out by nobody's choice.
func TestEveryKindOfConnectionSaysWhenItsToolsAreInKIFF(t *testing.T) {
	const ownYes = "how far their Chrome goes is said with its own approval, and that Chrome checks the signature over its sites itself"
	const signInFirst = "what its tools are is the vendor's to say, once somebody signed in"
	hosted := &BrowserRequest{Sites: []string{"shop.example"}}
	seen := map[string]bool{}
	for name, c := range map[string]struct {
		kind     string // connectionKind
		g        Grant
		declared bool
		why      string // why its tools aren't in KIFF
		named    bool   // the job's one yes can name it
		waits    string // what its declared tools wait for
	}{
		"a key, with the API's description":         {KindKey, Grant{Request: Request{Kind: KindAPIKey, API: &APIRequest{Base: "https://api.vendor.example"}}}, true, "", false, "the key"},
		"a key that's kept":                         {KindKey, Grant{SignedIn: true, TokenOf: "grt_first", Request: Request{Kind: KindAPIKey, API: &APIRequest{Base: "https://api.vendor.example"}}}, true, "", true, "the owner's approval"},
		"a key for a vendor's own server":           {KindVendorSignIn, Grant{Request: Request{Kind: KindAPIKey}}, false, "its server lists its tools to a key alone", false, ""},
		"a vendor's sign-in":                        {KindVendorSignIn, Grant{}, false, signInFirst, false, ""},
		"a vendor's sign-in, done":                  {KindVendorSignIn, Grant{SignedIn: true}, true, "", true, "the owner's approval"},
		"a sign-in with an app of our own":          {KindVendorSignIn, Grant{Request: Request{Kind: appconfig.MCP}}, false, signInFirst, false, ""},
		"a sign-in with an app of our own, its API": {KindKey, Grant{Request: Request{Kind: appconfig.REST, API: &APIRequest{Base: "https://api.vendor.example"}}}, false, signInFirst, false, ""},
		"a managed app":                             {KindProvider, Grant{Request: Request{Connector: &ConnectorRequest{Title: "Desk"}}}, false, signInFirst, false, ""},
		"a managed app, signed in":                  {KindProvider, Grant{SignedIn: true, Request: Request{Connector: &ConnectorRequest{Title: "Desk"}}}, true, "", true, "the owner's approval"},
		"planque's own browser":                     {KindBrowser, Grant{Request: Request{Kind: KindBrowser, Browser: hosted}}, true, "", true, "the owner's approval"},
		"the owner's own Chrome": {KindBrowser, Grant{Request: Request{Kind: KindBrowser, Browser: &BrowserRequest{Driver: DriverExtension, Sites: hosted.Sites}}},
			false, ownYes, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			g := c.g
			g.ID, g.Status, g.Digest, g.Request.Tools = "grt_1", StatusPending, "sha256", []ToolRequest{{Tool: "look", Name: "look"}}
			g.Request.Server, g.VendorName = "https://mcp.vendor.example/mcp", "shop.example"
			if got := connectionKind(&g); got != c.kind {
				t.Fatalf("it's a %s, want %s", got, c.kind)
			}
			seen[c.kind] = true
			if got := declares(&g); got != c.declared || got != (c.why == "") {
				t.Errorf("in KIFF before the yes: %v, want %v (%s)", got, c.declared, c.why)
			}
			if !c.declared {
				return
			}
			g.Declared, g.Tools = true, []GrantedTool{{ToolRequest: g.Request.Tools[0]}}
			if _, named := new(Server).jobConnection(&g); named != c.named {
				t.Errorf("named in the job's yes: %v, want %v", named, c.named)
			}
			if waits, _ := declaredFor(&g); waits != c.waits {
				t.Errorf("waits for %q, want %q", waits, c.waits)
			}
		})
	}
	for _, kind := range []string{KindVendorSignIn, KindProvider, KindKey, KindBrowser} {
		if !seen[kind] {
			t.Errorf("no row for %s", kind)
		}
	}
}

// askShop asks for a browser on sites, paying in euros, and gives its request as stored.
func (e *browserEnv) askShop(sites ...string) *Grant {
	e.t.Helper()
	st, out := e.ask(map[string]any{"browser": map[string]any{"sites": sites, "currency": "EUR"}})
	if st != 201 || out["status"] != StatusPending || out["declared"] != true {
		e.t.Fatalf("ask: %d %v", st, out)
	}
	return e.reload(&Grant{ID: out["id"].(string)})
}

// inKIFF is the credential KIFF holds for each of g's tools it has.
func (e *browserEnv) inKIFF(g *Grant) map[string]string {
	have := map[string]string{}
	for _, tool := range g.Request.Tools {
		if c, ok := e.kiff.Connection(tenant, tool.Name); ok {
			have[tool.Name] = c.Credential
		}
	}
	return have
}

// refusesAll calls every tool of g, the pay with KIFF's permit for its exact amount, and wants each refused as waiting for
// the owner's approval, with no browser started.
func (e *browserEnv) refusesAll(g *Grant) {
	e.t.Helper()
	started := e.b.Sessions
	for _, tool := range g.Request.Tools {
		args := map[string]any{"url": "https://shop.example/checkout", "ref": "b1"}
		text, sc := e.call(g, tool.Name, args)
		if code(sc) != CodeWaitsForApproval || sc["sent"] != false || !strings.Contains(text, "waits for the owner's approval") {
			e.t.Errorf("%s before the yes: %s %v", tool.Name, text, sc)
		}
	}
	if e.b.Sessions != started {
		e.t.Errorf("a browser started before the yes")
	}
}

// Invariant: a browser's tools are in KIFF from its request, so its taf's Card can be written, and none is usable before its yes
// Category: authority
// Attack: every tool called with KIFF's own permit while the request waits, the pay among them, for its exact amount
// Refused: each one, as waiting for the owner's approval, and no browser starts; after the yes the same registration serves them
func TestABrowsersToolsAreInKIFFBeforeItsYesAndNoneIsUsable(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.askShop("shop.example")
	before := e.inKIFF(g)
	if len(g.Request.Tools) != 7 || len(before) != 7 {
		t.Fatalf("%d of %d tools are in KIFF", len(before), len(g.Request.Tools))
	}
	e.refusesAll(g)
	record, _ := json.Marshal(g.Events)
	if !strings.Contains(string(record), "waiting for the owner's approval") || strings.Contains(string(record), "the key") {
		t.Errorf("its record: %s", record)
	}
	if st, out := e.approve(g); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("approve: %d %v", st, out)
	}
	g = e.reload(g)
	for name, credential := range before {
		if e.inKIFF(g)[name] != credential {
			t.Errorf("%s was registered again at the yes, or isn't in KIFF", name)
		}
	}
	if text, sc := e.call(g, browseOpen, map[string]any{"url": "https://shop.example/"}); sc["read"] == nil {
		t.Errorf("a page after the yes: %s %v", text, sc)
	}
}

// approve is the owner's approval of g by itself, on their phone.
func (e *browserEnv) approve(g *Grant) (int, map[string]any) {
	e.t.Helper()
	sum, _ := profile.Digest(g.Request.Profile)
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/approve", map[string]any{"digest": g.Digest,
		"kiff_profile": ProfileDigests{ProfileSHA256: sum, WordsSHA256: strings.Repeat("a", 64)}}, e.phone, "")
}

// Invariant: a browser's request that ends takes its tools out of KIFF, however it ends
// Category: lifecycle
// Attack: none here: a no, its last day, its cancelling, its taf's end, and the same taf asking again
// Refused: nothing of it stays in KIFF, and it can't be approved any more
func TestABrowsersRequestThatEndsLeavesNothingInKIFF(t *testing.T) {
	for how, end := range map[string]func(t *testing.T, e *browserEnv, g *Grant){
		"declined": func(t *testing.T, e *browserEnv, g *Grant) {
			if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/tools", nil, nil, "k_setup"); st != 200 || out["status"] != StatusFailed {
				t.Fatalf("%d %v", st, out)
			}
		},
		"past its last day": func(t *testing.T, e *browserEnv, _ *Grant) {
			e.at(pendingTTL + time.Minute)
			if n, err := e.s.Sweep(t.Context()); err != nil || n != 1 {
				t.Fatalf("%d %v", n, err)
			}
		},
		"cancelled": func(t *testing.T, e *browserEnv, g *Grant) {
			if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 {
				t.Fatalf("%d %v", st, out)
			}
		},
		"ended with its taf": func(t *testing.T, e *browserEnv, _ *Grant) {
			e.manager()
			if st, out := e.end("agt_taf", "s_manager", ""); st != 200 {
				t.Fatalf("%d %v", st, out)
			}
		},
		"asked again": func(_ *testing.T, e *browserEnv, _ *Grant) { e.askShop("other.example") },
	} {
		t.Run(how, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.askShop("shop.example")
			if n := len(e.inKIFF(g)); n != 7 {
				t.Fatalf("%d tools in KIFF, want 7", n)
			}
			end(t, e, g)
			if left := e.inKIFF(g); len(left) != 0 {
				t.Errorf("still in KIFF: %v", left)
			}
			now := e.reload(g)
			if now.Declared || now.Status != StatusFailed && now.Status != StatusDisconnected {
				t.Errorf("the request: %s, declared %v", now.Status, now.Declared)
			}
			if st, out := e.approve(g); st == 200 {
				t.Errorf("approved after it ended: %v", out)
			}
		})
	}
}

// approvalKey gives the owner's phone its approval key, behind its fingerprint: the one a job's yes is signed with.
func (e *browserEnv) approvalKey() *fakes.Phone {
	key := fakes.NewPhone()
	key.DeviceID = e.phone.DeviceID
	d := e.kiff.Devices[e.phone.DeviceID]
	d.Approval = key
	e.kiff.Devices[e.phone.DeviceID] = d
	return key
}

// named is g as planque serves it for a draft to name.
func (e *browserEnv) named(g *Grant) (kiff.JobConnection, bool) {
	e.t.Helper()
	_, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, nil, "k_setup")
	raw, ok := out["job_connection"]
	var c kiff.JobConnection
	if err := json.Unmarshal(mustJSON(raw), &c); err != nil {
		e.t.Fatal(err)
	}
	return c, ok
}

// Invariant: the job's one yes connects the browser it names, as it was read, and nothing before that yes does
// Category: authority
// Attack: the pay is called before the yes; the draft's approval is asked for before anybody gave it, and names another site
// Refused: each; with the person's own yes to the one planque served, the browser is connected and its pages open
func TestTheJobsOneYesConnectsItsBrowser(t *testing.T) {
	e := newBrowserEnv(t)
	key := e.approvalKey()
	g := e.askShop("shop.example")
	c, ok := e.named(g)
	sum, _ := profile.Digest(g.Request.Profile)
	if !ok || c.App != "shop.example" || c.Account != "" || c.Digest != g.Digest || c.Profile != sum || len(c.Tools) != 7 || !slices.Contains(c.Tools, browsePay) {
		t.Fatalf("as served: %v %+v", ok, c)
	}
	connect := func(draft string) (int, string) {
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/drafts/"+draft+"/connect", nil, nil, "k_taf")
		if cs, _ := out["connections"].([]any); len(cs) == 1 {
			return st, cs[0].(map[string]any)["status"].(string)
		}
		return st, ""
	}
	if st, _ := connect("drf_1"); st != 404 {
		t.Fatalf("before anybody approved: %d", st)
	}
	other := c
	other.App = "other.example"
	e.kiff.ApproveJob(tenant, "agt_taf", "drf_2", []kiff.JobConnection{other}, key, e.s.now())
	if st, status := connect("drf_2"); st != 200 || status != jobChanged {
		t.Fatalf("a yes to another site: %d %s", st, status)
	}
	e.refusesAll(e.reload(g))
	e.kiff.ApproveJob(tenant, "agt_taf", "drf_1", []kiff.JobConnection{c}, key, e.s.now())
	for range 2 { // asked again, it changes nothing
		if st, status := connect("drf_1"); st != 200 || status != jobConnected {
			t.Fatalf("after the yes: %d %s", st, status)
		}
	}
	g = e.reload(g)
	if g.Status != StatusConnected || g.Approval == nil || g.Approval.Draft != "drf_1" || len(e.inKIFF(g)) != 7 {
		t.Fatalf("after the yes: %s %+v", g.Status, g.Approval)
	}
	if text, sc := e.call(g, browseOpen, map[string]any{"url": "https://shop.example/"}); sc["read"] == nil {
		t.Errorf("a page after the yes: %s %v", text, sc)
	}
}

// A site the agent suggested for the job is stated as one beside the connection a job's one yes names, for the card to say
// so, and the version its person signs names it: a yes read back with another list, or none, whatever dropped it, isn't that
// connection, and connects nothing; read back with it, it connects. Where no site was suggested, no list and [] are one.
func TestAJobsBrowserStatesWhichOfItsSitesWereSuggested(t *testing.T) {
	e := newBrowserEnv(t)
	key := e.approvalKey()
	st, out := e.ask(map[string]any{"browser": map[string]any{"sites": []string{"carrier.example", "shop.example"}, "suggested": []string{"carrier.example"}, "currency": "EUR"}})
	if st != 201 || out["declared"] != true {
		t.Fatalf("ask: %d %v", st, out)
	}
	g := e.reload(&Grant{ID: out["id"].(string)})
	c, ok := e.named(g)
	if !ok || c.App != "carrier.example, shop.example" || !slices.Equal(c.Suggested, []string{"carrier.example"}) {
		t.Fatalf("as served: %v %+v", ok, c)
	}
	if raw, _ := json.Marshal(c); !strings.Contains(string(raw), `"suggested":["carrier.example"]`) {
		t.Errorf("not stated in what KIFF reads: %s", raw)
	}
	none, empty := c, c
	none.Suggested, empty.Suggested = nil, []string{}
	if sameJobConnection(c, empty) || kiff.VersionConnecting("v1", []kiff.JobConnection{c}) == kiff.VersionConnecting("v1", []kiff.JobConnection{empty}) {
		t.Fatal("the mark isn't in what's signed: a card that says no site was suggested would connect all the same")
	}
	// A list dropped, by whatever carried it, is no way round the mark; where no site was suggested, no list is [].
	plainNow, plainNamed := c, c
	plainNow.Suggested, plainNamed.Suggested = []string{}, nil
	if sameJobConnection(c, none) || !sameJobConnection(plainNow, plainNamed) || kiff.VersionConnecting("v1", []kiff.JobConnection{none}) != kiff.VersionConnecting("v1", []kiff.JobConnection{empty}) {
		t.Fatal("a dropped list connects a suggested site, or no list isn't [] where none was suggested")
	}
	connect := func(draft string) (int, string) {
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/drafts/"+draft+"/connect", nil, nil, "k_taf")
		if cs, _ := out["connections"].([]any); len(cs) == 1 {
			return st, cs[0].(map[string]any)["status"].(string)
		}
		return st, ""
	}
	e.kiff.ApproveJob(tenant, "agt_taf", "drf_2", []kiff.JobConnection{empty}, key, e.s.now())
	if st, status := connect("drf_2"); st != 200 || status != jobChanged {
		t.Fatalf("a yes read back saying no site was suggested: %d %s", st, status)
	}
	e.kiff.ApproveJob(tenant, "agt_taf", "drf_1", []kiff.JobConnection{c}, key, e.s.now())
	if st, status := connect("drf_1"); st != 200 || status != jobConnected {
		t.Fatalf("a yes with the mark: %d %s", st, status)
	}

	// A browser whose sites its person named states that, as an empty list: nobody suggested any, not "nobody said".
	plain, ok := e.named(e.askShop("shop.example"))
	if raw, _ := json.Marshal(plain); !ok || plain.Suggested == nil || len(plain.Suggested) != 0 || !strings.Contains(string(raw), `"suggested":[]`) {
		t.Errorf("a browser whose sites its person named: %v %s", ok, raw)
	}
}

// Invariant: a person reads every site they open before their yes
// Category: consent
// Attack: more sites than a connection's name holds, so the job's line would end in "…"; the owner's own Chrome, approved apart
// Refused: neither is served for the job's yes; each is approved by itself, in words that name every site
func TestABrowserWhoseSitesTheJobsYesCantSayIsApprovedByItself(t *testing.T) {
	c := newChromeRig(t)
	two := c.askShop("shop.example", "docs.example.org")
	if named, ok := c.named(two); !ok || named.App != "shop.example, docs.example.org" {
		t.Errorf("two sites that fit: %v %+v", ok, named)
	}
	var sites []string
	for _, name := range []string{"one", "two", "three", "four"} {
		sites = append(sites, name+strings.Repeat("-long", 5)+".example")
	}
	many := c.askShop(sites...)
	if named, ok := c.named(many); ok {
		t.Errorf("four sites are named %q", named.App)
	}
	if st, out := c.do("GET", "/v1/accounts/"+tenant+"/grants/"+many.ID, nil, nil, "k_setup"); st != 200 || !strings.Contains(out["text"].(string), strings.Join(sites, ", ")) {
		t.Errorf("its own words lack a site: %d %v", st, out["text"])
	}
	st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": KindBrowser, "agent": "agt_next", "tools": []any{},
		"browser": map[string]any{"driver": DriverExtension, "chrome": c.r.chrome, "sites": []string{"shop.example"}}}, nil, "k_setup")
	if st != 201 || out["declared"] == true || out["job_connection"] != nil {
		t.Errorf("the owner's Chrome: %d, declared %v, named %v", st, out["declared"], out["job_connection"])
	}
	if own := c.reload(&Grant{ID: out["id"].(string)}); len(c.inKIFF(own)) != 0 {
		t.Errorf("the owner's Chrome is in KIFF before its yes: %v", c.inKIFF(own))
	}
}
