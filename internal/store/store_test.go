package store

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/awsapi"
)

// An empty prefix queries the whole partition: DynamoDB refuses an empty
// begins_with value.
func TestDynamoQueryWithAnEmptyPrefix(t *testing.T) {
	var conds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var in struct {
			KeyConditionExpression    string
			ExpressionAttributeValues map[string]any
		}
		_ = json.Unmarshal(b, &in)
		conds = append(conds, in.KeyConditionExpression)
		if _, ok := in.ExpressionAttributeValues[":p"]; ok != strings.Contains(in.KeyConditionExpression, "begins_with") {
			t.Errorf("%q with values %v", in.KeyConditionExpression, in.ExpressionAttributeValues)
		}
		_, _ = io.WriteString(w, `{"Items":[]}`)
	}))
	defer srv.Close()
	d := &Dynamo{Table: "t", API: &awsapi.Client{Service: "dynamodb", Region: "eu-west-1", Target: "DynamoDB_20120810",
		JSONType: "application/x-amz-json-1.0", Endpoint: srv.URL,
		Creds: func() (awsapi.Credentials, error) {
			return awsapi.Credentials{AccessKey: "AKID", SecretKey: "secret"}, nil
		}}}
	for _, prefix := range []string{"", "GRANT#"} {
		if _, err := d.Query(context.Background(), "pk", prefix); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.QueryTo(context.Background(), "DUE", "2026-10-20T10:00:00Z#~#~"); err != nil {
		t.Fatal(err)
	}
	if len(conds) != 3 || conds[0] != "pk = :pk" || conds[1] != "pk = :pk AND begins_with(sk, :p)" || conds[2] != "pk = :pk AND sk <= :max" {
		t.Fatalf("conditions: %q", conds)
	}
}

// QueryTo reads a range up to its bound, in order, and nothing past it.
func TestMemoryQueryToStopsAtItsBound(t *testing.T) {
	m := &Memory{}
	for _, sk := range []string{"2026-10-20T09:00:00Z#a#1", "2026-10-20T11:00:00Z#a#2", "2026-10-20T10:00:00Z#b#3"} {
		if err := m.Put(context.Background(), Item{PK: "DUE", SK: sk, Doc: []byte("{}")}, Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := m.QueryTo(context.Background(), "DUE", "2026-10-20T10:00:00Z#~#~")
	if err != nil || len(got) != 2 || got[0].SK != "2026-10-20T09:00:00Z#a#1" || got[1].SK != "2026-10-20T10:00:00Z#b#3" {
		t.Fatalf("QueryTo = %+v %v", got, err)
	}
}

// A read is sent again when the connection drops before DynamoDB answers; a
// write isn't, since one whose answer was lost may already have landed.
func TestDynamoReadsAgainWhenTheConnectionDrops(t *testing.T) {
	// Written from the server's handler goroutines, read by the test.
	var mu sync.Mutex
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Header.Get("X-Amz-Target")
		mu.Lock()
		calls[target]++
		first := calls[target] == 1
		mu.Unlock()
		if first {
			// The connection drops with no answer: the client reads EOF.
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
			return
		}
		_, _ = io.WriteString(w, `{"Items":[],"Item":{"pk":{"S":"pk"},"sk":{"S":"sk"},"doc":{"S":"{}"}}}`)
	}))
	defer srv.Close()
	d := &Dynamo{Table: "t", API: &awsapi.Client{Service: "dynamodb", Region: "eu-west-1", Target: "DynamoDB_20120810",
		JSONType: "application/x-amz-json-1.0", Endpoint: srv.URL,
		Creds: func() (awsapi.Credentials, error) {
			return awsapi.Credentials{AccessKey: "AKID", SecretKey: "secret"}, nil
		}}}
	ctx := context.Background()
	if _, err := d.Query(ctx, "pk", "GRANT#"); err != nil {
		t.Fatalf("a query after one dropped connection: %v", err)
	}
	if _, _, err := d.Get(ctx, "pk", "sk"); err != nil {
		t.Fatalf("a get after one dropped connection: %v", err)
	}
	if err := d.Put(ctx, Item{PK: "pk", SK: "sk", Doc: []byte("{}")}, Cond{}); err == nil {
		t.Fatal("a put whose connection dropped succeeded: it must not be sent again")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls["DynamoDB_20120810.Query"] != 2 || calls["DynamoDB_20120810.GetItem"] != 2 || calls["DynamoDB_20120810.PutItem"] != 1 {
		t.Fatalf("calls: %v", calls)
	}
}

func testDynamo(url string) *Dynamo {
	return &Dynamo{Table: "t", API: &awsapi.Client{Service: "dynamodb", Region: "eu-west-1", Target: "DynamoDB_20120810",
		JSONType: "application/x-amz-json-1.0", Endpoint: url,
		Creds: func() (awsapi.Credentials, error) {
			return awsapi.Credentials{AccessKey: "AKID", SecretKey: "secret"}, nil
		}},
		Backoff: func(int) time.Duration { return 0 }}
}

// A throttled read is sent again, page by page, keeping its place; one that
// stays throttled fails after throttleTries. A throttled write is sent again
// too: DynamoDB wrote nothing (a write whose answer was lost never is).
func TestDynamoReadsAgainWhenThrottled(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	throttle := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, in)
		if throttle > 0 {
			throttle--
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"__type":"com.amazonaws.dynamodb.v20120810#ThrottlingException","message":"Throughput exceeds the current capacity"}`)
			return
		}
		if _, ok := in["ExclusiveStartKey"]; ok {
			_, _ = io.WriteString(w, `{"Items":[{"pk":{"S":"TENANT#a"},"sk":{"S":"OP#g#2"},"doc":{"B":"e30="}}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"Items":[{"pk":{"S":"TENANT#a"},"sk":{"S":"OP#g#1"},"doc":{"B":"e30="}}],"LastEvaluatedKey":{"pk":{"S":"TENANT#a"},"sk":{"S":"OP#g#1"}}}`)
	}))
	defer srv.Close()
	d, ctx := testDynamo(srv.URL), context.Background()
	mu.Lock()
	throttle = 2
	mu.Unlock()
	items, next, err := d.ScanPage(ctx, "OP#", "", 100)
	if err != nil || len(items) != 1 || items[0].SK != "OP#g#1" || next == "" {
		t.Fatalf("first page after two throttles: %v %q %v", items, next, err)
	}
	mu.Lock()
	first := bodies[len(bodies)-1]
	if len(bodies) != 3 || first["Limit"] != float64(100) || first["ConsistentRead"] != nil {
		t.Fatalf("calls %d, last %v: want 3 calls, Limit 100, eventually consistent", len(bodies), first)
	}
	throttle = 1
	mu.Unlock()
	items, next, err = d.ScanPage(ctx, "OP#", next, 100)
	if err != nil || len(items) != 1 || items[0].SK != "OP#g#2" || next != "" {
		t.Fatalf("second page from the cursor: %v %q %v", items, next, err)
	}
	mu.Lock()
	if start, _ := json.Marshal(bodies[len(bodies)-1]["ExclusiveStartKey"]); !strings.Contains(string(start), "OP#g#1") {
		t.Fatalf("the cursor wasn't sent: %s", start)
	}
	throttle = 100
	mu.Unlock()
	if _, _, err := d.ScanPage(ctx, "OP#", "", 100); !awsapi.Is(err, "ThrottlingException") {
		t.Fatalf("a read throttled every time: %v", err)
	}
	mu.Lock()
	n := len(bodies)
	mu.Unlock()
	// A throttle is DynamoDB's answer that nothing was written: a write it
	// throttled is sent again, a conditional one included, up to throttleTries.
	if err := d.Put(ctx, Item{PK: "pk", SK: "sk", Doc: []byte("{}")}, Cond{}); !awsapi.Is(err, "ThrottlingException") {
		t.Fatalf("a put throttled every time: %v", err)
	}
	mu.Lock()
	if len(bodies) != n+throttleTries {
		t.Fatalf("a put throttled every time was sent %d times, want %d", len(bodies)-n, throttleTries)
	}
	throttle, n = 1, len(bodies)
	mu.Unlock()
	ver := int64(1)
	if err := d.Put(ctx, Item{PK: "pk", SK: "sk", Doc: []byte("{}"), Ver: 2}, Cond{Ver: &ver}); err != nil {
		t.Fatalf("a conditional put throttled once: %v", err)
	}
	mu.Lock()
	if len(bodies) != n+2 {
		t.Fatalf("a put throttled once was sent %d times, want 2", len(bodies)-n)
	}
	throttle, n = 1, len(bodies)
	mu.Unlock()
	if _, _, err := d.Delete(ctx, "pk", "sk"); err != nil {
		t.Fatalf("a delete throttled once: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != n+2 {
		t.Fatalf("a delete throttled once was sent %d times, want 2", len(bodies)-n)
	}
}

// Memory's pages cover every pk, in order, each item once.
func TestMemoryScanPages(t *testing.T) {
	m, ctx := &Memory{}, context.Background()
	for _, k := range [][2]string{{"TENANT#b", "OP#1"}, {"TENANT#a", "OP#2"}, {"TENANT#a", "OP#1"}, {"TENANT#a", "GRANT#1"}} {
		if err := m.Put(ctx, Item{PK: k[0], SK: k[1], Doc: []byte("{}")}, Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	cursor := ""
	for range 10 {
		items, next, err := m.ScanPage(ctx, "OP#", cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			got = append(got, it.PK+" "+it.SK)
		}
		if cursor = next; cursor == "" {
			break
		}
	}
	if strings.Join(got, ",") != "TENANT#a OP#1,TENANT#a OP#2,TENANT#b OP#1" {
		t.Fatalf("pages: %v", got)
	}
}

// QueryLive lists the items carrying that live key, and only those: an item
// whose key is dropped leaves the index with the same write.
func TestMemoryQueryLiveListsTheKeyedItemsOnly(t *testing.T) {
	ctx := context.Background()
	m := &Memory{}
	put := func(sk, live string) {
		if err := m.Put(ctx, Item{PK: "A#t1", SK: sk, Doc: []byte("{}"), Ver: 1, Live: live}, Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	put("GRANT#1", "t1")
	put("GRANT#2", "")
	put("GRANT#3", "t2")
	got, err := m.QueryLive(ctx, "t1")
	if err != nil || len(got) != 1 || got[0].SK != "GRANT#1" || got[0].Live != "t1" {
		t.Fatalf("t1: %v %v", got, err)
	}
	put("GRANT#1", "")
	if got, _ := m.QueryLive(ctx, "t1"); len(got) != 0 {
		t.Fatalf("a dropped key is still listed: %v", got)
	}
	if got, _ := m.QueryLive(ctx, ""); len(got) != 0 {
		t.Fatalf("the empty key lists items: %v", got)
	}
}

// Dynamo writes "live" only when set, reads it back, and queries the live
// index by it (never consistently: an index can't be).
func TestDynamoLiveKeyAndIndexQuery(t *testing.T) {
	if enc := encode(Item{PK: "p", SK: "s"}); enc["live"] != nil {
		t.Fatalf("an unkeyed item wrote live: %v", enc)
	}
	enc := encode(Item{PK: "p", SK: "s", Live: "t1"})
	if fmt.Sprint(enc["live"]) != "map[S:t1]" {
		t.Fatalf("live written as %v", enc["live"])
	}
	s := "t1"
	if it := decode(map[string]attr{"live": {S: &s}}); it.Live != "t1" {
		t.Fatalf("live read back as %q", it.Live)
	}
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = io.WriteString(w, `{"Items":[]}`)
	}))
	defer srv.Close()
	d := &Dynamo{Table: "t", API: &awsapi.Client{Service: "dynamodb", Region: "eu-west-1", Target: "DynamoDB_20120810",
		JSONType: "application/x-amz-json-1.0", Endpoint: srv.URL,
		Creds: func() (awsapi.Credentials, error) {
			return awsapi.Credentials{AccessKey: "AKID", SecretKey: "secret"}, nil
		}}}
	if _, err := d.QueryLive(context.Background(), "t1"); err != nil {
		t.Fatal(err)
	}
	if got["IndexName"] != "live" || got["KeyConditionExpression"] != "live = :l" || got["ConsistentRead"] != nil {
		t.Fatalf("queried with %v", got)
	}
	if _, err := d.QueryLiveKeys(context.Background(), "t1"); err != nil {
		t.Fatal(err)
	}
	if got["IndexName"] != "live" || got["KeyConditionExpression"] != "live = :l" || got["ProjectionExpression"] != "pk, sk, #ttl" {
		t.Fatalf("queried its keys with %v", got)
	}
	got = nil
	if _, err := d.QueryKeys(context.Background(), "T#1", "LIVE#"); err != nil {
		t.Fatal(err)
	}
	if got["IndexName"] != nil || got["ConsistentRead"] != true || got["ProjectionExpression"] != "pk, sk, #ttl" ||
		got["KeyConditionExpression"] != "pk = :pk AND begins_with(sk, :p)" {
		t.Fatalf("queried a range's keys with %v", got)
	}
}

// A long read's hundreds are asked side by side, and its items come back in the order asked; a hundred refused whole is
// read each by itself, and the others as they were.
func TestDynamoReadsItsHundredsSideBySide(t *testing.T) {
	ctx := context.Background()
	var under, most atomic.Int32
	var refusedFirst atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := under.Add(1)
		defer under.Add(-1)
		for m := most.Load(); now > m && !most.CompareAndSwap(m, now); m = most.Load() {
		}
		action := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "DynamoDB_20120810.")
		var in struct {
			Key           map[string]attr
			TransactItems []struct{ Get struct{ Key map[string]attr } }
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		one := func(key map[string]attr) map[string]any {
			return map[string]any{"Item": encode(Item{PK: *key["pk"].S, SK: *key["sk"].S, Doc: []byte("{}")})}
		}
		if action == "GetItem" {
			_ = json.NewEncoder(w).Encode(one(in.Key))
			return
		}
		time.Sleep(50 * time.Millisecond) // long enough that three asked one after another never overlap
		if refusedFirst.Load() && *in.TransactItems[0].Get.Key["sk"].S == "k000" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"__type": "com.amazonaws.dynamodb.v20120810#TransactionCanceledException"})
			return
		}
		var all []map[string]any
		for _, g := range in.TransactItems {
			all = append(all, one(g.Get.Key))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Responses": all})
	}))
	defer srv.Close()
	d := testDynamo(srv.URL)
	var keys []string
	for i := range 227 {
		keys = append(keys, fmt.Sprintf("k%03d", i))
	}
	for _, refuse := range []bool{false, true} {
		refusedFirst.Store(refuse)
		most.Store(0)
		items, err := d.GetAll(ctx, "A#t1", keys)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, it := range items {
			got = append(got, it.SK)
		}
		if strings.Join(got, ",") != strings.Join(keys, ",") {
			t.Fatalf("refused %v: not each, in the order asked: %d items", refuse, len(got))
		}
		if most.Load() < 3 {
			t.Fatalf("refused %v: the three hundreds asked one after another (at most %d at once)", refuse, most.Load())
		}
	}
}

// Many items are read in one request, up to the hundred that DynamoDB takes; one that isn't there, or has expired, is left out.
func TestDynamoReadsManyInOneRequest(t *testing.T) {
	ctx := context.Background()
	var asked []string
	var refuse string
	var mu sync.Mutex // each by itself is side by side
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		action := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "DynamoDB_20120810.")
		var in struct {
			Key           map[string]attr
			TransactItems []struct{ Get struct{ Key map[string]attr } }
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		answer := func(key map[string]attr) map[string]any {
			switch sk := *key["sk"].S; sk {
			case "gone":
				return map[string]any{}
			case "expired":
				return map[string]any{"Item": encode(Item{PK: *key["pk"].S, SK: sk, Doc: []byte("{}"), TTL: 1})}
			default:
				return map[string]any{"Item": encode(Item{PK: *key["pk"].S, SK: sk, Doc: []byte("doc of " + sk)})}
			}
		}
		if action == "GetItem" {
			asked = append(asked, "one")
			if *in.Key["sk"].S == "unread" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"__type": "com.amazonaws.dynamodb.v20120810#AccessDeniedException"})
				return
			}
			_ = json.NewEncoder(w).Encode(answer(in.Key))
			return
		}
		asked = append(asked, action+" "+strconv.Itoa(len(in.TransactItems)))
		if refuse != "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"__type": "com.amazonaws.dynamodb.v20120810#" + refuse})
			return
		}
		var all []map[string]any
		for _, g := range in.TransactItems {
			all = append(all, answer(g.Get.Key))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Responses": all})
	}))
	defer srv.Close()
	d := testDynamo(srv.URL)
	read := func(sks ...string) string {
		t.Helper()
		asked = nil
		items, err := d.GetAll(ctx, "A#t1", sks)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, it := range items {
			if it.PK != "A#t1" || string(it.Doc) != "doc of "+it.SK {
				t.Fatalf("%+v", it)
			}
			got = append(got, it.SK)
		}
		return strings.Join(got, ",")
	}
	if got := read("a", "gone", "expired", "b"); got != "a,b" || strings.Join(asked, ",") != "TransactGetItems 4" {
		t.Fatalf("%q by %v", got, asked)
	}
	if read(); len(asked) != 0 {
		t.Fatalf("nothing asked for, and %v sent", asked)
	}
	var many []string
	for i := range 101 {
		many = append(many, "k"+strconv.Itoa(i))
	}
	if got := read(many...); got != strings.Join(many, ",") || strings.Join(slices.Sorted(slices.Values(asked)), ",") != "TransactGetItems 1,TransactGetItems 100" {
		t.Fatalf("101 items by %v", asked)
	}
	// Refused whole, for one that's being written or for their size: each by itself, and none is lost.
	for _, refuse = range []string{"TransactionCanceledException", "ValidationException"} {
		if got := read("a", "gone", "expired", "b"); got != "a,b" || strings.Join(asked, ",") != "TransactGetItems 4,one,one,one,one" {
			t.Fatalf("%s: %q by %v", refuse, got, asked)
		}
	}
	// Nor is one that can't be read by itself then: the whole is an error, and never the others alone.
	if items, err := d.GetAll(ctx, "A#t1", []string{"a", "unread", "b"}); err == nil || items != nil {
		t.Fatalf("one of three refused by itself read as %v, %v", items, err)
	}
	// One that can't be read at all is an error, and never "not there".
	srv.CloseClientConnections()
	srv.Close()
	if items, err := d.GetAll(ctx, "A#t1", []string{"a"}); err == nil {
		t.Fatalf("no answer read as %v", items)
	}
}
