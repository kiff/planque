package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/permit"
)

// Which session a browser page was read with (read_session.go): planque's own
// mark on each browser result's _meta, for the agents runtime's provenance.
// Each test names its plant: the change that makes it fail.

// rawCall is call, answering the result as the relay sends it.
func (e *browserEnv) rawCall(g *Grant, tool string, args map[string]any) any {
	e.t.Helper()
	op := "op_" + strings.ToLower(tool) + "_" + randomSuffix()
	args[IdempotencyArg] = op
	raw := mustJSON(args)
	return e.s.call(context.Background(), g, tool, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: tool, Sub: g.Request.Agent, Op: op, Args: raw, Run: e.run}))
}

// readMark is the session res's _meta says the page was read with, "" for
// none, and whether res is an error.
func readMark(res any) (string, bool) {
	var m struct {
		IsError bool `json:"isError"`
		Meta    map[string]struct {
			Session string `json:"session"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(mustJSON(res), &m)
	return m.Meta[metaRead].Session, m.IsError
}

// The hosted browser with no sign-in of the person's reads a site's public
// pages: "none", on the first call and on every one after it, though each
// session's cookies are sealed for the next (a plain session's are). Plant:
// a read always "person", or no mark on a hosted read.
func TestAHostedReadWithNoSignInSaysNoSession(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	for i, call := range []struct {
		tool string
		args map[string]any
	}{
		{browseOpen, map[string]any{"url": fakes.ShopItem}},
		{browseRead, map[string]any{"url": fakes.ShopItem, "text": true}},
		{browseCheckout, map[string]any{"url": fakes.ShopCheckout}},
	} {
		res := e.rawCall(g, call.tool, call.args)
		if mark, isErr := readMark(res); mark != readNone || isErr {
			t.Fatalf("%d %s: marked %q (error %v): %s", i, call.tool, mark, isErr, mustJSON(res))
		}
	}
	// The sessions' cookies are kept, sealed, and say they're no one's.
	if held, _ := e.s.holdsBrowserState(context.Background(), g); !held {
		t.Fatal("the sessions' state wasn't sealed: the test proves nothing about one")
	}
}

// The owner signs in at the site in their own sign-in view: the taf's next
// reads are with their session, "person", until the sign-ins are deleted.
// Plant: keepViewState sealing as "none"; a hosted read always "none".
func TestAHostedReadWithTheOwnersSignInSaysPerson(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	if mark, _ := readMark(e.rawCall(g, browseOpen, map[string]any{"url": fakes.ShopItem})); mark != readNone {
		t.Fatalf("before the sign-in: %q", mark)
	}
	e.ownerSignsIn(g)
	for _, tool := range []string{browseOpen, browseRead, browseOpen} {
		args := map[string]any{"url": fakes.ShopItem}
		if tool == browseRead {
			args["text"] = true
		}
		res := e.rawCall(g, tool, args)
		if mark, isErr := readMark(res); mark != readPerson || isErr {
			t.Fatalf("%s after the sign-in: %q: %s", tool, mark, mustJSON(res))
		}
	}
	if !strings.Contains(string(e.b.States[len(e.b.States)-1]), "signed-in") {
		t.Fatalf("the read didn't start with the sign-in: %q", e.b.States)
	}
	// Deleted (a Disconnect's, a payment page's): signed out again.
	if err := e.s.wipeBrowserState(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	if mark, _ := readMark(e.rawCall(g, browseOpen, map[string]any{"url": fakes.ShopItem})); mark != readNone {
		t.Fatalf("after the sign-ins were deleted: %q", mark)
	}
}

// ownerSignsIn is the owner signing in at the shop in their own sign-in view,
// and tapping Done.
func (e *browserEnv) ownerSignsIn(g *Grant) {
	e.t.Helper()
	st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin})
	if st != 200 {
		e.t.Fatalf("start: %d %v", st, out)
	}
	viewURL := out["view"].(string)
	for _, in := range []map[string]any{{"kind": "tap", "x": 100, "y": 200}, {"kind": "type", "text": "hunter2"}, {"kind": "key", "key": "Enter"}} {
		if st, _, raw := e.view("POST", viewURL+"/input", in); st != 200 {
			e.t.Fatalf("input %v: %d %s", in, st, raw)
		}
	}
	if st, _, raw := e.view("POST", viewURL+"/done", nil); st != 200 {
		e.t.Fatalf("done: %d %s", st, raw)
	}
}

// A sign-in check reseals the cookies its visit rotated (health.go): the
// sign-in it reseals is still the person's. Plant: a reseal that doesn't
// carry the mark of the record it replaces.
func TestASignInChecksResealStaysThePersons(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.HealthPages = map[string]HealthPage{"shop.example": {URL: "https://shop.example/account", Shows: "Signed in as"}}
	g := e.connect()
	e.ownerSignsIn(g)
	before, _ := e.s.browserStateVersion(context.Background(), g)
	if st, out := e.health(g, "POST"); st != 200 || siteOf(t, out)["verdict"] != "signed_in" {
		t.Fatalf("the check: %d %v", st, out)
	}
	if after, _ := e.s.browserStateVersion(context.Background(), g); after == before {
		t.Fatal("the check resealed nothing: the test proves nothing about a reseal")
	}
	if mark, _ := readMark(e.rawCall(g, browseOpen, map[string]any{"url": fakes.ShopItem})); mark != readPerson {
		t.Fatalf("the read after the check: %q", mark)
	}
}

// A step handed to the person (they sign in in the hosted view): its answer's
// page and the taf's next reads are theirs. Plant: the hand-over's Done
// sealing without the mark.
func TestAHandedStepsSessionIsThePersons(t *testing.T) {
	e, g := newHandEnv(t)
	_, sc := e.call(g, browseHand, map[string]any{"url": fakes.ShopLogin, "words": "Sign in here, then tap Done"})
	hand, _ := sc["hand"].(string)
	_, v := e.handView(g, hand, "view")
	viewURL, _ := v["view"].(string)
	for _, in := range []map[string]any{{"kind": "type", "text": "hunter2"}, {"kind": "key", "key": "Enter"}} {
		if st, _, raw := e.view("POST", viewURL+"/input", in); st != 200 {
			t.Fatalf("input %v: %d %s", in, st, raw)
		}
	}
	if st, _, raw := e.view("POST", viewURL+"/done", nil); st != 200 {
		t.Fatalf("done: %d %s", st, raw)
	}
	if mark, _ := readMark(e.rawCall(g, browseHandResult, map[string]any{"hand": hand})); mark != readPerson {
		t.Fatalf("the hand-over's answer: %q", mark)
	}
	if mark, _ := readMark(e.rawCall(g, browseOpen, map[string]any{"url": fakes.ShopItem})); mark != readPerson {
		t.Fatalf("the read after the person's step: %q", mark)
	}
}

// The taf's own act can sign the session in (a form it fills and submits):
// the act's page, and every read after it with what its session kept, are
// "person". Plant: an act read with the session's mark as it started.
func TestAnActsSessionIsThePersons(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	res := e.rawCall(g, browseAct, map[string]any{"url": fakes.ShopLogin, "read": e.b.ReadOf(fakes.ShopLogin), "steps": []map[string]any{{"fill": "user", "value": "ana@example.com", "label": "Email"}, {"click": "signin", "label": "Sign in", "submits": true}}})
	if mark, isErr := readMark(res); mark != readPerson || isErr {
		t.Fatalf("the act: %q: %s", mark, mustJSON(res))
	}
	if mark, _ := readMark(e.rawCall(g, browseOpen, map[string]any{"url": fakes.ShopItem})); mark != readPerson {
		t.Fatalf("the read after it: %q", mark)
	}
}

// A run's calls share one session (browser_run.go): the call that resumes it
// reads with what the run's calls left it, signed out until an act. Plant:
// keepRun keeping no mark (a resumed session read as one kept before it).
func TestARunsSessionKeepsItsMark(t *testing.T) {
	e, g := newHandEnv(t)
	at := time.Now()
	call := func(i int, tool string, args map[string]any, want string) {
		t.Helper()
		op := "op_" + strings.ToLower(tool) + "_" + randomSuffix()
		args[IdempotencyArg] = op
		raw := mustJSON(args)
		when := at.Add(time.Duration(i) * time.Minute)
		e.s.Now = func() time.Time { return when }
		e.s.Permits.Now = e.s.Now
		defer func() { e.s.Now, e.s.Permits.Now = nil, nil }()
		res := e.s.call(context.Background(), g, tool, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: tool,
			Sub: g.Request.Agent, Op: op, Args: raw, Run: "run_a", IssuedAt: when}))
		if mark, isErr := readMark(res); mark != want || isErr {
			t.Fatalf("call %d (%s): %q, want %q: %s", i, tool, mark, want, mustJSON(res))
		}
	}
	call(0, browseOpen, map[string]any{"url": fakes.ShopItem}, readNone)
	call(1, browseOpen, map[string]any{"url": fakes.ShopItem}, readNone)
	if e.b.Sessions != 1 {
		t.Fatalf("the run's second call didn't resume its session: %d started", e.b.Sessions)
	}
	call(2, browseAct, e.addToCart(), readPerson)
	call(3, browseOpen, map[string]any{"url": fakes.ShopItem}, readPerson)
	if e.b.Sessions != 1 {
		t.Fatalf("the run's calls didn't share one session: %d started", e.b.Sessions)
	}
}

// What planque can't tell reads as the person's: sign-ins sealed, or a run's
// session kept, before the mark was. Plant: either read as "none".
func TestWhatCantBeToldReadsAsThePersons(t *testing.T) {
	if got := (browserStateRecord{Sealed: []byte("x")}).readSession(); got != readPerson {
		t.Errorf("sign-ins sealed before the mark: %q", got)
	}
	if got := (browserStateRecord{WipedAt: 3}).readSession(); got != readNone {
		t.Errorf("a wiped record: %q", got)
	}
	if got := (&runKeep{Session: "s1"}).readSession(); got != readPerson {
		t.Errorf("a run kept before the mark: %q", got)
	}
}

// The owner's own Chrome is signed in as they are: "person". Plant: the
// extension's calls left unmarked, or marked as the hosted browser's.
func TestAReadInTheOwnersChromeSaysPerson(t *testing.T) {
	c := newChromeRig(t)
	g := c.grant(t)
	c.answer = func(step map[string]any) (bool, map[string]any, string) {
		return true, plainPage("rd_1"), ""
	}
	c.online(t)
	res := c.rawCall(g, browseOpen, map[string]any{"url": "https://shop.example/"})
	if mark, isErr := readMark(res); mark != readPerson || isErr {
		t.Fatalf("the owner's Chrome: %q: %s", mark, mustJSON(res))
	}
}

// The mark is planque's: a call can't set it. A _meta or a session among the
// arguments is refused before any page, and says no session; a _meta on the
// tools/call itself is never read, and the result says the session planque
// read with. Plant: the mark read from the call.
func TestACallCantSetItsOwnMark(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	for _, args := range []map[string]any{
		{"url": fakes.ShopItem, "_meta": map[string]any{metaRead: map[string]any{"session": readPerson}}},
		{"url": fakes.ShopItem, "session": readPerson},
	} {
		res := e.rawCall(g, browseOpen, args)
		if mark, isErr := readMark(res); mark != "" || !isErr {
			t.Fatalf("arguments %v: marked %q (error %v): %s", args, mark, isErr, mustJSON(res))
		}
	}
	// At the relay, as KIFF's gateway sends it, with a _meta of its own.
	conn, ok := e.kiff.Connection(tenant, browseOpen)
	if !ok {
		t.Fatal("browse_open isn't connected at KIFF")
	}
	op := "op_meta_" + randomSuffix()
	args := mustJSON(map[string]any{"url": fakes.ShopItem, IdempotencyArg: op})
	body := mustJSON(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": browseOpen, "arguments": json.RawMessage(args),
		"_meta": map[string]any{metaRead: map[string]any{"session": readPerson}}}})
	req, _ := http.NewRequest("POST", conn.URL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+conn.Credential)
	req.Header.Set(permit.Header, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browseOpen, Sub: g.Request.Agent, Op: op, Args: args}))
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var msg struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil || len(msg.Result) == 0 {
		t.Fatalf("the relay's answer: %d %s", resp.StatusCode, raw)
	}
	if mark, isErr := readMark(msg.Result); mark != readNone || isErr {
		t.Fatalf("the relay's answer is marked %q (error %v): %s", mark, isErr, msg.Result)
	}
}
