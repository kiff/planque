package planque

import (
	"bytes"
	"encoding/json"
	"reflect"
	"runtime/debug"
	"testing"

	"github.com/kiff/cloud/contract"
)

// The browser kinds of the connection contract's registration cases: planque
// registers each browser tool in KIFF as one of them.
var browserCaseKinds = map[string]bool{"browser_names": true, "hosted_act": true, "hosted_pay": true, "hosted_read": true, "chrome_relay": true}

// governing is what KIFF classes and governs a registered tool by: the
// request less what names this one connection (its name, server, audience,
// credential and the words for people), which differs by grant.
func governing(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"name", "tool", "url", "audience", "credential", "title", "description", "app", "destructive_hint", "vendor_pins"} {
		delete(m, k)
	}
	return m
}

// planque's half of the connection contract: every tool a hosted browser
// grant registers in KIFF is read as KIFF reads a registration (an unknown
// field refused), passes KIFF's own rules from the contract module at
// planque's pin, and governs exactly as that tool's case in the module's
// vectors says; and every browser tool planque has a case there, so neither
// side adds a browser tool the other doesn't know.
func TestBrowserToolsRegisterAsTheContractSays(t *testing.T) {
	vectors, err := contract.Vectors()
	if err != nil {
		t.Fatal(err)
	}
	hosted := map[string]contract.Vector{}
	for _, v := range vectors {
		if !browserCaseKinds[v.Kind] || v.Want.Status != 201 || v.Kind == "chrome_relay" {
			continue
		}
		var r contract.Registration
		if err := json.Unmarshal(v.Request, &r); err != nil {
			t.Fatalf("case %s: %v", v.ID, err)
		}
		hosted[r.VendorTool] = v
	}
	// Every browser tool planque has, a case in the contract.
	for _, bt := range browserTools {
		if _, ok := hosted[bt.Name]; !ok {
			t.Errorf("planque's browser tool %s has no case in the contract's registrations: add it in kiff/cloud's contract first", bt.Name)
		}
	}
	e := newBrowserEnv(t)
	e.s.HostedHand = true
	e.s.BrowserPay = true
	e.connectPaying("EUR", "shop.example")
	conns := e.kiff.Connections(tenant)
	if len(conns) == 0 {
		t.Fatal("the grant registered nothing in KIFF")
	}
	seen := map[string]bool{}
	for _, c := range conns {
		raw, _ := json.Marshal(c.Connection)
		var reg contract.Registration
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&reg); err != nil {
			t.Errorf("%s: KIFF doesn't read planque's registration: %v", c.Name, err)
			continue
		}
		v, ok := hosted[reg.VendorTool]
		if !ok {
			t.Errorf("%s: planque registers %s, which has no case in the contract", c.Name, reg.VendorTool)
			continue
		}
		seen[reg.VendorTool] = true
		if got, want := governing(t, raw), governing(t, v.Request); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: planque registers %v, the contract's case %s says %v", reg.VendorTool, got, v.ID, want)
		}
	}
	for _, bt := range browserTools {
		if !seen[bt.Name] && bt.Name != browseHandResult {
			t.Logf("%s wasn't registered by this grant", bt.Name)
		}
	}
}

// /healthz says the contract module's version from the build: the pin, as
// the binary was built with it; nothing when the build doesn't list it.
func TestTheContractVersionIsTheBuilds(t *testing.T) {
	pin := "v0.0.0-20261130150542-49f10ad39d98"
	info := &debug.BuildInfo{Deps: []*debug.Module{{Path: "github.com/kiff/other", Version: "v1.0.0"}, {Path: contractModule, Version: pin}}}
	if got := contractVersionIn(info); got != pin {
		t.Errorf("contract: %q, want %q", got, pin)
	}
	info.Deps[1].Replace = &debug.Module{Path: "../contract", Version: "v0.0.0-replaced"}
	if got := contractVersionIn(info); got != "v0.0.0-replaced" {
		t.Errorf("a replaced module: %q", got)
	}
	if got := contractVersionIn(&debug.BuildInfo{}); got != "" {
		t.Errorf("no module: %q", got)
	}
}
