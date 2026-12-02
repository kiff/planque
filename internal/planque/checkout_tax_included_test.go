package planque

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/stepkey"
)

// The signed checkout block carries tax_included as a JSON boolean when the
// page says whether its total includes the tax, and leaves it out when the
// page says nothing; a pay whose page changed its word refuses as changed.
func TestTheBlockCarriesWhatThePageSaysOfItsTax(t *testing.T) {
	yes, no := true, false
	for name, c := range map[string]struct {
		said *bool
		want any // nil: left out
	}{"included": {&yes, true}, "on top": {&no, false}, "unsaid": {nil, nil}} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			e.s.ChromeSigner = stepkey.Local{Key: key}
			g := e.connect()
			e.b.TaxIncluded = c.said
			if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
				t.Fatalf("read: %v", sc)
			}
			_, sc := e.describePay(g, "op_tax", "op_tax:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
			bb, _ := sc["browser_block"].(map[string]any)
			if bb == nil {
				t.Fatalf("describe: %v", sc)
			}
			var block map[string]any
			if err := json.Unmarshal(mustJSON(bb["block"]), &block); err != nil {
				t.Fatal(err)
			}
			got, set := block["tax_included"]
			if c.want == nil && set || c.want != nil && got != c.want {
				t.Errorf("tax_included: %v (set %v), want %v", got, set, c.want)
			}
		})
	}
	// Read as included, then the page says on top: the pay refuses as changed.
	e := newBrowserEnv(t)
	g := e.connect()
	e.b.TaxIncluded = &yes
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("read: %v", sc)
	}
	e.b.TaxIncluded = &no
	if _, sc := e.call(g, "browse_pay", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != browser.CodeCheckoutChanged || len(e.b.Orders) != 0 {
		t.Errorf("a changed word paid: %v", sc)
	}
}
