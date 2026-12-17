package planque

import (
	"strings"
	"testing"
)

// A first device has no approval key and no window of its own, and enrolment
// is routine. With the window required, its device key alone is refused, so a
// new account can't enrol until KIFF opens a window for the device when it's
// paired. Once KIFF does, the same enrolment signed in that window goes
// through. This pins both halves: the setting goes on only once KIFF opens the
// first device's window.
func TestAFirstDeviceEnrolsOnlyInAWindowOnceRequired(t *testing.T) {
	e := newEnv(t)
	e.s.WindowRequired = true
	phone := e.device("dev_first")

	st, out := e.enrolAs(phone)
	if st != 403 || out["code"] != "window_required" {
		t.Fatalf("a first device's key alone, window required: %d %v, want 403 window_required", st, out)
	}

	pairing := "win_" + strings.Repeat("p", 26) // the window KIFF opens when the device is paired
	e.kiff.Windows[pairing] = "dev_first"
	phone.Window = pairing
	if st, out := e.enrolAs(phone); st != 201 {
		t.Fatalf("a first device in the window KIFF opened at pairing: %d %v, want 201", st, out)
	}
}
