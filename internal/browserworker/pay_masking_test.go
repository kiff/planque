package browserworker

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// The pay path reads every checkout through browser.Mask (s.page), so a masking rule that took a pay control's words,
// or a confirmation's or a failure's, would change what is paid or what the owner is told. A password or PIN stated
// in prose, a reset mail's words and a value on a later line are masked in a page's text and in a control's label; a
// checkout page that states one keeps its one pay control, and the page after the click keeps its answer.

// payLabels are pay and order controls' words in the languages payWords reads.
var payLabels = []string{
	"Pay", "Pay now", "Place order", "Place your order", "Buy now", "Complete purchase", "Confirm and pay", "Purchase",
	"Subscribe", "Checkout now", "Order now", "Commander", "Payer maintenant", "Valider la commande", "Régler",
	"Jetzt kaufen", "Bestellen", "Zahlungspflichtig bestellen", "Bestellung abschicken", "Kauf abschließen",
	"Comprar ahora", "Pagar", "Realizar pedido", "Finalizar compra", "Tramitar pedido", "Acquista ora", "Paga ora",
	"Conferma ordine", "Procedi al pagamento", "Nu kopen", "Afrekenen", "Bestelling plaatsen", "Comprar agora",
	"Efetuar pagamento", "Fazer pedido",
}

// statedNear are what a checkout may show beside a control or around it that round 4's rules mask or read: a PIN,
// a password stated with its value, "is:" with the value on a later line, a reset mail's line, and an amount; and a
// one-time code and a Bearer token, which MaskShown masks after them.
var statedNear = []string{
	"", "€48.21", "48.21 EUR", "with PIN", "PIN 4821", "(your PIN is 4821)", "Ihre PIN lautet 4821", "PIN code: 48213",
	"password: Xy7kq2Lm", "your password is:\n\nXy7kq2Lm", "your password has been reset to Xy7kq2Lm",
	"votre mot de passe a été réinitialisé à Xy7kq2Lm", "Total is:\n\n€48.21", "Your PIN is:\r\n4821",
	"Your verification code is 482913", "482913 is your code", "Bearer abcd1234EFGH5678",
}

func TestRoundFourMaskingKeepsTheOnePayControl(t *testing.T) {
	notPay := []string{"Change PIN", "Show password", "Forgot password?", "PIN 4821", "Apply code", "Back to cart"}
	changed := 0
	for _, label := range payLabels {
		for _, near := range statedNear {
			for _, l := range []string{strings.TrimSpace(label + " " + near), strings.TrimSpace(near + " " + label)} {
				c := browser.Control{Ref: "pay", Label: l}
				m := browser.Mask(browser.Page{Controls: []browser.Control{c}}, 0).Controls[0]
				if m.Label != l {
					changed++
				}
				if !browser.Pays(c) || !browser.Pays(m) {
					t.Errorf("%q pays %v, masked %q pays %v", l, browser.Pays(c), m.Label, browser.Pays(m))
				}
			}
			for _, other := range notPay {
				if strings.Contains(other, "4821") && browser.Mask(browser.Page{Controls: []browser.Control{{Label: other}}}, 0).Controls[0].Label == other {
					t.Fatalf("%q isn't masked: the cases no longer reach round 4's rules", other)
				}
				p := browser.Page{
					Text: "Order summary\nTotal is:\n\n€48.21\n" + near + "\nYour gift card PIN is 4821\nPassword: Xy7kq2Lm",
					Controls: []browser.Control{
						{Ref: "c1", Label: strings.TrimSpace(other + " " + near)},
						{Ref: "pay", Label: label},
						{Ref: "c3", Label: strings.TrimSpace(near + " " + other)},
					},
				}
				before, errBefore := onePay(p)
				after, errAfter := onePay(browser.Mask(p, 0))
				if before != "pay" || after != "pay" || errBefore != nil || errAfter != nil {
					t.Errorf("%q beside %q and %q: the pay control is %q (%v), masked %q (%v)", label, other, near, before, errBefore, after, errAfter)
				}
			}
		}
	}
	// The labels reach round 4's rules: 22 of each label's 34 (a PIN, a stated password, a reset line, a one-time code
	// and a Bearer token on either side; a value on a later line only when nothing follows it on its line).
	if want := len(payLabels) * 22; changed < want {
		t.Errorf("only %d labels were masked at all, want at least %d", changed, want)
	}
}

func TestRoundFourMaskingKeepsWhatThePageAfterSays(t *testing.T) {
	pages := []struct {
		text                string
		confirmed, declined bool
	}{
		{"Thank you for your order! Order number: AB12CD34 is confirmed.", true, false},
		{"Your order has been placed. Order #48213", true, false},
		{"Merci pour votre commande. Commande n° 48213", true, false},
		{"Vielen Dank für Ihre Bestellung. Bestellung Nr. 48213", true, false},
		{"Gracias por tu pedido. Pedido 48213", true, false},
		{"Payment declined. Please try again.", false, true},
		{"Zahlung fehlgeschlagen.", false, true},
	}
	for _, pg := range pages {
		for _, near := range statedNear {
			for _, text := range []string{pg.text + "\n" + near, near + "\n" + pg.text, pg.text + " " + near} {
				p := browser.Page{Title: "Checkout", Text: text}
				m := browser.Mask(p, 0)
				if confirmed(p) != pg.confirmed || failed(p) != pg.declined || confirmed(m) != pg.confirmed || failed(m) != pg.declined {
					t.Errorf("%q: confirmed %v, failed %v; masked %q: confirmed %v, failed %v; want %v, %v",
						p.Text, confirmed(p), failed(p), m.Text, confirmed(m), failed(m), pg.confirmed, pg.declined)
				}
				if read, masked := browser.OrderRef(p.Text), browser.OrderRef(m.Text); read != masked {
					t.Errorf("%q: the order's reference is %q, masked %q: %q", p.Text, read, m.Text, masked)
				}
			}
		}
	}
	// The stated PIN and password are masked in what is kept of the page after (confirmation), as anywhere.
	p := browser.Page{Text: "Thank you for your order! Your gift card PIN is 4821. Your password is Xy7kq2Lm."}
	if c := confirmation(p); strings.Contains(c, "4821") || strings.Contains(c, "Xy7kq2Lm") {
		t.Errorf("the confirmation kept %q", c)
	}
}
