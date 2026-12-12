package planque

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/words"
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

// The owner's own view seals at Done only when no wipe came after it
// opened: a Disconnect while the view closes leaves no sign-in, and Done
// says nothing was kept.
func TestADisconnectDuringTheOwnersViewLeavesNoSignIn(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin})
	if st != 200 {
		t.Fatalf("start: %d %v", st, out)
	}
	viewURL := out["view"].(string)
	for _, in := range []map[string]any{{"kind": "type", "text": "hunter2"}, {"kind": "key", "key": "Enter"}} {
		if st, _, raw := e.view("POST", viewURL+"/input", in); st != 200 {
			t.Fatalf("input: %d %s", st, raw)
		}
	}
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
	st, _, raw := e.view("POST", viewURL+"/done", nil)
	if st != 200 || !strings.Contains(string(raw), words.For("en").WipedDone) {
		t.Fatalf("done: %d %s", st, raw)
	}
	if held, err := e.s.holdsBrowserState(context.Background(), g); err != nil || held {
		t.Fatalf("a sign-in was sealed for the disconnected grant (%v)", err)
	}
}

// A sign-in a taf's call sealed while the owner's view was open is no wipe:
// the owner's Done seals over it, as the newest.
func TestTheOwnersViewSealsOverACallsNewerSignIn(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := context.Background()
	st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin})
	if st != 200 {
		t.Fatalf("start: %d %v", st, out)
	}
	e.s.keepBrowserState(ctx, g, []byte(`{"cookies":[{"name":"call"}]}`), new(int64))
	if held, _ := e.s.holdsBrowserState(ctx, g); !held {
		t.Fatal("the call's sign-in wasn't sealed")
	}
	viewURL := out["view"].(string)
	for _, in := range []map[string]any{{"kind": "type", "text": "hunter2"}, {"kind": "key", "key": "Enter"}} {
		if st, _, raw := e.view("POST", viewURL+"/input", in); st != 200 {
			t.Fatalf("input: %d %s", st, raw)
		}
	}
	if st, _, raw := e.view("POST", viewURL+"/done", nil); st != 200 || strings.Contains(string(raw), words.For("en").WipedDone) {
		t.Fatalf("done: %d %s", st, raw)
	}
	state, ver, err := e.s.openBrowserState(ctx, g)
	if err != nil || ver != 2 || strings.Contains(string(state), `"call"`) {
		t.Fatalf("the view's sign-in isn't the newest: v%d %s (%v)", ver, state, err)
	}
}

// A wipe while the owner's view is open, then a sign-in sealed over it by a
// session that started after the wipe: the wipe still counts for the view,
// whose session opened before it, so its Done seals nothing (wiped_at).
func TestASealOverAWipeDoesntHideItFromTheOwnersView(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := context.Background()
	st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin})
	if st != 200 {
		t.Fatalf("start: %d %v", st, out)
	}
	viewURL := out["view"].(string)
	for _, in := range []map[string]any{{"kind": "type", "text": "hunter2"}, {"kind": "key", "key": "Enter"}} {
		if st, _, raw := e.view("POST", viewURL+"/input", in); st != 200 {
			t.Fatalf("input: %d %s", st, raw)
		}
	}
	if err := e.s.wipeBrowserState(ctx, g); err != nil {
		t.Fatal(err)
	}
	_, ver, err := e.s.openBrowserState(ctx, g)
	if err != nil || ver == 0 {
		t.Fatalf("the wipe: v%d (%v)", ver, err)
	}
	e.s.keepBrowserState(ctx, g, []byte(`{"cookies":[{"name":"after"}]}`), &ver)
	if held, _ := e.s.holdsBrowserState(ctx, g); !held {
		t.Fatal("the later session's sign-in wasn't sealed")
	}
	if st, _, raw := e.view("POST", viewURL+"/done", nil); st != 200 || !strings.Contains(string(raw), words.For("en").WipedDone) {
		t.Fatalf("done: %d %s", st, raw)
	}
	state, _, err := e.s.openBrowserState(ctx, g)
	if err != nil || !strings.Contains(string(state), `"after"`) {
		t.Fatalf("the view's pre-wipe sign-in was sealed over the later one: %s (%v)", state, err)
	}
}
