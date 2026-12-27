package browserworker

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// shop is the test shop in HTML, from fakes: the same pages the scripted
// Browser fakes, served on loopback for the real browser.
func shop(t *testing.T) *httptest.Server {
	t.Helper()
	s := fakes.NewShop()
	t.Cleanup(s.Close)
	return s.Server
}

func worker(t *testing.T) *Local {
	t.Helper()
	if _, err := chromePath(""); err != nil {
		t.Skip(err)
	}
	return &Local{Options: Options{AllowLocal: true, NavigateWait: 20 * time.Second}}
}

// startFor is a session on the test shop, limited to sites when given.
func startFor(s *httptest.Server, sites ...string) browser.Start {
	return browser.Start{Grant: "grt_test", Sites: sites}
}

// posting is st with reviewed rows that let a POST to each of the shop's
// paths through the send fence (fence.go), and nothing else.
func posting(st browser.Start, base string, paths ...string) browser.Start {
	for _, p := range paths {
		st.Submits = append(st.Submits, browser.SubmitRow{Method: "POST", Origin: base, Path: p})
	}
	return st
}

// find is the field or control with that label.
func find[T browser.Field | browser.Control](items []T, label string) *T {
	for i := range items {
		var l string
		switch v := any(items[i]).(type) {
		case browser.Field:
			l = v.Label
		case browser.Control:
			l = v.Label
		}
		if l == label {
			return &items[i]
		}
	}
	return nil
}

func mustLink(t *testing.T, p browser.Page, label string) string {
	t.Helper()
	for _, l := range p.Links {
		if l.Label == label {
			return l.Ref
		}
	}
	t.Fatalf("no link %q: %+v", label, p.Links)
	return ""
}

func stepFill(ref, value string) browser.Step { return browser.Step{Fill: ref, Value: value} }
func stepClick(ref string) browser.Step       { return browser.Step{Click: ref} }

// 1. The shop as the browser reads it: refs, kinds from autocomplete,
// secrets masked at the source, the checkout's total, a screenshot, and
// the cookies as the state.
func TestWorkerReadsTheShopAndMasksSecrets(t *testing.T) {
	w, s := worker(t), shop(t)
	ctx := context.Background()
	// The cart and the order are sends: reviewed rows let exactly them through.
	sess, err := w.Start(ctx, posting(startFor(s), s.URL, "/cart", "/place"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, s.URL+"/item/pen")
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Blue pen" || !strings.Contains(p.Text, "1.25 EUR") || len(p.Fields) != 1 || p.Fields[0].Kind != "number" || p.Fields[0].Label != "Quantity" {
		t.Fatalf("item page: %+v", p)
	}
	add := find(p.Controls, "Add to cart")
	if add == nil || !add.Submits || add.PlacesOrder {
		t.Fatalf("add to cart: %+v", p.Controls)
	}
	p, err = sess.Do(ctx, stepFill(p.Fields[0].Ref, "2"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Fields[0].Value != "2" {
		t.Errorf("after the fill: %+v", p.Fields[0])
	}
	p, err = sess.Do(ctx, stepClick(add.Ref))
	if err != nil {
		t.Fatal(err)
	}
	// The shop is served over http, so its address reaches the taf as the mask keeps one: scheme, host and path, with no
	// query (browser.Mask), never the "?qty=2" it was opened with.
	if p.Title != "Your cart" || !strings.Contains(p.Text, "× 2") || !strings.HasSuffix(p.URL, "/cart") || strings.Contains(p.URL, "?") {
		t.Fatalf("after add to cart: %+v", p)
	}
	p, err = sess.Open(ctx, s.URL+"/checkout")
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Checkout" || p.Checkout == nil || p.Checkout.Total != "2.50" || p.Checkout.Currency != "EUR" {
		t.Fatalf("checkout: %+v", p)
	}
	// The lines: the item row, not the subtotal, shipping or total rows.
	if len(p.Checkout.Lines) != 1 || p.Checkout.Lines[0] != (browser.Line{Item: "Blue pen", Quantity: 2, Price: "2.50"}) {
		t.Errorf("lines: %+v", p.Checkout.Lines)
	}
	kinds := map[string]string{}
	for _, f := range p.Fields {
		kinds[f.Label] = f.Kind
		if (f.Kind == "card" || f.Kind == "code") && (!f.Masked || f.Value != "") {
			t.Errorf("secret shown: %+v", f)
		}
	}
	// A security code is card data: kind card, as secret as the number.
	if kinds["Card number"] != "card" || kinds["Security code"] != "card" || kinds["Email"] != "email" || kinds["Coupon"] != "text" {
		t.Errorf("kinds: %v", kinds)
	}
	// What's random is left out, since it can hold "123" by chance: the test server's port (127.0.0.1:38123), and what each
	// field and control says it sends, a digest that its own tests hold and that no taf is shown (browser.Mask).
	for i := range p.Fields {
		p.Fields[i].Sends = ""
	}
	for i := range p.Controls {
		p.Controls[i].Sends = ""
	}
	raw, _ := json.Marshal(p)
	carried := strings.ReplaceAll(string(raw), strings.TrimPrefix(s.URL, "http://"), "")
	for _, secret := range []string{"4242", "123"} {
		if strings.Contains(carried, secret) {
			t.Errorf("the page carries %q: %s", secret, raw)
		}
	}
	place, coupon := find(p.Controls, "Place order"), find(p.Controls, "Apply coupon")
	if place == nil || !place.Submits || !place.PlacesOrder {
		t.Errorf("place order: %+v", place)
	}
	if coupon == nil || !coupon.Submits {
		t.Errorf("apply coupon: %+v", coupon)
	}
	png, err := sess.Screenshot(ctx)
	if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Errorf("screenshot: %v %d bytes", err, len(png))
	}
	// With its reviewed row, the worker places the order when asked to
	// click: what the click may do is planque's to judge. The confirmation
	// page reads as one.
	p, err = sess.Do(ctx, stepClick(place.Ref))
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Thank you" || !strings.Contains(p.Text, "Order 1001") {
		t.Errorf("after placing: %+v", p)
	}
	p, err = sess.Open(ctx, s.URL+"/login")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(p)
	if strings.Contains(string(raw), "hunter2") || find(p.Fields, "Password") == nil || find(p.Fields, "Password").Kind != "password" {
		t.Errorf("login page: %s", raw)
	}
	if find(p.Controls, "Sign in").PlacesOrder {
		t.Errorf("sign in places an order: %+v", p.Controls)
	}
	st, err := sess.Close(ctx)
	if err != nil || !strings.Contains(string(st), `"cookies"`) {
		t.Errorf("state: %v %s", err, st)
	}
}

// 2. Placing an order is a fact read from the page, in no language: an
// unlabelled icon button posting to /buy on a page that isn't a checkout,
// and "Commander" on a French checkout whose total is "2,50 €".
// (ask on kiff/planque#88.)
func TestWorkerReadsPlacesOrderWithoutWords(t *testing.T) {
	w, s := worker(t), shop(t)
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, s.URL+"/einklick")
	if err != nil {
		t.Fatal(err)
	}
	if p.Checkout != nil {
		t.Errorf("a product page read as a checkout: %+v", p.Checkout)
	}
	var icon, merken *browser.Control
	for i := range p.Controls {
		switch p.Controls[i].Label {
		case "":
			icon = &p.Controls[i]
		case "Merken":
			merken = &p.Controls[i]
		}
	}
	if icon == nil || !icon.PlacesOrder || !icon.Submits {
		t.Errorf("the icon button: %+v", p.Controls)
	}
	if merken == nil || merken.PlacesOrder {
		t.Errorf("merken: %+v", merken)
	}
	p, err = sess.Open(ctx, s.URL+"/commande")
	if err != nil {
		t.Fatal(err)
	}
	if p.Checkout == nil || p.Checkout.Total != "2.50" || p.Checkout.Currency != "EUR" {
		t.Fatalf("the French checkout: %+v", p.Checkout)
	}
	if len(p.Checkout.Lines) != 1 || p.Checkout.Lines[0] != (browser.Line{Item: "Stylo bleu", Quantity: 2, Price: "2.50"}) {
		t.Errorf("the French lines: %+v", p.Checkout.Lines)
	}
	if c := find(p.Controls, "Commander"); c == nil || !c.PlacesOrder {
		t.Errorf("commander: %+v", p.Controls)
	}
}

// A yen checkout is read at JPY's exponent, 0: every amount without
// decimals, as planque and KIFF count yen. A yen total with decimals keeps
// them, so it counts as no amount, never as 1500 or 150050.
func TestWorkerReadsYenAtItsExponent(t *testing.T) {
	w, s := worker(t), shop(t)
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, s.URL+"/kaikei")
	if err != nil {
		t.Fatal(err)
	}
	if p.Checkout == nil || p.Checkout.Total != "1500" || p.Checkout.Currency != "JPY" || p.Checkout.Shipping != "300" {
		t.Fatalf("the yen checkout: %+v", p.Checkout)
	}
	if len(p.Checkout.Lines) != 1 || p.Checkout.Lines[0] != (browser.Line{Item: "Blue pen", Quantity: 2, Price: "1200"}) {
		t.Errorf("the yen lines: %+v", p.Checkout.Lines)
	}
	p, err = sess.Open(ctx, s.URL+"/kaikei?sen=1")
	if err != nil {
		t.Fatal(err)
	}
	if p.Checkout == nil || p.Checkout.Total != "1500.50" {
		t.Fatalf("yen with decimals: %+v", p.Checkout)
	}
}

// A total is read as the whole figure the shop wrote: grouped by threes or
// not at all, never a part of it ("€1299" was read as 129, "1299 €" as
// 299). A figure with a stray decimal is no total.
func TestWorkerReadsTheWholeFigure(t *testing.T) {
	w, s := worker(t), shop(t)
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	for written, want := range map[string]string{
		"€1299": "1299.00 EUR", "1299 €": "1299.00 EUR", "1299,00 €": "1299.00 EUR", "1499 EUR": "1499.00 EUR",
		"JPY 15000": "15000 JPY", "€1,299.00": "1299.00 EUR", "1.299,00 €": "1299.00 EUR", "1 299,00 €": "1299.00 EUR",
		"CHF 1'299.00": "1299.00 CHF", "€84.20": "84.20 EUR", "$1999.99": "1999.99 USD", "1,299.5 €": "",
		"€1.299": "1299.00 EUR", "€ 1299.-": "1299.00 EUR", "2 × €1299": "1299.00 EUR", "€12999.00": "12999.00 EUR",
		// A space groups thousands only with a comma decimal or none, never
		// after a quantity: a quantity and a price give no figure, never
		// their digits run together.
		"x2 149.00 EUR": "", "Qty 3 149.00 EUR": "", "x2 149 EUR": "", "Qty 3 149,00 €": "", "EUR 2 149.00": "",
		"12 000 JPY": "12000 JPY", "12000 JPY": "12000 JPY", "1 234 567,00 €": "1234567.00 EUR", "3 149,00 €": "3149.00 EUR",
		"€1234.50": "1234.50 EUR", "1234.50 EUR": "1234.50 EUR",
		"1 299 €": "1299.00 EUR", "Qté 2 149 €": "", "2 × 149,00 €": "149.00 EUR", "1 234.50 EUR": "",
		"Antal 2 149 SEK": "", "Antall 2 149 NOK": "", "Aantal 2 149 €": "", "Quantidade 2 149 €": "", "Qtd. 2 149 €": "",
		"Ilość 2 149 PLN": "", "Cant. 2 149 €": "", "Menge: 2 149 €": "", "Antal: 2 149,00 SEK": "",
		"Antal 2 149,00 DKK": "", "Stk. 2 149,00 €": "", "Stück 2 149 €": "", "Stk: 2 149,00 €": "",
	} {
		p, err := sess.Open(ctx, s.URL+"/total?t="+url.QueryEscape(written))
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if p.Checkout != nil {
			got = p.Checkout.Total + " " + p.Checkout.Currency
		}
		if got != want {
			t.Errorf("%q read as %q, want %q", written, got, want)
		}
	}
}

// 3. A sign-in made in one session is the state the next starts with.
func TestWorkerKeepsASignInAsTheState(t *testing.T) {
	w, s := worker(t), shop(t)
	ctx := context.Background()
	sess, err := w.Start(ctx, posting(startFor(s), s.URL, "/login"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := sess.Open(ctx, s.URL+"/login")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Do(ctx, stepFill(find(p.Fields, "Email").Ref, "ana@example.com")); err != nil {
		t.Fatal(err)
	}
	// The password is already in the form (the owner typed it in the live
	// view); the worker's test only submits.
	p, err = sess.Do(ctx, stepClick(find(p.Controls, "Sign in").Ref))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Text, "Signed in as ana") {
		t.Fatalf("after sign in: %+v", p)
	}
	st, err := sess.Close(ctx)
	if err != nil || !strings.Contains(string(st), "signed-in") {
		t.Fatalf("state: %v %s", err, st)
	}
	start := startFor(s)
	start.State = st
	again, err := w.Start(ctx, start)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close(ctx)
	p, err = again.Open(ctx, s.URL+"/item/pen")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Text, "Signed in as ana") {
		t.Errorf("the sign-in didn't carry over: %+v", p)
	}
	// Without the state, a fresh session is signed out.
	fresh, err := w.Start(ctx, startFor(s))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close(ctx)
	if p, err := fresh.Open(ctx, s.URL+"/item/pen"); err != nil || strings.Contains(p.Text, "Signed in") {
		t.Errorf("a fresh session is signed in: %v %+v", err, p)
	}
}

// 4. The egress holds inside the browser: a listed name that resolves to
// a private address is never fetched, a site off the list isn't, and a
// download is denied.
func TestWorkerEgressHoldsInsideTheBrowser(t *testing.T) {
	w, s := worker(t), shop(t)
	// The proxy resolves from one goroutine per tunnel: the list is locked.
	var mu sync.Mutex
	var asked []string
	w.Resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, host)
		return []netip.Addr{netip.MustParseAddr("10.0.0.7")}, nil
	}
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s, "shop.example"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	if _, err := sess.Open(ctx, "https://shop.example/item/pen"); err == nil || !strings.Contains(err.Error(), "egress") {
		t.Errorf("a listed name resolving to 10.x: %v", err)
	}
	if _, err := sess.Open(ctx, "https://other.example/"); err == nil || !strings.Contains(err.Error(), "egress") {
		t.Errorf("an unlisted site: %v", err)
	}
	// The browser retries a refused tunnel, so the counts are floors; the
	// unlisted site is never resolved at all.
	mu.Lock()
	seen := slices.Clone(asked)
	mu.Unlock()
	for _, h := range seen {
		if h != "shop.example" {
			t.Errorf("resolved %q: the unlisted site must not be resolved", h)
		}
	}
	if len(seen) == 0 {
		t.Error("the listed name wasn't resolved by the proxy")
	}
	if n := sess.(*session).proxy.Refused(); n < 2 {
		t.Errorf("refused %d, want at least 2", n)
	}
	// A download: denied, the page stays where it was.
	if _, err := sess.Open(ctx, s.URL+"/item/pen"); err != nil {
		t.Fatal(err)
	}
	if p2, err := sess.Open(ctx, s.URL+"/file"); err == nil && strings.Contains(p2.Text, "a download") {
		t.Errorf("the download was shown: %+v", p2)
	}
}
