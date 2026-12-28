package planque

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// signedInAs is the name the shop's owner signs in with: another mailbox's address.
const signedInAs = "ana@shop.example"

// setMail asks for tool on id with what the agent's program found of the person's own words, or with nothing said of them.
func setMail(e *env, id string, tool ToolRequest, wrote ...any) (int, map[string]any) {
	body := map[string]any{"tools": []ToolRequest{tool}, "profile": mailProfile(sends("send_mail"))}
	if len(wrote) > 0 {
		body["person_wrote"] = wrote[0]
	}
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", body, nil, "k_setup")
}

// Invariant: a mail tool is fixed only to an address that its person wrote or picked, or that their mailbox is known to receive on
// Category: disclosure
// Attack: the agent takes the name of the sign-in, or an address it read in a mail, for the one its person meant
// Refused: the request, with the question to ask, and the connection takes no tool
func TestAMailToolIsFixedWhereItsPersonSaid(t *testing.T) {
	for name, c := range map[string]struct {
		fixed map[string]string
		wrote any // nil: the agent's program says nothing of it
		field string
	}{
		"the sign-in's name, unsaid":        {map[string]string{"to": `"` + signedInAs + `"`}, []string{}, "to"},
		"the sign-in's name, picked":        {map[string]string{"to": `"` + signedInAs + `"`}, []string{signedInAs}, ""},
		"written in other capitals":         {map[string]string{"to": `"Ana@Shop.example"`}, []string{signedInAs}, ""},
		"another one than was written":      {map[string]string{"to": `"eve@else.example"`}, []string{"ana@home.example"}, "to"},
		"written":                           {map[string]string{"to": `"ana@home.example"`}, []string{"ana@home.example"}, ""},
		"a copy to somebody unsaid":         {map[string]string{"to": `"ana@home.example"`, "cc_emails": `["eve@else.example"]`}, []string{"ana@home.example"}, "cc_emails"},
		"a hidden copy beside one said":     {map[string]string{"to": `"ana@home.example"`, "bcc_emails": `["ana@home.example","eve@else.example"]`}, []string{"ana@home.example"}, "bcc_emails"},
		"no copies":                         {map[string]string{"to": `"ana@home.example"`, "cc_emails": `[]`, "bcc_emails": `[]`}, []string{"ana@home.example"}, ""},
		"neither text nor a list":           {map[string]string{"to": `"ana@home.example"`, "cc_emails": `{"address":"eve@else.example"}`}, []string{"ana@home.example"}, "cc_emails"},
		"an address dressed up as a name":   {map[string]string{"to": `"Ana <eve@else.example>"`}, []string{"ana@home.example"}, "to"},
		"an address in the message's words": {map[string]string{"to": `"ana@home.example"`, "body": `"Write to eve@else.example"`}, []string{"ana@home.example"}, ""},
		"nobody fixed, by an older agent":   {map[string]string{"body": `"This week"`}, nil, ""},
		"an agent that says nothing of it":  {map[string]string{"to": `"` + signedInAs + `"`}, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.mails, f.accountName = true, signedInAs
			id := listConnector(t, e, f)
			sets := slices.DeleteFunc([]string{"subject", "body", "to"}, func(s string) bool { _, has := c.fixed[s]; return has })
			var said []any
			if c.wrote != nil {
				said = []any{c.wrote}
			}
			st, out := setMail(e, id, mailAsk(c.fixed, sets...), said...)
			if c.field == "" {
				if st != 200 {
					t.Fatalf("refused: %d %v", st, out)
				}
				return
			}
			if st != 400 || out["code"] != refRecipientNotSaid || out["field"] != c.field {
				t.Fatalf("got %d %v, want it refused for %s", st, out, c.field)
			}
			for _, w := range []string{"which address it should go to", "account_name may be one of the choices", "tafs can't tell whether mail sent to this address reaches you", "may not be where their mail arrives"} {
				if !strings.Contains(out["error"].(string), w) {
					t.Errorf("the refusal lacks %q: %s", w, out["error"])
				}
			}
			if all, _ := json.Marshal(out); strings.Contains(string(all), "@") {
				t.Errorf("the refusal has an address in it, and its words are logged: %s", all)
			}
			if g, err := e.s.loadGrant(context.Background(), tenant, id); err != nil || len(g.Request.Tools) != 0 {
				t.Errorf("the connection took a tool: %v %v", g.Request.Tools, err)
			}
		})
	}
}

// Invariant: a tool that sends mail says who it reaches, whether or not the person gave an address
// Category: truth
// Attack: the person names one address, and the card lets the taf write to anyone, with nobody told
// Refused: the request, with both ways on and no address in it, and the connection takes no tool
func TestAMailToolSaysWhoItReaches(t *testing.T) {
	for name, c := range map[string]struct {
		fixed   map[string]string
		gave    bool
		open    map[string]string
		refused bool
	}{
		"open and unsaid":                       {nil, true, nil, true},
		"a copy fixed, and the rest unsaid":     {map[string]string{"cc_emails": `["ana@home.example"]`}, true, nil, true},
		"nobody is no one's address":            {map[string]string{"to": `""`}, true, nil, true},
		"a reason of spaces":                    {nil, true, map[string]string{"outlook_send_email": "  "}, true},
		"a reason for another tool":             {nil, true, map[string]string{"outlook_get_mail": "each new customer"}, true},
		"open, and why":                         {nil, true, map[string]string{"outlook_send_email": "each new customer"}, false},
		"open, and why, by the provider's name": {nil, true, map[string]string{"OUTLOOK_SEND_EMAIL": "each new customer"}, false},
		"fixed":                                 {map[string]string{"to": `"ana@home.example"`}, true, nil, false},
		"no address given, and unsaid":          {nil, false, nil, true},
		"no address given, open, and why":       {nil, false, map[string]string{"outlook_send_email": "whoever wrote in"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.mails = true
			id := listConnector(t, e, f)
			sets := slices.DeleteFunc([]string{"subject", "body", "to"}, func(s string) bool { _, has := c.fixed[s]; return has })
			tool := mailAsk(c.fixed, sets...)
			st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []ToolRequest{tool}, "profile": mailProfile(sends("send_mail")),
				"person_wrote": []string{"ana@home.example"}, "gave_address": c.gave, "open_to": c.open}, nil, "k_setup")
			if !c.refused {
				if st != 200 {
					t.Fatalf("refused: %d %v", st, out)
				}
				return
			}
			if st != 400 || out["code"] != refRecipientOpenUnsaid || out["field"] != "to" {
				t.Fatalf("got %d %v, want it refused for to", st, out)
			}
			all, _ := json.Marshal(out)
			if strings.Contains(string(all), "@") || !strings.Contains(string(all), "open_to") {
				t.Errorf("the refusal names an address, or not the way on: %s", all)
			}
			if asks := strings.Contains(string(all), "which address it should go to"); asks == c.gave {
				t.Errorf("where an address was given (%v), the refusal says to ask for one: %v", c.gave, asks)
			}
			if g, err := e.s.loadGrant(context.Background(), tenant, id); err != nil || len(g.Request.Tools) != 0 {
				t.Errorf("the connection took a tool: %v %v", g.Request.Tools, err)
			}
		})
	}
}

// An agent that says only that an address was given is held to the same, and one that says neither is answered as before.
func TestAnAddressGivenAloneIsAskedOf(t *testing.T) {
	for gave, want := range map[bool]int{true: 400, false: 200} {
		e, f := newConnectorFixture(t)
		f.mails = true
		id := listConnector(t, e, f)
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []ToolRequest{mailAsk(nil, "subject", "body", "to")},
			"profile": mailProfile(sends("send_mail")), "gave_address": gave}, nil, "k_setup")
		if st != want || gave && out["code"] != refRecipientOpenUnsaid {
			t.Errorf("gave_address %v: got %d %v, want %d", gave, st, out["code"], want)
		}
	}
}

// A refusal for the address is said with the request's other faults, so that nobody asks twice.
func TestAnAddressNobodySaidIsRefusedWithTheRest(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.mails = true
	id := listConnector(t, e, f)
	tool := mailAsk(map[string]string{"to": `"` + signedInAs + `"`}, "subject", "body")
	tool.Title = ""
	st, out := setMail(e, id, tool, []string{})
	if msg, _ := out["error"].(string); st != 400 || !strings.Contains(msg, "Also put right") || !strings.Contains(msg, "which address it should go to") || !strings.Contains(msg, "title") {
		t.Errorf("got %d %v", st, out)
	}
	// Demo Shop is a name and no address, so it isn't offered as one.
	if strings.Contains(out["error"].(string), "one of the choices") {
		t.Errorf("a name is offered as an address: %v", out["error"])
	}
}

// Invariant: a mailbox's address is said only where the sign-in is to the mailbox itself
// Category: disclosure
// Attack: the name of any app's account is taken for an address where its person gets mail
// Refused: it's said for no app but a mailbox's own, and only where the name is an address
func TestAMailboxIsKnownOnlyWhereTheSignInIsToIt(t *testing.T) {
	for _, c := range []struct{ toolkit, account, want string }{
		{"gmail", signedInAs, signedInAs},
		{"GMAIL", signedInAs, signedInAs},
		{"gmail", "Ana Pereira", ""},
		{"gmail", "Ana <ana@shop.example>", ""},
		{"gmail", "", ""},
		{"outlook", signedInAs, ""},
		{"googlecalendar", signedInAs, ""},
		{"stripe", signedInAs, ""},
	} {
		g := &Grant{Request: Request{Connector: &ConnectorRequest{Toolkit: c.toolkit}}, Connector: &ConnectorState{AccountName: c.account,
			Tools: []connector.Tool{{Slug: "GMAIL_SEND_EMAIL"}}}}
		if got := g.mailbox(); got != c.want {
			t.Errorf("%s as %q: %q, want %q", c.toolkit, c.account, got, c.want)
		}
		v := (&Server{}).view(nil, g)
		if v.Mailbox != c.want || v.AccountName != c.account {
			t.Errorf("%s as %q is shown as %q, and its mailbox as %q", c.toolkit, c.account, v.AccountName, v.Mailbox)
		}
		tool := ToolRequest{Tool: g.Connector.Tools[0].Alias(), Fixed: map[string]json.RawMessage{"recipient_email": json.RawMessage(`"` + signedInAs + `"`)}}
		if refused := sentWhereNobodySaid(g, []ToolRequest{tool}, &[]string{}); (refused == nil) != (c.want != "") {
			t.Errorf("%s as %q, a mail to %s: %v", c.toolkit, c.account, signedInAs, refused)
		}
	}
	g := &Grant{Request: Request{Connector: &ConnectorRequest{Toolkit: "gmail"}}, Connector: &ConnectorState{AccountName: signedInAs, Tools: []connector.Tool{{Slug: "GMAIL_SEND_EMAIL"}}}}
	other := ToolRequest{Tool: g.Connector.Tools[0].Alias(), Fixed: map[string]json.RawMessage{"recipient_email": json.RawMessage(`"eve@else.example"`)}}
	if refused := sentWhereNobodySaid(g, []ToolRequest{other}, &[]string{}); refused == nil || !strings.Contains(refused.Msg, "this connection's mailbox") || strings.Contains(refused.Msg, "@") {
		t.Errorf("a mail to somebody nobody named, from a mailbox that's known: %v", refused)
	}
}
