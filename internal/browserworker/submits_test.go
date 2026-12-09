package browserworker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A button with no type in a form submits it, and so does an image input:
// both are read as submits, so a step that says it submits nothing is
// refused on them. A type=button button, and a button outside any form,
// submit nothing.
func TestWorkerReadsButtonsThatSubmitWithoutSayingSo(t *testing.T) {
	w := worker(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		fmt.Fprint(rw, `<!doctype html><html><head><title>Search</title></head><body>
<form action="/find"><input name="q" aria-label="Query">
<button>Go</button>
<input type="image" aria-label="Search icon" src="data:image/gif;base64,R0lGODlhAQABAAAAACw=" width="16" height="16">
<button type="button">Clear</button></form>
<button>Help</button></body></html>`)
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	for label, want := range map[string]bool{"Go": true, "Search icon": true, "Clear": false, "Help": false} {
		c := find(p.Controls, label)
		if c == nil {
			t.Errorf("%s: not read in %+v", label, p.Controls)
			continue
		}
		if c.Submits != want {
			t.Errorf("%s: submits %v, want %v", label, c.Submits, want)
		}
	}
}
