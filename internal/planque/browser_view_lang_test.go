package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/words"
)

// The phone's sign-in view speaks its grant's language: the busy answer's
// words and a refusal inside the view (a card number typed) are the grant's
// language, while the busy answer's error stays English for logs.
func TestTheSignInViewSpeaksItsGrantsLanguage(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := context.Background()
	stored, err := e.s.loadGrant(ctx, g.Tenant, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.Lang = "fr"
	if err := e.s.saveGrant(ctx, stored); err != nil {
		t.Fatal(err)
	}
	fr, en := words.For("fr"), words.For("en")

	// Busy: a taf's call holds the account's browser.
	l, _, err := e.s.takeBrowserLease(ctx, g.Tenant, paceReach{}, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	st, out := e.startView(g.ID, nil)
	if st != 409 || out["code"] != browser.CodeBrowserBusy {
		t.Fatalf("busy: %d %v", st, out)
	}
	secs := int(out["retry_after"].(float64))
	if out["words"] != fr.BusyTaf(secs) {
		t.Fatalf("busy words aren't the grant's language: %q, want %q", out["words"], fr.BusyTaf(secs))
	}
	if out["error"] != en.BusyTaf(secs) {
		t.Fatalf("busy error isn't English: %q", out["error"])
	}
	e.s.dropBrowserLease(ctx, l)

	// Busy between sessions: the worker is getting a fresh one ready.
	e.b.Busy = true
	st, out = e.startView(g.ID, map[string]any{"url": fakes.ShopItem})
	if st != 409 || out["code"] != browser.CodeBrowserBusy {
		t.Fatalf("worker busy: %d %v", st, out)
	}
	secs = int(out["retry_after"].(float64))
	if out["words"] != fr.BusyFresh(secs) || out["error"] != en.BusyFresh(secs) {
		t.Fatalf("worker busy: words %q, error %q", out["words"], out["error"])
	}
	e.b.Busy = false

	// Open: the opening line, then a card number typed in the view.
	st, out = e.startView(g.ID, map[string]any{"url": fakes.ShopLogin})
	if st != 200 || out["words"] != fr.ViewOpened {
		t.Fatalf("open: %d %v", st, out)
	}
	st, _, raw := e.view("POST", out["view"].(string)+"/input", map[string]any{"kind": "type", "text": "my card 4000-0000-0000-0002"})
	if st != 409 || !strings.Contains(string(raw), jsonText(fr.WhyCardTyped)) {
		t.Fatalf("a card number typed: %d %s, want the French line", st, raw)
	}
	if strings.Contains(string(raw), jsonText(en.WhyCardTyped)) {
		t.Fatalf("a card number typed answered in English: %s", raw)
	}
}

// jsonText is s as it reads inside a JSON string.
func jsonText(s string) string {
	b, _ := json.Marshal(s)
	return strings.Trim(string(b), `"`)
}
