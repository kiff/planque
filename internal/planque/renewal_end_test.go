package planque

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/oauth"
)

// renewing gives g a new sign-in, done at the vendor and not confirmed: its
// token is held apart (skRenewal) until the approving phone confirms it.
func (e *env) renewing(g *Grant) oauth.Token {
	e.t.Helper()
	time.Sleep(1100 * time.Millisecond) // a signed request is told apart by its second
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/approve", map[string]string{"digest": g.Digest}, e.phone, "")
	if st != 200 || out["sign_in_url"] == nil {
		e.t.Fatalf("sign in again: %d %v", st, out)
	}
	_ = e.signIn(out["sign_in_url"].(string)) // signed in, never confirmed
	held, err := e.s.loadGrant(context.Background(), tenant, g.ID)
	if err != nil || held.Renewal == nil {
		e.t.Fatalf("signed in again: %v %+v", err, held.Renewal)
	}
	fresh, err := e.s.openRenewal(context.Background(), held)
	if err != nil || fresh.Refresh == "" {
		e.t.Fatalf("the new sign-in's token: %v", err)
	}
	return fresh
}

// noRenewalLeft fails unless the new sign-in's token was revoked at the
// vendor and is no longer held.
func (e *env) noRenewalLeft(g *Grant, fresh oauth.Token) {
	e.t.Helper()
	if !slices.Contains(e.vendor.Revoked, fresh.Refresh) {
		e.t.Errorf("the new sign-in's refresh token is still live at the vendor: revoked %v", e.vendor.Revoked)
	}
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skRenewal(g.ID)); ok {
		e.t.Error("the new sign-in's token is still held")
	}
}

// The owner disconnects a connection while a new sign-in for it waits for
// the phone's confirmation: both sign-ins end, the new one too.
func TestDisconnectingRevokesANewSignInNotYetConfirmed(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	fresh := e.renewing(g)
	if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 || out["status"] != StatusDisconnected {
		t.Fatalf("disconnect: %d %v", st, out)
	}
	e.noRenewalLeft(g, fresh)
}

// Ending a removed taf's agent while one of its connections has a new
// sign-in under way ends the new sign-in too.
func TestEndingAnAgentRevokesANewSignInNotYetConfirmed(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	e.people()
	g := e.connect()
	fresh := e.renewing(g)
	if st, out := e.endAgent(tenant, "agt_taf", "s_owner", ""); st != 200 {
		t.Fatalf("end: %d %v", st, out)
	}
	e.noRenewalLeft(g, fresh)
}

// The vendor refuses to revoke the new sign-in when the owner disconnects:
// it's deleted all the same, since nothing could revoke it later, and the
// grant's record says the vendor didn't confirm.
func TestDisconnectingDropsANewSignInTheVendorWontRevoke(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.renewing(g)
	e.vendor.RevokeFails = 1
	if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 || out["status"] != StatusDisconnected {
		t.Fatalf("disconnect: %d %v", st, out)
	}
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skRenewal(g.ID)); ok {
		t.Error("the new sign-in's token is still held after the disconnect")
	}
	now, err := e.s.loadGrant(context.Background(), tenant, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if now.Renewal != nil || !strings.Contains(lastEvent(now), "did not confirm revoking the new sign-in") {
		t.Errorf("after the disconnect: renewal %v, %q", now.Renewal, lastEvent(now))
	}
}

// On the sweep's paths (revokeNow), a new sign-in the vendor won't revoke is
// kept for the next run and its error returned, but the sign-in in use is
// revoked all the same; the next run revokes the new one.
func TestTheSweepRevokesTheSignInInUseWhenTheNewOneWont(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	g := e.connect()
	old, _, _ := e.s.openToken(ctx, g)
	fresh := e.renewing(g)
	held, err := e.s.loadGrant(ctx, tenant, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.vendor.RevokeFails = 1
	if err := e.s.revokeNow(ctx, held); err == nil {
		t.Fatal("a new sign-in the vendor wouldn't revoke: no error")
	}
	if !slices.Contains(e.vendor.Revoked, old.Refresh) {
		t.Errorf("the sign-in in use waited on the new one: revoked %v", e.vendor.Revoked)
	}
	if _, _, err := e.s.openToken(ctx, held); err == nil {
		t.Error("the sign-in in use is still held")
	}
	if _, ok, _ := e.kv.Get(ctx, tenantPK(tenant), skRenewal(g.ID)); !ok {
		t.Fatal("the new sign-in was dropped before the vendor confirmed revoking it")
	}
	// The next run: the vendor answers, and the new sign-in goes.
	held, _ = e.s.loadGrant(ctx, tenant, g.ID)
	if err := e.s.revokeNow(ctx, held); err != nil {
		t.Fatalf("the next run: %v", err)
	}
	e.noRenewalLeft(g, fresh)
}
