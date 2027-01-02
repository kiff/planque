package planque

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/profile"
)

// jobRig is a taf's job over two apps, both signed in, their tools set: a managed one with its profile, and a vendor's
// own server. Neither has been approved.
type jobRig struct {
	*env
	t         *testing.T
	approval  *fakes.Phone // the phone's approval key, behind its fingerprint
	desk      string
	shop      string
	noProfile bool // KIFF's gateway takes no profile
	app       *connectorFixture
}

func newJobRig(t *testing.T) *jobRig {
	t.Helper()
	e, f := newConnectorFixture(t)
	r := &jobRig{env: e, t: t, approval: fakes.NewPhone(), app: f}
	// Beside the managed app, a vendor's own server, as newEnv has it.
	e.vendor = fakes.NewVendor()
	t.Cleanup(e.vendor.Close)
	e.s.OAuth, e.s.stripeAt = &oauth.Client{AllowHTTP: true}, e.vendor.MCPURL()
	e.kiff.Cards["k_taf"]["list_charges"] = 0
	base := e.client.Transport
	e.client.Transport = applicationTransport(func(q *http.Request) (*http.Response, error) {
		switch {
		case q.URL.Hostname() == "127.0.0.1":
			return http.DefaultTransport.RoundTrip(q)
		case q.URL.Host == "kiff.example" && q.URL.Path == "/v1/profiles":
			// KIFF's gateway takes the profile on the very message the person's fingerprint signed.
			var in struct {
				Profile  json.RawMessage      `json:"profile"`
				Approval kiff.ProfileApproval `json:"approval"`
			}
			_ = json.NewDecoder(q.Body).Decode(&in)
			message, _ := base64.StdEncoding.DecodeString(in.Approval.Message)
			if r.noProfile || !r.approval.Verifies(message, in.Approval.Signature) || in.Approval.DeviceID != r.approval.DeviceID || in.Approval.Grant == "" {
				return profileResponse(403, `{"error":"not_an_approval"}`), nil
			}
			sum, _ := profile.Digest(in.Profile)
			return profileResponse(200, `{"revision":1,"profile_sha256":"`+sum+`","words_sha256":""}`), nil
		}
		return base.RoundTrip(q)
	})
	r.approval.DeviceID = e.phone.DeviceID
	d := e.kiff.Devices[e.phone.DeviceID]
	d.Approval = r.approval
	e.kiff.Devices[e.phone.DeviceID] = d
	r.desk = listConnector(t, e, f)
	path := "/v1/accounts/" + tenant + "/grants/" + r.desk
	_, catalog := e.do("GET", path+"/catalog", nil, nil, "k_setup")
	alias := catalog["tools"].([]any)[0].(map[string]any)["name"].(string)
	p := profile.Profile{V: profile.Version, Vendor: "Support desk", Transport: "rest", Pin: profile.Pin{Kind: "none"}, Source: "drafted", Operations: []profile.Operation{{Tool: "reply_ticket", Title: "Reply to a ticket", Kind: "write", Effect: profile.EffectSends, Shape: "single", Resource: &profile.Resource{Arg: "ticket", Noun: "ticket", Outside: new(true)}, RequiredArguments: []string{"ticket", "text"}}}}
	if st, out := e.do("POST", path+"/tools", map[string]any{"tools": []ToolRequest{{Tool: alias, Title: "Reply ticket", Name: "reply_ticket"}}, "profile": p}, nil, "k_setup"); st != 200 {
		t.Fatalf("the desk's tools: %d %v", st, out)
	}
	r.shop = e.listedGrant()
	r.set(r.shop, "list_charges")
	return r
}

// set asks for one read of the shop's.
func (r *jobRig) set(id, tool string) {
	r.t.Helper()
	if st, out := r.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{
		map[string]any{"tool": tool, "title": "Read", "name": tool, "read_only": true}}}, nil, "k_setup"); st != 200 {
		r.t.Fatalf("%s's tools: %d %v", id, st, out)
	}
}

// named is the grant as planque serves it for a draft to name.
func (r *jobRig) named(id string) (kiff.JobConnection, bool) {
	r.t.Helper()
	_, out := r.do("GET", "/v1/accounts/"+tenant+"/grants/"+id, nil, nil, "k_setup")
	raw, ok := out["job_connection"]
	if !ok {
		return kiff.JobConnection{}, false
	}
	b, _ := json.Marshal(raw)
	var c kiff.JobConnection
	if err := json.Unmarshal(b, &c); err != nil {
		r.t.Fatal(err)
	}
	return c, true
}

func (r *jobRig) both() []kiff.JobConnection {
	r.t.Helper()
	desk, ok1 := r.named(r.desk)
	shop, ok2 := r.named(r.shop)
	if !ok1 || !ok2 {
		r.t.Fatalf("a connection isn't served for its draft: %v %v", ok1, ok2)
	}
	return []kiff.JobConnection{desk, shop}
}

func (r *jobRig) connect(draft string) (int, map[string]string) {
	r.t.Helper()
	return r.connectAs("k_taf", draft)
}

func (r *jobRig) connectAs(key, draft string) (int, map[string]string) {
	r.t.Helper()
	st, out := r.do("POST", "/v1/accounts/"+tenant+"/drafts/"+draft+"/connect", nil, nil, key)
	got := map[string]string{}
	cs, _ := out["connections"].([]any)
	for _, c := range cs {
		m := c.(map[string]any)
		got[m["grant"].(string)] = m["status"].(string)
	}
	return st, got
}

// Invariant: a job's one yes connects every app it names, and planque checks that yes itself
// Category: authority
// Attack: none here: the person's own fingerprint over the version that names both
// Refused: before it, neither app takes a call; after it both do, with nothing signed to planque; asked again, it changes nothing
func TestOneYesConnectsEveryAppOfTheJob(t *testing.T) {
	r := newJobRig(t)
	cs := r.both()
	if cs[0].App == "" || cs[0].Profile == "" || !slices.Equal(cs[0].Tools, []string{"reply_ticket"}) || cs[1].Profile != "" || !slices.Equal(cs[1].Tools, []string{"list_charges"}) {
		t.Fatalf("as served: %+v", cs)
	}
	// An app with a sign-in has no sites, so it says nothing of whose idea one was: no list, which KIFF reads as nobody said.
	if _, out := r.do("GET", "/v1/accounts/"+tenant+"/grants/"+r.desk, nil, nil, "k_setup"); cs[0].Suggested != nil || out["job_connection"].(map[string]any)["suggested"] != nil {
		t.Fatalf("an app says suggested sites: %+v %v", cs[0], out["job_connection"])
	}
	// The shop's server says a name of its own. The yes names where it is, since nothing of planque's names it.
	if g, err := r.s.loadGrant(t.Context(), tenant, r.shop); err != nil || g.VendorName == "" || cs[1].App != hostOf(r.vendor.MCPURL()) {
		t.Fatalf("a server that calls itself %q is named %q on the yes: %v", g.VendorName, cs[1].App, err)
	}
	// Whoever drafts the taf reads them in one list, the same words.
	_, listed := r.do("GET", "/v1/accounts/"+tenant+"/agents/agt_taf/grants", nil, nil, "k_setup")
	var read []kiff.JobConnection
	for _, g := range listed["grants"].([]any) {
		b, _ := json.Marshal(g.(map[string]any)["job_connection"])
		var c kiff.JobConnection
		_ = json.Unmarshal(b, &c)
		read = append(read, c)
	}
	if len(read) != 2 || !slices.ContainsFunc(read, func(c kiff.JobConnection) bool { return sameJobConnection(c, cs[0]) }) || !slices.ContainsFunc(read, func(c kiff.JobConnection) bool { return sameJobConnection(c, cs[1]) }) {
		t.Fatalf("in the taf's list: %+v", read)
	}
	if st, _ := r.connect("drf_1"); st != http.StatusNotFound {
		t.Fatalf("before anybody approved: %d", st)
	}
	r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", cs, r.approval, r.s.now())
	for range 2 {
		st, got := r.connect("drf_1")
		if st != 200 || got[r.desk] != jobConnected || got[r.shop] != jobConnected {
			t.Fatalf("%d %v", st, got)
		}
	}
	for _, id := range []string{r.desk, r.shop} {
		g, _ := r.s.loadGrant(context.Background(), tenant, id)
		if g.Status != StatusConnected || g.Approval == nil || g.Approval.Draft != "drf_1" || g.Approval.Key != kiff.KeyCritical || len(g.JobYeses) != 1 {
			t.Fatalf("%s: %s %+v %v", id, g.Status, g.Approval, g.JobYeses)
		}
		if _, ok := r.named(id); ok {
			t.Fatalf("%s is still served to be approved", id)
		}
	}
	res, err := r.kiff.Call(context.Background(), "k_taf", "list_charges", map[string]any{})
	if err != nil || res.Decision != "allowed" {
		t.Fatalf("a call after the yes: %+v %v", res, err)
	}
	if text, isErr := resultText(t, res.Result); isErr {
		t.Fatalf("a call after the yes: %s", text)
	}
}

// Invariant: a job whose one read Setup looked with first is connected by the job's one yes, as any other
// Category: authority
// Attack: none: on a sign-in used again, the taf's only tool is marked as Setup's read too, and was left out of what the yes connects
// Refused: a read that Setup alone makes beside the taf's own tool is still not said as the taf's
func TestAJobsOneReadIsConnectedThoughSetupLookedWithIt(t *testing.T) {
	for name, write := range map[string]bool{"the read is the whole job": false, "beside a write": true} {
		t.Run(name, func(t *testing.T) {
			r := newJobRig(t)
			r.app.search, r.app.searchDescribed = true, true
			st, out := r.do("POST", "/v1/accounts/"+tenant+"/catalog/connector:composio:desk_demo/grants",
				map[string]any{"agent": "agt_taf", "agent_name": "Tickets", "setup_reads": []string{"desk_demo_search"}}, nil, "k_setup")
			v, _ := out["grant"].(map[string]any)
			if st != 201 || v["signed_in"] != true {
				t.Fatalf("the sign-in used again: %d %v", st, out)
			}
			id := v["id"].(string)
			path := "/v1/accounts/" + tenant + "/grants/" + id
			if st, catalog := r.do("GET", path+"/catalog", nil, nil, "k_setup"); st != 200 {
				t.Fatalf("catalog: %d %v", st, catalog)
			}
			search := connector.Tool{Toolkit: "desk_demo", Slug: "DESK_DEMO_SEARCH"}.Alias()
			reply := connector.Tool{Toolkit: "desk_demo", Slug: "DESK_DEMO_REPLY"}.Alias()
			tools := []ToolRequest{{Tool: search, Title: "Search tickets", Name: "search_tickets", ReadOnly: true}}
			p := profile.Profile{V: profile.Version, Vendor: "Support desk", Transport: "rest", Pin: profile.Pin{Kind: "none"}, Source: "drafted", Operations: []profile.Operation{{Tool: "search_tickets", Title: "Search tickets", Kind: "read", Shape: "single"}}}
			want := []string{"search_tickets"}
			if write {
				tools = append(tools, ToolRequest{Tool: reply, Title: "Reply ticket", Name: "answer_ticket"})
				p.Operations = append(p.Operations, profile.Operation{Tool: "answer_ticket", Title: "Reply to a ticket", Kind: "write", Effect: profile.EffectSends, Shape: "single", Resource: &profile.Resource{Arg: "ticket", Noun: "ticket", Outside: new(true)}, RequiredArguments: []string{"ticket", "text"}})
				want = []string{"answer_ticket"}
			}
			if st, out := r.do("POST", path+"/tools", map[string]any{"tools": tools, "profile": p}, nil, "k_setup"); st != 200 {
				t.Fatalf("its tools: %d %v", st, out)
			}
			if g, err := r.s.loadGrant(t.Context(), tenant, id); err != nil || !g.Request.Tools[0].SetupReads {
				t.Fatalf("the read isn't marked as Setup's too: %+v %v", g.Request.Tools, err)
			}
			c, ok := r.named(id)
			if !ok || !slices.Equal(c.Tools, want) {
				t.Fatalf("served for its draft: %v %+v, want %v", ok, c, want)
			}
			r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", []kiff.JobConnection{c}, r.approval, r.s.now())
			if st, got := r.connect("drf_1"); st != 200 || got[id] != jobConnected {
				t.Fatalf("the job's yes: %d %v", st, got)
			}
			if slices.ContainsFunc(r.kiff.SetupReads, func(q kiff.SetupReads) bool { return q.Grant == id }) {
				t.Fatal("the job's yes gave Setup a Card to read on")
			}
		})
	}
}

// Invariant: a connection that isn't as it was read stays closed, alone
// Category: authority
// Attack: its tools change between the reading and the tap, or the draft says another account, app or tool than planque's
// Refused: that one is said changed and stays waiting; the other connects
func TestAConnectionThatChangedStaysClosedAlone(t *testing.T) {
	for name, change := range map[string]func(r *jobRig, cs []kiff.JobConnection){
		"its tools since":     func(r *jobRig, _ []kiff.JobConnection) { r.set(r.shop, "stripe_api_read") },
		"another account":     func(_ *jobRig, cs []kiff.JobConnection) { cs[1].Account = "bob@example.com" },
		"another app's name":  func(_ *jobRig, cs []kiff.JobConnection) { cs[1].App = "Bank" },
		"fewer tools said":    func(_ *jobRig, cs []kiff.JobConnection) { cs[1].Tools = []string{"reply_ticket"} },
		"no such connection":  func(_ *jobRig, cs []kiff.JobConnection) { cs[1].Grant = "grt_none" },
		"a digest of its own": func(_ *jobRig, cs []kiff.JobConnection) { cs[1].Digest = strings.Repeat("0", 64) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newJobRig(t)
			cs := r.both()
			change(r, cs)
			r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", cs, r.approval, r.s.now())
			if st, got := r.connect("drf_1"); st != 200 || got[r.desk] != jobConnected || got[cs[1].Grant] != jobChanged {
				t.Fatalf("%d %v", st, got)
			}
			if g, _ := r.s.loadGrant(context.Background(), tenant, r.shop); g.Status != StatusPending || g.Approval != nil && g.Approval.Draft != "" {
				t.Fatalf("the changed one: %s %+v", g.Status, g.Approval)
			}
		})
	}
}

// Invariant: a yes is lost to nothing but its own fault
// Category: availability
// Attack: the account's key can't be read for a moment, just as the approved job is connected
// Refused: "ask again" (502), never "no such approval" (404), which closes the job for good; asked again, both apps are in
func TestAKeyThatCantBeReadIsAskedAgainAndNeverTheEndOfAJob(t *testing.T) {
	r := newJobRig(t)
	r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", r.both(), r.approval, r.s.now())
	f := r.faulty()
	f.set(func(_, sk string) bool { return sk == skEnrolment }, nil)
	if _, _, err := r.s.jobYes(t.Context(), tenant, "drf_1"); !saysAskAgain(err) {
		t.Fatalf("the key unread: %v, want a 502", err)
	}
	if st, got := r.connect("drf_1"); st < 500 || len(got) != 0 {
		t.Fatalf("the route, the key unread: %d %v", st, got)
	}
	f.set(nil, nil)
	if st, got := r.connect("drf_1"); st != 200 || got[r.desk] != jobConnected || got[r.shop] != jobConnected {
		t.Fatalf("asked again: %d %v", st, got)
	}
	// An account planque holds no key for has approved nothing here.
	var e apiError
	if _, _, err := r.s.jobYes(t.Context(), "t_nobody", "drf_1"); !errors.As(err, &e) || e.status != http.StatusNotFound {
		t.Fatalf("no such account: %v, want a 404", err)
	}
}

func saysAskAgain(err error) bool {
	var e apiError
	return errors.As(err, &e) && e.status == http.StatusBadGateway
}

// Invariant: planque connects nothing on KIFF's word
// Category: authority
// Attack: a KIFF that's wrong, or taken over, answers an approval nobody signed so: by a tap's key, for another draft, another version, another taf or account, changed after it was signed, or days old
// Refused: nothing connects
func TestAnApprovalThatDoesntCheckConnectsNothing(t *testing.T) {
	for name, forge := range map[string]func(r *jobRig, y *kiff.JobYes){
		"the device key, no fingerprint": func(r *jobRig, y *kiff.JobYes) { y.Approval.Signature = r.phone.SignBytes(y.Message(tenant)) },
		"a stranger's key":               func(_ *jobRig, y *kiff.JobYes) { y.Approval.Signature = fakes.NewPhone().SignBytes(y.Message(tenant)) },
		"another account's message":      func(r *jobRig, y *kiff.JobYes) { y.Approval.Signature = r.approval.SignBytes(y.Message("tnt_other")) },
		"another draft's confirm": func(r *jobRig, y *kiff.JobYes) {
			y.Approval.URI = "/v1/me/agent-drafts/drf_2/confirm"
			y.Approval.Signature = r.approval.SignBytes(y.Message(tenant))
		},
		"another request": func(r *jobRig, y *kiff.JobYes) {
			y.Approval.URI = "/v1/me/mandates"
			y.Approval.Signature = r.approval.SignBytes(y.Message(tenant))
		},
		"a connection added after":  func(_ *jobRig, y *kiff.JobYes) { y.Connections = append(y.Connections, y.Connections[0]) },
		"an account changed after":  func(_ *jobRig, y *kiff.JobYes) { y.Connections[1].Account = "bob@example.com" },
		"a body changed after":      func(_ *jobRig, y *kiff.JobYes) { y.Approval.Body += " " },
		"a taf that isn't the one":  func(_ *jobRig, y *kiff.JobYes) { y.Agent = "agt_other" },
		"a device that was removed": func(_ *jobRig, y *kiff.JobYes) { y.Approval.DeviceID = "dev_gone" },
		"a yes given days ago": func(r *jobRig, y *kiff.JobYes) {
			y.Approval.SignedAt = r.s.now().Add(-jobYesLasts - time.Hour).UTC().Format(time.RFC3339)
			y.Approval.Signature = r.approval.SignBytes(y.Message(tenant))
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newJobRig(t)
			y := r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", r.both(), r.approval, r.s.now())
			forge(r, &y)
			r.kiff.SetJobYes(tenant, y)
			st, got := r.connect("drf_1")
			for _, id := range []string{r.desk, r.shop} {
				if g, _ := r.s.loadGrant(context.Background(), tenant, id); g.Status != StatusPending || got[id] == jobConnected {
					t.Fatalf("%d %v: %s is %s", st, got, id, g.Status)
				}
			}
		})
	}
}

// One yes connects once: tools taken away since, or added again just the same, wait for another.
func TestAYesDoesntConnectASecondTime(t *testing.T) {
	r := newJobRig(t)
	shop, _ := r.named(r.shop)
	r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", []kiff.JobConnection{shop}, r.approval, r.s.now())
	if st, got := r.connect("drf_1"); st != 200 || got[r.shop] != jobConnected {
		t.Fatalf("%d %v", st, got)
	}
	r.set(r.shop, "stripe_api_read")
	more, ok := r.named(r.shop)
	if !ok || !slices.Equal(more.Tools, []string{"stripe_api_read"}) {
		t.Fatalf("tools added to a connected app: %+v %v", more, ok)
	}
	if _, got := r.connect("drf_1"); got[r.shop] == jobConnected {
		t.Fatal("the first yes connected the tools added since")
	}
	// The same yes over tools that are again what it named, whatever id KIFF answers it under.
	again := r.kiff.ApproveJob(tenant, "agt_taf", "drf_3", []kiff.JobConnection{more}, r.approval, r.s.now())
	if g, _ := r.s.loadGrant(context.Background(), tenant, r.shop); g != nil {
		g.JobYeses = append(g.JobYeses, "drf_3")
		if err := r.s.saveGrant(context.Background(), g); err != nil {
			t.Fatal(err)
		}
	}
	again.Draft = "drf_unused"
	r.kiff.SetJobYesFor(tenant, "drf_3", again)
	if _, got := r.connect("drf_3"); got[r.shop] == jobConnected {
		t.Fatal("a yes already used connected again under another id")
	}
	// Their own yes, and what's kept as used is the draft that was checked, not the id KIFF answers with.
	own := r.kiff.ApproveJob(tenant, "agt_taf", "drf_2", []kiff.JobConnection{more}, r.approval, r.s.now())
	own.Draft = "drf_other"
	r.kiff.SetJobYesFor(tenant, "drf_2", own)
	if st, got := r.connect("drf_2"); st != 200 || got[r.shop] != jobConnected {
		t.Fatalf("their own yes: %d %v", st, got)
	}
	if g, _ := r.s.loadGrant(context.Background(), tenant, r.shop); len(g.Tools) != 2 || !slices.Equal(g.JobYeses, []string{"drf_1", "drf_3", "drf_2"}) {
		t.Fatalf("%d tools, %v", len(g.Tools), g.JobYeses)
	}
}

// Invariant: a draft's apps are connected for the person themselves, or for the very taf the draft is of
// Category: authority
// Attack: another taf's key, Setup's, a session bound to another taf and a key that names none ask to connect an approved draft's apps
// Refused: each, 403: nothing connects and the yes isn't used; then the one who may ask connects both
func TestOnlyThePersonOrTheTafItselfConnectsItsApps(t *testing.T) {
	person := []string{"read", "tools.connect"}
	for name, may := range map[string]kiff.Me{
		"the taf's own key":           {TenantID: tenant, APIKey: true, AgentID: "agt_taf"},
		"the person, on the web":      {TenantID: tenant, Capabilities: person},
		"the person, on their phone":  {TenantID: tenant, DeviceSession: true, DevicePlatform: "ios", Capabilities: person},
		"the person, on their Chrome": {TenantID: tenant, DeviceSession: true, DevicePlatform: "chrome", Capabilities: []string{"read"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newJobRig(t)
			r.kiff.Keys["asks"] = may
			for key, me := range map[string]kiff.Me{
				"k_refunds": {TenantID: tenant, APIKey: true, AgentID: "agt_refunds", Capabilities: person},
				"s_refunds": {TenantID: tenant, AgentID: "agt_refunds", Capabilities: person},
				"k_nobodys": {TenantID: tenant, APIKey: true, Capabilities: person},
			} {
				r.kiff.Keys[key] = me
			}
			r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", r.both(), r.approval, r.s.now())
			for _, key := range []string{"k_refunds", "s_refunds", "k_nobodys", "k_setup"} {
				if st, got := r.connectAs(key, "drf_1"); st != http.StatusForbidden || len(got) != 0 {
					t.Fatalf("%s: %d %v", key, st, got)
				}
			}
			for _, id := range []string{r.desk, r.shop} {
				if g, _ := r.s.loadGrant(t.Context(), tenant, id); g.Status != StatusPending || len(g.JobYeses) != 0 {
					t.Fatalf("%s after the refusals: %s %v", id, g.Status, g.JobYeses)
				}
			}
			if st, got := r.connectAs("asks", "drf_1"); st != 200 || got[r.desk] != jobConnected || got[r.shop] != jobConnected {
				t.Fatalf("%d %v", st, got)
			}
		})
	}
}

// Asked by another account's key, or none, it says nothing of the draft.
func TestAnotherAccountsKeyConnectsNothing(t *testing.T) {
	r := newJobRig(t)
	r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", r.both(), r.approval, r.s.now())
	for _, key := range []string{"k_other", ""} {
		if st, out := r.do("POST", "/v1/accounts/"+tenant+"/drafts/drf_1/connect", nil, nil, key); st/100 == 2 || out["connections"] != nil {
			t.Fatalf("%q: %d %v", key, st, out)
		}
	}
}

// A yes that couldn't connect the tools added isn't used up, and is never answered as if it had: what the app had stays.
func TestAYesThatFailsIsntSaidToHaveConnected(t *testing.T) {
	r := newJobRig(t)
	// The shop's one tool, with its profile.
	read := func(tool string) {
		t.Helper()
		p := profile.Profile{V: profile.Version, Vendor: "Shop", Transport: "mcp", Pin: profile.Pin{Kind: "none"}, Source: "drafted",
			Operations: []profile.Operation{{Tool: tool, Title: "Read", Kind: "read", Shape: "single"}}}
		if st, out := r.do("POST", "/v1/accounts/"+tenant+"/grants/"+r.shop+"/tools", map[string]any{"profile": p, "tools": []any{
			map[string]any{"tool": tool, "title": "Read", "name": tool, "read_only": true}}}, nil, "k_setup"); st != 200 {
			t.Fatalf("%s: %d %v", tool, st, out)
		}
	}
	yes := func(draft string) {
		t.Helper()
		c, ok := r.named(r.shop)
		if !ok || c.Profile == "" {
			t.Fatalf("not served to be named: %+v", c)
		}
		r.kiff.ApproveJob(tenant, "agt_taf", draft, []kiff.JobConnection{c}, r.approval, r.s.now())
	}
	read("list_charges")
	yes("drf_1")
	if _, got := r.connect("drf_1"); got[r.shop] != jobConnected {
		t.Fatalf("%v", got)
	}
	read("stripe_api_read")
	yes("drf_2")
	r.noProfile = true
	for i := range 2 {
		if st, got := r.connect("drf_2"); st != 200 || got[r.shop] == jobConnected || i == 0 && got[r.shop] != jobFailed {
			t.Fatalf("it says it connected: %d %v", st, got)
		}
	}
	if g, _ := r.s.loadGrant(context.Background(), tenant, r.shop); g.Status != StatusConnected || len(g.Tools) != 1 || !slices.Equal(g.JobYeses, []string{"drf_1"}) {
		t.Fatalf("%s, %d tools, %v", g.Status, len(g.Tools), g.JobYeses)
	}
}

// Asked twice at the same moment, one yes connects each app once.
func TestTwoAsksAtOnceConnectOnce(t *testing.T) {
	r := newJobRig(t)
	r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", r.both(), r.approval, r.s.now())
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() { r.connect("drf_1") })
	}
	wg.Wait()
	if st, got := r.connect("drf_1"); st != 200 || got[r.desk] != jobConnected || got[r.shop] != jobConnected {
		t.Fatalf("%d %v", st, got)
	}
	for _, id := range []string{r.desk, r.shop} {
		if g, _ := r.s.loadGrant(context.Background(), tenant, id); g.Status != StatusConnected || !slices.Equal(g.JobYeses, []string{"drf_1"}) {
			t.Fatalf("%s: %s %v", id, g.Status, g.JobYeses)
		}
	}
}

// An app whose tools are still going into KIFF isn't connected yet, whoever asks: the ask that's at it may still take it
// back. One left half done ends, and the yes doesn't open it again.
func TestAnAppStillGoingInIsntSaidToBeConnected(t *testing.T) {
	r := newJobRig(t)
	shop, _ := r.named(r.shop)
	r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", []kiff.JobConnection{shop}, r.approval, r.s.now())
	if st, got := r.connect("drf_1"); st != 200 || got[r.shop] != jobConnected {
		t.Fatalf("%d %v", st, got)
	}
	registering := func(by time.Time) {
		t.Helper()
		g, err := r.s.loadGrant(context.Background(), tenant, r.shop)
		if err != nil {
			t.Fatal(err)
		}
		g.Registering, g.RegisterBy = true, by
		if err := r.s.saveGrant(context.Background(), g); err != nil {
			t.Fatal(err)
		}
	}
	registering(r.s.now().Add(time.Minute))
	if st, got := r.connect("drf_1"); st != 200 || got[r.shop] != jobFailed {
		t.Fatalf("still going in: %d %v", st, got)
	}
	registering(r.s.now().Add(-time.Minute))
	if st, got := r.connect("drf_1"); st != 200 || got[r.shop] != jobChanged {
		t.Fatalf("left half done: %d %v", st, got)
	}
}
