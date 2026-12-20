package planque

import (
	"fmt"
	"strings"
	"testing"
)

// Coach reads the fields of the operations it will pin, by their ids, from the
// vendor's public description: no key, no call to the vendor's API, no grant
// and no Card (b-tc-protect-the-job (1)(b): a connection's housekeeping reads,
// such as Stripe's stripe_api_details, are never asked of the owner). Each
// named operation comes back in the order named, with its arguments' inner
// fields; a name it doesn't list comes back under missing.
func TestNamedOperationsAnswerTheirFieldsWithNoVendorCall(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	e.enrol()
	var paths []string
	for i := range 300 {
		paths = append(paths, fmt.Sprintf(`"/things/%d": {"get": {"operationId": "GetThing%d", "summary": "Read thing %d"}}`, i, i, i))
	}
	paths = append(paths,
		`"/v1/charges/{charge}": {"get": {"operationId": "GetChargesCharge", "summary": "Retrieve a charge", "parameters": [{"name": "charge", "in": "path", "required": true, "schema": {"type": "string"}}]}}`,
		`"/v1/refunds": {"post": {"operationId": "PostRefunds", "summary": "Create a refund", "requestBody": {"required": true, "content": {"application/x-www-form-urlencoded": {"schema": {"type": "object", "required": ["charge"], "properties": {`+
			`"charge": {"type": "string"}, "amount": {"type": "integer"},`+
			`"metadata": {"type": "object", "properties": {"kiff_op": {"type": "string"}, "note": {"type": "object", "required": ["text"], "properties": {"text": {"type": "string"}, "deeper": {"type": "object", "properties": {"deepest": {"type": "object", "properties": {"x": {"type": "string"}}}}}}}}},`+
			`"tags": {"type": "array", "items": {"type": "object", "properties": {"key": {"type": "string"}}}}}}}}}}}`)
	desc := `{"openapi": "3.0.3", "info": {"title": "Payments"}, "servers": [{"url": "https://api.example.test"}], "security": [{"k": []}], "components": {"securitySchemes": {"k": {"type": "apiKey", "in": "header", "name": "Authorization"}}}, "paths": {` + strings.Join(paths, ",") + `}}`
	v.mu.Lock()
	v.desc = desc
	v.mu.Unlock()
	path := "/v1/accounts/" + tenant + "/api/operations"
	api := map[string]any{"url": v.URL + "/openapi.json", "auth": map[string]any{"in": "header", "name": "Authorization"}}

	st, out := e.do("POST", path, map[string]any{"api": api, "operations": []string{"PostRefunds", "Nope", "GetChargesCharge"}}, nil, "k_setup")
	if st != 200 {
		t.Fatalf("%d %v", st, out)
	}
	if note, _ := out["note"].(string); !strings.Contains(note, "app's own describing tool can name a field otherwise") {
		t.Fatalf("an answer by ids doesn't say its names are the REST description's: %v", out["note"])
	}
	ops := out["operations"].([]any)
	if len(ops) != 2 || ops[0].(map[string]any)["name"] != "PostRefunds" || ops[1].(map[string]any)["name"] != "GetChargesCharge" {
		t.Fatalf("named operations, in the order named: %v", ops)
	}
	if m := out["missing"].([]any); len(m) != 1 || m[0] != "Nope" {
		t.Fatalf("missing: %v", out["missing"])
	}
	// The charge read's path field, as a call fills it.
	if got := mustJSONString(ops[1].(map[string]any)["arguments"]); got != `[{"in":"path","name":"charge","required":true,"type":"string"}]` {
		t.Fatalf("the charge read's arguments: %s", got)
	}
	// The refund's body fields, with an object's inner fields, an array's items' fields, and their required, to three levels.
	refund := map[string]map[string]any{}
	for _, a := range ops[0].(map[string]any)["arguments"].([]any) {
		refund[a.(map[string]any)["name"].(string)] = a.(map[string]any)
	}
	if refund["charge"]["required"] != true || refund["charge"]["in"] != "body" || refund["amount"]["type"] != "integer" {
		t.Fatalf("the refund's arguments: %v", refund)
	}
	if got := mustJSONString(refund["metadata"]["fields"]); got != `[{"name":"kiff_op","type":"string"},{"fields":[{"fields":[{"name":"deepest","type":"object"}],"name":"deeper","type":"object"},{"name":"text","required":true,"type":"string"}],"name":"note","type":"object"}]` {
		t.Fatalf("metadata's inner fields: %s", got)
	}
	if got := mustJSONString(refund["tags"]["fields"]); got != `[{"name":"key","type":"string"}]` {
		t.Fatalf("an array's items' fields: %s", got)
	}
	// Nothing was called at the vendor, and no grant was made.
	if calls := v.seen(); len(calls) != 0 {
		t.Fatalf("the vendor's API was called: %+v", calls)
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/agents/agt_taf/grants", nil, nil, "k_setup"); st == 200 && strings.Contains(mustJSONString(out), "grt_") {
		t.Fatalf("a grant was made: %v", out)
	}
	// Listing by words keeps its top-level arguments only: the inner fields are for the few named.
	st, out = e.do("POST", path, map[string]any{"api": api, "q": "create a refund"}, nil, "k_setup")
	if st != 200 || strings.Contains(mustJSONString(out), `"fields"`) {
		t.Fatalf("by words: %d %v", st, out)
	}
	// Refused: names and words at once, too many names, a name that isn't one, none.
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf("GetThing%d", i)
	}
	for name, body := range map[string]map[string]any{
		"names and words": {"api": api, "operations": []string{"PostRefunds"}, "q": "refund"},
		"21 names":        {"api": api, "operations": many},
		"not a name":      {"api": api, "operations": []string{"Post Refunds"}},
		"twice":           {"api": api, "operations": []string{"PostRefunds", "PostRefunds"}},
		"empty":           {"api": api, "operations": []string{}},
	} {
		if st, out := e.do("POST", path, body, nil, "k_setup"); st != 400 {
			t.Fatalf("%s: %d %v", name, st, out)
		}
	}
	if st, _ := e.do("POST", path, map[string]any{"api": api, "operations": []string{"PostRefunds"}}, nil, ""); st != 401 {
		t.Fatalf("no key: %d", st)
	}
}
