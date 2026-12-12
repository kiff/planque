package planque

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// signedInView is the owner's own view, signed in at the shop and that
// sign-in sealed for the grant, then a second view opened from it.
func (e *browserEnv) signedInView(g *Grant) string {
	e.t.Helper()
	st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin})
	if st != 200 {
		e.t.Fatalf("start: %d %v", st, out)
	}
	first := out["view"].(string)
	for _, in := range []map[string]any{{"kind": "type", "text": "hunter2"}, {"kind": "key", "key": "Enter"}} {
		if st, _, raw := e.view("POST", first+"/input", in); st != 200 {
			e.t.Fatalf("input %v: %d %s", in, st, raw)
		}
	}
	if st, _, raw := e.view("POST", first+"/done", nil); st != 200 {
		e.t.Fatalf("done: %d %s", st, raw)
	}
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skBrowserState(g.ID)); !ok {
		e.t.Fatal("the sign-in wasn't sealed")
	}
	st, out = e.startView(g.ID, map[string]any{"url": fakes.ShopCart})
	if st != 200 {
		e.t.Fatalf("second start: %d %v", st, out)
	}
	return out["view"].(string)
}

// 1. The owner pays in their own view: on the checkout their taps go, the
// taf's calls wait, nothing they type reaches the page, the grant's sealed
// sign-ins go at the first payment page, and Done seals nothing, so the
// taf's next session starts signed out. The log says so, with no secret.
func TestTheOwnerPaysInTheirOwnViewAndTheSiteIsForgotten(t *testing.T) {
	e := newBrowserEnv(t)
	var logs bytes.Buffer
	// No timestamps: a nanosecond reading holds "4242" now and then
	// (13:50:19.842426562), and the log is searched for any "4242" below.
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: dropTime}))
	g := e.connect()
	viewURL := e.signedInView(g)

	// To the checkout, on the grant's own site: the view stays the owner's.
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopCheckout}); st != 200 {
		t.Fatalf("go to the checkout: %d %s", st, raw)
	}
	if st, _, raw := e.view("POST", viewURL+"/frame", nil); st != 200 || !strings.Contains(string(raw), "JPEG "+fakes.ShopCheckout) {
		t.Fatalf("a frame of the checkout: %d %s", st, raw)
	}
	// The first payment page deleted the grant's sealed sign-ins.
	if held, _ := e.s.holdsBrowserState(context.Background(), g); held {
		t.Fatal("the sealed sign-in outlived the payment page")
	}
	// The taf waits: its calls are refused while the owner has the view.
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != CodeSigningIn {
		t.Fatalf("a taf's call during the owner's checkout: %s", out)
	}
	if out, sc := e.call(g, browseAct, map[string]any{"url": fakes.ShopCheckout, "read": e.b.ReadOf(fakes.ShopCheckout), "steps": []map[string]any{{"click": "place"}}}); code(sc) != CodeSigningIn {
		t.Fatalf("a taf's place-order during the owner's checkout: %s", out)
	}
	// Nothing typed reaches a page that takes a payment: a card, a code, a
	// name alike. A tap, Enter and a scroll still go.
	inputs := len(e.b.Inputs)
	for _, text := range []string{"4242 4242 4242 4242", "123", "Carol Owner"} {
		if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "type", "text": text}); st != 409 || !strings.Contains(string(raw), "never types card details") {
			t.Fatalf("typing %q on the checkout: %d %s", text, st, raw)
		}
	}
	for _, in := range []map[string]any{{"kind": "tap", "x": 300, "y": 400}, {"kind": "key", "key": "Enter"}, {"kind": "scroll", "x": 300, "y": 400, "delta_y": 200}} {
		if st, _, raw := e.view("POST", viewURL+"/input", in); st != 200 {
			t.Fatalf("input %v on the checkout: %d %s", in, st, raw)
		}
	}
	for _, in := range e.b.Inputs[inputs:] {
		if in.Kind == "type" {
			t.Fatalf("typing reached the checkout: %+v", in)
		}
	}
	// The order's confirmation, then Done: nothing the site kept is sealed.
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopDone}); st != 200 {
		t.Fatalf("go to the confirmation: %d %s", st, raw)
	}
	st, _, raw := e.view("POST", viewURL+"/done", nil)
	if st != 200 || !strings.Contains(string(raw), "forgot the site's sign-in") {
		t.Fatalf("done: %d %s", st, raw)
	}
	if held, _ := e.s.holdsBrowserState(context.Background(), g); held {
		t.Fatal("Done sealed the shop's session after a payment page")
	}
	// The taf's next session starts signed out, and the net is back: its
	// place-order is refused as before.
	if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("a call after the view: %v", sc)
	}
	if last := e.b.States[len(e.b.States)-1]; strings.Contains(string(last), "signed-in") {
		t.Fatalf("the next session started signed in: %s", last)
	}
	if out, sc := e.call(g, browseAct, map[string]any{"url": fakes.ShopCheckout, "read": e.b.ReadOf(fakes.ShopCheckout), "steps": []map[string]any{{"click": "place"}}}); code(sc) != browser.CodePaymentStep {
		t.Fatalf("the taf's place-order after the view: %s", out)
	}
	if len(e.b.Orders) != 0 {
		t.Fatalf("an order was placed by the taf: %v", e.b.Orders)
	}
	gv, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
	events := mustJSONString(gv.Events)
	if !strings.Contains(events, "reached a page that takes a payment at shop.example") || !strings.Contains(events, "nothing the site kept was sealed") || strings.Count(events, "reached a page that takes a payment") != 1 {
		t.Errorf("the grant's record: %s", events)
	}
	// Forgotten once, at the payment page (Done doesn't delete them again), and
	// no part of the card the owner typed is in the log.
	if l := logs.String(); strings.Count(l, "browser sign-ins forgotten after a payment page") != 1 || strings.Contains(l, "4242") {
		t.Errorf("the read-back in the log:\n%s", l)
	}
}

// 1b. A payment page Done is the first to see (the site went there on its
// own, with no tap or frame of the view on it) still forgets the grant's
// sealed sign-ins, there and once: the view's start doesn't check its page.
func TestAPaymentPageFirstSeenAtDoneForgetsTheSignInsThere(t *testing.T) {
	e := newBrowserEnv(t)
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: dropTime}))
	g := e.connect()
	checkout := e.b.PageOf(fakes.ShopCheckout)
	checkout.URL = fakes.ShopCart
	e.b.Pages = map[string]browser.Page{fakes.ShopCart: checkout}
	viewURL := e.signedInView(g)
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skBrowserState(g.ID)); !ok {
		t.Fatal("the first view's sign-in wasn't sealed")
	}
	st, _, raw := e.view("POST", viewURL+"/done", nil)
	if st != 200 || !strings.Contains(string(raw), "forgot the site's sign-in") {
		t.Fatalf("done: %d %s", st, raw)
	}
	if held, _ := e.s.holdsBrowserState(context.Background(), g); held {
		t.Fatal("Done kept the sealed sign-in after a payment page it was the first to see")
	}
	if n := strings.Count(logs.String(), "browser sign-ins forgotten after a payment page"); n != 1 {
		t.Fatalf("forgotten %d times:\n%s", n, logs.String())
	}
}

// 2. However the owner's view ends after a payment page, nothing of the
// shop survives: a view replaced by another keeps nothing, and the sealed
// sign-in went at the payment page already.
func TestAnOwnersViewThatPaidKeepsNothingWhenReplaced(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	viewURL := e.signedInView(g)
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopCheckout}); st != 200 {
		t.Fatalf("go: %d %s", st, raw)
	}
	// A tap on the checkout, then another view asked for: the first ends.
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "tap", "x": 1, "y": 1}); st != 200 {
		t.Fatalf("tap: %d %s", st, raw)
	}
	if st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopItem}); st != 200 {
		t.Fatalf("another view: %d %v", st, out)
	}
	if held, _ := e.s.holdsBrowserState(context.Background(), g); held {
		t.Fatal("the sealed sign-in outlived the payment page")
	}
	if st, _, _ := e.view("POST", viewURL+"/done", nil); st != 404 {
		t.Fatalf("the replaced view's Done: %d", st)
	}
	if held, _ := e.s.holdsBrowserState(context.Background(), g); held {
		t.Fatal("something was sealed")
	}
}

// 3. A card number is never typed through planque, on any page and in any
// view: the owner's own on a sign-in page, and a taf's hand-over.
func TestACardNumberIsNeverTypedInAView(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.HostedHand = true
	g := e.connect()
	st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin})
	if st != 200 {
		t.Fatalf("start: %d %v", st, out)
	}
	viewURL := out["view"].(string)
	inputs := len(e.b.Inputs)
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "type", "text": "my card 4000-0000-0000-0002"}); st != 409 || !strings.Contains(string(raw), "card number") {
		t.Fatalf("a card number on the sign-in page: %d %s", st, raw)
	}
	// A password, which isn't a card, still goes.
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "type", "text": "hunter2"}); st != 200 {
		t.Fatalf("a password: %d %s", st, raw)
	}
	if n := len(e.b.Inputs) - inputs; n != 1 || strings.Contains(mustJSONString(e.b.Inputs), "4000") {
		t.Fatalf("what reached the browser: %d %s", n, mustJSONString(e.b.Inputs))
	}
	if st, _, raw := e.view("POST", viewURL+"/done", nil); st != 200 || strings.Contains(string(raw), "forgot") {
		t.Fatalf("done on a sign-in page keeps the sign-in: %d %s", st, raw)
	}

	_, sc := e.call(g, browseHand, map[string]any{"url": fakes.ShopLogin, "words": "Sign in here"})
	hand, _ := sc["hand"].(string)
	_, v := e.handView(g, hand, "view")
	handURL, _ := v["view"].(string)
	if st, _, raw := e.view("POST", handURL+"/input", map[string]any{"kind": "type", "text": "4242424242424242"}); st != 409 || !strings.Contains(string(raw), "card number") {
		t.Fatalf("a card number in a hand-over: %d %s", st, raw)
	}
	if strings.Contains(mustJSONString(e.b.Inputs), "4242") {
		t.Fatalf("a card number reached the browser: %s", mustJSONString(e.b.Inputs))
	}
}

// 4. The taf's hand-over is unchanged: a payment page still ends it, put
// off, and the owner's own view rules never apply to it.
func TestATafsHandOverStillEndsOnAPaymentPage(t *testing.T) {
	e, g := newHandEnv(t)
	e.signIn(g, e.s.now().Add(48*3600e9))
	_, sc := e.call(g, browseHand, map[string]any{"url": fakes.ShopCart, "words": "Check the cart"})
	hand := sc["hand"].(string)
	_, v := e.handView(g, hand, "view")
	viewURL := v["view"].(string)
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopCheckout}); st != 200 {
		t.Fatalf("go: %d %s", st, raw)
	}
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "tap", "x": 1, "y": 1}); st != 404 || !strings.Contains(string(raw), "takes a payment") {
		t.Fatalf("a tap on the checkout in a hand-over: %d %s", st, raw)
	}
	if _, sc := e.call(g, browseHandResult, map[string]any{"hand": hand}); sc["state"] != handDeclined {
		t.Fatalf("result: %v", sc)
	}
	// The grant's own sign-in, sealed before, is the taf's as it was: only
	// the owner's own view forgets it.
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skBrowserState(g.ID)); !ok {
		t.Fatal("a taf's hand-over forgot the grant's sign-in")
	}
}

// paidFailKV refuses every write that marks an owner's view paid.
type paidFailKV struct{ store.KV }

func (k paidFailKV) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if strings.HasPrefix(it.SK, "BROWSER_SIGNIN#") && strings.Contains(string(it.Doc), `"paid":true`) {
		return errors.New("synthetic write failure")
	}
	return k.KV.Put(ctx, it, c)
}

// 5. A payment page that can't be recorded on the view ends it at once,
// nothing kept: no Done could seal the shop's session afterwards.
func TestAnOwnersViewWhosePaymentCantBeRecordedEnds(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	viewURL := e.signedInView(g)
	e.s.KV = paidFailKV{e.s.KV}
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopCheckout}); st != 200 {
		t.Fatalf("go: %d %s", st, raw)
	}
	if st, _, raw := e.view("POST", viewURL+"/frame", nil); st != 404 || !strings.Contains(string(raw), "nothing was kept") {
		t.Fatalf("the frame after an unrecorded payment page: %d %s", st, raw)
	}
	if st, _, _ := e.view("POST", viewURL+"/done", nil); st != 404 {
		t.Fatalf("Done after the view ended: %d", st)
	}
	if held, _ := e.s.holdsBrowserState(context.Background(), g); held {
		t.Fatal("the shop's session was kept")
	}
	if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the taf's next call: %v", sc)
	}
	if last := e.b.States[len(e.b.States)-1]; strings.Contains(string(last), "signed-in") {
		t.Fatalf("the next session started signed in: %s", last)
	}
}

// 6. The owner's own view sends nothing to a page it can't read, and a Done
// on one keeps nothing: an unseen checkout is never tapped through and then
// sealed.
func TestAnOwnersViewOnAPageItCantReadSendsAndKeepsNothing(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	viewURL := e.signedInView(g)
	_, verBefore, _ := e.s.openBrowserState(t.Context(), g)
	e.b.LookDown = true
	inputs := len(e.b.Inputs)
	for _, in := range []map[string]any{{"kind": "tap", "x": 1, "y": 1}, {"kind": "key", "key": "Enter"}, {"kind": "go", "url": fakes.ShopCheckout}} {
		if st, _, raw := e.view("POST", viewURL+"/input", in); st != 409 || !strings.Contains(string(raw), "couldn't be checked") {
			t.Fatalf("input %v on a page that can't be read: %d %s", in, st, raw)
		}
	}
	if len(e.b.Inputs) != inputs {
		t.Fatalf("an input reached the browser: %+v", e.b.Inputs[inputs:])
	}
	st, _, raw := e.view("POST", viewURL+"/done", nil)
	if st != 200 || !strings.Contains(string(raw), "nothing from this view was kept") {
		t.Fatalf("done on a page that can't be read: %d %s", st, raw)
	}
	if _, verAfter, _ := e.s.openBrowserState(t.Context(), g); verAfter != verBefore {
		t.Fatalf("something was sealed: version %d, was %d", verAfter, verBefore)
	}
}

// 7. A card number in a URL the owner goes to is refused, in any view.
func TestACardNumberInAURLIsNeverSent(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin})
	if st != 200 {
		t.Fatalf("start: %d %v", st, out)
	}
	viewURL := out["view"].(string)
	for _, q := range []string{
		"?q=4242+4242+4242+4242",
		// A stray or invalid escape elsewhere never skips the check.
		"?q=4242+4242+4242+4242&x=100%",
		"?q=4242%204242%204242%204242&x=%zz",
		"?q=4242%2D4242%2D4242%2D4242&x=%",
		"?q=4242%2d4242%2d4242%2d4242%",
		// Other separators, and a URL encoded twice.
		"?q=4242%094242%094242%094242",
		"?q=4242/4242/4242/4242",
		"?q=4242_4242_4242_4242",
		"?q=4242%25204242%25204242%25204242",
	} {
		if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopSearch + q}); st != 409 || !strings.Contains(string(raw), "card number") {
			t.Fatalf("a card number in a URL (%s): %d %s", q, st, raw)
		}
	}
	// An ordinary search with a stray % still goes.
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopSearch + "?q=100%25+cotton&x=50%"}); st != 200 {
		t.Fatalf("an ordinary search: %d %s", st, raw)
	}
	if strings.Contains(mustJSONString(e.b.Inputs), "4242") {
		t.Fatalf("the URL reached the browser: %s", mustJSONString(e.b.Inputs))
	}
}

// isWipe is the write that deletes a grant's sealed sign-ins: the empty
// record wipeBrowserState puts over them.
func isWipe(it store.Item) bool {
	return strings.HasPrefix(it.SK, "BROWSER#") && !strings.Contains(string(it.Doc), `"sealed":"`)
}

// stateDeleteFailKV refuses to delete or wipe a grant's sealed sign-ins.
type stateDeleteFailKV struct{ store.KV }

func (k stateDeleteFailKV) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if isWipe(it) {
		return errors.New("synthetic delete failure")
	}
	return k.KV.Put(ctx, it, c)
}

func (k stateDeleteFailKV) Delete(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	if strings.HasPrefix(sk, "BROWSER#") { // the sealed sign-ins (skBrowserState), not BROWSER_SIGNIN#
		return store.Item{}, false, errors.New("synthetic delete failure")
	}
	return k.KV.Delete(ctx, pk, sk)
}

// 8. A saved sign-in that can't be deleted is never said to be: the view
// ends, and the words and the record say it's still there.
func TestASignInThatCantBeForgottenIsNeverSaidForgotten(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	viewURL := e.signedInView(g)
	e.s.KV = stateDeleteFailKV{e.s.KV}
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopCheckout}); st != 200 {
		t.Fatalf("go: %d %s", st, raw)
	}
	st, _, raw := e.view("POST", viewURL+"/frame", nil)
	if st != 404 || !strings.Contains(string(raw), "couldn't delete") || strings.Contains(string(raw), "forgot") {
		t.Fatalf("the frame when the sign-in can't be deleted: %d %s", st, raw)
	}
	gv, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
	events := mustJSONString(gv.Events)
	if !strings.Contains(events, "couldn't be deleted") || strings.Contains(events, "saved sign-ins were deleted") {
		t.Fatalf("the record: %s", events)
	}
}

// 9. A view replaced while its payment page is being marked leaves the new
// view as it is: only the old one ends.
func TestAReplacedViewsMarkLeavesTheNewViewOpen(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	viewURL := e.signedInView(g)
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopCheckout}); st != 200 {
		t.Fatalf("go: %d %s", st, raw)
	}
	// The old view's record, as its request read it, before another ask
	// replaced it.
	old, _ := e.s.openSignIn(context.Background(), g)
	st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopItem})
	if st != 200 {
		t.Fatalf("another view: %d %v", st, out)
	}
	if ended := e.s.ownerViewPays(context.Background(), g, old, "shop.example"); !ended {
		t.Fatal("the old view's mark didn't end it")
	}
	if st, _, raw := e.view("POST", out["view"].(string)+"/frame", nil); st != 200 {
		t.Fatalf("the new view after the old one's mark: %d %s", st, raw)
	}
}

// flakyStateDeleteKV refuses to delete or wipe a grant's sealed sign-ins the first
// fails times, then deletes them.
type flakyStateDeleteKV struct {
	store.KV
	fails *int
}

func (k flakyStateDeleteKV) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if isWipe(it) && *k.fails > 0 {
		*k.fails--
		return errors.New("synthetic delete failure")
	}
	return k.KV.Put(ctx, it, c)
}

func (k flakyStateDeleteKV) Delete(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	if strings.HasPrefix(sk, "BROWSER#") && *k.fails > 0 {
		*k.fails--
		return store.Item{}, false, errors.New("synthetic delete failure")
	}
	return k.KV.Delete(ctx, pk, sk)
}

// 10. Sign-ins a payment page couldn't delete never start a session: the
// next one deletes them first, or doesn't start while they're still there.
func TestSignInsAPaymentPageCouldntDeleteNeverStartASession(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	viewURL := e.signedInView(g)
	fails := 4 // the three tries at the payment page, then the next session's first
	e.s.KV = flakyStateDeleteKV{e.s.KV, &fails}
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopCheckout}); st != 200 {
		t.Fatalf("go: %d %s", st, raw)
	}
	if st, _, raw := e.view("POST", viewURL+"/frame", nil); st != 404 || !strings.Contains(string(raw), "won't start with that sign-in") {
		t.Fatalf("the frame when the sign-in can't be deleted: %d %s", st, raw)
	}
	sessions := e.b.Sessions
	// Still failing: the taf's call doesn't start a browser with the sign-in.
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != CodeRecordUnavailable || e.b.Sessions != sessions {
		t.Fatalf("a call while the sign-in is still there: %s (sessions %d, was %d)", out, e.b.Sessions, sessions)
	}
	// Now the delete works: the next call deletes it first and starts signed out.
	if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the next call: %v", sc)
	}
	if last := e.b.States[len(e.b.States)-1]; strings.Contains(string(last), "signed-in") {
		t.Fatalf("the session started signed in: %s", last)
	}
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skBrowserForget(g.ID)); ok {
		t.Fatal("the mark outlived the delete")
	}
}

// failForgetKV refuses to delete or wipe a grant's sealed sign-ins and to write the
// mark that would hold its next session.
type failForgetKV struct{ store.KV }

func (k failForgetKV) Delete(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	if strings.HasPrefix(sk, "BROWSER#") {
		return store.Item{}, false, errors.New("synthetic delete failure")
	}
	return k.KV.Delete(ctx, pk, sk)
}

func (k failForgetKV) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if isWipe(it) {
		return errors.New("synthetic delete failure")
	}
	if strings.HasPrefix(it.SK, "BROWSER_FORGET#") {
		return errors.New("synthetic write failure")
	}
	return k.KV.Put(ctx, it, c)
}

// 11. When neither the delete nor the mark can be written, the words never
// promise the taf won't start with the sign-in: they say it's still there.
func TestWithNoMarkTheWordsNeverPromiseTheHold(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	viewURL := e.signedInView(g)
	e.s.KV = failForgetKV{e.s.KV}
	if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "go", "url": fakes.ShopCheckout}); st != 200 {
		t.Fatalf("go: %d %s", st, raw)
	}
	st, _, raw := e.view("POST", viewURL+"/frame", nil)
	if st != 404 || strings.Contains(string(raw), "won't start") || !strings.Contains(string(raw), "disconnect the connection") {
		t.Fatalf("the frame with neither delete nor mark: %d %s", st, raw)
	}
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skBrowserForget(g.ID)); ok {
		t.Fatal("a mark was written")
	}
}

// 12. A grant marked to forget isn't finished holding nothing, and a
// disconnect deletes the mark with the sign-ins.
func TestAMarkToForgetIsHeldAndDisconnectDeletesIt(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	if err := putDoc(context.Background(), e.kv, store.Item{PK: tenantPK(tenant), SK: skBrowserForget(g.ID), Ver: 1}, map[string]string{"site": "shop.example"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.s.holdsNothing(context.Background(), tenant, g); err != nil || ok {
		t.Fatalf("holdsNothing with a mark: %v %v", ok, err)
	}
	if problems := e.s.dropBrowser(context.Background(), g); len(problems) != 0 {
		t.Fatalf("dropBrowser: %v", problems)
	}
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skBrowserForget(g.ID)); ok {
		t.Fatal("the mark outlived the disconnect")
	}
}

// dropTime leaves a test log's lines without their time, so searching them
// for digits never matches a timestamp.
func dropTime(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return a
}

// 12. A card typed in pieces is the same card (row 17): on a page that
// shows no payment by any word, four digits at a time into one field, or
// box by box across a form's four fields, the piece that completes a card
// number is refused and never reaches the page. Digits, groups and Luhn
// decide; a number that isn't a card still goes.
func TestACardTypedInPiecesIsNeverSent(t *testing.T) {
	const gift = "https://shop.example/gift"
	mark := &browser.FormMark{Method: "get", Action: gift}
	other := &browser.FormMark{Method: "get", Action: gift + "/other"}
	for _, c := range []struct {
		name   string
		fields []browser.Field
		into   []string
		pieces []string
		refuse int // the piece refused, -1 for none
	}{
		{"one field", []browser.Field{{Ref: "note", Label: "Note", Kind: "text"}},
			[]string{"note", "note", "note", "note"}, []string{"4242", "4242", "4242", "4242"}, 3},
		{"four boxes in one form", []browser.Field{
			{Ref: "b1", Label: "Ref", Kind: "text", Form: mark}, {Ref: "b2", Label: "", Kind: "text", Form: mark},
			{Ref: "b3", Label: "", Kind: "text", Form: mark}, {Ref: "b4", Label: "", Kind: "text", Form: mark}},
			[]string{"b1", "b2", "b3", "b4"}, []string{"4242", "4242", "4242", "4242"}, 3},
		{"boxes in two forms never join", []browser.Field{
			{Ref: "b1", Label: "", Kind: "text", Form: mark}, {Ref: "b2", Label: "", Kind: "text", Form: mark},
			{Ref: "b3", Label: "", Kind: "text", Form: other}, {Ref: "b4", Label: "", Kind: "text", Form: other}},
			[]string{"b1", "b2", "b3", "b4"}, []string{"4242", "4242", "4242", "4242"}, -1},
		{"a number that isn't a card", []browser.Field{{Ref: "note", Label: "Note", Kind: "text"}},
			[]string{"note", "note", "note", "note"}, []string{"4242", "4242", "4242", "4243"}, -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			e.b.Pages = map[string]browser.Page{gift: {URL: gift, Title: "Gift", Fields: c.fields}}
			if browser.Payment(e.b.Pages[gift]) {
				t.Fatal("the page must show no payment by its words")
			}
			st, out := e.startView(g.ID, map[string]any{"url": gift})
			if st != 200 {
				t.Fatalf("start: %d %v", st, out)
			}
			viewURL := out["view"].(string)
			before := len(e.b.Inputs)
			for i, piece := range c.pieces {
				e.b.TypeInto = c.into[i]
				st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "type", "text": piece})
				if i == c.refuse {
					if st != 409 || !strings.Contains(string(raw), "card number") {
						t.Fatalf("piece %d: %d %s", i, st, raw)
					}
				} else if st != 200 {
					t.Fatalf("piece %d: %d %s", i, st, raw)
				}
			}
			sent := len(e.b.Inputs) - before
			if want := len(c.pieces); c.refuse >= 0 && sent != want-1 || c.refuse < 0 && sent != want {
				t.Fatalf("pieces sent: %d of %d", sent, want)
			}
		})
	}
}

// 13. The payment page is told by structure, not words (row 17): a shop
// that shows a saved card, in Japanese or in English, with no word a
// payment list reads, is a page a payment can be made from. The owner's
// view there forgets the grant's sealed sign-ins, and Done keeps nothing.
func TestASavedCardMarksTheViewWhateverItsWords(t *testing.T) {
	for _, c := range []struct{ name, text, button string }{
		{"Japanese", "ご注文内容 ¥1,200 お支払い方法 •••• 4242", "注文を確定する"},
		{"English", "Your basket: one blue pen. Card on file •••• 4242", "Continue"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			saved := browser.Page{URL: fakes.ShopCart, Title: "Shop", Text: c.text, Controls: []browser.Control{{Ref: "c1", Label: c.button}}}
			if browser.Payment(saved) {
				t.Fatal("the plant needs a page no payment word reads")
			}
			e.b.Pages = map[string]browser.Page{fakes.ShopCart: saved}
			viewURL := e.signedInView(g)
			if st, _, raw := e.view("POST", viewURL+"/input", map[string]any{"kind": "scroll", "delta_y": 100}); st != 200 {
				t.Fatalf("scroll: %d %s", st, raw)
			}
			if held, _ := e.s.holdsBrowserState(context.Background(), g); held {
				t.Fatal("a page showing a saved card kept the sealed sign-in")
			}
			if st, _, raw := e.view("POST", viewURL+"/done", nil); st != 200 || !strings.Contains(string(raw), "forgot") {
				t.Fatalf("done: %d %s", st, raw)
			}
			if held, _ := e.s.holdsBrowserState(context.Background(), g); held {
				t.Fatal("Done sealed a session showing a saved card")
			}
		})
	}
}

// Typing in the owner's view is held on a page that can pay by its
// structure, not only by its words: a page with no payment word whose list
// shows a saved card takes no security code or expiry, which no Luhn check
// catches. A page that shows neither still takes them.
func TestACodeTypedOnAPageShowingASavedCardIsNeverSent(t *testing.T) {
	l := words.For("en")
	saved := browser.Page{URL: "https://shop.example/kakunin", Text: "ご注文の確認",
		Fields: []browser.Field{
			{Ref: "f1", Kind: "select", Label: "お支払い", Options: []string{"•••• 4242", "新しいカード"}},
			{Ref: "f2", Kind: "text", Label: "セキュリティコード"},
		}}
	if browser.Payment(saved) || !browser.CanPay(saved) {
		t.Fatal("the plant needs a page no payment word reads, that can pay by its structure")
	}
	for _, text := range []string{"737", "12/29"} {
		if why := typedRefusal(l, saved, true, text); why != l.WhyPaymentTyped {
			t.Errorf("%q on a saved card's page: %q", text, why)
		}
	}
	plain := browser.Page{URL: "https://shop.example/notes", Text: "Notes", Fields: []browser.Field{{Ref: "f1", Kind: "text", Label: "Note"}}}
	if why := typedRefusal(l, plain, true, "737"); why != "" {
		t.Errorf("a page with no way to pay: %q", why)
	}
}
