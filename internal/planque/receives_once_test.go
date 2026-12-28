package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/profile"
)

const theirMail = "ana@home.example"

// asksForTheirs asks, on id, for a mail tool fixed to theirMail, which its person wrote and called theirs.
func asksForTheirs(e *env, id string) (int, map[string]any) {
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{
		"tools":   []ToolRequest{mailAsk(map[string]string{"to": `"` + theirMail + `"`}, "subject", "body")},
		"profile": mailProfile(sends("send_mail")), "person_wrote": []string{theirMail}, "theirs": theirMail}, nil, "k_setup")
}

func receivesAt(t *testing.T, e *env, id string) string {
	t.Helper()
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	return g.ReceivesAt
}

// Invariant: an address that a person said is theirs is known at their next taf on that sign-in, once they signed a tool fixed to it
// Category: truth
// Attack: the agent calls an address theirs, and it's known before its person saw it on what they approve, or once they had it forgotten
// Refused: it's known from their approval on, on each connection on that sign-in and on no other, until they have it forgotten
func TestAnAddressGivenOnceIsKnownAtTheNextTaf(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.mails, f.accountName = true, signedInAs
	ctx := context.Background()
	id := listConnector(t, e, f)
	g, _ := e.s.loadGrant(ctx, tenant, id)
	beside := siblingOf(t, e, g, "grt_beside", "The same sign-in's other taf")
	const colleagues = "bo@home.example"
	other := siblingOf(t, e, g, "grt_other", "A colleague's taf, on their own sign-in")
	other.Connector.Account, other.Request.Connector.Account = "another_account", "another_account"
	other.SignedInBy, other.ReceivesAt = "bo", colleagues
	if err := e.s.saveGrant(ctx, other); err != nil {
		t.Fatal(err)
	}
	st, out := asksForTheirs(e, id)
	if st != 200 {
		t.Fatalf("asked: %d %v", st, out)
	}
	if at := receivesAt(t, e, id); at != "" {
		t.Fatalf("known before anybody signed: %q", at)
	}
	path := "/v1/accounts/" + tenant + "/grants/"
	g, _ = e.s.loadGrant(ctx, tenant, id)
	ph, err := profile.Digest(g.Request.Profile)
	if err != nil {
		t.Fatal(err)
	}
	signs := map[string]any{"digest": g.Digest, "kiff_profile": ProfileDigests{ProfileSHA256: ph, WordsSHA256: strings.Repeat("a", 64)}}
	if st, out = e.do("POST", path+id+"/approve", signs, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("approved: %d %v", st, out)
	}
	for at, want := range map[string]string{id: theirMail, beside.ID: theirMail, other.ID: colleagues} {
		if got := receivesAt(t, e, at); got != want {
			t.Errorf("%s receives at %q, want %q", at, got, want)
		}
	}

	// The next taf is told of it, and may be fixed to it with nothing written in its own chat.
	st, out = e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_next", "agent_name": "Weekly list", "tools": []any{}}, nil, "k_setup")
	if st != 201 || out["mailbox"] != theirMail || out["account_name"] != signedInAs {
		t.Fatalf("the next taf: %d mailbox %v, account_name %v", st, out["mailbox"], out["account_name"])
	}
	next := out["id"].(string)
	if st, out = setMail(e, next, mailAsk(map[string]string{"to": `"` + theirMail + `"`}, "subject", "body"), []string{}); st != 200 {
		t.Fatalf("fixed to the known address: %d %v", st, out)
	}
	g, _ = e.s.loadGrant(ctx, tenant, next)
	if only := onlyOf(t, e, next, g.Request.Tools[0].Name); !slices.Equal(only, []string{theirMail}) {
		t.Errorf("what they approve next says that it reaches %q", only)
	}

	// Forgotten: on each connection on the sign-in, and what they approved stays.
	for _, key := range []string{"k_taf", "k_connector", "k_other"} { // the taf itself, a key that's nobody's, another account's
		if st, _ = e.do("DELETE", path+next+"/receives-at", nil, nil, key); st != 403 || receivesAt(t, e, next) != theirMail {
			t.Errorf("%s had it forgotten: %d", key, st)
		}
	}
	if st, _ = e.do("DELETE", path+next+"/receives-at", nil, nil, "k_setup"); st != 204 {
		t.Fatalf("forgotten: %d", st)
	}
	for _, at := range []string{id, beside.ID, next} {
		if got := receivesAt(t, e, at); got != "" {
			t.Errorf("%s still receives at %q", at, got)
		}
	}
	if got := receivesAt(t, e, other.ID); got != colleagues {
		t.Errorf("a colleague's sign-in receives at %q, want %q as before", got, colleagues)
	}
	if g, _ = e.s.loadGrant(ctx, tenant, id); g.Status != StatusConnected || len(g.Tools) != 1 {
		t.Errorf("forgetting an address touched what was approved: %s, %d tools", g.Status, len(g.Tools))
	}
}

// Invariant: a connection that ended keeps no address that its person said is theirs, however it ended
// Category: disclosure
// Attack: a person disconnects an app, or its taf ends, and the address they gave stays on its record
// Refused: it's gone in the write that ends the connection, and with the last one nothing of it is left
func TestAConnectionThatEndedForgetsTheirAddress(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.mails, f.accountName = true, signedInAs
	ctx := context.Background()
	id := listConnector(t, e, f)
	g, _ := e.s.loadGrant(ctx, tenant, id)
	g.Status, g.ReceivesAt, g.SaidTheirs = StatusConnected, theirMail, theirMail
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	beside, failing := siblingOf(t, e, g, "grt_beside", "The sign-in's other taf"), siblingOf(t, e, g, "grt_failing", "One that fails")
	beside.Request.Agent = "agt_beside"
	if err := e.s.saveGrant(ctx, beside); err != nil {
		t.Fatal(err)
	}
	forgot := func(id, status string) {
		t.Helper()
		if g, _ := e.s.loadGrant(ctx, tenant, id); g.Status != status || g.ReceivesAt != "" || g.SaidTheirs != "" {
			t.Errorf("%s is %s, and keeps %q and %q", id, g.Status, g.ReceivesAt, g.SaidTheirs)
		}
	}

	// Its person disconnects one: that one forgets, and the other goes on serving its taf.
	if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+id, nil, e.phone, ""); st != 200 || out["status"] != StatusDisconnected {
		t.Fatalf("disconnected: %d %v", st, out)
	}
	forgot(id, StatusDisconnected)
	if at := receivesAt(t, e, beside.ID); at != theirMail {
		t.Fatalf("the other connection receives at %q, want %q while it stands", at, theirMail)
	}

	// The other ends with its taf, and a third by a failure.
	e.kiff.Keys["s_owner"] = kiff.Me{TenantID: tenant, Capabilities: []string{"read", "tools.connect", "cards.manage"}}
	if st, out := e.endAgent(tenant, "agt_beside", "s_owner", ""); st != 200 {
		t.Fatalf("ended with its taf: %d %v", st, out)
	}
	forgot(beside.ID, StatusDisconnected)
	failing.Status = StatusFailed
	if err := e.s.saveGrant(ctx, failing); err != nil {
		t.Fatal(err)
	}
	forgot(failing.ID, StatusFailed)
}

// Invariant: only the person whose sign-in it is says where their mail arrives, by a tool they approved that's fixed there
// Category: disclosure
// Attack: somebody else's approval, or one over a tool that may write to anyone, makes an address theirs
// Refused: nothing is kept, on this connection or on another one
func TestWhereTheirMailArrivesIsTheirsToSign(t *testing.T) {
	fixed := map[string]string{"to": `"` + theirMail + `"`}
	for name, c := range map[string]struct {
		by    string
		fixed map[string]string
		said  string
		want  string
	}{
		"signed by them, fixed to it":          {"ana", fixed, theirMail, theirMail},
		"written in other capitals":            {"ana", map[string]string{"to": `"Ana@Home.example"`}, theirMail, theirMail},
		"a later one takes the place":          {"ana", map[string]string{"to": `"ana@new.example"`}, "ana@new.example", "ana@new.example"},
		"signed by somebody else":              {"bo", fixed, theirMail, "before@home.example"},
		"nobody known signed":                  {"", fixed, theirMail, "before@home.example"},
		"open to anyone":                       {"ana", nil, theirMail, "before@home.example"},
		"fixed to somebody else":               {"ana", map[string]string{"to": `"eve@else.example"`}, theirMail, "before@home.example"},
		"in the message's words alone":         {"ana", map[string]string{"body": `"` + theirMail + `"`}, theirMail, "before@home.example"},
		"nothing said of whose the address is": {"ana", fixed, "", "before@home.example"},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.mails, f.accountName = true, signedInAs
			g, err := e.s.loadGrant(context.Background(), tenant, listConnector(t, e, f))
			if err != nil {
				t.Fatal(err)
			}
			g.ReceivesAt = "before@home.example"
			beside := siblingOf(t, e, g, "grt_beside", "The same sign-in's other taf")
			g.SignedInBy, g.Approval, g.SaidTheirs = "ana", &Approval{Subject: c.by}, c.said
			g.Request.Tools = []ToolRequest{mailAsk(c.fixed, "subject")}
			e.s.keepWhereTheirMailArrives(context.Background(), g)
			if there := receivesAt(t, e, beside.ID); g.ReceivesAt != c.want || there != c.want {
				t.Errorf("kept %q here and %q beside it, want %q", g.ReceivesAt, there, c.want)
			}
			if g.SaidTheirs != "" {
				t.Errorf("%q still waits for an approval", g.SaidTheirs)
			}
		})
	}
}

// Invariant: an address is called the person's own only where they wrote or picked it
// Category: truth
// Attack: the agent calls the sign-in's name, or an address from a mail, the person's own
// Refused: the request, with no address in the answer, and nothing waits to be kept
func TestAnAddressCalledTheirsWasSaid(t *testing.T) {
	for name, c := range map[string]struct {
		theirs string
		wrote  []string
		ok     bool
	}{
		"written":                         {theirMail, []string{theirMail}, true},
		"the sign-in's name, never said":  {signedInAs, []string{theirMail}, false},
		"an address dressed up as a name": {"Ana <" + theirMail + ">", []string{theirMail}, false},
		"nobody said any":                 {theirMail, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.mails, f.accountName = true, signedInAs
			id := listConnector(t, e, f)
			body := map[string]any{"tools": []ToolRequest{mailAsk(nil, "subject", "body", "to")}, "profile": mailProfile(sends("send_mail")), "theirs": c.theirs}
			if c.wrote != nil {
				body["person_wrote"] = c.wrote
			}
			st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", body, nil, "k_setup")
			if c.ok {
				if st != 200 {
					t.Fatalf("refused: %d %v", st, out)
				}
				return
			}
			if st != 400 || out["code"] != refRecipientNotSaid || out["field"] != "theirs" {
				t.Fatalf("got %d %v", st, out)
			}
			if all, _ := json.Marshal(out); bytes.ContainsRune(all, '@') {
				t.Errorf("the refusal has an address in it, and its words are logged: %s", all)
			}
		})
	}
}
