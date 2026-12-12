package planque

import (
	"fmt"
	"testing"
)

// Past the cap, the apps the account has a connection to stay in the list
// wherever they sort: an owner never loses sight of what they connected to
// because the catalog grew. The rest keep the order given.
func TestTheCatalogCapKeepsTheAccountsOwnConnections(t *testing.T) {
	var entries []catalogEntryView
	for i := 0; i < 350; i++ {
		entries = append(entries, catalogEntryView{Entry: fmt.Sprintf("connector:composio:app%03d", i), State: "available"})
	}
	entries[349].State = "connected"
	entries[348].State = "needs_reconnect"
	kept, more := capCatalog(entries)
	if len(kept) != maxCatalogEntries || more != 50 {
		t.Fatalf("%d kept, %d more", len(kept), more)
	}
	has := func(id string) bool {
		for _, e := range kept {
			if e.Entry == id {
				return true
			}
		}
		return false
	}
	if !has("connector:composio:app349") || !has("connector:composio:app348") {
		t.Error("an app the account is connected to dropped out of the list")
	}
	if !has("connector:composio:app297") || has("connector:composio:app298") {
		t.Error("the rest didn't keep the order given")
	}
	if few, none := capCatalog(entries[:10]); len(few) != 10 || none != 0 {
		t.Errorf("a short list was cut: %d %d", len(few), none)
	}
}

// Exactly the cap is no cut; one more is cut by one.
func TestTheCatalogCapCutsOnlyPastTheLimit(t *testing.T) {
	for n, wantMore := range map[int]int{maxCatalogEntries: 0, maxCatalogEntries + 1: 1} {
		var entries []catalogEntryView
		for i := 0; i < n; i++ {
			entries = append(entries, catalogEntryView{Entry: fmt.Sprintf("connector:composio:app%03d", i), State: "available"})
		}
		kept, more := capCatalog(entries)
		if len(kept) != maxCatalogEntries || more != wantMore {
			t.Errorf("%d entries: %d kept, %d more, want %d kept, %d more", n, len(kept), more, maxCatalogEntries, wantMore)
		}
	}
}

// Past the cap, the apps people connect first stay too, in AppsFirst's
// order, after the account's own: a managed catalog that grows past the cap
// never drops Teams or HubSpot because they sort late.
func TestTheCatalogCapKeepsTheAppsPeopleConnectFirst(t *testing.T) {
	var entries []catalogEntryView
	for i := 0; i < 400; i++ {
		entries = append(entries, catalogEntryView{Entry: fmt.Sprintf("connector:composio:app%03d", i), Vendor: fmt.Sprintf("app%03d", i), State: "available"})
	}
	entries = append(entries,
		catalogEntryView{Entry: "connector:composio:zz_mine", Vendor: "zz_mine", State: "connected"},
		catalogEntryView{Entry: "connector:composio:microsoft_teams", Vendor: "microsoft_teams", State: "available"},
		catalogEntryView{Entry: "connector:composio:hubspot", Vendor: "hubspot", State: "available"},
		catalogEntryView{Entry: "stripe", Vendor: "Stripe", State: "available"},
	)
	kept, more := capCatalog(entries)
	if len(kept) != maxCatalogEntries || more != len(entries)-maxCatalogEntries {
		t.Fatalf("%d kept, %d more", len(kept), more)
	}
	if kept[0].Entry != "connector:composio:zz_mine" {
		t.Errorf("the account's own app isn't first: %s", kept[0].Entry)
	}
	order := []string{"stripe", "connector:composio:hubspot", "connector:composio:microsoft_teams", "connector:composio:app000"}
	for i, want := range order {
		if kept[1+i].Entry != want {
			t.Errorf("place %d: %s, want %s", 1+i, kept[1+i].Entry, want)
		}
	}
	if firstRank(catalogEntryView{Vendor: "app399"}) != len(AppsFirst) {
		t.Error("an app not in AppsFirst has a place in it")
	}
}
