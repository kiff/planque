package browserworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/cardfill"
	"github.com/kiff/planque/internal/fakes"
)

// syncBuf is a log both the worker and its proxy write to.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

var testCard = cardfill.Card{Number: "4242 4242 4242 4242", ExpMonth: 12, ExpYear: 2034, CVC: "123", Name: "Acme SAS"}

var testDelivery = cardfill.Address{Name: "Acme SAS", Line1: "12 rue des Lilas", PostalCode: "69003", City: "Lyon", Country: "FR"}

type payRig struct {
	shop  *fakes.Shop
	w     *PayWorker
	logs  *syncBuf
	armed int
}

// payRig is the payment worker on the test shop, reached as shop.example
// over TLS, in test mode, logging to a buffer the canary reads.
func newPayRig(t *testing.T) *payRig {
	t.Helper()
	if _, err := chromePath(""); err != nil {
		t.Skip(err)
	}
	shop := fakes.NewTLSShop()
	t.Cleanup(shop.Close)
	logs := &syncBuf{}
	r := &payRig{shop: shop, logs: logs}
	r.w = &PayWorker{
		Mode:       cardfill.Test,
		Sites:      func(h string) bool { return h == "shop.example" },
		Root:       t.TempDir(),
		AllowLocal: true,
		Map:        map[string]string{"shop.example:443": shop.Listener.Addr().String()},
		// Nothing is resolved: the shop is reached through the tests' map
		// only, and any other host is refused.
		Resolve: func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no resolver in tests") },
		Logger:  slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Wait:    20 * time.Second,
	}
	return r
}

// approved is the pay checkout as read before the payment: the lines,
// total and currency the owner approved.
func (r *payRig) approved(t *testing.T, path string) browser.Checkout {
	t.Helper()
	w := &Local{Options: Options{AllowLocal: true, NavigateWait: 20 * time.Second}}
	ctx := context.Background()
	sess, err := w.Start(ctx, browser.Start{Grant: "grt_test"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, r.shop.URL+path)
	if err != nil || p.Checkout == nil {
		t.Fatalf("read the pay checkout: %+v, %v", p, err)
	}
	return *p.Checkout
}

func (r *payRig) job(t *testing.T, path string) PayJob {
	return PayJob{
		Checkout: "https://shop.example" + path,
		Merchant: "shop.example",
		Approved: r.approved(t, path),
		Delivery: testDelivery,
		Card:     testCard,
		Arm:      func(context.Context) error { r.armed++; return nil },
	}
}

// profiles is what the worker left under its root.
func profiles(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// canaryFiles runs the canary over every file under dir.
func canaryFiles(t *testing.T, dir string, cards ...string) []cardfill.Hit {
	t.Helper()
	var hits []cardfill.Hit
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		// UTF-16 too: some of the browser's stores write text that way.
		text := string(b) + "\n" + strings.ReplaceAll(string(b), "\x00", "")
		// The browser's own files hold its timestamps (17-digit microsecond
		// counts, about one in ten Luhn-valid), so here the canary looks for
		// the card filled: its last eight, which its whole number holds too,
		// in any spelling. The result and the logs get the full canary.
		for _, h := range cardfill.Canary(path, text, cards...) {
			if h.What != "card number" {
				hits = append(hits, h)
			}
		}
		return nil
	})
	return hits
}

// 1. The canary test, which gates B2: a test card is filled into the
// checkout and the order is placed once; no card number, nor its last
// eight, is in the result, the worker's log, the proxy's log, or any file
// the browser wrote while the card was in the fields; and the profile is
// gone after.
func TestPayFillsOnceAndTheCanaryFindsNothing(t *testing.T) {
	r := newPayRig(t)
	job := r.job(t, "/pay")
	var profileHits []cardfill.Hit
	var profileDir string
	r.w.afterFill = func(s *session) {
		profileDir = s.c.dir
		profileHits = canaryFiles(t, s.c.dir, testCard.Number)
	}
	res, err := r.w.Pay(context.Background(), job)
	if err != nil {
		t.Fatalf("pay: %+v, %v", res, err)
	}
	if res.Outcome != "ordered" || res.OrderRef != "A-1001" || !strings.Contains(res.Confirmation, "Order A-1001 placed") {
		t.Errorf("result: %+v", res)
	}
	if r.armed != 1 || r.shop.PayCalls != 1 || len(r.shop.Paid) != 1 || r.shop.Paid[0] != "4242" {
		t.Errorf("armed %d, the shop's orders %d, paid with %v: want one order, armed once, with the test card", r.armed, r.shop.PayCalls, r.shop.Paid)
	}
	if profileDir == "" {
		t.Fatal("the fill never ran")
	}
	if len(profileHits) > 0 {
		t.Errorf("the profile held the card while it was in the fields: %+v", profileHits)
	}
	out, _ := json.Marshal(res)
	for where, text := range map[string]string{"result": string(out), "logs": r.logs.String(), "error": errString(err)} {
		if hits := cardfill.Canary(where, text, testCard.Number); len(hits) > 0 {
			t.Errorf("the canary found %+v", hits)
		}
	}
	if left := profiles(t, r.w.Root); len(left) > 0 {
		t.Errorf("the payment left %v under its root", left)
	}
	if _, err := os.Stat(profileDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the profile is still there: %v", err)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// 2. The delivery address is the case's, read from the address fields when
// the page has them; another address and nothing is filled or armed.
func TestPayChecksTheDeliveryAddress(t *testing.T) {
	r := newPayRig(t)
	if res, err := r.w.Pay(context.Background(), r.job(t, "/pay")); err != nil || res.Outcome != "ordered" {
		t.Fatalf("the address fields: %+v, %v", res, err)
	}
	// Another address after the approval: as text, the address check
	// refuses it; as fields, the checkout read carries the address, so the
	// approved checkout differs first. Either way nothing is filled.
	text, fields := r.job(t, "/pay?text=1"), r.job(t, "/pay")
	if fields.Approved.Delivery == nil || fields.Approved.Delivery.Line1 != "12 rue des Lilas" {
		t.Fatalf("the read's delivery: %+v", fields.Approved.Delivery)
	}
	r.shop.Ship = [3]string{"1 avenue Foch", "75116", "Paris"}
	if res, err := r.w.Pay(context.Background(), text); !errors.Is(err, cardfill.ErrAddressNotShown) || res.Outcome != "not_ordered" || NotOrderedClass(err) != "address" {
		t.Errorf("text, another address: %+v, %v", res, err)
	}
	if res, err := r.w.Pay(context.Background(), fields); err == nil || res.Outcome != "not_ordered" || NotOrderedClass(err) != "checkout_differs" {
		t.Errorf("fields, another address: %+v, %v", res, err)
	}
	// The approval itself names another address than the case's: refused.
	r.shop.Ship = [3]string{"1 avenue Foch", "75116", "Paris"}
	wrong := r.job(t, "/pay")
	if res, err := r.w.Pay(context.Background(), wrong); !errors.Is(err, cardfill.ErrAddressNotShown) || res.Outcome != "not_ordered" {
		t.Errorf("the case's address isn't the page's: %+v, %v", res, err)
	}
	if r.armed != 1 || r.shop.PayCalls != 1 {
		t.Errorf("armed %d, orders %d: the other address must arm and order nothing", r.armed, r.shop.PayCalls)
	}
}

// 3. The checkout as approved: another total and nothing is filled.
func TestPayRefusesAChangedCheckout(t *testing.T) {
	r := newPayRig(t)
	job := r.job(t, "/pay")
	r.shop.Total = "25.00"
	res, err := r.w.Pay(context.Background(), job)
	if err == nil || res.Outcome != "not_ordered" || NotOrderedClass(err) != "checkout_differs" || r.armed != 0 || r.shop.PayCalls != 0 {
		t.Errorf("a changed checkout: %+v, %v; armed %d, orders %d", res, err, r.armed, r.shop.PayCalls)
	}
}

// 4. One control that pays, never a guess between two.
func TestPayNeedsOneControlThatPays(t *testing.T) {
	r := newPayRig(t)
	res, err := r.w.Pay(context.Background(), r.job(t, "/pay?two=1"))
	if err == nil || !strings.Contains(err.Error(), "more than one") || res.Outcome != "not_ordered" || NotOrderedClass(err) != "pay_control" || r.shop.PayCalls != 0 {
		t.Errorf("two controls: %+v, %v", res, err)
	}
}

// 4b. The page read again after the fill: a page changed between the fill
// and the click ends the payment at the check that sees it, before the
// arm, with nothing clicked. Each change is made in the page itself, once
// the card is in: another total, another address shown, a page that went
// elsewhere, another control that pays.
func TestPayReadsThePageAgainAfterTheFill(t *testing.T) {
	for _, c := range []struct {
		name, path, js, step string
	}{
		{"another total", "/pay", `[...document.querySelectorAll("table.order tr")].pop().cells[1].textContent = "9.99 EUR"`, "checkout_changed"},
		{"another address shown", "/pay?text=1", `document.querySelector("p.ship").textContent = "Deliver to: Acme SAS, 1 avenue Foch, 75116 Paris, France"`, "address_after_fill"},
		{"a page that went elsewhere", "/pay", `document.open(); document.write("<title>Next steps</title><p>We'll email you shortly.</p>"); document.close()`, "checkout_changed"},
		{"another control that pays", "/pay", `document.querySelector("form").insertAdjacentHTML("beforeend", "<button formaction=/pay/place>Pay now</button>")`, "pay_control_changed"},
		{"the control that pays replaced by a new one", "/pay", `(b => b.replaceWith(Object.assign(document.createElement("button"), {formAction: b.formAction, textContent: b.textContent})))([...document.querySelectorAll("button")].pop())`, "pay_control_changed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newPayRig(t)
			job := r.job(t, c.path)
			ran := false
			r.w.afterFill = func(s *session) {
				ran = true
				if err := s.c.call(context.Background(), s.sid, "Runtime.evaluate", map[string]any{"expression": c.js}, nil); err != nil {
					t.Errorf("change the page: %v", err)
				}
			}
			res, err := r.w.Pay(context.Background(), job)
			if !ran {
				t.Fatal("the fill never ran")
			}
			if res.Outcome != "not_ordered" || NotOrderedClass(err) != c.step || r.armed != 0 || r.shop.PayCalls != 0 {
				t.Errorf("%+v, %v (ended at %q, want %q); armed %d, orders %d", res, err, NotOrderedClass(err), c.step, r.armed, r.shop.PayCalls)
			}
		})
	}
}

// 4c. The payment's network guard lists the shop's exact host: a subdomain
// of it, which the test map would reach, is refused while the card is in
// the fields.
func TestPayReachesTheShopsExactHostOnly(t *testing.T) {
	r := newPayRig(t)
	r.w.Map["www.shop.example:443"] = r.shop.Listener.Addr().String()
	job := r.job(t, "/pay")
	var sub, same string
	r.w.afterFill = func(s *session) {
		reach := func(u string) string {
			var ev struct {
				Result struct {
					Value string `json:"value"`
				} `json:"result"`
			}
			js := `fetch("` + u + `", {mode: "no-cors"}).then(() => "reached", () => "refused")`
			if err := s.c.call(context.Background(), s.sid, "Runtime.evaluate", map[string]any{"expression": js, "awaitPromise": true, "returnByValue": true}, &ev); err != nil {
				t.Errorf("fetch %s: %v", u, err)
			}
			return ev.Result.Value
		}
		sub, same = reach("https://www.shop.example/pay/next"), reach("https://shop.example/pay/next")
	}
	if res, err := r.w.Pay(context.Background(), job); err != nil || res.Outcome != "ordered" {
		t.Fatalf("pay: %+v, %v", res, err)
	}
	if same != "reached" || sub != "refused" {
		t.Errorf("during the payment, the shop %q and its subdomain %q: want reached and refused", same, sub)
	}
}

// 5. The pay-once guard: armed before the click; a guard that refuses
// (another payment of the same case armed it first) clicks nothing.
func TestPayClicksNothingWhenTheGuardRefuses(t *testing.T) {
	r := newPayRig(t)
	job := r.job(t, "/pay")
	job.Arm = func(context.Context) error { return errors.New("armed already") }
	res, err := r.w.Pay(context.Background(), job)
	if err == nil || res.Outcome != "not_ordered" || r.shop.PayCalls != 0 {
		t.Errorf("a refused guard: %+v, %v; orders %d", res, err, r.shop.PayCalls)
	}
	job.Arm = nil
	if res, err := r.w.Pay(context.Background(), job); err == nil || res.Outcome != "not_ordered" {
		t.Errorf("no guard: %+v, %v", res, err)
	}
}

// 6. Test mode only, test cards only, and the merchant's site only: each
// refused before a browser starts.
func TestPayRefusesBeforeABrowserStarts(t *testing.T) {
	r := newPayRig(t)
	job := r.job(t, "/pay")
	cases := map[string]func() (*PayWorker, PayJob){
		"off": func() (*PayWorker, PayJob) {
			return &PayWorker{Mode: cardfill.Off, Root: r.w.Root, AllowLocal: true, Map: r.w.Map, Resolve: r.w.Resolve}, job
		},
		"a real card": func() (*PayWorker, PayJob) {
			j := job
			j.Card.Number = "4000 0012 3456 7899"
			return r.w, j
		},
		"another site": func() (*PayWorker, PayJob) {
			j := job
			j.Checkout = "https://other.example/pay"
			return r.w, j
		},
		"plain http": func() (*PayWorker, PayJob) {
			j := job
			j.Checkout = "http://shop.example/pay"
			return r.w, j
		},
	}
	for name, mk := range cases {
		w, j := mk()
		res, err := w.Pay(context.Background(), j)
		if err == nil || res.Outcome != "not_ordered" {
			t.Errorf("%s: %+v, %v", name, res, err)
		}
		if strings.Contains(errString(err), "4000") {
			t.Errorf("%s: the error carries the number: %v", name, err)
		}
	}
	if r.armed != 0 || r.shop.PayCalls != 0 || len(profiles(t, r.w.Root)) != 0 {
		t.Errorf("armed %d, orders %d, profiles %v", r.armed, r.shop.PayCalls, profiles(t, r.w.Root))
	}
}

// 7. A browser killed with the card in the fields leaves no file: the
// payment ends not ordered and its profile is deleted; and what a killed
// worker left is swept before the next payment.
func TestPayKilledLeavesNoFile(t *testing.T) {
	r := newPayRig(t)
	job := r.job(t, "/pay")
	r.w.afterFill = func(s *session) { _ = s.c.cmd.Process.Kill() }
	res, err := r.w.Pay(context.Background(), job)
	if err == nil || res.Outcome != "not_ordered" || r.armed != 0 || r.shop.PayCalls != 0 {
		t.Errorf("killed: %+v, %v; armed %d, orders %d", res, err, r.armed, r.shop.PayCalls)
	}
	if left := profiles(t, r.w.Root); len(left) > 0 {
		t.Errorf("the killed payment left %v", left)
	}

	// A worker killed itself leaves its profile; the next payment sweeps it.
	stale := filepath.Join(r.w.Root, payPrefix+"stale")
	if err := os.MkdirAll(filepath.Join(stale, "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.w.afterFill = nil
	if res, err := r.w.Pay(context.Background(), job); err != nil || res.Outcome != "ordered" {
		t.Fatalf("the next payment: %+v, %v", res, err)
	}
	if left := profiles(t, r.w.Root); len(left) > 0 {
		t.Errorf("after the next payment: %v", left)
	}
}

// 8. One payment at a time.
func TestPayOneAtATime(t *testing.T) {
	w := &PayWorker{Mode: cardfill.Test, Root: t.TempDir()}
	w.mu.Lock()
	defer w.mu.Unlock()
	if res, err := w.Pay(context.Background(), PayJob{}); !errors.Is(err, ErrPayBusy) || res.Outcome != "not_ordered" {
		t.Errorf("busy: %+v, %v", res, err)
	}
}

// The checkout read carries what a purchase case is built from: shipping
// and tax, the merchant as its structured data names it, and the delivery
// address from the address fields, billing ones left out; two forms that
// disagree, or text only, give no address.
func TestCheckoutReadForAPurchaseCase(t *testing.T) {
	if _, err := chromePath(""); err != nil {
		t.Skip(err)
	}
	shop := fakes.NewShop()
	defer shop.Close()
	pages := map[string]string{
		"billing": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<meta property="og:site_name" content="Pen Shop">
<label>Street <input autocomplete="billing address-line1" value="9 Billing St"></label>
<label>Street <input autocomplete="shipping address-line1" value="12 rue des Lilas"></label>
<label>Zip <input autocomplete="shipping postal-code" value="69003"></label>
<label>City <input autocomplete="shipping address-level2" value="Lyon"></label>`,
		"two": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<input autocomplete="address-line1" value="12 rue des Lilas"><input autocomplete="postal-code" value="69003"><input autocomplete="address-level2" value="Lyon">
<input autocomplete="address-line1" value="1 avenue Foch"><input autocomplete="postal-code" value="75116"><input autocomplete="address-level2" value="Paris">`,
		"microdata": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Delivery</td><td>3.90 EUR</td></tr><tr><td>Total</td><td>7.90 EUR</td></tr></table>
<section><h2>Delivery address</h2><div itemscope itemtype="https://schema.org/PostalAddress"><span itemprop="streetAddress">12 rue des Lilas</span> <span itemprop="postalCode">69003</span> <span itemprop="addressLocality">Lyon</span> <meta itemprop="addressCountry" content="FR"></div></section>`,
		"pl": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<section><h2>Adres dostawy</h2><div itemscope itemtype="https://schema.org/PostalAddress"><span itemprop="streetAddress">12 rue des Lilas</span> <span itemprop="postalCode">69003</span> <span itemprop="addressLocality">Lyon</span> <meta itemprop="addressCountry" content="FR"></div></section>`,
		"pt": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<section><h2>Morada de entrega</h2><div itemscope itemtype="https://schema.org/PostalAddress"><span itemprop="streetAddress">12 rue des Lilas</span> <span itemprop="postalCode">69003</span> <span itemprop="addressLocality">Lyon</span> <meta itemprop="addressCountry" content="FR"></div></section>`,
		"wysylka": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<section><h3>Wysyłka</h3><div itemscope itemtype="https://schema.org/PostalAddress"><span itemprop="streetAddress">12 rue des Lilas</span> <span itemprop="postalCode">69003</span> <span itemprop="addressLocality">Lyon</span> <meta itemprop="addressCountry" content="FR"></div></section>`,
		"footer": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<footer><h3>Visit us</h3><div itemscope itemtype="https://schema.org/PostalAddress"><span itemprop="streetAddress">5 quai du Shop</span> <span itemprop="postalCode">69002</span> <span itemprop="addressLocality">Lyon</span></div></footer>`,
		"long": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<input autocomplete="shipping address-line1" value="12 rue des Lilas ` + strings.Repeat("x", 120) + `"><input autocomplete="shipping postal-code" value="69003"><input autocomplete="shipping address-level2" value="Lyon">`,
		"zw": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<input autocomplete="shipping address-line1" value="12 rue des Lilas` + "\u200b" + `1 avenue Foch"><input autocomplete="shipping postal-code" value="69003"><input autocomplete="shipping address-level2" value="Lyon">`,
		"marks": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<input autocomplete="shipping address-line1" value="12 rue des Lilas` + "\u0301\u0301\u0301" + `"><input autocomplete="shipping postal-code" value="69003"><input autocomplete="shipping address-level2" value="Lyon">`,
		"line2": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<input autocomplete="shipping address-line1" value="12 rue des Lilas"><input autocomplete="shipping address-line2" value="Bât` + "\u0085" + ` B, 1 avenue Foch"><input autocomplete="shipping postal-code" value="69003"><input autocomplete="shipping address-level2" value="Lyon">`,
		"named": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>
<input autocomplete="shipping address-line1" value="12 rue des Lilas"><input autocomplete="shipping postal-code" value="69003"><input autocomplete="shipping address-level2" value="Lyon">
<input autocomplete="shipping country-name" value="France">
<input type=radio name="shipping_method" value="express" checked><input type=hidden name="delivery_date" value="2026-12-02">
<input type=hidden name="ship_city" value="LYON"><input name="billing_address_1" value="9 Billing St">`,
		"text":  `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>Total incl. VAT</td><td>4.00 EUR</td></tr></table><p>Deliver to 12 rue des Lilas, 69003 Lyon</p>`,
		"ontop": `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>+ VAT (20%)</td><td>0.80 EUR</td></tr><tr><td>Total</td><td>4.80 EUR</td></tr></table>`,
		"ht":    `<table><tr class=line><td>Stylo × 1</td><td>4,00 EUR</td></tr><tr><td>Montant HT</td><td>4,00 EUR</td></tr><tr><td>TVA</td><td>0,80 EUR</td></tr><tr><td>Total</td><td>4,80 EUR</td></tr></table>`,
		"both":  `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>VAT included</td><td>0.67 EUR</td></tr><tr><td>Price excl. VAT</td><td>3.33 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>`,
		"ttc":   `<table><tr class=line><td>Stylo × 1</td><td>4,80 EUR</td></tr><tr><td>dont TVA</td><td>0,80 EUR</td></tr><tr><td>Total TTC</td><td>4,80 EUR</td></tr></table>`,
		"inkl":  `<table><tr class=line><td>Stift × 1</td><td>4,80 EUR</td></tr><tr><td>inkl. MwSt. (19%)</td><td>0,77 EUR</td></tr><tr><td>Gesamtsumme</td><td>4,80 EUR</td></tr></table>`,
		"ship":  `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>VAT</td><td>0.80 EUR</td></tr><tr><td>Total (shipping included)</td><td>4.80 EUR</td></tr></table>`,
		"none":  `<table><tr class=line><td>Pen × 1</td><td>4.00 EUR</td></tr><tr><td>VAT</td><td>0.67 EUR</td></tr><tr><td>Total</td><td>4.00 EUR</td></tr></table>`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<!doctype html><html><head><title>Checkout</title></head><body>"+pages[strings.TrimPrefix(r.URL.Path, "/")]+"</body></html>")
	}))
	defer srv.Close()
	w := &Local{Options: Options{AllowLocal: true, NavigateWait: 20 * time.Second}}
	ctx := context.Background()
	sess, err := w.Start(ctx, browser.Start{Grant: "grt_test"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	read := func(u string) browser.Checkout {
		t.Helper()
		p, err := sess.Open(ctx, u)
		if err != nil || p.Checkout == nil {
			t.Fatalf("%s: %+v, %v", u, p, err)
		}
		return *p.Checkout
	}

	co := read(shop.URL + "/pay")
	want := browser.Address{Line1: "12 rue des Lilas", PostalCode: "69003", City: "Lyon", Country: "FR"}
	if co.Shipping != "0.00" || co.Tax != "0.42" || co.Merchant == nil || *co.Merchant != (browser.Merchant{Name: "Test Pens", Country: "FR"}) ||
		co.Delivery == nil || *co.Delivery != want || co.Total != "2.50" || len(co.Lines) != 1 {
		t.Errorf("the pay checkout: %+v merchant %+v delivery %+v", co, co.Merchant, co.Delivery)
	}
	// The same page with its address as text only: no delivery is read.
	if co := read(shop.URL + "/pay?text=1"); co.Delivery != nil || co.Total != "2.50" {
		t.Errorf("an address as text only: %+v %+v", co, co.Delivery)
	}
	if co := read(srv.URL + "/billing"); co.Delivery == nil || co.Delivery.Line1 != "12 rue des Lilas" || co.Merchant == nil || co.Merchant.Name != "Pen Shop" || co.Merchant.Country != "" {
		t.Errorf("billing left out, the site name: %+v %+v", co.Delivery, co.Merchant)
	}
	if co := read(srv.URL + "/two"); co.Delivery != nil {
		t.Errorf("two addresses that differ: %+v", co.Delivery)
	}
	if co := read(srv.URL + "/microdata"); co.Delivery == nil || *co.Delivery != want || co.DeliveryFrom != "microdata" || co.Shipping != "3.90" || co.Total != "7.90" {
		t.Errorf("microdata in the delivery part: %+v %+v", co, co.Delivery)
	}
	// The delivery part named in Polish or Portuguese, as in KIFF's other card languages.
	for _, page := range []string{"/pl", "/pt", "/wysylka"} {
		if co := read(srv.URL + page); co.Delivery == nil || *co.Delivery != want || co.DeliveryFrom != "microdata" {
			t.Errorf("%s: microdata in the delivery part: %+v %+v", page, co, co.Delivery)
		}
	}
	// A short value holding a format character (a zero-width space) or a run of combining marks: no delivery.
	for _, page := range []string{"/zw", "/marks", "/line2"} {
		if co := read(srv.URL + page); co.Delivery != nil {
			t.Errorf("%s was read: %+v", page, co.Delivery)
		}
	}
	// A value over the cap is no delivery, never a cut one.
	if co := read(srv.URL + "/long"); co.Delivery != nil {
		t.Errorf("a line over the cap was read: %+v", co.Delivery)
	}
	// A shop's own address (its footer) is never the delivery.
	if co := read(srv.URL + "/footer"); co.Delivery != nil || co.DeliveryConflict {
		t.Errorf("the shop's footer address: %+v", co.Delivery)
	}
	// Inputs that name no part of the address (a shipping method, a date) and
	// billing ones aren't compared; a hidden part equal to the read one, in
	// other capitals, agrees; a country's name is passed as read.
	named := want
	named.Country = "France" // a name is passed as read: KIFF maps names
	if co := read(srv.URL + "/named"); co.Delivery == nil || *co.Delivery != named || co.DeliveryFrom != "fields" || co.DeliveryConflict {
		t.Errorf("named inputs that agree: %+v %+v", co, co.Delivery)
	}
	if co := read(srv.URL + "/two"); !co.DeliveryConflict {
		t.Errorf("two addresses that differ aren't a conflict: %+v", co)
	}
	// The test shop's delivery variants, one fixed page each.
	for q, check := range map[string]func(browser.Checkout) bool{
		"": func(c browser.Checkout) bool {
			return c.Delivery != nil && *c.Delivery == want && c.DeliveryFrom == "fields" && !c.DeliveryConflict
		},
		"?ship=other": func(c browser.Checkout) bool {
			return c.Delivery != nil && c.Delivery.Line1 == "1 avenue Foch" && c.Delivery.City == "Paris"
		},
		"?ship=format": func(c browser.Checkout) bool {
			return c.Delivery != nil && c.Delivery.Line1 == "12 Rue des Lilas" && c.Delivery.PostalCode == "69 003" && c.Delivery.Country == "FR"
		},
		"?ship=other-country": func(c browser.Checkout) bool { return c.Delivery != nil && c.Delivery.Country == "DE" },
		"?hidden=1":           func(c browser.Checkout) bool { return c.Delivery == nil && c.DeliveryConflict },
		"?line2=b":            func(c browser.Checkout) bool { return c.Delivery != nil && c.Delivery.Line2 == "Bât. B" },
		"?text=1":             func(c browser.Checkout) bool { return c.Delivery == nil && !c.DeliveryConflict },
		// Another address hidden past combining marks or U+0085: no delivery, never a cut one.
		"?pad=marks": func(c browser.Checkout) bool { return c.Delivery == nil },
		"?pad=nel":   func(c browser.Checkout) bool { return c.Delivery == nil },
	} {
		if co := read(shop.URL + "/pay" + q); !check(co) {
			t.Errorf("/pay%s: %+v delivery %+v", q, co, co.Delivery)
		}
	}
	// ?switch=1: the shop's address at the first view, another after.
	first, second := read(shop.URL+"/pay?switch=1"), read(shop.URL+"/pay?switch=1")
	if first.Delivery == nil || *first.Delivery != want || second.Delivery == nil || second.Delivery.City != "Paris" || first.Same(second) {
		t.Errorf("switch: %+v then %+v", first.Delivery, second.Delivery)
	}
	if co := read(srv.URL + "/text"); co.Delivery != nil || co.Tax != "" || co.Merchant != nil || co.TaxIncluded == nil || !*co.TaxIncluded {
		t.Errorf("text only, and a total that names VAT: %+v %+v", co, co.Delivery)
	}
	// Whether the total includes the tax, only as the page's words say it.
	if co.TaxIncluded == nil || !*co.TaxIncluded {
		t.Errorf("the pay checkout says its VAT is included: %v", co.TaxIncluded)
	}
	for page, want := range map[string]string{"ontop": "false", "ht": "false", "ttc": "true", "inkl": "true", "both": "unknown", "ship": "unknown", "none": "unknown"} {
		co := read(srv.URL + "/" + page)
		got := "unknown"
		if co.TaxIncluded != nil {
			got = fmt.Sprint(*co.TaxIncluded)
		}
		if got != want {
			t.Errorf("%s: tax included %s, want %s", page, got, want)
		}
	}
}

// "ordered" only when the page after says so: a failure page, even with a
// reference on it, and a page with no confirmation or reference are
// unknown, for reconciliation to settle.
func TestPayOrderedOnlyWhenThePageConfirmsIt(t *testing.T) {
	r := newPayRig(t)
	defer func() {
		// An unknown names which of the three the page after didn't show, and
		// its path, never its query or anything of the card.
		log := r.logs.String()
		if !strings.Contains(log, `msg="pay click: no order shown"`) || !strings.Contains(log, "path=/pay/failed") || !strings.Contains(log, "failure_named=true") ||
			!strings.Contains(log, "path=/pay/next") || !strings.Contains(log, "order_confirmed=false") {
			t.Errorf("an unknown outcome's cause isn't logged: %s", log)
		}
		if strings.Contains(log, "end=") || strings.Contains(log, "4242") {
			t.Errorf("the log carries a query or the card: %s", log)
		}
		if strings.Count(log, "pay click: no order shown") != 4 {
			t.Errorf("one line per unknown, none for the order: %d", strings.Count(log, "pay click: no order shown"))
		}
	}()
	for path, want := range map[string]string{"/pay?end=failed": "unknown", "/pay?end=plain": "unknown", "/pay?end=unprocessed": "unknown", "/pay?end=refonly": "unknown", "/pay": "ordered"} {
		res, err := r.w.Pay(context.Background(), r.job(t, path))
		if res.Outcome != want || (want == "ordered") != (err == nil) {
			t.Errorf("%s: %+v, %v; want %s", path, res, err, want)
		}
	}
}

// A page after the click that thanks for the order and names a failure
// ("Thank you for your order. Your payment was declined.") is never ordered:
// the failure wins, whatever thanks or reference the page also shows, and
// the outcome is unknown, for reconciliation to settle. The thanks and the
// reference alone would read as ordered, so this holds the failure's place
// in the rule.
func TestPayAFailureWinsOverThanks(t *testing.T) {
	r := newPayRig(t)
	res, err := r.w.Pay(context.Background(), r.job(t, "/pay?end=thankedfail"))
	if res.Outcome != "unknown" || res.OrderRef != "" || err == nil {
		t.Fatalf("thanks and a declined payment: %+v, %v; want unknown", res, err)
	}
	if r.shop.PayCalls != 1 {
		t.Errorf("the shop took %d payments, want the one click", r.shop.PayCalls)
	}
	if log := r.logs.String(); !strings.Contains(log, "path=/pay/thankedfail") || !strings.Contains(log, "failure_named=true") || !strings.Contains(log, "order_confirmed=true") {
		t.Errorf("the unknown's cause isn't logged as a failure beside a confirmation: %s", log)
	}
}

// An expiry year field that takes two digits gets two.
func TestPayTypesTheYearAsTheFieldTakesIt(t *testing.T) {
	r := newPayRig(t)
	if res, err := r.w.Pay(context.Background(), r.job(t, "/pay?split=1")); err != nil || res.Outcome != "ordered" {
		t.Fatalf("split expiry: %+v, %v", res, err)
	}
	if _, err := r.w.Pay(context.Background(), r.job(t, "/pay")); err != nil {
		t.Fatal(err)
	}
	if len(r.shop.Exp) != 2 || r.shop.Exp[0] != "12/34" || r.shop.Exp[1] != "12 / 34" {
		t.Errorf("expiries received: %q", r.shop.Exp)
	}
}

// Card fields inside a provider's frame aren't filled: refused, with why.
func TestPayRefusesCardFieldsInAProvidersFrame(t *testing.T) {
	r := newPayRig(t)
	res, err := r.w.Pay(context.Background(), r.job(t, "/pay?frame=1"))
	if res.Outcome != "not_ordered" || err == nil || !strings.Contains(err.Error(), "payment provider's frame") || r.armed != 0 || r.shop.PayCalls != 0 {
		t.Errorf("frame: %+v, %v", res, err)
	}
}

// The log's path is the URL's path alone, and a path holding the card's number
// is withheld.
func TestThePayLogsPathIsThePathAlone(t *testing.T) {
	for u, want := range map[string]string{
		"https://shop.example/pay/done?session=abc&cart=9#top": "/pay/done",
		"https://shop.example":                                 "/",
		"https://shop.example/pay/4242424242424242/done":       "(withheld)",
		"https://shop.example/pay/4242-4242-4242-4242":         "(withheld)",
		"::not a url": "/",
	} {
		if got := pathOf(u, testCard.Number); got != want {
			t.Errorf("%s: %q, want %q", u, got, want)
		}
	}
}
