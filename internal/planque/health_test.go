package planque

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/seal"
	"github.com/kiff/planque/internal/store"
)

func healthEnv(t *testing.T) (*browserEnv, *Grant) {
	t.Helper()
	e := newBrowserEnv(t)
	return e, e.connect()
}

// signIn seals what the person's own view ended with, signed in at
// shop.example, the sign-in's cookie ending at ends.
func (e *browserEnv) signIn(g *Grant, ends time.Time) {
	e.t.Helper()
	state := fmt.Sprintf(`{"cookies":[{"name":"sid","value":"signed-in","domain":".shop.example","path":"/","expires":%d}]}`, ends.Unix())
	if kept, err := e.s.keepViewState(context.Background(), g, []byte(state), 0, "shop.example"); err != nil || !kept {
		e.t.Fatalf("sign-in not kept: %v %v", kept, err)
	}
}

func (e *browserEnv) health(g *Grant, method string) (int, map[string]any) {
	e.t.Helper()
	return e.do(method, "/v1/accounts/"+tenant+"/grants/"+g.ID+"/health", nil, nil, "k_setup")
}

// says reads shop.example's answer: its verdict, and whether a sign-in was
// kept there ("true", "false", or "<nil>" when it can't be told).
func (e *browserEnv) says(g *Grant, method string) string {
	e.t.Helper()
	st, out := e.health(g, method)
	if st != 200 {
		e.t.Fatalf("%s: %d %v", method, st, out)
	}
	site := siteOf(e.t, out)
	return fmt.Sprintf("%v %v", site["verdict"], site["kept"])
}

func siteOf(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	sites, _ := out["sites"].([]any)
	if len(sites) != 1 {
		t.Fatalf("sites: %v", out)
	}
	return sites[0].(map[string]any)
}

// stopClock stops planque's clock there, its permits' too.
func (e *browserEnv) stopClock(when time.Time) {
	e.t.Helper()
	e.t.Cleanup(e.clock(func() time.Time { return when }))
}

// opens has the taf open the item page at planque's own hour.
func (e *browserEnv) opens(g *Grant) {
	e.t.Helper()
	if _, sc := e.callOn(g, "", "", e.s.now(), browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		e.t.Fatalf("open: %v", sc)
	}
}

// sendsToSignIn has the shop answer u with its sign-in page, or as itself.
func (e *browserEnv) sendsToSignIn(u string, on bool) {
	e.b.Pages = nil
	if on {
		e.b.Pages = map[string]browser.Page{u: {URL: fakes.ShopLogin, Title: "Sign in", Fields: []browser.Field{{Ref: "pass", Label: "Password", Kind: "password"}}}}
	}
}

// Where nobody signed in there's nothing to sign in to again: the answer
// says so and holds nothing, before any page was opened, after a taf read
// one, and where the site sent the taf to its sign-in.
func TestASiteNobodySignedInToHoldsNothing(t *testing.T) {
	e, g := healthEnv(t)
	for _, when := range []string{"before", "after a read", "sent to its sign-in"} {
		for _, method := range []string{"GET", "POST"} {
			if got := e.says(g, method); got != "unknown false" {
				t.Fatalf("%s, %s: %s", when, method, got)
			}
		}
		e.sendsToSignIn(fakes.ShopItem, when == "after a read")
		e.opens(g)
	}
}

// The person signs in, by their own view or by a step handed to them, and
// the site reads signed in from then on, with when, and with the end the
// site set. The answer carries no cookie's name or value, and opens no
// sealed sign-in.
func TestAPersonsSignInIsSaidWithItsEnd(t *testing.T) {
	e, g := healthEnv(t)
	e.ownerSignsIn(g)
	if got := e.says(g, "GET"); got != "signed_in true" {
		t.Fatalf("after their own view: %s", got)
	}
	ends := time.Now().Add(20 * 24 * time.Hour).Truncate(time.Second).UTC()
	e.signIn(g, ends)
	opens := 0
	e.s.Sealer = countingSealer{e.s.Sealer, &opens}
	for _, method := range []string{"GET", "POST"} {
		_, out := e.health(g, method)
		site := siteOf(t, out)
		if site["verdict"] != "signed_in" || site["checked_at"] == nil || site["expires_at"] != ends.Format(time.RFC3339) {
			t.Fatalf("%s: %v", method, out)
		}
		for _, v := range []string{"signed-in", "sid"} {
			if strings.Contains(fmt.Sprint(out), v) {
				t.Fatalf("the answer carries %q: %v", v, out)
			}
		}
	}
	if opens != 0 {
		t.Fatalf("an answer opened the sealed sign-in %d times", opens)
	}
}

// A step handed over on a page that asks for a password is a sign-in once
// the person ends it on one that doesn't; any other step says nothing.
func TestAHandedStepIsASignInOnlyFromASignInPage(t *testing.T) {
	for _, c := range []struct {
		url, want string
		signs     bool
	}{{fakes.ShopLogin, "signed_in true", true}, {fakes.ShopLogin, "unknown <nil>", false}, {fakes.ShopItem, "unknown <nil>", false}} {
		e, g := newHandEnv(t)
		// The site already left a cookie, so only the step can say more.
		e.s.keepSessionState(context.Background(), g, []byte(`{"cookies":[{"name":"pref","value":"x","domain":"shop.example"}]}`), nil, true, "")
		_, sc := e.call(g, browseHand, map[string]any{"url": c.url, "words": "Do this step, then tap Done"})
		hand, _ := sc["hand"].(string)
		_, v := e.handView(g, hand, "view")
		viewURL, _ := v["view"].(string)
		if c.signs {
			for _, in := range []map[string]any{{"kind": "type", "text": "hunter2"}, {"kind": "key", "key": "Enter"}} {
				if st, _, raw := e.view("POST", viewURL+"/input", in); st != 200 {
					t.Fatalf("input: %d %s", st, raw)
				}
			}
		}
		if st, _, raw := e.view("POST", viewURL+"/done", nil); st != 200 {
			t.Fatalf("done: %d %s", st, raw)
		}
		if got := e.says(g, "GET"); got != c.want {
			t.Fatalf("%s, signed in %v: %s, want %s", c.url, c.signs, got, c.want)
		}
	}
}

// A page the taf opens for its job is sent to the site's sign-in: signed
// out, with when. It holds firings for a day; then one goes, and nobody
// knows until a page says so again. A new sign-in ends it at once.
func TestAPageSentToTheSignInSaysSignedOut(t *testing.T) {
	e, g := healthEnv(t)
	at := time.Now().Truncate(time.Second)
	e.stopClock(at)
	e.signIn(g, at.Add(90*24*time.Hour))
	e.opens(g)
	if got := e.says(g, "POST"); got != "signed_in true" {
		t.Fatalf("a page that opens as it was asked: %s", got)
	}
	sent := at.Add(time.Minute)
	e.stopClock(sent)
	e.sendsToSignIn(fakes.ShopItem, true)
	e.opens(g)
	_, out := e.health(g, "GET")
	if site := siteOf(t, out); site["verdict"] != "signed_out" || site["checked_at"] != sent.UTC().Format(time.RFC3339) {
		t.Fatalf("sent to its sign-in: %v", out)
	}
	e.stopClock(sent.Add(healthHold - time.Second))
	if got := e.says(g, "POST"); got != "signed_out true" {
		t.Fatalf("within the day: %s", got)
	}
	// Reading never lets a firing go; the firing after a day does.
	e.stopClock(sent.Add(healthHold))
	for range 2 {
		if got := e.says(g, "GET"); got != "signed_out true" {
			t.Fatalf("a read after the day: %s", got)
		}
	}
	for _, method := range []string{"POST", "GET", "POST"} {
		if got := e.says(g, method); got != "unknown true" {
			t.Fatalf("after the day, %s: %s", method, got)
		}
	}
	e.opens(g)
	if got := e.says(g, "POST"); got != "signed_out true" {
		t.Fatalf("sent there again: %s", got)
	}
	e.stopClock(sent.Add(healthHold + time.Minute))
	e.signIn(g, at.Add(90*24*time.Hour))
	if got := e.says(g, "POST"); got != "signed_in true" {
		t.Fatalf("after a new sign-in: %s", got)
	}
}

// A firing is held only once KIFF has taken the news for the people who see
// the taf: which site, once for each end, however it was seen to end. Where
// KIFF doesn't take it the firing goes, and the next one tells it again. A
// read tells nobody.
func TestAFiringIsHeldOnlyOnceItsPersonIsTold(t *testing.T) {
	for name, end := range map[string]func(e *browserEnv, g *Grant, at time.Time){
		"a page sent to the sign-in": func(e *browserEnv, g *Grant, at time.Time) {
			e.signIn(g, at.Add(90*24*time.Hour))
			e.stopClock(at.Add(time.Hour))
			e.sendsToSignIn(fakes.ShopItem, true)
			e.opens(g)
		},
		"its cookies' end": func(e *browserEnv, g *Grant, at time.Time) {
			e.signIn(g, at.Add(time.Hour))
			e.stopClock(at.Add(time.Hour))
		},
	} {
		e, g := healthEnv(t)
		at := time.Now().Truncate(time.Second)
		e.stopClock(at)
		end(e, g, at)
		if got := e.says(g, "GET"); got != "signed_out true" || len(e.kiff.SignedOutSeen()) != 0 {
			t.Fatalf("%s, a read: %s, %v", name, got, e.kiff.SignedOutSeen())
		}
		e.kiff.SetSignedOutDown(true)
		if got := e.says(g, "POST"); got != "unknown true" {
			t.Fatalf("%s, held with nobody told: %s", name, got)
		}
		e.kiff.SetSignedOutDown(false)
		for range 2 {
			if got := e.says(g, "POST"); got != "signed_out true" {
				t.Fatalf("%s, told: %s", name, got)
			}
		}
		want := kiff.SignedOut{Grant: g.ID, Agent: g.Request.Agent, Vendor: "shop.example", Reason: siteSignedOut, SignedOutAt: at.Add(time.Hour).UTC().Format(time.RFC3339)}
		if got := e.kiff.SignedOutSeen(); len(got) != 1 || got[0] != want {
			t.Fatalf("%s, KIFF was told %v, want %v once", name, got, want)
		}
		// The next end is news again.
		e.signIn(g, at.Add(2*time.Hour))
		e.stopClock(at.Add(3 * time.Hour))
		if got := e.says(g, "POST"); got != "signed_out true" || len(e.kiff.SignedOutSeen()) != 2 {
			t.Fatalf("%s, its next end: %s, %v", name, got, e.kiff.SignedOutSeen())
		}
		// Of several sites, the one that ended it is named.
		two := *g
		two.ID, two.Request.Browser = "grt_two", &BrowserRequest{Sites: []string{"shop.example", "bank.example"}}
		if !e.s.heldIsTold(context.Background(), &two, "bank.example", at) || e.kiff.SignedOutSeen()[2].Vendor != "bank.example" {
			t.Fatalf("%s, one site of two: %v", name, e.kiff.SignedOutSeen())
		}
	}
}

// What says that a site sent a taf to its sign-in, on two unrelated sites:
// another page than the one asked for, with a password field on it.
func TestWhatSendsATafToASignIn(t *testing.T) {
	password := []browser.Field{{Kind: "text"}, {Kind: "password"}}
	for _, c := range []struct {
		asked, landed string
		fields        []browser.Field
		want          bool
	}{
		{"https://shop.example/orders", "https://shop.example/login?next=/orders", password, true},
		{"https://bank.example/a/statements/", "https://id.bank.example/start", password, true},
		// The page asked for, whatever it holds.
		{"https://shop.example/orders", "https://shop.example/orders", password, false},
		{"https://shop.example/orders", "https://shop.example/orders/", password, false},
		{"https://shop.example/orders", "https://www.shop.example/es/orders", password, false},
		// A front page moves by language, and often holds a sign-in box.
		{"https://bank.example/", "https://bank.example/en/home", password, false},
		{"https://bank.example", "https://bank.example/en/home", password, false},
		// Another page, but nothing asks for a password.
		{"https://shop.example/orders", "https://shop.example/basket", []browser.Field{{Kind: "email"}}, false},
	} {
		if got := sentToSignIn(c.asked, browser.Page{URL: c.landed, Fields: c.fields}); got != c.want {
			t.Errorf("%s → %s: %v", c.asked, c.landed, got)
		}
	}
}

// A page asked for on one of a connection's sites, and answered by another
// one's sign-in, says nothing of either: the first may use the second's, and
// the person may still be signed in to both. Only the site that was asked and
// answered with its own sign-in is noted.
func TestAnotherSitesSignInSaysNothingOfEither(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connectSites("shop.example", "school.example")
	signIn := browser.Page{URL: "https://id.school.example/start", Fields: []browser.Field{{Kind: "password"}}}
	for _, c := range []struct {
		asked string
		want  int
	}{
		{"https://shop.example/orders", 0},
		{"https://school.example/timetable", 1},
	} {
		e.s.noteSentToSignIn(context.Background(), g, c.asked, signIn)
		items, err := e.s.KV.Query(context.Background(), tenantPK(tenant), "HEALTH#"+g.ID+"#")
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != c.want {
			t.Fatalf("asked for %s, sent to %s: %d noted, want %d", c.asked, signIn.URL, len(items), c.want)
		}
	}
}

// A sign-in has ended once each cookie the site keeps has passed its end, or
// once a session ends with none of them left. One session cookie among them
// has no end anybody can say.
func TestASignInEndsAsItsSiteSetIt(t *testing.T) {
	e, g := healthEnv(t)
	at := time.Now().Truncate(time.Second)
	e.stopClock(at)
	e.signIn(g, at.Add(48*time.Hour))
	e.stopClock(at.Add(48 * time.Hour))
	for _, method := range []string{"GET", "POST"} {
		if got := e.says(g, method); got != "signed_out true" {
			t.Fatalf("past its end, %s: %s", method, got)
		}
	}
	// A day later a firing goes, and the read still says that it ended.
	e.stopClock(at.Add(73 * time.Hour))
	if post, get := e.says(g, "POST"), e.says(g, "GET"); post != "unknown true" || get != "signed_out true" {
		t.Fatalf("a day past its end: %s, %s", post, get)
	}

	// Cookies the site gives anybody who comes by sign nobody in.
	e.s.keepBrowserState(context.Background(), g, []byte(fmt.Sprintf(`{"cookies":[{"name":"visit","value":"y","domain":"shop.example","expires":%d}]}`, at.Add(900*time.Hour).Unix())), nil)
	if got := e.says(g, "GET"); got != "signed_out true" {
		t.Fatalf("a visit after its end: %s", got)
	}
	e.signIn(g, at.Add(900*time.Hour))
	if got := e.says(g, "GET"); got != "signed_in true" {
		t.Fatalf("the person signed in again: %s", got)
	}

	e, g = healthEnv(t)
	e.signIn(g, at.Add(48*time.Hour))
	e.s.keepBrowserState(context.Background(), g, []byte(`{"cookies":[{"name":"x","value":"y","domain":"other.example"}]}`), nil)
	if got := e.says(g, "GET"); got != "signed_out true" {
		t.Fatalf("its cookies gone: %s", got)
	}

	e, g = healthEnv(t)
	state := fmt.Sprintf(`{"cookies":[{"domain":"shop.example","expires":%d},{"domain":"shop.example","expires":-1}]}`, time.Now().Add(-time.Hour).Unix())
	if _, err := e.s.keepViewState(context.Background(), g, []byte(state), 0, "shop.example"); err != nil {
		t.Fatal(err)
	}
	if got := e.says(g, "GET"); got != "signed_in true" {
		t.Fatalf("a session cookie holds yet: %s", got)
	}
}

// A site's cookies are its own, its parent's and its subdomains'; another
// site's never count, nor one whose name only ends alike.
func TestASitesCookiesAreItsOwn(t *testing.T) {
	state := `{"cookies":[{"domain":".shop.example","expires":2000},{"domain":"id.shop.example","expires":3000},{"domain":"other.example","expires":9000},{"domain":"myshop.example","expires":9000}]}`
	for site, want := range map[string]int64{"shop.example": 3000, "www.shop.example": 2000} {
		if is := siteCookies([]byte(state), site); !is.Cookies || is.Session || is.EndsAt.Unix() != want {
			t.Fatalf("%s: %+v", site, is)
		}
	}
	if is := siteCookies([]byte(state), "bank.example"); is.Cookies {
		t.Fatalf("no cookie of it: %+v", is)
	}
}

// A state sealed before this was kept says nothing either way, until a
// session ends or the person signs in again.
func TestAStateSealedBeforeSaysNothing(t *testing.T) {
	e, g := healthEnv(t)
	e.signIn(g, time.Now().Add(48*time.Hour))
	var rec browserStateRecord
	it, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skBrowserState(g.ID), &rec)
	if err != nil {
		t.Fatal(err)
	}
	rec.Sites = nil
	if err := putDoc(context.Background(), e.s.KV, it, rec, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if got := e.says(g, "POST"); got != "unknown <nil>" {
		t.Fatalf("before it was kept: %s", got)
	}
	e.signIn(g, time.Now().Add(48*time.Hour))
	if got := e.says(g, "POST"); got != "signed_in true" {
		t.Fatalf("after a sign-in: %s", got)
	}
}

// Deleted sign-ins leave none to speak of, and what was seen of them goes
// with the connection.
func TestASignInsHealthGoesWithIt(t *testing.T) {
	e, g := healthEnv(t)
	e.signIn(g, time.Now().Add(48*time.Hour))
	e.sendsToSignIn(fakes.ShopItem, true)
	e.opens(g)
	kept := func() int {
		items, err := e.s.KV.Query(context.Background(), tenantPK(tenant), "HEALTH#"+g.ID+"#")
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	if kept() != 1 {
		t.Fatalf("kept: %d", kept())
	}
	if err := e.s.wipeBrowserState(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	if got := e.says(g, "GET"); got != "unknown false" {
		t.Fatalf("after the sign-ins were deleted: %s", got)
	}
	e.s.dropBrowser(context.Background(), g)
	if kept() != 0 {
		t.Fatalf("left after the connection went: %d", kept())
	}
}

// What one connection saw of a site says nothing of another's on the same
// site.
func TestASignInsHealthIsItsConnectionsOwn(t *testing.T) {
	e, g := healthEnv(t)
	other := e.connect()
	if other.ID == g.ID {
		t.Fatal("one connection twice: the test proves nothing")
	}
	e.signIn(g, time.Now().Add(48*time.Hour))
	if got := e.says(other, "GET"); got != "unknown false" {
		t.Fatalf("the other connection, one signed in: %s", got)
	}
	e.signIn(other, time.Now().Add(48*time.Hour))
	e.sendsToSignIn(fakes.ShopItem, true)
	e.opens(g)
	if mine, theirs := e.says(g, "GET"), e.says(other, "GET"); mine != "signed_out true" || theirs != "signed_in true" {
		t.Fatalf("one sent to its sign-in: %s, the other %s", mine, theirs)
	}
}

// Only with the account's key, and only on an account the hosted browser is
// offered to.
func TestASignInCheckIsTheAccountsOwnOnAnOfferedBrowser(t *testing.T) {
	e, g := healthEnv(t)
	if st, _ := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/health", nil, nil, ""); st == 200 {
		t.Fatal("answered with no key")
	}
	e.s.BrowserOffer.All, e.s.BrowserOffer.Tenants = false, nil
	if st, _ := e.health(g, "POST"); st != 403 {
		t.Fatalf("not offered: %d", st)
	}
}

// A connection's sign-in health is for its own taf, with its own key, or the
// agent that asked for it: neither another account's key nor another taf of
// the same account learns it.
func TestOnlyTheConnectionsTafOrItsAskerLearnsTheHealth(t *testing.T) {
	e, g := healthEnv(t)
	e.signIn(g, time.Now().Add(48*time.Hour))
	other := e.kiff.Keys["k_taf"]
	other.AgentID = "agt_another_taf"
	e.kiff.Keys["k_taf2"] = other
	for _, method := range []string{"GET", "POST"} {
		for key, want := range map[string]int{"k_taf": 200, "k_setup": 200, "k_taf2": 403} {
			if st, _ := e.do(method, "/v1/accounts/"+tenant+"/grants/"+g.ID+"/health", nil, nil, key); st != want {
				t.Fatalf("%s with %s: %d, want %d", method, key, st, want)
			}
		}
		if st, _ := e.do(method, "/v1/accounts/"+tenant+"/grants/"+g.ID+"/health", nil, nil, "k_other"); st == 200 {
			t.Fatalf("%s: another account's key learned it", method)
		}
	}
}

// A person's own session on the account (no agent) reads a connection's
// sign-in health, for what the owner sees in the apps, and asks for no run.
func TestAPersonsSessionReadsTheSignInHealth(t *testing.T) {
	e, g := healthEnv(t)
	e.signIn(g, time.Now().Add(48*time.Hour))
	e.kiff.Keys["s_owner"] = kiff.Me{TenantID: tenant, DeviceSession: true, DevicePlatform: "ios", DeviceID: "dev_phone", Capabilities: []string{"read"}}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/health", nil, nil, "s_owner"); st != 200 || siteOf(t, out)["verdict"] != "signed_in" {
		t.Fatalf("the owner's session read: %d %v", st, out)
	}
	if st, _ := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/health", nil, nil, "s_owner"); st != 403 {
		t.Fatalf("the owner's session asked for a run: %d", st)
	}
	e.kiff.Keys["s_elsewhere"] = kiff.Me{TenantID: "tnt_other", DeviceSession: true, DevicePlatform: "ios", DeviceID: "dev_x", Capabilities: []string{"read"}}
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/health", nil, nil, "s_elsewhere"); st == 200 {
		t.Fatal("another account's session read it")
	}
}

// countingSealer counts what's opened, for a test that an answer from what's
// kept opens nothing.
type countingSealer struct {
	seal.Sealer
	opens *int
}

func (c countingSealer) Open(ctx context.Context, sealed []byte, binding map[string]string) ([]byte, error) {
	*c.opens++
	return c.Sealer.Open(ctx, sealed, binding)
}
