package planque

import (
	"context"
	"slices"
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
