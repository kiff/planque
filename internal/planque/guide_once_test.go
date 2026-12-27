package planque

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/deploy/guides"
)

// invoiceLineDesc is a line put on an invoice, and the invoice's own read, in Stripe's published shape: the line's currency
// isn't required.
const invoiceLineDesc = `"/invoiceitems": {"post": {"operationId": "PostInvoiceitems", "summary": "Add a line to an invoice", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
   "customer": {"type": "string"}, "invoice": {"type": "string"}, "amount": {"type": "integer"}, "currency": {"type": "string"}, "description": {"type": "string"}}}}}}}},
  "/invoices/{invoice}/read": {"get": {"operationId": "GetInvoicesInvoice", "summary": "Read an invoice", "parameters": [{"name": "invoice", "in": "path", "required": true, "schema": {"type": "string"}}]}},`

func invoiceLine(change func(m map[string]any)) map[string]any {
	m := map[string]any{"tool": "PostInvoiceitems", "name": "add_line", "title": "Add a line to an invoice",
		"amount_argument": "amount", "amount_scale": 2, "resource_argument": "invoice", "fixed_arguments": map[string]any{"currency": "eur"},
		"arguments": map[string]any{"amount": map[string]any{"path": "amount", "type": "integer", "required": true},
			"invoice": map[string]any{"path": "invoice", "type": "string", "required": true}}}
	if change != nil {
		change(m)
	}
	return m
}

func withInvoiceLines(v *restVendor) {
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+invoiceLineDesc, 1)
}

// A line's unit was missing, and so was the read of its invoice's currency. The second was told only once the first was
// put right, so somebody's invoice was asked for once more for each. Both are told together, and with both put right it's made.
func TestAMissingUnitAndTheReadItNeedsAreToldTogether(t *testing.T) {
	e, v := stripeShop(t)
	withInvoiceLines(v)
	st, out := e.askAPIGrant(v, []map[string]any{invoiceLine(nil)}, nil)
	said, _ := out["error"].(string)
	if st != 400 || !strings.Contains(said, "needs an amount_unit") || !strings.Contains(said, "names no unit_lookup") {
		t.Fatalf("%d %.900s", st, said)
	}
	read := map[string]any{"tool": "GetInvoicesInvoice", "name": "read_invoice", "title": "Read an invoice", "read_only": true,
		"arguments": map[string]any{"invoice": map[string]any{"path": "invoice", "type": "string", "required": true}}}
	line := invoiceLine(func(m map[string]any) {
		m["amount_unit"] = "EUR"
		m["unit_lookup"] = map[string]any{"tool": "read_invoice", "argument": "invoice", "path": "currency"}
	})
	if st, out := e.askAPIGrant(v, []map[string]any{read, line}, nil); st != 201 {
		t.Fatalf("both put right: %d %.900v", st, out)
	}
}

// A refund fixes no currency, so nothing on the call says its unit: the read that says it is asked for beside the unit, and
// not one after the other.
func TestARefundWithNoUnitIsToldOfItsReadToo(t *testing.T) {
	e, v := stripeShop(t)
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+refundDesc, 1)
	tools := refundsOnAKey()
	for _, m := range tools {
		delete(m, "amount_unit")
		delete(m, "unit_lookup")
	}
	st, out := e.askAPIGrant(v, tools, nil)
	if said, _ := out["error"].(string); st != 400 || !strings.Contains(said, "needs an amount_unit") || !strings.Contains(said, "names no unit_lookup") {
		t.Fatalf("%d %.900v", st, out)
	}
}

// What a line needs stands in the guide, so a request set by it is taken the first time.
func TestStripesGuideSaysWhatAnInvoicesLineNeeds(t *testing.T) {
	text, _, _ := guides.Adapted("stripe")
	if !strings.Contains(strings.Join(strings.Fields(text), " "), "`currency` fixed), its `unit_lookup` `GetInvoicesInvoice` by `invoice`, at `currency`.") {
		t.Fatal("the guide doesn't name the read that says a line's currency")
	}
}

// Somebody who sends their invoices themselves was asked in how many days a customer pays, with the guide just read: it
// named the field and no value. What they'd never think to say has its usual value there, in the taf's instructions and
// never fixed, so another number is a sentence and no new yes. What only they know is still asked.
func TestStripesGuideGivesTheDaysAnInvoiceTakes(t *testing.T) {
	text, _, _ := guides.Adapted("stripe")
	text = strings.Join(strings.Fields(text), " ")
	for _, says := range []string{"`days_until_due` is 30 unless they gave another number", "in the taf's instructions, told, never asked and never fixed.", "A currency they didn't say is asked."} {
		if !strings.Contains(text, says) {
			t.Errorf("the guide doesn't say %q", says)
		}
	}
}

// A taf takes a payment in one way alone, and somebody who had said the whole job was asked how their customers pay.
func TestStripesGuideTellsTheOneWayThereIs(t *testing.T) {
	text, _, _ := guides.Adapted("stripe")
	text = strings.Join(strings.Fields(text), " ")
	for _, says := range []string{"**One way is there, so it's told and never asked,** before any key", "of those who agreed that it can be charged later", "A link or a page they pay on isn't there yet, however Stripe is connected."} {
		if !strings.Contains(text, says) {
			t.Errorf("the guide doesn't say %q", says)
		}
	}
	if strings.Contains(text, "Ask how their customers pay") {
		t.Error("the guide still has it asked")
	}
}

// A new payment whose unit alone is missing has nothing to read: its currency is fixed on the call, and it isn't sent for a read.
func TestANewPaymentWithNoUnitIsToldOfItsUnitAlone(t *testing.T) {
	e, v := stripeShop(t)
	st, out := e.askAPIGrant(v, deposit(func(m map[string]any) { delete(m, "amount_unit") }), nil)
	if said, _ := out["error"].(string); st != 400 || !strings.Contains(said, "needs an amount_unit") || strings.Contains(said, "unit_lookup") {
		t.Fatalf("%d %.900v", st, out)
	}
}

// A look-up it can't use is named beside its missing unit: the currency fixed on the call says that it's a new payment.
func TestANewPaymentWithNoUnitIsToldToLeaveOutItsLookUp(t *testing.T) {
	e, v := stripeShop(t)
	st, out := e.askAPIGrant(v, deposit(func(m map[string]any) {
		delete(m, "amount_unit")
		m["unit_lookup"] = map[string]any{"tool": "read_payment", "argument": "payment", "path": "currency"}
	}), nil)
	if said, _ := out["error"].(string); st != 400 || !strings.Contains(said, "needs an amount_unit") || !strings.Contains(said, "leave out unit_lookup") {
		t.Fatalf("%d %.900v", st, out)
	}
}

// Two currencies on one call say none: which of them its money is in, nobody said.
func TestTwoCurrenciesFixedSayNone(t *testing.T) {
	fixed := func(more string) string {
		r := ToolRequest{AmountArg: "amount", AmountPath: "price.amount", Fixed: map[string]json.RawMessage{
			"currency": json.RawMessage(`"eur"`), "price.currency": json.RawMessage(more)}}
		return r.fixedCurrency()
	}
	if got := fixed(`"EUR"`); got != "EUR" {
		t.Fatalf("one currency, twice: %q", got)
	}
	for range 20 {
		if got := fixed(`"usd"`); got != "" {
			t.Fatalf("two of them: %q", got)
		}
	}
}

// Two tools that each count in no currency are both named.
func TestEachToolWhoseUnitIsNoCurrencyIsNamed(t *testing.T) {
	e, v := stripeShop(t)
	points := func(name, title string) map[string]any {
		return deposit(func(m map[string]any) { m["name"], m["title"], m["amount_unit"] = name, title, "points" })[0]
	}
	_, out := e.askAPIGrant(v, []map[string]any{points("take_one", "Take one"), points("take_two", "Take two")}, nil)
	if said, _ := out["error"].(string); strings.Count(said, "amount_unit is a currency's ISO 4217 code") != 2 {
		t.Fatalf("%.1500s", said)
	}
}

// inChat is a request to connect v's API made in a chat, with no mark.
func inChat(v *restVendor, chat string) map[string]any {
	ask := apiWith(v, "")
	ask["session"] = chat
	return ask
}

// The guide was refused again and again to somebody who had it and left out its mark. planque sent it to that chat, so it knows:
// a chat is answered with a guide once, and its next request is taken, or told what's wrong with it.
func TestAChatIsAnsweredWithAGuideOnce(t *testing.T) {
	e, v := withStripesGuide(t)
	wrong := deposit(func(m map[string]any) { delete(m, "amount_unit") })
	st, out := e.askAPIGrant(v, wrong, inChat(v, "ses_one"))
	if said, _ := out["error"].(string); st != 400 || out["field"] != "api.guide" || !strings.Contains(said, "needs an amount_unit") {
		t.Fatalf("the first: %d %.300v", st, out)
	} else if out["want"] != nil || !strings.Contains(said, "and ask again.") {
		t.Fatalf("the chat is asked for a mark: %v %.300s", out["want"], said)
	}
	st, out = e.askAPIGrant(v, wrong, inChat(v, "ses_one"))
	if said, _ := out["error"].(string); st != 400 || strings.Contains(said, "has a guide") || !strings.Contains(said, "needs an amount_unit") {
		t.Fatalf("the second, still wrong: %d %.300v", st, out)
	}
	if st, out := e.askAPIGrant(v, deposit(nil), inChat(v, "ses_one")); st != 201 {
		t.Fatalf("the third: %d %.300v", st, out)
	}
}

// Another chat hasn't read it, the same day or not, and neither has one whose guide has changed, or was sent a day ago.
func TestAGuideSentToOneChatIsSentToTheNext(t *testing.T) {
	e, v := withStripesGuide(t)
	refused := func(what, chat string) {
		t.Helper()
		st, out := e.askAPIGrant(v, deposit(nil), inChat(v, chat))
		if st != 400 || out["field"] != "api.guide" {
			t.Fatalf("%s: %d %.300v", what, st, out)
		}
	}
	at, ok := guideAt(v.URL + "/v1")
	if !ok {
		t.Fatal("no guide there")
	}
	mark := at.Mark
	refused("the first chat", "ses_one")
	refused("another chat", "ses_two")
	sent := func(asker, chat, mark string) {
		t.Helper()
		if err := e.s.guideWasSent(t.Context(), tenant, asker, chat, mark); err != nil {
			t.Fatal(err)
		}
	}
	sent("agt_setup", "ses_three", "0a1b2c3d")
	refused("a chat sent another guide", "ses_three")
	sent("agt_other", "ses_four", mark)
	refused("a chat of that name, another agent's", "ses_four")
	sent("agt_setup", "ses_five", mark)
	if st, out := e.askAPIGrant(v, deposit(nil), inChat(v, "ses_five")); st != 201 {
		t.Fatalf("a chat that was sent it: %d %.300v", st, out)
	}
	now := e.s.now()
	e.s.Now = func() time.Time { return now.Add(25 * time.Hour) }
	refused("a day later", "ses_one")
}

// Whoever read the guide with the app's operations, in that chat, isn't sent it again.
func TestAGuideReadWithTheOperationsCounts(t *testing.T) {
	e, v := withStripesGuide(t)
	ask := map[string]any{"api": apiWith(v, "")["api"], "operations": []string{"PostPaymentIntents"}, "session": "ses_one"}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/api/operations", ask, nil, "k_setup"); st != 200 || out["guide"] == nil {
		t.Fatalf("%d %.300v", st, out)
	} else if g, _ := out["guide"].(map[string]any); g["mark"] != nil || strings.Contains(g["note"].(string), "api.guide") {
		t.Fatalf("the chat is asked for a mark: %v %v", g["mark"], g["note"])
	}
	if st, out := e.askAPIGrant(v, deposit(nil), inChat(v, "ses_one")); st != 201 {
		t.Fatalf("%d %.300v", st, out)
	}
	ask["session"] = "not a chat"
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/api/operations", ask, nil, "k_setup"); st != 400 || out["error"] != askedInWant {
		t.Fatalf("a session that isn't an id: %d %.300v", st, out)
	}
}

// And whoever read it on its own page.
func TestAGuideReadOnItsPageCounts(t *testing.T) {
	e, v := withStripesGuide(t)
	page := "/v1/accounts/" + tenant + "/catalog/stripe/guide"
	if st, out := e.do("GET", page+"?session=ses_one", nil, nil, "k_setup"); st != 200 || out["guide"] == "" {
		t.Fatalf("%d %.300v", st, out)
	}
	if st, out := e.askAPIGrant(v, deposit(nil), inChat(v, "ses_one")); st != 201 {
		t.Fatalf("%d %.300v", st, out)
	}
	// Read for no chat, it says nothing of who has it.
	if st, _ := e.do("GET", page, nil, nil, "k_setup"); st != 200 {
		t.Fatal(st)
	}
	if st, out := e.askAPIGrant(v, deposit(nil), inChat(v, "ses_two")); st != 400 || out["field"] != "api.guide" {
		t.Fatalf("another chat: %d %.300v", st, out)
	}
	if st, out := e.do("GET", page+"?session=not%20a%20chat", nil, nil, "k_setup"); st != 400 || out["error"] != askedInWant {
		t.Fatalf("a session that isn't an id: %d %.300v", st, out)
	}
}

// What a chat had put right was lost when its request was written anew for the mark alone. A request with nothing wrong in it
// but the mark, from a chat that had the guide, is made.
func TestARequestRightButForTheMarkIsMade(t *testing.T) {
	e, v := withStripesGuide(t)
	if st, _ := e.askAPIGrant(v, deposit(func(m map[string]any) { delete(m, "amount_unit") }), inChat(v, "ses_one")); st != 400 {
		t.Fatal(st)
	}
	ask := apiWith(v, "0a1b2c3d") // a mark that isn't this guide's
	ask["session"] = "ses_one"
	if st, out := e.askAPIGrant(v, deposit(nil), ask); st != 201 {
		t.Fatalf("%d %.300v", st, out)
	}
}
