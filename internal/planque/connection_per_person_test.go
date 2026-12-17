package planque

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/profile"
)

// 16 Dec, the desk account: the owner signed in at Trello for a card-alerts taf
// and confirmed it on the phone, then went to a lead taf before approving the
// first one's tools. The lead taf was asked to sign in at Trello again, which
// made a second Trello account under the same person, and from then on every
// Trello taf was asked to sign in anew (planque doesn't pick between two
// accounts). A sign-in the owner confirmed is held while its taf's tools wait
// for approval too: it's the owner's own account at the app, checked with the
// provider before it's reused, and the new taf's tools still need their own
// approval.
// Category: authority
// Attack: none; a held, confirmed sign-in not reused, so one person ends with two accounts at one app
// Refused: nothing; the next taf reuses the confirmed sign-in, and nothing of the first taf's moves
func TestASignInConfirmedForATafStillWaitingIsReusedForTheNextTaf(t *testing.T) {
	for _, waiting := range []string{StatusListed, StatusPending} {
		t.Run(waiting, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.authScheme = "OAUTH1"
			f.search, f.searchDescribed = true, true
			ctx := context.Background()
			id := listConnector(t, e, f)
			if waiting == StatusPending {
				setConnectorTools(t, e, id)
			}
			first, _ := e.s.loadGrant(ctx, tenant, id)
			if first.Status != waiting || !first.SignedIn {
				t.Fatalf("the first taf's grant: %s, signed in %v", first.Status, first.SignedIn)
			}
			entry := "/v1/accounts/" + tenant + "/catalog/connector:composio:desk_demo/grants"
			st, out := e.do("POST", entry, map[string]any{"agent": "agt_second", "tools": []string{"DESK_DEMO_SEARCH"}}, nil, "k_setup")
			v, _ := out["grant"].(map[string]any)
			if st != 201 || v["status"] != StatusListed || v["signed_in"] != true {
				t.Fatalf("the next taf on a sign-in still waiting for its tools: %d %v", st, out)
			}
			second, err := e.s.loadGrant(ctx, tenant, v["id"].(string))
			if err != nil || second.Request.Reuse != id || second.Connector.Account != first.Connector.Account || len(second.Request.Tools) != 0 {
				t.Fatalf("the reused grant: %+v (%v)", second, err)
			}
			// Nothing of the first taf's moves: its tools still wait for the owner.
			if after, _ := e.s.loadGrant(ctx, tenant, id); after.Status != waiting || len(after.Request.Tools) != len(first.Request.Tools) {
				t.Fatalf("the first grant changed: %s, %d tools", after.Status, len(after.Request.Tools))
			}
			// The first taf's tools never approved: its grant ends, and the sign-in
			// the next taf uses stays.
			first, _ = e.s.loadGrant(ctx, tenant, id)
			first.HeldUntil = time.Now().Add(-time.Minute)
			if err := e.s.saveGrant(ctx, first); err != nil {
				t.Fatal(err)
			}
			if _, err := e.s.expire(ctx, first); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(f.revoked, first.Connector.Account) {
				t.Fatalf("the shared sign-in was revoked with the first grant: %v", f.revoked)
			}
		})
	}
}

// Only a sign-in still held is reused: one whose tools' day for approval has
// passed is the sweep's to revoke, and the next taf signs in anew.
// Category: authority
// Attack: a lapsed grant's sign-in reused before the sweep reaches it
// Refused: not reused; a new sign-in is asked for
func TestASignInPastItsDayForApprovalIsntReused(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.authScheme = "OAUTH1"
	f.search, f.searchDescribed = true, true
	ctx := context.Background()
	id := listConnector(t, e, f)
	setConnectorTools(t, e, id)
	g, _ := e.s.loadGrant(ctx, tenant, id)
	g.HeldUntil = time.Now().Add(-time.Minute)
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	entry := "/v1/accounts/" + tenant + "/catalog/connector:composio:desk_demo/grants"
	st, out := e.do("POST", entry, map[string]any{"agent": "agt_second", "tools": []string{"DESK_DEMO_SEARCH"}}, nil, "k_setup")
	if v, _ := out["grant"].(map[string]any); st != 201 || v["status"] != StatusPending || v["signed_in"] == true {
		t.Fatalf("a lapsed sign-in reused: %d %v", st, out)
	}
}

// A grant waiting for its tools is reused only for a sign-in the owner
// confirmed on the phone (SignedIn): one signed in at the app but never
// confirmed isn't the owner's yet, whether the next taf asks for the app or
// names the grant to reuse.
// Category: authority
// Attack: a sign-in the owner never confirmed reused for another taf while its grant waits
// Refused: not reused; the app's request asks for a new sign-in, and naming the grant is a 409
func TestAnUnconfirmedSignInWaitingForItsToolsIsntReused(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.authScheme = "OAUTH1"
	f.search, f.searchDescribed = true, true
	ctx := context.Background()
	id := listConnector(t, e, f)
	setConnectorTools(t, e, id)
	g, _ := e.s.loadGrant(ctx, tenant, id)
	if g.Status != StatusPending || g.Connector == nil || g.Connector.Account == "" {
		t.Fatalf("the first taf's grant: %s, %+v", g.Status, g.Connector)
	}
	g.SignedIn = false
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	entry := "/v1/accounts/" + tenant + "/catalog/connector:composio:desk_demo/grants"
	st, out := e.do("POST", entry, map[string]any{"agent": "agt_second", "tools": []string{"DESK_DEMO_SEARCH"}}, nil, "k_setup")
	if v, _ := out["grant"].(map[string]any); st != 201 || v["status"] != StatusPending || v["signed_in"] == true {
		t.Fatalf("an unconfirmed sign-in reused: %d %v", st, out)
	}
	st, out = e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_third", "tools": []any{}}, nil, "k_setup")
	if msg, _ := out["error"].(string); st != 409 || !strings.Contains(msg, "isn't connected now") {
		t.Fatalf("an unconfirmed sign-in reused by name: %d %v", st, out)
	}
}

// An app whose sign-in carries no scopes (Trello's OAuth 1, an API key) has
// one access: the account's. A usual-access sign-in there covers a write as
// the new sign-in would, so asking again only makes the owner a second account
// at the app. A vendor's refusal for too little access still ends its reuse
// for writes; an app with scopes keeps the 20 Nov rule
// (TestAUsualAccessSignInIsntReusedForAToolThatWrites).
// Category: authority
// Attack: none; a second sign-in asked for access the first already has
// Refused: nothing on a scopeless app; a write after a scopes refusal is asked anew
func TestAUsualAccessSignInWithoutScopesIsReusedForAWrite(t *testing.T) {
	for _, scheme := range []string{"OAUTH1", "API_KEY"} {
		t.Run(scheme, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.authScheme = scheme
			ctx := context.Background()
			first := connectConnector(t, e, f)
			if c := first.Request.Connector; !c.UsualAccess || c.AuthScheme != scheme {
				t.Fatalf("the held sign-in: usual access %v, scheme %q", c.UsualAccess, c.AuthScheme)
			}
			entry := "/v1/accounts/" + tenant + "/catalog/connector:composio:desk_demo/grants"
			st, out := e.do("POST", entry, map[string]any{"agent": "agt_reply", "tools": []string{"DESK_DEMO_REPLY"}}, nil, "k_setup")
			if v, _ := out["grant"].(map[string]any); st != 201 || v["status"] != StatusListed || v["signed_in"] != true {
				t.Fatalf("a write on a scopeless usual-access sign-in: %d %v", st, out)
			}
			held, _ := e.s.loadGrant(ctx, tenant, first.ID)
			held.Connector.ScopesRefused = true
			if err := e.s.saveGrant(ctx, held); err != nil {
				t.Fatal(err)
			}
			st, out = e.do("POST", entry, map[string]any{"agent": "agt_reply_2", "tools": []string{"DESK_DEMO_REPLY"}, "reuse_grant": first.ID}, nil, "k_setup")
			if v, _ := out["grant"].(map[string]any); st != 201 || v["status"] != StatusPending || v["signed_in"] == true {
				t.Fatalf("a write after the vendor refused for too little access: %d %v", st, out)
			}
		})
	}
}

// An unknown scheme is read as one with scopes: a grant made before planque
// kept the scheme is held to the 20 Nov rule.
// Category: authority
// Attack: a usual-access sign-in with no scheme recorded reused for a write
// Refused: not reused for the write
func TestAUsualAccessSignInWithNoSchemeKeptIsntReusedForAWrite(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.authScheme = "OAUTH1"
	ctx := context.Background()
	first := connectConnector(t, e, f)
	held, _ := e.s.loadGrant(ctx, tenant, first.ID)
	held.Request.Connector.AuthScheme = ""
	if err := e.s.saveGrant(ctx, held); err != nil {
		t.Fatal(err)
	}
	entry := "/v1/accounts/" + tenant + "/catalog/connector:composio:desk_demo/grants"
	st, out := e.do("POST", entry, map[string]any{"agent": "agt_reply", "tools": []string{"DESK_DEMO_REPLY"}}, nil, "k_setup")
	if v, _ := out["grant"].(map[string]any); st != 201 || v["status"] != StatusPending || v["signed_in"] == true {
		t.Fatalf("a write on a usual-access sign-in with no scheme kept: %d %v", st, out)
	}
}

// setConnectorTools sets a listed connector grant's tools, as
// connectConnectorWith does, and leaves them waiting for the owner.
func setConnectorTools(t *testing.T, e *env, id string) {
	t.Helper()
	path := "/v1/accounts/" + tenant + "/grants/" + id
	st, catalog := e.do("GET", path+"/catalog", nil, nil, "k_setup")
	if st != 200 {
		t.Fatalf("tool catalog: %d %v", st, catalog)
	}
	alias := catalog["tools"].([]any)[0].(map[string]any)["name"].(string)
	p := profile.Profile{V: profile.Version, Vendor: "Support desk", Transport: "rest", Pin: profile.Pin{Kind: "none"}, Source: "drafted", Operations: []profile.Operation{{Tool: "reply_ticket", Title: "Reply to a ticket", Kind: "write", Effect: profile.EffectSends, Shape: "single", Resource: &profile.Resource{Arg: "ticket", Noun: "ticket", Outside: new(true)}, RequiredArguments: []string{"ticket", "text"}}}}
	if st, out := e.do("POST", path+"/tools", map[string]any{"tools": []ToolRequest{{Tool: alias, Title: "Reply ticket", Name: "reply_ticket"}}, "profile": p}, nil, "k_setup"); st != 200 {
		t.Fatalf("set tools: %d %v", st, out)
	}
}

// 16 Dec, the desk account: a lead taf reused the Trello sign-in a card taf
// made, and Coach's setup read of the boards (setup_reads on the request)
// was dropped with no word: the reused grant carried no Setup read, so KIFF
// had no Card for it and refused the read (no_mandate_issued). A reuse keeps
// the Setup reads asked with it, each one the app lists as a read, and the
// owner's approval of the new taf's tools issues them, with that one
// fingerprint: nothing issues them before it.
// Category: authority
// Attack: none; Setup's reads on a reused sign-in dropped, so Coach can't read before it drafts
// Refused: nothing before the owner's approval; a read the app doesn't list is refused with a word
func TestAReusedSignInKeepsTheSetupReadsAskedWithIt(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.authScheme = "OAUTH1"
	f.search, f.searchDescribed = true, true
	ctx := context.Background()
	first := listConnector(t, e, f)
	entry := "/v1/accounts/" + tenant + "/catalog/connector:composio:desk_demo/grants"

	// A read the app doesn't list is refused, never kept and never dropped.
	st, out := e.do("POST", entry, map[string]any{"agent": "agt_leads", "agent_name": "Leads", "setup_reads": []string{"DESK_DEMO_NO_SUCH_READ"}}, nil, "k_setup")
	if msg, _ := out["error"].(string); st != 400 || !strings.Contains(msg, "DESK_DEMO_NO_SUCH_READ") {
		t.Fatalf("a setup read the app doesn't list: %d %v", st, out)
	}

	// So is one it lists that isn't a read.
	st, out = e.do("POST", entry, map[string]any{"agent": "agt_leads", "agent_name": "Leads", "setup_reads": []string{"DESK_DEMO_REPLY"}}, nil, "k_setup")
	if msg, _ := out["error"].(string); st != 400 || !strings.Contains(msg, "DESK_DEMO_REPLY") {
		t.Fatalf("a setup read that writes: %d %v", st, out)
	}

	st, out = e.do("POST", entry, map[string]any{"agent": "agt_leads", "agent_name": "Leads", "setup_reads": []string{"desk_demo_search"}}, nil, "k_setup")
	v, _ := out["grant"].(map[string]any)
	if st != 201 || v["signed_in"] != true {
		t.Fatalf("the reuse with a setup read: %d %v", st, out)
	}
	id := v["id"].(string)
	g, _ := e.s.loadGrant(ctx, tenant, id)
	if g.Request.Reuse != first || !slices.Equal(g.Request.SetupReads, []string{"DESK_DEMO_SEARCH"}) {
		t.Fatalf("the reused grant: reuse %q, setup reads %v", g.Request.Reuse, g.Request.SetupReads)
	}

	// The new taf's tools: its write alone leaves the kept read out, refused with its name.
	path := "/v1/accounts/" + tenant + "/grants/" + id
	if st, catalog := e.do("GET", path+"/catalog", nil, nil, "k_setup"); st != 200 {
		t.Fatalf("catalog: %d %v", st, catalog)
	}
	reply := connector.Tool{Toolkit: "desk_demo", Slug: "DESK_DEMO_REPLY"}.Alias()
	search := connector.Tool{Toolkit: "desk_demo", Slug: "DESK_DEMO_SEARCH"}.Alias()
	write := profile.Operation{Tool: "reply_ticket", Title: "Reply to a ticket", Kind: "write", Effect: profile.EffectSends, Shape: "single", Resource: &profile.Resource{Arg: "ticket", Noun: "ticket", Outside: new(true)}, RequiredArguments: []string{"ticket", "text"}}
	p := profile.Profile{V: profile.Version, Vendor: "Support desk", Transport: "rest", Pin: profile.Pin{Kind: "none"}, Source: "drafted", Operations: []profile.Operation{write}}
	st, out = e.do("POST", path+"/tools", map[string]any{"tools": []ToolRequest{{Tool: reply, Title: "Reply ticket", Name: "reply_ticket"}}, "profile": p}, nil, "k_setup")
	if msg, _ := out["error"].(string); st != 400 || out["code"] != refSetupReadsLeftOut || !strings.Contains(msg, "DESK_DEMO_SEARCH") {
		t.Fatalf("the taf's tools without the kept read: %d %v", st, out)
	}
	// With it, but described as a write in the taf's profile: the profile decides a tool's read_only, so a kept read the
	// profile makes a write is refused, never approved as one of Setup's reads.
	tools := []ToolRequest{{Tool: reply, Title: "Reply ticket", Name: "reply_ticket"}, {Tool: search, Title: "Search tickets", Name: "search_tickets", ReadOnly: true}}
	asWrite := p
	asWrite.Operations = append(slices.Clone(p.Operations), profile.Operation{Tool: "search_tickets", Title: "Search tickets", Kind: "write", Effect: profile.EffectSends, Shape: "single", Resource: &profile.Resource{Arg: "ticket", Noun: "ticket", Outside: new(true)}, RequiredArguments: []string{"ticket"}})
	st, out = e.do("POST", path+"/tools", map[string]any{"tools": tools, "profile": asWrite}, nil, "k_setup")
	if msg, _ := out["error"].(string); st != 400 || out["code"] != refSetupReadsNotRead || !strings.Contains(msg, "search_tickets") {
		t.Fatalf("a kept Setup read the profile makes a write: %d %v", st, out)
	}
	if g, _ := e.s.loadGrant(ctx, tenant, id); len(g.Request.Tools) != 0 {
		t.Fatalf("a refused tools request left tools on the grant: %+v", g.Request.Tools)
	}
	// As Coach names it, a read: the owner approves both on one sheet.
	p.Operations = append(p.Operations, profile.Operation{Tool: "search_tickets", Title: "Search tickets", Kind: "read", Shape: "single"})
	if st, out := e.do("POST", path+"/tools", map[string]any{"tools": tools, "profile": p}, nil, "k_setup"); st != 200 {
		t.Fatalf("set tools: %d %v", st, out)
	}
	g, _ = e.s.loadGrant(ctx, tenant, id)
	read := slices.IndexFunc(g.Request.Tools, func(t ToolRequest) bool { return t.SetupReads })
	if len(g.Request.Tools) != 2 || read < 0 || !g.Request.Tools[read].ReadOnly || g.Request.Tools[read].Tool != search {
		t.Fatalf("the tools the owner approves: %+v", g.Request.Tools)
	}
	if slices.ContainsFunc(e.kiff.SetupReads, func(r kiff.SetupReads) bool { return r.Grant == id }) {
		t.Fatalf("Setup's read Card asked before the owner approved: %+v", e.kiff.SetupReads)
	}
	ph, _ := profile.Digest(g.Request.Profile)
	st, out = e.do("POST", path+"/approve", map[string]any{"digest": g.Digest, "kiff_profile": ProfileDigests{ProfileSHA256: ph, WordsSHA256: strings.Repeat("a", 64)}}, e.phone, "")
	if st != 200 || out["status"] != StatusConnected {
		t.Fatalf("approve: %d %v", st, out)
	}
	i := slices.IndexFunc(e.kiff.SetupReads, func(r kiff.SetupReads) bool { return r.Grant == id })
	if i < 0 || !slices.Equal(e.kiff.SetupReads[i].Tools, []string{g.Request.Tools[read].Name}) || e.kiff.SetupReads[i].Approval.Signature == "" {
		t.Fatalf("Setup's read Card for the reused grant: %+v", e.kiff.SetupReads)
	}
}
