package planque

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
)

// A Disconnect while a taf's call is still running: the call started with no
// saved sign-in, and its session closes after the grant's sign-ins were
// deleted. Nothing is sealed for the disconnected grant.
func TestADisconnectDuringACallLeavesNoSignIn(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	var disconnected bool
	e.b.BeforeClose = func() {
		if disconnected {
			return
		}
		disconnected = true
		e.b.BeforeClose = nil
		if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 || out["status"] != StatusDisconnected {
			t.Fatalf("disconnect: %d %v", st, out)
		}
	}
	e.call(g, "browse_open", map[string]any{"url": fakes.ShopItem})
	if !disconnected {
		t.Fatal("the call's session never closed")
	}
	if held, err := e.s.holdsBrowserState(context.Background(), g); err != nil || held {
		t.Fatalf("a sign-in was sealed for the disconnected grant (%v)", err)
	}
	it, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skBrowserState(g.ID))
	if ok && (strings.Contains(string(it.Doc), `"sealed":"`) || it.TTL == 0) {
		t.Fatalf("the grant's record: %s (ttl %d)", it.Doc, it.TTL)
	}
}

// A session that started before a wipe seals nothing after it, whether it
// started with a saved sign-in or with none; one that starts after it seals
// as before.
func TestASessionStartedBeforeAWipeSealsNothing(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := context.Background()
	_, none, err := e.s.openBrowserState(ctx, g)
	if err != nil || none != 0 {
		t.Fatalf("before any sign-in: version %d, %v", none, err)
	}
	e.s.keepBrowserState(ctx, g, []byte(`{"cookies":[{"name":"session","value":"one"}]}`), nil)
	_, kept, err := e.s.openBrowserState(ctx, g)
	if err != nil || kept == 0 {
		t.Fatalf("after a sign-in: version %d, %v", kept, err)
	}
	if err := e.s.wipeBrowserState(ctx, g); err != nil {
		t.Fatal(err)
	}
	for _, from := range []int64{none, kept} {
		e.s.keepBrowserState(ctx, g, []byte(`{"cookies":[{"name":"session","value":"stale"}]}`), &from)
	}
	if held, err := e.s.holdsBrowserState(ctx, g); err != nil || held {
		t.Fatalf("a session from before the wipe sealed over it (%v)", err)
	}
	state, wiped, err := e.s.openBrowserState(ctx, g)
	if err != nil || state != nil || wiped <= kept {
		t.Fatalf("after the wipe: %s at version %d (kept at %d), %v", state, wiped, kept, err)
	}
	e.s.keepBrowserState(ctx, g, []byte(`{"cookies":[{"name":"session","value":"fresh"}]}`), &wiped)
	if state, _, err := e.s.openBrowserState(ctx, g); err != nil || !strings.Contains(string(state), "fresh") {
		t.Fatalf("a session from after the wipe: %s, %v", state, err)
	}
}
