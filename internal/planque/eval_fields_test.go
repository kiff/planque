package planque

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
)

// The setup benchmark's task 06 (run 50644860398): Coach narrowed the fake's charge read to GetChargesCharge with its
// charge at parameters.charge, Stripe's own name, where the fake describes the operation's one field as id. Its first
// call, KIFF's own currency read for a refund, came back "Missing required path parameters: id", so every refund was
// refused. Four times since October the same guess, so it's refused at review now, naming the field to use; the right
// mapping is served as before.
func TestANarrowedReadNamesItsOperationsOwnField(t *testing.T) {
	v := evalAppsAt(t, "https://fakevendor.example")
	s := &Server{ManagedTestTenants: map[string]bool{"ten_test": true}}
	read := func(path string) ToolRequest {
		return ToolRequest{Tool: stripeRead, Name: "read_charge",
			Fixed:     map[string]json.RawMessage{stripeOperation: json.RawMessage(`"` + stripeGetCharge + `"`)},
			Arguments: map[string]Argument{"charge": {Path: path, Type: "string", Required: true}}}
	}
	why := s.moneyFloor("ten_test", v.MCPURL(), read("parameters.charge"), nil, true)
	if !strings.Contains(why, "GetChargesCharge takes no field charge") || !strings.Contains(why, "parameters.id") {
		t.Fatalf("06's read: %q", why)
	}
	if why := s.moneyFloor("ten_test", v.MCPURL(), read("parameters.id"), nil, true); why != "" {
		t.Fatalf("the read named by its own field: %q", why)
	}
}

// The review holds a narrowed read to the fields the fake itself describes for its operation, so the two can't drift.
func TestTheChargeReadsFieldsAreTheFakesOwn(t *testing.T) {
	want := fakes.OperationFields(stripeGetCharge)
	for key, app := range evalAppKeys {
		row, ok := app[stripeRead]
		if !ok {
			continue
		}
		if got := strings.Split(row.fields, ","); !slices.Equal(got, want) {
			t.Errorf("%.8s: the charge read's fields %v, the fake describes %v", key, got, want)
		}
	}
}

// Through planque's own tools route, as Coach asks it (the setup benchmark's task 06): the charge read mapped to
// parameters.charge is refused before the owner sees anything, coded argument_unknown and naming parameters.id; mapped
// to parameters.id, the same request is taken.
func TestTheChargeReadsWrongFieldIsRefusedAtTheRequest(t *testing.T) {
	e := livePayments(t)
	id := e.listedGrant()
	acct := "/v1/accounts/" + tenant + "/grants/" + id
	read := func(path string) map[string]any {
		return map[string]any{"tool": stripeRead, "name": "read_charge", "title": "Read one charge", "read_only": true,
			"fixed_arguments": map[string]any{stripeOperation: stripeGetCharge},
			"arguments":       map[string]any{"charge": map[string]any{"path": path, "type": "string", "required": true}}}
	}
	st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{read("parameters.charge")}}, nil, "k_setup")
	msg, _ := out["error"].(string)
	if st < 400 || !strings.Contains(msg, "GetChargesCharge takes no field charge") || !strings.Contains(msg, "parameters.id") || !strings.Contains(fmt.Sprint(out), refArgumentUnknown) {
		t.Fatalf("06's read: %d %v", st, out)
	}
	if st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{read("parameters.id")}}, nil, "k_setup"); st >= 400 {
		t.Fatalf("the read by its own field: %d %v", st, out)
	}
}
