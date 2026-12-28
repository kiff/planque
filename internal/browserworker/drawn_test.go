package browserworker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// late is a page whose script asks for its figure once the page has loaded,
// as a page of rates, prices or scores does. The figure comes after wait.
func late(wait time.Duration) string {
	return fmt.Sprintf(`<p>Rate</p><p id=v></p><script>
addEventListener('load', () => fetch('/figure?after=%d').then((r) => r.text()).then((t) => { v.textContent = t }))</script>`, wait.Milliseconds())
}

// A page is read once its script has drawn it, and not as soon as its
// document has loaded: what the script asks for after the load is on the page
// that's read, however long its answer takes within the limit, and what it
// asks for next too.
func TestAPageIsReadOnceItsScriptHasDrawnIt(t *testing.T) {
	r := newFenceRigOn(t, worker(t))
	for _, tc := range []struct{ name, html string }{
		{"an answer that comes at once", late(0)},
		{"an answer that takes longer than the page is still", late(3 * pageQuiet)},
		{"a figure asked for once another came", `<p>Rate</p><p id=v></p><script>
addEventListener('load', async () => { await (await fetch('/figure?after=600')).text(); v.textContent = await (await fetch('/figure?after=600')).text() })</script>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.page.Store(tc.html)
			p, err := r.sess.Open(context.Background(), "https://shop.example/p")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(p.Text, "5.0921") {
				t.Fatalf("the page was read before its figure came: %q", p.Text)
			}
		})
	}
}

// A page with nothing left to ask for isn't kept waiting, and one that never
// goes quiet is read at the limit.
func TestAPageThatNeverGoesQuietIsReadAtTheLimit(t *testing.T) {
	r := newFenceRigOn(t, worker(t))
	for _, tc := range []struct {
		name, html  string
		least, most time.Duration
	}{
		{"nothing to ask for", `<p>Rate 5.0921</p>`, 0, pageQuietMost - 500*time.Millisecond},
		{"it asks again and again", `<p>Rate 5.0921</p><script>setInterval(() => fetch('/figure?after=0'), 100)</script>`, pageQuietMost, pageQuietMost + 3*time.Second},
		{"an answer that never comes", `<p>Rate 5.0921</p><script>addEventListener('load', () => fetch('/figure?after=9000'))</script>`, pageQuietMost, pageQuietMost + 3*time.Second},
		{"a stream that stays open", `<p>Rate 5.0921</p><script>addEventListener('load', () => new EventSource('/figure?after=9000'))</script>`, 0, pageQuietMost - 500*time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.page.Store(tc.html)
			began := time.Now()
			p, err := r.sess.Open(context.Background(), "https://shop.example/p")
			took := time.Since(began)
			if err != nil || !strings.Contains(p.Text, "5.0921") {
				t.Fatalf("the page wasn't read: %v %q", err, p.Text)
			}
			if took < tc.least || took > tc.most {
				t.Fatalf("the page was read after %s, want between %s and %s", took, tc.least, tc.most)
			}
		})
	}
}

// A read of the page that's open waits as an open does, and so does a step's:
// an answer still on its way is on the page that's read.
func TestAReadAndAStepWaitForAnAnswerOnItsWay(t *testing.T) {
	r := newFenceRigOn(t, worker(t))
	ctx := context.Background()
	const ask = `fetch('/figure?after=1200').then((r) => r.text()).then((t) => { v.textContent = t })`
	open := func(t *testing.T) browser.Page {
		t.Helper()
		r.page.Store(`<p>Rate</p><p id=v></p><button type=button onclick="` + ask + `">Show</button>`)
		p, err := r.sess.Open(ctx, "https://shop.example/p")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Run("a read", func(t *testing.T) {
		open(t)
		if err := r.sess.c.call(ctx, r.sess.sid, "Runtime.evaluate", map[string]any{"expression": ask + "; 0"}, nil); err != nil {
			t.Fatal(err)
		}
		b, err := r.sess.ReadPage(ctx, browser.TreeRequest{})
		if err != nil || !json.Valid(b) || !strings.Contains(string(b), "5.0921") {
			t.Fatalf("the page was read before its figure came: %v %s", err, b)
		}
	})
	t.Run("a step", func(t *testing.T) {
		p := open(t)
		after, err := r.sess.Do(ctx, browser.Step{Click: p.Controls[0].Ref})
		if err != nil || !strings.Contains(after.Text, "5.0921") {
			t.Fatalf("the step's page was read before its figure came: %v %q", err, after.Text)
		}
	})
}

// What was read while an answer was still on its way says so, a read, a find
// and an open alike: what isn't there may be what's still to come. A page
// that only asks again and again, and is answered, is whole.
func TestAPageThatStillWaitsSaysSo(t *testing.T) {
	r := newFenceRigOn(t, worker(t))
	ctx := context.Background()
	for _, tc := range []struct {
		name, html string
		waits      bool
	}{
		{"nothing to ask for", `<p>Rate 5.0921</p>`, false},
		{"its figure came", late(3 * pageQuiet), false},
		{"it asks again and again", `<p>Rate</p><script>setInterval(() => fetch('/figure?after=0'), 100)</script>`, false},
		{"its figure hasn't come", late(20 * time.Second), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.page.Store(tc.html)
			p, err := r.sess.Open(ctx, "https://shop.example/p")
			if err != nil || p.Waiting != tc.waits {
				t.Fatalf("the open says waiting %v, want %v: %v", p.Waiting, tc.waits, err)
			}
			for _, q := range []browser.TreeRequest{{}, {Query: "rate"}} {
				b, err := r.sess.ReadPage(ctx, q)
				if err != nil || strings.Contains(string(b), `"waiting":true`) != tc.waits {
					t.Fatalf("the read %+v, want waiting %v: %v %s", q, tc.waits, err, b)
				}
			}
		})
	}
}
