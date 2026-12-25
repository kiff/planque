package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// theirBodies are answers that hold a field its holder can act with: what must stay, and what must be gone.
var theirBodies = []struct {
	app, host, tool, body string
	keep, bad             []string
}{
	{"stripe", "api.stripe.com", "STRIPE_GET_INVOICES_INVOICE", `{"data":{"id":"in_1","total":4200,"last_finalization_error":{"code":"x","payment_intent":{"id":"pi_1","client_secret":"pi_1_secret_AbC"}},"confirmation_secret":{"client_secret":"pi_2_secret_DeF","type":"payment_intent"}}}`,
		[]string{"in_1", "4200", "pi_1", "payment_intent"}, []string{"secret_AbC", "secret_DeF"}},
	// The two lists a taf looks at with no question: what tells the payment stays, and what tells the card at every payment goes.
	{"stripe", "api.stripe.com", "STRIPE_LIST_CHARGES", paidByCard, paidKeeps, []string{"Xt5EWLLDS7FJjR1c"}},
	{"stripe", "api.stripe.com", "STRIPE_SEARCH_CHARGES", paidByCard, paidKeeps, []string{"Xt5EWLLDS7FJjR1c"}},
	{"clickup", "api.clickup.com", "CLICKUP_GET_TASKS", `{"data":{"tasks":[{"id":"9hx","name":"Sprint","url":"https://app.clickup.com/t/9hx","sharing":{"public":true,"token":"h-9hx-qwerty"}}]}}`,
		[]string{"9hx", "Sprint", "https://app.clickup.com/t/9hx", "public", "true"}, []string{"h-9hx-qwerty"}},
	{"github", "api.github.com", "GITHUB_LIST_TEAM_REPOSITORIES", `{"data":[{"id":7,"full_name":"shop/site","temp_clone_token":"ABCTOKENXYZ","html_url":"https://github.com/shop/site"}]}`,
		[]string{"shop/site", "https://github.com/shop/site"}, []string{"ABCTOKENXYZ"}},
	{"sentry", "sentry.io", "SENTRY_LIST_A_PROJECTS_USER_FEEDBACK", `{"data":[{"comments":"It broke","issue":{"id":"12","shareId":"5f1c0ffee"}}]}`,
		[]string{"It broke", "12"}, []string{"5f1c0ffee"}},
}

const paidByCard = `{"data":{"object":"list","data":[{"id":"ch_1","amount":25000,"currency":"eur","billing_details":{"name":"Anna"},"receipt_url":"https://pay.stripe.com/receipts/acct_1/ch_1/rcpt","payment_method_details":{"type":"card","card":{"brand":"visa","last4":"4242","fingerprint":"Xt5EWLLDS7FJjR1c"}}}]}}`

var paidKeeps = []string{"ch_1", "25000", "eur", "Anna", "visa", "4242"}

func left(t *testing.T, door, out string, keep, bad []string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(out, b) {
			t.Errorf("%s: %s is handed over: %s", door, b, out)
		}
	}
	for _, k := range keep {
		if !strings.Contains(out, k) {
			t.Errorf("%s: %s went too: %s", door, k, out)
		}
	}
}

// Invariant: a field that lets whoever holds it act never reaches a taf, wherever in an answer it stands and whichever door it came in by
// Category: exfiltration
// Attack: a read of an app's own server, by an API key or of an app nobody named brings the field a managed connection's answer has lost
// Refused: it's out of every one of them, and the rest of the answer is as it came
func TestAFieldThatLetsItsHolderActIsNeverHandedOver(t *testing.T) {
	for _, b := range theirBodies {
		for _, was := range []asked{{look: true}, {}} {
			out, ok := withoutLinks(b.app, b.tool, was, json.RawMessage(b.body))
			if !ok {
				t.Fatalf("%s: a JSON answer withheld", b.app)
			}
			left(t, b.app+", managed, and its events", string(out), b.keep, b.bad)
			var whole any
			_ = json.Unmarshal([]byte(b.body), &whole)
			for door, res := range map[string]any{
				"as text":             toolResult(b.body, false),
				"in structured parts": map[string]any{"content": []any{}, "structuredContent": whole},
				"cut short":           toolResult(b.body[:len(b.body)-2]+"\n(cut at 256 KB)", false),
				"told in a sentence":  toolResult("Here it is: "+b.body+" That's all.", false),
			} {
				for named, app := range map[string]string{"its own server": b.app, "an address nobody named": ""} {
					sent, _ := json.Marshal(withoutLinksIn(b.host, app, b.tool, was, res))
					left(t, b.app+", "+named+", "+door, string(sent), b.keep, b.bad)
				}
			}
		}
		left(t, b.app+", a refusal", wayOut{host: b.host, app: b.app}.words(b.body), b.keep, b.bad)
		left(t, b.app+", a refusal cut short", wayOut{host: b.host, app: b.app}.words(b.body[:len(b.body)-2]), b.keep, b.bad)
	}
	// An app nobody knows, at an address of its own: a name that tells by itself is enough.
	left(t, "an unknown app", wayOut{host: "api.shop.example", app: ""}.words(theirBodies[0].body), []string{"in_1"}, theirBodies[0].bad)
	// Another app's token is its own, a page's or a card's, and so is a file somebody keeps with one of these names in it.
	left(t, "another app", wayOut{host: "api.an-app.com", app: "an-app"}.words(`{"token":"page two","shareId":"s1"}`), []string{"page two", "s1"}, nil)
	left(t, "somebody's own file", wayOut{managed: true, app: "googledrive"}.message(`{"client_secret":"my own note"}`), []string{"my own note"}, nil)
	inAFile, _ := withoutLinks("googledrive", "GOOGLEDRIVE_PARSE_FILE", asked{look: true}, json.RawMessage(`{"data":{"text":"{\"client_secret\":\"my own note\"}"}}`))
	left(t, "somebody's own file, in an answer", string(inAFile), []string{"my own note"}, nil)
	// A shop's own app that passes on a payment of its Stripe.
	const order = `{"data":{"order":"1001","payment":{"id":"pi_9","client_secret":"pi_9_secret_GhI"}}}`
	relayed, _ := withoutLinks("a_shop", "A_SHOP_GET_ORDER", asked{look: true}, json.RawMessage(order))
	left(t, "a shop, managed", string(relayed), []string{"1001", "pi_9"}, []string{"pi_9_secret"})
	for how, said := range map[string]string{"whole": order, "cut short": order[:len(order)-2] + "\n(cut at 256 KB)"} {
		sent, _ := json.Marshal(withoutLinksIn("api.a-shop.example", "a-shop", "get_order", asked{look: true}, toolResult(said, false)))
		left(t, "a shop's own server, "+how, string(sent), []string{"1001", "pi_9"}, []string{"pi_9_secret"})
	}
	// Beside it, the receipt's link goes from the two lists by KIFF's row.
	for _, tool := range []string{"STRIPE_LIST_CHARGES", "STRIPE_SEARCH_CHARGES"} {
		out, _ := withoutLinks("stripe", tool, asked{look: true}, json.RawMessage(paidByCard))
		left(t, tool, string(out), paidKeeps, []string{"acct_1/ch_1/rcpt", "Xt5EWLLDS7FJjR1c"})
	}
	// A shop that sells what the word means keeps its own words, and another app its own field.
	sells, _ := withoutLinks("stripe", "STRIPE_LIST_CHARGES", asked{look: true}, json.RawMessage(`{"data":[{"id":"ch_2","description":"Door lock. Fingerprint: yes, PIN: no"}]}`))
	left(t, "a shop of locks", string(sells), []string{"Door lock. Fingerprint: yes, PIN: no"}, nil)
	left(t, "another app's fingerprint", wayOut{host: "api.an-app.com", app: "an-app"}.words(`{"fingerprint":"build 7"}`), []string{"build 7"}, nil)
	cutShort := wayOut{host: "api.stripe.com", app: "stripe"}.words(paidByCard[:len(paidByCard)-3])
	left(t, "a card's fingerprint, in words", cutShort, []string{"it tells one card at every payment"}, nil)
	left(t, "a longer name", wayOut{host: "", app: "clickup"}.words(`next page_token: two, tokens: 3`), []string{"page_token: two", "tokens: 3"}, nil)
}

// Invariant: through the relay, no door hands the field over: an app's API by its key, its answer and its refusal; a vendor's own
// server, its answer, its error and its charge read's
// Category: exfiltration
// Attack: a card refused at Stripe answers with the payment and its client_secret, on a connection made with a key
// Refused: the field is out, and the reason stays for the taf to tell
func TestNoDoorHandsAFieldThatActsOver(t *testing.T) {
	bad := []string{"pi_1_secret", "pi_2_secret"}
	e := newEnv(t)
	e.connectAPI(newRESTVendor(t))
	for amount, keep := range map[int]string{498: "Your card was declined.", 497: "pi_2"} {
		res, err := e.kiff.Call(context.Background(), "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": amount})
		if err != nil || res.Decision != "allowed" {
			t.Fatalf("%+v %v", res, err)
		}
		left(t, "an API key", string(res.Result), []string{keep}, bad)
	}

	const payment = `{"object":"payment_intent","id":"pi_2","client_secret":"pi_2_secret_DeF"}`
	said := map[string]func(string) (any, string){
		"its answer":     func(string) (any, string) { return toolResult(payment, false), "" },
		"its error":      func(string) (any, string) { return toolResult("Card declined: "+payment, true), "" },
		"its rpc's word": func(string) (any, string) { return nil, "Card declined: " + payment },
	}
	for door, answers := range said {
		for _, chargeRead := range []bool{false, true} {
			e := newEnv(t)
			tool, args := "create_refund", map[string]any{"charge": "ch_1", "amount": 300}
			if chargeRead {
				tool, args = "charge_lookup", map[string]any{"charge": "ch_1"}
				e.connectChargeRead(tool)
			} else {
				e.connect()
			}
			e.vendor.Answers = func(called string) (any, string) {
				if called == stripeDetails || called == stripeAccountsTool { // a narrowed tool's fields and the account's mode, which planque reads for itself
					return nil, ""
				}
				return answers(called)
			}
			res, err := e.kiff.Call(context.Background(), "k_taf", tool, args)
			if err != nil || res.Decision != "allowed" {
				t.Fatalf("%s: %+v %v", door, res, err)
			}
			var keep []string
			if door != "its answer" {
				keep = []string{"Card declined"}
			}
			left(t, "a vendor's own server, "+tool+", "+door, string(res.Result), keep, bad)
		}
	}
}

// connectChargeRead connects Stripe's charge read alone, under name.
func (e *env) connectChargeRead(name string) {
	e.t.Helper()
	e.enrol()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{chargeRead(name)}}, nil, "k_setup")
	if st != 201 {
		e.t.Fatalf("request: %d %v", st, out)
	}
	if st, out := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 {
		e.t.Fatalf("confirm: %d %v", st, out)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{name: 0}
}

// An affiliate's tax forms hold a person's tax number, and their addresses open with no sign-in: they go by KIFF's own row, and what's owed stays.
func TestAnAffiliatesTaxFormsStayWithTheirApp(t *testing.T) {
	const payouts = `{"data":{"payouts":[{"_id":"po_1","amount":120,"affiliate":{"email":"ann@example.com","w8Form":"https://files.example.com/w8/ann","w9Form":"https://files.example.com/w9/ann"}}]}}`
	for _, toolkit := range []string{"highlevel_location", "highlevel-location"} {
		noLinkSurvives(t, toolkit, payouts, []string{"po_1", "120", "ann@example.com"}, []string{"files.example.com"}, "HIGHLEVEL_LOCATION_AFFILIATE_MANAGER_LIST_PAYOUTS")
	}
}
