package planque

import (
	"github.com/kiff/planque/internal/profile"
	"strings"
	"testing"
)

// A money tool whose currency is read from its resource (unit_lookup) names
// that currency's ISO 4217 code at the currency's scale, or the request is
// refused before anything reaches KIFF, in words that say what to send:
// KIFF reads the charge's currency and refuses every call in another unit,
// so "cent" or "euro" signs a Card that can never move anything (Setup Eval
// run 23: three refunds refused, amount_unit_mismatch). The code is taken in
// any case; the scale is the currency's own.
func TestAMoneyToolsUnitIsTheCurrencysCodeAtItsScale(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	// listCharges takes the account to list in, as a vendor's reads do: what a taf's read pins.
	v.desc = strings.Replace(restDesc, `"parameters": [{"name": "limit"`, `"parameters": [{"name": "account", "in": "query", "schema": {"type": "string"}}, {"name": "limit"`, 1)
	// And one charge's read, which says its currency: a refund names it (unit_lookup), or it's refused.
	v.desc = strings.Replace(v.desc, `"/charges/{charge}/refunds":`, `"/charges/{charge}": {"get": {"operationId": "getCharge", "summary": "Read a charge", "parameters": [{"name": "charge", "in": "path", "required": true, "schema": {"type": "string"}}]}},
  "/charges/{charge}/refunds":`, 1)
	e.enrol()
	tool := func(extra map[string]any) []map[string]any {
		t := map[string]any{"tool": "createRefund", "title": "Refund a charge"}
		for k, x := range extra {
			t[k] = x
		}
		return []map[string]any{t}
	}
	refund := func(unit any, scale any) []map[string]any {
		extra := map[string]any{"name": "create_refund", "resource_argument": "charge", "amount_argument": "amount", "amount_unit": unit,
			"unit_lookup": map[string]any{"tool": "get_charge", "argument": "charge", "path": "currency"}}
		if scale != nil {
			extra["amount_scale"] = scale
		}
		return append(tool(extra), map[string]any{"tool": "getCharge", "name": "get_charge", "title": "Read a charge", "read_only": true})
	}
	for _, c := range []struct {
		unit  string
		scale any
		says  string
	}{
		{"cent", 2, `its amount_unit is that currency's ISO 4217 code (EUR, USD, JPY), never \"cent\"`},
		{"cents", 2, `never \"cents\"`},
		{"euro", 2, `never \"euro\"`},
		{"EURO", 2, `never \"EURO\"`},
		{"EUR", 0, "amount_scale for EUR is 2"},
		{"EUR", nil, "amount_scale for EUR is 2"},
		{"JPY", 2, "amount_scale for JPY is 0, its minor unit: 800 at scale 0 is 800 JPY"},
	} {
		st, out := e.askAPIGrant(v, refund(c.unit, c.scale), nil)
		if st != 400 || out["code"] != "amount_unit" || !strings.Contains(mustJSONString(out), c.says) {
			t.Errorf("%s at scale %v: %d %v", c.unit, c.scale, st, out)
		}
	}
	if c := e.kiff.Connections(tenant); len(c) != 0 {
		t.Fatalf("a refused request reached KIFF: %+v", c)
	}
	for _, c := range []struct {
		unit  string
		scale int
	}{{"EUR", 2}, {"eur", 2}, {"JPY", 0}} {
		if st, out := e.askAPIGrant(v, refund(c.unit, c.scale), nil); st != 201 {
			t.Errorf("%s at scale %d refused: %d %v", c.unit, c.scale, st, out)
		}
	}
}

// A profile that names a tool twice, or leaves one out, says which.
func TestAProfilesToolMismatchNamesTheTool(t *testing.T) {
	tools := []ToolRequest{{Tool: "create_refund"}, {Tool: "get_charge"}}
	for _, c := range []struct {
		ops  []string
		want string
	}{
		{[]string{"create_refund"}, "it has no operation for get_charge"},
		{[]string{"create_refund", "create_refund", "get_charge"}, "it names create_refund 2 times"},
	} {
		var ops []profile.Operation
		for _, o := range c.ops {
			ops = append(ops, profile.Operation{Tool: o})
		}
		if got := profileToolsMismatch(ops, tools); !strings.Contains(got, c.want) {
			t.Errorf("%v: %q, want %q", c.ops, got, c.want)
		}
	}
}

// A money tool whose unit is fixed (no unit_lookup) is held to the same rule
// when its unit is a currency: its ISO 4217 code at the currency's own scale
// (JPY at 2 counts 800 yen as 8, so the owner's limits
// hold 100 times what they read; EUR with no scale counts 800 cents as 800
// euros). The refusal's example is the currency's own. A unit that isn't a
// currency's code is refused with a resource or without one: KIFF counts a
// fixed unit raw at its scale, so "yen" at 2 is JPY at 2's 100 times.
func TestAFixedUnitMoneyToolIsTheCurrencysCodeAtItsScale(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	// A new payment to somebody, with no money there to read a currency from.
	v.desc = strings.NewReplacer(`"/charges/{charge}/refunds"`, `"/tips"`, `{"name": "charge", "in": "path"`, `{"name": "to", "in": "query"`).Replace(restDesc)
	e.enrol()
	payout := func(unit any, scale any) []map[string]any {
		t := map[string]any{"tool": "createRefund", "title": "Refund a charge", "name": "create_refund", "amount_argument": "amount", "amount_unit": unit}
		if scale != nil {
			t["amount_scale"] = scale
		}
		return []map[string]any{t}
	}
	for _, c := range []struct {
		unit  string
		scale any
		says  string
	}{
		{"JPY", 2, "createRefund's amount_scale for JPY is 0, its minor unit: 800 at scale 0 is 800 JPY"},
		{"EUR", 0, "amount_scale for EUR is 2, its minor unit: 800 at scale 2 is 8.00 EUR"},
		{"EUR", nil, "amount_scale for EUR is 2"},
		{"usd", 0, "amount_scale for USD is 2"},
		{"yen", 2, `amount_unit is a currency's ISO 4217 code (EUR, USD, JPY), never \"yen\"`},
		{"cent", 2, `never \"cent\"`},
		{"XYZ", 2, `never \"XYZ\"`},
		{"points", 0, `never \"points\"`},
	} {
		st, out := e.askAPIGrant(v, payout(c.unit, c.scale), nil)
		if st != 400 || out["code"] != "amount_unit" || !strings.Contains(mustJSONString(out), c.says) {
			t.Errorf("%s at scale %v: %d %v", c.unit, c.scale, st, out)
		}
	}
	if c := e.kiff.Connections(tenant); len(c) != 0 {
		t.Fatalf("a refused request reached KIFF: %+v", c)
	}
	for _, c := range []struct {
		unit  string
		scale int
	}{{"EUR", 2}, {"JPY", 0}} {
		if st, out := e.askAPIGrant(v, payout(c.unit, c.scale), nil); st != 201 {
			t.Errorf("%s at scale %d refused: %d %v", c.unit, c.scale, st, out)
		}
	}
}
