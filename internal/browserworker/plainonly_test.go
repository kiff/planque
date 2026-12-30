package browserworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// plainOnlyServer is a worker for plain reads alone, over its API, its pages
// reaching sh.
func plainOnlyServer(t *testing.T, sh *plainShop) *browser.Client {
	t.Helper()
	l, _ := plainLocal(t, sh)
	l.PlainOnly = true
	// A browser it might launch can't be found: a start that tried would fail
	// another way than ErrNoBrowser.
	l.Chrome = "/nonexistent/chrome"
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: l, KeySHA256: hex.EncodeToString(sum[:]), Idle: time.Minute, PlainOnly: true}
	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)
	t.Cleanup(func() { srv.Shutdown(context.Background()) })
	return &browser.Client{URL: api.URL, Key: "worker-key"}
}

// A worker for plain reads alone refuses every start but a plain one itself,
// whatever planque sends it, over its API and in its Local, and launches no
// browser for it; a plain read is served, and the next one after it.
func TestAPlainOnlyWorkerRefusesEveryStartButAPlainOne(t *testing.T) {
	sh := newPlainShop(t)
	sh.html("/pen", plainProductPage)
	c := plainOnlyServer(t, sh)
	ctx := context.Background()
	for name, st := range map[string]browser.Start{
		"a browser session":       {Grant: "grt_a", Sites: []string{"shop.test"}},
		"a catalog without plain": {Grant: "grt_a", Sites: []string{"shop.test"}, Catalog: true},
	} {
		if _, err := c.Start(ctx, st); err == nil || !strings.Contains(err.Error(), "plain reads alone") {
			t.Errorf("%s: %v; want refused as a worker for plain reads alone", name, err)
		}
	}
	l, _ := plainLocal(t, sh)
	l.PlainOnly, l.Chrome = true, "/nonexistent/chrome"
	if _, err := l.Start(ctx, browser.Start{Grant: "grt_a", Sites: []string{"shop.test"}}); !errors.Is(err, ErrNoBrowser) {
		t.Fatalf("its Local started a browser session: %v; want ErrNoBrowser", err)
	}
	for _, grant := range []string{"grt_a", "grt_b"} {
		sess, err := c.Start(ctx, browser.Start{Grant: grant, Sites: []string{"shop.test"}, Plain: true})
		if err != nil {
			t.Fatalf("%s's plain read wasn't started: %v", grant, err)
		}
		page, err := sess.Open(ctx, "https://shop.test/pen")
		if err != nil || page.Product == nil {
			t.Fatalf("%s's plain read: %+v, %v", grant, page.Product, err)
		}
		if _, err := sess.Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

// Nothing of one account's read reaches the next one's: a page that sets a
// cookie for the first is read by the second with no cookie sent, and the
// second's answer is its own page.
func TestAPlainOnlyWorkerCarriesNothingFromOneReadToTheNext(t *testing.T) {
	sh := newPlainShop(t)
	sh.handle("/pen", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "cart", Value: "account-a"})
		_, _ = w.Write([]byte(plainProductPage))
	})
	c := plainOnlyServer(t, sh)
	ctx := context.Background()
	read := func(grant string) {
		t.Helper()
		sess, err := c.Start(ctx, browser.Start{Grant: grant, Sites: []string{"shop.test"}, Plain: true})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close(ctx)
		if _, err := sess.Open(ctx, "https://shop.test/pen"); err != nil {
			t.Fatal(err)
		}
	}
	read("grt_a")
	read("grt_b")
	paths, seen := sh.requests()
	for i, h := range seen {
		if h.Get("Cookie") != "" {
			t.Fatalf("%s carried a cookie from an earlier read: %q", paths[i], h.Get("Cookie"))
		}
	}
	if n := strings.Count(strings.Join(paths, " "), "/pen"); n != 2 {
		t.Fatalf("the pen page was read %d times; want once for each account: %v", n, paths)
	}
}
