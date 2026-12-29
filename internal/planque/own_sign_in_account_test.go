package planque

import (
	"context"
	"testing"
	"time"

	"github.com/kiff/planque/internal/oauth"
)

// The same rule as for a provider's apps (shared_vendor_account_test.go), for apps joined by the vendor's own sign-in: two
// tafs each signed in apart, on one account at one vendor. A vendor can end every sign-in of an account to one client when
// one of them is revoked, so removing one taf revokes nothing while the other may be on that account.

// twoListedSignIns signs in twice, apart, at the test vendor, and returns both connections.
func twoListedSignIns(t *testing.T, e *env) (a, b *Grant) {
	t.Helper()
	ids := make([]string, 2)
	for i := range ids {
		e.enrol()
		_, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{}}, nil, "k_setup")
		ids[i] = out["id"].(string)
		if st, out := e.approveAndSignIn(ids[i], out["digest"].(string)); st != 200 || out["status"] != StatusListed {
			t.Fatalf("sign-in %d: %d %v", i+1, st, out)
		}
		time.Sleep(1100 * time.Millisecond) // the next signed request is a second later
	}
	a, b = e.grant(ids[0]), e.grant(ids[1])
	if a.Account == "" || a.Account != b.Account {
		t.Fatalf("setup: the vendor named the accounts %q and %q", a.Account, b.Account)
	}
	if acc, ref := e.vendor.Live(); acc != 2 || ref != 2 {
		t.Fatalf("setup: %d access and %d refresh tokens live, want 2 of each", acc, ref)
	}
	return a, b
}

func (e *env) grant(id string) *Grant {
	e.t.Helper()
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return g
}

func (e *env) disconnect(g *Grant) {
	e.t.Helper()
	if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 || out["status"] != StatusDisconnected {
		e.t.Fatalf("disconnect %s: %d %v", g.ID, st, out)
	}
}

func (e *env) live(want int, when string) {
	e.t.Helper()
	if acc, ref := e.vendor.Live(); acc != want || ref != want {
		e.t.Fatalf("%s: %d access and %d refresh tokens live at the vendor, want %d of each", when, acc, ref, want)
	}
}

// Category: authority
// Attack: removing one taf's own sign-in revokes it at the vendor, which can end the other taf's sign-in on that account
// Refused: nothing is revoked while the other connection lives; the last removal revokes its own, and the sweep the kept one
func TestRemovingOneOfTwoOwnSignInsOnOneAccountSignsNoOneOut(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, b := twoListedSignIns(t, e)
	e.disconnect(a)
	e.live(2, "after the first taf's connection was removed")
	if g := e.grant(b.ID); g.Status != StatusListed {
		t.Fatalf("the other taf's connection after the first's removal: %s", g.Status)
	}
	if n, err := e.s.SweepKept(ctx); err != nil || n != 0 {
		t.Fatalf("the sweep while the other lives: %d given back, %v", n, err)
	}
	e.live(2, "after the sweep, with the other connection live")
	e.disconnect(b)
	e.live(1, "after the last connection was removed")
	if n, err := e.s.SweepKept(ctx); err != nil || n != 1 {
		t.Fatalf("the sweep once none is live: %d given back, %v", n, err)
	}
	e.live(0, "after the sweep gave the first one back")
}

// Where the vendor named no account for one of them, the two are taken as possibly one account.
func TestAnOwnSignInWithNoAccountNamedIsTakenAsPossiblyTheOthers(t *testing.T) {
	e := newEnv(t)
	a, b := twoListedSignIns(t, e)
	b.Account = ""
	if err := e.s.saveGrant(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	e.disconnect(a)
	e.live(2, "after the first was removed, the other naming no account")
}

// Two that the vendor named as different accounts don't share: removing one revokes it, as before.
func TestOwnSignInsOnDifferentAccountsAreRevokedOnRemoval(t *testing.T) {
	e := newEnv(t)
	a, b := twoListedSignIns(t, e)
	b.Account = "acct_another"
	if err := e.s.saveGrant(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	e.disconnect(a)
	e.live(1, "after the first was removed, the other on another account")
	if g := e.grant(b.ID); g.Status != StatusListed {
		t.Fatalf("the other account's connection: %s", g.Status)
	}
}

// What counts as one vendor's sign-in: the same vendor, its own sign-in, a sign-in it revokes; never a key, a bot's token, a
// browser, a provider's app, another vendor or an ended connection.
func TestWhoMayShareAnAccountByItsOwnSignIn(t *testing.T) {
	signIn := func(issuer, account string) *Grant {
		return &Grant{ID: issuer + account, Status: StatusConnected, Account: account, Vendor: vendorMeta(issuer)}
	}
	a := signIn("https://vendor.example", "acct_1")
	other := func(f func(*Grant)) *Grant {
		g := signIn("https://vendor.example", "acct_1")
		g.ID = "other"
		f(g)
		return g
	}
	for _, c := range []struct {
		name string
		b    *Grant
		want bool
	}{
		{"the same account", other(func(*Grant) {}), true},
		{"no account named", other(func(g *Grant) { g.Account = "" }), true},
		{"another account", other(func(g *Grant) { g.Account = "acct_2" }), false},
		{"another vendor", other(func(g *Grant) { g.Vendor = vendorMeta("https://another.example") }), false},
		{"a key", other(func(g *Grant) { g.Request.Kind = KindAPIKey }), false},
		{"a browser", other(func(g *Grant) { g.Request.Kind = KindBrowser }), false},
		{"a bot's token", other(func(g *Grant) { g.Telegram = &TelegramBot{} }), false},
		{"a provider's app", other(func(g *Grant) { g.Request.Connector = &ConnectorRequest{Provider: "composio", Toolkit: "stripe"} }), false},
		{"disconnected", other(func(g *Grant) { g.Status = StatusDisconnected }), false},
		{"failed", other(func(g *Grant) { g.Status = StatusFailed }), false},
		{"asked for, never signed in to", other(func(g *Grant) { g.Status = StatusPending }), false},
		{"signed in to, its tools not chosen", other(func(g *Grant) { g.Status = StatusListed }), true},
		{"itself", a, false},
	} {
		if got := mayShareOwnAccount(a, c.b); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func vendorMeta(issuer string) oauth.Metadata { return oauth.Metadata{Issuer: issuer} }

// A new sign-in that ends while its own connection goes on (cancelled, or never confirmed) keeps nothing for another taf on the
// same account: only an ended connection's sign-in is given back by the sweep, so one kept there would stay live at the
// vendor for good, while its record said it was revoked. It's revoked at once, as before.
func TestACancelledSignInBesideAnotherTafsIsRevoked(t *testing.T) {
	e := newEnv(t)
	a, _ := twoListedSignIns(t, e)
	_ = a
	_, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_other", "tools": []any{}}, nil, "k_setup")
	id := out["id"].(string)
	path := "/v1/accounts/" + tenant + "/grants/" + id
	_, out = e.do("POST", path+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, "")
	e.signIn(out["sign_in_url"].(string))
	e.live(3, "after the third sign-in came back, unconfirmed")
	if st, out := e.do("POST", path+"/sign-in/cancel", map[string]any{}, e.phone, ""); st != 200 {
		t.Fatalf("cancel: %d %v", st, out)
	}
	e.live(2, "after the unconfirmed sign-in was cancelled")
	if n, err := e.s.SweepKept(context.Background()); err != nil || n != 0 {
		t.Fatalf("the sweep: %d given back, %v", n, err)
	}
	e.live(2, "after the sweep")
}

// A taf that's removed ends every connection it has at once: two of its own sign-ins on one account keep nothing for each
// other, and both are revoked, as before.
func TestRemovingATafWithTwoSignInsOnOneAccountRevokesBoth(t *testing.T) {
	e := newEnv(t)
	e.people()
	twoListedSignIns(t, e)
	if st, out := e.endAgent(tenant, "agt_taf", "s_owner", ""); st != 200 {
		t.Fatalf("end: %d %v", st, out)
	}
	e.live(0, "after the taf was removed")
}

// A new sign-in for a signed-out connection that nobody confirms in time goes at the vendor, though another taf's connection
// may be on the same account: its connection goes on, signed out, so nothing would give a kept one back.
func TestAnUnconfirmedSignInBesideAnotherTafsIsRevoked(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	tok, it, _ := e.s.openToken(ctx, g)
	tok.Expiry = time.Now().Add(-time.Second)
	_ = e.s.storeToken(ctx, g, tok, &it.Ver)
	e.vendor.SignOut()
	_, _ = e.kiff.Call(ctx, "k_taf", "list_charges", map[string]any{})
	e.live(0, "after the vendor signed everything out")

	// Another taf signs in to the same account.
	time.Sleep(1100 * time.Millisecond)
	_, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_other", "tools": []any{}}, nil, "k_setup")
	if st, out := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 || out["status"] != StatusListed {
		t.Fatalf("the other taf's sign-in: %d %v", st, out)
	}
	e.live(1, "after the other taf signed in")

	// The first signs in again, and nobody confirms it.
	now, _ := e.s.loadGrant(ctx, tenant, g.ID)
	time.Sleep(1100 * time.Millisecond)
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/approve", map[string]string{"digest": now.Digest}, e.phone, "")
	if st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	_ = e.signIn(out["sign_in_url"].(string))
	e.live(2, "after the new sign-in came back, unconfirmed")
	e.s.Now = func() time.Time { return time.Now().Add(signInTTL + time.Minute) }
	later, _ := e.s.loadGrant(ctx, tenant, g.ID)
	if _, err := e.s.expire(ctx, later); err != nil {
		t.Fatal(err)
	}
	e.live(1, "after the unconfirmed sign-in ran out")
	if later, _ = e.s.loadGrant(ctx, tenant, g.ID); later.Status != StatusNeedsReconnect {
		t.Fatalf("the connection after: %s", later.Status)
	}
}
