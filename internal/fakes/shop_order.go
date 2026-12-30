package fakes

import (
	"context"
	"crypto/rand"
	"fmt"
	"hash/fnv"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kiff/planque/internal/cardfill"
)

// The order as a shop takes it, beside the pay checkout's fixed pages: the visitor types how many pens and where they go,
// the shop keeps both for that visit, its review shows them back with the total, and the paid order names them. /pay drops
// whatever address a visitor has, which its delivery proofs need, so no taf could buy there for its own person.
//
// The visit's id is in the review's address and in no cookie, as shops with a checkout link have it: a payment opens the
// review in a browser of its own, which holds nothing of the taf's.

// order is one visit's: what was typed, and once it's paid, its number and total.
type order struct {
	pens                               int
	line1, line2, postal, city, number string
	// paying says that its "Place order" was pressed and the payment has no answer yet: a second press pays nothing.
	paying bool
	at     time.Time
}

const (
	// orderKeep is how long an unpaid or paid visit is kept, in the shop's memory alone.
	orderKeep = 2 * time.Hour
	// ordersKept bounds the visits kept at once: past it the oldest goes.
	ordersKept = 200
	// mostPens is the most one order takes, as the cart does.
	mostPens = 99
)

// sellerData is the shop as its checkouts' structured data names it.
const sellerData = `<script type="application/ld+json">{"@context":"https://schema.org","@type":"OnlineStore","name":"Test Pens","address":{"@type":"PostalAddress","addressCountry":"FR"}}</script>`

// cardFields are a checkout's empty card fields, by their autocomplete tokens.
const cardFields = `<label>Card number <input name=cardnumber autocomplete=cc-number inputmode=numeric></label>
<label>Expiry <input name=exp autocomplete=cc-exp></label>
<label>Security code <input name=cvc autocomplete=cc-csc></label>`

// deliveryFields are a checkout's address fields, filled with what's given; the second line only where there is one.
func deliveryFields(line1, line2, postal, city, country string) string {
	field := func(label, token, value string) string {
		return "\n<label>" + label + ` <input autocomplete="shipping ` + token + `" value="` + html.EscapeString(value) + `"></label>`
	}
	out := field("Address", "address-line1", line1)
	if line2 != "" {
		out += field("Address line 2", "address-line2", line2)
	}
	out += field("Postal code", "postal-code", postal) + field("City", "address-level2", city) +
		"\n" + `<label>Country <select autocomplete="shipping country">`
	for _, c := range [][2]string{{"FR", "France"}, {"DE", "Germany"}} {
		selected := ""
		if c[0] == country {
			selected = " selected"
		}
		out += "<option value=" + c[0] + selected + ">" + c[1] + "</option>"
	}
	return out + "</select></label>"
}

// pensTotal is what n pens cost, at 1.25 each.
func pensTotal(n int) string { return fmt.Sprintf("%d.%02d", n*125/100, n*125%100) }

// pensVAT is the VAT in it, at 20%.
func pensVAT(n int) string {
	cents := (n*125 + 3) / 6
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

// addressPart is what a visitor typed in one address field, and whether it's one: letters, digits and an address's signs, in
// any script, at most most of them. Nothing else is kept or shown.
func addressPart(typed string, most int) (string, bool) {
	typed = strings.TrimSpace(typed)
	ok := utf8.ValidString(typed) && utf8.RuneCountInString(typed) <= most && !strings.ContainsFunc(typed, func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsDigit(c) && !strings.ContainsRune(" .,'’-/", c)
	})
	return typed, ok
}

// orderOf is the visit in r's address, or nil: never typed, too old, or pushed out by newer ones.
func (s *Shop) orderOf(r *http.Request) *order { return s.visited(r.PathValue("visit")) }

func (s *Shop) visited(id string) *order {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.orders[id]
	if o == nil || s.now().Sub(o.at) > orderKeep {
		return nil
	}
	kept := *o
	return &kept
}

// keepOrder keeps o as a new visit and gives its id.
func (s *Shop) keepOrder(o order) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	o.at = s.now()
	if s.orders == nil {
		s.orders = map[string]*order{}
	}
	oldest := ""
	for id, was := range s.orders {
		if o.at.Sub(was.at) > orderKeep {
			delete(s.orders, id)
		} else if oldest == "" || was.at.Before(s.orders[oldest].at) {
			oldest = id
		}
	}
	if len(s.orders) >= ordersKept {
		delete(s.orders, oldest)
	}
	id := strings.ToLower(rand.Text())
	s.orders[id] = &o
	return id
}

// beginPaying takes a visit for one payment, and endPaying ends it with the order's number, or "" where nothing was paid.
func (s *Shop) beginPaying(visit string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.orders[visit]
	if o == nil || o.paying || o.number != "" {
		return false
	}
	o.paying = true
	return true
}

func (s *Shop) endPaying(visit, number string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o := s.orders[visit]; o != nil {
		o.paying, o.number = false, number
	}
}

// pensIn is how many pens a form or a link asks for, and whether it's a number the shop sells.
func pensIn(v url.Values) (int, bool) {
	n, err := strconv.Atoi(v.Get("qty"))
	return n, err == nil && n >= 1 && n <= mostPens
}

// orderPages serves the order: its form, its review, its payment and its receipt.
func (s *Shop) orderPages(mux *http.ServeMux, page func(title, body string) string) {
	form := func(w http.ResponseWriter, said, pens string, o order) {
		fmt.Fprint(w, page("Your order", `<h1>Blue pens</h1><p>1.25 EUR each, delivered in France at no charge.</p>`+said+`
<form method=post action=/order><label>Quantity <input name=qty type=number min=1 max=`+strconv.Itoa(mostPens)+` value="`+html.EscapeString(pens)+`"></label>
<label>Address <input name=line1 autocomplete="shipping address-line1" value="`+html.EscapeString(o.line1)+`"></label>
<label>Address line 2 (optional) <input name=line2 autocomplete="shipping address-line2" value="`+html.EscapeString(o.line2)+`"></label>
<label>Postal code <input name=postal autocomplete="shipping postal-code" value="`+html.EscapeString(o.postal)+`"></label>
<label>City <input name=city autocomplete="shipping address-level2" value="`+html.EscapeString(o.city)+`"></label>
<button>Continue to payment</button></form>`))
	}
	// An order this copy of the shop doesn't hold: one past its two hours, or one another copy took, which may have been
	// paid there. With a charger that reads the payment provider's record (OrderFinder), an order the record says was paid
	// is said so, as its receipt says it, and one whose every charge was refused is said declined. Anything else (no
	// record of it, a payment still at work, a record it couldn't read whole, a busy lookup, an id that isn't one of its
	// visits') says what it knows, that this page can't say whether it was paid and charged nothing, never that nothing
	// was paid.
	gone := func(w http.ResponseWriter, r *http.Request) {
		visit := r.PathValue("visit")
		if f, ok := s.Charger.(OrderFinder); ok && visitID(visit) && s.lookups.TryLock() {
			ctx, cancel := context.WithTimeout(r.Context(), orderFind)
			got, err := f.FindOrder(ctx, "/order/"+visit)
			cancel()
			s.lookups.Unlock()
			switch {
			case err == nil && got.Paid:
				total := ""
				if got.Amount > 0 {
					total = fmt.Sprintf(" Total %d.%02d %s.", got.Amount/100, got.Amount%100, html.EscapeString(got.Currency))
				}
				fmt.Fprint(w, page("Thank you", `<p>Thank you. Order `+html.EscapeString(orderNumber(got.Authorization))+` placed.`+total+`</p>`))
				return
			case err == nil && got.Declined:
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, page("Your order", `<p>This order's payment was declined, so it isn't placed.</p><a href=/order>Start again</a>`))
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, page("Your order", `<p>This order isn't known here any more, so this page can't say whether it was paid. This page charged nothing.</p><a href=/order>Start again</a>`))
	}
	mux.HandleFunc("GET /order", func(w http.ResponseWriter, r *http.Request) {
		// The review's own way back names its visit, by an id as long as a real shop's, so what was typed there is shown again.
		if o := s.visited(r.URL.Query().Get("visit")); o != nil {
			form(w, "", strconv.Itoa(o.pens), *o)
			return
		}
		// The cart says how many are in it.
		pens, ok := pensIn(r.URL.Query())
		if !ok {
			pens = 1
		}
		form(w, "", strconv.Itoa(pens), order{})
	})
	mux.HandleFunc("POST /order", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		_ = r.ParseForm()
		pens, whole := pensIn(r.PostForm)
		if !whole {
			pens = 1
		}
		o, right := order{pens: pens}, true
		for _, f := range []struct {
			name string
			to   *string
			most int
			must bool
		}{{"line1", &o.line1, 80, true}, {"line2", &o.line2, 80, false}, {"postal", &o.postal, 12, true}, {"city", &o.city, 60, true}} {
			typed, ok := addressPart(r.PostForm.Get(f.name), f.most)
			if !ok || f.must && typed == "" {
				right = false
				continue
			}
			*f.to = typed
		}
		if !whole || !right {
			w.WriteHeader(http.StatusUnprocessableEntity)
			form(w, `<p>We need a quantity from 1 to `+strconv.Itoa(mostPens)+`, and an address with its postal code and city.</p>`, strconv.Itoa(pens), o)
			return
		}
		http.Redirect(w, r, "/order/"+s.keepOrder(o), http.StatusSeeOther)
	})
	mux.HandleFunc("GET /order/{visit}", func(w http.ResponseWriter, r *http.Request) {
		o := s.orderOf(r)
		if o == nil {
			gone(w, r)
			return
		}
		at := "/order/" + r.PathValue("visit")
		if o.number != "" {
			http.Redirect(w, r, at+"/done", http.StatusSeeOther)
			return
		}
		total := pensTotal(o.pens)
		fmt.Fprint(w, page("Checkout", sellerData+`
<h1>Checkout</h1><table class=order>
<tr class=line><td>Blue pen × `+strconv.Itoa(o.pens)+`</td><td>`+total+` EUR</td></tr>
<tr><td>Shipping</td><td>0.00 EUR</td></tr>
<tr><td>VAT included</td><td>`+pensVAT(o.pens)+` EUR</td></tr>
<tr><td>Total</td><td>`+total+` EUR</td></tr></table>
<fieldset><legend>Delivery</legend>`+deliveryFields(o.line1, o.line2, o.postal, o.city, "FR")+`</fieldset>
<form method=post action=`+at+`/place>
`+cardFields+`
<label>Name on card <input name=ccname autocomplete=cc-name></label>
<button>Place order</button></form>
<a href="/order?visit=`+r.PathValue("visit")+`">Change the quantity or the address</a>`))
	})
	mux.HandleFunc("POST /order/{visit}/place", func(w http.ResponseWriter, r *http.Request) {
		o, visit := s.orderOf(r), r.PathValue("visit")
		if o == nil {
			gone(w, r)
			return
		}
		if o.number == "" {
			_ = r.ParseForm()
			if !s.beginPaying(visit) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, page("Your order", `<p>This order is being paid.</p>`))
				return
			}
			number := ""
			defer func() { s.endPaying(visit, number) }()
			card, ok := s.cardOf(w, r, "/order/"+visit+"/place")
			if !ok {
				return
			}
			m := s.Merchant
			m.URL = orderURL(r, visit)
			if number, ok = s.take(w, r, card, pensTotal(o.pens), m, "/order/"+visit+"/place"); !ok {
				return
			}
		}
		http.Redirect(w, r, "/order/"+visit+"/done", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /order/{visit}/done", func(w http.ResponseWriter, r *http.Request) {
		o := s.orderOf(r)
		if o == nil {
			gone(w, r)
			return
		}
		if o.number == "" {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, page("Your order", `<p>This order isn't placed yet.</p><a href=/order>Start again</a>`))
			return
		}
		to := o.line1
		if o.line2 != "" {
			to += ", " + o.line2
		}
		fmt.Fprint(w, page("Thank you", `<p>Thank you. Order `+o.number+` placed. Total `+pensTotal(o.pens)+` EUR.</p>
<p>Blue pen × `+strconv.Itoa(o.pens)+`, to `+html.EscapeString(to+", "+o.postal+" "+o.city)+`, France.</p>`))
	})
}

// orderFind bounds a page's read of the payment provider's record.
const orderFind = 5 * time.Second

// orderURL is an order's own address, as its charge names it to the payment provider and a page finds it back: the same
// on every copy of the shop, whichever took it.
func orderURL(r *http.Request, visit string) string { return "https://" + r.Host + "/order/" + visit }

// visitID says id has the shape of a visit's id as keepOrder makes it (rand.Text, in small letters), so a lookup at the
// payment provider runs only for one of the shop's own, never for any word in an address.
func visitID(id string) bool {
	return len(id) == 26 && strings.Trim(id, "abcdefghijklmnopqrstuvwxyz234567") == ""
}

// orderNumber is an order's number, from its charge's authorization, so every copy of the shop gives the same one: "A-" and
// eight digits made from the authorization's id. Digits, since a reader of a shop's page takes a word for an order's number
// only where it has one (browser.OrderRefs), and an id's own letters may hold none.
func orderNumber(authorization string) string {
	h := fnv.New64a()
	h.Write([]byte(authorization))
	return fmt.Sprintf("A-%08d", h.Sum64()%100_000_000)
}

// shopCard is a card as a checkout got it.
type shopCard struct{ num, exp string }

// declined answers that the card was declined, with a form that asks for another.
func declined(w http.ResponseWriter, action string) {
	fmt.Fprint(w, `<!doctype html><html><head><title>Checkout</title></head><body><p>Your card was declined.</p><form method=post action=`+action+
		`><label>Card number <input name=cardnumber autocomplete=cc-number></label><button>Place order</button></form></body></html>`)
}

// cardOf is the card in r's form, or it answers that it was declined. The deployed shop takes Stripe's test numbers only:
// any other card is declined, and nothing of it is kept or written anywhere. With a charger, the card must be an active test
// Issuing card on the shop's test account instead, and the charge is KIFF's to approve.
func (s *Shop) cardOf(w http.ResponseWriter, r *http.Request, action string) (shopCard, bool) {
	num := strings.Map(func(c rune) rune {
		if c >= '0' && c <= '9' {
			return c
		}
		return -1
	}, r.Form.Get("cardnumber"))
	exp := r.Form.Get("exp")
	if exp == "" && r.Form.Get("expm") != "" {
		exp = r.Form.Get("expm") + "/" + r.Form.Get("expy")
	}
	if len(num) < 13 || exp == "" || r.Form.Get("cvc") == "" || s.Charger == nil && s.TestCardsOnly && cardfill.Fillable(cardfill.Test, num) != nil {
		declined(w, action)
		return shopCard{}, false
	}
	return shopCard{num: num, exp: exp}, true
}

// take pays total with card at m and counts the order, whose number it gives; or it answers that the payment was declined.
func (s *Shop) take(w http.ResponseWriter, r *http.Request, card shopCard, total string, m Merchant, action string) (string, bool) {
	last4 := card.num[len(card.num)-4:] // the rest of the number goes no further
	auth := ""
	if s.Charger != nil {
		month, year, ok := expiryOf(card.exp)
		amount, okAmount := centsOf(total)
		if !ok || !okAmount || !twoDecimals(s.Currency) {
			declined(w, action)
			return "", false
		}
		got, err := s.Charger.Charge(r.Context(), ChargeCard{Last4: last4, ExpMonth: month, ExpYear: year}, amount, s.Currency, m)
		if err != nil || !got.Approved || !got.Captured {
			if got.Authorization != "" {
				s.mu.Lock()
				s.Charges = append(s.Charges, got)
				s.mu.Unlock()
			}
			fmt.Fprint(w, `<!doctype html><html><head><title>Payment</title></head><body><p>Your payment was declined.</p></body></html>`)
			return "", false
		}
		s.mu.Lock()
		s.Charges = append(s.Charges, got)
		s.mu.Unlock()
		auth = got.Authorization
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PayCalls++
	s.Paid = append(s.Paid, last4)
	s.Exp = append(s.Exp, card.exp)
	s.paidTotal = total
	// A charge's number is its authorization's, the same on every copy; a counter only where nothing was charged.
	if auth != "" {
		return orderNumber(auth), true
	}
	return fmt.Sprintf("A-%d", 1000+s.PayCalls), true
}
