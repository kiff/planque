package planque

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/profile"
	"github.com/kiff/planque/internal/store"
)

// Each value a grant fixes in the vendor's body is a pin KIFF signs, as the JSON it is, so a held call shows it: but those
// KIFF holds already as the tool's fixed arguments, and a null, which is no figure.
func TestEachValueAGrantFixesIsAPinKIFFSigns(t *testing.T) {
	g := &Grant{Request: Request{Server: "https://mcp.vendor.example/mcp"}}
	tool := GrantedTool{ToolRequest: ToolRequest{Tool: "create_coupon", Name: "create_coupon", Fixed: map[string]json.RawMessage{
		"coupon.percent_off": json.RawMessage(`50`), "duration": json.RawMessage(`"once"`), "note": json.RawMessage(`null`),
		"expand": json.RawMessage(`[ "a", "b" ]`)}}}
	want := []kiff.Pin{
		{Path: "coupon.percent_off", Value: json.RawMessage(`50`), Fixed: true},
		{Path: "duration", Value: json.RawMessage(`"once"`), Fixed: true},
		{Path: "expand", Value: json.RawMessage(`["a","b"]`), Fixed: true},
	}
	if got := toolPins(g, tool); !reflect.DeepEqual(got, want) {
		t.Fatalf("pins %#v, want %#v", got, want)
	}
	tool.Settings = []string{"duration"}
	if got := toolPins(g, tool); !reflect.DeepEqual(got, []kiff.Pin{want[0], want[2]}) {
		t.Fatalf("with duration held by KIFF: %#v", got)
	}
}

// At the relay a fixed value is held to what KIFF signed, for every account: signed otherwise, sent otherwise, or not signed
// though KIFF took the tool's pins, whether it signed no pins or not that one, is refused, naming the path and never the
// value; one KIFF was never told goes as before; the same number written another way is the same; a tool that fixes
// nothing isn't held here.
func TestTheRelayRefusesAFixedValueKIFFSignedOtherwise(t *testing.T) {
	want := []kiff.Pin{{Path: "coupon.percent_off", Value: json.RawMessage(`50`), Fixed: true}}
	signed := permit.Permit{PinsSigned: true, Pins: map[string]any{"coupon.percent_off": json.Number("50")}}
	cases := []struct {
		name  string
		p     permit.Permit
		body  string
		taken bool
		want  string
	}{
		{"as signed", signed, `{"coupon":{"percent_off":50}}`, true, ""},
		{"the same number written otherwise", signed, `{"coupon":{"percent_off":50.0}}`, true, ""},
		{"signed otherwise", permit.Permit{PinsSigned: true, Pins: map[string]any{"coupon.percent_off": json.Number("40")}},
			`{"coupon":{"percent_off":40}}`, true, "coupon.percent_off: signed with another value"},
		{"sent otherwise", signed, `{"coupon":{"percent_off":45}}`, true, "coupon.percent_off: the body sent doesn't carry the signed value"},
		{"sent without it", signed, `{"coupon":{}}`, true, "coupon.percent_off: the body sent doesn't carry the signed value"},
		{"not signed, among pins signed", permit.Permit{PinsSigned: true, Pins: map[string]any{}}, `{"coupon":{"percent_off":45}}`, true,
			"coupon.percent_off: not signed by KIFF"},
		{"no pins signed", permit.Permit{}, `{"coupon":{"percent_off":50}}`, true, "coupon.percent_off: not signed by KIFF"},
		{"not signed, and KIFF never told", permit.Permit{}, `{"coupon":{"percent_off":50}}`, false, ""},
		{"not signed among others, and KIFF never told", permit.Permit{PinsSigned: true, Pins: map[string]any{}}, `{"coupon":{"percent_off":50}}`, false, ""},
		{"signed otherwise, KIFF's own record unread", permit.Permit{PinsSigned: true, Pins: map[string]any{"coupon.percent_off": json.Number("40")}},
			`{"coupon":{"percent_off":40}}`, false, "coupon.percent_off: signed with another value"},
	}
	for _, c := range cases {
		got := fixedPinRefusal(want, c.p, json.RawMessage(c.body), func() bool { return c.taken })
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		for _, v := range []string{"50", "40", "45"} {
			if strings.Contains(got, v) {
				t.Errorf("%s: a value in %q", c.name, got)
			}
		}
	}
	// A pin the connection doesn't fix (one a call sets) isn't this check's, signed or not.
	set := []kiff.Pin{{Path: "coupon.percent_off", Value: json.RawMessage(`50`)}}
	never := func() bool { t.Error("asked whether KIFF took pins where no fixed value is unsigned"); return true }
	if got := fixedPinRefusal(set, permit.Permit{}, json.RawMessage(`{"coupon":{"percent_off":45}}`), never); got != "" {
		t.Errorf("a pin not fixed: %q", got)
	}
	if got := fixedPinRefusal(nil, permit.Permit{}, json.RawMessage(`{}`), never); got != "" {
		t.Errorf("no pins: %q", got)
	}
}

// A request that fixes more than KIFF can sign is refused as it's asked, saying why, and never granted with a figure that
// nobody is shown: more values than KIFF keeps, or more bytes together, or a number JSON can't carry exactly.
func TestARequestFixingMoreThanKIFFCanSignIsRefused(t *testing.T) {
	fixed := func(n int) map[string]json.RawMessage {
		m := map[string]json.RawMessage{}
		for i := range n {
			m[fmt.Sprintf("f%02d", i)] = json.RawMessage(`"v"`)
		}
		return m
	}
	if r := checkNarrowing(ToolRequest{Tool: "x", Fixed: fixed(30)}); r != nil {
		t.Fatalf("30 fixed values: %+v", r)
	}
	big := json.RawMessage(`"` + strings.Repeat("a", 3900) + `"`)
	for name, c := range map[string]struct {
		fixed map[string]json.RawMessage
		says  string
	}{
		"31 values, with planque's own two": {fixed(31), "at most 32"},
		"4 KB together":                     {map[string]json.RawMessage{"body.text": big}, "more than 4096 bytes"},
		"an inexact number": {map[string]json.RawMessage{"amount": json.RawMessage(`0.1000000000000000055511151231257827`)},
			"can't carry exactly"},
	} {
		r := checkNarrowing(ToolRequest{Tool: "x", Fixed: c.fixed})
		if r == nil || r.Code != refPinShape || !strings.Contains(r.Msg, c.says) {
			t.Errorf("%s: %+v, want %s saying %q", name, r, refPinShape, c.says)
		}
	}
	if r := checkNarrowing(ToolRequest{Tool: "x", Fixed: map[string]json.RawMessage{"note": json.RawMessage(`null`)}}); r != nil {
		t.Fatalf("a null fixed: %+v", r)
	}
}

// Through the relay, for an account that doesn't enforce pins: a value the grant fixes goes out only as KIFF signed it. Signed
// otherwise, the call is refused with pin_mismatch and nothing reaches the vendor; signed as fixed, it goes.
func TestTheRelaySendsAFixedValueOnlyAsKIFFSignedIt(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []map[string]any{{"tool": "create_refund", "title": "Refund a charge", "name": "create_refund", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2},
			{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true,
				"fixed_arguments": map[string]any{"status": "succeeded"}, "arguments": map[string]any{"customer": map[string]any{"path": "customer", "type": "string"}}}}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	id, digest := out["id"].(string), out["digest"].(string)
	if st, out := e.approveAndSignIn(id, digest); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("confirm: %d %v", st, out)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	args := func(op string) map[string]any { return map[string]any{"customer": "cus_1", IdempotencyArg: op} }
	mint := func(op, status string) string {
		return e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "list_charges", Sub: "agt_taf", Op: op,
			Args: mustJSON(args(op)), Pins: map[string]any{"status": status}})
	}
	sent := e.vendor.CallCount()
	refused := e.relayCall(g, "list_charges", args("op_other"), mint("op_other", "refunded"))
	if !strings.Contains(refused, `"code":"`+CodePinMismatch+`"`) || !strings.Contains(refused, "status: signed with another value") || e.vendor.CallCount() != sent {
		t.Fatalf("signed otherwise: %s, vendor calls %d", refused, e.vendor.CallCount()-sent)
	}
	if strings.Contains(refused, "refunded") || strings.Contains(refused, "succeeded") {
		t.Fatalf("a value in the refusal: %s", refused)
	}
	if out := e.relayCall(g, "list_charges", args("op_same"), mint("op_same", "succeeded")); strings.Contains(out, CodePinMismatch) || !strings.Contains(out, "ch_customer_1") {
		t.Fatalf("signed as fixed: %s", out)
	}
}

// Through the relay: a fixed object that planque writes its own marker into, a profile's metadata.kiff_op inside metadata
// fixed at {"source":"desk"}, goes out as KIFF signed it, the marker beside the fixed value; it isn't refused for the marker.
func TestAFixedObjectPlanqueWritesItsMarkerIntoGoesAsSigned(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []map[string]any{{"tool": "create_refund", "title": "Refund a charge", "name": "create_refund", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2},
			{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true,
				"fixed_arguments": map[string]any{"metadata": map[string]any{"source": "desk"}}, "arguments": map[string]any{"customer": map[string]any{"path": "customer", "type": "string"}}}}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	id, digest := out["id"].(string), out["digest"].(string)
	if st, out := e.approveAndSignIn(id, digest); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("confirm: %d %v", st, out)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	// The operation's marker, inside the fixed object, as a reviewed profile's is.
	p := refundProfile()
	p.Operations[0].Tool = "list_charges"
	p.Operations[0].Amount, p.Operations[0].RequiredArguments, p.Operations[0].Resource = nil, nil, nil
	p.Operations[0].Effect = profile.EffectWrites
	if _, err := profile.Parse(func() []byte { b, _ := json.Marshal(p); return b }()); err != nil {
		t.Fatalf("the profile: %v", err)
	}
	raw, _ := json.Marshal(p)
	g.Request.Profile = raw
	if g.Connected != nil {
		g.ConnectedProfile = raw
	}
	sum, err := profile.Digest(raw)
	if err != nil {
		t.Fatal(err)
	}
	// As KIFF applied it.
	g.ProfileRevision = &kiff.ProfileRevision{ProfileSHA256: sum}
	if err := e.s.saveGrant(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	pins := toolPins(g, g.Tools[slices.IndexFunc(g.Tools, func(t GrantedTool) bool { return t.Name == "list_charges" })])
	if len(pins) != 2 {
		t.Fatalf("the pins: %#v", pins)
	}
	args := func(op string) map[string]any { return map[string]any{"customer": "cus_1", IdempotencyArg: op} }
	mint := func(op string) string {
		return e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "list_charges", Sub: "agt_taf", Op: op,
			Args: mustJSON(args(op)), Pins: map[string]any{"metadata": map[string]any{"source": "desk"}, "metadata.kiff_op": op}})
	}
	if out := e.relayCall(g, "list_charges", args("op_marked"), mint("op_marked")); strings.Contains(out, CodePinMismatch) || !strings.Contains(out, "ch_customer_1") {
		t.Fatalf("the marker inside the fixed object: %s", out)
	}
	// With no pins signed: refused once KIFF took the tool's pins at this stamp before the permit was signed, since it signs
	// them into every permit then; sent as before while KIFF wasn't told them, at an older stamp, though this very call then
	// tells KIFF, after its permit was signed, so a call never stops for what planque hadn't told.
	bare := func(op string) string {
		return e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "list_charges", Sub: "agt_taf", Op: op, Args: mustJSON(args(op))})
	}
	reg := store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}
	if err := putDoc(t.Context(), e.s.KV, reg, registrationRecord{Version: kiffRegistration, At: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), Kept: true,
		Pinned: map[string]bool{"list_charges": true}}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if out := e.relayCall(g, "list_charges", args("op_taken"), bare("op_taken")); !strings.Contains(out, CodePinMismatch) || !strings.Contains(out, "metadata: not signed by KIFF") {
		t.Fatalf("unsigned, KIFF having taken the pins: %s", out)
	}
	if err := putDoc(t.Context(), e.s.KV, reg, registrationRecord{Version: "app-pins-fixed-args-8", Kept: true, Pinned: map[string]bool{"list_charges": true}}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if out := e.relayCall(g, "list_charges", args("op_untold"), bare("op_untold")); strings.Contains(out, CodePinMismatch) || !strings.Contains(out, "ch_customer_1") {
		t.Fatalf("unsigned, KIFF not told at this stamp: %s", out)
	}
}

// A fixed object is compared with planque's own pins inside it written in as the body carries them: the marker beside the
// fixed value holds, and anything else added to the object is still refused.
func TestAFixedObjectHoldsWithPlanquesOwnPinsInsideItAndNothingElse(t *testing.T) {
	want := []kiff.Pin{{Path: "parameters.metadata", Value: json.RawMessage(`{"source":"desk"}`), Fixed: true},
		{Path: "parameters.metadata.kiff_op", Marker: true}}
	signed := permit.Permit{Op: "op_1", PinsSigned: true, Pins: map[string]any{"parameters.metadata": json.RawMessage(`{"source":"desk"}`), "parameters.metadata.kiff_op": "op_1"}}
	taken := func() bool { return true }
	if got := fixedPinRefusal(want, signed, json.RawMessage(`{"parameters":{"metadata":{"source":"desk","kiff_op":"op_1"}}}`), taken); got != "" {
		t.Fatalf("the marker beside it: %q", got)
	}
	if got := fixedPinRefusal(want, signed, json.RawMessage(`{"parameters":{"metadata":{"source":"desk","kiff_op":"op_1","coupon":"FREE"}}}`), taken); !strings.Contains(got, "parameters.metadata: the body sent doesn't carry the signed value") {
		t.Fatalf("something else added: %q", got)
	}
	if d := pinDiffs(want, signed, json.RawMessage(`{"parameters":{"metadata":{"source":"desk","kiff_op":"op_1"}}}`)); len(d) != 0 {
		t.Fatalf("logged: %v", d)
	}
}

// Two fixed values where one is inside the other are refused as they're asked, naming both; a value KIFF holds as a fixed
// argument by another name isn't told again as a pin.
func TestOverlappingFixedValuesAreRefusedAsTheyreAsked(t *testing.T) {
	r := checkNarrowing(ToolRequest{Tool: "x", Fixed: map[string]json.RawMessage{"meta": json.RawMessage(`{"a":1}`), "meta.b": json.RawMessage(`2`)}})
	if r == nil || r.Code != refPinShape || !strings.Contains(r.Msg, `"meta" and "meta.b" overlap`) {
		t.Fatalf("overlapping: %+v", r)
	}
	if r := checkNarrowing(ToolRequest{Tool: "x", Fixed: map[string]json.RawMessage{"meta.a": json.RawMessage(`1`), "meta.b": json.RawMessage(`2`), "metadata": json.RawMessage(`3`)}}); r != nil {
		t.Fatalf("side by side: %+v", r)
	}
}
