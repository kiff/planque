package planque

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kiff/planque/internal/fakes"
)

// Before PLANQUE_WINDOW_REQUIRED goes on, whether every app signs its routine
// calls in a window or with the approval key is read from live calls: a
// routine call the device key signed with no window, taken only because the
// window isn't required yet, leaves one line naming its route, the platform
// and the app. A call in a window, one by the approval key, and a safe one
// leave none, and the line holds no tenant, device or signature.
// Category: authority
// Attack: none; a routine approve nobody was present for, unseen until the window is required
// Refused: nothing (a count only)
func TestARoutineCallWithoutAWindowIsCountedBeforeItsRequired(t *testing.T) {
	e := newEnv(t)
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	phone := e.device("dev_phone")
	approval := fakes.NewPhone()
	approval.DeviceID = "dev_phone"
	d := e.kiff.Devices["dev_phone"]
	d.Approval = approval
	d.Platform = "android"
	e.kiff.Devices["dev_phone"] = d
	if st, _ := e.enrolAs(phone); st != 201 {
		t.Fatal("enrol")
	}
	logs.Reset() // enrolling is routine too, and counted; this test reads the approve's line
	lines := func() []map[string]any {
		var out []map[string]any
		for _, l := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
			var m map[string]any
			if json.Unmarshal([]byte(l), &m) == nil && m["msg"] == "routine call without a window" {
				out = append(out, m)
			}
		}
		return out
	}
	approve := func(signer *fakes.Phone) int {
		id, digest := e.request()
		st, _ := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, signer, "")
		return st
	}

	// The device key, no window: taken, and counted.
	phone.Window = ""
	if st := approve(phone); st != 200 {
		t.Fatalf("approve by the device key: %d", st)
	}
	got := lines()
	if len(got) != 1 || got[0]["route"] != "POST /v1/accounts/{tenant}/grants/{id}/approve" || got[0]["platform"] != "android" {
		t.Fatalf("the line for a routine call with no window: %v", got)
	}
	line, _ := json.Marshal(got[0])
	for _, kept := range []string{tenant, "dev_phone", "signature"} {
		if strings.Contains(string(line), kept) {
			t.Fatalf("the line names %q: %s", kept, line)
		}
	}

	// Inside an open window, or by the approval key: no line.
	logs.Reset()
	window := "win_" + strings.Repeat("a", 26)
	e.kiff.Windows[window] = "dev_phone"
	phone.Window = window
	if st := approve(phone); st != 200 {
		t.Fatalf("approve in the window: %d", st)
	}
	if st := approve(approval); st != 200 {
		t.Fatalf("approve by the approval key: %d", st)
	}
	// A safe call takes the device key alone, and isn't counted either.
	phone.Window = ""
	id, _ := e.request()
	if st, _ := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+id, nil, phone, ""); st != 200 {
		t.Fatalf("disconnect: %d", st)
	}
	if got := lines(); len(got) != 0 {
		t.Fatalf("counted a call in a window, by the approval key or a safe one: %v", got)
	}
}

// With a computer's window required, a computer's routine call with no window
// is refused before it's taken, so it isn't counted; a phone's, still taken
// with no window, is.
func TestARefusedComputerCallIsNotCountedButAPhonesIs(t *testing.T) {
	e := newEnv(t)
	var logs bytes.Buffer
	phone := e.device("dev_phone")
	if st, _ := e.enrolAs(phone); st != 201 {
		t.Fatal("enrol")
	}
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	e.s.ComputerWindowRequired = true
	approve := func(p *fakes.Phone) int {
		id, digest := e.request()
		st, _ := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, p, "")
		return st
	}
	mac := e.device("dev_mac")
	d := e.kiff.Devices["dev_mac"]
	d.Platform = "macos"
	e.kiff.Devices["dev_mac"] = d
	d = e.kiff.Devices["dev_phone"]
	d.Platform = "android"
	e.kiff.Devices["dev_phone"] = d
	if st := approve(mac); st != 403 {
		t.Fatalf("a Mac's device key, no window: %d, want 403", st)
	}
	if st := approve(phone); st != 200 {
		t.Fatalf("a phone's device key, no window: %d, want 200", st)
	}
	var platforms []string
	for _, l := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil && m["msg"] == "routine call without a window" {
			platforms = append(platforms, fmt.Sprint(m["platform"]))
		}
	}
	if len(platforms) != 1 || platforms[0] != "android" {
		t.Fatalf("counted: %v, want the phone's alone", platforms)
	}
}

// clip never cuts a character in two: a user agent of many-byte characters
// past the limit ends on a whole one, within it.
func TestClipEndsOnAWholeCharacter(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"tafs-android 1.90", 64, "tafs-android 1.90"},
		{strings.Repeat("é", 40), 64, strings.Repeat("é", 32)},
		{"a" + strings.Repeat("é", 40), 64, "a" + strings.Repeat("é", 31)},
		{strings.Repeat("😀", 20), 64, strings.Repeat("😀", 16)},
		{"ab😀", 4, "ab"},
	} {
		got := clip(c.in, c.n)
		if got != c.want || !utf8.ValidString(got) || len(got) > c.n {
			t.Errorf("clip(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}
