package planque

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/profile"
)

// tappers are the sessions the two taps are tried with: a person on their computer and on another, and each one a tap isn't
// taken from.
func (e *env) tappers() {
	may := []string{"read", "tools.connect"}
	e.kiff.Keys["s_computer"] = kiff.Me{TenantID: tenant, Subject: "u_ana", DeviceID: "dev_linux", DevicePlatform: "linux", Capabilities: may}
	e.kiff.Keys["s_other_computer"] = kiff.Me{TenantID: tenant, Subject: "u_ana", DeviceID: "dev_mac", DevicePlatform: "macos", Capabilities: may}
	e.kiff.Keys["s_views"] = kiff.Me{TenantID: tenant, Subject: "u_bo", DeviceID: "dev_bo", Capabilities: []string{"read"}}
	e.kiff.Keys["s_no_device"] = kiff.Me{TenantID: tenant, Subject: "u_ana", Capabilities: may}
	e.kiff.Keys["k_account"] = kiff.Me{TenantID: tenant, APIKey: true, DeviceID: "dev_linux", Capabilities: may}
	e.kiff.Keys["s_call"] = kiff.Me{TenantID: tenant, Subject: "u_ana", DeviceID: "dev_linux", AgentID: "agt_taf", Capabilities: may}
	e.kiff.Keys["s_elsewhere"] = kiff.Me{TenantID: "tnt_other", DeviceID: "dev_linux", Capabilities: may}
}

func (e *env) tap(id, step, session string, body any) (int, map[string]any) {
	e.t.Helper()
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/sign-in/"+step, body, nil, session)
}

// codeOnThePage signs in at link as a computer's browser does, which is given a page whose button holds the one-use code.
func (e *env) codeOnThePage(link string) string {
	e.t.Helper()
	client := e.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Get(link)
	if err != nil {
		e.t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	button := openLink.FindSubmatch(page)
	if button == nil {
		e.t.Fatalf("no button back to the app: %d %s", resp.StatusCode, page)
	}
	back, err := url.Parse(html.UnescapeString(string(button[1])))
	if err != nil {
		e.t.Fatal(err)
	}
	return back.Query().Get("confirm")
}

// Invariant: a person signs in to an app by their own tap, and what they did gives their taf nothing until they sign
// Category: authority
// Attack: a tap is taken for a yes: the app's tools reach KIFF, or the sign-in outlives a job nobody approved
// Refused: no tool is in KIFF, the grant waits for its tools and then for a signature, and unsigned it's revoked in a day
func TestATapOpensASignInAndConnectsNothing(t *testing.T) {
	for _, approved := range []bool{true, false} {
		e, f := newConnectorFixture(t)
		e.tappers()
		v := requestConnector(t, e)
		id, digest := v["id"].(string), map[string]any{"digest": v["digest"]}
		if v["sign_in_tap"] != true {
			t.Fatalf("the grant doesn't say that a tap opens it: %v", v)
		}
		before := len(e.kiff.Connections(tenant))
		if st, out := e.tap(id, "open", "s_computer", digest); st != 200 || out["sign_in_url"] == nil {
			t.Fatalf("open: %d %v", st, out)
		}
		for _, path := range []string{"/grants/" + id, "/grants", "/agents/" + v["request"].(map[string]any)["agent"].(string) + "/grants"} {
			signer, key := e.phone, ""
			if path != "/grants" {
				signer, key = nil, "k_setup"
			}
			_, out := e.do("GET", "/v1/accounts/"+tenant+path, nil, signer, key)
			if said, _ := json.Marshal(out); !strings.Contains(string(said), `"status":"pending"`) || strings.Contains(strings.ToLower(string(said)), `:"approved`) {
				t.Fatalf("a page opened by a tap, read at %s: %s", path, said)
			}
		}
		code := map[string]string{"confirm": e.codeOnThePage(f.callback + "&connected_account_id=untrusted&status=ACTIVE")}
		if st, _ := e.tap(id, "confirm", "s_other_computer", code); st != 403 {
			t.Fatalf("another device finished the sign-in: %d", st)
		}
		if st, out := e.tap(id, "confirm", "s_computer", code); st != 200 || out["status"] != StatusListed || out["signed_in"] != true {
			t.Fatalf("confirm: %d %v", st, out)
		}
		if n := len(e.kiff.Connections(tenant)); n != before {
			t.Fatalf("a sign-in alone put %d tools in KIFF", n-before)
		}
		setConnectorTools(t, e, id)
		g, _ := e.s.loadGrant(context.Background(), tenant, id)
		if g.Status != StatusPending || g.Connected != nil || g.Approval != nil {
			t.Fatalf("the tools wait for a yes: %s, connected %v, approval %+v", g.Status, g.Connected, g.Approval)
		}
		// A tap is no yes to them, whichever step it's sent to.
		for _, step := range []string{"open", "confirm"} {
			if st, out := e.tap(id, step, "s_computer", map[string]any{"open": map[string]any{"digest": g.Digest}, "confirm": map[string]any{"confirm": "x"}}[step]); st != 409 || out["code"] != CodeNeedsSignature {
				t.Fatalf("%s, with its tools waiting: %d %v", step, st, out)
			}
		}
		ph, _ := profile.Digest(g.Request.Profile)
		if approved {
			if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]any{"digest": g.Digest, "kiff_profile": ProfileDigests{ProfileSHA256: ph, WordsSHA256: strings.Repeat("a", 64)}}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
				t.Fatalf("the signature connects them: %d %v", st, out)
			}
			continue
		}
		e.s.Now = func() time.Time { return time.Now().Add(holdTTL + time.Minute) }
		e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id, nil, nil, "k_setup")
		if e.statusOf(id) != StatusFailed || !slices.Contains(f.revoked, g.Connector.Account) {
			t.Fatalf("a sign-in nobody approved outlived its day: %s, revoked %v", e.statusOf(id), f.revoked)
		}
	}
}

// Invariant: a tap is a person's, in their own session on a device of theirs, and only where signing in gives nothing by itself
// Category: authority
// Attack: a key, a taf's session, a viewer, another account, or a session on no device opens a sign-in; or a tap stands in for
// the signature on tools, on Setup's own reads, on a key, or on a connection already in use
// Refused: 401 or 403 for who, 409 with a code for what, and the grant is as it was
func TestATapIsOnlyAPersonsAndOnlyForAnEmptySignIn(t *testing.T) {
	e, _ := newConnectorFixture(t)
	e.tappers()
	v := requestConnector(t, e)
	id, digest := v["id"].(string), map[string]any{"digest": v["digest"]}
	for session, want := range map[string]int{"": 401, "nobody": 401, "s_views": 403, "s_no_device": 403, "k_account": 403, "s_call": 403, "s_elsewhere": 403} {
		for _, step := range []string{"open", "confirm"} {
			if st, out := e.tap(id, step, session, digest); st != want || out["sign_in_url"] != nil {
				t.Errorf("%s by %q: %d %v, want %d", step, session, st, out, want)
			}
		}
	}
	if st, _ := e.tap(id, "open", "s_computer", map[string]any{"digest": strings.Repeat("0", 64)}); st != 409 {
		t.Errorf("another request than the one shown was opened: %d", st)
	}
	if e.statusOf(id) != StatusPending {
		t.Fatalf("a refused tap moved the grant: %s", e.statusOf(id))
	}

	e = newEnv(t)
	e.enrol()
	e.tappers()
	ask := func(body map[string]any) string {
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", body, nil, "k_setup")
		if st != 201 || out["sign_in_tap"] != nil {
			t.Fatalf("request: %d %v", st, out)
		}
		return out["id"].(string)
	}
	withTools, _ := e.request()
	for name, id := range map[string]string{
		"its tools asked at once": withTools,
		"Setup's own reads":       ask(map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{}, "setup_reads": []string{"list_charges"}}),
		"connected already":       e.connect().ID,
	} {
		g, _ := e.s.loadGrant(context.Background(), tenant, id)
		was := g.Status
		for step, body := range map[string]map[string]any{"open": {"digest": g.Digest}, "confirm": {"confirm": "x"}} {
			if st, out := e.tap(id, step, "s_computer", body); st != 409 || out["code"] != CodeNeedsSignature {
				t.Errorf("%s, %s: %d %v", name, step, st, out)
			}
		}
		if e.statusOf(id) != was {
			t.Errorf("%s: a refused tap moved it from %s to %s", name, was, e.statusOf(id))
		}
	}
	for name, g := range map[string]Grant{
		"a key":               {Status: StatusPending, Request: Request{Kind: KindAPIKey}},
		"a browser":           {Status: StatusPending, Request: Request{Kind: KindBrowser}},
		"signed out":          {Status: StatusNeedsReconnect},
		"signing in again":    {Status: StatusApproved, Reconnect: true},
		"a sign-in is held":   {Status: StatusPending, SignedIn: true},
		"it ended":            {Status: StatusFailed},
		"a kind not read yet": {Status: StatusPending, Request: Request{Kind: "another"}},
		"a key's API":         {Status: StatusPending, Request: Request{API: &APIRequest{}}},
	} {
		if g.opensByATap() {
			t.Errorf("%s opens by a tap", name)
		}
	}
	// The last to look, whatever sent it there: tools never connect on a sign-in nobody signed for.
	if err := e.s.connect(context.Background(), &Grant{Status: StatusSignedIn, Approval: &Approval{Tap: true}}, "tok"); err == nil || !strings.Contains(err.Error(), "nobody approved") {
		t.Errorf("connect on a tap: %v", err)
	}
}

// A vendor's own server is opened the same way, with no provider between.
func TestATapSignsInAtAVendorsOwnServer(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	e.tappers()
	e.s.stripeAt = "https://another.example/mcp" // the vendor here isn't Stripe, whose sign-in brings a read of Setup's
	_, v := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{}}, nil, "k_setup")
	id := v["id"].(string)
	st, out := e.tap(id, "open", "s_computer", map[string]any{"digest": v["digest"]})
	if st != 200 || v["sign_in_tap"] != true {
		t.Fatalf("open: %d %v (%v)", st, out, v["sign_in_tap"])
	}
	// A computer's browser is given a page with a button, which holds the one-use code.
	code := map[string]string{"confirm": e.codeOnThePage(out["sign_in_url"].(string))}
	if st, _ := e.tap(id, "confirm", "s_other_computer", code); st != 403 {
		t.Fatalf("another device finished it: %d", st)
	}
	if st, out := e.tap(id, "confirm", "s_computer", code); st != 200 || out["status"] != StatusListed {
		t.Fatalf("confirm: %d %v", st, out)
	}
}

// Invariant: a person who begins a sign-in on one device goes on with it on another of theirs, and nobody else takes it over
// Category: authority
// Attack: another person's tap takes a sign-in over, or a tap takes the place of a signature; or the sign-in left behind is
// finished from the first device, or stays live at the provider
// Refused: 403 and the grant is as it was; the first link's sign-in is revoked, and the first device finishes nothing
func TestASignInGoesOnFromAnotherDeviceOfTheirs(t *testing.T) {
	for _, came := range []bool{false, true} { // whether the first device's sign-in had come back, waiting for its confirm
		e, f := newConnectorFixture(t)
		f.distinct = true
		e.tappers()
		e.kiff.Keys["s_colleague"] = kiff.Me{TenantID: tenant, Subject: "u_cy", DeviceID: "dev_cy", Capabilities: []string{"read", "tools.connect"}}
		v := requestConnector(t, e)
		id, digest := v["id"].(string), map[string]any{"digest": v["digest"]}
		if st, out := e.tap(id, "open", "s_computer", digest); st != 200 {
			t.Fatalf("open: %d %v", st, out)
		}
		first := map[string]string{"confirm": "x"}
		if came {
			first["confirm"] = e.codeOnThePage(f.callback + "&connected_account_id=untrusted&status=ACTIVE")
		}
		g, _ := e.s.loadGrant(context.Background(), tenant, id)
		left := g.Connector.Account
		again := func(session string) (int, map[string]any) {
			g, _ := e.s.loadGrant(context.Background(), tenant, id)
			return e.tap(id, "open", session, map[string]any{"digest": g.Digest})
		}
		if st, _ := again("s_colleague"); st != 403 {
			t.Fatalf("somebody else took the sign-in over: %d", st)
		}
		if st, out := again("s_other_computer"); st != 200 || out["sign_in_url"] == nil {
			t.Fatalf("the same person, on another device (came back: %v): %d %v", came, st, out)
		}
		if !slices.Contains(f.revoked, left) {
			t.Fatalf("the sign-in left behind (%s) is live: revoked %v", left, f.revoked)
		}
		code := map[string]string{"confirm": e.codeOnThePage(f.callback + "&connected_account_id=untrusted&status=ACTIVE")}
		for _, body := range []map[string]string{first, code} {
			if st, _ := e.tap(id, "confirm", "s_computer", body); st != 403 {
				t.Fatalf("the first device finished it: %d", st)
			}
		}
		if st, out := e.tap(id, "confirm", "s_other_computer", code); st != 200 || out["status"] != StatusListed {
			t.Fatalf("confirm: %d %v", st, out)
		}
	}

	// A signature holds its sign-in to the device that made it, as before.
	signed := &Grant{Approval: &Approval{Subject: "u_ana", DeviceID: "dev_phone"}}
	if signed.goesOnElsewhere(Approval{Tap: true, Subject: "u_ana", DeviceID: "dev_mac"}) {
		t.Error("a tap took the place of a signature")
	}
	if nobody := (&Grant{Approval: &Approval{Tap: true, DeviceID: "dev_a"}}); nobody.goesOnElsewhere(Approval{Tap: true, DeviceID: "dev_b"}) {
		t.Error("a tap with no person named was taken over")
	}
}

func TestASignInAtAVendorsOwnServerGoesOnFromAnotherDevice(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	e.tappers()
	e.s.stripeAt = "https://another.example/mcp"
	_, v := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{}}, nil, "k_setup")
	id, digest := v["id"].(string), map[string]any{"digest": v["digest"]}
	if st, out := e.tap(id, "open", "s_computer", digest); st != 200 {
		t.Fatalf("open: %d %v", st, out)
	}
	st, out := e.tap(id, "open", "s_other_computer", digest)
	if st != 200 {
		t.Fatalf("open on another device: %d %v", st, out)
	}
	code := map[string]string{"confirm": e.codeOnThePage(out["sign_in_url"].(string))}
	if st, _ := e.tap(id, "confirm", "s_computer", code); st != 403 {
		t.Fatalf("the first device finished it: %d", st)
	}
	if st, out := e.tap(id, "confirm", "s_other_computer", code); st != 200 || out["status"] != StatusListed {
		t.Fatalf("confirm: %d %v", st, out)
	}
}
