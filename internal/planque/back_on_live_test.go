package planque

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// Invariant: a yes on a managed connection its app signed out takes up the person's own live sign-in at the same account,
// in place of a new one, only where its words said so and that person says it; nothing more is granted
// Category: authority
// Attack: a colleague's sign-in taken up; one of two accounts picked; a yes over the request alone, or by somebody else,
// moving a connection onto another person's sign-in; a sign-in the app no longer takes
// Refused: each of those reads and goes as a new sign-in, or is refused, and nothing changes
func TestAYesOnASignedOutConnectionTakesUpTheLiveSignIn(t *testing.T) {
	e, f := newConnectorFixture(t)
	e.s.DigestV2 = true
	ctx := context.Background()
	first := connectConnector(t, e, f)
	live := siblingOf(t, e, first, "grt_live", "Win-back offers")
	live.Connector.Account, live.Request.Connector.Account = "account_demo_live", "account_demo_live"
	if err := e.s.saveGrant(ctx, live); err != nil {
		t.Fatal(err)
	}
	old := first.Connector.Account
	signOut401(t, e, f, first)
	f.executeBody = ""
	path := "/v1/accounts/" + tenant + "/grants/" + first.ID
	view := func() map[string]any {
		t.Helper()
		_, v := e.do("GET", path, nil, nil, "k_setup")
		return v
	}
	back := fmt.Sprintf(words.Approve("en").BackOnLiveF, live.Connector.AccountName)
	v := view()
	if text, _ := v["text"].(string); !strings.Contains(text, back) || !strings.HasPrefix(text, fmt.Sprintf(words.Approve("en").SignedOutF, vendorName(first))) {
		t.Fatalf("the words: %q", v["text"])
	}
	// A phone asked by a computer reads that yes by its words' digest, as one row of the list, and sees the same words.
	sum, _ := v["digest"].(string)
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants?grant="+first.ID+"&digest="+url.QueryEscape(sum), nil, e.phone, ""); st != 200 {
		t.Fatalf("the phone's read by the digest: %d %v", st, out)
	} else if rows, _ := out["grants"].([]any); len(rows) != 1 {
		t.Fatalf("the phone's read by the digest: %v", out)
	} else if row, _ := rows[0].(map[string]any); !strings.Contains(fmt.Sprint(row["text"]), back) || row["digest"] != sum {
		t.Fatalf("the phone reads: %q, %v", row["text"], row["digest"])
	}
	approveWith := func(digest any, p *fakes.Phone) (int, map[string]any) {
		g, _ := e.s.loadGrant(ctx, tenant, first.ID)
		body := reapprove(g)
		body["digest"] = digest
		return e.do("POST", path+"/approve", body, p, "")
	}
	// A yes over the request alone never takes a sign-in up.
	g, _ := e.s.loadGrant(ctx, tenant, first.ID)
	if st, _ := approveWith(g.Digest, e.phone); st < 400 {
		t.Fatalf("a yes over the request alone: %d", st)
	}
	// Somebody else's yes over those words doesn't move it onto this person's sign-in.
	colleague := e.device("dev_cy")
	d := e.kiff.Devices["dev_cy"]
	d.Subject = "cy"
	e.kiff.Devices["dev_cy"] = d
	if st, out := approveWith(v["digest"], colleague); st != 403 || out["code"] != CodeNotTheirSignIn {
		t.Fatalf("a colleague's yes: %d %v", st, out)
	}
	if g, _ := e.s.loadGrant(ctx, tenant, first.ID); g.Status != StatusNeedsReconnect || g.Connector.Account == "account_demo_live" {
		t.Fatalf("after the refusals: %s on %s", g.Status, g.Connector.Account)
	}
	// Signed out at an older stamp, as through the pass of this version: taken up, it's told to KIFF at once.
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(first.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	links, revoked := f.links, len(f.revoked)
	if st, out := approveWith(v["digest"], e.phone); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("their yes: %d %v", st, out)
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(first.ID), &rec); err != nil || rec.Version != kiffRegistration {
		t.Fatalf("taken up, KIFF wasn't told: %+v %v", rec, err)
	}
	g, _ = e.s.loadGrant(ctx, tenant, first.ID)
	if g.Connector.Account != "account_demo_live" || g.Request.Connector.Account != "account_demo_live" || f.links != links || len(g.Tools) == 0 || len(g.Tools) != len(first.Tools) {
		t.Fatalf("taken up: on %s (%s), %d new links, %d tools of %d", g.Connector.Account, g.Request.Connector.Account, f.links-links, len(g.Tools), len(first.Tools))
	}
	// Ending the old sign-in would end the live one with it, and every connection on it: nothing is ended.
	if len(f.revoked) != revoked || slices.Contains(f.revoked, old) {
		t.Fatalf("the yes ended a sign-in on the account it takes up (%s): %v", old, f.revoked)
	}
}

// Where nothing can be taken up, the words say a new sign-in, and the yes opens one: a colleague's sign-in, the person's two
// accounts at the app, or none.
func TestASignedOutConnectionTakesUpNothingThatIsntOnlyTheirs(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(o *Grant)
		two  bool
	}{
		{"a colleague's sign-in", func(o *Grant) { o.SignedInBy = "cy" }, false},
		{"two accounts at the app", func(o *Grant) {}, true},
		{"one signed out too", func(o *Grant) { o.Status = StatusNeedsReconnect }, false},
		{"one the vendor refused a call for too little access", func(o *Grant) { o.Connector.ScopesRefused = true }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			e.s.DigestV2 = true
			ctx := context.Background()
			first := connectConnector(t, e, f)
			o := siblingOf(t, e, first, "grt_live", "Win-back offers")
			o.Connector.Account, o.Request.Connector.Account = "account_demo_live", "account_demo_live"
			c.set(o)
			if err := e.s.saveGrant(ctx, o); err != nil {
				t.Fatal(err)
			}
			if c.two {
				other := siblingOf(t, e, first, "grt_other", "Another account")
				other.Connector.Account, other.Connector.AccountName = "account_demo_other", "other@example.com"
				if err := e.s.saveGrant(ctx, other); err != nil {
					t.Fatal(err)
				}
			}
			signOut401(t, e, f, first)
			f.executeBody = ""
			g, _ := e.s.loadGrant(ctx, tenant, first.ID)
			if live := e.s.liveSignInFor(ctx, g); live != nil {
				t.Fatalf("took up %s", live.ID)
			}
			_, v := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+first.ID, nil, nil, "k_setup")
			if text, _ := v["text"].(string); strings.Contains(text, "other tafs use") {
				t.Fatalf("the words say it goes back on a live sign-in: %q", text)
			}
		})
	}
}

// The owner's list asks the provider nothing for a signed-out row: whether its yes takes up a live sign-in is looked for
// where that one connection is read or approved. A yes over the list's words, which say a new sign-in, opens one.
func TestTheOwnersListAsksNothingForASignedOutRow(t *testing.T) {
	e, f := newConnectorFixture(t)
	e.s.DigestV2 = true
	ctx := context.Background()
	first := connectConnector(t, e, f)
	live := siblingOf(t, e, first, "grt_live", "Win-back offers")
	live.Connector.Account, live.Request.Connector.Account = "account_demo_live", "account_demo_live"
	if err := e.s.saveGrant(ctx, live); err != nil {
		t.Fatal(err)
	}
	n := 0
	list := func() (int, map[string]any) {
		t.Helper()
		n++
		at := time.Duration(n) * time.Second
		e.phone.Now = func() time.Time { return time.Now().Add(at) }
		return e.do("GET", "/v1/accounts/"+tenant+"/grants", nil, e.phone, "")
	}
	// What the list reads of the provider with every row connected: a signed-out row adds nothing to it.
	reads := f.accountReads
	list()
	baseline := f.accountReads - reads
	signOut401(t, e, f, first)
	back := fmt.Sprintf(words.Approve("en").BackOnLiveF, live.Connector.AccountName)
	reads = f.accountReads
	st, out := list()
	if st != 200 {
		t.Fatalf("the list: %d %v", st, out)
	}
	var row map[string]any
	for _, x := range out["grants"].([]any) {
		if m, _ := x.(map[string]any); m["id"] == first.ID {
			row = m
		}
	}
	if row == nil || f.accountReads-reads > baseline {
		t.Fatalf("the list asked the provider %d times, %d with every row connected (row found: %v)", f.accountReads-reads, baseline, row != nil)
	}
	if text, _ := row["text"].(string); strings.Contains(text, back) {
		t.Fatalf("the list's row says it goes back on a live sign-in: %q", text)
	}
	// Read alone, it's looked for.
	_, v := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+first.ID, nil, nil, "k_setup")
	if text, _ := v["text"].(string); !strings.Contains(text, back) || f.accountReads == reads {
		t.Fatalf("read alone: %q, %d reads", text, f.accountReads-reads)
	}
	// A yes over the list's words is a new sign-in, as they said.
	g, _ := e.s.loadGrant(ctx, tenant, first.ID)
	body := reapprove(g)
	body["digest"] = row["digest"]
	links := f.links
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+first.ID+"/approve", body, e.phone, ""); st >= 400 || f.links == links {
		t.Fatalf("a yes over the list's words: %d %v, %d new links", st, out, f.links-links)
	}
	if g, _ := e.s.loadGrant(ctx, tenant, first.ID); g.Connector.Account == "account_demo_live" {
		t.Fatalf("taken up from words that said a new sign-in")
	}
}
