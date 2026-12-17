package planque

import (
	"context"
	"testing"

	"github.com/kiff/planque/internal/stepkey"
)

// A step says whether its act is pictured: "shots": true, signed with the
// rest, exactly when planque records the allowance for its picture, and on
// no other step. A build that checks it takes a picture only then, so one
// that nobody said yes to never leaves the browser.
func TestAStepSaysSignedWhetherItsActIsPictured(t *testing.T) {
	ctx := context.Background()
	c := newChromeRig(t)
	c.r.connect(t, "c1")
	c.s.ChromeScreenshots = true
	c.pics.yes.Store(true)
	c.pics.later(picturesFresh)
	g := c.grantOn(t, "agt_taf", []string{"shop.example"}, browseOpen, browseAct)
	if !g.Request.Browser.Shots {
		t.Fatal("the grant wasn't approved with pictures")
	}
	send := func(id, op string, shots bool) (map[string]any, bool) {
		t.Helper()
		if err := c.s.sendChromeStep(ctx, tenant, chromeStep{Shots: shots, ID: id, ChromeID: c.r.chrome, Run: "run_" + id, Grant: g.ID, Sites: []string{"shop.example"}, Op: op}); err != nil {
			t.Fatal(err)
		}
		m := c.r.poster.last("c1")
		step, _ := m["step"].(map[string]any)
		sig, _ := m["sig"].(string)
		if step == nil || step["id"] != id || !stepkey.Verify(c.r.planque.PublicKey(), labelStep, step, sig) {
			t.Fatalf("%s: not a step planque signed: %v", id, m)
		}
		_, err := getDoc(ctx, c.s.KV, pkChromeShotAllowed(c.r.chrome, id), "-", &chromeShotAllowed{})
		return step, err == nil
	}

	// An act under the yes: signed shots, and its picture allowed.
	step, allowed := send("stp_1", "act", true)
	if step["shots"] != true || !allowed {
		t.Fatalf("a pictured act: shots %v, allowed %v", step["shots"], allowed)
	}
	// Forged either way, the signature fails: shots is inside what's signed.
	sig := c.r.poster.last("c1")["sig"].(string)
	forged := map[string]any{}
	for k, v := range step {
		forged[k] = v
	}
	delete(forged, "shots")
	if stepkey.Verify(c.r.planque.PublicKey(), labelStep, forged, sig) {
		t.Fatal("shots taken off the step still verifies")
	}

	// Not an act, or a grant approved without pictures: no shots, nothing allowed.
	for _, tc := range []struct {
		id, op string
		shots  bool
	}{{"stp_2", "open", true}, {"stp_3", "read", true}, {"stp_4", "act", false}} {
		step, allowed := send(tc.id, tc.op, tc.shots)
		if _, ok := step["shots"]; ok || allowed {
			t.Errorf("%s (%s, grant shots %v): shots %v, allowed %v", tc.id, tc.op, tc.shots, step["shots"], allowed)
		}
	}
	// The yes withdrawn: the kept record is the pairer's alone
	// (d-2026-12-14-pm-record-optin), so the next act is still pictured.
	c.pics.yes.Store(false)
	c.pics.later(picturesFresh)
	step, allowed = send("stp_5", "act", true)
	if step["shots"] != true || !allowed {
		t.Fatalf("an act after the yes was withdrawn: shots %v, allowed %v", step["shots"], allowed)
	}
	// Screenshots off on this planque: the same.
	c.pics.yes.Store(true)
	c.pics.later(picturesFresh)
	c.s.ChromeScreenshots = false
	step, allowed = send("stp_6", "act", true)
	if _, ok := step["shots"]; ok || allowed {
		t.Fatalf("an act with screenshots off: shots %v, allowed %v", step["shots"], allowed)
	}
}
