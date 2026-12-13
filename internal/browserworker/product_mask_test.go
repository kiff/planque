package browserworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// browse_product's read reaches planque: a product page read through the
// worker's API carries the page's raw product read and the hosts that
// answered its images, which planque types and checks. The worker masks the
// rest of the page as ever; planque masks every page it answers, which drops
// both (TestImageHostsNeverReachATafsPage).
func TestAProductPageReadThroughTheWorkerCarriesItsProduct(t *testing.T) {
	if _, err := chromePath(""); err != nil && os.Getenv("GITHUB_ACTIONS") == "true" {
		t.Fatal("no Chromium in CI, so this test would skip: ", err) // a green CI run is this test's pass
	}
	w := worker(t)
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\xff\xff?\x00\x05\xfe\x02\xfe\xa7\x35\x81\x84\x00\x00\x00\x00IEND\xaeB`\x82")
	shop := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(rw, r)
		case "/pen.png":
			rw.Header().Set("Content-Type", "image/png")
			_, _ = rw.Write(png)
		default:
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = rw.Write([]byte(`<!doctype html><title>Pen</title><img src="https://shop.example/pen.png" alt="">` +
				`<script type="application/ld+json">{"@type":"Product","name":"Blue pen","offers":{"@type":"Offer","price":"2.50","priceCurrency":"EUR"}}</script>`))
		}
	}))
	defer shop.Close()
	w.Map = map[string]string{"shop.example:443": shop.Listener.Addr().String()}
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: w, KeySHA256: hex.EncodeToString(sum[:]), Idle: time.Minute}
	api := httptest.NewServer(srv.Handler())
	defer api.Close()
	c := &browser.Client{URL: api.URL, Key: "worker-key"}
	ctx := context.Background()
	sess, err := c.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, "https://shop.example/pen")
	if err != nil {
		t.Fatal(err)
	}
	pr, why := browser.CheckProduct(p.Product)
	if why != "" || pr.Name != "Blue pen" || pr.Price == nil || pr.Price.Minor != 250 {
		t.Fatalf("the product through the worker: %+v (%s)", p.Product, why)
	}
	if !slices.Contains(p.ImageHosts, "shop.example") {
		t.Errorf("the image hosts through the worker: %v", p.ImageHosts)
	}
	if got := browser.Mask(p, 0); got.Product != nil || got.ImageHosts != nil {
		t.Errorf("planque's mask kept them: %+v %v", got.Product, got.ImageHosts)
	}
}
