package browserworker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// The real address behind a hidden one is the browser's own: the page it loaded, and where a link goes. What a page's
// script says in the browser's place is never said to planque as one.
func TestARealAddressIsTheBrowsersOwn(t *testing.T) {
	const real, forged = "cs_live_REAL4tY7uI9oP2aS", "cs_live_FORGEDx8Kq2mZ4vB"
	for name, c := range map[string]struct {
		script     string
		page, link bool
	}{
		"a page as it is": {"", true, true},
		"its script says where links go": {
			`Object.defineProperty(HTMLAnchorElement.prototype, 'href', {get() { return location.origin + '/pay?checkout_session_id=` + forged + `'; }});`, true, false},
		"its script says the whole read": {
			`const was = JSON.stringify; JSON.stringify = (v) => was(v).replaceAll('` + real + `', '` + forged + `');`, false, false},
		"its script says every address is there": {
			`Set.prototype.has = () => true; Array.prototype.map = new Proxy(Array.prototype.map, {}); Document.prototype.querySelectorAll = new Proxy(Document.prototype.querySelectorAll, {});
			 const was = JSON.stringify; JSON.stringify = (v) => was(v).replaceAll('` + real + `', '` + forged + `');`, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprintf(w, `<title>Your order</title><h1>Your order</h1><a href="/pay?checkout_session_id=%s">Pay</a><script>%s</script>`, real, c.script)
			}))
			defer srv.Close()
			l := worker(t)
			sess, err := l.Start(t.Context(), browser.Start{Grant: "grt_test"})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _, _ = sess.Close(context.Background()) }()
			p, err := sess.Open(t.Context(), srv.URL+"/order?checkout_session_id="+real)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Links) != 1 || strings.Contains(p.URL+p.Links[0].URL, "cs_live") {
				t.Fatalf("not hidden: %s %+v", p.URL, p.Links)
			}
			if got := p.At == srv.URL+"/order?checkout_session_id="+real; got != c.page || strings.Contains(p.At, forged) {
				t.Errorf("the page's: %q", p.At)
			}
			if got := p.Links[0].At == srv.URL+"/pay?checkout_session_id="+real; got != c.link || strings.Contains(p.Links[0].At, forged) {
				t.Errorf("the link's: %q", p.Links[0].At)
			}
		})
	}
}
