package planque

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
)

// slowRecords is a store whose read of records by key takes a while, as a long list's does.
type slowRecords struct {
	store.KV
	took time.Duration
}

func (k slowRecords) GetAll(ctx context.Context, pk string, sks []string) ([]store.Item, error) {
	time.Sleep(k.took)
	return k.KV.GetAll(ctx, pk, sks)
}

// The owner's list says where its time went, part by part: the index's query, the read of the records it names, decoding
// them, the definitions put back, and the rows; a slow read of the records shows in that part, and in no other.
func TestTheOwnersListSaysEachPartOfItsTime(t *testing.T) {
	e := newEnv(t)
	e.connect()
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants?n="+randomSuffix(), nil, e.phone, ""); st != 200 {
		t.Fatalf("the first list, which indexes: %d %v", st, out)
	}
	var l logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&l, nil))
	e.s.KV = slowRecords{e.s.KV, 60 * time.Millisecond}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants?n="+randomSuffix(), nil, e.phone, ""); st != 200 {
		t.Fatalf("list: %d %v", st, out)
	}
	var parts map[string]float64
	for _, b := range strings.Split(l.String(), "\n") {
		var m struct {
			Msg   string             `json:"msg"`
			Parts map[string]float64 `json:"parts"`
		}
		if json.Unmarshal([]byte(b), &m) == nil && m.Msg == "the owner's list" {
			parts = m.Parts
		}
	}
	for _, p := range []string{"index_ms", "records_ms", "decode_ms", "put_back_ms", "views_ms"} {
		if _, ok := parts[p]; !ok {
			t.Fatalf("the list's line says no %s: %v", p, parts)
		}
	}
	if parts["records_ms"] < 60 || parts["index_ms"] >= 60 || parts["decode_ms"] >= 60 {
		t.Fatalf("a slow read of the records isn't in its own part: %v", parts)
	}
}

// The owner's list says how many records it saved again before its rows, and how long those writes took: none when nothing
// changed since the last list, and one for a request it ended, which nobody approved in its week.
func TestTheOwnersListSaysWhatItSavedBeforeItsRows(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	e.request()
	parts := func(d time.Duration) map[string]float64 {
		t.Helper()
		var l logLines
		e.s.Logger = slog.New(slog.NewJSONHandler(&l, nil))
		readGrants(t, e, d)
		for _, b := range strings.Split(l.String(), "\n") {
			var m struct {
				Msg   string             `json:"msg"`
				Parts map[string]float64 `json:"parts"`
			}
			if json.Unmarshal([]byte(b), &m) == nil && m.Msg == "the owner's list" {
				return m.Parts
			}
		}
		t.Fatal("no line for the owner's list")
		return nil
	}
	parts(0)
	if p := parts(time.Minute); p["saves"] != 0 {
		t.Fatalf("nothing changed, and the list says it saved: %v", p)
	} else if _, ok := p["writes_ms"]; !ok {
		t.Fatalf("the list's line says no writes_ms: %v", p)
	}
	if p := parts(pendingTTL + time.Hour); p["saves"] != 1 {
		t.Fatalf("the request ended past its week, and the list says it saved %v", p["saves"])
	}
}

// slowUses is a store whose query of an account's last uses takes a while.
type slowUses struct {
	store.KV
	took time.Duration
}

func (k slowUses) Query(ctx context.Context, pk, prefix string) ([]store.Item, error) {
	if prefix == "USED#" {
		time.Sleep(k.took)
	}
	return k.KV.Query(ctx, pk, prefix)
}

// The list's rows say their own parts too: the read of the account's last uses, every row's view, and of it each row's
// words, terms and digest. A slow read of the last uses shows in that part, and in none of the rows'.
func TestTheOwnersListSaysWhatItsRowsTook(t *testing.T) {
	e := newEnv(t)
	e.connect()
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants?n="+randomSuffix(), nil, e.phone, ""); st != 200 {
		t.Fatalf("the first list, which indexes: %d %v", st, out)
	}
	var l logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&l, nil))
	e.s.KV = slowUses{e.s.KV, 60 * time.Millisecond}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants?n="+randomSuffix(), nil, e.phone, ""); st != 200 {
		t.Fatalf("list: %d %v", st, out)
	}
	var parts map[string]float64
	for _, b := range strings.Split(l.String(), "\n") {
		var m struct {
			Msg   string             `json:"msg"`
			Parts map[string]float64 `json:"parts"`
		}
		if json.Unmarshal([]byte(b), &m) == nil && m.Msg == "the owner's list" {
			parts = m.Parts
		}
	}
	for _, p := range []string{"uses_ms", "rows_ms", "text_ms", "terms_ms", "digest_ms"} {
		if _, ok := parts[p]; !ok {
			t.Fatalf("the list's line says no %s: %v", p, parts)
		}
	}
	if parts["uses_ms"] < 60 || parts["rows_ms"] >= 60 || parts["views_ms"] < parts["uses_ms"] {
		t.Fatalf("a slow read of the last uses isn't in its own part: %v", parts)
	}
}
