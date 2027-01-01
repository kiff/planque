package planque

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/kiff"
)

// The hash a yes over the account a fresh sign-in landed on signs is the shared file's, for every case: its vendor's id,
// its mode, an unread one as a value of its own, and the list's hash; never the name shown.
func TestTheLandedHashIsTheSharedFiles(t *testing.T) {
	raw, err := os.ReadFile("testdata/fresh-landed.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name, Account, Mode, SHA256 string
			Moves                       []freshMove
			ListSHA256                  string `json:"list_sha256"`
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Cases) < 5 {
		t.Fatalf("%d cases, %v", len(file.Cases), err)
	}
	for _, c := range file.Cases {
		if freshMovesSHA256(c.Moves) != c.ListSHA256 {
			t.Errorf("%s: the list's hash isn't fresh-moves.json's", c.Name)
		}
		if got := landedSHA256(c.Account, c.Mode, c.Moves); got != c.SHA256 {
			t.Errorf("%s: %s, the file says %s", c.Name, got, c.SHA256)
		}
	}
}

// phonesLanded is the hash a phone works out of what it drew, written here as the shared file says it, and not taken
// from planque's own.
func phonesLanded(account, mode string, moves []freshMove) string {
	h := sha256.New()
	for _, m := range moves {
		h.Write([]byte(m.ID + "\t" + m.Taf + "\n"))
	}
	b, _ := json.Marshal(map[string]string{"account": account, "list": hex.EncodeToString(h.Sum(nil)), "mode": mode})
	sum := sha256.Sum256(b) // json.Marshal sorts the keys and adds no space: JCS, for these ASCII values
	return hex.EncodeToString(sum[:])
}

// landedFixture signs two tafs' connection in with no account's name kept, signs them out, and turns the hold on: the
// app's account read gives who, and its balance read gives balance, each an answer as the provider sends it.
func landedFixture(t *testing.T, who, balance string) (*env, *connectorFixture, *Grant, *Grant) {
	t.Helper()
	entry := whoAmI["stripe"]
	entry.Tools, entry.Fields, entry.ID, entry.Mode = []string{"DESK_DEMO_GET_ME"}, []string{"name"}, "id", nil
	if balance != "" {
		entry.Mode = []string{"DESK_DEMO_GET_BALANCE"}
	}
	whoAmI["desk_demo"] = entry
	t.Cleanup(func() { delete(whoAmI, "desk_demo") })
	e, f := newConnectorFixture(t)
	e.tafName = "Refund requests"
	f.distinct, f.noName = true, true
	first := connectConnector(t, e, f)
	second := siblingOf(t, e, first, "grt_second", "Win-back offers")
	signOut401(t, e, f, first)
	e.s.FreshLanded = true
	f.noName, f.who, f.whoBody, f.balanceBody = false, true, who, balance
	return e, f, first, second
}

// signInFresh takes g through a fresh yes and the vendor's page to its confirm, and gives the confirm's answer.
func signInFresh(t *testing.T, e *env, f *connectorFixture, g *Grant) (int, map[string]any) {
	t.Helper()
	g, _ = e.s.loadGrant(context.Background(), tenant, g.ID)
	if st, out := connectFresh(t, e, f, g); st != 200 || out["sign_in_url"] == nil {
		t.Fatalf("connect fresh: %d %v", st, out)
	}
	code := e.signIn(f.callback + "&status=ACTIVE")
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/confirm", map[string]string{"confirm": code}, e.phone, "")
}

// landedTick makes each yes a new signature, a second later than the last on the phone's clock.
var landedTick time.Duration

func connectLanded(e *env, g *Grant, landed string) (int, map[string]any) {
	landedTick += time.Second
	at := e.s.now().Add(landedTick)
	e.phone.Now = func() time.Time { return at }
	body := reapprove(g)
	if landed != "" {
		body["landed_sha256"] = landed
	}
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/connect-landed", body, e.phone, "")
}

// stillSignedOut fails unless each of ids is signed out on the account it had, with nothing connected.
func stillSignedOut(t *testing.T, e *env, was string, ids ...string) {
	t.Helper()
	for _, id := range ids {
		g, _ := e.s.loadGrant(context.Background(), tenant, id)
		if g.statusListed() != StatusNeedsReconnect || g.Status == StatusConnected || g.Request.Connector.Account != was {
			t.Fatalf("%s moved: %s (listed %s), bound to %q, was %q", id, g.Status, g.statusListed(), g.Request.Connector.Account, was)
		}
	}
}

// A fresh sign-in moves nothing at its confirm: its person reads the account it landed on, by name and mode, and one more
// yes of theirs, signed over the vendor's own id for that account, its mode and the list, moves the list. A yes over
// another account with the same name, or over none, moves nothing; the same yes twice moves nothing again. The balance
// read that says the mode leaves nothing of its amounts in what planque keeps or logs, and the name stays out of the logs.
// Category: authority
// Attack: a connection moved onto an account its person never saw named, or onto another account that shares its name
// Refused: nothing moves at confirm; 409 on a yes over another account's id or none; the list moves on the yes over this one
func TestAFreshSignInIsHeldForAYesOverTheAccountItLandedOn(t *testing.T) {
	e, f, first, second := landedFixture(t,
		`{"data":{"response":{"id":"acct_1Synthetic0A","name":"Same Name Shop"}},"successful":true}`,
		`{"data":{"object":"balance","livemode":false,"available":[{"amount":987654321,"currency":"eur"}]},"successful":true}`)
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	was := first.Connector.Account
	st, out := signInFresh(t, e, f, first)
	landed, _ := out["fresh_landed"].(map[string]any)
	if st != 200 || landed == nil || landed["vendor_account"] != "acct_1Synthetic0A" || landed["mode"] != "test" || landed["account_name"] != "Demo Shop" {
		t.Fatalf("confirm: %d %v", st, out)
	}
	stillSignedOut(t, e, was, first.ID, second.ID)
	held, _ := e.s.loadGrant(context.Background(), tenant, first.ID)
	stored, _ := json.Marshal(held)
	if strings.Contains(string(stored), "987654321") || strings.Contains(logs.String(), "987654321") {
		t.Fatal("an amount of the balance read was kept or logged")
	}
	// The name the provider shows is the one served, and the app's own name for the account isn't put beside it.
	if strings.Contains(string(stored), "Same Name Shop") || strings.Contains(logs.String(), "Same Name Shop") {
		t.Fatal("the app's own name was kept or logged beside the provider's")
	}
	if strings.Contains(logs.String(), "acct_1Synthetic0A") {
		t.Fatal("the vendor's id for the account was logged")
	}
	list := []freshMove{{ID: first.ID, Taf: "Refund requests"}, {ID: second.ID, Taf: "Win-back offers"}}
	right := phonesLanded("acct_1Synthetic0A", "test", list)
	if landed["landed_sha256"] != right {
		t.Fatalf("served landed_sha256 %v, the phone works out %s", landed["landed_sha256"], right)
	}
	// Its person's own session reads the account it landed on on the grant, as the phone that wasn't at the confirm does;
	// a key never does.
	e.kiff.Keys["k_person"] = kiff.Me{TenantID: tenant, Subject: held.signedInBy()}
	if _, own := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+first.ID, nil, nil, "k_person"); own["reconnect"] != "fresh" ||
		own["fresh_landed"] == nil || own["fresh_landed"].(map[string]any)["landed_sha256"] != right {
		t.Fatalf("read by its person: reconnect %v, fresh_landed %v", own["reconnect"], own["fresh_landed"])
	}
	if _, keyed := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+first.ID, nil, nil, "k_setup"); keyed["fresh_landed"] != nil {
		t.Fatalf("read with a key: fresh_landed %v", keyed["fresh_landed"])
	}
	// Another account with the same name shown, a live one, or none at all: nothing moves.
	for _, h := range []string{phonesLanded("acct_1Synthetic0B", "test", list), phonesLanded("acct_1Synthetic0A", "live", list), phonesLanded("acct_1Synthetic0A", "test", list[:1]), ""} {
		if st, out := connectLanded(e, first, h); st != 409 || out["code"] != CodeFreshLandedChanged {
			t.Fatalf("a yes over %q: %d %v", h, st, out)
		}
		stillSignedOut(t, e, was, first.ID, second.ID)
	}
	st, out = connectLanded(e, first, right)
	if st != 200 || !slices.Equal(idsOf(out["grants"]), []string{first.ID, second.ID}) {
		t.Fatalf("the yes over the account it landed on: %d %v", st, out)
	}
	a, _ := e.s.loadGrant(context.Background(), tenant, first.ID)
	b, _ := e.s.loadGrant(context.Background(), tenant, second.ID)
	if a.Status != StatusConnected || b.Status != StatusConnected || a.Connector.Account == was || a.Connector.Account != b.Connector.Account || a.FreshLanded != nil {
		t.Fatalf("after the yes: %s %s, on %q and %q (was %q)", a.Status, b.Status, a.Connector.Account, b.Connector.Account, was)
	}
	// The one moved with it is on the same account, known as the same: its id, not only its name and mode.
	if b.Connector.VendorAccount != "acct_1Synthetic0A" || b.Connector.Mode != a.Connector.Mode {
		t.Fatalf("the connection moved along keeps %q, %q", b.Connector.VendorAccount, b.Connector.Mode)
	}
	if st, out := connectLanded(e, first, right); st != 409 || out["code"] != CodeFreshLandedNone {
		t.Fatalf("the same yes again: %d %v", st, out)
	}
}

// A mode the balance read doesn't give is served as unread, never as test, and the yes binds it so.
func TestALandedAccountsModeNotReadIsNeverTest(t *testing.T) {
	e, f, first, _ := landedFixture(t, `{"data":{"response":{"id":"acct_1Synthetic0A","name":"Shop"}},"successful":true}`,
		`{"data":{"error":"no access"},"successful":false}`)
	st, out := signInFresh(t, e, f, first)
	landed, _ := out["fresh_landed"].(map[string]any)
	if st != 200 || landed == nil || landed["mode"] != "unread" {
		t.Fatalf("confirm: %d %v", st, out)
	}
}

// A hold nobody answers in time ends as a sign-in not confirmed does: the new sign-in goes, the connections wait signed
// out as they were, and a yes after it moves nothing. The sweep ends it too.
// Category: authority
// Attack: a yes kept back and sent after its hold ran out
// Refused: 410, nothing moved, the connection back to signed out
func TestAFreshSignInsHoldRunsOutAndAYesAfterMovesNothing(t *testing.T) {
	e, f, first, second := landedFixture(t, `{"data":{"response":{"id":"acct_1Synthetic0A","name":"Shop"}},"successful":true}`,
		`{"data":{"object":"balance","livemode":true},"successful":true}`)
	was := first.Connector.Account
	if st, out := signInFresh(t, e, f, first); st != 200 || out["fresh_landed"] == nil {
		t.Fatalf("confirm: %d %v", st, out)
	}
	right := phonesLanded("acct_1Synthetic0A", "live", []freshMove{{ID: first.ID, Taf: "Refund requests"}, {ID: second.ID, Taf: "Win-back offers"}})
	e.at(freshLandedWait + 2*time.Minute)
	if st, out := connectLanded(e, first, right); st != 410 || out["code"] != CodeFreshLandedExpired {
		t.Fatalf("a yes after the hold ran out: %d %v", st, out)
	}
	g, _ := e.s.loadGrant(context.Background(), tenant, first.ID)
	if g.Status != StatusNeedsReconnect || g.Reconnect || g.FreshLanded != nil {
		t.Fatalf("after the hold ran out: %s, reconnect %v, held %v", g.Status, g.Reconnect, g.FreshLanded != nil)
	}
	stillSignedOut(t, e, was, first.ID, second.ID)
}

// The sweep ends a hold left alone past its end, as it ends a sign-in not confirmed in time.
func TestTheSweepEndsAFreshSignInsHoldLeftAlone(t *testing.T) {
	e, f, first, second := landedFixture(t, `{"data":{"response":{"id":"acct_1Synthetic0A","name":"Shop"}},"successful":true}`,
		`{"data":{"object":"balance","livemode":true},"successful":true}`)
	was := first.Connector.Account
	if st, out := signInFresh(t, e, f, first); st != 200 || out["fresh_landed"] == nil {
		t.Fatalf("confirm: %d %v", st, out)
	}
	e.at(freshLandedWait + 2*time.Minute)
	g, _ := e.s.loadGrant(context.Background(), tenant, first.ID)
	if !e.s.overdue(g) {
		t.Fatal("a hold past its end isn't due for the sweep")
	}
	if _, err := e.s.expire(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	stillSignedOut(t, e, was, first.ID, second.ID)
}

// A fresh sign-in whose app's read gives no id of the vendor's for the account can't be bound by a yes: nothing moves,
// the new sign-in goes at once, and its person connects the app again.
func TestAFreshSignInWhoseAccountCantBeNamedMovesNothing(t *testing.T) {
	e, f, first, second := landedFixture(t, `{"data":{"response":{"name":"Shop"}},"successful":true}`, "")
	was := first.Connector.Account
	if st, out := signInFresh(t, e, f, first); st != 409 || out["code"] != CodeFreshLandedUnnamed {
		t.Fatalf("confirm: %d %v", st, out)
	}
	g, _ := e.s.loadGrant(context.Background(), tenant, first.ID)
	if g.Status != StatusNeedsReconnect || g.Reconnect {
		t.Fatalf("after: %s, reconnect %v", g.Status, g.Reconnect)
	}
	stillSignedOut(t, e, was, first.ID, second.ID)
}

// Only the person whose sign-in it is says yes over the account it landed on: another's yes, with the right hash, moves
// nothing, worded for them.
// Category: authority
// Attack: a colleague's device answers the hold over somebody else's sign-in
// Refused: 403 not_their_sign_in, nothing moved
func TestAnotherPersonsYesOverALandedAccountMovesNothing(t *testing.T) {
	e, f, first, second := landedFixture(t, `{"data":{"response":{"id":"acct_1Synthetic0A","name":"Shop"}},"successful":true}`,
		`{"data":{"object":"balance","livemode":true},"successful":true}`)
	was := first.Connector.Account
	if st, out := signInFresh(t, e, f, first); st != 200 || out["fresh_landed"] == nil {
		t.Fatalf("confirm: %d %v", st, out)
	}
	right := phonesLanded("acct_1Synthetic0A", "live", []freshMove{{ID: first.ID, Taf: "Refund requests"}, {ID: second.ID, Taf: "Win-back offers"}})
	// A device that signs for nobody in particular is nobody's yes.
	d := e.kiff.Devices["dev_phone"]
	who := d.Subject
	d.Subject = ""
	e.kiff.Devices["dev_phone"] = d
	if st, out := connectLanded(e, first, right); st != 403 || out["code"] != CodeNotTheirSignIn {
		t.Fatalf("a yes signed for no person: %d %v", st, out)
	}
	stillSignedOut(t, e, was, first.ID, second.ID)
	d.Subject = who
	e.kiff.Devices["dev_phone"] = d
	g, _ := e.s.loadGrant(context.Background(), tenant, first.ID)
	g.SignedInBy = "somebody_else"
	if err := e.s.saveGrant(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	if st, out := connectLanded(e, first, right); st != 403 || out["code"] != CodeNotTheirSignIn || out["said"] == nil && out["words"] == nil {
		t.Fatalf("another person's yes: %d %v", st, out)
	}
	stillSignedOut(t, e, was, first.ID, second.ID)
}

// The list a yes moves is worked out again at the yes: a connection that left it since the hold makes the yes over the
// old list move nothing, and a yes over the list as it stands moves only what's on it.
// Category: authority
// Attack: a yes over a list that no longer holds, to move a connection that has since left it
// Refused: 409 fresh_landed_changed, nothing moved; the yes over the list as it is moves the one left
func TestALandedYesMovesTheListAsItStandsAtTheYes(t *testing.T) {
	e, f, first, second := landedFixture(t, `{"data":{"response":{"id":"acct_1Synthetic0A","name":"Shop"}},"successful":true}`,
		`{"data":{"object":"balance","livemode":true},"successful":true}`)
	was := first.Connector.Account
	if st, out := signInFresh(t, e, f, first); st != 200 || out["fresh_landed"] == nil {
		t.Fatalf("confirm: %d %v", st, out)
	}
	o, _ := e.s.loadGrant(context.Background(), tenant, second.ID)
	o.Connector.Account = "another_account"
	if err := e.s.saveGrant(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	both := []freshMove{{ID: first.ID, Taf: "Refund requests"}, {ID: second.ID, Taf: "Win-back offers"}}
	if st, out := connectLanded(e, first, phonesLanded("acct_1Synthetic0A", "live", both)); st != 409 || out["code"] != CodeFreshLandedChanged {
		t.Fatalf("a yes over the list as it was: %d %v", st, out)
	}
	stillSignedOut(t, e, was, first.ID)
	// What its person reads is the list as it stands, with the hash the yes is checked against.
	e.kiff.Keys["k_person"] = kiff.Me{TenantID: tenant, Subject: first.signedInBy()}
	_, own := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+first.ID, nil, nil, "k_person")
	served, _ := own["fresh_landed"].(map[string]any)
	if served == nil || served["landed_sha256"] != phonesLanded("acct_1Synthetic0A", "live", both[:1]) || len(served["list"].([]any)) != 1 {
		t.Fatalf("read by its person after the list moved: %v", served)
	}
	st, out := connectLanded(e, first, phonesLanded("acct_1Synthetic0A", "live", both[:1]))
	if st != 200 || !slices.Equal(idsOf(out["grants"]), []string{first.ID}) {
		t.Fatalf("a yes over the list as it is: %d %v", st, out)
	}
	if o, _ := e.s.loadGrant(context.Background(), tenant, second.ID); o.Status != StatusNeedsReconnect || o.Connector.Account != "another_account" {
		t.Fatalf("the one that left the list moved: %s, %q", o.Status, o.Connector.Account)
	}
}

// An app without modes is bound by its login, where its read gives no id, and its mode is named "none", never unread.
func TestAFreshSignInOfAnAppWithoutModesIsBoundByItsLogin(t *testing.T) {
	e, f, first, second := landedFixture(t, `{"data":{"response":{"id":"someone@example.com","name":"Someone"}},"successful":true}`, "")
	st, out := signInFresh(t, e, f, first)
	landed, _ := out["fresh_landed"].(map[string]any)
	if st != 200 || landed == nil || landed["mode"] != "none" || landed["vendor_account"] != "someone@example.com" {
		t.Fatalf("confirm: %d %v", st, out)
	}
	right := phonesLanded("someone@example.com", "none", []freshMove{{ID: first.ID, Taf: "Refund requests"}, {ID: second.ID, Taf: "Win-back offers"}})
	if st, out := connectLanded(e, first, right); st != 200 || len(idsOf(out["grants"])) != 2 {
		t.Fatalf("the yes over its login: %d %v", st, out)
	}
}

// A held sign-in that was ended since, its connection disconnected, moves nothing on a yes, the right hash or not.
// Category: authority
// Attack: a yes kept back and sent after the connection it would bring back was ended
// Refused: 409 fresh_landed_none, nothing connected
func TestALandedYesAfterItsConnectionEndedMovesNothing(t *testing.T) {
	e, f, first, second := landedFixture(t, `{"data":{"response":{"id":"acct_1Synthetic0A","name":"Shop"}},"successful":true}`,
		`{"data":{"object":"balance","livemode":true},"successful":true}`)
	if st, out := signInFresh(t, e, f, first); st != 200 || out["fresh_landed"] == nil {
		t.Fatalf("confirm: %d %v", st, out)
	}
	g, _ := e.s.loadGrant(context.Background(), tenant, first.ID)
	g.Status = StatusDisconnected
	if err := e.s.saveGrant(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	right := phonesLanded("acct_1Synthetic0A", "live", []freshMove{{ID: first.ID, Taf: "Refund requests"}, {ID: second.ID, Taf: "Win-back offers"}})
	if st, out := connectLanded(e, first, right); st != 409 || out["code"] != CodeFreshLandedNone {
		t.Fatalf("a yes after its connection ended: %d %v", st, out)
	}
	for _, id := range []string{first.ID, second.ID} {
		if g, _ := e.s.loadGrant(context.Background(), tenant, id); g.Status == StatusConnected {
			t.Fatalf("%s connected", id)
		}
	}
}

// sameFixture signs a taf's connection in, with the provider's name for its account kept, keeps beside it the account's
// id and mode as given (none for one from before they were read), signs it out, and turns the switch on: the app's
// account read then gives who, and its balance read balance ("" for an app without modes).
func sameFixture(t *testing.T, keptID, keptMode, who, balance string) (*env, *connectorFixture, *Grant) {
	t.Helper()
	entry := whoAmI["stripe"]
	entry.Tools, entry.Fields, entry.ID, entry.Mode = []string{"DESK_DEMO_GET_ME"}, []string{"name"}, "id", nil
	if balance != "" {
		entry.Mode = []string{"DESK_DEMO_GET_BALANCE"}
	}
	whoAmI["desk_demo"] = entry
	t.Cleanup(func() { delete(whoAmI, "desk_demo") })
	e, f := newConnectorFixture(t)
	e.tafName = "Refund requests"
	f.distinct = true
	g := connectConnector(t, e, f)
	g, _ = e.s.loadGrant(context.Background(), tenant, g.ID)
	g.Connector.VendorAccount, g.Connector.Mode = keptID, keptMode
	if err := e.s.saveGrant(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	signOut401(t, e, f, g)
	e.s.FreshLanded = true
	f.who, f.whoBody, f.balanceBody = true, who, balance
	return e, f, g
}

// signInAgain takes g through a yes to sign in again and the vendor's page to its confirm, and gives the confirm's answer.
func signInAgain(t *testing.T, e *env, f *connectorFixture, g *Grant) (int, map[string]any) {
	t.Helper()
	g, _ = e.s.loadGrant(context.Background(), tenant, g.ID)
	e.at(time.Minute)
	e.phone.Now = func() time.Time { return time.Now().Add(time.Minute) }
	path := "/v1/accounts/" + tenant + "/grants/" + g.ID
	if st, out := e.do("POST", path+"/approve", reapprove(g), e.phone, ""); st != 200 || out["sign_in_url"] == nil {
		t.Fatalf("sign in again: %d %v", st, out)
	}
	code := e.signIn(f.callback + "&status=ACTIVE")
	return e.do("POST", path+"/confirm", map[string]string{"confirm": code}, e.phone, "")
}

// With the switch on, a sign-in again whose name matches goes back to work only where the account's id and, for an app
// with modes, its mode are the ones kept: a sandbox and a live account under one name never pass for each other; one kept
// before they were read, or whose mode moved, is held for its person's yes over the account it landed on; the same id
// and mode go on at once, as before.
// Category: authority
// Attack: a connection signed for a sandbox signed in again on the live account of the same business name
// Refused: another id refused, nothing resumes; an id not kept or a mode moved held for a yes; the same id and mode connected
func TestASignInAgainIsBoundByTheAccountsIDAndModeNotItsName(t *testing.T) {
	sandbox := `{"data":{"response":{"id":"acct_1SyntheticSandbox","name":"Demo Shop"}},"successful":true}`
	live := `{"data":{"response":{"id":"acct_1SyntheticLive","name":"Demo Shop"}},"successful":true}`
	inTest := `{"data":{"object":"balance","livemode":false},"successful":true}`
	inLive := `{"data":{"object":"balance","livemode":true},"successful":true}`
	for _, c := range []struct {
		name, keptID, keptMode, who, balance, then, mode string
	}{
		{"the same id and mode", "acct_1SyntheticSandbox", "test", sandbox, inTest, "connected", ""},
		{"a live account with the sandbox's name", "acct_1SyntheticSandbox", "test", live, inLive, "refused", ""},
		{"the same id, its mode moved to live", "acct_1SyntheticSandbox", "test", sandbox, inLive, "held", "live"},
		{"kept before its id was read", "", "", live, inLive, "held", "live"},
		{"kept before its id, its mode seen on a call", "", "live", live, inLive, "held", "live"},
		{"a mode that wasn't read", "acct_1SyntheticSandbox", "test", sandbox, `{"data":{"error":"no"},"successful":false}`, "held", "unread"},
		{"the new account's read gives no id", "acct_1SyntheticSandbox", "test", `{"data":{"response":{"name":"Demo Shop"}},"successful":true}`, inTest, "refused", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, f, g := sameFixture(t, c.keptID, c.keptMode, c.who, c.balance)
			st, out := signInAgain(t, e, f, g)
			after, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
			switch c.then {
			case "connected":
				if st != 200 || after.Status != StatusConnected || after.FreshLanded != nil {
					t.Fatalf("%d %v, %s", st, out, after.Status)
				}
			case "refused":
				if st == 200 || after.Status == StatusConnected || after.Reconnect || after.Request.Connector.Account != g.Request.Connector.Account {
					t.Fatalf("%d %v, %s on %q", st, out, after.Status, after.Request.Connector.Account)
				}
			case "held":
				landed, _ := out["fresh_landed"].(map[string]any)
				if st != 200 || landed == nil || landed["mode"] != c.mode || after.Status == StatusConnected || after.statusListed() != StatusNeedsReconnect {
					t.Fatalf("%d %v, %s", st, out, after.Status)
				}
				// Its person's yes over it connects this connection alone, on the new sign-in.
				right := phonesLanded(landed["vendor_account"].(string), c.mode, []freshMove{{ID: g.ID, Taf: "Refund requests"}})
				if st, out := connectLanded(e, g, right); st != 200 || out["status"] != StatusConnected {
					t.Fatalf("the yes over it: %d %v", st, out)
				}
				a, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
				if a.Status != StatusConnected || a.Request.Connector.Account != a.Connector.Account || a.Reconnect || len(a.FreshList) != 0 {
					t.Fatalf("after the yes: %s, bound %q, on %q, list %v", a.Status, a.Request.Connector.Account, a.Connector.Account, a.FreshList)
				}
				// Connected again on its own account, as a sign-in again is, and never as a fresh one.
				if last := a.Events[len(a.Events)-1].What; !strings.HasPrefix(last, "signed in again on ") {
					t.Fatalf("its record says %q", last)
				}
			}
		})
	}
}

// An app without modes is bound by its login: one kept goes on where it's the same and is refused where it isn't, and one
// kept before it was read goes on where the name kept is that very login, and asks where it's only a display name.
func TestASignInAgainOfAnAppWithoutModesIsBoundByItsLogin(t *testing.T) {
	for _, c := range []struct{ name, keptID, who, then string }{
		{"the same login kept", "someone@example.com", `{"data":{"response":{"id":"someone@example.com"}},"successful":true}`, "connected"},
		{"another login", "someone@example.com", `{"data":{"response":{"id":"other@example.com"}},"successful":true}`, "refused"},
		{"kept before, under its login", "", `{"data":{"response":{"id":"Demo Shop"}},"successful":true}`, "connected"},
		{"kept before, under a display name", "", `{"data":{"response":{"id":"someone@example.com"}},"successful":true}`, "held"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, f, g := sameFixture(t, c.keptID, "", c.who, "")
			st, out := signInAgain(t, e, f, g)
			after, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
			got := "refused"
			switch {
			case st == 200 && after.Status == StatusConnected:
				got = "connected"
			case st == 200 && out["fresh_landed"] != nil && out["fresh_landed"].(map[string]any)["mode"] == "none":
				got = "held"
			}
			if got != c.then {
				t.Fatalf("%s, want %s: %d %v", got, c.then, st, out)
			}
		})
	}
}

// With the switch off, the same path is bound the same way, and what would be held can't be, since no phone draws its
// yes yet: it isn't reconnected, and its person connects the app again. A sandbox's connection never goes back to work
// on a live account under its name, whatever the switch.
// Category: authority
// Attack: a Stripe connection signed in on test, signed out, then signed in again on the live account of the same name,
// with the switch off
// Refused: another id refused; one kept before its id refused; the same id and mode connected as before
func TestWithTheSwitchOffASignInAgainIsStillBoundByItsID(t *testing.T) {
	sandbox := `{"data":{"response":{"id":"acct_1SyntheticSandbox","name":"Demo Shop"}},"successful":true}`
	live := `{"data":{"response":{"id":"acct_1SyntheticLive","name":"Demo Shop"}},"successful":true}`
	inTest := `{"data":{"object":"balance","livemode":false},"successful":true}`
	inLive := `{"data":{"object":"balance","livemode":true},"successful":true}`
	for _, c := range []struct {
		name, keptID, keptMode, who, balance string
		connected                            bool
	}{
		{"the same id and mode", "acct_1SyntheticSandbox", "test", sandbox, inTest, true},
		{"a live account with the sandbox's name", "acct_1SyntheticSandbox", "test", live, inLive, false},
		{"kept before its id was read", "", "test", live, inLive, false},
		{"the same id, its mode moved to live", "acct_1SyntheticSandbox", "test", sandbox, inLive, false},
		{"the new account's read gives no id", "acct_1SyntheticSandbox", "test", `{"data":{"response":{"name":"Demo Shop"}},"successful":true}`, inTest, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, f, g := sameFixture(t, c.keptID, c.keptMode, c.who, c.balance)
			e.s.FreshLanded = false
			st, out := signInAgain(t, e, f, g)
			after, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
			if got := st == 200 && after.Status == StatusConnected; got != c.connected {
				t.Fatalf("connected %v, want %v: %d %v", got, c.connected, st, out)
			}
			if !c.connected && (after.Status != StatusNeedsReconnect || after.Reconnect || after.FreshLanded != nil || after.Request.Connector.Account != g.Request.Connector.Account) {
				t.Fatalf("not reconnected, but left %s, reconnect %v, held %v, bound %q", after.Status, after.Reconnect, after.FreshLanded != nil, after.Request.Connector.Account)
			}
			// What its person reads is true and leads somewhere: no name tells them which account, since the names matched,
			// so they're told to remove access and connect again, never to sign in again as that same name.
			if said, _ := out["words"].(string); !c.connected && (!strings.Contains(said, "can't sign in again on this connection") || strings.Contains(said, "Demo Shop")) {
				t.Fatalf("the person reads %q (code %v)", said, out["code"])
			}
		})
	}
}

// An app whose account read gives no id or login, or that planque has no read for, is told by its name alone, and two
// accounts can share a name (two companies, or one company's sandbox and production). With the switch off a sign-in again
// goes on by the name as before; with it on nothing moves, as a fresh sign-in whose account can't be named: its person
// connects the app again, and no yes is bound to a name.
// Category: authority
// Attack: a connection signed for one company signed in again on another company of the same name, with the switch on
// Refused: not reconnected, nothing held for a yes, the connection left as it was
func TestASignInAgainToldByItsNameAloneMovesNothingWithTheSwitchOn(t *testing.T) {
	who := `{"data":{"response":{"id":"9130000000000001","name":"Demo Shop"}},"successful":true}`
	for _, c := range []struct {
		name      string
		noRead    bool // outside the who-am-I table, or in it with no id
		switchOn  bool
		connected bool
	}{
		{"a read with no id, the switch off", false, false, true},
		{"a read with no id, the switch on", false, true, false},
		{"no read at all, the switch off", true, false, true},
		{"no read at all, the switch on", true, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, f, g := sameFixture(t, "", "", who, "")
			entry := whoAmI["desk_demo"]
			entry.ID = ""
			whoAmI["desk_demo"] = entry
			if c.noRead {
				delete(whoAmI, "desk_demo")
			}
			e.s.FreshLanded = c.switchOn
			st, out := signInAgain(t, e, f, g)
			after, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
			if got := st == 200 && after.Status == StatusConnected; got != c.connected {
				t.Fatalf("connected %v, want %v: %d %v", got, c.connected, st, out)
			}
			if c.connected {
				return
			}
			if after.FreshLanded != nil || out["fresh_landed"] != nil || after.Reconnect || after.Status != StatusNeedsReconnect || after.Request.Connector.Account != g.Request.Connector.Account {
				t.Fatalf("held or moved: %d %v, %s, held %v, bound %q", st, out, after.Status, after.FreshLanded != nil, after.Request.Connector.Account)
			}
			if said, _ := out["words"].(string); !strings.Contains(said, "can't sign in again on this connection") || strings.Contains(said, "Demo Shop") {
				t.Fatalf("the person reads %q (code %v)", said, out["code"])
			}
		})
	}
}
