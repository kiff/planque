package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/words"
)

var listReads int

// listRow is grant id as the owner's list shows it, read as an app reads
// it: signed by the phone, in e's language, in zone (none when "").
func listRow(t *testing.T, e *env, id, zone string) map[string]any {
	t.Helper()
	// Each read is its own signed request (a fresh URI), never a replay of the last.
	listReads++
	req, _ := http.NewRequest("GET", e.url+"/v1/accounts/"+tenant+"/grants?read="+strconv.Itoa(listReads), bytes.NewReader(nil))
	e.phone.Sign(req, tenant, nil)
	if e.lang != "" {
		req.Header.Set("Accept-Language", e.lang)
	}
	if zone != "" {
		req.Header.Set("X-Time-Zone", zone)
	}
	client := e.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Grants []map[string]any `json:"grants"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil {
		t.Fatalf("list: %d", resp.StatusCode)
	}
	for _, g := range out.Grants {
		if g["id"] == id {
			return g
		}
	}
	t.Fatalf("%s isn't listed", id)
	return nil
}

// actionIDs are a row's actions' ids, in order.
func actionIDs(row map[string]any) []string {
	out := []string{}
	for _, a := range row["actions"].([]any) {
		out = append(out, a.(map[string]any)["id"].(string))
	}
	return out
}

func action(row map[string]any, id string) map[string]any {
	for _, a := range row["actions"].([]any) {
		if m := a.(map[string]any); m["id"] == id {
			return m
		}
	}
	return nil
}

func health(row map[string]any) map[string]any { return row["health"].(map[string]any) }

// seen is what a person reads of a row: title, used by, health and actions.
func seen(row map[string]any) string {
	return mustJSONString(map[string]any{"title": row["title"], "used_by": row["used_by"], "health": row["health"], "actions": row["actions"]})
}

// The owner's leftover: a connection signed in with no tools chosen and no
// taf behind it offers only to remove it, says it's unfinished, and never
// offers Sign in again, which would answer "this connection is listed".
func TestAnUnfinishedConnectionOffersOnlyToRemoveIt(t *testing.T) {
	e, f := newConnectorFixture(t)
	id := listConnector(t, e, f)
	row := listRow(t, e, id, "")
	if got := actionIDs(row); len(got) != 1 || got[0] != ActionRemoveUnfinished {
		t.Fatalf("actions: %v", got)
	}
	if a := action(row, ActionRemoveUnfinished); a["words"] != "Remove unfinished connection" || a["how"] != "delete" {
		t.Fatalf("remove unfinished: %v", a)
	}
	if h := health(row); h["state"] != HealthUnfinished || h["ok"] != false || !strings.HasPrefix(h["words"].(string), "Unfinished · signed in on ") || !strings.Contains(h["words"].(string), "no taf uses it") {
		t.Fatalf("health: %v", h)
	}
	if u := row["used_by"].([]any); len(u) != 0 {
		t.Fatalf("used by: %v", u)
	}
	// The provider's id for the connection is in no field a person reads.
	if s := seen(row); strings.Contains(s, "account_demo") || strings.Contains(s, "ca_") {
		t.Fatalf("a provider id is shown: %s", s)
	}
}

// A working connection names the taf on it, says it works and when it was
// last used (in the owner's zone), and offers only Remove access, whose
// confirm names what stops. Before any call it says it isn't used yet.
func TestAWorkingConnectionSaysWhoUsesItAndWhenAndOffersOnlyRemove(t *testing.T) {
	e, f := newConnectorFixture(t)
	e.tafName = "Weekly news digest"
	g := connectConnector(t, e, f)
	taf, vendor := g.Request.AgentName, vendorName(g)
	if taf == "" {
		t.Fatal("the fixture's taf has no name")
	}
	row := listRow(t, e, g.ID, "Europe/Paris")
	if u := row["used_by"].([]any); len(u) != 1 || u[0] != taf {
		t.Fatalf("used by: %v", u)
	}
	if got := actionIDs(row); len(got) != 1 || got[0] != ActionRemove {
		t.Fatalf("actions: %v", got)
	}
	if a := action(row, ActionRemove); a["words"] != "Remove access" || a["how"] != "delete" || a["stops"] != taf+" will stop using "+vendor+"." {
		t.Fatalf("remove: %v", a)
	}
	if h := health(row); h["state"] != HealthWorking || h["ok"] != true || h["words"] != "Working · not used yet" {
		t.Fatalf("health before a call: %v", h)
	}

	args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_used"}`)
	permit := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: "op_used", Args: args})
	if got := mustJSONString(e.s.call(context.Background(), g, "reply_ticket", args, permit)); strings.Contains(got, `"isError":true`) {
		t.Fatalf("the call: %s", got)
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	want := "Working · last used " + e.s.now().In(paris).Format("15:04")
	if h := health(listRow(t, e, g.ID, "Europe/Paris")); h["words"] != want || h["at"] == nil {
		t.Fatalf("health after a call: %v, want %q", h, want)
	}
	// No zone named, or "Local" (the server's own): the time is said in UTC, and says so.
	for _, zone := range []string{"", "Local"} {
		if h := health(listRow(t, e, g.ID, zone)); h["words"] != "Working · last used "+e.s.now().UTC().Format("15:04")+" UTC" {
			t.Fatalf("health with zone %q: %v", zone, h)
		}
	}
}

// A call that fails isn't a use: the last use stays as it was.
func TestAFailedCallIsntALastUse(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	f.executeBody = `{"data":{"status_code":500,"message":"down"},"successful":false,"error":"vendor down"}`
	args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_fail"}`)
	permit := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: "op_fail", Args: args})
	_ = e.s.call(context.Background(), g, "reply_ticket", args, permit)
	if h := health(listRow(t, e, g.ID, "")); h["words"] != "Working · not used yet" {
		t.Fatalf("health after a failed call: %v", h)
	}
}

// A signed-out managed connection says when it was signed out (a 401 is the vendor
// no longer taking the sign-in, not an expiry) and offers
// Sign in again on itself (planque's approve) before Remove access; in the
// owner's language too.
func TestASignedOutConnectionOffersSignInAgainAndSaysWhen(t *testing.T) {
	e, f := newConnectorFixture(t)
	e.tafName = "Weekly news digest"
	g := connectConnector(t, e, f)
	signOut401(t, e, f, g)
	vendor := vendorName(g)
	row := listRow(t, e, g.ID, "Europe/Paris")
	if got := actionIDs(row); len(got) != 2 || got[0] != ActionSignInAgain || got[1] != ActionRemove {
		t.Fatalf("actions: %v", got)
	}
	if a := action(row, ActionSignInAgain); a["words"] != "Sign in again" || a["how"] != "approve" {
		t.Fatalf("sign in again: %v", a)
	}
	h := health(row)
	if h["state"] != HealthSignedOut || h["ok"] != false || !strings.HasPrefix(h["words"].(string), vendor+" was signed out on ") || strings.HasSuffix(h["words"].(string), "UTC") || h["at"] == nil {
		t.Fatalf("health: %v", h)
	}
	// A day said in UTC, with no zone named, says so too.
	if w := health(listRow(t, e, g.ID, ""))["words"].(string); !strings.HasSuffix(w, " UTC") {
		t.Fatalf("a day with no zone: %s", w)
	}
	if u := row["used_by"].([]any); len(u) != 1 || u[0] != g.Request.AgentName {
		t.Fatalf("used by: %v", u)
	}

	e.lang = "fr"
	row = listRow(t, e, g.ID, "Europe/Paris")
	if a := action(row, ActionSignInAgain); a["words"] != "Se reconnecter" {
		t.Fatalf("fr sign in again: %v", a)
	}
	if w := health(row)["words"].(string); !strings.HasPrefix(w, vendor+" a été déconnecté le ") {
		t.Fatalf("fr health: %s", w)
	}
}

// A signed-out managed connection whose account's name was never kept can't
// sign in again on that account (no new sign-in could be shown to be the
// same), so Connect apps offers Sign in again as a fresh sign-in: the row
// says so (reconnect: fresh), and the apps make the call it names. Without
// the action, a connection whose taf is gone from the owner's list has no
// door at all.
func TestASignedOutConnectionWithNoAccountNameOffersAFreshSignIn(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.noName = true
	g := connectConnector(t, e, f)
	signOut401(t, e, f, g)
	row := listRow(t, e, g.ID, "")
	if got := actionIDs(row); len(got) != 2 || got[0] != ActionSignInAgain || got[1] != ActionRemove {
		t.Fatalf("actions: %v", got)
	}
	if a := action(row, ActionSignInAgain); a["how"] != "approve" {
		t.Fatalf("sign in again: %v", a)
	}
	if row["reconnect"] != "fresh" {
		t.Fatalf("a connection with no name kept reads reconnect %v", row["reconnect"])
	}
}

// A connection its app signed out says when, beside status needs_reconnect, in the account's connections: what waits on its
// person is dated by it. One that's signed in says no such time.
func TestASignedOutConnectionSaysWhenInTheList(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	row := func() map[string]any {
		t.Helper()
		st, out := e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, "k_admin")
		if st != 200 || len(out["connections"].([]any)) != 1 {
			t.Fatalf("the connections: %d %v", st, out)
		}
		return out["connections"].([]any)[0].(map[string]any)
	}
	if c := row(); c["signed_out_at"] != nil {
		t.Fatalf("a connection signed in says it was signed out: %v", c)
	}
	ctx := context.Background()
	signOutByVendor(t, e, g)
	back, _ := e.s.loadGrant(ctx, tenant, g.ID)
	c := row()
	s, _ := c["signed_out_at"].(string)
	at, _ := time.Parse(time.RFC3339Nano, s)
	if c["status"] != StatusNeedsReconnect || back.SignedOutAt.IsZero() || !at.Equal(back.SignedOutAt) {
		t.Fatalf("signed out: %v, kept at %v", c, back.SignedOutAt)
	}
}

// Invariant: a connection its app signed out is asked again in words that say so first, then what a yes does now (a new
// sign-in), in the person's language, and never in the words of the day it was made on a sign-in it held then
// Category: words
// Attack: the card says "you're already signed in, no second sign-in" over a yes that opens a new sign-in
// Refused: the words a person reads and signs, and the digest over them, are the signed-out ones
func TestASignedOutConnectionIsAskedInWordsThatSaySo(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	if _, text := g.shown("en"); strings.Contains(text, "signed this connection out") {
		t.Fatalf("a connection signed in reads as signed out: %q", text)
	}
	signOutByVendor(t, e, g)
	back, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
	asked := requestText(words.Approve("en"), back.Request, false, "")
	for _, lang := range []string{"en", "fr", "cs"} {
		_, text := back.shown(lang)
		first := fmt.Sprintf(words.Approve(lang).SignedOutF, vendorName(back))
		if !strings.HasPrefix(text, first) {
			t.Errorf("%s: %q doesn't start with %q", lang, text, first)
		}
	}
	_, text := back.shown("en")
	if !strings.Contains(text, asked) || strings.Contains(text, "already signed in") {
		t.Fatalf("the words after it: %q", text)
	}
	d, err := back.digestIn("en")
	if err != nil {
		t.Fatal(err)
	}
	if lang, signed, ok := back.signed(d); !ok || lang != "en" || signed != text {
		t.Fatalf("the digest isn't over the words read: %v %q", ok, signed)
	}
}
