package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kiff/planque/internal/store"
)

// countingList counts the records a route takes from the store, however it asks.
type countingList struct {
	store.KV
	c chan int
}

func (k countingList) Query(ctx context.Context, pk, prefix string) ([]store.Item, error) {
	items, err := k.KV.Query(ctx, pk, prefix)
	k.c <- <-k.c + len(items)
	return items, err
}

func (k countingList) QueryLive(ctx context.Context, live string) ([]store.Item, error) {
	items, err := k.KV.QueryLive(ctx, live)
	k.c <- <-k.c + len(items)
	return items, err
}

func (k countingList) Get(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	k.c <- <-k.c + 1
	return k.KV.Get(ctx, pk, sk)
}

func (k countingList) GetAll(ctx context.Context, pk string, sks []string) ([]store.Item, error) {
	items, err := k.KV.GetAll(ctx, pk, sks)
	k.c <- <-k.c + len(items)
	return items, err
}

// asking counts the requests a route makes for records of the store, whatever each brings.
type asking struct {
	store.KV
	n *atomic.Int64
}

func (k asking) Get(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	k.n.Add(1)
	return k.KV.Get(ctx, pk, sk)
}

func (k asking) GetAll(ctx context.Context, pk string, sks []string) ([]store.Item, error) {
	k.n.Add(1)
	return k.KV.GetAll(ctx, pk, sks)
}

// listed is the owner's list, each grant with its status.
func listed(t *testing.T, e *env, query string) map[string]string {
	t.Helper()
	readGrants(t, e, 0) // moves the phone's clock on, so no two signatures are the same
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants"+query, nil, e.phone, "")
	if st != 200 {
		t.Fatalf("the list: %d %v", st, out)
	}
	got := map[string]string{}
	for _, g := range out["grants"].([]any) {
		g := g.(map[string]any)
		got[g["id"].(string)] = g["status"].(string)
	}
	return got
}

// ends saves n grants with these statuses, one after the other.
func ends(t *testing.T, s *Server, n int, status string, kept ...string) {
	t.Helper()
	for i := range n {
		g := &Grant{ID: fmt.Sprintf("grt_%s%d_%d", status, len(kept), i), Tenant: tenant, Status: status, SignedIn: true, KIFFKept: kept,
			Request: Request{CatalogEntry: "gmail-key@1", Tenant: tenant}}
		if err := s.saveGrant(t.Context(), g); err != nil {
			t.Fatal(err)
		}
	}
}

// Invariant: what the owner's list costs doesn't grow with the connections an account has ended
// Category: reliability
// Attack: an account ran many connections for a while; each read of its list took them all and threw them away, later than a card in a chat can wait
// Refused: the ended ones aren't read. One that failed stays in the list, and so does one whose tools KIFF still holds
func TestTheListReadsWhatItShows(t *testing.T) {
	read := func(ended int) (int, map[string]string) {
		e, f := newConnectorFixture(t)
		connectConnector(t, e, f)
		e.s.LiveIndex = true
		ends(t, e.s, ended, StatusDisconnected)
		ends(t, e.s, 2, StatusFailed)
		ends(t, e.s, 1, StatusDisconnected, "gmail_send")
		first := listed(t, e, "") // the account's records from before the index, keyed once
		c := make(chan int, 1)
		c <- 0
		e.s.KV = countingList{KV: e.s.KV, c: c}
		got := listed(t, e, "")
		if fmt.Sprint(first) != fmt.Sprint(got) {
			t.Fatalf("the first read lists %v, the next %v", first, got)
		}
		return <-c, got
	}
	few, small := read(5)
	many, big := read(200)
	if len(big) != 4 || len(small) != 4 || big["grt_failed0_0"] != StatusFailed || big["grt_disconnected1_0"] != StatusEnding || big["grt_disconnected0_0"] != "" {
		t.Fatalf("listed %v and %v", small, big)
	}
	if few != many {
		t.Fatalf("a list read %d records at 5 ended connections and %d at 200", few, many)
	}
}

// Invariant: what an account's connections cost to read doesn't grow with those it has ended, for a chat's start as for the owner's list
// Category: reliability
// Attack: an account made and removed hundreds of tafs; Home and each new chat with Coach read all their connections and threw them away
// Refused: the ended ones aren't read, with the same answer as when they were
func TestAnAccountsConnectionsReadTheLiveOnesAlone(t *testing.T) {
	read := func(ended int, index bool) (int, string) {
		e, f := newConnectorFixture(t)
		connectConnector(t, e, f)
		e.s.LiveIndex = index
		ends(t, e.s, ended, StatusDisconnected)
		ends(t, e.s, 2, StatusFailed)
		ends(t, e.s, 1, StatusDisconnected, "gmail_send")
		var line bytes.Buffer
		e.s.Logger = slog.New(slog.NewJSONHandler(&line, nil))
		said := func() string {
			line.Reset()
			st, out := e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, "k_setup")
			if rows, _ := out["connections"].([]any); st != 200 || len(rows) != 1 {
				t.Fatalf("the connections: %d %v", st, out)
			}
			return fmt.Sprint(out)
		}
		first := said() // the account's records from before the index, keyed once
		c := make(chan int, 1)
		c <- 0
		e.s.KV = countingList{KV: e.s.KV, c: c}
		if again := said(); again != first {
			t.Fatalf("the first read has %s, the next %s", first, again)
		}
		if got := line.String(); !strings.Contains(got, `"msg":"the account's connections"`) || !strings.Contains(got, `"rows":1`) || !strings.Contains(got, `"query_ms":`) || strings.Contains(got, tenant) {
			t.Fatalf("the log: %s", got)
		}
		return <-c, first
	}
	few, _ := read(5, true)
	many, said := read(200, true)
	if few != many {
		t.Fatalf("%d records read at 5 ended connections and %d at 200", few, many)
	}
	if all, was := read(200, false); all <= many || len(was) != len(said) {
		t.Fatalf("without the index: %d records and %s, with it %d and %s", all, was, many, said)
	}
}

// Invariant: the list's connections are read in one request, however many there are
// Category: reliability
// Attack: somebody connects eighty apps; each opening of their list signs and sends eighty reads, and a card in a chat waits for them
// Refused: the index says which they are, and one request brings them
func TestTheListAsksForItsConnectionsOnce(t *testing.T) {
	asked := func(n int) int64 {
		e, f := newConnectorFixture(t)
		connectConnector(t, e, f)
		e.s.LiveIndex = true
		ends(t, e.s, n-1, StatusFailed)
		listed(t, e, "") // the account's records from before the index, keyed once
		k := asking{KV: e.s.KV, n: new(atomic.Int64)}
		e.s.KV = k
		if got := listed(t, e, ""); len(got) != n {
			t.Fatalf("%d of %d listed", len(got), n)
		}
		return k.n.Load()
	}
	if few, many := asked(3), asked(80); few != many {
		t.Fatalf("%d requests for 3 connections, and %d for 80", few, many)
	}
}

// Asked for them, the ended ones are there, with the index or without.
func TestTheListHasTheEndedOnesWhenAsked(t *testing.T) {
	for _, index := range []bool{true, false} {
		e, f := newConnectorFixture(t)
		connectConnector(t, e, f)
		e.s.LiveIndex = index
		ends(t, e.s, 3, StatusDisconnected)
		if got := listed(t, e, ""); len(got) != 1 {
			t.Fatalf("index %v: the list: %v", index, got)
		}
		if got := listed(t, e, "?include=disconnected"); len(got) != 4 {
			t.Fatalf("index %v: asked for the ended ones: %v", index, got)
		}
	}
}

// lateIndex answers the live index as it was, as an eventually consistent one may.
type lateIndex struct {
	store.KV
	was map[string][]store.Item
}

func (k lateIndex) QueryLiveKeys(_ context.Context, live string) ([]store.Item, error) {
	return k.was[live], nil
}

// Invariant: a connection just signed, or just ended, never reads in the list as it was
// Category: reliability
// Attack: the index is a moment behind the table, and a card asks for a signature that was given
// Refused: the index says which connections, and each is read from the table itself
func TestTheListSaysWhatTheTableSays(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	e.s.LiveIndex = true
	ends(t, e.s, 1, StatusPending)
	listed(t, e, "")
	was := map[string][]store.Item{}
	for _, key := range []string{tenant, doneKey(tenant)} {
		was[key], _ = e.s.KV.QueryLiveKeys(t.Context(), key)
	}
	for _, it := range was[tenant] {
		if it.Doc != nil {
			t.Fatal("the index's keys came with their records")
		}
	}
	e.s.KV = lateIndex{KV: e.s.KV, was: was}
	now, err := e.s.loadGrant(t.Context(), tenant, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	now.Status = StatusDisconnected
	other, err := e.s.loadGrant(t.Context(), tenant, "grt_pending0_0")
	if err != nil {
		t.Fatal(err)
	}
	other.Status = StatusConnected
	for _, g := range []*Grant{now, other} {
		if err := e.s.saveGrant(t.Context(), g); err != nil {
			t.Fatal(err)
		}
	}
	if got := listed(t, e, ""); fmt.Sprint(got) != fmt.Sprint(map[string]string{other.ID: StatusConnected}) {
		t.Fatalf("the list reads %v", got)
	}
}

// An account keyed when the index held live grants alone gets the rest of its list keyed once.
func TestAnAccountKeyedBeforeGetsItsWholeList(t *testing.T) {
	kv := &store.Memory{}
	s := &Server{KV: kv, LiveIndex: true}
	for id, status := range map[string]string{"grt_a": StatusConnected, "grt_b": StatusFailed, "grt_c": StatusDisconnected} {
		g := &Grant{ID: id, Tenant: tenant, Status: status, Request: Request{Tenant: tenant}}
		live := ""
		if g.live() {
			live = tenant
		}
		if err := putDoc(t.Context(), kv, store.Item{PK: tenantPK(tenant), SK: skGrant(id), Ver: 1, Live: live}, g, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := kv.Put(t.Context(), store.Item{PK: tenantPK(tenant), SK: skLiveIndexedGSI, Doc: []byte("{}"), Ver: 1}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		items, err := s.listRecords(t.Context(), tenant)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, it := range items {
			var g Grant
			_ = json.Unmarshal(it.Doc, &g)
			ids = append(ids, g.ID)
		}
		if fmt.Sprint(ids) != "[grt_a grt_b]" {
			t.Fatalf("listed %v", ids)
		}
	}
	if items, _ := s.liveGrants(t.Context(), tenant); len(items) != 1 {
		t.Fatalf("live: %d", len(items))
	}
}

// claims counts the tries to claim a vendor account's lookup.
type claims struct {
	store.KV
	tries *int
}

func (k claims) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if strings.HasPrefix(it.SK, skAccountLookup("")) {
		*k.tries++
	}
	return k.KV.Put(ctx, it, c)
}

// Which vendor accounts were looked up this hour is one read: a list inside the hour tries no claim, however many there are.
func TestAListInsideTheHourClaimsNothing(t *testing.T) {
	e, f := newConnectorFixture(t)
	connectConnector(t, e, f)
	tries := 0
	e.s.KV = claims{KV: e.s.KV, tries: &tries}
	readGrants(t, e, 0)
	if tries != 1 {
		t.Fatalf("the first list tried %d claims, want the one account's", tries)
	}
	readGrants(t, e, 0)
	if tries != 1 {
		t.Fatalf("a list inside the hour tried %d claims more", tries-1)
	}
}
