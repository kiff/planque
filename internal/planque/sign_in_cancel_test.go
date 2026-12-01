package planque

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
)

// Invariant: the owner's Cancel on a sign-in ends it at planque, not only on the phone
// Category: authority
// Attack: the owner taps Cancel while the vendor's page is open; the vendor finishes it anyway (a consent given
// before skips its Allow), and planque takes the callback and holds a token the owner gave up on (1 Dec, a phone test)
// Refused: Cancel (signed by the device key, as starting the sign-in was at least) refuses every link issued before
// it, sends the grant back to waiting for the owner's approval, and revokes a sign-in nobody confirmed
func TestACancelledSignInConnectsNothing(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	id, digest := e.request()
	path := "/v1/accounts/" + tenant + "/grants/" + id
	_, out := e.do("POST", path+"/approve", map[string]string{"digest": digest}, e.phone, "")
	link := out["sign_in_url"].(string)
	if st, _ := e.do("POST", path+"/sign-in/cancel", map[string]any{}, nil, ""); st < 400 {
		t.Fatalf("an unsigned cancel: %d", st)
	}
	st, out := e.do("POST", path+"/sign-in/cancel", map[string]any{}, e.phone, "")
	if st != 200 || out["status"] != StatusPending {
		t.Fatalf("cancel: %d %v", st, out)
	}
	// The vendor's page finishes after Cancel: the link is refused, and nothing is kept.
	resp, err := http.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("the link after Cancel: %d", resp.StatusCode)
	}
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	var rec tokenRecord
	if _, err := getDoc(context.Background(), e.kv, tenantPK(tenant), skToken(id), &rec); err == nil || g.Status != StatusPending || g.SignedIn {
		t.Fatalf("after Cancel: %s, signed in %v, token kept %v", g.Status, g.SignedIn, err == nil)
	}
}

// A link from before Cancel stays refused once the owner approves again; the new approval's link signs in and connects.
func TestALinkFromBeforeCancelStaysRefusedOnceApprovedAgain(t *testing.T) {
	e := newEnv(t)
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.enrol()
	id, digest := e.request()
	path := "/v1/accounts/" + tenant + "/grants/" + id
	_, out := e.do("POST", path+"/approve", map[string]string{"digest": digest}, e.phone, "")
	before := out["sign_in_url"].(string)
	if st, out := e.do("POST", path+"/sign-in/cancel", map[string]any{}, e.phone, ""); st != 200 {
		t.Fatalf("cancel: %d %v", st, out)
	}
	// A second later, so the same approval isn't the same signed request.
	e.phone.Now = func() time.Time { return time.Now().Add(2 * time.Second) }
	st, out := e.do("POST", path+"/approve", map[string]string{"digest": digest}, e.phone, "")
	if st != 200 {
		t.Fatalf("approved again: %d %v", st, out)
	}
	old, err := http.Get(before)
	if err != nil {
		t.Fatal(err)
	}
	old.Body.Close()
	if old.StatusCode != http.StatusConflict {
		t.Fatalf("the link from before Cancel, once approved again: %d", old.StatusCode)
	}
	if !strings.Contains(logs.String(), `"msg":"sign-in callback refused","grant":"`+id+`","reason":"cancelled"`) {
		t.Fatalf("no refusal line naming Cancel in %s", logs.String())
	}
	if g, _ := e.s.loadGrant(context.Background(), tenant, id); g.Status != StatusApproved || g.SignedIn {
		t.Fatalf("after the old link: %s, signed in %v", g.Status, g.SignedIn)
	}
	code := e.signIn(out["sign_in_url"].(string))
	if st, out := e.do("POST", path+"/confirm", map[string]string{"confirm": code}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("the new sign-in: %d %v", st, out)
	}
}

// A sign-in that came back and nobody confirmed is revoked at the vendor on Cancel, and its code confirms nothing.
func TestCancelRevokesASignInNobodyConfirmed(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	id, digest := e.request()
	path := "/v1/accounts/" + tenant + "/grants/" + id
	_, out := e.do("POST", path+"/approve", map[string]string{"digest": digest}, e.phone, "")
	code := e.signIn(out["sign_in_url"].(string))
	if g, _ := e.s.loadGrant(context.Background(), tenant, id); g.Status != StatusSignedIn {
		t.Fatalf("before Cancel: %s", g.Status)
	}
	if st, out := e.do("POST", path+"/sign-in/cancel", map[string]any{}, e.phone, ""); st != 200 || out["status"] != StatusPending {
		t.Fatalf("cancel: %d %v", st, out)
	}
	if len(e.vendor.Revoked) == 0 {
		t.Fatal("the unconfirmed sign-in was not revoked at the vendor")
	}
	if st, _ := e.do("POST", path+"/confirm", map[string]string{"confirm": code}, e.phone, ""); st != http.StatusConflict {
		t.Fatalf("the code after Cancel: %d", st)
	}
}

// A connection that works is never cut by Cancel: nothing was under way, so it answers as it is.
func TestCancelNeverCutsAWorkingConnection(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	before := len(e.vendor.Revoked)
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/sign-in/cancel", map[string]any{}, e.phone, "")
	if st != 200 || out["status"] != StatusConnected || len(e.vendor.Revoked) != before {
		t.Fatalf("cancel on a connected grant: %d %v, revoked %d → %d", st, out, before, len(e.vendor.Revoked))
	}
	if got, _ := e.s.loadGrant(context.Background(), tenant, g.ID); got.Status != StatusConnected || !got.SignedIn {
		t.Fatalf("after: %s signed in %v", got.Status, got.SignedIn)
	}
}

// Cancel is one log line (the grant, the step, its status), never the code or a token.
func TestACancelIsOneLogLine(t *testing.T) {
	e := newEnv(t)
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.enrol()
	id, digest := e.request()
	path := "/v1/accounts/" + tenant + "/grants/" + id
	_, out := e.do("POST", path+"/approve", map[string]string{"digest": digest}, e.phone, "")
	code := e.signIn(out["sign_in_url"].(string))
	logs.Reset()
	e.do("POST", path+"/sign-in/cancel", map[string]any{}, e.phone, "")
	text := logs.String()
	if !strings.Contains(text, `"msg":"grant sign-in step"`) || !strings.Contains(text, `"step":"sign_in_cancelled"`) || !strings.Contains(text, `"grant":"`+id+`"`) {
		t.Fatalf("no cancel line in %s", text)
	}
	if strings.Contains(text, code) || strings.Contains(text, "access_") || strings.Contains(text, "refresh_") {
		t.Fatal("a code or a token reached the log")
	}
}

// The managed connector's callback is held to the same rule: a link from before Cancel connects nothing, even once
// the owner approves again; the new approval's link signs in and connects.
func TestACancelledConnectorSignInConnectsNothing(t *testing.T) {
	e, f := newConnectorFixture(t)
	v := requestConnector(t, e)
	id := v["id"].(string)
	path := "/v1/accounts/" + tenant + "/grants/" + id
	if st, out := e.do("POST", path+"/approve", map[string]any{"digest": v["digest"]}, e.phone, ""); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	before := f.callback
	if st, out := e.do("POST", path+"/sign-in/cancel", map[string]any{}, e.phone, ""); st != 200 || out["status"] != StatusPending {
		t.Fatalf("cancel: %d %v", st, out)
	}
	// The provider's connection for that sign-in is disabled there too.
	if len(f.revoked) != 1 {
		t.Fatalf("the provider's connection after Cancel: revoked %v", f.revoked)
	}
	// A second later, so the same approval isn't the same signed request.
	e.phone.Now = func() time.Time { return time.Now().Add(2 * time.Second) }
	if st, out := e.do("POST", path+"/approve", map[string]any{"digest": v["digest"]}, e.phone, ""); st != 200 {
		t.Fatalf("approved again: %d %v", st, out)
	}
	if f.callback == before {
		t.Fatal("approving again made no new link")
	}
	resp, err := e.client.Get(before + "&status=ACTIVE")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("the link from before Cancel: %d", resp.StatusCode)
	}
	if g, _ := e.s.loadGrant(context.Background(), tenant, id); g.Status != StatusApproved || g.SignedIn {
		t.Fatalf("after the old link: %s, signed in %v", g.Status, g.SignedIn)
	}
	code := e.signIn(f.callback + "&status=ACTIVE")
	if st, out := e.do("POST", path+"/confirm", map[string]string{"confirm": code}, e.phone, ""); st != 200 {
		t.Fatalf("the new sign-in: %d %v", st, out)
	}
}

// Cancel takes the device key alone, never more than starting the sign-in did: with an approval window required, a
// device-key signature naming none is taken, as a disconnect's is (1 Dec: a Cancel must never be refused for its key).
func TestCancelTakesTheDeviceKeyAloneWithAWindowRequired(t *testing.T) {
	e := newEnv(t)
	phone := e.device("dev_phone")
	approval := fakes.NewPhone()
	approval.DeviceID = "dev_phone"
	d := e.kiff.Devices["dev_phone"]
	d.Approval = approval
	e.kiff.Devices["dev_phone"] = d
	if st, _ := e.enrolAs(phone); st != 201 {
		t.Fatal("enrol")
	}
	id, digest := e.request()
	path := "/v1/accounts/" + tenant + "/grants/" + id
	if st, out := e.do("POST", path+"/approve", map[string]string{"digest": digest}, approval, ""); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	e.s.WindowRequired = true
	phone.Window = ""
	if st, out := e.do("POST", path+"/sign-in/cancel", map[string]any{}, phone, ""); st != 200 || out["status"] != StatusPending {
		t.Fatalf("cancel with the device key alone, window required: %d %v", st, out)
	}
}
