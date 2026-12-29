package planque

import (
	"context"
	"encoding/json"
	"net/url"
	"reflect"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/store"
)

// aConnectionWithEveryKindOfTool is e's connection with a request narrowed by the catalog's own words for its fixed value, tools
// granted and tools added and waiting, each definition kept beside the record.
func aConnectionWithEveryKindOfTool(t *testing.T, e *env) *Grant {
	t.Helper()
	ctx := context.Background()
	g, err := e.s.loadGrant(ctx, tenant, e.connect().ID)
	if err != nil {
		t.Fatal(err)
	}
	schema := json.RawMessage(`{"type":"object","properties":{"folder":{"type":"string","description":"The folder the mails are read from"}}}`)
	g.Catalog = append(g.Catalog, CatalogTool{Name: "MAIL_LIST", Description: "Lists the mails of a folder", InputSchema: schema})
	narrowed := ToolRequest{Name: "mail_list", Tool: "MAIL_LIST", Fixed: map[string]json.RawMessage{"folder": json.RawMessage(`"INBOX"`)}}
	g.Request.Tools = append(g.Request.Tools, narrowed)
	granted := GrantedTool{ToolRequest: narrowed, Description: "Lists the mails of a folder, as granted", InputSchema: json.RawMessage(`{"type":"object","title":"as granted"}`),
		Connector: &connector.Tool{Slug: "MAIL_LIST", Name: "List", Description: "Lists the mails", InputSchema: schema}}
	g.Tools = append(g.Tools, granted)
	waiting := granted
	waiting.Name, waiting.Description = "mail_list_more", "Lists more of the mails"
	g.Pending = append(g.Pending, waiting)
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	it, _, _ := e.kv.Get(ctx, tenantPK(tenant), skGrant(g.ID))
	var stored Grant
	if err := json.Unmarshal(it.Doc, &stored); err != nil || stored.Tools[len(stored.Tools)-1].Kept == nil || stored.Catalog[len(stored.Catalog)-1].Kept == nil {
		t.Fatalf("the definitions aren't kept beside the record: %s", it.Doc)
	}
	return g
}

// The owner's list answers what it answered when every definition was put back, row for row: the request each app checks the
// digest over, its words, its terms (which the catalog's own words for a fixed value are part of), its tools and what waits.
func TestTheListAnswersAsBefore(t *testing.T) {
	e := newEnv(t)
	aConnectionWithEveryKindOfTool(t, e)
	list := func(n string) map[string]any {
		t.Helper()
		st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants?n="+n, nil, e.phone, "")
		if st != 200 || len(out["grants"].([]any)) != 1 {
			t.Fatalf("the list: %d %v", st, out)
		}
		return out["grants"].([]any)[0].(map[string]any)
	}
	shows := rowsShow
	rowsShow = nil
	whole := list("1")
	rowsShow = shows
	row := list("2")
	if !reflect.DeepEqual(whole, row) {
		t.Fatalf("the row changed:\n%v\n%v", whole, row)
	}
	terms, _ := json.Marshal(row["terms"])
	if !json.Valid(terms) || !contains(string(terms), "The folder the mails are read from") || row["digest"] == "" || row["text"] == "" {
		t.Fatalf("the terms don't carry the catalog's words, or the row has no digest or words: %s", terms)
	}
}

// The list reads no definition of a tool already granted or waiting: those are in a row by name alone.
func TestTheListReadsOnlyWhatItsRowsShow(t *testing.T) {
	e := newEnv(t)
	g := aConnectionWithEveryKindOfTool(t, e)
	// The first list of a day looks through the account for definitions nobody names (dropUnnamed): not this one.
	e.do("GET", "/v1/accounts/"+tenant+"/grants?n=0", nil, e.phone, "")
	kv := &namedReads{KV: e.kv, names: map[string]bool{}}
	e.s.KV = kv
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/grants?n=1", nil, e.phone, ""); st != 200 {
		t.Fatalf("the list: %d", st)
	}
	for _, p := range []string{"tools", "pending"} {
		for d := range g.definitions() {
			if d.place == p && kv.names[definitionName([]byte(*d.description))] && *d.description != "" {
				t.Errorf("the list read a %s definition: %q", p, *d.description)
			}
		}
	}
	if kv.all {
		t.Error("the list read every definition of the account")
	}
}

// One grant asked for by itself, as an approval signs it (?grant=&digest=), is read whole, through the same handler as the list.
func TestOneGrantAskedForIsReadWhole(t *testing.T) {
	e := newEnv(t)
	g := aConnectionWithEveryKindOfTool(t, e)
	kv := &namedReads{KV: e.kv, names: map[string]bool{}}
	e.s.KV = kv
	q := url.Values{"grant": {g.ID}, "digest": {g.Digest}}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants?"+q.Encode(), nil, e.phone, ""); st != 200 || len(out["grants"].([]any)) != 1 {
		t.Fatalf("one grant: %d %v", st, out)
	}
	if !kv.all && !kv.names[definitionName([]byte("Lists more of the mails"))] {
		t.Error("one grant asked for by itself wasn't read whole: the waiting tool's definition wasn't read")
	}
}

// What the list writes as it reads loses nothing: after a list that saved the grant, it's whole when read by itself, and every
// definition its record names still stands.
func TestWhatTheListWritesLosesNothing(t *testing.T) {
	e := newEnv(t)
	g := aConnectionWithEveryKindOfTool(t, e)
	ctx := context.Background()
	// The list writes this one again (moveOutside): a record from before, which holds its definitions in it.
	it, _, _ := e.kv.Get(ctx, tenantPK(tenant), skGrant(g.ID))
	var old Grant
	_ = json.Unmarshal(it.Doc, &old)
	if err := e.s.putBack(ctx, tenantPK(tenant), &old); err != nil || !old.whole() {
		t.Fatalf("not whole: %v", err)
	}
	doc, _ := json.Marshal(&old)
	if !contains(string(doc), "Lists more of the mails") {
		t.Fatalf("the record doesn't hold its definitions: %s", doc)
	}
	all, _ := e.kv.Query(ctx, tenantPK(tenant), skDefinition(""))
	for _, d := range all {
		_, _, _ = e.kv.Delete(ctx, d.PK, d.SK)
	}
	if err := e.kv.Put(ctx, store.Item{PK: it.PK, SK: it.SK, Doc: doc, Ver: it.Ver}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/grants?n=1", nil, e.phone, ""); st != 200 {
		t.Fatalf("the list: %d", st)
	}
	if it, _, _ = e.kv.Get(ctx, tenantPK(tenant), skGrant(g.ID)); contains(string(it.Doc), "Lists more of the mails") {
		t.Fatalf("the list didn't write the record again: %s", it.Doc)
	}
	read, err := e.s.loadGrant(ctx, tenant, g.ID)
	if err != nil || !read.whole() {
		t.Fatalf("after the list, the grant read by itself isn't whole: %v", err)
	}
	if len(read.Tools) != len(g.Tools) || read.Pending[len(read.Pending)-1].Description != "Lists more of the mails" || read.Catalog[len(read.Catalog)-1].Description != "Lists the mails of a folder" {
		t.Fatalf("after the list: %+v", read)
	}
}

// namedReads notes each definition read by its name, and whether all of an account's were read at once.
type namedReads struct {
	store.KV
	names map[string]bool
	all   bool
}

func (r *namedReads) GetAll(ctx context.Context, pk string, sks []string) ([]store.Item, error) {
	for _, sk := range sks {
		if n, ok := cutDefinition(sk); ok {
			r.names[n] = true
		}
	}
	return r.KV.GetAll(ctx, pk, sks)
}

func (r *namedReads) Query(ctx context.Context, pk, prefix string) ([]store.Item, error) {
	if prefix == skDefinition("") {
		r.all = true
	}
	return r.KV.Query(ctx, pk, prefix)
}

func cutDefinition(sk string) (string, bool) {
	if len(sk) > len(skDefinition("")) && sk[:len(skDefinition(""))] == skDefinition("") {
		return sk[len(skDefinition("")):], true
	}
	return "", false
}

func contains(s, sub string) bool {
	return len(sub) == 0 || len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
