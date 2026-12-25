package planque

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"testing"
)

// What KIFF scopes a Card on (resource_argument) and counts (amount_argument)
// must be one of the operation's own arguments, of its type, when the tool
// isn't narrowed: checked at the request, with planque's words, before
// anything is declared. Not, as in the Eval, declared as is and refused by
// KIFF as a 502 when the key comes.
func TestAKeyToolsResourceAndAmountAreTheOperationsOwn(t *testing.T) {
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
	for name, c := range map[string]struct {
		extra map[string]any
		why   string
	}{
		"not an argument":     {map[string]any{"resource_argument": "order_id"}, "resource_argument order_id must be one of createRefund's string arguments (charge)"},
		"an integer resource": {map[string]any{"resource_argument": "amount"}, "resource_argument amount must be one of createRefund's string arguments (charge)"},
		"a string amount":     {map[string]any{"amount_argument": "charge", "amount_unit": "EUR", "amount_scale": 2}, "amount_argument charge must be one of createRefund's integer arguments (amount)"},
		// A path where a name goes says how to name it (Setup Eval run 11: resource_argument "parameters.id"), so one retry fixes it.
		"a nested resource": {map[string]any{"resource_argument": "charge.id"},
			`resource_argument charge.id is a path, not a name: add an argument at that path, under a name of its own, in arguments ({\"id\": {\"path\": \"charge.id\", \"type\": \"string\"}}), and give that name here (resource_argument: \"id\")`},
		"a nested amount": {map[string]any{"amount_argument": "refund.amount", "amount_unit": "EUR", "arguments": map[string]any{"charge": map[string]any{"path": "charge", "type": "string"}}},
			`amount_argument refund.amount is a path, not a name: add an argument at that path, under a name of its own, in arguments ({\"amount\": {\"path\": \"refund.amount\", \"type\": \"integer\"}}), and give that name here (amount_argument: \"amount\")`},
		// A nested field named as an argument: the words say what to send instead,
		// as Coach reads only them (Setup Eval: three tries on "parameters.id").
		"a nested argument's name": {map[string]any{"fixed_arguments": map[string]any{"charge": "ch_1"}, "arguments": map[string]any{"parameters.id": map[string]any{"path": "charge", "type": "string"}}},
			`argument parameters.id is not a valid name: an argument's name is letters, digits and underscores, starting with a letter; for a nested field, name it (id) and give the field in its path ("id": {"path": "parameters.id"})`},
		"a pin it doesn't take": {map[string]any{"fixed_arguments": map[string]any{"account": "a_1"}, "arguments": map[string]any{"charge": map[string]any{"path": "charge", "type": "string"}}},
			"fixed argument account isn't one of createRefund's arguments (amount, charge)"},
		"a path it doesn't take": {map[string]any{"fixed_arguments": map[string]any{"charge": "ch_1"}, "arguments": map[string]any{"cents": map[string]any{"path": "cents", "type": "integer"}}},
			"argument cents's path cents isn't one of createRefund's arguments (amount, charge)"},
		"an argument of another type": {map[string]any{"fixed_arguments": map[string]any{"charge": "ch_1"}, "arguments": map[string]any{"amount": map[string]any{"path": "amount", "type": "string"}}},
			"argument amount's type is string, but createRefund's amount is integer"},
	} {
		st, out := e.askAPIGrant(v, tool(c.extra), nil)
		if why, _ := out["error"].(string); st != 400 || !strings.Contains(mustJSONString(out), c.why) && !strings.Contains(why, c.why) {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	// The read a unit lookup names takes its argument by name too: a path there says how to name it, on the read.
	dotted := append(tool(map[string]any{"name": "create_refund", "resource_argument": "charge", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2,
		"unit_lookup": map[string]any{"tool": "get_charge", "argument": "path.charge", "path": "currency"}}),
		map[string]any{"tool": "getCharge", "name": "get_charge", "title": "Read a charge", "read_only": true})
	if st, out := e.askAPIGrant(v, dotted, nil); st != 400 || !strings.Contains(mustJSONString(out),
		`createRefund's unit_lookup.argument path.charge is a path, not a name: add an argument at that path to getCharge, under a name of its own, in its arguments ({\"charge\": {\"path\": \"path.charge\", \"type\": \"string\"}}), and give that name here (unit_lookup.argument: \"charge\")`) {
		t.Errorf("a nested lookup argument: %d %v", st, out)
	}
	if c := e.kiff.Connections(tenant); len(c) != 0 {
		t.Fatalf("a refused request reached KIFF: %+v", c)
	}
	// The operation's own: declared, what the write acts on with it, and a
	// read's pin kept on the grant the key then serves.
	tools := append(tool(map[string]any{"name": "create_refund", "resource_argument": "charge", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2,
		"unit_lookup": map[string]any{"tool": "get_charge", "argument": "charge", "path": "currency"}}),
		map[string]any{"tool": "getCharge", "name": "get_charge", "title": "Read a charge", "read_only": true},
		map[string]any{"tool": "listCharges", "name": "list_charges", "title": "List charges", "read_only": true, "fixed_arguments": map[string]any{"account": "acct_1"},
			"arguments": map[string]any{"limit": map[string]any{"path": "limit", "type": "integer"}}})
	st, out := e.askAPIGrant(v, tools, nil)
	if st != 201 || out["declared"] != true {
		t.Fatalf("its own arguments: %d %v", st, out)
	}
	if c, ok := e.kiff.Connection(tenant, "create_refund"); !ok || c.ResourceArg != "charge" || c.AmountArg != "amount" {
		t.Fatalf("declared: %+v", c)
	}
	if !strings.Contains(mustJSONString(out), `"fixed_arguments":{"account":"acct_1"}`) {
		t.Fatalf("the read's pin isn't on the grant: %v", out)
	}
}

// describe answers each operation's arguments, so Coach points a tool's
// resource and amount at ones the request takes, and pins them, before any
// grant: what it answers is what the check above holds a request to.
func TestDescribeGivesEachOperationsArguments(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	e.enrol()
	api := map[string]any{"url": v.URL + "/openapi.json", "auth": map[string]any{"in": "header", "name": "X-API-Key"}}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/api/operations", map[string]any{"api": api, "q": "refund charge"}, nil, "k_setup")
	if st != 200 {
		t.Fatalf("%d %v", st, out)
	}
	var args []any
	for _, o := range out["operations"].([]any) {
		if m := o.(map[string]any); m["name"] == "createRefund" {
			args = m["arguments"].([]any)
		}
	}
	got := mustJSONString(args)
	want := `[{"in":"path","name":"charge","required":true,"type":"string"},{"in":"body","name":"amount","required":true,"type":"integer"}]`
	if got != want {
		t.Fatalf("createRefund's arguments:\n%s\nwant\n%s", got, want)
	}
}

// An Eval run: a refund in EUR on a charge with no unit_lookup, beside a list of charges and no read of one,
// was connected and signed, so KIFF couldn't refuse a refund in another currency. It's refused at the request now,
// before any approval, saying what to add, and nothing reaches KIFF. With the charge's read named, it goes on.
func TestARefundNamesTheReadOfItsChargesCurrency(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	e.enrol()
	refund := map[string]any{"tool": "createRefund", "name": "create_refund", "title": "Refund a charge", "resource_argument": "charge", "amount_argument": "amount", "amount_unit": "EUR"}
	list := map[string]any{"tool": "listCharges", "name": "list_charges", "title": "List charges", "read_only": true}
	st, out := e.askAPIGrant(v, []map[string]any{refund, list}, nil)
	if st != 400 || out["code"] != refLookup || out["field"] != "unit_lookup" || !strings.Contains(out["error"].(string), "names no unit_lookup: add the read that takes the charge") {
		t.Fatalf("run 2's request: %d %v", st, out)
	}
	if _, ok := e.kiff.Connection(tenant, "create_refund"); ok {
		t.Fatal("a refused request reached KIFF")
	}
}

// The same guard on the other door: a money tool added to a connection the
// taf already has (planque#331) is refused as a new request is, and
// nothing reaches KIFF; the connection stays as it was, nothing pending.
func TestAMoneyToolAddedWithoutItsCurrencyReadIsRefused(t *testing.T) {
	e := newEnv(t)
	e.vendor.ChangeTools = func(tools []map[string]any) []map[string]any {
		for _, t := range tools {
			if t["name"] == "create_refund" {
				capture := maps.Clone(t)
				capture["name"] = "capture_charge"
				return append(tools, capture)
			}
		}
		return tools
	}
	id := e.connectedRefunds()
	acct := "/v1/accounts/" + tenant + "/grants/" + id
	capture := map[string]any{"tool": "capture_charge", "name": "capture_charge", "title": "Capture a charge", "resource_argument": "charge", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2}
	st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{capture}}, nil, "k_setup")
	if st != 400 || out["code"] != refLookup || out["field"] != "unit_lookup" || !strings.Contains(out["error"].(string), "names no unit_lookup: add the read that takes the charge") {
		t.Fatalf("the addition: %d %v", st, out)
	}
	if _, ok := e.kiff.Connection(tenant, "capture_charge"); ok {
		t.Fatal("a refused addition reached KIFF")
	}
	if g, _ := e.s.loadGrant(context.Background(), tenant, id); g.Status != StatusConnected || len(g.Pending) != 0 {
		t.Fatalf("the connection changed: %s, pending %v", g.Status, g.Pending)
	}
}

// Setup Eval run 17: a refund with an amount_scale and no amount_unit passed
// the request, and KIFF refused it only at the owner's approval (a 502 there).
// It's refused at the request now, in KIFF's own words (contract.CheckUnit),
// before anyone is asked, and never with a unit filled in. A full, valid set
// still goes on.
func TestAnAmountsUnitIsCheckedAsKIFFChecksItAtTheRequest(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	// One charge's read, which says its currency, for the valid set's unit_lookup.
	v.desc = strings.Replace(restDesc, `"/charges/{charge}/refunds":`, `"/charges/{charge}": {"get": {"operationId": "getCharge", "summary": "Read a charge", "parameters": [{"name": "charge", "in": "path", "required": true, "schema": {"type": "string"}}]}},
  "/charges/{charge}/refunds":`, 1)
	e.enrol()
	two, seven := 2, 7
	read := map[string]any{"tool": "getCharge", "name": "get_charge", "title": "Read a charge", "read_only": true}
	refund := func(extra map[string]any) map[string]any {
		r := map[string]any{"tool": "createRefund", "name": "create_refund", "title": "Refund a charge", "resource_argument": "charge"}
		for k, x := range extra {
			r[k] = x
		}
		return r
	}
	for name, c := range map[string]struct {
		extra map[string]any
		why   string
	}{
		"a scale with no unit":      {map[string]any{"amount_argument": "amount", "amount_scale": two}, "amount_scale needs an amount_unit"},
		"a unit with no amount":     {map[string]any{"amount_unit": "EUR"}, "amount_unit and amount_scale need an amount_argument"},
		"a scale with no amount":    {map[string]any{"amount_scale": two}, "amount_unit and amount_scale need an amount_argument"},
		"a unit that isn't letters": {map[string]any{"amount_argument": "amount", "amount_unit": "EUR1"}, "amount_unit must be letters only"},
		"a scale past six":          {map[string]any{"amount_argument": "amount", "amount_unit": "EUR", "amount_scale": seven}, "amount_scale 0 to 6 decimal places"},
	} {
		st, out := e.askAPIGrant(v, []map[string]any{refund(c.extra), read}, nil)
		if st != 400 || out["code"] != refAmountUnit || !strings.Contains(fmt.Sprint(out["error"]), c.why) || !strings.Contains(fmt.Sprint(out["error"]), "createRefund") {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	if _, ok := e.kiff.Connection(tenant, "create_refund"); ok {
		t.Fatal("a refused request reached KIFF")
	}
	full := refund(map[string]any{"amount_argument": "amount", "amount_unit": "EUR", "amount_scale": two,
		"unit_lookup": map[string]any{"tool": "get_charge", "argument": "charge", "path": "currency"}})
	if st, out := e.askAPIGrant(v, []map[string]any{full, read}, nil); st != 201 {
		t.Fatalf("a full, valid set: %d %v", st, out)
	}
}

// The same check on the other door: a money tool added to a connection with
// a scale and no unit is refused there too, in KIFF's words, and nothing
// reaches KIFF; the connection stays as it was.
func TestAnAmountsUnitIsCheckedOnAnAdditionToo(t *testing.T) {
	e := newEnv(t)
	id := e.connectedRefunds()
	capture := map[string]any{"tool": "capture_charge", "name": "capture_charge", "title": "Capture a charge", "resource_argument": "charge", "amount_argument": "amount", "amount_scale": 2}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{capture}}, nil, "k_setup")
	if st != 400 || out["code"] != refAmountUnit || !strings.Contains(fmt.Sprint(out["error"]), "amount_scale needs an amount_unit") {
		t.Fatalf("the addition: %d %v", st, out)
	}
	if _, ok := e.kiff.Connection(tenant, "capture_charge"); ok {
		t.Fatal("a refused addition reached KIFF")
	}
	if g, _ := e.s.loadGrant(context.Background(), tenant, id); g.Status != StatusConnected || len(g.Pending) != 0 {
		t.Fatalf("the connection changed: %s, pending %v", g.Status, g.Pending)
	}
}
