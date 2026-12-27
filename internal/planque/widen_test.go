package planque

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/openapi"
)

// grantsKept are the account's connections as they're kept, a snapshot of an API's description among them.
func (e *env) grantsKept() []string {
	e.t.Helper()
	return slices.DeleteFunc(mustQuery(e.t, e), func(sk string) bool { return sk == skLiveIndexedGSI || sk == skListIndexed })
}

// adds asks for tools on the connection id, and yes approves what waits there.
func (e *env) adds(id string, tools ...map[string]any) (int, map[string]any) {
	e.t.Helper()
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": tools}, nil, "k_setup")
}

func (e *env) yes(id string, asked map[string]any) {
	e.t.Helper()
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": asked["digest"].(string)}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		e.t.Fatalf("yes: %d %v", st, out)
	}
}

func (e *env) loads(id string) *Grant {
	e.t.Helper()
	g, err := e.s.loadGrant(e.t.Context(), tenant, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return g
}

// A connection that was asked for with its tools at once takes one more, on one yes and with no second sign-in: what it's
// chosen from is what the app lists now. It used to be refused with "ask one new request naming every tool the job needs",
// and the taf ended with two connections on one account, each tool on its card twice.
func TestASignInAskedWithItsToolsAtOnceTakesOneMore(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	if len(g.Catalog) != 0 {
		t.Fatalf("it kept a list, so this shows nothing: %d", len(g.Catalog))
	}
	if st, out := e.adds(g.ID, map[string]any{"tool": "not_there", "title": "Something else", "read_only": true}); st != 400 || !strings.Contains(mustJSONString(out), "has no tool named not_there") {
		t.Fatalf("one the app doesn't list: %d %v", st, out)
	}
	e.kiff.Cards["k_taf"]["payout_balance"] = 0
	st, out := e.adds(g.ID, map[string]any{"tool": "payout_balance", "name": "payout_balance", "title": "Read the balance"})
	if st != 200 || out["status"] != StatusPending || out["declared"] != true || out["sign_in_url"] != nil {
		t.Fatalf("one more: %d %v", st, out)
	}
	if d := e.refund(); d != "allowed" {
		t.Fatalf("what it had, while that waits: %s", d)
	}
	signIns, _ := e.vendor.Live()
	e.yes(g.ID, out)
	if now, _ := e.vendor.Live(); now != signIns {
		t.Fatalf("it was signed in again: %d, was %d", now, signIns)
	}
	if d := e.refund(); d != "allowed" {
		t.Fatalf("what it had, after the yes: %s", d)
	}
	res, err := e.kiff.Call(t.Context(), "k_taf", "payout_balance", map[string]any{})
	if err != nil || res.Decision != "allowed" {
		t.Fatalf("the new one: %+v %v", res, err)
	}
	if g = e.loads(g.ID); len(g.Request.Tools) != 3 || len(g.Catalog) != 0 {
		t.Fatalf("after: %d tools, %d kept of the list", len(g.Request.Tools), len(g.Catalog))
	}
}

// onACutKey is a connection by a key to an API too big to keep whole: its description holds the job's own operation alone.
func onACutKey(t *testing.T) (*env, *restVendor, string) {
	t.Helper()
	e, v, id := onAKey(t)
	snap, err := e.s.loadSnapshot(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	snap.Operations = slices.DeleteFunc(snap.Operations, func(op openapi.Operation) bool { return op.Name != "PostPaymentIntents" })
	if err := e.s.saveSnapshot(t.Context(), tenant, id, snap); err != nil {
		t.Fatal(err)
	}
	return e, v, id
}

func (v *restVendor) says(old, now string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.desc = strings.ReplaceAll(v.desc, old, now)
}

// aLook is the read of one payment, as a job adds it later.
func aLook() map[string]any { return refundsOnAKey()[0] }

// On a key it's the same, for an API whose description was cut to the first job too: what's added is read from the app's
// description of today, its person signs which one, and what the connection had stays under the one they signed for it.
//
// Invariant: an operation is called by the reading its person signed
// Category: scope
func TestAKeyTakesAnOperationItsDescriptionWasCutTo(t *testing.T) {
	e, v, id := onACutKey(t)
	had := e.loads(id)
	// The app has moved both since: the one that's there may not follow, and the new one is asked for as it is today.
	v.says("/payment_intents", "/moved_payments")
	v.says("/charges/{charge}", "/new_charges/{charge}")
	st, out := e.adds(id, aLook())
	if st != 200 || out["status"] != StatusPending || out["declared"] != true {
		t.Fatalf("one more: %d %v", st, out)
	}
	e.yes(id, out)
	now := e.loads(id)
	if now.Request.API.Digest != had.Request.API.Digest {
		t.Fatal("the description of what it had was changed")
	}
	i := slices.IndexFunc(now.Request.Tools, func(t ToolRequest) bool { return t.Tool == "GetChargesCharge" })
	if len(now.Request.Tools) != 2 || i < 0 || now.Request.Tools[i].DescriptionSHA256 == "" || now.Request.Tools[i].DescriptionSHA256 == had.Request.API.Digest || now.Request.Tools[1-i].DescriptionSHA256 != "" {
		t.Fatalf("what was signed: %s", mustJSONString(now.Request.Tools))
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"take_deposit": 5000, "read_charge": 0}
	for name, args := range map[string]map[string]any{"take_deposit": {"amount": 1200, "payment_method": "pm_1"}, "read_charge": {"charge": "ch_1"}} {
		if res, err := e.kiff.Call(t.Context(), "k_taf", name, args); err != nil || res.Decision != "allowed" {
			t.Fatalf("%s: %+v %v", name, res, err)
		}
	}
	var paths []string
	for _, c := range v.seen() {
		paths = append(paths, c.Path)
	}
	if !slices.Contains(paths, "/v1/payment_intents") || !slices.Contains(paths, "/v1/new_charges/ch_1") || strings.Contains(strings.Join(paths, " "), "moved") {
		t.Fatalf("called: %v", paths)
	}
}

// An addition that nobody approved is read again when it's asked for again: its person signs what the app says today, and not
// what it said when the first was asked.
func TestAnAdditionAskedAgainIsReadAgain(t *testing.T) {
	e, v, id := onACutKey(t)
	v.says("/charges/{charge}", "/new_charges/{charge}")
	if st, out := e.adds(id, aLook()); st != 200 {
		t.Fatalf("first: %d %v", st, out)
	}
	v.says("/new_charges/{charge}", "/newest_charges/{charge}")
	st, out := e.adds(id, aLook())
	if st != 200 {
		t.Fatalf("again: %d %v", st, out)
	}
	e.yes(id, out)
	snap, err := e.s.loadSnapshot(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	i := operationOf(snap, "GetChargesCharge")
	if i < 0 || snap.Operations[i].Path != "/newest_charges/{charge}" || snap.Operations[i].From != e.loads(id).Request.Tools[1].DescriptionSHA256 {
		t.Fatalf("%s", mustJSONString(snap.Operations))
	}
}

// An operation is only ever called by the reading its person signed: one that stands under another isn't sent.
//
// Refused: a description that was changed under a tool
func TestAnOperationUnderAnotherReadingIsntSent(t *testing.T) {
	e, v, id := onACutKey(t)
	v.says("/charges/{charge}", "/new_charges/{charge}")
	st, out := e.adds(id, aLook())
	if st != 200 {
		t.Fatalf("one more: %d %v", st, out)
	}
	e.yes(id, out)
	snap, err := e.s.loadSnapshot(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	snap.Operations[operationOf(snap, "GetChargesCharge")].From = strings.Repeat("0", 64)
	if err := e.s.saveSnapshot(t.Context(), tenant, id, snap); err != nil {
		t.Fatal(err)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"read_charge": 0}
	res, err := e.kiff.Call(t.Context(), "k_taf", "read_charge", map[string]any{"charge": "ch_1"})
	if err != nil {
		t.Fatal(err)
	}
	if text, isErr := resultText(t, res.Result); !isErr || !strings.Contains(text, "isn't the one its person approved") || len(v.seen()) != 0 {
		t.Fatalf("%s, sent %d", text, len(v.seen()))
	}
}

// An asking agent doesn't say which reading a tool is held to: planque does.
func TestAnAgentsOwnWordOfAReadingIsDropped(t *testing.T) {
	e, _, id := onAKey(t)
	look := aLook()
	look["description_sha256"] = strings.Repeat("1", 64)
	if st, out := e.adds(id, look); st != 200 {
		t.Fatalf("%d %v", st, out)
	}
	if got := e.loads(id).Request.Tools[1].DescriptionSHA256; got != "" {
		t.Fatalf("kept: %q", got)
	}
	// A server's own tool is held to no description of ours.
	e = newEnv(t)
	look = map[string]any{"tool": "stripe_api_read", "name": "one_charge", "title": "Read one charge", "description_sha256": strings.Repeat("1", 64),
		"fixed_arguments": map[string]any{"stripe_api_operation_id": "GetChargesCharge"}, "arguments": map[string]any{"charge": arg("charge", "string")}}
	id, _ = e.addToDetails(look)
	for _, tool := range e.loads(id).Request.Tools {
		if tool.DescriptionSHA256 != "" {
			t.Errorf("%s, on a sign-in, kept %q", tool.Name, tool.DescriptionSHA256)
		}
	}
}

// A taf has one connection on a sign-in or key. A request for a second one asks nobody, leaves nothing, and says which to add
// to and what it has; another taf uses the same one as before.
func TestASecondConnectionOfOneTafIsTheFirstWithMore(t *testing.T) {
	list := map[string]any{"tool": "list_charges", "name": "list_again", "title": "List charges again", "read_only": true}
	for name, c := range map[string]struct {
		joined func(t *testing.T) (*env, string)
		tools  []map[string]any
		has    string
	}{
		"a sign-in": {func(t *testing.T) (*env, string) { e := newEnv(t); return e, e.connect().ID }, []map[string]any{list}, "Refund a charge; List charges"},
		"a key":     {func(t *testing.T) (*env, string) { e, _, id := onAKey(t); return e, id }, []map[string]any{aLook()}, "Take a payment"},
	} {
		t.Run(name, func(t *testing.T) {
			e, id := c.joined(t)
			ask := func(agent string, tools []map[string]any) (int, map[string]any) {
				t.Helper()
				return e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": agent, "tools": tools}, nil, "k_setup")
			}
			before := len(e.grantsKept())
			for _, tools := range [][]map[string]any{c.tools, {}} {
				st, out := ask("agt_taf", tools)
				said, _ := out["error"].(string)
				if st != 400 || out["code"] != CodeCoachRequest || out["want"] != id || !strings.Contains(said, `tools {grant: "`+id+`"`) || !strings.Contains(said, "It has: "+c.has+".") {
					t.Fatalf("a second one: %d %v", st, out)
				}
			}
			if n := len(e.grantsKept()); n != before {
				t.Fatalf("it left %d", n-before)
			}
			if st, out := ask("agt_other", c.tools); st != 201 {
				t.Fatalf("another taf: %d %v", st, out)
			}
		})
	}
}

// Where an account has two of them from before, the change goes to the one with more tools. One that's full takes no more, so
// a second one is the way on.
func TestWhichOfATafsConnectionsTakesTheNewTool(t *testing.T) {
	e := newEnv(t)
	first := e.connect()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": first.ID, "agent": "agt_next",
		"tools": []map[string]any{{"tool": "payout_balance", "name": "payout_balance", "title": "Read the balance"}}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("%d %v", st, out)
	}
	second := out["id"].(string)
	e.yes(second, out)
	g := e.loads(second)
	g.Request.Agent = "agt_taf"
	if err := e.s.saveGrant(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	ask := func() (int, map[string]any) {
		return e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": second, "agent": "agt_taf",
			"tools": []map[string]any{{"tool": "list_accounts", "name": "list_accounts", "title": "List the accounts", "read_only": true}}}, nil, "k_setup")
	}
	if st, out := ask(); st != 400 || out["want"] != first.ID {
		t.Fatalf("of two: %d %v", st, out)
	}
	first = e.loads(first.ID)
	for len(first.Request.Tools) < maxTools {
		first.Request.Tools = append(first.Request.Tools, first.Request.Tools[1])
	}
	if err := e.s.saveGrant(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	if st, out := ask(); st != 201 {
		t.Fatalf("beside a full one: %d %v", st, out)
	}
}

// Asked for a new sign-in or key, an app that the taf itself is connected to is said as the one to add to, and never as one
// to use a second time.
func TestAConnectedAppOfTheTafsOwnIsAddedTo(t *testing.T) {
	e, v, id := onAKey(t)
	st, out := e.askAPIGrant(v, []map[string]any{aLook()}, map[string]any{"person": "owner"})
	said, _ := out["error"].(string)
	if st != 400 || !strings.Contains(said, `add to "`+id+`"`) || !strings.Contains(said, "It has: Take a payment.") || strings.Contains(said, `reuse "`) {
		t.Fatalf("%d %v", st, out)
	}
	if st, out = e.askAPIGrant(v, []map[string]any{aLook()}, map[string]any{"person": "owner", "agent": "agt_other"}); st != 400 || !strings.Contains(out["error"].(string), `reuse "`+id+`"`) {
		t.Fatalf("another taf: %d %v", st, out)
	}
}

// Coach sent all six tools where one was new. Each that's there already is named in one answer, also under another name; one
// that's held to another value, or that takes a field the first doesn't, is new.
func TestAnAdditionNamesAllItHasAlready(t *testing.T) {
	charge := func(path string) map[string]Argument {
		return map[string]Argument{"charge": {Path: path, Type: "string"}}
	}
	fixed := func(v string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"status": json.RawMessage(v)}
	}
	has := []ToolRequest{{Tool: "read", Name: "read_one", Fixed: fixed(`"open"`), Arguments: charge("id")}, {Tool: "pay", Name: "pay_x", AmountArg: "amount", AmountUnit: "EUR"}}
	r := hadAlready(has, []ToolRequest{
		{Tool: "read", Name: "read_again", Fixed: fixed(` "open"`), Arguments: charge("id")},
		{Tool: "pay", Name: "pay_again", AmountArg: "amount", AmountUnit: "EUR"},
		{Tool: "list", Name: "list_all"},
	}, "grt_x")
	if r == nil || !strings.Contains(r.Msg, "already has read_again, pay_again: ") {
		t.Fatalf("%+v", r)
	}
	for what, one := range map[string]ToolRequest{
		"another value":    {Tool: "read", Name: "a", Fixed: fixed(`"paid"`), Arguments: charge("id")},
		"another field":    {Tool: "read", Name: "a", Fixed: fixed(`"open"`), Arguments: charge("customer")},
		"open as it comes": {Tool: "read", Name: "a"},
		"another currency": {Tool: "pay", Name: "a", AmountArg: "amount", AmountUnit: "USD"},
		"no amount":        {Tool: "pay", Name: "a"},
		"Setup's own read": {Tool: "read", Name: "a", Fixed: fixed(`"open"`), Arguments: charge("id"), SetupReads: true},
	} {
		if r := hadAlready(has, []ToolRequest{one}, "grt_x"); r != nil {
			t.Errorf("%s: %s", what, r.Msg)
		}
	}
}

// A managed app is no different: its next tools for the same taf go on the connection it has, picked from the app's list.
func TestAManagedAppsNextToolsGoOnTheTafsConnection(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	ask := func(agent string) (int, map[string]any) {
		return e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": g.ID, "agent": agent, "tools": []any{}}, nil, "k_setup")
	}
	if st, out := ask(g.Request.Agent); st != 400 || out["code"] != CodeCoachRequest || out["want"] != g.ID {
		t.Fatalf("%d %v", st, out)
	}
	if st, out := ask("agt_other"); st != 201 {
		t.Fatalf("another taf: %d %v", st, out)
	}
}
