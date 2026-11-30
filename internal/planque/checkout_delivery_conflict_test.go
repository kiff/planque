package planque

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/stepkey"
)

// A checkout holding a delivery address its read doesn't show (a hidden
// ship_line1, two address sets) is never described, so KIFF never opens a
// purchase on it, and its pay sends nothing; the same page without the
// conflict is described as before.
func TestACheckoutWithAnAddressConflictIsNeverDescribed(t *testing.T) {
	e := newBrowserEnv(t)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	e.s.ChromeSigner = stepkey.Local{Key: key}
	g := e.connect()
	e.b.DeliveryConflict = true
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("read: %v", sc)
	}
	_, sc := e.describePay(g, "op_dc", "op_dc:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
	if code(sc) != browser.CodeDeliveryConflict || sc["browser_block"] != nil {
		t.Fatalf("a conflict was described: %v", sc)
	}
	if _, sc := e.call(g, "browse_pay", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) == "" || len(e.b.Orders) != 0 {
		t.Errorf("a conflict paid: %v", sc)
	}
	e.b.DeliveryConflict = false
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("read again: %v", sc)
	}
	if _, sc := e.describePay(g, "op_dc2", "op_dc2:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); sc["browser_block"] == nil {
		t.Errorf("without the conflict: %v", sc)
	}
}
