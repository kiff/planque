package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/kiff/planque/internal/stepkey"
)

// signedResult is the extension's result for step id over nonce, its page titled title, signed with key.
func signedResult(t *testing.T, key stepkey.Local, id, nonce, chromeID, title string) map[string]any {
	t.Helper()
	body := map[string]any{"id": id, "nonce": nonce, "chrome_id": chromeID, "ok": true, "page": map[string]any{"title": title}, "error": nil}
	sig, err := stepkey.SignBody(context.Background(), key, labelResult, body)
	if err != nil {
		t.Fatal(err)
	}
	msg := map[string]any{"type": "result", "sig": sig}
	for k, v := range body {
		msg[k] = v
	}
	return msg
}

// sentSteps are the steps posted to conn, in order.
func sentSteps(r *relayRig, conn string) []map[string]any {
	r.poster.mu.Lock()
	defer r.poster.mu.Unlock()
	var steps []map[string]any
	for _, m := range r.poster.posts[conn] {
		if m["type"] != "step" {
			continue
		}
		raw, _ := json.Marshal(m["step"])
		var s map[string]any
		_ = json.Unmarshal(raw, &s)
		steps = append(steps, s)
	}
	return steps
}

// Invariant: a step's nonce is taken once on planque's side too: one result is filed for it, whatever arrives together
// Category: replay
// Attack: a Chrome that admitted one signed step twice, on a cold start, sends two signed results for it at once, the
// same one or two different pages; or the network delivers one result many times at once
// Refused: exactly one is filed, the first to be taken, and nothing later replaces it; the others are dropped
func TestAStepsResultIsFiledOnceWhateverArrivesTogether(t *testing.T) {
	for _, same := range []bool{true, false} {
		t.Run(map[bool]string{true: "one result many times", false: "a different page each time"}[same], func(t *testing.T) {
			r := newRelayRig(t)
			ctx := context.Background()
			r.connect(t, "c1")
			if err := r.e.s.sendChromeStep(ctx, tenant, chromeStep{ID: "st_1", ChromeID: r.chrome, Op: "read", URL: "https://shop.example/"}); err != nil {
				t.Fatal(err)
			}
			nonce := sentSteps(r, "c1")[0]["nonce"].(string)
			const n = 8
			results := make([]map[string]any, n)
			titles := map[string]bool{}
			for i := range results {
				title := "Shop"
				if !same {
					title = fmt.Sprintf("Shop %d", i)
				}
				titles[`{"title":"`+title+`"}`] = true
				results[i] = signedResult(t, r.ext, "st_1", nonce, r.chrome, title)
			}
			var wg sync.WaitGroup
			start := make(chan struct{})
			for _, m := range results {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					r.event("$default", "c1", m)
				}()
			}
			close(start)
			wg.Wait()
			got, found, err := r.e.s.chromeResult(ctx, r.chrome, "st_1")
			if err != nil || !found || !titles[string(got["page"])] {
				t.Fatalf("filed: %v %v %s", found, err, got["page"])
			}
			// Delivered again, each one, then a later page: the filed result stands.
			for _, m := range results {
				r.event("$default", "c1", m)
			}
			r.event("$default", "c1", signedResult(t, r.ext, "st_1", nonce, r.chrome, "Later"))
			again, _, _ := r.e.s.chromeResult(ctx, r.chrome, "st_1")
			if string(again["page"]) != string(got["page"]) || string(again["nonce"]) != `"`+nonce+`"` {
				t.Fatalf("the filed result changed: %s, then %s", got["page"], again["page"])
			}
		})
	}
}

// Invariant: a step goes to a Chrome once, under a nonce no other step has
// Category: replay
// Attack: two calls send one step id at once; many steps are sent in a row
// Refused: exactly one of the two goes out; every step's nonce is new, so a result for one never matches another
func TestAStepGoesOutOnceUnderANonceOfItsOwn(t *testing.T) {
	r := newRelayRig(t)
	ctx := context.Background()
	r.connect(t, "c1")
	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = r.e.s.sendChromeStep(ctx, tenant, chromeStep{ID: "st_1", ChromeID: r.chrome, Op: "read", URL: "https://shop.example/"})
		}()
	}
	close(start)
	wg.Wait()
	sent := 0
	for _, err := range errs {
		if err == nil {
			sent++
		}
	}
	if sent != 1 || len(sentSteps(r, "c1")) != 1 {
		t.Fatalf("one step id sent %d times at once, %d posted", sent, len(sentSteps(r, "c1")))
	}
	for i := 2; i <= 200; i++ {
		if err := r.e.s.sendChromeStep(ctx, tenant, chromeStep{ID: fmt.Sprintf("st_%d", i), ChromeID: r.chrome, Op: "read", URL: "https://shop.example/"}); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]string{}
	for _, s := range sentSteps(r, "c1") {
		nonce, id := s["nonce"].(string), s["id"].(string)
		if len(nonce) < 16 {
			t.Fatalf("%s: nonce %q is short", id, nonce)
		}
		if other, ok := seen[nonce]; ok {
			t.Fatalf("%s and %s share nonce %q", other, id, nonce)
		}
		seen[nonce] = id
	}
	if len(seen) != 200 {
		t.Fatalf("%d steps, want 200", len(seen))
	}
	// A result over step 1's nonce doesn't file for step 2.
	r.event("$default", "c1", signedResult(t, r.ext, "st_2", sentSteps(r, "c1")[0]["nonce"].(string), r.chrome, "crossed"))
	if _, found, _ := r.e.s.chromeResult(ctx, r.chrome, "st_2"); found {
		t.Fatal("a result over another step's nonce was filed")
	}
}
