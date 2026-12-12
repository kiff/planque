package browser

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"strings"
	"testing"
	"time"
)

// A checkout page as a worker reads it: a card field, a security code,
// and a control that places the order.
func checkoutPage() Page {
	return Page{URL: "https://shop.example/checkout", Title: "Checkout",
		Fields: []Field{
			{Ref: "f1", Label: "Email", Kind: "email", Value: "ana@example.com"},
			{Ref: "f2", Label: "Card number", Kind: "card", Value: "4242 4242 4242 4242"},
			{Ref: "f3", Label: "Security code", Kind: "code", Value: "123"},
			{Ref: "f4", Label: "Password", Kind: "password", Value: "hunter2"},
		},
		Controls: []Control{{Ref: "c1", Label: "Place order", Submits: true}, {Ref: "c2", Label: "Apply coupon", Submits: true}, {Ref: "c3", Label: "Back"}},
		Links:    []Link{{Ref: "l1", Label: "Terms", URL: "https://shop.example/terms"}}}
}

// Every step that would pay, or type a secret, is refused with its code;
// the page's other steps run.
func TestRefuseKeepsMoneyAndSecretsOutOfSteps(t *testing.T) {
	p := checkoutPage()
	for _, c := range []struct {
		name string
		step Step
		code string
	}{
		{"placing the order", Step{Click: "c1"}, CodePaymentStep},
		{"submitting on a payment page", Step{Click: "c2"}, CodePaymentStep},
		{"typing a card number", Step{Fill: "f2", Value: "4000"}, CodePaymentStep},
		{"typing a security code", Step{Fill: "f3", Value: "999"}, CodeSecretField},
		{"typing a password", Step{Fill: "f4", Value: "x"}, CodeSecretField},
		{"selecting in a password", Step{Select: "f4", Option: "x"}, CodeSecretField},
		{"a field that isn't there", Step{Fill: "f9", Value: "x"}, CodeRefUnknown},
		{"a control that isn't there", Step{Click: "c9"}, CodeRefUnknown},
		{"typing an email", Step{Fill: "f1", Value: "b@example.com"}, ""},
		{"a line break typed into the email", Step{Fill: "f1", Value: "b@example.com\n", Keys: true}, CodePaymentStep},
		{"a line break set whole into the email", Step{Fill: "f1", Value: "b@example.com\n"}, ""},
		{"a plain click on a payment page", Step{Click: "c3"}, CodePaymentStep},
		{"a plain link on a payment page", Step{Click: "l1"}, CodePaymentStep},
	} {
		code, why := Refuse(p, c.step)
		if code != c.code {
			t.Errorf("%s: %q (%s), want %q", c.name, code, why, c.code)
		}
		if code != "" && why == "" {
			t.Errorf("%s: a refusal with no words", c.name)
		}
	}
	// On a page that doesn't pay, a submit runs.
	form := Page{Fields: []Field{{Ref: "f1", Label: "Name", Kind: "text"}}, Controls: []Control{{Ref: "c1", Label: "Search", Submits: true}}}
	if code, why := Refuse(form, Step{Click: "c1"}); code != "" {
		t.Errorf("a search submit: %s %s", code, why)
	}
	// A line break typed key by key into a one-line field is Enter: it runs
	// off a payment page; in a textarea it's text, even on a checkout.
	if code, why := Refuse(form, Step{Fill: "f1", Value: "Ana\n", Keys: true}); code != "" {
		t.Errorf("a typed line break off a payment page: %s %s", code, why)
	}
	notes := Page{Checkout: &Checkout{Total: "2.50", Currency: "EUR"}, Fields: []Field{{Ref: "f1", Label: "Delivery notes", Kind: "textarea"}}}
	if code, why := Refuse(notes, Step{Fill: "f1", Value: "Leave it\nat the door", Keys: true}); code != "" {
		t.Errorf("a line break in a checkout's textarea: %s %s", code, why)
	}
	// A control whose words pay is refused even off a payment page.
	buy := Page{Controls: []Control{{Ref: "c1", Label: "Buy now"}}}
	if code, _ := Refuse(buy, Step{Click: "c1"}); code != CodePaymentStep {
		t.Errorf("buy now: %s", code)
	}
	// On a checkout, every control is refused, whatever it says and in
	// whatever language, labelled or not, and so is every link.
	fr := Page{Checkout: &Checkout{Total: "2.50", Currency: "EUR"},
		Controls: []Control{{Ref: "cmd", Label: "Commander", Submits: true}, {Ref: "icon", Label: ""}, {Ref: "zb", Label: "Jetzt kaufen"}, {Ref: "cp", Label: "Code promo", Submits: true}},
		Links:    []Link{{Ref: "cgv", Label: "CGV", URL: "https://shop.example/cgv"}}}
	for _, ref := range []string{"cmd", "icon", "zb", "cp"} {
		if code, _ := Refuse(fr, Step{Click: ref}); code != CodePaymentStep {
			t.Errorf("checkout control %s: %s", ref, code)
		}
	}
	if code, why := Refuse(fr, Step{Click: "cgv"}); code != CodePaymentStep {
		t.Errorf("a checkout's link: %s %s", code, why)
	}
	// A one-click buy on a product page, in any of the languages.
	for _, label := range []string{"Kaufen", "Comprar", "Acheter", "Acquista ora", "Koop nu", "Comprar agora", "Commander", "Bestellen", "Pagar"} {
		one := Page{Controls: []Control{{Ref: "c1", Label: label}}}
		if code, _ := Refuse(one, Step{Click: "c1"}); code != CodePaymentStep {
			t.Errorf("one-click %q: %s", label, code)
		}
	}
	// The worker's fact, with no words at all.
	fact := Page{Controls: []Control{{Ref: "c1", Label: "", PlacesOrder: true}}}
	if code, _ := Refuse(fact, Step{Click: "c1"}); code != CodePaymentStep {
		t.Errorf("places_order fact: %s", code)
	}
}

func TestPaymentPages(t *testing.T) {
	if !Payment(checkoutPage()) {
		t.Error("a checkout with a card field isn't a payment page")
	}
	if !Payment(Page{PaymentFrame: true}) {
		t.Error("a payment frame isn't a payment page")
	}
	if !Payment(Page{Controls: []Control{{Ref: "c", Label: "Confirm and pay"}}}) {
		t.Error("confirm and pay isn't a payment page")
	}
	if Payment(Page{Fields: []Field{{Ref: "f", Label: "Password", Kind: "password"}}, Controls: []Control{{Ref: "c", Label: "Sign in", Submits: true}}}) {
		t.Error("a sign-in page is taken for a payment page")
	}
	for _, label := range []string{"Pay now", "Place your order", "Buy", "Complete purchase", "Subscribe", "PAY"} {
		if !Pays(Control{Label: label}) {
			t.Errorf("%q doesn't pay", label)
		}
	}
	for _, label := range []string{"Zur Kasse gehen", "Panier", "Suchen", "Añadir al carrito", "Aggiungi al carrello", "Weiter"} {
		if Pays(Control{Label: label}) {
			t.Errorf("%q pays", label)
		}
	}
	for _, label := range []string{"Search", "Add to cart", "Payment methods", "Sign in", "Repay history"} {
		if Pays(Control{Label: label}) {
			t.Errorf("%q pays", label)
		}
	}
}

// A card number shown in a page's text, or echoed in a plain field, is
// masked to its last four digits (#86: a secret in a page's text); other
// numbers stay.
func TestMaskTextHidesCardNumbersInText(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Paying with card 4242 4242 4242 4242 ending soon", "Paying with card •••• 4242 ending soon"},
		{"card 4242424242424242.", "card •••• 4242."},
		{"card 4242-4242-4242-4242", "card •••• 4242"},
		{"tab 4242\t4242\t4242\t4242 end", "tab •••• 4242 end"},
		{"slash 4242/4242/4242/4242 end", "slash •••• 4242 end"},
		{"underscore x 4242_4242_4242_4242 end", "underscore x •••• 4242 end"},
		{"A date 2026/11/29 and 12/31/2026 stay.", "A date 2026/11/29 and 12/31/2026 stay."},
		{"Amex 3782 822463 10005", "Amex •••• 0005"},
		{"Order 1001, total 2.50 EUR, ref 123456789012", "Order 1001, total 2.50 EUR, ref 123456789012"}, // fails Luhn
		{"Phone +33 6 12 34 56 78", "Phone +33 6 12 34 56 78"},
		{"IBAN-like 1234567890123456", "IBAN-like 1234567890123456"}, // fails Luhn
		{"", ""},
	} {
		if got := MaskText(c.in); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
	p := Mask(Page{Title: "Receipt 4242 4242 4242 4242", Text: "Card 4242 4242 4242 4242 charged",
		Fields: []Field{{Ref: "f1", Label: "Note", Kind: "text", Value: "paid with 4242424242424242"}}}, 0)
	if strings.Contains(mustJSON(p), "4242 4242") || strings.Contains(mustJSON(p), "4242424242424242") {
		t.Errorf("the card number shows: %s", mustJSON(p))
	}
}

// Invariant: a card number with other digits next to it (an expiry, a code, an order number) is masked all the same
// Category: privacy
// Attack: digits written beside the card number, so the whole run fails the Luhn check and is let through
// Refused: none; the card number's own digits are masked, the digits beside it stay
func TestMaskTextFindsACardNumberWithDigitsNextToIt(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"4242424242424242 12/29 123", "•••• 4242 12/29 123"},
		{"4242424242424242 1", "•••• 4242 1"},
		{"Order 12 4242424242424242", "Order 12 •••• 4242"},
		{"4242 4242 4242 4242 exp 12/29", "•••• 4242 exp 12/29"},
		{"4242 4242 4242 4242 1229", "•••• 4242 1229"},
		{"card 4242 4242 4242 4242 12/29 cvc 123", "card •••• 4242 12/29 cvc 123"},
		{"card4242424242424242", "card•••• 4242"},
		{"1 4242424242424242 then 4000056655665556 3", "1 •••• 4242 then •••• 5556 3"},
		{"Amex 3782 822463 10005 exp 12/29", "Amex •••• 0005 exp 12/29"},
		{"Amex 3782 822463 10005 1229", "Amex •••• 0005 1229"},
		// A card number with a separator between any two digits is still the whole run, as before.
		{"4 2 4 2 4 2 4 2 4 2 4 2 4 2 4 2", "•••• 4242"},
		// Numbers that aren't a card number stay as written: inside a run, only a card's shape is checked.
		{"Phone +33 6 12 34 56 78, 75001 Paris", "Phone +33 6 12 34 56 78, 75001 Paris"},
		{"+33 6 12 34 56 78 75001", "+33 6 12 34 56 78 75001"},
		{"12.99 14.99 9.99 19.99 24.99 7.49", "12.99 14.99 9.99 19.99 24.99 7.49"},
		{"1 2 3 4 5 6 7 8 9 10 11 12 13 14 15", "1 2 3 4 5 6 7 8 9 10 11 12 13 14 15"},
		{"https://shop.example/2026/12/03/1234567890", "https://shop.example/2026/12/03/1234567890"},
		{"Order 1001 of 2026/12/03, 3 items", "Order 1001 of 2026/12/03, 3 items"},
	} {
		if got := MaskText(c.in); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
	// A long run of numbers is checked in bounded steps, and a card number deep inside it is still found.
	long := strings.Repeat("7 ", 100000) + "4242424242424242" + strings.Repeat(" 7", 100000)
	if got := MaskText(long); strings.Contains(got, "4242424242424242") || !strings.Contains(got, "•••• 4242") {
		t.Errorf("the card number in a long run shows")
	}
	start := time.Now()
	_ = MaskText(long)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("a run of 200,000 groups took %v: it should be linear", took)
	}
}

// A secret's value never reaches an agent, whatever the worker sent.
func TestMaskHidesSecretsAndCutsText(t *testing.T) {
	m := Mask(checkoutPage(), 0)
	for _, f := range m.Fields {
		if Secret(f) && (f.Value != "" || !f.Masked) {
			t.Errorf("%s: %+v", f.Label, f)
		}
		if !Secret(f) && f.Value == "" {
			t.Errorf("%s was masked", f.Label)
		}
	}
	for _, s := range []string{"4242", "123", "hunter2"} {
		if b := mustJSON(m); strings.Contains(b, s) {
			t.Errorf("the masked page carries %q", s)
		}
	}
	long := Mask(Page{Text: strings.Repeat("a", 100)}, 10)
	if long.Text != strings.Repeat("a", 10)+"\n(cut)" {
		t.Errorf("text wasn't cut: %q", long.Text)
	}
}

func TestAllowedSitesAndAddresses(t *testing.T) {
	sites := []string{"shop.example", "docs.example.org"}
	for _, c := range []struct{ url, code string }{
		{"https://shop.example/item/1", ""},
		{"https://www.shop.example/", ""},
		{"https://docs.example.org/page", ""},
		{"https://other.example/", CodeSiteNotListed},
		{"https://shop.example.evil/", CodeSiteNotListed},
		{"https://notshop.example/", CodeSiteNotListed},
		{"http://shop.example/", CodeBadURL},
		{"https://user:pw@shop.example/", CodeBadURL},
		{"file:///etc/passwd", CodeBadURL},
		{"", CodeBadURL},
		{"https://127.0.0.1/", CodeAddressPrivate},
		{"https://10.1.2.3/", CodeAddressPrivate},
		{"https://8.8.8.8/", CodeAddressPrivate},
		{"https://[::1]/", CodeAddressPrivate},
		{"https://localhost/", CodeAddressPrivate},
		{"https://planque/", CodeAddressPrivate},
		{"https://db.internal/", CodeAddressPrivate},
		{"https://printer.local/", CodeAddressPrivate},
	} {
		if code, why := Allowed(c.url, sites); code != c.code {
			t.Errorf("%s: %q (%s), want %q", c.url, code, why, c.code)
		}
	}
	// With no sites listed, any public site; local names and addresses still never.
	if code, _ := Allowed("https://anything.example/", nil); code != "" {
		t.Errorf("no list: %s", code)
	}
	if code, _ := Allowed("https://169.254.169.254/latest/", nil); code != CodeAddressPrivate {
		t.Errorf("no list, metadata address: %s", code)
	}
}

func TestCheckSite(t *testing.T) {
	for _, ok := range []string{"shop.example", "a-b.co.uk", "x1.example.org"} {
		if err := CheckSite(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"https://shop.example", "shop.example/path", "shop.example:443", "Shop.Example", "localhost", "intranet", "10.0.0.1", "db.internal", "-a.example", ""} {
		if err := CheckSite(bad); err == nil {
			t.Errorf("%q was taken for a site", bad)
		}
	}
}

func TestStepCheck(t *testing.T) {
	for _, ok := range []Step{{Fill: "f", Value: "x"}, {Fill: "f"}, {Select: "f", Option: "o"}, {Click: "c"}, {Click: "c", Submits: true}, {Press: "f", Key: "Enter", Submits: true}, {Fill: "f", Value: "x", Submits: true}} {
		if err := ok.Check(); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []Step{{}, {Fill: "f", Click: "c"}, {Click: "c", Value: "x"}, {Select: "f"}, {Fill: "f", Value: strings.Repeat("x", 4097)},
		// A select, a check, back and a scroll send nothing: a step that says
		// they submit is refused before either browser runs it.
		{Select: "f", Option: "o", Submits: true}, {Tick: "f", Submits: true}, {Back: true, Submits: true}, {Scroll: "down", Submits: true}, {Scroll: "c1", Submits: true}} {
		if err := bad.Check(); err == nil {
			t.Errorf("%+v passed", bad)
		}
	}
}

func TestCheckoutSame(t *testing.T) {
	a := Checkout{Lines: []Line{{Item: "Pen", Quantity: 2, Price: "1.25"}}, Total: "2.50", Currency: "EUR"}
	b := a
	b.Lines = []Line{{Item: "Pen", Quantity: 2, Price: "1.25"}}
	if !a.Same(b) {
		t.Error("the same checkout differs")
	}
	for _, o := range []Checkout{
		{Lines: a.Lines, Total: "2.51", Currency: "EUR"},
		{Lines: a.Lines, Total: "2.50", Currency: "USD"},
		{Lines: []Line{{Item: "Pen", Quantity: 3, Price: "1.25"}}, Total: "2.50", Currency: "EUR"},
		{Lines: nil, Total: "2.50", Currency: "EUR"},
	} {
		if a.Same(o) {
			t.Errorf("%+v taken as the same", o)
		}
	}
}

// Checkout.Same compares every field that's paid or shown before the
// payment: one changed field per case, from a checkout with all of them set,
// is a different checkout. Where the address was read is the one field it
// doesn't compare. A case for each: a later change that drops one from Same
// fails here, not on a shop.
func TestCheckoutSameComparesEachField(t *testing.T) {
	yes, no := true, false
	full := func() Checkout {
		return Checkout{Lines: []Line{{Item: "Pen", Quantity: 2, Price: "2.50"}}, Total: "8.40", Currency: "EUR",
			Shipping: "4.90", Tax: "1.00", TaxIncluded: &yes,
			Merchant:      &Merchant{Name: "Shop", Country: "FR"},
			Delivery:      &Address{Name: "E2E", Line1: "1 rue Test", Line2: "", PostalCode: "75001", City: "Paris", Region: "", Country: "FR"},
			DeliveryFrom:  "fields",
			StripeProfile: "profile_e2e_shop", StripeProfileFrom: "shop.example"}
	}
	if a, b := full(), full(); !a.Same(b) {
		t.Fatal("the same checkout, read twice, differs")
	}
	same := full()
	same.DeliveryFrom, same.StripeProfileFrom = "microdata", "www.shop.example"
	if !full().Same(same) {
		t.Error("where the address and the profile were read changed Same")
	}
	for _, c := range []struct {
		name   string
		change func(*Checkout)
	}{
		{"the shipping", func(c *Checkout) { c.Shipping = "0.00" }},
		{"the tax", func(c *Checkout) { c.Tax = "0.50" }},
		{"tax included, said the other way", func(c *Checkout) { c.TaxIncluded = &no }},
		{"tax included, no longer said", func(c *Checkout) { c.TaxIncluded = nil }},
		{"the merchant's name", func(c *Checkout) { c.Merchant = &Merchant{Name: "Other shop", Country: "FR"} }},
		{"the merchant's country", func(c *Checkout) { c.Merchant = &Merchant{Name: "Shop", Country: "DE"} }},
		{"no merchant", func(c *Checkout) { c.Merchant = nil }},
		{"the Stripe profile", func(c *Checkout) { c.StripeProfile = "profile_e2e_other" }},
		{"no Stripe profile", func(c *Checkout) { c.StripeProfile = "" }},
		{"the delivery's street", func(c *Checkout) { c.Delivery.Line1 = "2 rue Test" }},
		{"the delivery's second line", func(c *Checkout) { c.Delivery.Line2 = "Bâtiment B" }},
		{"the delivery's postal code", func(c *Checkout) { c.Delivery.PostalCode = "75002" }},
		{"the delivery's city", func(c *Checkout) { c.Delivery.City = "Lyon" }},
		{"the delivery's region", func(c *Checkout) { c.Delivery.Region = "IDF" }},
		{"the delivery's country", func(c *Checkout) { c.Delivery.Country = "BE" }},
		{"the delivery's name", func(c *Checkout) { c.Delivery.Name = "Someone else" }},
		{"no delivery", func(c *Checkout) { c.Delivery = nil }},
		{"a delivery conflict", func(c *Checkout) { c.DeliveryConflict = true }},
		{"a line's item", func(c *Checkout) { c.Lines[0].Item = "Pencil" }},
		{"the total", func(c *Checkout) { c.Total = "8.41" }},
		{"the currency", func(c *Checkout) { c.Currency = "USD" }},
	} {
		o := full()
		c.change(&o)
		if full().Same(o) || o.Same(full()) {
			t.Errorf("%s changed, and Same took it as the same checkout", c.name)
		}
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// A link can run the page's script instead of going anywhere, and a plain
// one can place an order (a GET to /place-order): one whose words pay is
// refused anywhere, and on a checkout or payment page no link is followed,
// whatever its address or words. Off them, a link is followed.
func TestALinkThatPaysOrIsOnACheckoutIsRefused(t *testing.T) {
	checkout := checkoutPage()
	checkout.Links = append(checkout.Links,
		Link{Ref: "l2", Label: "Continue", URL: "https://shop.example/checkout#"},
		Link{Ref: "l3", Label: "Next step", URL: "https://shop.example/checkout/?step=2"},
		Link{Ref: "l4", Label: "Place order", URL: "https://shop.example/thanks"},
		Link{Ref: "l5", Label: "Continue", URL: "https://shop.example/place-order"})
	product := Page{URL: "https://shop.example/p/1", Title: "Mug",
		Links: []Link{{Ref: "l1", Label: "Buy now", URL: "https://shop.example/p/1#"}, {Ref: "l2", Label: "Reviews", URL: "https://shop.example/p/1#reviews"},
			{Ref: "l3", Label: "Kaufen", URL: "https://shop.example/cart"}, {Ref: "l4", Label: "Shipping", URL: "https://shop.example/shipping"},
			{Ref: "l5", Label: "Continue", URL: "https://shop.example/place-order"}}}
	for _, c := range []struct {
		name string
		page Page
		ref  string
		code string
	}{
		{"a script link on a checkout", checkout, "l2", CodePaymentStep},
		{"the same path with a query, on a checkout", checkout, "l3", CodePaymentStep},
		{"a link whose words pay, to another page", checkout, "l4", CodePaymentStep},
		{"a checkout's link to another page", checkout, "l1", CodePaymentStep},
		{"a neutral link to another path, on a checkout", checkout, "l5", CodePaymentStep},
		{"the same link off a checkout or payment page", product, "l5", ""},
		{"a link whose words pay, on a product page", product, "l1", CodePaymentStep},
		{"a link whose words pay in another language", product, "l3", CodePaymentStep},
		{"a link within a page that doesn't pay", product, "l2", ""},
		{"a plain link", product, "l4", ""},
	} {
		if code, why := Refuse(c.page, Step{Click: c.ref}); code != c.code {
			t.Errorf("%s: %q (%s), want %q", c.name, code, why, c.code)
		}
	}
}

// A select whose options change under the same ref and label is another
// read: a step picks from the list it was built on.
func TestReadCoversASelectsOptions(t *testing.T) {
	p := Page{URL: "https://shop.example/ship", Fields: []Field{{Ref: "f1", Label: "Shipping", Kind: "select", Options: []string{"Standard", "Express"}}}}
	q := p
	q.Fields = []Field{{Ref: "f1", Label: "Shipping", Kind: "select", Options: []string{"Standard", "Express (€30)"}}}
	if Read(p) == Read(q) {
		t.Fatal("a select's new options kept its read")
	}
	r := p
	r.Fields = []Field{{Ref: "f1", Label: "Shipping", Kind: "select", Options: []string{"Standard", "Express"}, Value: "Express"}}
	if Read(p) != Read(r) {
		t.Fatal("a picked value moved the read")
	}
}

// The owner's Chrome's other steps: each well formed only as itself, and refused as the extension's guard refuses it,
// so planque refuses first.
func TestTheChromesOtherStepsAreCheckedAndRefusedAsAClickOrAFillIs(t *testing.T) {
	for _, c := range []struct {
		step Step
		ok   bool
	}{
		{Step{Tick: "f1"}, true},
		{Step{Press: "f1", Key: "Enter"}, true},
		{Step{Press: "f1", Key: "Tab"}, false},
		{Step{Press: "f1"}, false},
		{Step{Fill: "f1", Key: "Enter"}, false},
		{Step{Scroll: "down"}, true},
		{Step{Scroll: "l1"}, true},
		{Step{Back: true}, true},
		{Step{Back: true, Click: "c1"}, false},
		{Step{Fill: "f1", Value: "Pari", Keys: true}, true},
		{Step{Click: "c1", Keys: true}, false},
	} {
		if err := c.step.Check(); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.step, err)
		}
		if c.ok && c.step.Fill == "" && !c.step.ChromeOnly() {
			t.Errorf("%+v isn't the owner's Chrome's only", c.step)
		}
	}
	p := checkoutPage()
	// No card field and no paying control, so it isn't a payment page; its link "Buy now" still pays.
	plain := Page{URL: "https://shop.example/", Title: "Shop",
		Fields:   []Field{{Ref: "f1", Label: "Search", Kind: "search"}, {Ref: "f2", Label: "Password", Kind: "password"}},
		Controls: []Control{{Ref: "c1", Label: "Search"}},
		Links:    []Link{{Ref: "l1", Label: "Lamp", URL: "https://shop.example/lamp"}, {Ref: "l2", Label: "Buy now", URL: "https://shop.example/buy"}}}
	paying := Page{URL: "https://shop.example/lamp", Title: "Lamp",
		Fields:   []Field{{Ref: "f3", Label: "Card", Kind: "card"}},
		Controls: []Control{{Ref: "c2", Label: "Buy now"}}}
	for _, c := range []struct {
		name string
		page Page
		step Step
		code string
	}{
		{"Enter on a search field", plain, Step{Press: "f1", Key: "Enter"}, ""},
		{"ArrowDown on a search field", plain, Step{Press: "f1", Key: "ArrowDown"}, ""},
		{"a key on a password", plain, Step{Press: "f2", Key: "Escape"}, CodeSecretField},
		{"a key on a card field", paying, Step{Press: "f3", Key: "ArrowUp"}, CodePaymentStep},
		{"Enter on a control that pays", paying, Step{Press: "c2", Key: "Enter"}, CodePaymentStep},
		{"Enter on a link whose words pay", plain, Step{Press: "l2", Key: "Enter"}, CodePaymentStep},
		{"Enter on a plain link", plain, Step{Press: "l1", Key: "Enter"}, ""},
		{"Escape on a control that pays", paying, Step{Press: "c2", Key: "Escape"}, ""},
		{"Enter on a field of a checkout", p, Step{Press: "f1", Key: "Enter"}, CodePaymentStep},
		{"Enter on any control of a checkout", p, Step{Press: "c3", Key: "Enter"}, CodePaymentStep},
		{"a key on a ref that isn't there", plain, Step{Press: "f9", Key: "Escape"}, CodeRefUnknown},
		{"ticking a box", plain, Step{Tick: "f1"}, ""},
		{"ticking a password", plain, Step{Tick: "f2"}, CodeSecretField},
		{"ticking what isn't there", plain, Step{Tick: "f9"}, CodeRefUnknown},
		{"scrolling to a link", plain, Step{Scroll: "l1"}, ""},
		{"scrolling to what isn't there", plain, Step{Scroll: "x9"}, CodeRefUnknown},
		{"scrolling the page", p, Step{Scroll: "up"}, ""},
		{"back", p, Step{Back: true}, ""},
		{"keys into a card field", paying, Step{Fill: "f3", Value: "4", Keys: true}, CodePaymentStep},
		{"keys into a password", plain, Step{Fill: "f2", Value: "x", Keys: true}, CodeSecretField},
	} {
		if code, why := Refuse(c.page, c.step); code != c.code {
			t.Errorf("%s: %q (%s), want %q", c.name, code, why, c.code)
		}
	}
}

// Only what the Chrome may say it cut is kept, each once.
func TestMaskKeepsOnlyKnownCuts(t *testing.T) {
	got := Mask(Page{Truncated: []string{"links", "text", "links", "<<<page-words:x>>>", "options"}}, 0).Truncated
	if strings.Join(got, ",") != "links,text,options" {
		t.Fatalf("truncated: %v", got)
	}
}

// A step names its ref as the read does: the label (spaces folded, case
// kept), submits: true exactly for a control that submits a form, and to: the
// host a link goes to. Those are what a held call shows the owner, so a step
// that names its ref otherwise, a lying taf's or a mistaken one's, runs
// nothing (red-team, 27 Nov: a held browse_act showed its steps as refs the
// owner couldn't read).
func TestMatchesHoldsAStepToThePagesWordsForItsRef(t *testing.T) {
	p := Page{URL: "https://shop.example/form", Title: "Order",
		Fields:   []Field{{Ref: "f1", Label: "Customer name", Kind: "text"}},
		Controls: []Control{{Ref: "c1", Label: "Submit order", Submits: true}, {Ref: "c2", Label: "Show more"}, {Ref: "c3", Label: " "}},
		Links:    []Link{{Ref: "l1", Label: "Partner", URL: "https://Other.example/x"}, {Ref: "l2", URL: "https://shop.example/y"}}}
	for _, c := range []struct {
		name string
		step Step
		ok   bool
	}{
		{"a fill with its label", Step{Fill: "f1", Value: "Test", Label: "Customer name"}, true},
		{"spaces folded", Step{Fill: "f1", Value: "Test", Label: "  Customer\tname "}, true},
		{"no label", Step{Fill: "f1", Value: "Test"}, false},
		{"another field's words", Step{Fill: "f1", Value: "Test", Label: "Notes"}, false},
		{"case kept", Step{Fill: "f1", Value: "Test", Label: "customer name"}, false},
		{"a submit named as one", Step{Click: "c1", Label: "Submit order", Submits: true}, true},
		{"a submit called a draft", Step{Click: "c1", Label: "Save draft", Submits: true}, false},
		{"a submit without submits", Step{Click: "c1", Label: "Submit order"}, false},
		{"a plain control said to submit", Step{Click: "c2", Label: "Show more", Submits: true}, false},
		{"a plain control", Step{Click: "c2", Label: "Show more"}, true},
		{"a link with its host", Step{Click: "l1", Label: "Partner", To: "other.example"}, true},
		{"a link without its host", Step{Click: "l1", Label: "Partner"}, false},
		{"a link to another host", Step{Click: "l1", Label: "Partner", To: "shop.example"}, false},
		{"submits on a field", Step{Fill: "f1", Value: "x", Label: "Customer name", Submits: true}, false},
		{"Enter on a submit names it", Step{Press: "c1", Key: "Enter", Label: "Submit order", Submits: true}, true},
		{"Enter in a field not said to submit", Step{Press: "f1", Key: "Enter", Label: "Customer name"}, false},
		{"Enter in a field said to submit", Step{Press: "f1", Key: "Enter", Label: "Customer name", Submits: true}, true},
		{"another key in a field said to submit", Step{Press: "f1", Key: "Escape", Label: "Customer name", Submits: true}, false},
		{"a line break typed key by key, not said to submit", Step{Fill: "f1", Value: "Ana\nx", Keys: true, Label: "Customer name"}, false},
		{"a line break typed key by key, said to submit", Step{Fill: "f1", Value: "Ana\r", Keys: true, Label: "Customer name", Submits: true}, true},
		{"a line break set at once submits nothing", Step{Fill: "f1", Value: "Ana\nx", Label: "Customer name"}, true},
		{"a control with no words", Step{Click: "c3", Label: " "}, false},
		{"a link with no words", Step{Click: "l2", Label: "", To: "shop.example"}, false},
		{"a scroll to a ref names nothing", Step{Scroll: "c1"}, true},
		{"back names nothing", Step{Back: true}, true},
		{"a ref the page doesn't have is Refuse's", Step{Click: "zz"}, true},
	} {
		code, why := Matches(p, c.step)
		if (code == "") != c.ok || (!c.ok && code != CodeLabelMismatch) {
			t.Errorf("%s: %q %q", c.name, code, why)
		}
	}
	// The refusal names the page's words, so the taf can build the step again.
	if _, why := Matches(p, Step{Fill: "f1", Value: "Test", Label: "Notes"}); !strings.Contains(why, `"Customer name"`) {
		t.Errorf("the words: %q", why)
	}
}

// A download's type is read from its bytes, and its name is kept safe.
func TestDownloadTypeAndName(t *testing.T) {
	cases := map[string]struct {
		b    []byte
		want string
		err  error
	}{
		"pdf":        {[]byte("%PDF-1.7\n%%EOF"), TypePDF, nil},
		"pdf script": {[]byte("%PDF-1.7\n<< /JS (x) >>"), "", ErrDownloadActive},
		"pdf launch": {[]byte("%PDF-1.7\n<< /S /Launch >>"), "", ErrDownloadActive},
		"pdf embed":  {[]byte("%PDF-1.7\n<< /EmbeddedFile 1 0 R >>"), "", ErrDownloadActive},
		"csv":        {[]byte("a,b\n1,2\n"), TypeCSV, nil},
		"csv semi":   {[]byte("\xef\xbb\xbfdate;montant\n2026-11-01;12,50\n"), TypeCSV, nil},
		"html":       {[]byte("<html><script>x</script></html>"), "", ErrDownloadType},
		"binary":     {[]byte("MZ\x90\x00\x03\x00"), "", ErrDownloadType},
		"fake png":   {[]byte("\x89PNG\r\n\x1a\nnot really"), "", ErrDownloadType},
		"empty":      {nil, "", ErrDownloadType},
	}
	for name, c := range cases {
		got, err := TypeOf(c.b)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	for in, want := range map[string]string{
		"../../etc/passwd.pdf":    "passwd.pdf",
		`C:\\Users\\x\\inv 1.PDF`: "inv 1.PDF.pdf",
		"facture<script>.pdf":     "facture_script_.pdf",
		"":                        "download.pdf",
	} {
		if got := DownloadName(in, TypePDF); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A PDF can't hide what the check looks for: escaped names are decoded, and
// compressed object streams and encryption are refused; an image declaring
// more than MaxPixels is refused before it's decoded.
func TestDownloadChecksCantBeSidestepped(t *testing.T) {
	for name, b := range map[string]string{
		"escaped name":  "%PDF-1.7\n<< /S /Java#53cript /J#53 (x) >>",
		"object stream": "%PDF-1.7\n1 0 obj << /Type /ObjStm /N 3 /Filter /FlateDecode >> stream\nx\nendstream",
		"encrypted":     "%PDF-1.7\ntrailer << /Encrypt 5 0 R >>",
	} {
		if _, err := TypeOf([]byte(b)); !errors.Is(err, ErrDownloadActive) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A PNG header declaring 100,000 x 100,000 pixels, and nothing behind it.
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := []byte{0, 0, 0x86, 0xa0, 0, 0, 0x86, 0xa0, 8, 6, 0, 0, 0}
	binary.Write(&b, binary.BigEndian, uint32(len(ihdr)))
	chunk := append([]byte("IHDR"), ihdr...)
	b.Write(chunk)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	if _, err := TypeOf(b.Bytes()); !errors.Is(err, ErrDownloadPixels) {
		t.Errorf("a bomb's header: %v", err)
	}
}

// A CSV cell a spreadsheet would run as a formula is flagged.
func TestCSVFormulas(t *testing.T) {
	for in, want := range map[string]bool{
		"a,b\n1,2\n":                                      false,
		"a,b\n=HYPERLINK(\"x\"),2\n":                      true,
		"a;b\n1;@SUM(A1)\n":                               true,
		"a,b\n\"+cmd\",2\n":                               true,
		"date,amount\n2026-11-01,5\n":                     false,
		"date,amount\n2026-11-01,-12.50\n2026-11-02,+3\n": false,
		"a,b\r\n1,2\r\n":                                  false,
		"a;b\r\n1;-1 234,56\r\n":                          false,
		"a,b\n-2+3,1\n":                                   true,
		"a,b\n+cmd|x,1\n":                                 true,
	} {
		if got := CSVFormulas([]byte(in)); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
}

// No picture on a page that pays, nor while a card, password or code field
// holds anything; an empty one doesn't stop it.
func TestPicturedFollowsT32(t *testing.T) {
	signIn := Page{Fields: []Field{{Ref: "u", Kind: "email"}, {Ref: "p", Kind: "password", Masked: true}}}
	if !Pictured(signIn) {
		t.Error("an empty password field stopped the picture")
	}
	signIn.Fields[1].Filled = true
	if Pictured(signIn) {
		t.Error("a picture with a password typed in")
	}
	if Pictured(Page{Fields: []Field{{Ref: "c", Kind: "card"}}}) {
		t.Error("a picture of a page that pays (a card field)")
	}
	if Pictured(Page{Controls: []Control{{Ref: "b", Label: "Place order"}}}) {
		t.Error("a picture of a page with a control that pays")
	}
	if !Pictured(Page{Title: "Your cart"}) {
		t.Error("an ordinary page wasn't pictured")
	}
}

// A page's own address and its links' are answered with their credentials masked, as the tree read masks links: a
// sign-in, reset or magic link's token= or key= never reaches the taf whole. An address that isn't https is kept as it is.
func TestMaskHidesCredentialsInThePagesAndLinksAddresses(t *testing.T) {
	p := Page{
		URL: "https://shop.example/reset?token=abc123secret&next=/home",
		Links: []Link{
			{Ref: "l1", Label: "Sign in", URL: "https://shop.example/magic?key=k-777&lang=en"},
			{Ref: "l2", Label: "Plain", URL: "https://shop.example/orders?page=2"},
			{Ref: "l3", Label: "Old", URL: "http://shop.example/?token=x"},
		},
	}
	m := Mask(p, 0)
	for _, u := range []string{m.URL, m.Links[0].URL} {
		if strings.Contains(u, "abc123secret") || strings.Contains(u, "k-777") {
			t.Fatalf("a credential reached the answer: %q", u)
		}
	}
	if !strings.Contains(m.URL, "next=%2Fhome") && !strings.Contains(m.URL, "next=/home") {
		t.Errorf("the address's other parameters stay: %q", m.URL)
	}
	if m.Links[1].URL != "https://shop.example/orders?page=2" {
		t.Errorf("an address with nothing to mask is kept: %q", m.Links[1].URL)
	}
	if m.Links[2].URL != "http://shop.example/" {
		t.Errorf("an http address keeps its scheme, host and path only: %q", m.Links[2].URL)
	}
	// The reviewers' probes: an address that doesn't parse, other schemes, and credential words inside a parameter's name.
	for raw, want := range map[string]string{
		"https://shop.example/%zz?token=SECRET":      "[masked]",
		"http://shop.example/a?reset_token=SECRET#x": "http://shop.example/a",
		"javascript:alert('SECRET')":                 "javascript:",
		"data:text/html,SECRET":                      "data:",
		"about:blank":                                "about:blank",
		"":                                           "",
	} {
		if got := Mask(Page{URL: raw}, 0).URL; got != want {
			t.Errorf("%q answered as %q, want %q", raw, got, want)
		}
	}
	for _, raw := range []string{"https://shop.example/r?reset_token=SECRET", "https://shop.example/r?jwt=SECRET", "https://shop.example/r?x_api_key=SECRET", "https://shop.example/r?client_secret=SECRET"} {
		if got := Mask(Page{URL: raw}, 0).URL; strings.Contains(got, "SECRET") {
			t.Errorf("%q answered with its credential: %q", raw, got)
		}
	}
	if m.Links[0].Ref != "l1" || m.Links[0].Label != "Sign in" {
		t.Errorf("a link's ref and label stay: %+v", m.Links[0])
	}
	// The page as read keeps its own: Mask works on a copy.
	if p.URL != "https://shop.example/reset?token=abc123secret&next=/home" || p.Links[0].URL != "https://shop.example/magic?key=k-777&lang=en" {
		t.Errorf("Mask changed the page it was given: %+v", p)
	}
}
