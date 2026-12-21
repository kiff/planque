package planque

import (
	"encoding/json"
	"testing"
)

// A money tool's resource argument comes from the vendor's own schema when the request named none: its one
// required string argument other than the amount, so KIFF's one-refund-per-payment count rests on data. It goes to
// KIFF only, and nothing is guessed: a tool that moves no money, a named resource, a narrowed tool, and a schema
// with no such argument or more than one each give none.
func TestAMoneyToolsResourceComesFromTheVendorsSchema(t *testing.T) {
	refund := json.RawMessage(`{"type":"object","properties":{"charge":{"type":"string","description":"The id of the charge to refund."},"amount":{"type":"integer"},"mode":{"type":"string"}},"required":["charge"]}`)
	tool := func(r ToolRequest, schema json.RawMessage) GrantedTool {
		return GrantedTool{ToolRequest: r, InputSchema: schema}
	}
	money := ToolRequest{Tool: "create_refund", Name: "create_refund", AmountArg: "amount"}
	cases := map[string]struct {
		tool GrantedTool
		want string
	}{
		"the fake's create_refund":     {tool(money, refund), "charge"},
		"the amount required too":      {tool(money, json.RawMessage(`{"type":"object","properties":{"charge":{"type":"string","description":"The charge's ID"},"amount":{"type":"integer"}},"required":["amount","charge"]}`)), "charge"},
		"named an id":                  {tool(money, json.RawMessage(`{"type":"object","properties":{"payment_id":{"type":"string"}},"required":["payment_id"]}`)), "payment_id"},
		"a format":                     {tool(money, json.RawMessage(`{"type":"object","properties":{"payment":{"type":"string","format":"uuid"}},"required":["payment"]}`)), "payment"},
		"a pattern alone":              {tool(money, json.RawMessage(`{"type":"object","properties":{"payment":{"type":"string","pattern":"^ch_"}},"required":["payment"]}`)), ""},
		"a date-time format":           {tool(money, json.RawMessage(`{"type":"object","properties":{"when":{"type":"string","format":"date-time"}},"required":["when"]}`)), ""},
		"an email format":              {tool(money, json.RawMessage(`{"type":"object","properties":{"email":{"type":"string","format":"email"}},"required":["email"]}`)), ""},
		"a length-limited reason":      {tool(money, json.RawMessage(`{"type":"object","properties":{"reason":{"type":"string","pattern":"^.{1,500}$"}},"required":["reason"]}`)), ""},
		"a currency's pattern":         {tool(money, json.RawMessage(`{"type":"object","properties":{"currency":{"type":"string","pattern":"^[A-Z]{3}$"}},"required":["currency"]}`)), ""},
		"free text, the one required":  {tool(money, json.RawMessage(`{"type":"object","properties":{"reason":{"type":"string","description":"Why the refund is made."}},"required":["reason"]}`)), ""},
		"a string that says nothing":   {tool(money, json.RawMessage(`{"type":"object","properties":{"charge":{"type":"string"}},"required":["charge"]}`)), ""},
		"the id beside free text":      {tool(money, json.RawMessage(`{"type":"object","properties":{"charge":{"type":"string","description":"The id of the charge."},"reason":{"type":"string"}},"required":["charge","reason"]}`)), "charge"},
		"a word that only holds id":    {tool(money, json.RawMessage(`{"type":"object","properties":{"note":{"type":"string","description":"Valid identification notes."}},"required":["note"]}`)), ""},
		"an id mentioned in passing":   {tool(money, json.RawMessage(`{"type":"object","properties":{"reason":{"type":"string","description":"Why the refund is made; quote the order id if there is one."}},"required":["reason"]}`)), ""},
		"ID of, first":                 {tool(money, json.RawMessage(`{"type":"object","properties":{"payment":{"type":"string","description":"ID of the payment to refund."}},"required":["payment"]}`)), "payment"},
		"a unique identifier":          {tool(money, json.RawMessage(`{"type":"object","properties":{"payment":{"type":"string","description":"Unique identifier for the payment."}},"required":["payment"]}`)), "payment"},
		"a resource the request named": {tool(ToolRequest{Tool: "create_refund", Name: "create_refund", AmountArg: "amount", ResourceArg: "payment"}, refund), ""},
		"no money":                     {tool(ToolRequest{Tool: "create_note", Name: "create_note"}, refund), ""},
		"two required ids":             {tool(money, json.RawMessage(`{"type":"object","properties":{"charge":{"type":"string","description":"The charge's id."},"payment_id":{"type":"string"}},"required":["charge","payment_id"]}`)), ""},
		"none required":                {tool(money, json.RawMessage(`{"type":"object","properties":{"charge":{"type":"string"}}}`)), ""},
		"a required integer only":      {tool(money, json.RawMessage(`{"type":"object","properties":{"charge":{"type":"integer"}},"required":["charge"]}`)), ""},
		"the idempotency key":          {tool(money, json.RawMessage(`{"type":"object","properties":{"planque_op":{"type":"string"}},"required":["planque_op"]}`)), ""},
		"a narrowed tool":              {tool(ToolRequest{Tool: "create_refund", Name: "refund", AmountArg: "amount", Fixed: map[string]json.RawMessage{"mode": json.RawMessage(`"test"`)}}, refund), ""},
	}
	for name, c := range cases {
		if got := c.tool.schemaResource(); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	// What KIFF is sent: the schema's resource where the request named none, and the request's own where it did.
	g := &Grant{Audience: "https://vendor.example/mcp"}
	if got := kiffConnection(g, tool(money, refund), "", "").ResourceArg; got != "charge" {
		t.Fatalf("KIFF's connection for a refund that named no resource: %q", got)
	}
	named := tool(ToolRequest{Tool: "create_refund", Name: "create_refund", AmountArg: "amount", ResourceArg: "payment"}, refund)
	if got := kiffConnection(g, named, "", "").ResourceArg; got != "payment" {
		t.Fatalf("KIFF's connection for a named resource: %q", got)
	}
}

// asked-grants marks the grants asked in the conversation the listing names (?session=): another conversation's
// sign-in is another job's, which Coach names to the person and never takes on its own. With no session, none is
// this conversation's, and a session that isn't one is refused.
func TestAskedGrantsMarkThisConversations(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ask := func(agent, session string) string {
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": agent, "session": session,
			"tools": []map[string]any{{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true}}}, nil, "k_setup")
		if st != 201 {
			t.Fatalf("request %s/%s: %d %v", agent, session, st, out)
		}
		return out["id"].(string)
	}
	here, other, none := ask("agt_06", "ses_task06"), ask("agt_08", "ses_task08"), ask("agt_none", "")
	marks := func(query string) map[string]any {
		st, out := e.do("GET", "/v1/accounts/"+tenant+"/asked-grants"+query, nil, nil, "k_setup")
		if st != 200 {
			t.Fatalf("asked-grants%s: %d %v", query, st, out)
		}
		m := map[string]any{}
		for _, x := range out["grants"].([]any) {
			g := x.(map[string]any)
			m[g["id"].(string)] = g["asked_here"]
		}
		return m
	}
	got := marks("?session=ses_task06")
	if got[here] != true || got[other] != false || got[none] != false {
		t.Fatalf("06's conversation: %v (here %s, other %s, none %s)", got, here, other, none)
	}
	got = marks("")
	if got[here] != false || got[other] != false || got[none] != false {
		t.Fatalf("no session: %v", got)
	}
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/asked-grants?session=not+a+session", nil, nil, "k_setup"); st != 400 {
		t.Fatalf("a session that isn't one: %d", st)
	}
}
