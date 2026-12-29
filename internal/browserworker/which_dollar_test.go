package browserworker

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// A "$" is a dollar, and which one is what the page says: beside the amount,
// in what it tells machines of its prices, or by a code in its text. A page
// that says none, or two, gives the total with no currency: it stood as US
// dollars at a shop in Toronto. Its language says who reads it, and never what
// it charges.
// Category: money
// Attack: a total in one currency told, and counted, as another
// Refused: the total has no currency, and no pay is described from it
func TestADollarSignIsTheDollarThatThePageSays(t *testing.T) {
	w := worker(t)
	type page struct{ lang, head, total, more string }
	cases := map[string]struct {
		page page
		want string
	}{
		"before the sign":                {page{total: "CA$12.00"}, "12.00 CAD"},
		"before it, run into the word":   {page{total: "R$ 12,00"}, "12.00 BRL"},
		"US, before it":                  {page{total: "US$12.00"}, "12.00 USD"},
		"one letter":                     {page{total: "A$12.00"}, "12.00 AUD"},
		"a code, then the sign":          {page{total: "CAD $12.00"}, "12.00 CAD"},
		"a code after the amount":        {page{total: "$12.00 CAD"}, "12.00 CAD"},
		"that code, where two are named": {page{total: "$12.00 CAD", more: "Show prices in USD or CAD"}, "12.00 CAD"},
		"the same, the sign after":       {page{total: "12.00 $ CAD", more: "Show prices in USD or CAD"}, "12.00 CAD"},
		"the sign after, and a country":  {page{total: "12,00 $ CA"}, "12.00 CAD"},
		"told to machines":               {page{head: `<meta property="og:price:currency" content="AUD">`, total: "$12.00"}, "12.00 AUD"},
		"told in its data":               {page{head: `<script type="application/ld+json">{"@type":"Offer","price":"12.00","priceCurrency": "USD"}</script>`, total: "$12.00"}, "12.00 USD"},
		"by a code in its text":          {page{total: "$12.00", more: "All our prices are in NZD."}, "12.00 NZD"},
		"only its language, US":          {page{lang: "en-US", total: "$12.00"}, "12.00 "},
		"only its language, Canada":      {page{lang: "en-CA", total: "$12.00"}, "12.00 "},
		"what's beside it goes first":    {page{lang: "en-US", total: "CA$12.00"}, "12.00 CAD"},
		"said nowhere":                   {page{lang: "en", total: "$12.00"}, "12.00 "},
		"two in its text":                {page{lang: "en-US", total: "$12.00", more: "Show prices in USD or CAD"}, "12.00 "},
		"told of another money":          {page{lang: "en-US", head: `<meta property="og:price:currency" content="EUR">`, total: "$12.00"}, "12.00 "},
		"letters that are no country":    {page{lang: "en-US", total: "NEW$12.00"}, "12.00 "},
		"pesos":                          {page{lang: "es-CL", total: "$12.990"}, "12990.00 "},
		"euros, as before":               {page{lang: "en-US", total: "€12.00"}, "12.00 EUR"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := cases[r.URL.Query().Get("case")].page
		fmt.Fprintf(w, `<!doctype html><html lang="%s"><head><title>Cart</title>%s</head><body><p><b>Order total</b><span>%s</span></p><p>%s</p></body></html>`,
			p.lang, p.head, html.EscapeString(p.total), p.more)
	}))
	defer srv.Close()
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	for name, c := range cases {
		p, err := sess.Open(ctx, srv.URL+"/?case="+url.QueryEscape(name))
		if err != nil {
			t.Fatal(err)
		}
		got := "no total"
		if p.Checkout != nil {
			got = p.Checkout.Total + " " + p.Checkout.Currency
		}
		if got != c.want {
			t.Errorf("%s: %q read as %q, want %q", name, c.page.total, got, c.want)
		}
	}
}
