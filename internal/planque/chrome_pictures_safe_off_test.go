package planque

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/kiff/planque/internal/store"
)

// Turning kept pictures off takes authority away, so the device key alone
// signs it, window or not, even once the window is required; turning them on
// gives it back, so it stays routine. Who may send either is unchanged: the
// pairer for a Chrome's switch, a manager for every Chrome's. One reading of
// the body decides both the kind and the action, and a body that names its
// switch twice is refused whatever its last value says.
// Category: privacy
// Attack: an "on" signed as an "off", or an off sent by someone it isn't theirs to send
// Refused: an on with the device key alone once the window is required; a
// non-pairer's or a non-manager's off; a switch named twice

// windowlessOnce makes every routine route need a window, for every signer.
func windowlessOnce(c *chromeRig) {
	c.s.WindowRequired, c.s.ComputerWindowRequired = true, true
	c.phone.Window = ""
}

func TestAChromesPicturesOffNeedsNoWindowAndOnStillDoes(t *testing.T) {
	c := newChromeRig(t)
	windowlessOnce(c)
	path := "/v1/accounts/" + tenant + "/chromes/" + c.r.chrome + "/pictures"

	// On, with the device key alone and no window: routine, refused.
	if st, out := c.do("PUT", path, map[string]any{"keep": true}, c.phone, ""); st != http.StatusForbidden || out["code"] != "window_required" {
		t.Fatalf("the pairer's on with no window: %d %v, want 403 window_required", st, out)
	}
	// Off, the same way: safe, taken.
	if st, out := c.do("PUT", path, map[string]any{"keep": false}, c.phone, ""); st != 200 || out["keep_pictures"] != false {
		t.Fatalf("the pairer's off with no window: %d %v, want 200", st, out)
	}

	// Someone else's off, with no window, is still not theirs to send.
	other := c.device("dev_other")
	d := c.kiff.Devices["dev_other"]
	d.Subject = "someone_else"
	c.kiff.Devices["dev_other"] = d
	if st, out := c.do("PUT", path, map[string]any{"keep": false}, other, ""); st != http.StatusForbidden || out["code"] == "window_required" {
		t.Fatalf("another person's off with no window: %d %v, want 403 for not being its pairer", st, out)
	}
}

func TestEveryChromesPicturesOffNeedsNoWindowAndBackOnStillDoes(t *testing.T) {
	c := newChromeRig(t)
	windowlessOnce(c)
	off := "/v1/accounts/" + tenant + "/chromes/pictures"
	manager := c.device("dev_manager")
	d := c.kiff.Devices["dev_manager"]
	d.Subject = "a_manager"
	d.Capabilities = append(d.Capabilities, capAccountSettings)
	c.kiff.Devices["dev_manager"] = d

	// A non-manager's off, with no window: the capability still decides.
	if st, out := c.do("PUT", off, map[string]any{"off": true}, c.phone, ""); st != http.StatusForbidden || out["code"] == "window_required" {
		t.Fatalf("a non-manager's off with no window: %d %v, want 403 for the capability", st, out)
	}
	if c.s.chromePicturesOff(t.Context(), tenant) {
		t.Fatal("a non-manager's off was kept")
	}
	// A manager's off, with no window: safe, taken.
	if st, out := c.do("PUT", off, map[string]any{"off": true}, manager, ""); st != 200 || out["pictures_off"] != true {
		t.Fatalf("a manager's off with no window: %d %v, want 200", st, out)
	}
	// Back on, with no window: routine, refused, and the off stands.
	if st, out := c.do("PUT", off, map[string]any{"off": false}, manager, ""); st != http.StatusForbidden || out["code"] != "window_required" {
		t.Fatalf("a manager's back on with no window: %d %v, want 403 window_required", st, out)
	}
	if !c.s.chromePicturesOff(t.Context(), tenant) {
		t.Fatal("a back on refused for its window lifted the off")
	}
}

func TestAPicturesSwitchNamedTwiceIsRefused(t *testing.T) {
	c := newChromeRig(t)
	windowlessOnce(c)
	manager := c.device("dev_manager")
	d := c.kiff.Devices["dev_manager"]
	d.Subject = "a_manager"
	d.Capabilities = append(d.Capabilities, capAccountSettings)
	c.kiff.Devices["dev_manager"] = d
	keep := "/v1/accounts/" + tenant + "/chromes/" + c.r.chrome + "/pictures"
	off := "/v1/accounts/" + tenant + "/chromes/pictures"
	for _, b := range []struct {
		path, body string
		who        string
	}{
		{keep, `{"keep":false,"keep":true}`, "pairer"},
		{keep, `{"keep":true,"keep":false}`, "pairer"},
		{off, `{"off":true,"off":false}`, "manager"},
		{off, `{"off":false,"off":true}`, "manager"},
		{keep, `{"keep":false,"other":true}`, "pairer"},
		{keep, `{"keep":"false"}`, "pairer"},
		{keep, `{"keep":false} {"keep":true}`, "pairer"},
	} {
		signer := c.phone
		if b.who == "manager" {
			signer = manager
		}
		st, out := c.do("PUT", b.path, json.RawMessage(b.body), signer, "")
		if st == 200 {
			t.Errorf("%s: %d %v, want refused", b.body, st, out)
		}
	}
	if !c.s.chromeKeepsPictures(t.Context(), tenant, c.r.chrome) || c.s.chromePicturesOff(t.Context(), tenant) {
		t.Fatal("a refused switch changed a choice")
	}
}

// decodeSwitch, the one reading the kind and the action share.
func TestDecodeSwitchReadsExactlyOneSwitch(t *testing.T) {
	for _, c := range []struct {
		body string
		want bool
		ok   bool
	}{
		{`{"keep":false}`, false, true},
		{` { "keep" : true } `, true, true},
		{`{}`, false, false},
		{`{"keep":false,"keep":false}`, false, false},
		{`{"keep":null}`, false, false},
		{`{"Keep":false}`, false, false},
		{`[false]`, false, false},
		{`{"keep":false}x`, false, false},
		{``, false, false},
	} {
		got, err := decodeSwitch([]byte(c.body), "keep")
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("%q: %v %v, want %v ok %v", c.body, got, err, c.want, c.ok)
		}
	}
}

// A dashboard deletion's halt refuses what gives authority, so on is refused,
// and never what takes it away: a halted account can still turn pictures off.
func TestAHaltedAccountStillTurnsPicturesOff(t *testing.T) {
	c := newChromeRig(t)
	windowlessOnce(c)
	manager := c.device("dev_manager")
	d := c.kiff.Devices["dev_manager"]
	d.Subject = "a_manager"
	d.Capabilities = append(d.Capabilities, capAccountSettings)
	c.kiff.Devices["dev_manager"] = d
	halt := deletionHalt{At: "2026-12-17T09:00:00Z", By: "step_x"}
	if err := putDoc(t.Context(), c.s.KV, store.Item{PK: tenantPK(tenant), SK: skDeletionHalt}, halt, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	keep := "/v1/accounts/" + tenant + "/chromes/" + c.r.chrome + "/pictures"
	off := "/v1/accounts/" + tenant + "/chromes/pictures"
	if st, out := c.do("PUT", keep, map[string]any{"keep": true}, c.phone, ""); st != http.StatusConflict || out["code"] != "account_deleted" {
		t.Fatalf("an on after the halt: %d %v, want 409 account_deleted", st, out)
	}
	if st, out := c.do("PUT", keep, map[string]any{"keep": false}, c.phone, ""); st != 200 {
		t.Fatalf("the pairer's off after the halt: %d %v, want 200", st, out)
	}
	if st, out := c.do("PUT", off, map[string]any{"off": true}, manager, ""); st != 200 {
		t.Fatalf("a manager's off after the halt: %d %v, want 200", st, out)
	}
}
