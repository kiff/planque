package planque

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// waysToSay are the ways an app's own server can put one body in an answer.
func waysToSay(body string) map[string]any {
	var whole any
	_ = json.Unmarshal([]byte(body), &whole)
	once := strconv.Quote(body)
	twice := strconv.Quote(once)
	return map[string]any{
		"as text":                         toolResult(body, false),
		"in structured parts":             map[string]any{"content": []any{}, "structuredContent": whole},
		"cut short":                       toolResult(body[:len(body)-2]+"\n(cut at 256 KB)", false),
		"told in a sentence":              toolResult("Here it is: "+body+" That's all.", false),
		"held in a text, cut short":       toolResult(`{"result":`+once[:len(once)-3], false),
		"held twice in a text, cut short": toolResult(`{"result":`+twice[:len(twice)-7], false),
	}
}

// Invariant: a call's answer is cut the same whichever way its app was joined: by the row of the named tool it's the same call as
// Category: exfiltration
// Attack: the app is joined on the vendor's own page or by a key, so the call has a broad tool's name or its operation's, no
// row knows it, and the receipt a named tool leaves out opens for whoever reads the answer
// Refused: the operation is what's looked up, the one pinned or the one called; and one whose link stays with its named tool,
// or another app's of the same name, is cut as before, and never less
func TestAnOperationIsCutAsTheNamedToolItsTheSameCallAs(t *testing.T) {
	s := &Server{}
	own := &Grant{Request: Request{Server: stripeServer}}
	pinned := func(op string) ToolRequest {
		return ToolRequest{Tool: stripeRead, Name: "look", Fixed: map[string]json.RawMessage{stripeOperation: json.RawMessage(strconv.Quote(op))}}
	}
	for _, c := range []struct {
		name string
		g    *Grant
		tool ToolRequest
		args string
	}{
		{"on Stripe's own page, narrowed to the list", own, pinned("GetCharges"), `{}`},
		{"on Stripe's own page, narrowed to the search", own, pinned("GetChargesSearch"), `{}`},
		{"on Stripe's own page, its name written another way", own, pinned("get_charges"), `{}`},
		{"on Stripe's own page, not narrowed", own, ToolRequest{Tool: stripeRead, Name: stripeRead}, `{"stripe_api_operation_id":"GetCharges"}`},
		{"by a key", &Grant{Request: Request{Kind: KindAPIKey, API: &APIRequest{Base: "https://api.stripe.com"}, CatalogEntry: StripeEntry}}, ToolRequest{Tool: "GetCharges", Name: "list_payments"}, `{}`},
	} {
		for _, look := range []bool{true, false} {
			for how, res := range waysToSay(paidByCard) {
				out, _ := json.Marshal(s.wayOutOf(c.g, GrantedTool{ToolRequest: c.tool}, asked{look: look, args: json.RawMessage(c.args)}).leaves(res))
				left(t, c.name+", "+how, string(out), paidKeeps, []string{"ch_1/rcpt"})
			}
		}
	}
	// A page to pay at is handed over by its named tool, which asks. Here its link went by its shape, and still does.
	const checkout = `{"id":"cs_1","amount_total":25000,"url":"https://checkout.stripe.com/c/pay/cs_live_a1B2c3D4e5F6g7H8i9"}`
	out, _ := json.Marshal(s.wayOutOf(own, GrantedTool{ToolRequest: pinned("GetCheckoutSessionsSession")}, asked{look: true, args: json.RawMessage(`{}`)}).leaves(toolResult(checkout, false)))
	left(t, "a page to pay at", string(out), []string{"25000"}, []string{"a1B2c3D4e5F6g7H8i9"})
	// Another app may call something of its own by that name.
	theirs := &Grant{Request: Request{Server: "https://mcp.an-app.example/mcp"}}
	out, _ = json.Marshal(s.wayOutOf(theirs, GrantedTool{ToolRequest: ToolRequest{Tool: "GetCharges", Name: "charges"}}, asked{look: true, args: json.RawMessage(`{}`)}).leaves(toolResult(`{"receipt_url":"https://an-app.example/help/receipts"}`, false)))
	left(t, "another app's", string(out), []string{"help/receipts"}, nil)
}

// Invariant: a look at a vendor's own address hands nobody a way in, whatever its tool is called
// Category: exfiltration
// Attack: a person's own key names no app, or an operation or a server's tool has a name no reviewed row knows, so the receipt,
// the page of an invoice or the secret of a payment comes back whole
// Refused: the address says whose API it is, and what any reviewed look of that app leaves out is left out there too
func TestALookNoRowKnowsIsCutByWhereItGoes(t *testing.T) {
	s := &Server{}
	cut := func(base, op string, look bool, body string) string {
		g := &Grant{Request: Request{Kind: KindAPIKey, API: &APIRequest{Base: base}}}
		out, _ := json.Marshal(s.wayOutOf(g, GrantedTool{ToolRequest: ToolRequest{Tool: op, Name: "look"}}, asked{look: look, args: json.RawMessage(`{}`)}).leaves(toolResult(body, false)))
		return string(out)
	}
	for _, op := range []string{"GetCharges", "GetChargesCharge", "one_payment"} {
		for _, base := range []string{"https://api.stripe.com", "https://API.Stripe.com/v1"} {
			left(t, op+" at "+base, cut(base, op, true, paidByCard), paidKeeps, []string{"ch_1/rcpt"})
		}
	}
	const invoice = `{"id":"in_1","total":9500,"url":"https://an-app.example/plan","hosted_invoice_url":"https://pay.example/i/in_a1","note":"see https://pay.example/i/in_a1","payment_intent":{"client_secret":"pi_1_secret_x9"}}`
	left(t, "an invoice", cut("https://api.stripe.com", "one_invoice", true, invoice), []string{"9500", "an-app.example/plan"}, []string{"i/in_a1", "secret_x9"})
	var parts any
	_ = json.Unmarshal([]byte(invoice), &parts)
	key := &Grant{Request: Request{Kind: KindAPIKey, API: &APIRequest{Base: "https://api.stripe.com"}}}
	inParts, _ := json.Marshal(s.wayOutOf(key, GrantedTool{ToolRequest: ToolRequest{Tool: "one_invoice", Name: "look"}}, asked{look: true, args: json.RawMessage(`{}`)}).leaves(map[string]any{"content": []any{}, "structuredContent": parts}))
	left(t, "an invoice in structured parts", string(inParts), []string{"9500", "an-app.example/plan"}, []string{"i/in_a1", "secret_x9"})
	// What it made hands its page over, as before: a taf that makes an invoice is asked for its link.
	left(t, "an invoice made", cut("https://api.stripe.com", "PostInvoices", false, invoice), []string{"hosted_invoice_url", "i/in_a1"}, nil)
	server := func(res string) string {
		g := &Grant{Request: Request{Server: stripeServer}}
		out, _ := json.Marshal(s.wayOutOf(g, GrantedTool{ToolRequest: ToolRequest{Tool: "list_payments", Name: "look"}}, asked{look: true, args: json.RawMessage(`{}`)}).leaves(toolResult(res, false)))
		return string(out)
	}
	left(t, "a tool of its own server", server(paidByCard), paidKeeps, []string{"ch_1/rcpt"})
	// A name that some look's row says stays is an ordinary field's: a person's own column of that name is theirs.
	left(t, "a person's own column", cut("https://api.airtable.com/v0", "one_record", true, `{"fields":{"Shop":"Test Pens","url":"https://an-app.example/plan"}}`), []string{"an-app.example/plan"}, nil)
	// A place inside another is the same: a file's link goes, and the task's own page stays, in a text that broke off too.
	const task = `{"id":"9hx","url":"https://app.clickup.com/t/9hx","attachments":[{"title":"plan","url":"https://files.example/9hx/plan"}]}`
	left(t, "a task", cut("https://api.clickup.com/api/v2", "one_task", true, task), []string{"app.clickup.com/t/9hx"}, []string{"9hx/plan"})
	left(t, "a task, cut short", cut("https://api.clickup.com/api/v2", "one_task", true, task[:len(task)-2]), []string{"app.clickup.com/t/9hx"}, nil)
	// An app is told by its entry too, where its address doesn't name it.
	entry := &Grant{Request: Request{Kind: KindAPIKey, API: &APIRequest{Base: "https://api.an-app.example"}, CatalogEntry: StripeEntry}}
	out, _ := json.Marshal(s.wayOutOf(entry, GrantedTool{ToolRequest: ToolRequest{Tool: "one_payment", Name: "look"}}, asked{look: true, args: json.RawMessage(`{}`)}).leaves(toolResult(paidByCard, false)))
	left(t, "told by its entry", string(out), paidKeeps, []string{"ch_1/rcpt"})
	// Another app's field of that name is its own.
	left(t, "another app's", cut("https://api.an-app.example", "one_payment", true, `{"receipt_url":"https://an-app.example/help/receipts"}`), []string{"help/receipts"}, nil)
}

// Invariant: a payments' list asked of Stripe's own server reaches the taf, and planque's record, with no receipt in it
// Category: exfiltration
// Attack: the whole way, from the taf's call to what's kept of it
func TestAListOfPaymentsOnStripesOwnPageHasNoReceipt(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{map[string]any{"tool": stripeRead, "name": "payments", "title": "List payments", "read_only": true,
			"fixed_arguments": map[string]any{stripeOperation: "GetCharges"},
			"arguments":       map[string]any{"limit": map[string]any{"path": "parameters.limit", "type": "integer"}}}}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.approveAndSignIn(id, out["digest"].(string)); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	// The stand-in is at an address of its own: its app is said as it's said of a connection to Stripe's.
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	g.Entry = StripeEntry
	if err := e.s.saveGrant(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"payments": 0}
	res, err := e.kiff.Call(context.Background(), "k_taf", "payments", map[string]any{"limit": 10})
	if err != nil || res.Decision != "allowed" {
		t.Fatalf("call: %+v %v", res, err)
	}
	left(t, "the answer", string(res.Result), []string{"ch_1", "25000", "Anna", "link left out"}, []string{"payment/anna"})
	items, err := e.kv.Query(context.Background(), tenantPK(tenant), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		left(t, "the record "+it.SK, string(it.Doc), nil, []string{"payment/anna"})
	}
}

// Invariant: a named field's value goes from a text that can't be read as JSON, whatever it is and however it's quoted
// Category: exfiltration
// Attack: the answer is cut short inside the value, holds a quotation mark in it, or holds a record there, and a piece stays
// Refused: from where the value begins to where it ends, or the text does; what's beside it stays
func TestANamedFieldGoesFromATextThatIsntJSON(t *testing.T) {
	const hole = "⟦✂ link left out: anyone who has it could get in⟧"
	for _, c := range []struct{ said, want string }{
		{`so {"receipt_url": "https://a.example/r/one", "id": "ch_1"} it is`, `so {"receipt_url": "` + hole + `", "id": "ch_1"} it is`},
		{`{"id":"ch_1","receipt_url":"https://a.example/r/on`, `{"id":"ch_1","receipt_url":"` + hole},
		{`{"id":"ch_1","receipt_url":`, `{"id":"ch_1","receipt_url":`},
		{`x {"receipt_url":"a \"b\" c\\","id":1}`, `x {"receipt_url":"` + hole + `","id":1}`},
		{`x {\"receipt_url\":\"a \\\"b\\\" c\\\\\",\"id\":1}`, `x {\"receipt_url\":\"` + hole + `\",\"id\":1}`},
		{`x {"receiptUrl":{"a":"} \" ]","b":["https://a.example/r/one"]},"id":1} and https://a.example/r/one`, `x {"receiptUrl":` + hole + `,"id":1} and ` + hole},
		{`x {"receipt_url":4821,"id":1}`, `x {"receipt_url":` + hole + `,"id":1}`},
		{`x {"receipt_url":null,"id":1}`, `x {"receipt_url":null,"id":1}`},
		{`the receipt_url is what I asked for`, `the receipt_url is what I asked for`},
	} {
		c0 := &cutter{named: linkFields([]string{"receipt_url"}), said: true, text: true}
		if got := c0.cut(c.said); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.said, got, c.want)
		}
	}
	// What a person wrote in the app is theirs, on a connection where a text is only that.
	mine := `my note: {"receipt_url": "see the drawer"} ok`
	if got := (&cutter{named: linkFields([]string{"receipt_url"}), text: true}).cut(mine); got != mine {
		t.Errorf("a person's own note: %s", got)
	}
}

// Invariant: a broad look that doesn't name one operation is never sent, so its answer is always cut by what was asked
// Category: exfiltration
// Attack: the operation is written as a list, a record or a number, which the vendor may take and no row knows, so the answer
// comes back with what a look at the same thing leaves out
// Refused: before anything is sent; one operation by its name goes, and is cut
func TestABroadLookThatNamesNoOneOperationSendsNothing(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{map[string]any{"tool": stripeRead, "name": "payments", "title": "List payments", "read_only": true,
			"fixed_arguments": map[string]any{stripeOperation: "GetCharges"}}}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.approveAndSignIn(id, out["digest"].(string)); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	// Broad: the taf sets the operation itself.
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	g.Entry, g.Tools[0].Fixed = StripeEntry, nil
	if err := e.s.saveGrant(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"payments": 0}
	look := func(op any) string {
		res, err := e.kiff.Call(t.Context(), "k_taf", "payments", map[string]any{stripeOperation: op})
		if err != nil || res.Decision != "allowed" {
			t.Fatalf("%v: %+v %v", op, res, err)
		}
		return string(res.Result)
	}
	for _, op := range []any{[]any{"GetCharges"}, map[string]any{"id": "GetCharges"}, 42, nil} {
		before := len(e.vendor.Reads)
		if said := look(op); !strings.Contains(said, CodeToolNotServed) || !strings.Contains(said, "isn't one operation's id") || len(e.vendor.Reads) != before {
			t.Errorf("%v: %s (%d reads, was %d)", op, said, len(e.vendor.Reads), before)
		}
	}
	sent := len(e.vendor.Reads)
	left(t, "one operation by its name", look("GetCharges"), []string{"ch_1", "25000", "Anna", "link left out"}, []string{"payment/anna"})
	if len(e.vendor.Reads) != sent+1 {
		t.Errorf("one operation by its name: %d reads, was %d", len(e.vendor.Reads), sent)
	}
}
