package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
)

// Every route in docs/routine-routes.json approves, confirms, widens or erases
// (the account's own erase too, routine behind its check for anything kept):
// each is routine (kiff/tafs#494), so a device key signing one alone is
// refused once the window is required, a phone's with WindowRequired and a
// computer's with ComputerWindowRequired. A route moved to the device key
// alone, a safe one, fails here; TestRoutineRoutesArePublished keeps the list
// the code's.
func TestEveryRoutineRouteRefusesADeviceKeyWithNoWindowOnceRequired(t *testing.T) {
	routineRoutes := publishedRoutineRoutes(t)
	e := newEnv(t)
	phone := e.device("dev_phone")
	if st, _ := e.enrolAs(phone); st != 201 {
		t.Fatal("enrol")
	}
	id, _ := e.request()
	mac := e.device("dev_mac")
	d := e.kiff.Devices["dev_mac"]
	d.Platform = "macos"
	e.kiff.Devices["dev_mac"] = d
	pc := e.device("dev_pc")
	d = e.kiff.Devices["dev_pc"]
	d.Platform = "windows"
	e.kiff.Devices["dev_pc"] = d
	d = e.kiff.Devices["dev_phone"]
	d.Platform = "ios"
	e.kiff.Devices["dev_phone"] = d
	for _, id := range []string{"dev_phone", "dev_mac", "dev_pc"} {
		d := e.kiff.Devices[id]
		d.Capabilities = append(d.Capabilities, "account.settings") // an admin's, for the pictures' off
		e.kiff.Devices[id] = d
	}
	path := func(route string) (string, string) {
		method, p, _ := strings.Cut(route, " ")
		p = strings.NewReplacer("{tenant}", tenant, "{id}", id, "{pairing}", "pair_1", "{lookup}", "look_1", "{hand}", "hand_1").Replace(p)
		return method, p
	}
	for _, c := range []struct {
		name            string
		who             string
		phone, computer bool
		want            bool
	}{
		{"a phone, WindowRequired", "dev_phone", true, false, true},
		{"a Mac, ComputerWindowRequired", "dev_mac", false, true, true},
		{"a Windows PC, ComputerWindowRequired", "dev_pc", false, true, true},
		{"a phone, ComputerWindowRequired only", "dev_phone", false, true, false},
		{"a Mac, both off", "dev_mac", false, false, false},
	} {
		e.s.WindowRequired, e.s.ComputerWindowRequired = c.phone, c.computer
		signer := map[string]*fakes.Phone{"dev_phone": phone, "dev_mac": mac, "dev_pc": pc}[c.who]
		signer.Window = ""
		for _, route := range routineRoutes {
			if !c.want && route == "DELETE /v1/accounts/{tenant}" {
				continue // taken, it would erase the account the later cases call on
			}
			method, p := path(route)
			st, out := e.do(method, p, map[string]any{}, signer, "")
			refused := st == 403 && out["code"] == "window_required"
			if refused != c.want {
				t.Errorf("%s: %s %s with the device key alone: %d %v, want window_required %v", c.name, method, p, st, out, c.want)
			}
		}
	}
}
