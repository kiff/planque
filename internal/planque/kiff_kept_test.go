package planque

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A removal KIFF doesn't finish is never answered as done: the grant is
// disconnected at once (nothing calls through it, its sign-in is revoked),
// the tools KIFF kept stay on it, the answer is 502 kiff_kept naming them by
// title, the owner's list shows it as ending with Remove again, and only
// the owner's signed retry ends the rest.
func TestARemovalKIFFDoesntFinishIsAnsweredAsNotDoneAndOnlyASignedRetryEndsIt(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	kept := g.Tools[0].Name
	e.kiff.KeepOnRemove = map[string]bool{kept: true}

	st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, "")
	if st != 502 || out["code"] != "kiff_kept" {
		t.Fatalf("a removal KIFF didn't finish: %d %v, want 502 kiff_kept", st, out)
	}
	if names, _ := out["kept"].([]any); len(names) != 1 || names[0] != kept {
		t.Fatalf("kept: %v, want [%s]", out["kept"], kept)
	}
	title := g.Tools[0].Title
	if title == "" {
		title = g.Tools[0].ToolRequest.Title
	}
	if words, _ := out["words"].(string); !strings.Contains(words, title) || !strings.Contains(words, "Remove access") || strings.Contains(words, kept+" ") {
		t.Fatalf("words: %q, want the tool's title %q and Remove access", words, title)
	}

	// Disconnected all the same: access has stopped.
	got, err := e.s.loadGrant(ctx, tenant, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusDisconnected || len(got.KIFFKept) != 1 || got.KIFFKept[0] != kept {
		t.Fatalf("stored: %s %v, want disconnected with %s kept", got.Status, got.KIFFKept, kept)
	}
	if a, r := e.vendor.Live(); a != 0 || r != 0 {
		t.Fatalf("the vendor still honours %d access and %d refresh tokens", a, r)
	}
	if st := e.relayCallRaw(g); st != 401 {
		t.Fatalf("the relay after the removal: %d, want 401", st)
	}
	// KIFF still lists the kept tool, and a taf's call on it through KIFF
	// reaches planque, which serves nothing on a disconnected grant.
	if n := len(e.kiff.Connections(tenant)); n != 1 {
		t.Fatalf("KIFF lists %d tools, want the 1 it kept", n)
	}
	if res, err := e.kiff.Call(ctx, "k_taf", kept, map[string]any{}); err == nil && res.Decision == "allowed" && !strings.Contains(string(res.Result), `"isError":true`) {
		t.Fatalf("a call on the kept tool went through: %s", res.Result)
	}

	// The owner's list shows it as ending, with Remove again.
	st, out = e.do("GET", "/v1/accounts/"+tenant+"/grants", nil, e.phone, "")
	rows, _ := out["grants"].([]any)
	if st != 200 || len(rows) != 1 {
		t.Fatalf("list: %d %v, want the ending grant", st, out)
	}
	row := rows[0].(map[string]any)
	health, _ := row["health"].(map[string]any)
	actions, _ := row["actions"].([]any)
	if row["status"] != StatusEnding || health["state"] != HealthEnding || health["words"] != "Access stopped. Removal not finished." || health["ok"] == true {
		t.Fatalf("row: status %v, health %v", row["status"], health)
	}
	if len(actions) != 1 {
		t.Fatalf("actions: %v, want Remove again", actions)
	}
	if a := actions[0].(map[string]any); a["id"] != ActionRemoveUnfinished || a["how"] != "delete" || a["words"] != "Remove access" {
		t.Fatalf("action: %v", a)
	}

	// Only the owner's signed retry ends it: an agent's isn't taken.
	if st, _ := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, nil, "k_setup"); st != 401 {
		t.Fatalf("an agent's retry: %d, want 401", st)
	}
	// (A second later each time: the same signed request twice is refused as a replay.)
	time.Sleep(1100 * time.Millisecond)
	if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 502 || out["code"] != "kiff_kept" {
		t.Fatalf("a signed retry KIFF still refuses: %d %v", st, out)
	}

	// KIFF answers: the signed retry ends the rest.
	e.kiff.KeepOnRemove = nil
	time.Sleep(1100 * time.Millisecond)
	st, out = e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, "")
	if st != 200 || out["status"] != StatusDisconnected {
		t.Fatalf("the retry: %d %v, want 200 disconnected", st, out)
	}
	if got, _ = e.s.loadGrant(ctx, tenant, g.ID); len(got.KIFFKept) != 0 {
		t.Fatalf("still kept: %v", got.KIFFKept)
	}
	if n := len(e.kiff.Connections(tenant)); n != 0 {
		t.Fatalf("KIFF still lists %d tools", n)
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants", nil, e.phone, ""); st != 200 || len(out["grants"].([]any)) != 0 {
		t.Fatalf("list after the retry: %d %v, want none", st, out)
	}
	var whats []string
	for _, ev := range got.Events {
		whats = append(whats, ev.What)
	}
	for _, want := range []string{"KIFF kept " + kept, "removal tried again", "removal finished"} {
		if !strings.Contains(strings.Join(whats, "\n"), want) {
			t.Errorf("record lacks %q: %v", want, whats)
		}
	}
}

// A removal KIFF finishes reads as before: 200, nothing kept, gone from
// the list.
func TestARemovalKIFFFinishesIsAnsweredAsBefore(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, "")
	if st != 200 || out["status"] != StatusDisconnected {
		t.Fatalf("disconnect: %d %v", st, out)
	}
	if got, _ := e.s.loadGrant(context.Background(), tenant, g.ID); len(got.KIFFKept) != 0 {
		t.Fatalf("kept: %v", got.KIFFKept)
	}
	time.Sleep(1100 * time.Millisecond)
	if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 || out["status"] != StatusDisconnected {
		t.Fatalf("a second removal: %d %v, want 200 as today", st, out)
	}
}
