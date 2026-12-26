package planque

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/words"
)

// aRefund is a refund by the app's own broad tools, as Coach narrows them: the read of the charge, and the refund with its
// currency read there. charge is the field the charge is named in.
func aRefund(charge string) []any {
	param := func(name, kind string) map[string]any {
		return map[string]any{"path": "parameters." + name, "type": kind, "required": true}
	}
	return []any{
		map[string]any{"tool": "stripe_api_read", "name": "read_charge", "title": "Look up a payment", "read_only": true,
			"fixed_arguments": map[string]any{"stripe_api_operation_id": "GetChargesCharge"}, "arguments": map[string]any{"id": param("id", "string")}},
		map[string]any{"tool": "stripe_api_write", "name": "refund_payment", "title": "Refund a payment",
			"fixed_arguments": map[string]any{"stripe_api_operation_id": "PostRefunds"}, "arguments": map[string]any{"charge": param(charge, "string"), "amount": param("amount", "integer")},
			"amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2, "resource_argument": "charge",
			"unit_lookup": map[string]any{"tool": "read_charge", "argument": "id", "path": "currency"}},
	}
}

// Somebody signed in to an app whose broad tools do any operation, and has a taf on it. Another taf's refund goes on the sign-in
// that's there, by the app's own tools as Coach narrows them: one yes, no second sign-in, and the refund is made. The look at the
// operation's fields is planque's own, and nobody is asked for it.
func TestAnotherTafsRefundGoesOnTheSignInThatsThere(t *testing.T) {
	e := newEnv(t)
	from := e.detailsGrant()
	ask := func(tools []any) (int, map[string]any) {
		t.Helper()
		return e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": from, "agent": "agt_refunds", "agent_name": "Refunds", "tools": tools}, nil, "k_setup")
	}
	// Its fields are held to what the app says it takes, before anybody is asked.
	if st, out := ask(aRefund("payment")); st != 400 || out["code"] != CodeCoachRequest || !strings.Contains(out["error"].(string), "PostRefunds takes no field payment") {
		t.Fatalf("a field it doesn't take: %d %v", st, out)
	}
	st, out := ask(aRefund("charge"))
	if st != 201 || out["status"] != StatusPending {
		t.Fatalf("on the sign-in: %d %v", st, out)
	}
	if text := out["text"].(string); strings.Contains(text, "You will sign in") || !strings.Contains(text, "no second sign-in") || !strings.Contains(text, "Refund a payment") || strings.Contains(text, "Setup reads") {
		t.Errorf("the card: %q", text)
	}
	id := out["id"].(string)
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("one yes: %d %v", st, out)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range g.Tools {
		names = append(names, tool.Tool)
	}
	if want := []string{stripeRead, stripeWrite}; !slices.Equal(names, want) || g.TokenOf != from || len(g.Request.Profile) != 0 {
		t.Fatalf("its tools: %v, on %q's sign-in, profile %s", names, g.TokenOf, g.Request.Profile)
	}
	e.kiff.Keys["k_refunds"] = kiff.Me{APIKey: true, TenantID: tenant, AgentID: "agt_refunds"}
	e.kiff.Cards["k_refunds"] = map[string]int64{"refund_payment": 5000}
	res, err := e.kiff.Call(t.Context(), "k_refunds", "refund_payment", map[string]any{"charge": "ch_1", "amount": 300})
	if err != nil {
		t.Fatalf("the refund: %+v %v", res, err)
	}
	calls, err := e.vendor.CallsSoFar(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sent := slices.DeleteFunc(calls, func(c fakes.VendorCall) bool { return c.Tool != stripeWrite })
	if len(sent) != 1 || mustJSONString(sent[0].Args["parameters"]) != `{"amount":300,"charge":"ch_1"}` || sent[0].Args["stripe_api_operation_id"] != "PostRefunds" {
		t.Fatalf("what Stripe got: %s, answered %+v", mustJSONString(sent), res)
	}
}

// Coach asks for a new key, or a sign-in, to an app its person has connected: it's told what they have, before anybody is asked
// for anything. They're told only of what they approved themselves, and a new one is theirs to ask for.
func TestAnAppThatsConnectedIsSaidBeforeAnotherIsAsked(t *testing.T) {
	e, v := stripeShop(t)
	keysSayTheirMode(t, v)
	st, out := e.askAPIGrant(v, deposit(nil), map[string]any{"agent_name": "Deposits"})
	id := out["id"].(string)
	second := func(extra map[string]any) (int, map[string]any) {
		t.Helper()
		body := map[string]any{"agent": "agt_other"}
		for k, x := range extra {
			body[k] = x
		}
		return e.askAPIGrant(v, deposit(func(m map[string]any) { m["name"] = "take_deposit_2" }), body)
	}
	waiting := len(listed(t, e, ""))
	// Not given its key yet: nothing is connected.
	if st2, o := second(map[string]any{"person": "owner"}); st2 != 201 {
		t.Fatalf("while the first waits: %d %v", st2, o)
	}
	if st, out = e.giveKey(id, out["digest"].(string), v.key); st != 200 {
		t.Fatalf("key: %d %v", st, out)
	}
	before := len(listed(t, e, ""))
	st, out = second(map[string]any{"person": "owner"})
	said, _ := out["error"].(string)
	if st != 400 || out["code"] != CodeCoachRequest || out["field"] != "reuse" || out["want"] != id {
		t.Fatalf("connected: %d %v", st, out)
	}
	for _, want := range []string{`reuse "` + id + `"`, "by a key", "mode: Test", "used by Deposits", "new_sign_in: true"} {
		if !strings.Contains(said, want) {
			t.Errorf("%q isn't in %q", want, said)
		}
	}
	if now := len(listed(t, e, "")); now != before || waiting > before {
		t.Errorf("it left a request: %d, were %d", now, before)
	}
	for name, extra := range map[string]map[string]any{
		"for somebody else on the account": {"person": "a_manager"},
		"for nobody it names":              {},
		"a new one, on their word":         {"person": "owner", "new_sign_in": true},
	} {
		if st, out := second(extra); st != 201 || strings.Contains(mustJSONString(out), "Deposits") {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	// Used as it's told: one yes, and nothing given again.
	st, out = e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_other", "person": "owner", "tools": deposit(func(m map[string]any) { m["name"] = "take_deposit_3" })}, nil, "k_setup")
	if st != 201 || out["status"] != StatusPending || strings.Contains(out["text"].(string), "paste") {
		t.Fatalf("on it: %d %v", st, out)
	}
}

// Two people share an account, and one of them signed in to Stripe. A taf that would refund through that sign-in is approved by
// them alone: a colleague's yes connects nothing, and says why in their words, and the one who signed in gives it as before. A
// colleague's taf that only looks is as it was.
func TestAChangeThroughSomebodysSignInTakesTheirOwnYes(t *testing.T) {
	e := newEnv(t)
	from := e.detailsGrant()
	d := e.kiff.Devices["dev_phone"]
	colleague := fakes.NewPhone()
	colleague.DeviceID = "dev_colleague"
	d.Subject, d.Name, d.Phone = "a_colleague", "tafs on colleague", colleague
	e.kiff.Devices["dev_colleague"] = d
	agent := "agt_refunds"
	ask := func(tools []any, person string) (int, map[string]any) {
		t.Helper()
		body := map[string]any{"reuse": from, "agent": agent, "agent_name": "Refunds", "tools": tools}
		if person != "" {
			body["person"] = person
		}
		return e.do("POST", "/v1/accounts/"+tenant+"/grants", body, nil, "k_setup")
	}
	// Said to be for the colleague, it isn't asked for at all, and nothing is said of whose it is.
	if st, out := ask(aRefund("charge"), "a_colleague"); st != 409 || out["code"] != CodeCoachRequest || strings.Contains(mustJSONString(out), "owner") {
		t.Fatalf("for the colleague: %d %v", st, out)
	}
	st, out := ask(aRefund("charge"), "")
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	at := "/v1/accounts/" + tenant + "/grants/" + out["id"].(string)
	yes := map[string]string{"digest": out["digest"].(string)}
	st, said := e.do("POST", at+"/approve", yes, colleague, "")
	if st != 403 || said["code"] != CodeNotTheirSignIn || said["words"] != words.NotYourSignInIn("en") {
		t.Fatalf("a colleague's yes: %d %v", st, said)
	}
	if g, err := e.s.loadGrant(t.Context(), tenant, out["id"].(string)); err != nil || g.Status != StatusPending || g.Approval != nil {
		t.Fatalf("it changed something: %+v %v", g.Status, err)
	}
	if st, out := e.do("POST", at+"/approve", yes, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("their own yes: %d %v", st, out)
	}
	// Only a look, for another taf: whoever may connect tools approves it.
	agent = "agt_looks"
	if st, out = ask(aRefund("charge")[:1], ""); st != 201 {
		t.Fatalf("a look: %d %v", st, out)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+out["id"].(string)+"/approve", map[string]string{"digest": out["digest"].(string)}, colleague, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("a colleague's yes to a look: %d %v", st, out)
	}
}

// Who signed in stays known as others approve what comes after, and the last look before tools connect holds it too.
func TestWhoSignedInOutlastsALaterYes(t *testing.T) {
	theirs := &Grant{Approval: &Approval{Subject: "ana"}}
	if theirs.signedInBy() != "ana" || !theirs.isSomebodyElses("bo") || theirs.isSomebodyElses("ana") || theirs.isSomebodyElses("") {
		t.Fatalf("from before: %q", theirs.signedInBy())
	}
	theirs.SignedInBy, theirs.Approval = "ana", &Approval{Subject: "bo"}
	if theirs.signedInBy() != "ana" {
		t.Fatalf("after bo's yes: %q", theirs.signedInBy())
	}
	uses := &Grant{SignedInBy: "ana", Approval: &Approval{Subject: "bo"}, Request: Request{Reuse: "grt_1", Tools: []ToolRequest{{Tool: "send"}}}}
	s := &Server{}
	if err := s.connect(t.Context(), uses, ""); !errors.Is(err, errNotTheirSignIn) {
		t.Errorf("connect: %v", err)
	}
	if err := s.addTools(t.Context(), uses, *uses.Approval); !errors.Is(err, errNotTheirSignIn) {
		t.Errorf("addTools: %v", err)
	}
	if unknown := (&Grant{Approval: &Approval{Subject: "bo"}, Request: Request{Reuse: "grt_1"}}); unknown.signedInBy() != "" {
		t.Errorf("a reused one from before names %q", unknown.signedInBy())
	}
}

// Somebody signed in to an app, or gave its key, and a request uses that again with no tool named. Nothing is asked of them: a
// card had said "You will sign in", to somebody who was, and a yes had connected no tool at all. Whoever asks is told to name
// the job's tools, and where they are.
func TestAConnectionUsedAgainIsAskedWithItsTools(t *testing.T) {
	e := newEnv(t)
	signedIn := e.detailsGrant()
	v := newRESTVendor(t)
	key := e.connectAPI(v)
	for how, c := range map[string]struct{ id, where string }{
		"a sign-in": {signedIn, "grant " + signedIn + "'s catalog"},
		"a key":     {key.ID, v.URL + "/openapi.json"},
	} {
		before := len(listed(t, e, ""))
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": c.id, "agent": "agt_next", "tools": []any{}}, nil, "k_setup")
		if said, _ := out["error"].(string); st != 400 || out["code"] != CodeCoachRequest || out["field"] != "tools" || !strings.Contains(said, c.where) {
			t.Errorf("%s: %d %v", how, st, out)
		}
		if now := len(listed(t, e, "")); now != before {
			t.Errorf("%s: it left a request: %d, were %d", how, now, before)
		}
	}
	// A request that's still waiting was never read: its answer doesn't pass for an app that offers nothing.
	st, asked := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_other", "tools": []any{}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("a new sign-in: %d %v", st, asked)
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+asked["id"].(string)+"/catalog", nil, nil, "k_setup"); st != 409 || !strings.Contains(mustJSONString(out), "Nothing was read here") {
		t.Errorf("the list of one that waits: %d %v", st, out)
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+signedIn+"/catalog", nil, nil, "k_setup"); st != 200 || !strings.Contains(mustJSONString(out), stripeWrite) {
		t.Errorf("the catalog it's sent to: %d %v", st, out)
	}
}

// A taf's own connection that only looked gains a tool that does more: where that's signed, it says so, as on another taf's.
// Declined, it's a connection that looks, and says nothing of it.
func TestAToolAddedToAConnectionThatOnlyLookedSaysSo(t *testing.T) {
	e := newEnv(t)
	line := words.FirstChangeIn("en")
	id, out := e.addToDetails(map[string]any{"tool": "create_refund", "title": "Refund a charge", "name": "create_refund", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2})
	if text, _ := out["text"].(string); !strings.Contains(text, line) {
		t.Errorf("a refund added to a look: %q", text)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	g.Request.Tools = g.Connected
	if _, text := g.sayingIn(saidChosen, "en"); strings.Contains(text, line) {
		t.Errorf("one that only looks: %q", text)
	}
	e.approveAddition(id, out)
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{map[string]any{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true}}}, nil, "k_setup")
	if text, _ := out["text"].(string); st != 200 || strings.Contains(text, line) {
		t.Errorf("a look added after: %d %v", st, out)
	}
}
