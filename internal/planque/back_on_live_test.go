package planque

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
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
	links := f.links
	if st, out := approveWith(v["digest"], e.phone); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("their yes: %d %v", st, out)
	}
	g, _ = e.s.loadGrant(ctx, tenant, first.ID)
	if g.Connector.Account != "account_demo_live" || g.Request.Connector.Account != "account_demo_live" || f.links != links || len(g.Tools) == 0 || len(g.Tools) != len(first.Tools) {
		t.Fatalf("taken up: on %s (%s), %d new links, %d tools of %d", g.Connector.Account, g.Request.Connector.Account, f.links-links, len(g.Tools), len(first.Tools))
	}
	if !slices.Contains(f.revoked, old) {
		t.Fatalf("the sign-in it was signed out of stays at the provider: %v", f.revoked)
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
