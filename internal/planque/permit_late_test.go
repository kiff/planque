package planque

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/seal"
	"github.com/kiff/planque/internal/store"
)

// The permit is checked when the call arrives, and again just before
// anything is sent: a session's start, or a token's opening, can take
// longer than a permit lives. Each test moves planque's clock past the
// permit at that moment, after the first check passed, and the call must
// end not sent, with the second check's words.

const lateWords = "the permit expired before the call could be sent"

// lateClock is planque's clock, an hour on once late is set.
func lateClock(s *Server) *atomic.Bool {
	late := new(atomic.Bool)
	s.Now = func() time.Time {
		if late.Load() {
			return time.Now().Add(time.Hour)
		}
		return time.Now()
	}
	return late
}

// lateWorker is the hosted worker whose session start, once armed, takes
// longer than the permit lives.
type lateWorker struct {
	*fakes.Browser
	armed, late *atomic.Bool
}

func (w *lateWorker) Start(ctx context.Context, start browser.Start) (browser.Session, error) {
	if w.armed.Load() {
		w.late.Store(true)
	}
	return w.Browser.Start(ctx, start)
}

func lateBrowser(e *browserEnv) (armed *atomic.Bool) {
	w := &lateWorker{Browser: e.b, armed: new(atomic.Bool), late: lateClock(e.s)}
	e.s.Browser = w
	return w.armed
}

func wantLate(t *testing.T, what, out string, sc map[string]any) {
	t.Helper()
	if code(sc) != CodePermitExpired || !strings.Contains(out, lateWords) {
		t.Fatalf("%s with the permit expired during the start: %s %v", what, out, sc)
	}
}

func TestABrowserCallWhosePermitExpiresDuringTheStartIsNotSent(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	armed := lateBrowser(e)
	armed.Store(true)
	sent := e.b.Sent()
	out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	wantLate(t, "an open", out, sc)
	if e.b.Sent() != sent || strings.Contains(out, "pen") {
		t.Fatalf("the open went on: %s", out)
	}
}

func TestAPayWhosePermitExpiresDuringTheStartPlacesNoOrder(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	armed := lateBrowser(e)
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); sc["total"] != "2.50" {
		t.Fatalf("read: %v", sc)
	}
	// The pay's permit is made first (its describe starts no pay), then
	// the pay's own start is the slow one.
	op := "op_pay_" + randomSuffix()
	args := map[string]any{"url": fakes.ShopCheckout, "ref": "place", IdempotencyArg: op}
	raw := mustJSON(args)
	permit := e.payPermit(g, fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browsePay, Sub: g.Request.Agent, Op: op, Args: raw, Approval: "exc_" + op})
	armed.Store(true)
	out, sc := textOf(e.s.call(context.Background(), g, browsePay, raw, permit))
	wantLate(t, "a pay", out, sc)
	if len(e.b.Orders) != 0 {
		t.Fatalf("an order was placed: %v", e.b.Orders)
	}
}

func TestAProductReadWhosePermitExpiresDuringTheStartReadsNothing(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Product = true
	g, st, out := e.connectTools(browseOpen, productData)
	if st != 200 {
		t.Fatalf("connect: %d %v", st, out)
	}
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Title: "TV", Text: "the page's words", Product: productRead()}}
	armed := lateBrowser(e)
	armed.Store(true)
	answer, sc := e.call(g, productData, map[string]any{"url": productPage})
	wantLate(t, "a product read", answer, sc)
	if _, ok := sc["read_id"]; ok {
		t.Fatalf("a read was kept: %v", sc)
	}
}

func TestAHandOverWhosePermitExpiresDuringTheStartIsNotHanded(t *testing.T) {
	e, g := newHandEnv(t)
	armed := lateBrowser(e)
	armed.Store(true)
	out, sc := e.call(g, browseHand, map[string]any{"url": fakes.ShopLogin, "words": "Sign in here, then tap Done"})
	wantLate(t, "a hand-over", out, sc)
	if sc["state"] == "handed" || sc["hand"] != nil {
		t.Fatalf("a hand-over was made: %s", out)
	}
}

// lateSealer opens a grant's key as the store's does, taking longer than
// the permit lives once armed. Only the key's own opening is slow: what
// planque opens before the permit's first check (the connector key that
// asks KIFF) isn't.
type lateSealer struct {
	seal.Sealer
	armed, late *atomic.Bool
	// after, when set, must hold too: a token opened before it isn't slow.
	after *atomic.Bool
}

func (s lateSealer) Open(ctx context.Context, sealed []byte, binding map[string]string) ([]byte, error) {
	if s.armed.Load() && binding["kind"] == "token" && (s.after == nil || s.after.Load()) {
		s.late.Store(true)
	}
	return s.Sealer.Open(ctx, sealed, binding)
}

func TestAnAPICallWhosePermitExpiresWhileItsKeyIsOpenedIsNotSent(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	e.connectAPI(v)
	armed := new(atomic.Bool)
	e.s.Sealer = lateSealer{Sealer: e.s.Sealer, armed: armed, late: lateClock(e.s)}
	armed.Store(true)
	res, err := e.kiff.Call(context.Background(), "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
	if err != nil {
		t.Fatal(err)
	}
	text, isErr := resultText(t, res.Result)
	if !isErr || !strings.Contains(text, lateWords) {
		t.Fatalf("an API call with the permit expired while its key opened: %s", text)
	}
	if n := len(v.seen()); n != 0 {
		t.Fatalf("the vendor was called: %+v", v.seen())
	}
}

// lateKV is the store, slow once armed to read the Chrome's pairing: the
// read a Chrome call starts with (startChrome).
type lateKV struct {
	store.KV
	sk          string
	armed, late *atomic.Bool
}

func (k lateKV) Get(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	if sk == k.sk && k.armed.Load() {
		k.late.Store(true)
	}
	return k.KV.Get(ctx, pk, sk)
}

func lateChrome(c *chromeRig) (armed *atomic.Bool) {
	armed = new(atomic.Bool)
	c.s.KV = lateKV{KV: c.s.KV, sk: skChrome(c.r.chrome), armed: armed, late: lateClock(c.s)}
	return armed
}

func TestAChromeCallWhosePermitExpiresWhileItStartsIsNotSent(t *testing.T) {
	c := newChromeRig(t)
	g := c.grant(t)
	c.online(t)
	armed := lateChrome(c)
	armed.Store(true)
	before := len(c.sent())
	out, sc := c.call(g, browseOpen, map[string]any{"url": "https://shop.example/"})
	wantLate(t, "a Chrome open", out, sc)
	time.Sleep(50 * time.Millisecond)
	if n := len(c.sent()); n != before {
		t.Fatalf("the Chrome was sent %v", c.ops()[before:])
	}
}

func TestASealedDescribeWhosePermitExpiresWhileItStartsOpensNothing(t *testing.T) {
	c, g, read := sealedRig(t)
	armed := lateChrome(c)
	armed.Store(true)
	before := len(c.sent())
	out, sc := c.callSealed(g, browseOpen, "op_fill:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_fill", read))
	wantLate(t, "a sealed describe", out, sc)
	if sc["browser_block"] != nil {
		t.Fatalf("a block was signed: %v", sc)
	}
	time.Sleep(50 * time.Millisecond)
	if ops := c.ops()[before:]; slices.Contains(ops, "open") {
		t.Fatalf("the Chrome opened the page: %v", ops)
	}
}

func TestASealedFillWhosePermitExpiresWhileItStartsFillsNothing(t *testing.T) {
	c, g, read := sealedRig(t)
	block, _ := c.describe(t, g, "op_fill", read)
	armed := lateChrome(c)
	armed.Store(true)
	before := len(c.sent())
	out, sc := c.callSealed(g, browseAct, "op_fill", sealedAct(read), releaseHeader(c.release("op_fill", keptReadID(block), nil)))
	wantLate(t, "a sealed fill", out, sc)
	time.Sleep(50 * time.Millisecond)
	if ops := c.ops()[before:]; slices.Contains(ops, "act") {
		t.Fatalf("the Chrome filled: %v", ops)
	}
}

// claimKV notes when a call's operation is claimed: past planque's first
// check of the permit, and before its token is opened to send.
type claimKV struct {
	store.KV
	prefix  string
	claimed *atomic.Bool
}

func (k claimKV) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if strings.HasPrefix(it.SK, k.prefix) {
		k.claimed.Store(true)
	}
	return k.KV.Put(ctx, it, c)
}

func TestAServedCallWhosePermitExpiresWhileItsTokenIsOpenedIsNotSent(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	armed, claimed := new(atomic.Bool), new(atomic.Bool)
	// A served grant's token is also read before the first check (its
	// tools' definitions): only an opening after the claim is slow.
	e.s.KV = claimKV{KV: e.s.KV, prefix: skOp(g.ID, ""), claimed: claimed}
	e.s.Sealer = lateSealer{Sealer: e.s.Sealer, armed: armed, late: lateClock(e.s), after: claimed}
	armed.Store(true)
	res, err := e.kiff.Call(context.Background(), "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
	if err != nil {
		t.Fatal(err)
	}
	text, isErr := resultText(t, res.Result)
	if !isErr || !strings.Contains(text, lateWords) {
		t.Fatalf("a served call with the permit expired while its token opened: %s", text)
	}
	if n := e.vendor.CallCount(); n != 0 {
		t.Fatalf("the vendor was called %d times", n)
	}
}
