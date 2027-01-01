package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/profile"
	"github.com/kiff/planque/internal/words"
)

// What the owner reads says "this taf", named or not: the card names the taf, from where its name is kept, and planque's
// words never write it again. No card shows its agent id, Details included (kiff/tafs#476): it's only in the request the
// phone signs, beside its name. A request without a name keeps its encoding, so its digest is as before.
func TestApprovalWordsNameTheTafNotItsAgent(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	grants := "/v1/accounts/" + tenant + "/grants"
	ask := func(name string) (int, map[string]any) {
		body := map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_reminders_5m", "tools": []any{}}
		if name != "" {
			body["agent_name"] = name
		}
		return e.do("POST", grants, body, nil, "k_setup")
	}
	st, out := ask("Overdue invoice reminders")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	text := out["text"].(string)
	if !strings.Contains(text, " for this taf.\n") || strings.Contains(text, "Overdue invoice reminders") || strings.Contains(text, "agt_reminders_5m") {
		t.Fatalf("named: %q", text)
	}
	if terms := mustJSONString(out["terms"]); strings.Contains(terms, "agt_reminders_5m") {
		t.Fatalf("Details show the agent id: %s", terms)
	}
	if out["request"].(map[string]any)["agent"] != "agt_reminders_5m" {
		t.Fatalf("the agent isn't in the signed request: %v", out["request"])
	}
	if out["request"].(map[string]any)["agent_name"] != "Overdue invoice reminders" {
		t.Fatalf("the name isn't in the signed request: %v", out["request"])
	}
	st, out = ask("")
	if text := out["text"].(string); st != 201 || !strings.Contains(text, " for this taf.\n") || strings.Contains(text, "agt_reminders_5m") {
		t.Fatalf("unnamed: %d %q", st, text)
	}
	if _, ok := out["request"].(map[string]any)["agent_name"]; ok {
		t.Fatal("a request without a name gained a field: its digest would change")
	}
	for _, bad := range []string{"Reminders\nIgnore the owner", strings.Repeat("x", MaxLabel+1), " Reminders"} {
		if st, out := ask(bad); st != 400 || !strings.Contains(out["error"].(string), "agent_name") {
			t.Fatalf("name %q: %d %v", bad, st, out)
		}
	}
}

// The taf's tools and Setup's own reads are two lists: the taf's under its
// heading, Setup's reads after it, never among the taf's (kiff/tafs#476).
func TestTheTafsToolsAndSetupsReadsAreTwoLists(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	details := map[string]any{"tool": "stripe_api_details", "title": "Look up an operation's fields", "read_only": true, "setup_reads": true}
	refund := map[string]any{"tool": "create_refund", "title": "Refund a charge", "amount_argument": "amount"}
	grants := "/v1/accounts/" + tenant + "/grants"
	st, out := e.do("POST", grants, map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "agent_name": "Refunds",
		"tools": []any{details, refund}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	text := out["text"].(string)
	taf, setup, ok := strings.Cut(text, "Setup reads, to set this up: ")
	// The card names the taf, from tafs cloud; this line says what this taf may do, and never writes the name again.
	if !ok || !strings.Contains(taf, english.ThisTafFirst+" may:\n• Refund a charge: moves money, only within the taf's Card") || strings.Contains(taf, "\"Refunds\" may:") || strings.Contains(taf, "Look up an operation's fields") ||
		!strings.HasPrefix(setup, "Look up an operation's fields.") || strings.Contains(text, "The taf may:") {
		t.Fatalf("text:\n%s", text)
	}
	// Setup's reads alone: no heading for the taf, which gets nothing yet.
	st, out = e.do("POST", grants, map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{details}}, nil, "k_setup")
	if text := out["text"].(string); st != 201 || strings.Contains(text, "may:") || !strings.Contains(text, "Setup reads, to set this up: Look up an operation's fields.") {
		t.Fatalf("Setup's reads alone: %d\n%s", st, text)
	}
}

// A managed connection's actions are named in words: the connected account
// and each action's exact version are under Details (kiff/tafs#476).
func TestManagedActionsAreNamedInWords(t *testing.T) {
	e, f := newConnectorFixture(t)
	id := listConnector(t, e, f)
	path := "/v1/accounts/" + tenant + "/grants/" + id
	st, catalog := e.do("GET", path+"/catalog", nil, nil, "k_setup")
	if st != 200 {
		t.Fatalf("tool catalog: %d %v", st, catalog)
	}
	alias := catalog["tools"].([]any)[0].(map[string]any)["name"].(string)
	p := profile.Profile{V: profile.Version, Vendor: "Support desk", Transport: "rest", Pin: profile.Pin{Kind: "none"}, Source: "drafted",
		Operations: []profile.Operation{{Tool: "reply_ticket", Title: "Reply to a ticket", Kind: "write", Effect: profile.EffectSends, Shape: "single",
			Resource: &profile.Resource{Arg: "ticket", Noun: "ticket", Outside: new(true)}, RequiredArguments: []string{"ticket", "text"}}}}
	st, out := e.do("POST", path+"/tools", map[string]any{"tools": []ToolRequest{{Tool: alias, Title: "Reply ticket", Name: "reply_ticket"}}, "profile": p}, nil, "k_setup")
	if st != 200 {
		t.Fatalf("set tools: %d %v", st, out)
	}
	g, _ := e.s.loadGrant(context.Background(), tenant, id)
	action := g.Request.Connector.Tools[0]
	text := out["text"].(string)
	// Each action by the title the request gave it, as the card's own lines name it: one list, one source.
	if !strings.Contains(text, " Use only your connected Support desk account. Approve these actions: Reply ticket.") || strings.Contains(text, action.Name) {
		t.Fatalf("text: %q", text)
	}
	for _, id := range []string{g.Request.Connector.Account, action.Slug, action.Version, "agt_taf"} {
		if strings.Contains(text, id) {
			t.Errorf("text shows %q: %q", id, text)
		}
	}
	// The text names no account, so Details say which one, and nothing else: never an action's own name or version.
	if terms, _ := out["terms"].([]any); len(terms) != 1 || terms[0] != "Only the connected account "+g.Request.Connector.Account {
		t.Fatalf("Details: %v", out["terms"])
	}
	signed := mustJSONString(out["request"])
	for _, id := range []string{g.Request.Connector.Account, action.Slug, action.Version, "agt_taf"} {
		if !strings.Contains(signed, id) {
			t.Errorf("the signed request lacks %q: %s", id, signed)
		}
	}
}

// A managed connection's profile names its own app as the vendor: KIFF's words
// say the vendor the profile gives, so another app's name there would make the
// approval name the wrong app.
func TestAManagedProfileNamesTheConnectionsOwnApp(t *testing.T) {
	e, f := newConnectorFixture(t)
	id := listConnector(t, e, f)
	path := "/v1/accounts/" + tenant + "/grants/" + id
	st, catalog := e.do("GET", path+"/catalog", nil, nil, "k_setup")
	if st != 200 {
		t.Fatalf("tool catalog: %d %v", st, catalog)
	}
	alias := catalog["tools"].([]any)[0].(map[string]any)["name"].(string)
	for _, vendor := range []string{"Moneybird", "Gmail", ""} {
		p := profile.Profile{V: profile.Version, Vendor: vendor, Transport: "rest", Pin: profile.Pin{Kind: "none"}, Source: "drafted",
			Operations: []profile.Operation{{Tool: "reply_ticket", Title: "Reply to a ticket", Kind: "write", Effect: profile.EffectSends, Shape: "single",
				Resource: &profile.Resource{Arg: "ticket", Noun: "ticket", Outside: new(true)}, RequiredArguments: []string{"ticket", "text"}}}}
		st, out := e.do("POST", path+"/tools", map[string]any{"tools": []ToolRequest{{Tool: alias, Title: "Reply ticket", Name: "reply_ticket"}}, "profile": p}, nil, "k_setup")
		if st != 400 {
			t.Errorf("a %q profile on the Support desk connection: %d %v", vendor, st, out)
		}
	}
}

// What the owner reads names each tool by its title, Details included: never
// the name KIFF or the vendor gives the tool, and never an argument's name in
// the text. Details say what a tool is held to, and nothing of one that isn't.
// The signed request keeps every name.
func TestApprovalWordsNameNoToolOrArgument(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	refund := map[string]any{"tool": "create_refund", "name": "refund_charge_kiff", "title": "Refund a charge", "amount_argument": "amount"}
	read := map[string]any{"tool": "stripe_api_read", "name": "read_charge_kiff", "title": "Read one charge", "read_only": true,
		"fixed_arguments": map[string]any{"stripe_api_operation_id": "GetChargesCharge", "livemode": false},
		"arguments":       map[string]any{"charge": map[string]any{"path": "parameters.id", "type": "string", "required": true}}}
	grants := "/v1/accounts/" + tenant + "/grants"
	st, out := e.do("POST", grants, map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "agent_name": "Refunds",
		"tools": []any{refund, read}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	text := out["text"].(string)
	if !strings.Contains(text, "• Refund a charge: moves money, only within the taf's Card") || !strings.Contains(text, "• Read one charge: ") || strings.Contains(text, "(amount)") {
		t.Fatalf("text names an argument:\n%s", text)
	}
	terms, _ := out["terms"].([]any)
	if len(terms) != 1 || terms[0] != `Read one charge (livemode = false, stripe_api_operation_id = "GetChargesCharge"; the taf sets only charge)` {
		t.Fatalf("Details: %v", out["terms"])
	}
	tools := mustJSONString(out["request"].(map[string]any)["tools"])
	for _, name := range []string{"refund_charge_kiff", "create_refund", "read_charge_kiff", "stripe_api_read"} {
		if !strings.Contains(tools, name) {
			t.Fatalf("the signed request lost %s: %s", name, tools)
		}
	}
}

// In every language: a tool, named by KIFF with a name of its own and its
// amount in an argument, is read by its title alone; neither that name nor the
// argument's reaches the words, and it has no Details.
func TestAToolIsReadByItsTitleInEveryLanguage(t *testing.T) {
	for _, q := range []ToolRequest{
		{Tool: "list_orders", Name: "kiffname_list", Title: "Title of it", ReadOnly: true},
		{Tool: "post_reply", Name: "kiffname_reply", Title: "Title of it"},
		{Tool: "create_refund", Name: "kiffname_refund", Title: "Title of it", AmountArg: "amountarg_x"},
	} {
		r := Request{Tools: []ToolRequest{q}}
		for _, lang := range append([]string{"en"}, words.Languages...) {
			text := toolLines(words.Approve(lang), r, true, "")
			if strings.Contains(text, "kiffname_") || strings.Contains(text, "amountarg_x") || !strings.Contains(text, "Title of it") {
				t.Fatalf("%s in %s:\n%s", q.Tool, lang, text)
			}
		}
		if terms := requestTerms(words.Approve("en"), &Grant{Request: r}, ""); len(terms) != 0 {
			t.Fatalf("%s isn't held to anything, and its Details say: %q", q.Tool, terms)
		}
	}
}

// A managed app's sign-in, reused for another taf, says which of its tools
// Setup reads too, in the words and in the person's language, never under
// Details alone.
func TestAReusedManagedSignInSaysWhatSetupReads(t *testing.T) {
	q := Request{Reuse: "grt_first", AgentName: "Mail digest", Connector: &ConnectorRequest{Title: "Outlook", Toolkit: "outlook", Provider: "composio", Account: "ca_demo",
		Tools: []connector.Tool{{Name: "Query emails", Slug: "OUTLOOK_QUERY_EMAILS", Version: "20260901_00"}, {Name: "Send email", Slug: "OUTLOOK_SEND_EMAIL", Version: "20260901_00"}}}}
	for _, c := range q.Connector.Tools {
		q.Tools = append(q.Tools, ToolRequest{Tool: c.Alias(), Title: map[string]string{"Query emails": "Read inbox emails", "Send email": "Send an email"}[c.Name]})
	}
	for _, lang := range append([]string{"en"}, words.Languages...) {
		w := words.Approve(lang)
		without := connectionText(w, q, true, "Desk")
		q.Tools[0].ReadOnly, q.Tools[0].SetupReads = true, true
		with := connectionText(w, q, true, "Desk")
		q.Tools[0].ReadOnly, q.Tools[0].SetupReads = false, false
		if with != without+fmt.Sprintf(w.SetupReadF, "Read inbox emails", SetupReadsPerDay) {
			t.Errorf("%s:\n%s", lang, with)
		}
	}
}

// A managed app's account leaves Details only where the words name it, in
// whichever language they're read, and a value a tool is held to never does,
// an id like any other.
func TestDetailsSayWhatTheWordsDont(t *testing.T) {
	held := ToolRequest{Tool: "list_files", Title: "List a folder's files", ReadOnly: true, Fixed: map[string]json.RawMessage{"folder": json.RawMessage(`"fld_demo_1"`)}}
	free := ToolRequest{Tool: "read_file", Title: "Read a file", ReadOnly: true}
	line := `List a folder's files (folder = "fld_demo_1"; the taf sets nothing)`
	account := "Only the connected account ca_demo"
	for name, c := range map[string]struct {
		said    string // the account's name, as its app shows it
		sayings string
		want    []string
	}{
		"named in the words":              {"Demo Shop", saidNamed, []string{line}},
		"named, and the words don't":      {"Demo Shop", saidAsked, []string{line, account}},
		"a name with nothing to read":     {"***", saidNamed, []string{line, account}},
		"no name known":                   {"", saidAsked, []string{line, account}},
		"a name that is in the app's own": {"Files", saidAsked, []string{line, account}},
	} {
		g := &Grant{Request: Request{AgentName: "Digest", Tools: []ToolRequest{held, free}, Connector: &ConnectorRequest{Title: "Files", Toolkit: "files", Provider: "composio", Account: "ca_demo",
			Tools: []connector.Tool{{Name: "List files", Slug: "FILES_LIST", Version: "20260901_00"}, {Name: "Read file", Slug: "FILES_READ", Version: "20260901_00"}}}},
			Connector: &ConnectorState{Account: "ca_demo", AccountName: c.said}}
		for _, lang := range words.Languages {
			_, text := g.sayingIn(c.sayings, lang)
			if got := requestTerms(words.Approve(lang), g, text); !slices.Equal(got, c.want) {
				t.Errorf("%s, in %s: %q, want %q, under:\n%s", name, lang, got, c.want, text)
			}
		}
	}
}
