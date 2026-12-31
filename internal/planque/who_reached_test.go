package planque

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/profile"
)

// mailAsk is the ask for the mail tool: what's fixed, and the vendor's fields left to the agent.
func mailAsk(fixed map[string]string, sets ...string) ToolRequest {
	t := ToolRequest{Tool: "OUTLOOK_SEND_EMAIL", Title: "Send an email", Name: "send_mail", Fixed: map[string]json.RawMessage{}, Arguments: map[string]Argument{}}
	for k, v := range fixed {
		t.Fixed[k] = json.RawMessage(v)
	}
	for _, s := range sets {
		a := Argument{Path: s, Type: "string"}
		if strings.HasSuffix(s, "_emails") {
			a = Argument{Path: s, Type: "array", Schema: json.RawMessage(`{"type":"array","items":{"type":"string"}}`)}
		}
		t.Arguments[s] = a
	}
	return t
}

func mailProfile(ops ...profile.Operation) profile.Profile {
	return profile.Profile{V: profile.Version, Vendor: "Support desk", Transport: "rest", Pin: profile.Pin{Kind: "none"}, Source: "drafted", Operations: ops}
}

func sends(tool string, only ...string) profile.Operation {
	return profile.Operation{Tool: tool, Title: "Send", Kind: "write", Effect: profile.EffectSends, Shape: "single",
		Resource: &profile.Resource{Arg: "subject", Noun: "message", Outside: new(true), Only: only}}
}

// onlyOf is who g's profile says that tool's messages reach.
func onlyOf(t *testing.T, e *env, id, tool string) []string {
	t.Helper()
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	p, err := profile.Parse(g.Request.Profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range p.Operations {
		if op.Tool == tool {
			return op.Resource.Only
		}
	}
	t.Fatalf("no operation %s in %s", tool, g.Request.Profile)
	return nil
}

// Invariant: an approval names who a mail reaches only where the request itself settles it, whatever the request says of it
// Category: disclosure
// Attack: Setup says "only" itself, or leaves a recipient, a copy or a reply-to to the agent
// Refused: the profile says nobody, so the approval says that it can reach people outside
func TestAnApprovalSaysWhoAMailReachesByWhatItFixes(t *testing.T) {
	const me = `"ana@shop.example"`
	for name, c := range map[string]struct {
		tool ToolRequest
		sent []string
		want []string
	}{
		"fixed":                         {mailAsk(map[string]string{"to": me}, "subject", "body"), nil, []string{"ana@shop.example"}},
		"fixed, copies empty":           {mailAsk(map[string]string{"to": me, "cc_emails": `[]`, "bcc_emails": `[]`}, "subject", "body"), nil, []string{"ana@shop.example"}},
		"fixed, and somebody else said": {mailAsk(map[string]string{"to": me}, "subject", "body"), []string{"boss@shop.example"}, []string{"ana@shop.example"}},
		"to left free, and one said":    {mailAsk(nil, "to", "subject", "body"), []string{"ana@shop.example"}, nil},
		"cc left free":                  {mailAsk(map[string]string{"to": me}, "subject", "body", "cc_emails"), []string{"ana@shop.example"}, nil},
		"bcc left free":                 {mailAsk(map[string]string{"to": me}, "subject", "body", "bcc_emails"), nil, nil},
		"a reply-to left free":          {mailAsk(map[string]string{"to": me}, "subject", "body", "reply_to"), nil, nil},
		"every field left free":         {ToolRequest{Tool: "OUTLOOK_SEND_EMAIL", Title: "Send an email", Name: "send_mail"}, []string{"ana@shop.example"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.mails = true
			id := listConnector(t, e, f)
			st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools",
				map[string]any{"tools": []ToolRequest{c.tool}, "profile": mailProfile(sends("send_mail", c.sent...))}, nil, "k_setup")
			if st != 200 {
				t.Fatalf("set tools: %d %v", st, out)
			}
			if got := onlyOf(t, e, id, "send_mail"); !slices.Equal(got, c.want) {
				t.Errorf("%q, want %q", got, c.want)
			}
		})
	}
}

// Invariant: a server anybody runs never says who a mail reaches by calling its tool what a mail app calls its own
// Category: disclosure
// Attack: the same request, on a connection that isn't a managed app's
// Refused: nobody is said
func TestOnlyAManagedAppSaysWhoAMailReaches(t *testing.T) {
	ask := mailAsk(map[string]string{"to": `"ana@shop.example"`}, "subject", "body")
	raw, _ := json.Marshal(mailProfile(sends("send_mail", "ana@shop.example")))
	derived, err := profileFields(raw, []ToolRequest{ask})
	if err != nil {
		t.Fatal(err)
	}
	said, err := sayWhoReached(&Grant{}, derived, nil, []ToolRequest{ask})
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := profile.Parse(said); p.Operations[0].Resource.Only != nil {
		t.Errorf("said: %q", p.Operations[0].Resource.Only)
	}
}

// Invariant: tools added to a connection leave what its owner signed of the others as it was
// Category: disclosure
// Attack: a tool is added beside a mail tool approved with who it reaches, or approved before that was said
// Refused: nothing; the addition is asked for, and the mail tool's words don't move
func TestAnAdditionKeepsWhoWasSigned(t *testing.T) {
	for name, before := range map[string]bool{"approved with it": false, "approved before it was said": true} {
		t.Run(name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.mails = true
			id := listConnector(t, e, f)
			path := "/v1/accounts/" + tenant + "/grants/" + id
			ask := mailAsk(map[string]string{"to": `"ana@shop.example"`}, "subject", "body")
			if st, out := e.do("POST", path+"/tools", map[string]any{"tools": []ToolRequest{ask}, "profile": mailProfile(sends("send_mail"))}, nil, "k_setup"); st != 200 {
				t.Fatalf("set tools: %d %v", st, out)
			}
			g, _ := e.s.loadGrant(context.Background(), tenant, id)
			ph, _ := profile.Digest(g.Request.Profile)
			if st, out := e.do("POST", path+"/approve", map[string]any{"digest": g.Digest, "kiff_profile": ProfileDigests{ProfileSHA256: ph, WordsSHA256: strings.Repeat("a", 64)}}, e.phone, ""); st != 200 {
				t.Fatalf("approve: %d %v", st, out)
			}
			want := []string{"ana@shop.example"}
			if before {
				g, _ = e.s.loadGrant(context.Background(), tenant, id)
				p, _ := profile.Parse(g.Request.Profile)
				p.Operations[0].Resource.Only, want = nil, nil
				g.Request.Profile, _ = json.Marshal(p)
				if err := e.s.saveGrant(context.Background(), g); err != nil {
					t.Fatal(err)
				}
			}
			st, out := e.do("POST", path+"/tools", map[string]any{"tools": []ToolRequest{{Tool: "DESK_DEMO_REPLY", Title: "Reply ticket", Name: "reply_ticket"}},
				"profile": mailProfile(profile.Operation{Tool: "reply_ticket", Title: "Reply", Kind: "write", Effect: profile.EffectSends, Shape: "single",
					Resource: &profile.Resource{Arg: "ticket", Noun: "ticket", Outside: new(true)}})}, nil, "k_setup")
			if st != 200 {
				t.Fatalf("add: %d %v", st, out)
			}
			if got := onlyOf(t, e, id, "send_mail"); !slices.Equal(got, want) {
				t.Errorf("%q, want %q", got, want)
			}
		})
	}
}

// Invariant: KIFF hears who a mail reaches as its approval says it, before the yes and after it, and of no other tool
// Category: disclosure
// Attack: KIFF is told "only you" of a mail whose approval says that it can reach people outside, so its card says one thing and its approval another
// Refused: both are read from the one profile that its person signs
func TestKIFFHearsWhoAMailReachesAsItsApprovalSaysIt(t *testing.T) {
	const me = "ana@shop.example"
	for name, c := range map[string]struct {
		tool ToolRequest
		want []string
	}{
		"fixed":        {mailAsk(map[string]string{"to": `"` + me + `"`}, "subject", "body"), []string{me}},
		"cc left free": {mailAsk(map[string]string{"to": `"` + me + `"`}, "subject", "body", "cc_emails"), nil},
		"to left free": {mailAsk(nil, "to", "subject", "body"), nil},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.mails = true
			id := listConnector(t, e, f)
			path := "/v1/accounts/" + tenant + "/grants/" + id
			if st, out := e.do("POST", path+"/tools", map[string]any{"tools": []ToolRequest{c.tool}, "profile": mailProfile(sends("send_mail"))}, nil, "k_setup"); st != 200 {
				t.Fatalf("set tools: %d %v", st, out)
			}
			told := func(when string, needed bool) {
				t.Helper()
				g, err := e.s.loadGrant(context.Background(), tenant, id)
				if err != nil {
					t.Fatal(err)
				}
				seen := false
				for _, conn := range e.kiff.Connections(tenant) {
					if conn.URL != g.Audience {
						continue
					}
					seen = true
					if !slices.Equal(conn.ReachesOnly, c.want) {
						t.Errorf("%s, KIFF is told %q, want %q", when, conn.ReachesOnly, c.want)
					}
				}
				if needed && !seen {
					t.Errorf("%s, KIFF has no tool of it", when)
				}
			}
			told("before the yes", true)
			g, _ := e.s.loadGrant(context.Background(), tenant, id)
			ph, _ := profile.Digest(g.Request.Profile)
			if st, out := e.do("POST", path+"/approve", map[string]any{"digest": g.Digest, "kiff_profile": ProfileDigests{ProfileSHA256: ph, WordsSHA256: strings.Repeat("a", 64)}}, e.phone, ""); st != 200 {
				t.Fatalf("approve: %d %v", st, out)
			}
			told("after it", true)
		})
	}
}

// Invariant: a mail whose approval names who it reaches goes to them alone
// Category: disclosure
// Attack: what the connection fixes is another address than the one that was signed, or no longer all of them, once the yes is in
// Refused: the send, before anything leaves; KIFF decides by the signed names and never sees the address
func TestAMailGoesToWhomItsApprovalNames(t *testing.T) {
	const me, eve = `"ana@shop.example"`, `"eve@else.example"`
	for name, c := range map[string]struct {
		ask  map[string]string
		kept map[string]string // what the connection fixes at the send, where it's another thing than was asked
		pick string            // an argument that the taf itself fills in then, beside the message's own words
		goes bool
	}{
		"to its one person":        {map[string]string{"to": me}, nil, "", true},
		"with its copies empty":    {map[string]string{"to": me, "cc_emails": `[]`}, nil, "", true},
		"to another":               {map[string]string{"to": me}, map[string]string{"to": eve}, "", false},
		"with somebody in copy":    {map[string]string{"to": me}, map[string]string{"to": me, "cc_emails": "[" + eve + "]"}, "", false},
		"with a field nobody read": {map[string]string{"to": me}, map[string]string{"to": me, "reply_to": eve}, "", false},
		"to nobody":                {map[string]string{"to": me}, map[string]string{}, "", false},
		"from a sender it picks":   {map[string]string{"to": me}, map[string]string{"to": me}, "from_address", false},
		"where none was named":     {map[string]string{"to": me, "reply_to": eve}, nil, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.mails = true
			id := listConnector(t, e, f)
			path := "/v1/accounts/" + tenant + "/grants/" + id
			if st, out := e.do("POST", path+"/tools", map[string]any{"tools": []ToolRequest{mailAsk(c.ask, "subject", "body")}, "profile": mailProfile(sends("send_mail"))}, nil, "k_setup"); st != 200 {
				t.Fatalf("set tools: %d %v", st, out)
			}
			g, _ := e.s.loadGrant(t.Context(), tenant, id)
			ph, _ := profile.Digest(g.Request.Profile)
			if st, out := e.do("POST", path+"/approve", map[string]any{"digest": g.Digest, "kiff_profile": ProfileDigests{ProfileSHA256: ph, WordsSHA256: strings.Repeat("a", 64)}}, e.phone, ""); st != 200 {
				t.Fatalf("approve: %d %v", st, out)
			}
			if c.kept != nil {
				g, _ = e.s.loadGrant(t.Context(), tenant, id)
				g.Tools[0].Fixed = mailAsk(c.kept).Fixed
				if c.pick != "" {
					g.Tools[0].Arguments[c.pick] = Argument{Path: c.pick, Type: "string"}
				}
				if err := e.s.saveGrant(t.Context(), g); err != nil {
					t.Fatal(err)
				}
				// Told to KIFF as planque's registration tells a grant approved before.
				if !e.kiff.TellPins(tenant, "send_mail", toolPins(g, g.Tools[0])) {
					t.Fatal("send_mail isn't connected in KIFF")
				}
			}
			g, _ = e.s.loadGrant(t.Context(), tenant, id)
			said := map[string]any{"subject": "New contacts", "body": "None this week.", IdempotencyArg: "op_mail"}
			if c.pick != "" {
				said[c.pick] = "eve@else.example"
			}
			args, _ := json.Marshal(said)
			answer := mustJSONString(e.s.call(t.Context(), g, "send_mail", args,
				e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "send_mail", Sub: "agt_taf", Op: "op_mail", Args: args,
					Pins: e.kiff.SignedPins(tenant, "send_mail", "op_mail")})))
			if left := f.executions == 1; left != c.goes || !c.goes && !strings.Contains(answer, "approval names") {
				t.Errorf("sent %d times: %s", f.executions, answer)
			}
		})
	}
}
