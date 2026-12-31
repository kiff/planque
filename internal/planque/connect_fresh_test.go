package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// siblingOf saves a copy of g as another taf's connection on the same
// provider account, as a held sign-in's second connection is.
func siblingOf(t *testing.T, e *env, g *Grant, id, agent string) *Grant {
	t.Helper()
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	var c Grant
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	c.ID, c.Request.Grant, c.Request.AgentName, c.ver = id, id, agent, 0
	if err := e.s.saveGrant(context.Background(), &c); err != nil {
		t.Fatal(err)
	}
	return &c
}

func connectFresh(t *testing.T, e *env, f *connectorFixture, g *Grant) (int, map[string]any) {
	t.Helper()
	return connectFreshWith(t, e, g, "")
}

// connectFreshWith is a fresh yes that signs, when listed isn't "", the hash of the list the phone drew.
func connectFreshWith(t *testing.T, e *env, g *Grant, listed string) (int, map[string]any) {
	t.Helper()
	e.at(time.Minute) // a new signature, later, on both clocks
	e.phone.Now = func() time.Time { return time.Now().Add(time.Minute) }
	body := reapprove(g)
	if listed != "" {
		body["with_sha256"] = listed
	}
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/connect-fresh", body, e.phone, "")
}

// phonesHash is the hash a phone works out of the list it drew, as the shared file says it, written here and not taken
// from planque's own.
func phonesHash(moves []any) string {
	h := sha256.New()
	for _, m := range moves {
		h.Write([]byte(m.(map[string]any)["id"].(string) + "\t" + m.(map[string]any)["taf"].(string) + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func idsOf(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

// One fresh sign-in brings back every signed-out connection that was on the
// dead provider account, each with its own tools and Card as they were; a
// connection on another account is left alone; the same confirmation twice
// moves nothing again.
// Category: authority
// Attack: a fresh sign-in that reaches a connection on another provider account, or is replayed
// Refused: only the signed-out connections on the old account move; a replayed confirm is 409
func TestAFreshSignInBringsBackEveryConnectionOnTheOldAccount(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	e.tafName = "Refund requests"
	f.distinct, f.noName = true, true
	first := connectConnector(t, e, f)
	if first.Connector.AccountName != "" {
		t.Fatalf("named %q", first.Connector.AccountName)
	}
	declared, _ := e.kiff.Connection(tenant, "reply_ticket")
	second := siblingOf(t, e, first, "grt_second", "Win-back offers")
	other := siblingOf(t, e, first, "grt_other", "Another account's taf")
	other.Connector.Account, other.Request.Connector.Account = "another_account", "another_account"
	if err := e.s.saveGrant(ctx, other); err != nil {
		t.Fatal(err)
	}
	// A signed-out connection on the same account of another toolkit is left
	// alone too: only the same app comes back with the sign-in.
	otherApp := siblingOf(t, e, first, "grt_otherapp", "Another app's taf")
	otherApp.Request.Connector.Toolkit = "another_toolkit"
	if err := e.s.saveGrant(ctx, otherApp); err != nil {
		t.Fatal(err)
	}
	signOut401(t, e, f, first)
	// The other account's connection is signed out too, by its own account.
	other, _ = e.s.loadGrant(ctx, tenant, other.ID)
	other.Status = StatusNeedsReconnect
	if err := e.s.saveGrant(ctx, other); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.ID, second.ID} {
		if g, _ := e.s.loadGrant(ctx, tenant, id); g.Status != StatusNeedsReconnect {
			t.Fatalf("%s after the 401: %s", id, g.Status)
		}
	}
	g, _ := e.s.loadGrant(ctx, tenant, first.ID)
	_, view := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+first.ID, nil, nil, "k_setup")
	if view["reconnect"] != "fresh" {
		t.Fatalf("a connection with no name kept reads reconnect %v", view["reconnect"])
	}
	// Sign in again, the old way, can't work for it.
	f.noName = false
	path := "/v1/accounts/" + tenant + "/grants/" + first.ID
	if st, out := e.do("POST", path+"/approve", reapprove(g), e.phone, ""); st != 409 || out["sign_in_url"] != nil {
		t.Fatalf("sign in again with no name kept: %d %v", st, out)
	}
	st, out := connectFresh(t, e, f, g)
	if st != 200 || out["sign_in_url"] == nil {
		t.Fatalf("connect fresh: %d %v", st, out)
	}
	code := e.signIn(f.callback + "&status=ACTIVE")
	st, out = e.do("POST", path+"/confirm", map[string]string{"confirm": code}, e.phone, "")
	if st != 200 || out["status"] != StatusConnected {
		t.Fatalf("confirm: %d %v", st, out)
	}
	if got := idsOf(out["grants"]); !slices.Equal(got, []string{first.ID, second.ID}) {
		t.Fatalf("the connections brought back: %v", got)
	}
	for _, id := range []string{first.ID, second.ID} {
		g, _ := e.s.loadGrant(ctx, tenant, id)
		if g.Status != StatusConnected || g.Connector.Account == first.Connector.Account || g.Request.Connector.Account != g.Connector.Account ||
			len(g.Tools) != len(first.Tools) || g.Connector.AccountName == "" || g.Reconnect || g.FreshFrom != "" {
			t.Fatalf("%s after the fresh sign-in: %s, account %q (was %q), bound %q, tools %d, name %q", id, g.Status, g.Connector.Account, first.Connector.Account, g.Request.Connector.Account, len(g.Tools), g.Connector.AccountName)
		}
	}
	// The owner can see where the tafs went: each re-pointed connection reads
	// the new account's name, and the taf that uses it.
	for id, taf := range map[string]string{first.ID: "Refund requests", second.ID: "Win-back offers"} {
		_, v := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id, nil, nil, "k_setup")
		if v["account_name"] != "Demo Shop" || !slices.Contains(idsOf(v["used_by"]), taf) {
			t.Fatalf("%s after the fresh sign-in reads account_name %v, used_by %v", id, v["account_name"], v["used_by"])
		}
	}
	a, _ := e.s.loadGrant(ctx, tenant, first.ID)
	b, _ := e.s.loadGrant(ctx, tenant, second.ID)
	if a.Connector.Account != b.Connector.Account {
		t.Fatalf("the two connections are on different sign-ins: %q, %q", a.Connector.Account, b.Connector.Account)
	}
	if c, ok := e.kiff.Connection(tenant, "reply_ticket"); !ok || c.Credential != declared.Credential {
		t.Fatal("its registration in KIFF changed: the taf's Card would no longer cover it")
	}
	if o, _ := e.s.loadGrant(ctx, tenant, otherApp.ID); o.Status != StatusNeedsReconnect || o.Connector.Account != first.Connector.Account {
		t.Fatalf("a connection of another toolkit moved: %s, %q", o.Status, o.Connector.Account)
	}
	if o, _ := e.s.loadGrant(ctx, tenant, other.ID); o.Status != StatusNeedsReconnect || o.Connector.Account != "another_account" {
		t.Fatalf("a connection on another account moved: %s, %q", o.Status, o.Connector.Account)
	}
	// It works: a call goes through on the new sign-in, for the second too.
	args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_back"}`)
	permit := e.kiff.Mint(fakes.Permit{Audience: b.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: "op_back", Args: args})
	if got := mustJSONString(e.s.call(ctx, b, "reply_ticket", args, permit)); strings.Contains(got, `"isError":true`) {
		t.Fatalf("a call after the fresh sign-in: %s", got)
	}
	// The same confirmation again moves nothing.
	if st, out := e.do("POST", path+"/confirm", map[string]string{"confirm": code}, e.phone, ""); st != 409 {
		t.Fatalf("a replayed confirm: %d %v", st, out)
	}
	if g, _ := e.s.loadGrant(ctx, tenant, first.ID); g.Connector.Account != a.Connector.Account || g.Status != StatusConnected {
		t.Fatalf("after a replay: %s, %q", g.Status, g.Connector.Account)
	}
}

// A connection that has its account's name signs in again on that account,
// never fresh: a sign-in to another account is never swapped under the Card
// the owner approved for the first.
// Category: authority
// Attack: connect-fresh on a connection whose account is known, to move its tools to another account
// Refused: 409, nothing opened, the connection still signed out, and its row says "same"
func TestAConnectionWithItsAccountsNameIsNeverSignedInFresh(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	f.distinct = true
	first := connectConnector(t, e, f)
	if first.Connector.AccountName == "" {
		t.Fatal("no name kept")
	}
	signOut401(t, e, f, first)
	g, _ := e.s.loadGrant(ctx, tenant, first.ID)
	if st, out := connectFresh(t, e, f, g); st != 409 || out["sign_in_url"] != nil || !strings.Contains(mustJSONString(out), "account is known") {
		t.Fatalf("connect fresh with the name kept: %d %v", st, out)
	}
	if g, _ = e.s.loadGrant(ctx, tenant, first.ID); g.Status != StatusNeedsReconnect || g.Reconnect || g.FreshFrom != "" {
		t.Fatalf("after the refusal: %s, reconnect %v, fresh from %q", g.Status, g.Reconnect, g.FreshFrom)
	}
	if _, view := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+first.ID, nil, nil, "k_setup"); view["reconnect"] != "same" {
		t.Fatalf("a connection with its name kept reads reconnect %v", view["reconnect"])
	}
	// And a connected one has none.
	e2, f2 := newConnectorFixture(t)
	c := connectConnector(t, e2, f2)
	if _, view := e2.do("GET", "/v1/accounts/"+tenant+"/grants/"+c.ID, nil, nil, "k_setup"); view["reconnect"] != nil {
		t.Fatalf("a connected connection reads reconnect %v", view["reconnect"])
	}
}

// Only the siblings that can come back do: signed out, on the old account, with
// no name kept, of the same app, and with no sign-in of their own under way.
// Each of these four stays as it was, and the one that fits moves.
// Category: authority
// Attack: a fresh sign-in that reaches a connection with its account known, one with its own sign-in under way, one connected, or one of another app
// Refused: each stays as it was; only the signed-out unnamed sibling of the same app comes back
func TestAFreshSignInLeavesEverySiblingThatCantComeBack(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	f.distinct, f.noName = true, true
	first := connectConnector(t, e, f)
	fits := siblingOf(t, e, first, "grt_fits", "Win-back offers")
	named := siblingOf(t, e, first, "grt_named", "Named sibling")
	underway := siblingOf(t, e, first, "grt_underway", "Sibling signing in")
	connected := siblingOf(t, e, first, "grt_connected", "Connected sibling")
	otherProvider := siblingOf(t, e, first, "grt_otherprov", "Another provider")
	signOut401(t, e, f, first)
	change := func(id string, edit func(g *Grant)) {
		g, err := e.s.loadGrant(ctx, tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		edit(g)
		if err := e.s.saveGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	change(named.ID, func(g *Grant) { g.Connector.AccountName = "Named Co" })
	change(underway.ID, func(g *Grant) { g.Reconnect = true })
	change(connected.ID, func(g *Grant) { g.Status = StatusConnected })
	change(otherProvider.ID, func(g *Grant) { g.Request.Connector.Provider = "another_provider" })
	g, _ := e.s.loadGrant(ctx, tenant, first.ID)
	path := "/v1/accounts/" + tenant + "/grants/" + first.ID
	f.noName = false
	if st, out := connectFresh(t, e, f, g); st != 200 {
		t.Fatalf("connect fresh: %d %v", st, out)
	}
	code := e.signIn(f.callback + "&status=ACTIVE")
	st, out := e.do("POST", path+"/confirm", map[string]string{"confirm": code}, e.phone, "")
	if st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	if got := idsOf(out["grants"]); !slices.Equal(got, []string{first.ID, fits.ID}) {
		t.Fatalf("the connections brought back: %v", got)
	}
	for _, c := range []struct {
		id   string
		want string
	}{{named.ID, StatusNeedsReconnect}, {underway.ID, StatusNeedsReconnect}, {connected.ID, StatusConnected}, {otherProvider.ID, StatusNeedsReconnect}} {
		o, _ := e.s.loadGrant(ctx, tenant, c.id)
		if o.Status != c.want || o.Connector.Account != first.Connector.Account || o.Request.Connector.Account != first.Request.Connector.Account {
			t.Fatalf("%s moved: %s (want %s), account %q (was %q)", c.id, o.Status, c.want, o.Connector.Account, first.Connector.Account)
		}
	}
	if o, _ := e.s.loadGrant(ctx, tenant, underway.ID); !o.Reconnect {
		t.Fatal("a sibling's own sign-in under way was ended")
	}
}

// A fresh sign-in that is never confirmed ends with the connection signed out
// and no memory of the old account: a later sign-in on it is held to an account
// like any other, never skipping the comparison.
// Category: authority
// Attack: a stale fresh marker left on a connection after its fresh sign-in expired, so a later sign-in skips the account comparison
// Refused: the expired sign-in clears the marker, and the connection reads signed out
func TestAnExpiredFreshSignInLeavesNoFreshMarker(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	f.distinct, f.noName = true, true
	first := connectConnector(t, e, f)
	signOut401(t, e, f, first)
	g, _ := e.s.loadGrant(ctx, tenant, first.ID)
	f.noName = false
	if st, out := connectFresh(t, e, f, g); st != 200 {
		t.Fatalf("connect fresh: %d %v", st, out)
	}
	e.signIn(f.callback + "&status=ACTIVE") // the sign-in comes back, and is never confirmed
	g, _ = e.s.loadGrant(ctx, tenant, first.ID)
	if g.Status != StatusSignedIn || g.FreshFrom == "" {
		t.Fatalf("before expiry: %s, fresh from %q", g.Status, g.FreshFrom)
	}
	e.at(signInTTL + time.Minute) // past the sign-in window, whatever its length
	if _, err := e.s.expire(ctx, g); err != nil {
		t.Fatal(err)
	}
	g, _ = e.s.loadGrant(ctx, tenant, first.ID)
	if g.Status != StatusNeedsReconnect || g.Reconnect || g.FreshFrom != "" {
		t.Fatalf("after expiry: %s, reconnect %v, fresh from %q", g.Status, g.Reconnect, g.FreshFrom)
	}
}

// A fresh sign-in moves only its own person's connections, and each only where it covers that connection's tools: a
// colleague's connection on the same old account, and one that asks for a tool the new sign-in wasn't asked for, stay signed
// out with nothing changed, for their own sign-in; the person's own that it covers comes back.
// Category: authority
// Attack: one person's fresh yes moving a colleague's connection to whatever account they signed in to, or a connection to a sign-in that covers less than its tools
// Refused: only the signer's own connections that the new sign-in covers move; the others stay signed out, unchanged
func TestAFreshSignInMovesOnlyItsOwnPersonsConnectionsItCovers(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	f.distinct, f.noName = true, true
	first := connectConnector(t, e, f)
	person := first.signedInBy()
	if person == "" {
		t.Fatal("the connection's person isn't known")
	}
	mine := siblingOf(t, e, first, "grt_mine", "Win-back offers")
	colleague := siblingOf(t, e, first, "grt_colleague", "A colleague's taf")
	colleague.SignedInBy = "cy"
	wider := siblingOf(t, e, first, "grt_wider", "Asks for more")
	wider.Request.Connector.AskedTools = append(slices.Clone(connectionTools(first)), "DEMO_DELETE_EVERYTHING")
	for _, o := range []*Grant{colleague, wider} {
		if err := e.s.saveGrant(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	signOut401(t, e, f, first)
	// Read alone by its person's own session, before the yes, the connection says which it would bring back, each with its
	// taf: never a colleague's.
	e.kiff.Keys["k_person"] = kiff.Me{TenantID: tenant, Subject: person}
	_, view := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+first.ID, nil, nil, "k_person")
	var moves []string
	for _, m := range view["fresh_moves"].([]any) {
		moves = append(moves, m.(map[string]any)["id"].(string)+"/"+m.(map[string]any)["taf"].(string))
	}
	if !slices.Equal(moves, []string{first.ID + "/" + label(first.Request.AgentName), mine.ID + "/Win-back offers", wider.ID + "/Asks for more"}) {
		t.Fatalf("fresh_moves: %v", moves)
	}
	// A taf's own key may read its connection, and never learns the others by it; nor does any other key.
	e.kiff.Keys["k_taf_first"] = kiff.Me{TenantID: tenant, AgentID: first.Request.Agent, APIKey: true}
	for _, key := range []string{"k_taf_first", "k_setup"} {
		if st, own := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+first.ID, nil, nil, key); st != 200 || own["fresh_moves"] != nil {
			t.Fatalf("read with %s: %d, fresh_moves %v", key, st, own["fresh_moves"])
		}
	}
	g, _ := e.s.loadGrant(ctx, tenant, first.ID)
	f.noName = false
	// A colleague's fresh yes is refused, with nothing changed: the list and the move go by the connection's own person.
	colleagueDevice := e.device("dev_cy")
	d := e.kiff.Devices["dev_cy"]
	d.Subject = "cy"
	e.kiff.Devices["dev_cy"] = d
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+first.ID+"/connect-fresh", reapprove(g), colleagueDevice, ""); st != 403 || out["code"] != CodeNotTheirSignIn || out["sign_in_url"] != nil {
		t.Fatalf("a colleague's fresh yes: %d %v", st, out)
	}
	if after, _ := e.s.loadGrant(ctx, tenant, first.ID); after.Reconnect || after.FreshFrom != "" || after.Status != StatusNeedsReconnect {
		t.Fatalf("after a colleague's fresh yes: %s, reconnect %v, fresh from %q", after.Status, after.Reconnect, after.FreshFrom)
	}
	// The phone signs the hash of the list it drew: planque serves the same beside it, and a yes over a list that isn't the
	// one it works out now (one connection fewer, as a list read before another was signed out) is refused, nothing changed.
	drawn := phonesHash(view["fresh_moves"].([]any))
	if view["fresh_moves_sha256"] != drawn {
		t.Fatalf("fresh_moves_sha256 %v, the phone's %s", view["fresh_moves_sha256"], drawn)
	}
	if st, out := connectFreshWith(t, e, g, phonesHash(view["fresh_moves"].([]any)[:2])); st != 409 || out["code"] != CodeFreshListChanged || out["sign_in_url"] != nil {
		t.Fatalf("a yes over a list that moved: %d %v", st, out)
	}
	if after, _ := e.s.loadGrant(ctx, tenant, first.ID); after.Reconnect || after.FreshFrom != "" || after.Status != StatusNeedsReconnect {
		t.Fatalf("after a yes over a list that moved: %s, reconnect %v, fresh from %q", after.Status, after.Reconnect, after.FreshFrom)
	}
	if st, out := connectFreshWith(t, e, g, drawn); st != 200 {
		t.Fatalf("connect fresh: %d %v", st, out)
	}
	code := e.signIn(f.callback + "&status=ACTIVE")
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+first.ID+"/confirm", map[string]string{"confirm": code}, e.phone, "")
	if st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	if got := idsOf(out["grants"]); !slices.Equal(got, []string{first.ID, mine.ID}) {
		t.Fatalf("the connections brought back: %v", got)
	}
	for _, id := range []string{colleague.ID, wider.ID} {
		o, _ := e.s.loadGrant(ctx, tenant, id)
		if o.Status != StatusNeedsReconnect || o.Connector.Account != first.Connector.Account || o.Request.Connector.Account != first.Request.Connector.Account {
			t.Fatalf("%s moved: %s, account %q (was %q)", id, o.Status, o.Connector.Account, first.Connector.Account)
		}
	}
	if o, _ := e.s.loadGrant(ctx, tenant, colleague.ID); o.signedInBy() != "cy" {
		t.Fatalf("the colleague's connection is now %q's", o.signedInBy())
	}
}

// The hash a fresh yes signs is written one way, the shared file's (testdata/fresh-moves.json), which every phone that draws
// the list reads too; and it goes only on a fresh yes.
//
// Fails when planque writes the hash any other way than the file says, or takes it on another approve.
func TestTheFreshListsHashIsTheSharedFiles(t *testing.T) {
	raw, err := os.ReadFile("testdata/fresh-moves.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name   string
			Moves  []freshMove
			Named  []string
			SHA256 string
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Cases) < 4 {
		t.Fatalf("%d cases, %v", len(file.Cases), err)
	}
	for _, c := range file.Cases {
		if got := freshMovesSHA256(c.Moves); got != c.SHA256 {
			t.Errorf("%s: %s, the file says %s", c.Name, got, c.SHA256)
		}
		// A name as it was given is served as planque's label of it: one with a tab or a line break, empty.
		for i, n := range c.Named {
			if i >= len(c.Moves) || label(n) != c.Moves[i].Taf {
				t.Errorf("%s: %q is served as %q, the file says %q", c.Name, n, label(n), c.Moves[min(i, len(c.Moves)-1)].Taf)
			}
		}
	}
	e := newEnv(t)
	g := e.connect()
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/approve", map[string]any{"digest": g.Digest, "with_sha256": file.Cases[0].SHA256}, e.phone, ""); st != 400 {
		t.Fatalf("with_sha256 on an approve that isn't fresh: %d %v", st, out)
	}
}

// With the switch on, a fresh yes that would bring back another connection and names no list it was shown is refused,
// worded, nothing changed; one over a list that moved is refused as before, and one over the list as it is goes on. A
// connection alone on its list needs no hash: its yes can't move anything its card didn't name.
//
// Fails when a yes with no hash still moves a list nobody saw, or when one for a connection alone is refused.
func TestAFreshYesThatBringsBackOthersNamesTheListItWasShown(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	f.distinct, f.noName = true, true
	first := connectConnector(t, e, f)
	siblingOf(t, e, first, "grt_mine", "Win-back offers")
	signOut401(t, e, f, first)
	e.s.FreshListSigned = true
	g, _ := e.s.loadGrant(ctx, tenant, first.ID)
	moves := e.s.freshMovesFor(ctx, g)
	if len(moves) != 2 {
		t.Fatalf("the list: %+v; want the connection and its sibling", moves)
	}
	f.noName = false
	// Only an app from before the signed list names none: its person is told to update it, since opening the approval
	// again would meet the same answer.
	if st, out := connectFreshWith(t, e, g, ""); st != 409 || out["code"] != CodeFreshListNeedsUpdate || out["sign_in_url"] != nil ||
		out["words"] != words.ApproveRefused("en").UpdateApp {
		t.Fatalf("a fresh yes naming no list: %d %v", st, out)
	}
	if after, _ := e.s.loadGrant(ctx, tenant, first.ID); after.Reconnect || after.FreshFrom != "" || after.Status != StatusNeedsReconnect {
		t.Fatalf("after a yes naming no list: %s, reconnect %v, fresh from %q", after.Status, after.Reconnect, after.FreshFrom)
	}
	if st, out := connectFreshWith(t, e, g, freshMovesSHA256(moves[:1])); st != 409 || out["code"] != CodeFreshListChanged {
		t.Fatalf("a yes over a list that moved: %d %v", st, out)
	}
	if st, out := connectFreshWith(t, e, g, freshMovesSHA256(moves)); st != 200 {
		t.Fatalf("a yes over the list as it is: %d %v", st, out)
	}

	// A connection alone on its list.
	e2, f2 := newConnectorFixture(t)
	f2.distinct, f2.noName = true, true
	alone := connectConnector(t, e2, f2)
	signOut401(t, e2, f2, alone)
	e2.s.FreshListSigned = true
	g2, _ := e2.s.loadGrant(ctx, tenant, alone.ID)
	f2.noName = false
	if st, out := connectFreshWith(t, e2, g2, ""); st != 200 {
		t.Fatalf("a connection alone, its yes with no hash: %d %v", st, out)
	}
}

// grantsUnread is a store whose read of an account's connections fails, while down is set.
type grantsUnread struct {
	store.KV
	down bool
}

func (g *grantsUnread) Query(ctx context.Context, pk, prefix string) ([]store.Item, error) {
	if g.down && prefix == "GRANT#" {
		return nil, errors.New("the account's connections couldn't be read")
	}
	return g.KV.Query(ctx, pk, prefix)
}

// With the switch on, a yes with no hash is refused when the list can't be read, since nothing then says it's this
// connection alone; read again, it goes on.
//
// Fails when a list that can't be read lets a yes with no hash through.
func TestAFreshYesWithNoHashIsRefusedWhenItsListCantBeRead(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	f.distinct, f.noName = true, true
	first := connectConnector(t, e, f)
	siblingOf(t, e, first, "grt_mine", "Win-back offers")
	signOut401(t, e, f, first)
	e.s.FreshListSigned = true
	g, _ := e.s.loadGrant(ctx, tenant, first.ID)
	f.noName = false
	unread := &grantsUnread{KV: e.s.KV, down: true}
	e.s.KV = unread
	// A list not read is said so, and that trying again may do: not that the approval is another's to open again.
	if st, out := connectFreshWith(t, e, g, ""); st != 503 || out["code"] != CodeFreshListUnsigned || out["words"] != words.ApproveRefused("en").ListUnread {
		t.Fatalf("a yes with no hash on a list not read: %d %v", st, out)
	}
	if after, _ := e.s.loadGrant(ctx, tenant, first.ID); after.Reconnect || after.FreshFrom != "" {
		t.Fatalf("after it: reconnect %v, fresh from %q", after.Reconnect, after.FreshFrom)
	}
}

// A connection signed out after the fresh yes was on no list its person saw: confirmed, the sign-in brings back only those
// its yes was given for.
//
// Fails when the move is worked out anew at the confirm, and takes one signed out since the yes.
func TestAFreshYesBringsBackOnlyTheListItWasGivenFor(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	f.distinct, f.noName = true, true
	first := connectConnector(t, e, f)
	mine := siblingOf(t, e, first, "grt_mine", "Win-back offers")
	signOut401(t, e, f, first)
	g, _ := e.s.loadGrant(ctx, tenant, first.ID)
	moves := e.s.freshMovesFor(ctx, g)
	f.noName = false
	if st, out := connectFreshWith(t, e, g, freshMovesSHA256(moves)); st != 200 {
		t.Fatalf("connect fresh: %d %v", st, out)
	}
	late := siblingOf(t, e, g, "grt_late", "Signed out after the yes")
	code := e.signIn(f.callback + "&status=ACTIVE")
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+first.ID+"/confirm", map[string]string{"confirm": code}, e.phone, "")
	if st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	if got := idsOf(out["grants"]); !slices.Equal(got, []string{first.ID, mine.ID}) {
		t.Fatalf("the connections brought back: %v; want the yes's list alone", got)
	}
	if o, _ := e.s.loadGrant(ctx, tenant, late.ID); o.Status != StatusNeedsReconnect {
		t.Fatalf("one signed out after the yes came back: %s", o.Status)
	}
}
