package planque

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/store"
)

// keptOutside is a table that keeps each definition of a grant's record beside it, whatever writes the record.
type keptOutside struct{ store.KV }

func (k keptOutside) Put(ctx context.Context, it store.Item, c store.Cond) error {
	var g Grant
	if !strings.HasPrefix(it.SK, "GRANT#") && !strings.HasPrefix(it.SK, "LIVE#") || json.Unmarshal(it.Doc, &g) != nil || g.ID == "" {
		return k.KV.Put(ctx, it, c)
	}
	// A record that a test wrote in an older form stays as it came.
	if same, err := json.Marshal(&g); err != nil || !jsonEqual(same, it.Doc) {
		return k.KV.Put(ctx, it, c)
	}
	for d := range g.definitions() {
		if *d.kept != nil {
			continue
		}
		var names connector.Kept
		out := func(name *string, b []byte) {
			if len(b) == 0 || string(b) == "null" {
				return
			}
			*name = definitionName(b)
			if err := k.KV.Put(ctx, store.Item{PK: it.PK, SK: skDefinition(*name), Doc: slices.Clone(b)}, store.Cond{}); err != nil {
				panic(err)
			}
			*d.kept = &names
		}
		out(&names.Description, []byte(*d.description))
		out(&names.InputSchema, *d.fields)
		*d.description, *d.fields = "", nil
		if d.vendorsOwn != nil {
			out(&names.VendorInputSchema, *d.vendorsOwn)
			*d.vendorsOwn = nil
		}
	}
	doc, err := json.Marshal(&g)
	if err != nil {
		return err
	}
	it.Doc = doc
	return k.KV.Put(ctx, it, c)
}

const longNumber = `{"type":"object","properties":{"n":{"type":"integer","maximum":9223372036854775807}}}`

// fullRecord is a grant with a definition at every place that holds one, two of them alike.
func fullRecord(tenant, id, words string) *Grant {
	tool := connector.Tool{Slug: "MAIL_READ", Name: "Read", Description: words, InputSchema: json.RawMessage(longNumber)}
	granted := GrantedTool{ToolRequest: ToolRequest{Name: "mail_read", Tool: "MAIL_READ"}, Description: words, InputSchema: json.RawMessage(longNumber),
		VendorInputSchema: json.RawMessage(`{"type":"object","title":"the app's own"}`), Connector: &tool}
	return &Grant{ID: id, Tenant: tenant, Status: StatusConnected, Said: "asked", Request: Request{Connector: &ConnectorRequest{Provider: "p", Toolkit: "mail", Tools: []connector.Tool{tool}}},
		Connector: &ConnectorState{Tools: []connector.Tool{tool}}, Tools: []GrantedTool{granted}, Pending: []GrantedTool{granted},
		Catalog: []CatalogTool{{Name: "MAIL_READ", Description: words, InputSchema: json.RawMessage(longNumber)}}}
}

func putOutside(t *testing.T, kv store.KV, g *Grant) []byte {
	t.Helper()
	doc, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	if err := (keptOutside{kv}).Put(context.Background(), store.Item{PK: tenantPK(g.Tenant), SK: skGrant(g.ID), Doc: doc, Ver: 1}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	return doc
}

// Every field of a record that holds what a tool is stands among its definitions, so none can be kept outside and never put back.
func TestEveryPlaceOfADefinitionIsRead(t *testing.T) {
	held := 0
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Slice:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		case reflect.Struct:
			if v.FieldByName("InputSchema").IsValid() {
				held++
				if !v.FieldByName("Kept").IsValid() {
					t.Errorf("%s holds a definition and no name for one kept outside", v.Type())
				}
			}
			for i := range v.NumField() {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		}
	}
	g := fullRecord(tenant, "grt_1", "Reads the mails")
	walk(reflect.ValueOf(g))
	n := 0
	for range g.definitions() {
		n++
	}
	if held != 7 || n != held {
		t.Errorf("%d places hold a definition, %d are read", held, n)
	}
}

// Invariant: a definition put back is the one that was signed, byte for byte, from its own account
// Category: integrity
// Attack: another text stands under a definition's name, or it's there under another account alone
// Refused: the grant isn't whole; nothing of it is guessed, and its other definitions are there
func TestADefinitionIsPutBackAsItWasOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		do    func(kv *store.Memory, pk, sk string)
		whole bool
	}{
		"as it was": {func(*store.Memory, string, string) {}, true},
		"gone":      {func(kv *store.Memory, pk, sk string) { _, _, _ = kv.Delete(ctx, pk, sk) }, false},
		"changed": {func(kv *store.Memory, pk, sk string) {
			_ = kv.Put(ctx, store.Item{PK: pk, SK: sk, Doc: []byte("Sends the mails")}, store.Cond{})
		}, false},
		"in another account alone": {func(kv *store.Memory, pk, sk string) {
			it, _, _ := kv.Get(ctx, pk, sk)
			_, _, _ = kv.Delete(ctx, pk, sk)
			it.PK = tenantPK("tnt_other")
			_ = kv.Put(ctx, it, store.Cond{})
		}, false},
	} {
		kv := &store.Memory{}
		s := &Server{KV: kv}
		was := putOutside(t, kv, fullRecord(tenant, "grt_1", "Reads the mails"))
		if it, _, _ := kv.Get(ctx, tenantPK(tenant), skGrant("grt_1")); bytes.Contains(it.Doc, []byte("Reads the mails")) || bytes.Contains(it.Doc, []byte("9223372036854775807")) {
			t.Fatalf("the record still holds a definition: %s", it.Doc)
		}
		c.do(kv, tenantPK(tenant), skDefinition(definitionName([]byte("Reads the mails"))))
		g, err := s.loadGrant(ctx, tenant, "grt_1")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if g.whole() != c.whole {
			t.Errorf("%s: whole is %v", name, g.whole())
		}
		now, _ := json.Marshal(g)
		if c.whole && !bytes.Equal(now, was) {
			t.Errorf("%s: put back otherwise:\n%s\n%s", name, now, was)
		}
		if !c.whole && (bytes.Contains(now, []byte("Sends the mails")) || string(g.Tools[0].InputSchema) != longNumber) {
			t.Errorf("%s: %s", name, now)
		}
	}
}

// A definition that was lost is kept again as soon as its connection has it again, as its app says it: a name in the record
// isn't taken for a definition that stands there.
func TestALostDefinitionIsKeptAgain(t *testing.T) {
	ctx, kv := context.Background(), &store.Memory{}
	s := &Server{KV: kv}
	putOutside(t, kv, fullRecord(tenant, "grt_1", "Reads the mails"))
	sk := skDefinition(definitionName([]byte("Reads the mails")))
	if _, _, err := kv.Delete(ctx, tenantPK(tenant), sk); err != nil {
		t.Fatal(err)
	}
	g, err := s.loadGrant(ctx, tenant, "grt_1")
	if err != nil || g.whole() {
		t.Fatalf("with its definition gone: whole %v, %v", err == nil && g.whole(), err)
	}
	again := fullRecord(tenant, "grt_1", "Reads the mails")
	g.Request, g.Connector, g.Tools, g.Pending, g.Catalog = again.Request, again.Connector, again.Tools, again.Pending, again.Catalog
	if err := s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	if g, err = s.loadGrant(ctx, tenant, "grt_1"); err != nil || !g.whole() {
		t.Fatalf("given again by its app, it isn't whole at the next read: %v", err)
	}
}

// A grant that isn't whole loses nothing when it's saved: it's whole again once its definition is back. It gets no nearer to
// being used meanwhile, and can be ended.
func TestAGrantThatIsntWholeLosesNothing(t *testing.T) {
	ctx, kv := context.Background(), &store.Memory{}
	s := &Server{KV: kv}
	was := putOutside(t, kv, fullRecord(tenant, "grt_1", "Reads the mails"))
	sk := skDefinition(definitionName([]byte("Reads the mails")))
	it, _, _ := kv.Delete(ctx, tenantPK(tenant), sk)
	g, err := s.loadGrant(ctx, tenant, "grt_1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.saveGrant(ctx, g); err != nil {
		t.Fatalf("saved for another reason: %v", err)
	}
	g.Status = StatusApproved
	if err := s.saveGrant(ctx, g); err == nil || !strings.Contains(err.Error(), "nothing was approved") {
		t.Fatalf("approved with a tool nobody can read: %v", err)
	}
	_ = kv.Put(ctx, it, store.Cond{})
	back, err := s.loadGrant(ctx, tenant, "grt_1")
	if err != nil {
		t.Fatal(err)
	}
	if now, _ := json.Marshal(back); !back.whole() || !bytes.Equal(now, was) {
		t.Fatalf("not as it was: %s", now)
	}
	_, _, _ = kv.Delete(ctx, tenantPK(tenant), sk)
	if g, err = s.loadGrant(ctx, tenant, "grt_1"); err != nil {
		t.Fatal(err)
	}
	g.Status = StatusDisconnected
	if err := s.saveGrant(ctx, g); err != nil {
		t.Fatalf("it can't be ended: %v", err)
	}
}

// KIFF is told of a connection's tools only while each can be read.
func TestAToolNobodyCanReadIsntListed(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	putOutside(t, e.kv, fullRecord(tenant, "grt_1", "Reads the mails"))
	listed := func() int {
		g, err := e.s.loadGrant(ctx, tenant, "grt_1")
		if err != nil {
			t.Fatal(err)
		}
		return len(e.s.relayTools(ctx, g))
	}
	if n := listed(); n != 2 {
		t.Fatalf("%d tools listed, not its one and the one that waits", n)
	}
	_, _, _ = e.kv.Delete(ctx, tenantPK(tenant), skDefinition(definitionName([]byte("Reads the mails"))))
	if n := listed(); n != 0 {
		t.Fatalf("%d tools listed that nobody can read", n)
	}
}

// readsOf counts what is read of the definitions.
type readsOf struct {
	store.KV
	definitions, all atomic.Int32 // each request for some of them; and those for all of an account's alone
}

func (r *readsOf) Get(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	if strings.HasPrefix(sk, skDefinition("")) {
		r.definitions.Add(1)
	}
	return r.KV.Get(ctx, pk, sk)
}

func (r *readsOf) GetAll(ctx context.Context, pk string, sks []string) ([]store.Item, error) {
	if len(sks) > 0 && strings.HasPrefix(sks[0], skDefinition("")) {
		r.definitions.Add(1)
	}
	return r.KV.GetAll(ctx, pk, sks)
}

func (r *readsOf) Query(ctx context.Context, pk, prefix string) ([]store.Item, error) {
	if strings.HasPrefix(prefix, skDefinition("")) {
		r.definitions.Add(1)
		r.all.Add(1)
	}
	return r.KV.Query(ctx, pk, prefix)
}

// One connection is read with its own definitions, however many they are, in one request, and never with all of the account's; a list reads the
// account's all at once, and none by itself.
func TestOneConnectionReadsItsOwnDefinitionsAlone(t *testing.T) {
	ctx, kv := context.Background(), &readsOf{KV: &store.Memory{}}
	s := &Server{KV: kv}
	many := fullRecord(tenant, "grt_1", "Reads the mails")
	for i := range 20 {
		many.Catalog = append(many.Catalog, CatalogTool{Name: "MAIL_" + strconv.Itoa(i), Description: "Does thing " + strconv.Itoa(i), InputSchema: json.RawMessage(longNumber)})
	}
	was := putOutside(t, kv.KV, many)
	putOutside(t, kv.KV, fullRecord(tenant, "grt_2", "Another app's"))
	g, err := s.loadGrant(ctx, tenant, "grt_1")
	if err != nil {
		t.Fatal(err)
	}
	if now, _ := json.Marshal(g); !g.whole() || !bytes.Equal(now, was) {
		t.Fatalf("not as it was: %s", now)
	}
	if got := kv.definitions.Load(); got != 1 || kv.all.Load() != 0 {
		t.Fatalf("one connection of 23 definitions: %d requests, %d of all the account's", got, kv.all.Load())
	}
	kv.definitions.Store(0)
	gs := []*Grant{{}, {}}
	for i, id := range []string{"grt_1", "grt_2"} {
		it, _, _ := kv.Get(ctx, tenantPK(tenant), skGrant(id))
		if err := json.Unmarshal(it.Doc, gs[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.putBack(ctx, tenantPK(tenant), gs...); err != nil || !gs[0].whole() || !gs[1].whole() || kv.definitions.Load() != 1 || kv.all.Load() != 1 {
		t.Fatalf("a list of two: %d reads, %d of all: %v", kv.definitions.Load(), kv.all.Load(), err)
	}
}

// Whoever asks only whether a connection lives, or on which sign-in it is, reads its record and nothing of its tools: the hourly
// pass over kept sign-ins, and what a client says to the relay before it names a tool.
func TestWhatNeedsNoToolReadsNoDefinition(t *testing.T) {
	ctx, e := context.Background(), newEnv(t)
	kv := &readsOf{KV: e.kv}
	many := func(id string, status string) *Grant {
		g := fullRecord(tenant, id, "Reads the mails of "+id)
		g.Status, g.Request.Tenant = status, tenant
		g.Request.Kind, g.Request.Server, g.Request.Connector, g.Connector = KindAPIKey, "https://api.example", nil, nil
		for i := range 20 {
			g.Catalog = append(g.Catalog, CatalogTool{Name: "MAIL_" + strconv.Itoa(i), Description: id + " does thing " + strconv.Itoa(i), InputSchema: json.RawMessage(longNumber)})
		}
		return g
	}
	var ended []*Grant
	for i := range 5 {
		g := many("grt_ended_"+strconv.Itoa(i), StatusDisconnected)
		if err := e.s.saveGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
		if err := putDoc(ctx, e.kv, store.Item{PK: pkKept, SK: keptSK(tenant, g.ID)}, keptFor{For: "grt_gone", Since: int64(1000 + i)}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		ended = append(ended, g)
	}
	e.s.KV = kv
	if n, err := e.s.SweepKept(ctx); err != nil || n != 5 || kv.definitions.Load() != 0 {
		t.Fatalf("a pass over 5: %d given back, %v, %d reads of a definition", n, err, kv.definitions.Load())
	}
	// Given back and saved with nothing of its tools read, each is whole for whoever reads it so.
	for _, was := range ended {
		if g, err := e.s.loadGrant(ctx, tenant, was.ID); err != nil || !g.whole() || !reflect.DeepEqual(g.Catalog, was.Catalog) || !reflect.DeepEqual(g.Tools, was.Tools) {
			t.Fatalf("%s after the pass: %v", was.ID, err)
		}
	}

	g := e.connect()
	const transport = "transport-of-the-test"
	sum := sha256.Sum256([]byte(transport))
	g.Transports = append(g.Transports, hex.EncodeToString(sum[:]))
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	say := func(message string) string {
		kv.definitions.Store(0)
		r := httptest.NewRequest("POST", "/", strings.NewReader(message))
		r.SetPathValue("tenant", tenant)
		r.SetPathValue("id", g.ID)
		r.Header.Set("Authorization", "Bearer "+transport)
		w := httptest.NewRecorder()
		e.s.relay(w, r)
		return strconv.Itoa(w.Code) + " " + w.Body.String()
	}
	for _, m := range []string{"server/discover", "initialize", "ping", "planque/purchase_result"} {
		if got := say(`{"jsonrpc":"2.0","id":1,"method":"` + m + `","params":{}}`); !strings.HasPrefix(got, "200 ") || kv.definitions.Load() != 0 {
			t.Errorf("%s: %d reads of a definition, %s", m, kv.definitions.Load(), got)
		}
	}
	if got := say(`{"jsonrpc":"2.0","method":"notifications/initialized"}`); !strings.HasPrefix(got, "202") || kv.definitions.Load() != 0 {
		t.Errorf("a notification: %d reads of a definition, %s", kv.definitions.Load(), got)
	}
	if got := say(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); !strings.Contains(got, `"name":"create_refund"`) || kv.definitions.Load() == 0 {
		t.Errorf("the tools: %d reads of a definition, %s", kv.definitions.Load(), got)
	}
	if got := say(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_refund","arguments":{}}}`); !strings.Contains(got, CodePermitInvalid) || kv.definitions.Load() == 0 {
		t.Errorf("a call with no permit: %d reads of a definition, %s", kv.definitions.Load(), got)
	}
}

// Through the server: the account's connections read no definition; the owner's list and a taf's call do, as they were; and
// a connection with one missing keeps its row in the list, beside the others, and is refused at the call as planque's fault.
func TestAConnectionWhoseDefinitionsAreKeptOutside(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	_, before := e.do("GET", "/v1/accounts/"+tenant+"/grants", nil, e.phone, "")
	it, _, _ := e.kv.Get(context.Background(), tenantPK(tenant), skGrant(g.ID))
	if err := (keptOutside{e.kv}).Put(context.Background(), it, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	kv := &readsOf{KV: e.kv}
	e.s.KV = kv
	// The first list tells KIFF again what an older connection's tools are, once, and so reads them; no list after it does.
	e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, "k_admin")
	kv.definitions.Store(0)
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, "k_admin"); st != 200 || len(out["connections"].([]any)) != 1 || kv.definitions.Load() != 0 {
		t.Fatalf("the connections: %d, %d reads of a definition, %v", st, kv.definitions.Load(), out)
	}
	_, after := e.do("GET", "/v1/accounts/"+tenant+"/grants?n=2", nil, e.phone, "")
	if before["grants"] == nil || after["grants"] == nil {
		t.Fatalf("the owner's list: %v", after)
	}
	was, now := before["grants"].([]any)[0].(map[string]any), after["grants"].([]any)[0].(map[string]any)
	// It reads only the definitions its rows draw from (the request's and the catalog's: rowsShow), none here.
	if !reflect.DeepEqual(was["request"], now["request"]) || was["digest"] != now["digest"] || !reflect.DeepEqual(was["tools"], now["tools"]) {
		t.Fatalf("the owner's list changed:\n%v\n%v", was, now)
	}
	call := func() string {
		res, err := e.kiff.Call(context.Background(), "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
		if err != nil {
			t.Fatal(err)
		}
		return res.Decision + " " + string(res.Result)
	}
	if got := call(); strings.Contains(got, CodeDefinitionLost) || !strings.HasPrefix(got, "allowed") {
		t.Fatalf("a call: %s", got)
	}
	// The call saved the grant, its definitions beside it.
	it, _, _ = e.kv.Get(context.Background(), tenantPK(tenant), skGrant(g.ID))
	if !bytes.Contains(it.Doc, []byte(`"kept"`)) || bytes.Contains(it.Doc, []byte(`"input_schema":{"type"`)) {
		t.Fatalf("saved with a definition in it: %s", it.Doc)
	}
	sent := len(e.vendor.Calls)
	all, _ := e.kv.Query(context.Background(), tenantPK(tenant), skDefinition(""))
	for _, d := range all {
		_, _, _ = e.kv.Delete(context.Background(), d.PK, d.SK)
	}
	if got := call(); !strings.Contains(got, CodeDefinitionLost) || !strings.Contains(got, "planque's fault") || len(e.vendor.Calls) != sent {
		t.Fatalf("a call with no definition: %s", got)
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants?n=3", nil, e.phone, ""); st != http.StatusOK || len(out["grants"].([]any)) != 1 {
		t.Fatalf("the list with one that isn't whole: %d %v", st, out)
	}
}

// writesOf counts the definitions written, and refuses them while down.
type writesOf struct {
	store.KV
	definitions atomic.Int32
	down        bool
}

func (w *writesOf) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if strings.HasPrefix(it.SK, skDefinition("")) {
		if w.down {
			return errors.New("the table is down")
		}
		w.definitions.Add(1)
	}
	return w.KV.Put(ctx, it, c)
}

func count(t *testing.T, kv store.KV, prefix string) int {
	t.Helper()
	items, err := kv.Query(context.Background(), tenantPK(tenant), prefix)
	if err != nil {
		t.Fatal(err)
	}
	return len(items)
}

// Each definition of an account is kept once, however many places and connections hold it, and a save writes only those that
// its record didn't name. Where a definition can't be written, neither is the record that would name it.
func TestADefinitionIsWrittenOnce(t *testing.T) {
	ctx, kv := context.Background(), &writesOf{KV: &store.Memory{}}
	s := &Server{KV: kv}
	a, b := fullRecord(tenant, "grt_1", "Reads the mails"), fullRecord(tenant, "grt_2", "Reads the mails")
	was, _ := json.Marshal(a)
	for _, g := range []*Grant{a, b} {
		if err := s.saveGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(t, kv, skDefinition("")); n != 3 {
		t.Fatalf("%d definitions of two connections to one app, want the words, the fields and the app's own fields", n)
	}
	if now, _ := json.Marshal(a); !bytes.Equal(now, was) {
		t.Fatalf("a save changed the grant in hand: %s", now)
	}
	g, err := s.loadGrant(ctx, tenant, "grt_1")
	if err != nil {
		t.Fatal(err)
	}
	kv.definitions.Store(0)
	g.event(time.Now(), "called")
	if err := s.saveGrant(ctx, g); err != nil || kv.definitions.Load() != 0 {
		t.Fatalf("a save of the same tools wrote %d definitions, %v", kv.definitions.Load(), err)
	}
	g.Catalog[0].Description = "Reads the mails, and their files"
	kv.down = true
	if err := s.saveGrant(ctx, g); err == nil {
		t.Fatal("saved, with a name and nothing behind it")
	}
	kv.down = false
	if err := s.saveGrant(ctx, g); err != nil || kv.definitions.Load() != 1 {
		t.Fatalf("one new definition: %d written, %v", kv.definitions.Load(), err)
	}
	if g, err = s.loadGrant(ctx, tenant, "grt_1"); err != nil || !g.whole() || g.Catalog[0].Description != "Reads the mails, and their files" {
		t.Fatalf("%v, whole %v", err, g.whole())
	}
}

// The records from before are written again a few at each list, and read the same all the while.
func TestAListMovesAFewOlderRecords(t *testing.T) {
	ctx, kv := context.Background(), &store.Memory{}
	s := &Server{KV: kv}
	was := map[string][]byte{}
	for _, id := range []string{"grt_1", "grt_2", "grt_3", "grt_4", "grt_5", "grt_6"} {
		doc, _ := json.Marshal(fullRecord(tenant, id, "Reads the mails"))
		was[id] = doc
		if err := kv.Put(ctx, store.Item{PK: tenantPK(tenant), SK: skGrant(id), Doc: doc, Ver: 1}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	for list, left := range []int{2, 0, 0} {
		items, _ := kv.Query(ctx, tenantPK(tenant), "GRANT#")
		gs, err := s.grantsOf(ctx, tenant, items)
		if err != nil {
			t.Fatal(err)
		}
		s.moveOutside(ctx, gs)
		inside := 0
		for _, g := range gs {
			if now, _ := json.Marshal(g); !bytes.Equal(now, was[g.ID]) {
				t.Fatalf("list %d reads %s otherwise", list+1, g.ID)
			}
			it, _, _ := kv.Get(ctx, tenantPK(tenant), skGrant(g.ID))
			if bytes.Contains(it.Doc, []byte("Reads the mails")) {
				inside++
			}
			if it.Ver > 2 {
				t.Errorf("%s was written %d times", g.ID, it.Ver-1)
			}
		}
		if inside != left {
			t.Errorf("after list %d, %d records hold their definitions, want %d", list+1, inside, left)
		}
	}
}

// Invariant: a definition that a record names is never taken away, and one that none has named for a day is
// Category: integrity
// Attack: a record comes to name it while the account is looked through, or a record can't be read
// Refused: it stays, and so does everything where what is named isn't known
func TestOnlyADefinitionNobodyNamesIsTakenAway(t *testing.T) {
	ctx := context.Background()
	start := time.Now().Add(-25 * time.Hour) // the table goes by the clock
	left := []byte("Reads what a tool did before")
	for name, c := range map[string]struct {
		after time.Duration
		mend  func(kv *store.Memory)
		stays bool
	}{
		"a day later":  {after: 25 * time.Hour},
		"the same day": {after: 23 * time.Hour, stays: true},
		"a record can't be read": {after: 25 * time.Hour, stays: true, mend: func(kv *store.Memory) {
			_ = kv.Put(ctx, store.Item{PK: tenantPK(tenant), SK: skGrant("grt_9"), Doc: []byte("{"), Ver: 1}, store.Cond{})
		}},
		"seen today already": {after: 25 * time.Hour, stays: true, mend: func(kv *store.Memory) {
			_ = kv.Put(ctx, store.Item{PK: tenantPK(tenant), SK: skDefinitionsSeen, Doc: []byte("{}"), Ver: 1}, store.Cond{})
		}},
		"another account names it": {after: 25 * time.Hour, mend: func(kv *store.Memory) { putOutside(t, kv, fullRecord("tnt_other", "grt_1", string(left))) }},
	} {
		kv, now := &store.Memory{}, start
		s := &Server{KV: kv, Now: func() time.Time { return now }}
		if err := s.saveGrant(ctx, fullRecord(tenant, "grt_1", "Reads the mails")); err != nil {
			t.Fatal(err)
		}
		sk := skDefinition(definitionName(left))
		_ = kv.Put(ctx, store.Item{PK: tenantPK(tenant), SK: sk, Doc: left, Ver: start.Unix()}, store.Cond{})
		if c.mend != nil {
			c.mend(kv)
		}
		now = start.Add(c.after)
		err := s.dropUnnamed(ctx, tenant)
		if (err != nil) != (name == "a record can't be read") {
			t.Fatalf("%s: %v", name, err)
		}
		if _, there, _ := kv.Get(ctx, tenantPK(tenant), sk); there != c.stays {
			t.Errorf("%s: it's there %v", name, there)
		}
		if g, err := s.loadGrant(ctx, tenant, "grt_1"); err != nil || !g.whole() {
			t.Errorf("%s: a definition in use went, %v", name, err)
		}
	}
	// A save names it between the look and the taking away.
	kv, now := &store.Memory{}, start
	late := &namedLate{KV: kv}
	s := &Server{KV: late, Now: func() time.Time { return now }}
	if err := s.saveGrant(ctx, fullRecord(tenant, "grt_1", "Reads the mails")); err != nil {
		t.Fatal(err)
	}
	_ = kv.Put(ctx, store.Item{PK: tenantPK(tenant), SK: skDefinition(definitionName(left)), Doc: left, Ver: start.Unix()}, store.Cond{})
	now = start.Add(25 * time.Hour)
	late.then = func() {
		if err := (&Server{KV: kv, Now: s.Now}).saveGrant(ctx, fullRecord(tenant, "grt_2", string(left))); err != nil {
			t.Error(err)
		}
	}
	if err := s.dropUnnamed(ctx, tenant); err != nil {
		t.Fatal(err)
	}
	if g, err := s.loadGrant(ctx, tenant, "grt_2"); err != nil || !g.whole() {
		t.Fatalf("taken from under the record that came to name it: %v", err)
	}
}

// namedLate runs then once, after the account's live rows were read: the last read before anything goes.
type namedLate struct {
	store.KV
	then func()
}

func (n *namedLate) Query(ctx context.Context, pk, prefix string) ([]store.Item, error) {
	items, err := n.KV.Query(ctx, pk, prefix)
	if prefix == "LIVE#" && n.then != nil {
		n.then()
		n.then = nil
	}
	return items, err
}
