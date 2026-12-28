package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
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

// sealedMark is the mark on g's sealed sign-ins as kept, "" for none.
func (e *browserEnv) sealedMark(g *Grant) string {
	e.t.Helper()
	var rec browserStateRecord
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skBrowserState(g.ID), &rec); err != nil {
		e.t.Fatalf("the sealed sign-ins: %v", err)
	}
	return rec.Read
}

// Sign-ins sealed before the mark was kept (a record with no read) are read
// with as the person's, and what the session seals after says so. Plant:
// readSession taking a record with no read for "none".
func TestSignInsSealedBeforeTheMarkReadAsThePersons(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := context.Background()
	sealed, err := e.s.Sealer.Seal(ctx, []byte(`{"cookies":[{"name":"session","value":"signed-in"}]}`), browserStateBinding(g))
	if err != nil {
		t.Fatal(err)
	}
	// The record as planque wrote it before the mark: sealed, and no read.
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skBrowserState(g.ID), Ver: 1}, struct {
		Sealed []byte `json:"sealed"`
	}{sealed}, store.Cond{NotExists: true}); err != nil {
		t.Fatal(err)
	}
	it, _, _ := e.kv.Get(ctx, tenantPK(tenant), skBrowserState(g.ID))
	if strings.Contains(string(it.Doc), `"read"`) {
		t.Fatalf("the record names a read: %s", it.Doc)
	}
	if mark, _ := readMark(e.rawCall(g, browseOpen, map[string]any{"url": fakes.ShopItem})); mark != readPerson {
		t.Fatalf("a read with sign-ins sealed before the mark: %q", mark)
	}
	if !strings.Contains(string(e.b.States[len(e.b.States)-1]), "signed-in") {
		t.Fatalf("the read didn't start with the sealed sign-ins: %q", e.b.States)
	}
	if got := e.sealedMark(g); got != readPerson {
		t.Fatalf("the seal after it: %q", got)
	}
}

// An open of what may be a sign-in link from the person's mail signs the
// session in as they are: a value in its query, its fragment or a path
// segment of 20 or more characters with no whitespace once decoded (a plain
// token, a JWT, base64), or an open the owner let through when KIFF held it.
// That open, the reads after it and its seal are "person"; a search's words,
// a shorter value or a short path stay "none". A 20-character value with a
// "." or a "%" read "none" while only letters, digits, "-" and "_" counted:
// it reads "person" now. Plants: the floor at 21 characters; the fragment
// not read; path segments not read; the open's mark not carried to its seal.
func TestAnOpenOfASignInLinkIsThePersons(t *testing.T) {
	const login = "/account/login"
	for _, c := range []struct {
		name, at string
		approved bool
		want     string
	}{
		{"a 24-character token", login + "?token=Ab3_x-Z9Ab3_x-Z9Ab3_x-Z9", false, readPerson},
		{"a 20-character token among other parameters", login + "?lang=fr&code=Ab3_x-Z9Ab3_x-Z9Ab3_", false, readPerson},
		{"a token escaped in the query", login + "?t=Ab3%5Fx-Z9Ab3%5Fx-Z9Ab3_", false, readPerson},
		{"a JWT", login + "?token=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.abcDEF123xyz", false, readPerson},
		{"a token in the path", "/magic/Ab3_x-Z9Ab3_x-Z9Ab3_x-Z9Ab3", false, readPerson},
		{"a token in the fragment", login + "#token=Ab3_x-Z9Ab3_x-Z9Ab3_x-Z9", false, readPerson},
		{"an access token in the fragment", login + "#access_token=Ab3_x-Z9Ab3_x-Z9Ab3_x-Z9", false, readPerson},
		{"base64 with its padding", login + "?code=QUJDREVGR0hJSktMTU5PUFFSU1RVVg%3D%3D", false, readPerson},
		{"base64 with + and /", login + "?t=AbC%2BdeF%2FghIjKlMnOpQrStUv", false, readPerson},
		{"a 20-character value with a dot", login + "?token=Ab3_x-Z9Ab._x-Z9Ab3_", false, readPerson},
		{"a 20-character value with a percent sign once decoded", login + "?token=Ab3_x-Z9Ab%25_x-Z9Ab3_", false, readPerson},
		{"an open the owner let through", login, true, readPerson},
		{"a search", login + "?q=hp+305xl", false, readNone},
		{"a 19-character value", login + "?token=Ab3_x-Z9Ab3_x-Z9Ab3", false, readNone},
		{"a 20-character value with a space once decoded", login + "?q=Ab3_x-Z9Ab+_x-Z9Ab3_", false, readNone},
		{"a short path", "/recherche/hp-305xl/", false, readNone},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			u := "https://shop.example" + c.at
			e.b.Pages = map[string]browser.Page{u: {URL: fakes.ShopItem, Title: "Your account", Text: "Signed in as Ana."}}
			var res any
			if c.approved {
				op := "op_browse_open_" + randomSuffix()
				raw := mustJSON(map[string]any{"url": u, IdempotencyArg: op})
				res = e.s.call(context.Background(), g, browseOpen, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browseOpen,
					Sub: g.Request.Agent, Op: op, Args: raw, Approval: "exc_" + op}))
			} else {
				res = e.rawCall(g, browseOpen, map[string]any{"url": u})
			}
			if mark, isErr := readMark(res); mark != c.want || isErr {
				t.Fatalf("the open: %q, want %q: %s", mark, c.want, mustJSON(res))
			}
			if got := e.sealedMark(g); got != c.want {
				t.Fatalf("its seal: %q, want %q", got, c.want)
			}
			if mark, _ := readMark(e.rawCall(g, browseRead, map[string]any{"url": fakes.ShopItem, "text": true})); mark != c.want {
				t.Fatalf("the read after it: %q, want %q", mark, c.want)
			}
		})
	}
}

// A sign-in link signs the session in whichever hosted call opens it: every
// one opens its URL (browser.go's sess.Open), so a browse_read of a token link
// is the person's, its seal too, and the read after it; a plain browse_read
// stays none. Plant: the link rule back on browse_open alone.
func TestAHostedReadOfASignInLinkIsThePersons(t *testing.T) {
	for _, c := range []struct {
		name, at, want string
	}{
		{"a read of a token link", "/account/login?token=Ab3_x-Z9Ab3_x-Z9Ab3_x-Z9", readPerson},
		{"a read of a plain page", "/recherche/hp-305xl/", readNone},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			u := "https://shop.example" + c.at
			e.b.Pages = map[string]browser.Page{u: {URL: fakes.ShopItem, Title: "Your account", Text: "Signed in as Ana."}}
			res := e.rawCall(g, browseRead, map[string]any{"url": u, "text": true})
			if mark, isErr := readMark(res); mark != c.want || isErr {
				t.Fatalf("the read: %q, want %q: %s", mark, c.want, mustJSON(res))
			}
			if got := e.sealedMark(g); got != c.want {
				t.Fatalf("its seal: %q, want %q", got, c.want)
			}
			if mark, _ := readMark(e.rawCall(g, browseRead, map[string]any{"url": fakes.ShopItem, "text": true})); mark != c.want {
				t.Fatalf("the read after it: %q, want %q", mark, c.want)
			}
		})
	}
}

// A product's plain GET carries no cookie, but a sign-in link can still sign
// that one GET in, and its structured data (an order) be the person's: its
// read is the person's, and a plain product page's stays none. Plant: the
// product branch's mark set to none whatever the URL.
func TestAProductReadOfASignInLinkIsThePersons(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Product = true
	g, st, out := e.connectTools(browseOpen, productData)
	if st != 200 {
		t.Fatalf("connect: %d %v", st, out)
	}
	token := productPage + "?token=Ab3_x-Z9Ab3_x-Z9Ab3_x-Z9"
	e.b.Pages = map[string]browser.Page{
		productPage: {URL: productPage, Title: "TV", Product: productRead()},
		token:       {URL: token, Title: "Your order", Product: productRead()},
	}
	for _, c := range []struct{ url, want string }{{token, readPerson}, {productPage, readNone}} {
		if mark, isErr := readMark(e.rawCall(g, productData, map[string]any{"url": c.url})); mark != c.want || isErr {
			t.Fatalf("%s: %q, want %q", c.url, mark, c.want)
		}
	}
}

// An address that doesn't parse can't be read for a token, so signInLink
// counts it as a sign-in link (it fails closed). Through browse_open such an
// address is refused before any page opens, so no session seals with it; this
// pins the branch for any later caller. Plant: false when url.Parse fails.
func TestAnAddressThatDoesntParseCountsAsASignInLink(t *testing.T) {
	for _, raw := range []string{"https://shop.example/account/%zz", "https://shop.example/%", "://no-scheme"} {
		if _, err := url.Parse(raw); err == nil {
			t.Fatalf("%q parses: pick an address url.Parse refuses", raw)
		}
		if !signInLink(raw) {
			t.Fatalf("%q: not read as a sign-in link", raw)
		}
	}
}

// Sign-ins that are the person's stay theirs when a session that read with
// none seals over them (keepSessionState): the seal takes the mark of the
// record it replaces. A call's session can't do it by itself, since it seals
// only over the version it started from, whose mark it read with; a sign-in
// check's reseal does (TestASignInChecksResealStaysThePersons). Plant: the
// carry dropped (only the sealing session's own mark kept).
func TestThePersonsSignInsStayTheirsUnderASealThatReadNone(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	e.ownerSignsIn(g)
	if got := e.sealedMark(g); got != readPerson {
		t.Fatalf("the view's seal: %q", got)
	}
	ctx := context.Background()
	from, _ := e.s.browserStateVersion(ctx, g)
	// A session that read with none ends, sealing over the version it read.
	e.s.keepSessionState(ctx, g, []byte(`{"cookies":[{"name":"session","value":"signed-in"},{"name":"consent","value":"yes"}]}`), &from, false)
	if now, _ := e.s.browserStateVersion(ctx, g); now == from {
		t.Fatal("nothing was sealed: the test proves nothing about a seal")
	}
	if got := e.sealedMark(g); got != readPerson {
		t.Fatalf("the seal over the person's sign-ins: %q", got)
	}
	if mark, _ := readMark(e.rawCall(g, browseOpen, map[string]any{"url": fakes.ShopItem})); mark != readPerson {
		t.Fatalf("the read after it: %q", mark)
	}
}

// The worker is told that what a session begins with is nobody's sign-in only
// where that's so, and only once it takes the word: a start that says nothing
// counts as signed in.
func TestTheWorkerIsToldWhereNobodySignedIn(t *testing.T) {
	for name, c := range map[string]struct {
		record   browserStateRecord
		contract int
		tool     string
		want     bool
	}{
		"nobody signed in":                {browserStateRecord{Read: readNone}, browser.NoSignInContract, browseOpen, true},
		"nobody yet, and a call that may": {browserStateRecord{Read: readNone}, browser.NoSignInContract, browseAct, true},
		"the person's":                    {browserStateRecord{Read: readPerson}, browser.NoSignInContract, browseOpen, false},
		"kept before the mark":            {browserStateRecord{}, browser.NoSignInContract, browseOpen, false},
		"an older worker":                 {browserStateRecord{Read: readNone}, browser.NoSignInContract - 1, browseOpen, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			e.b.Contract = c.contract
			g := e.connect()
			sealed, err := e.s.Sealer.Seal(context.Background(), []byte(`{"cookies":[]}`), browserStateBinding(g))
			if err != nil {
				t.Fatal(err)
			}
			c.record.Sealed = sealed
			if err := putDoc(context.Background(), e.s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skBrowserState(g.ID), Ver: 1}, c.record, store.Cond{}); err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"url": fakes.ShopItem}
			if c.tool == browseAct {
				args = e.addToCart()
			}
			before := len(e.b.StartedNoSignIn)
			e.call(g, c.tool, args)
			if got := e.b.StartedNoSignIn[before:]; len(got) != 1 || got[0] != c.want {
				t.Fatalf("the start said %v, want %v", got, c.want)
			}
		})
	}
}
