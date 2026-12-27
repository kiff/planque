package planque

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

// detailsGrant is a grant, connected first, whose one tool is the vendor's
// describing tool, for Setup's own reads: what a broad write is narrowed
// on, once the owner approved it.
func (e *env) detailsGrant() string {
	e.t.Helper()
	e.enrol()
	_, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{},
		"setup_reads": []string{stripeDetails}}, nil, "k_setup")
	id := out["id"].(string)
	if st, out := e.approveAndSignIn(id, out["digest"].(string)); st != 200 || out["status"] != StatusConnected {
		e.t.Fatalf("connect: %d %v", st, out)
	}
	return id
}

// addToDetails adds tool to a detailsGrant, as Setup does: the grant's id
// and planque's answer, the addition waiting for the owner.
func (e *env) addToDetails(tool map[string]any) (string, map[string]any) {
	e.t.Helper()
	id := e.detailsGrant()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{tool}}, nil, "k_setup")
	if st != 200 {
		e.t.Fatalf("add: %d %v", st, out)
	}
	return id, out
}

func (e *env) approveAddition(id string, out map[string]any) {
	e.t.Helper()
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		e.t.Fatalf("approve the addition: %d %v", st, out)
	}
}

// A broad write narrowed to one operation takes only that operation's
// fields, as the vendor's describing tool lists them, read once the owner
// approved it: a made-up field is refused before the owner is asked, not by
// the vendor at the first call after it.
func TestANarrowedWriteTakesOnlyTheOperationsFields(t *testing.T) {
	refund := func(args map[string]any) map[string]any {
		return map[string]any{"tool": "stripe_api_write", "name": "refund_cd34", "title": "Refund a payment", "amount_argument": "amount",
			"fixed_arguments": map[string]any{"stripe_api_operation_id": "PostRefunds"}, "arguments": args}
	}
	arg := func(path, typ string) map[string]any { return map[string]any{"path": path, "type": typ} }
	good := map[string]any{"charge": arg("parameters.charge", "string"), "amount": arg("parameters.amount", "integer"),
		"note": arg("parameters.metadata.note", "string"), "approval_token": arg("human_confirmation.approval_token", "string")}

	// Asked for at once, there's no sign-in to read the fields through: the app is connected first.
	e := newEnv(t)
	e.enrol()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{refund(good)}}, nil, "k_setup")
	if st != 400 || !strings.Contains(out["error"].(string), "connect the app first, with no tools, and ask for refund_cd34 once its person signed in") {
		t.Fatalf("at once: %d %v", st, out)
	}
	// Signed in, it's asked at once, and nobody is asked for the describing tool: a made-up field is refused with the ones there are.
	id := e.listedGrant()
	madeUp := map[string]any{"payment": arg("parameters.payment", "string"), "amount": arg("parameters.amount", "integer")}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{refund(madeUp)}}, nil, "k_setup"); st != 400 ||
		!strings.Contains(out["error"].(string), "PostRefunds takes no field payment: stripe_api_details lists amount, charge, metadata, payment_intent") {
		t.Fatalf("signed in, a made-up field: %d %v", st, out)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{refund(good)}}, nil, "k_setup"); st != 200 ||
		strings.Contains(out["text"].(string), "Setup reads") {
		t.Fatalf("signed in: %d %v", st, out)
	}

	for name, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"a made-up field": {map[string]any{"amount": arg("parameters.amount", "integer"), "amount_to_counter": arg("parameters.amount_to_counter", "integer")},
			"PostRefunds takes no field amount_to_counter: stripe_api_details lists amount, charge, metadata, payment_intent"},
		"inside a plain field": {map[string]any{"amount": arg("parameters.amount", "integer"), "x": arg("parameters.charge.id", "string")},
			"PostRefunds takes no field charge.id"},
		"all of parameters": {map[string]any{"amount": arg("human_confirmation.amount", "integer"), "all": arg("parameters", "string")},
			"parameters takes one field of PostRefunds, never all of parameters"},
	} {
		e := newEnv(t)
		id := e.detailsGrant()
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{refund(c.args)}}, nil, "k_setup")
		if st != 400 || !strings.Contains(out["error"].(string), c.want) {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}

	// The operation's own fields, one inside an object it doesn't detail, and
	// a path outside its fields, are taken; the read is on the grant's record.
	e = newEnv(t)
	id, out = e.addToDetails(refund(good))
	if out["status"] != StatusPending {
		t.Fatalf("add: %v", out)
	}
	_, g := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id, nil, nil, "k_setup")
	if b, _ := json.Marshal(g["events"]); !strings.Contains(string(b), "read PostRefunds's fields with stripe_api_details at ") {
		t.Fatalf("events: %s", b)
	}
	e.approveAddition(id, out)

	// An operation the vendor doesn't describe is refused with its words.
	e = newEnv(t)
	id = e.detailsGrant()
	payout := refund(map[string]any{"amount": arg("parameters.amount", "integer")})
	payout["fixed_arguments"] = map[string]any{"stripe_api_operation_id": "PostPayouts"}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{payout}}, nil, "k_setup"); st != 400 ||
		!strings.Contains(out["error"].(string), "doesn't describe PostPayouts: Operation 'PostPayouts' is not available") {
		t.Fatalf("an operation it doesn't describe: %d %v", st, out)
	}
}

// The describing tool reads the operation in the account the narrowed tool
// pins: Stripe describes nothing without stripe_context, so a check without
// it refused every narrowed tool on a real account (the 1 Nov phone run).
func TestTheFieldsAreReadInTheNarrowedToolsAccount(t *testing.T) {
	search := func(acct string, live bool) map[string]any {
		return map[string]any{"tool": "stripe_api_read", "name": "search_charges", "title": "Search charges", "read_only": true,
			"fixed_arguments": map[string]any{"stripe_api_operation_id": "GetChargesCharge", "stripe_context": acct, "livemode": live},
			"arguments":       map[string]any{"id": map[string]any{"path": "parameters.id", "type": "string"}}}
	}
	e := newEnv(t)
	id := e.detailsGrant()
	at := "/v1/accounts/" + tenant + "/grants/" + id + "/tools"
	// Another account than the connection's is refused by planque itself, before the vendor is asked.
	if st, out := e.do("POST", at, map[string]any{"tools": []any{search("acct_other", false)}}, nil, "k_setup"); st != 400 ||
		!strings.Contains(out["error"].(string), "search_charges names another account than this connection's (acct_fake123)") {
		t.Fatalf("another account: %d %v", st, out)
	}
	// And its mode: a test sign-in's tool can't name live mode, and that's planque's to say too.
	if st, out := e.do("POST", at, map[string]any{"tools": []any{search(e.vendor.Account, true)}}, nil, "k_setup"); st != 400 ||
		!strings.Contains(out["error"].(string), "search_charges names another mode than this connection's, which is test") {
		t.Fatalf("live mode: %d %v", st, out)
	}
	if st, out := e.do("POST", at, map[string]any{"tools": []any{search(e.vendor.Account, false)}}, nil, "k_setup"); st != 200 {
		t.Fatalf("the sign-in's account: %d %v", st, out)
	}
}

// A narrowed read isn't held back: it needs no describing tool, as before,
// and the vendor refuses a field it doesn't take when it's called.
func TestANarrowedReadNeedsNoDescribingTool(t *testing.T) {
	e := newEnv(t)
	id := e.listedGrant()
	read := map[string]any{"tool": "stripe_api_read", "name": "get_charge", "title": "Get charge", "read_only": true,
		"fixed_arguments": map[string]any{"stripe_api_operation_id": "GetChargesCharge"},
		"arguments":       map[string]any{"id": map[string]any{"path": "parameters.id", "type": "string"}}}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{read}}, nil, "k_setup"); st != 200 {
		t.Fatalf("read: %d %v", st, out)
	}
}

func TestParseFields(t *testing.T) {
	text := "# PostDisputesDispute\n**POST /v1/disputes/{dispute}**\n\nUpdate a dispute\n\n## Path Parameters\n- **dispute** [string] (required)\n\n" +
		"## Body Parameters\n- **evidence** [object] - Evidence.\n  - **product_description** [string] - What was sold.\n  - **receipt** [string]\n" +
		"- **metadata** [object]\n- **submit** [boolean] - Whether to submit.\n\nSome text\n- **not_a_field** [string]\n"
	f := parseFields(text)
	if got := listFields(f); got != "dispute, evidence, metadata, not_a_field, submit" {
		// A line after the last section's list is still in that section:
		// only a heading ends it.
		t.Fatalf("fields: %s", got)
	}
	if got := strings.Join(slices.Sorted(maps.Keys(f["evidence"].kids)), ", "); got != "product_description, receipt" {
		t.Fatalf("evidence: %s", got)
	}
	if !f["metadata"].open || f["submit"].open {
		t.Fatalf("open: metadata %v, submit %v", f["metadata"].open, f["submit"].open)
	}
}

// A narrowed write defined before planque checked its fields is checked at
// its first call: an action naming a field its operation doesn't take (the
// Chargebacks answer's amount_to_counter) is refused definition_invalid,
// with the reason, instead of going to the vendor to fail on every call. One
// that holds is marked, and isn't read again.
func TestANarrowedWriteFromBeforeTheCheckIsCheckedAtItsFirstCall(t *testing.T) {
	arg := func(path, typ string) map[string]any { return map[string]any{"path": path, "type": typ} }
	refund := map[string]any{"tool": "stripe_api_write", "name": "refund_cd34", "title": "Refund a payment", "amount_argument": "amount",
		"fixed_arguments": map[string]any{"stripe_api_operation_id": "PostRefunds"},
		"arguments":       map[string]any{"charge": arg("parameters.charge", "string"), "amount": arg("parameters.amount", "integer")}}
	e := newEnv(t)
	id, out := e.addToDetails(refund)
	e.approveAddition(id, out)
	ctx := context.Background()
	load := func() (*Grant, int) {
		g, err := e.s.loadGrant(ctx, tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		return g, slices.IndexFunc(g.Tools, func(gt GrantedTool) bool { return gt.Name == "refund_cd34" })
	}

	// As before the check: a made-up field, never checked.
	g, i := load()
	g.Tools[i].Arguments["amount_to_counter"] = Argument{Path: "parameters.amount_to_counter", Type: "integer"}
	g.Tools[i].FieldsChecked = false
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	g, i = load()
	if code, why := e.s.fieldsHold(ctx, g, i); code != CodeDefinitionInvalid || !strings.Contains(why, "refund_cd34 needs changing: PostRefunds takes no field amount_to_counter") {
		t.Fatalf("a made-up field: %q %q", code, why)
	}
	if g, i = load(); g.Tools[i].FieldsChecked {
		t.Fatal("a tool that doesn't hold was marked checked")
	}

	// Its own fields: it holds, is marked, and the next call reads nothing.
	g, i = load()
	delete(g.Tools[i].Arguments, "amount_to_counter")
	g.Tools[i].FieldsChecked = false
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	g, i = load()
	if code, why := e.s.fieldsHold(ctx, g, i); code != "" || why != "" {
		t.Fatalf("its own fields: %q %q", code, why)
	}
	g, i = load()
	if !g.Tools[i].FieldsChecked {
		t.Fatal("a tool that holds wasn't marked")
	}
	reads := strings.Count(string(mustJSON(g.Events)), "read PostRefunds's fields")
	if code, _ := e.s.fieldsHold(ctx, g, i); code != "" {
		t.Fatalf("checked: %q", code)
	}
	if g, _ = load(); strings.Count(string(mustJSON(g.Events)), "read PostRefunds's fields") != reads {
		t.Fatal("a checked tool was read again")
	}
}

// Setup's listing of a taf's grants says which tools are Setup's own reads,
// so a check that the taf's Card covers its tools can leave them out.
func TestSetupsListingMarksItsOwnReads(t *testing.T) {
	e := newEnv(t)
	id, out := e.addToDetails(map[string]any{"tool": "create_refund", "title": "Refund cd34", "name": "refund_cd34", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2})
	e.approveAddition(id, out)
	st, list := e.do("GET", "/v1/accounts/"+tenant+"/agents/agt_taf/grants", nil, nil, "k_setup")
	gs, _ := list["grants"].([]any)
	if st != 200 || len(gs) != 1 {
		t.Fatalf("Setup's list: %d %v", st, list)
	}
	marked := map[string]any{}
	for _, raw := range gs[0].(map[string]any)["tools"].([]any) {
		tool := raw.(map[string]any)
		marked[tool["tool"].(string)] = tool["setup_reads"]
	}
	// Always said, false too, so a reader knows the listing marks them.
	if marked[stripeDetails] != true || marked["create_refund"] != false || len(marked) != 2 {
		t.Fatalf("the tools as Setup reads them: %v", marked)
	}
}

// A narrowed read is checked at its first call too, where its grant holds
// the describing tool (a refund connection's case reads, which planque
// writes and adds unchecked): a path its operation doesn't take is refused
// in the vendor's words. Without that tool on the grant it's checked the
// same way, through the sign-in, and refused, not marked.
func TestANarrowedReadIsCheckedWhereItsGrantHoldsTheDescribingTool(t *testing.T) {
	read := map[string]any{"tool": "stripe_api_read", "name": "refunds_cd34", "title": "List a charge's refunds", "read_only": true,
		"fixed_arguments": map[string]any{"stripe_api_operation_id": "GetRefunds", "parameters.limit": 100},
		"arguments":       map[string]any{"charge": map[string]any{"path": "parameters.charge", "type": "string", "required": true}}}
	e := newEnv(t)
	id, out := e.addToDetails(read)
	e.approveAddition(id, out)
	ctx := context.Background()
	load := func() (*Grant, int) {
		g, err := e.s.loadGrant(ctx, tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		return g, slices.IndexFunc(g.Tools, func(gt GrantedTool) bool { return gt.Name == "refunds_cd34" })
	}
	// A fixed path GetRefunds doesn't take, as if planque had written it.
	g, i := load()
	g.Tools[i].Fixed["parameters.limitt"] = g.Tools[i].Fixed["parameters.limit"]
	delete(g.Tools[i].Fixed, "parameters.limit")
	g.Tools[i].FieldsChecked = false
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	g, i = load()
	if code, why := e.s.fieldsHold(ctx, g, i); code != CodeDefinitionInvalid || !strings.Contains(why, "GetRefunds takes no field limitt") {
		t.Fatalf("a made-up read path: %q %q", code, why)
	}
	// Without the describing tool on the grant: checked all the same, through the sign-in, and refused the same way,
	// not marked (a read asked before any sign-in is checked here, at its first call).
	g, i = load()
	g.Tools = slices.DeleteFunc(g.Tools, func(gt GrantedTool) bool { return gt.Tool == "stripe_api_details" })
	i = slices.IndexFunc(g.Tools, func(gt GrantedTool) bool { return gt.Name == "refunds_cd34" })
	if code, why := e.s.fieldsHold(ctx, g, i); code != CodeDefinitionInvalid || !strings.Contains(why, "GetRefunds takes no field limitt") || g.Tools[i].FieldsChecked {
		t.Fatalf("no describing tool: %q %q %v", code, why, g.Tools[i].FieldsChecked)
	}
}

// A narrowed tool whose vendor ended the sign-in is refused as signed out,
// in planque's words for it, so the owner is told to sign in again rather
// than that its fields couldn't be read; it isn't marked checked.
func TestAFieldCheckOnAnEndedSignInSaysSignInAgain(t *testing.T) {
	refund := map[string]any{"tool": "stripe_api_write", "name": "refund_cd34", "title": "Refund a payment", "amount_argument": "amount",
		"fixed_arguments": map[string]any{"stripe_api_operation_id": "PostRefunds"},
		"arguments":       map[string]any{"charge": map[string]any{"path": "parameters.charge", "type": "string"}, "amount": map[string]any{"path": "parameters.amount", "type": "integer"}}}
	e := newEnv(t)
	id, out := e.addToDetails(refund)
	e.approveAddition(id, out)
	ctx := context.Background()
	g, err := e.s.loadGrant(ctx, tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(g.Tools, func(gt GrantedTool) bool { return gt.Name == "refund_cd34" })
	g.Tools[i].FieldsChecked = false
	g.Status = StatusNeedsReconnect
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	if g, err = e.s.loadGrant(ctx, tenant, id); err != nil {
		t.Fatal(err)
	}
	code, why := e.s.fieldsHold(ctx, g, i)
	if code != CodeSignedOut || !strings.Contains(why, "ended the sign-in planque holds; the owner signs in to") || strings.Contains(why, "fields") {
		t.Fatalf("an ended sign-in: %q %q", code, why)
	}
	if g.Tools[i].FieldsChecked {
		t.Fatal("a tool on an ended sign-in was marked checked")
	}
}

// Setup's reads alone are never an approval of their own: the owner would
// tap once for them and again for the taf's tools and Card (the Eval's
// third tap). They go in the request that sets the taf's tools, a vendor's
// describing tool with them, and so on a sign-in that's used again.
func TestSetupReadsAloneAreRefused(t *testing.T) {
	e := newEnv(t)
	id := e.listedGrant()
	acct := "/v1/accounts/" + tenant + "/grants/" + id
	read := map[string]any{"tool": "list_charges", "title": "Charges for setup", "name": "charges_ab12", "read_only": true, "setup_reads": true}
	st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{read}}, nil, "k_setup")
	if st != 400 || out["code"] != "setup_reads_alone" || out["field"] != "setup_reads" || !strings.Contains(out["error"].(string), "with the taf's tools") {
		t.Fatalf("setup reads alone, listed: %d %v", st, out)
	}
	g, _ := e.s.loadGrant(context.Background(), tenant, id)
	if g.Status != StatusListed || len(g.Request.Tools) != 0 {
		t.Fatalf("a refused request changed the grant: %s %v", g.Status, g.Request.Tools)
	}
	// With the taf's own tool, in one request: one approval.
	taf := map[string]any{"tool": "stripe_api_read", "title": "Read from Stripe", "name": "read_taf", "read_only": true}
	st, out = e.do("POST", acct+"/tools", map[string]any{"tools": []any{taf, read}}, nil, "k_setup")
	if st != 200 || out["status"] != StatusPending {
		t.Fatalf("setup reads with the taf's tools: %d %v", st, out)
	}
	if st, out := e.do("POST", acct+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("approve: %d %v", st, out)
	}
	// Connected: adding Setup's reads alone is refused too.
	more := map[string]any{"tool": "list_charges", "title": "More charges for setup", "name": "charges_cd34", "read_only": true, "setup_reads": true}
	if st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{more}}, nil, "k_setup"); st != 400 || out["code"] != "setup_reads_alone" {
		t.Fatalf("setup reads alone, connected: %d %v", st, out)
	}
	fields := map[string]any{"tool": stripeDetails, "title": "Fields", "name": "fields_ef56", "read_only": true, "setup_reads": true}
	if st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{fields}}, nil, "k_setup"); st != 400 || out["code"] != "setup_reads_alone" {
		t.Fatalf("a look at the fields alone: %d %v", st, out)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_next", "tools": []any{fields}}, nil, "k_setup"); st != 400 || out["code"] != "setup_reads_alone" {
		t.Fatalf("a look at the fields alone, on a sign-in that's used again: %d %v", st, out)
	}
}

// A narrowed Stripe tool that leaves its account open gets the connection's
// own, pinned by planque before the owner reads the addition: left to Coach,
// it was forgotten once in three runs, and the taf would look the account up
// on every message (an Eval run). The owner reads the
// pinned account; nothing else is pinned.
func TestANarrowedToolLeftOpenActsInTheConnectionsOwnAccount(t *testing.T) {
	read := map[string]any{"tool": "stripe_api_read", "name": "read_charge", "title": "Read one charge", "read_only": true,
		"fixed_arguments": map[string]any{"stripe_api_operation_id": "GetChargesCharge", "livemode": false},
		"arguments":       map[string]any{"id": map[string]any{"path": "parameters.id", "type": "string"}}}
	e := newEnv(t)
	id, out := e.addToDetails(read)
	terms, _ := json.Marshal(out["terms"])
	if !strings.Contains(string(terms), `stripe_context = \"acct_fake123\"`) {
		t.Fatalf("the owner doesn't read the pinned account: %s", terms)
	}
	e.approveAddition(id, out)
	_, g := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id, nil, nil, "k_setup")
	b, _ := json.Marshal(g)
	if !strings.Contains(string(b), `"stripe_context":"acct_fake123"`) {
		t.Fatalf("the tool isn't pinned to the connection's account: %s", b)
	}
}

// With no single account to pin (none named, or several: planque keeps none
// then, signedInAccount), a narrowed Stripe tool is refused back to Coach
// with why, never guessed; one that names another account than the
// connection's is refused; one that names the connection's own is kept as
// asked; a tool that isn't a narrowed Stripe one is left alone.
func TestPinAccountPinsOnlyTheOneAccountTheConnectionCovers(t *testing.T) {
	tool := func(fixed map[string]string) []ToolRequest {
		f := map[string]json.RawMessage{"stripe_api_operation_id": json.RawMessage(`"GetChargesCharge"`)}
		for k, v := range fixed {
			f[k], _ = json.Marshal(v)
		}
		return []ToolRequest{{Tool: "stripe_api_read", Name: "read_charge", Fixed: f}}
	}
	for _, account := range []string{"", "not_an_account"} {
		if msg := pinned(&Grant{Account: account}, tool(nil)); !strings.Contains(msg, "this connection doesn't cover exactly one") {
			t.Errorf("account %q: %q", account, msg)
		}
	}
	g := &Grant{Account: "acct_one", AccountLive: new(bool)}
	if msg := pinned(g, tool(map[string]string{"stripe_context": "acct_two"})); !strings.Contains(msg, "names another account than this connection's (acct_one)") {
		t.Errorf("another account: %q", msg)
	}
	kept := tool(map[string]string{"stripe_context": "acct_one"})
	if msg := pinned(g, kept); msg != "" || string(kept[0].Fixed["stripe_context"]) != `"acct_one"` {
		t.Errorf("its own account: %q %s", msg, kept[0].Fixed["stripe_context"])
	}
	open := tool(nil)
	original := maps.Clone(open[0].Fixed)
	if msg := pinned(g, open); msg != "" || string(open[0].Fixed["stripe_context"]) != `"acct_one"` {
		t.Errorf("left open: %q %s", msg, open[0].Fixed["stripe_context"])
	}
	if _, ok := original["stripe_context"]; ok {
		t.Error("the asker's own map was changed in place")
	}
	other := []ToolRequest{{Tool: "list_charges", Name: "list_charges"}, {Tool: "stripe_api_read", Name: "broad"}}
	if msg := pinned(&Grant{}, other); msg != "" || other[0].Fixed != nil || other[1].Fixed != nil {
		t.Errorf("not a narrowed Stripe tool: %q %+v", msg, other)
	}
}

// A new taf's first request that reuses a connected sign-in already knows
// the account, so a narrowed Stripe tool left open is pinned to it there,
// before the owner's words, as on an addition; another account is refused.
func TestAReusedSignInsRequestPinsItsAccount(t *testing.T) {
	read := func(fixed map[string]any) map[string]any {
		return map[string]any{"tool": "stripe_api_read", "name": "read_charge_2", "title": "Read one charge", "read_only": true,
			"fixed_arguments": fixed, "arguments": map[string]any{"id": map[string]any{"path": "parameters.id", "type": "string"}}}
	}
	e := newEnv(t)
	id := e.detailsGrant()
	ask := func(tool map[string]any) (int, map[string]any) {
		return e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "reuse": id, "agent": "agt_second",
			"tools": []any{tool}}, nil, "k_setup")
	}
	if st, out := ask(read(map[string]any{"stripe_api_operation_id": "GetChargesCharge", "stripe_context": "acct_other"})); st != 400 ||
		!strings.Contains(out["error"].(string), "names another account than this connection's (acct_fake123)") {
		t.Fatalf("another account: %d %v", st, out)
	}
	st, out := ask(read(map[string]any{"stripe_api_operation_id": "GetChargesCharge"}))
	if st != 201 {
		t.Fatalf("reuse: %d %v", st, out)
	}
	if terms, _ := json.Marshal(out["terms"]); !strings.Contains(string(terms), `stripe_context = \"acct_fake123\"`) {
		t.Fatalf("the owner doesn't read the pinned account: %s", terms)
	}
}

// A Stripe read asked in a fresh sign-in's first request, before planque
// knew the account, is held to the connection's account at call time: the
// vendor receives stripe_context, the connection's own, though the grant
// never pinned it.
func TestAFreshSignInsStripeCallActsInTheConnectionsAccount(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	read := chargeRead("charge_lookup")
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{read}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	if terms, _ := json.Marshal(out["terms"]); strings.Contains(string(terms), "stripe_context") {
		t.Fatalf("a fresh sign-in's account can't be known before it: %s", terms)
	}
	if st, out := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"charge_lookup": 0}
	res, err := e.kiff.Call(context.Background(), "k_taf", "charge_lookup", map[string]any{"charge": "ch_1"})
	if err != nil || res.Decision != "allowed" {
		t.Fatalf("call: %+v %v", res, err)
	}
	var sent []string
	for _, c := range e.vendor.Reads {
		if c.Tool == "stripe_api_read" {
			got, _ := json.Marshal(c.Args)
			sent = append(sent, string(got))
		}
	}
	if len(sent) != 1 || !strings.Contains(sent[0], `"stripe_context":"acct_fake123"`) {
		t.Fatalf("the vendor didn't receive the connection's account: %v", sent)
	}
}

// At call time, a call to a tool that acts in one Stripe account goes only
// to the connection's own: missing, it's the connection's; another, or a
// connection with no single account, is refused; other tools are untouched.
func TestCallAccountHoldsAStripeCallToTheConnectionsAccount(t *testing.T) {
	g := &Grant{Account: "acct_one", AccountLive: new(bool)}
	if out, _, _, why := callAccount(g, "stripe_api_read", json.RawMessage(`{"stripe_api_operation_id":"GetChargesCharge","parameters":{"id":"ch_1"}}`)); why != "" ||
		!strings.Contains(string(out), `"stripe_context":"acct_one"`) || !strings.Contains(string(out), `"parameters":{"id":"ch_1"}`) {
		t.Errorf("missing: %s %q", out, why)
	}
	if out, _, _, why := callAccount(g, "stripe_api_write", json.RawMessage(`{"stripe_context":"acct_one","amount":12345678901234567890}`)); why != "" ||
		string(out) != `{"amount":12345678901234567890,"livemode":false,"stripe_context":"acct_one"}` {
		t.Errorf("its own, sent decoded with the number exact: %s %q", out, why)
	}
	// A key given twice goes out once, the connection's account, whichever
	// one another program's parser would take.
	out, _, _, why := callAccount(g, "stripe_api_write", json.RawMessage(`{"stripe_context":"acct_other","stripe_context":"acct_one"}`))
	if why != "" || strings.Count(string(out), "stripe_context") != 1 || string(out) != `{"livemode":false,"stripe_context":"acct_one"}` {
		t.Errorf("a duplicate key: %s %q", out, why)
	}
	if _, _, _, why := callAccount(g, "stripe_api_write", json.RawMessage(`{"stripe_context":"acct_two"}`)); !strings.Contains(why, "names another account than this connection's (acct_one)") {
		t.Errorf("another: %q", why)
	}
	if _, _, _, why := callAccount(&Grant{}, "stripe_api_read", json.RawMessage(`{}`)); !strings.Contains(why, "doesn't cover exactly one") {
		t.Errorf("no account: %q", why)
	}
	if _, _, _, why := callAccount(g, "stripe_api_read", json.RawMessage(`[1]`)); why == "" {
		t.Error("not an object was sent")
	}
	if out, _, _, why := callAccount(&Grant{}, "list_charges", json.RawMessage(`{"limit":5}`)); why != "" || string(out) != `{"limit":5}` {
		t.Errorf("another tool: %s %q", out, why)
	}
}

// A field put at the wrong path is refused with where it goes, so the asker
// places it instead of dropping it: Coach gave a charge read's id at
// path.id, was told only "takes no field path.id", and left the read with
// no way to name its charge (an Eval run).
func TestARefusedFieldIsToldWhereItGoes(t *testing.T) {
	refund := func(path string) map[string]any {
		return map[string]any{"tool": "stripe_api_write", "name": "refund_cd34", "title": "Refund a payment", "amount_argument": "amount",
			"fixed_arguments": map[string]any{"stripe_api_operation_id": "PostRefunds"},
			"arguments": map[string]any{"amount": map[string]any{"path": "parameters.amount", "type": "integer"},
				"charge": map[string]any{"path": path, "type": "string"}}}
	}
	for path, want := range map[string]string{
		// A field the operation lists, one level too deep: its own path.
		"parameters.body.charge": "charge goes at parameters.charge, the path to give it",
		// A field it doesn't list: the form every field takes.
		"parameters.charge_id": "each goes at parameters.<field>, as parameters.amount",
	} {
		e := newEnv(t)
		id := e.detailsGrant()
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{refund(path)}}, nil, "k_setup")
		if msg, _ := out["error"].(string); st != 400 || !strings.Contains(msg, want) {
			t.Errorf("%s: %d %v", path, st, out)
		}
	}
}

// A taf's own Stripe reads act only in the connection's account, as the
// refund connection's do: pinned when asked, held to it at the call.
func TestATafsStripeReadsActInTheConnectionsAccount(t *testing.T) {
	g := &Grant{Account: "acct_one", AccountLive: new(bool)}
	for _, op := range []string{stripeListInvoices, stripeListPayouts} {
		opv, _ := json.Marshal(op)
		tools := []ToolRequest{{Tool: stripeRead, Name: "read", Fixed: map[string]json.RawMessage{stripeOperation: opv}}}
		if msg := pinned(g, tools); msg != "" || string(tools[0].Fixed[stripeContext]) != `"acct_one"` {
			t.Errorf("%s pinned: %q %s", op, msg, tools[0].Fixed[stripeContext])
		}
		other := []ToolRequest{{Tool: stripeRead, Name: "read", Fixed: map[string]json.RawMessage{stripeOperation: opv, stripeContext: json.RawMessage(`"acct_two"`)}}}
		if msg := pinned(g, other); !strings.Contains(msg, "names another account") {
			t.Errorf("%s, another account asked: %q", op, msg)
		}
		args := json.RawMessage(`{"stripe_api_operation_id":` + string(opv) + `,"stripe_context":"acct_two"}`)
		if _, code, _, why := callAccount(g, stripeRead, args); code != CodeArgumentsRefused || why == "" {
			t.Errorf("%s, another account at the call: %q %q", op, code, why)
		}
		out, _, _, why := callAccount(g, stripeRead, json.RawMessage(`{"stripe_api_operation_id":`+string(opv)+`}`))
		if why != "" || !strings.Contains(string(out), `"stripe_context":"acct_one"`) {
			t.Errorf("%s, left open at the call: %s %q", op, out, why)
		}
	}
}

// At the call, a Stripe read with expand in its fields is refused, whatever
// reached it; the account read, of the owner's own account, is left alone.
func TestAStripeReadsCallNeverExpands(t *testing.T) {
	g := &Grant{Account: "acct_one", AccountLive: new(bool)}
	for _, op := range []string{stripeListInvoices, stripeListPayouts, stripeGetCharge, stripeListRefunds} {
		for _, params := range []string{`{"expand":["data.customer"]}`, `{"expand[]":"data.customer"}`, `{"limit":3,"expand":[]}`} {
			args := json.RawMessage(`{"stripe_api_operation_id":"` + op + `","parameters":` + params + `}`)
			if _, code, _, why := callAccount(g, stripeRead, args); code != CodeArgumentsRefused || !strings.Contains(why, "doesn't expand") {
				t.Errorf("%s %s: %q %q", op, params, code, why)
			}
		}
		args := json.RawMessage(`{"stripe_api_operation_id":"` + op + `","parameters":{"limit":3,"status":"open","starting_after":"in_1"}}`)
		if _, _, _, why := callAccount(g, stripeRead, args); why != "" {
			t.Errorf("%s, a plain read: %q", op, why)
		}
	}
	if _, _, _, why := callAccount(g, stripeRead, json.RawMessage(`{"stripe_api_operation_id":"GetAccountsAccount","parameters":{"expand":["settings"]}}`)); why != "" {
		t.Errorf("the account read: %q", why)
	}
}

// pinned is what pinAccount refuses, in words.
func pinned(g *Grant, tools []ToolRequest) string {
	_, refused := pinAccount(g, tools)
	return saidOf(refused)
}

func saidOf(r *toolRefusal) string {
	if r == nil {
		return ""
	}
	return r.Msg
}
