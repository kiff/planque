// Package store keeps planque's records: a small key-value table with
// conditional writes, which is all planque needs from DynamoDB. Memory is
// the same contract in one process, for tests and a self-hosted trial.
package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kiff/planque/internal/awsapi"
)

// Item is one record: a JSON document under (PK, SK), with a version for
// optimistic writes, an optional lease (unix ms) and an expiry (unix s).
type Item struct {
	PK, SK string
	Doc    []byte
	Ver    int64
	Lease  int64
	TTL    int64
	// Live, when set, puts the item in the live index under this key
	// (QueryLive); empty, it's not in it. The index is kept with the item in
	// the same write.
	Live string
}

// Cond is what must hold for a write to happen.
type Cond struct {
	// NotExists: no item has this key.
	NotExists bool
	// Ver: the stored item has this version.
	Ver *int64
	// LeaseFreeAt: the stored item's lease is absent or before this time
	// (unix ms).
	LeaseFreeAt int64
}

// ErrCondition: the write's condition did not hold.
var ErrCondition = errors.New("store: condition failed")

// KV is the table.
type KV interface {
	Get(ctx context.Context, pk, sk string) (Item, bool, error)
	// GetAll are the items under pk at sks, those of them that are there, in
	// as few requests as the table takes.
	GetAll(ctx context.Context, pk string, sks []string) ([]Item, error)
	Put(ctx context.Context, it Item, c Cond) error
	// Delete removes the item and returns it as it was, if it existed.
	Delete(ctx context.Context, pk, sk string) (Item, bool, error)
	// Query lists the items under pk whose SK starts with prefix.
	Query(ctx context.Context, pk, prefix string) ([]Item, error)
	// QueryKeys is Query with each item's key alone and no Doc: which items
	// there are, read consistently, for a reader that takes them itself.
	QueryKeys(ctx context.Context, pk, prefix string) ([]Item, error)
	// QueryLive lists the items whose Live is live, from the live index:
	// eventually consistent, so an item written a moment ago may be
	// missing, or read as it was.
	QueryLive(ctx context.Context, live string) ([]Item, error)
	// QueryLiveKeys is QueryLive with each item's key alone and no Doc, for a
	// reader that takes the items themselves from the table.
	QueryLiveKeys(ctx context.Context, live string) ([]Item, error)
	// QueryTo lists the items under pk whose SK is at most maxSK, in SK
	// order: reading a range never costs more than the range.
	QueryTo(ctx context.Context, pk, maxSK string) ([]Item, error)
	// ScanPage lists, across every pk, up to about limit items whose SK
	// starts with prefix, from start ("" for the first page), and the
	// cursor of the next page ("" once there's none). The whole table is
	// read page by page, so it's only for a one-time clean-up, which keeps
	// the cursor between runs.
	ScanPage(ctx context.Context, prefix, start string, limit int) (items []Item, next string, err error)
}

// Memory is KV in one process.
type Memory struct {
	mu    sync.Mutex
	items map[[2]string]Item
	Now   func() time.Time
}

func (m *Memory) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Memory) live(it Item) bool { return it.TTL == 0 || it.TTL > m.now().Unix() }

func (m *Memory) Get(_ context.Context, pk, sk string) (Item, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[[2]string{pk, sk}]
	if !ok || !m.live(it) {
		return Item{}, false, nil
	}
	it.Doc = slices.Clone(it.Doc)
	return it, true, nil
}

func (m *Memory) GetAll(ctx context.Context, pk string, sks []string) ([]Item, error) {
	var items []Item
	for _, sk := range sks {
		if it, ok, _ := m.Get(ctx, pk, sk); ok {
			items = append(items, it)
		}
	}
	return items, nil
}

func (m *Memory) Put(_ context.Context, it Item, c Cond) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = map[[2]string]Item{}
	}
	old, ok := m.items[[2]string{it.PK, it.SK}]
	ok = ok && m.live(old)
	if c.NotExists && ok {
		return ErrCondition
	}
	if c.Ver != nil && (!ok || old.Ver != *c.Ver) {
		return ErrCondition
	}
	if c.LeaseFreeAt != 0 && ok && old.Lease != 0 && old.Lease >= c.LeaseFreeAt {
		return ErrCondition
	}
	it.Doc = slices.Clone(it.Doc)
	m.items[[2]string{it.PK, it.SK}] = it
	return nil
}

func (m *Memory) Delete(_ context.Context, pk, sk string) (Item, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[[2]string{pk, sk}]
	delete(m.items, [2]string{pk, sk})
	return it, ok && m.live(it), nil
}

func (m *Memory) Query(_ context.Context, pk, prefix string) ([]Item, error) {
	return m.list(pk, func(sk string) bool { return strings.HasPrefix(sk, prefix) }), nil
}

func (m *Memory) QueryKeys(ctx context.Context, pk, prefix string) ([]Item, error) {
	items, err := m.Query(ctx, pk, prefix)
	for i, it := range items {
		items[i] = Item{PK: it.PK, SK: it.SK}
	}
	return items, err
}

func (m *Memory) QueryLive(_ context.Context, live string) ([]Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Item
	for _, it := range m.items {
		if live != "" && it.Live == live && m.live(it) {
			it.Doc = slices.Clone(it.Doc)
			out = append(out, it)
		}
	}
	slices.SortFunc(out, func(a, b Item) int { return strings.Compare(a.PK+"\x00"+a.SK, b.PK+"\x00"+b.SK) })
	return out, nil
}

func (m *Memory) QueryLiveKeys(ctx context.Context, live string) ([]Item, error) {
	items, err := m.QueryLive(ctx, live)
	for i, it := range items {
		items[i] = Item{PK: it.PK, SK: it.SK}
	}
	return items, err
}

func (m *Memory) QueryTo(_ context.Context, pk, maxSK string) ([]Item, error) {
	return m.list(pk, func(sk string) bool { return sk <= maxSK }), nil
}

func (m *Memory) ScanPage(_ context.Context, prefix, start string, limit int) ([]Item, string, error) {
	all := m.list("", func(sk string) bool { return strings.HasPrefix(sk, prefix) })
	slices.SortFunc(all, func(a, b Item) int { return strings.Compare(a.PK+"\x00"+a.SK, b.PK+"\x00"+b.SK) })
	var out []Item
	for _, it := range all {
		if start != "" && it.PK+"\x00"+it.SK <= start {
			continue
		}
		if limit > 0 && len(out) == limit {
			last := out[len(out)-1]
			return out, last.PK + "\x00" + last.SK, nil
		}
		out = append(out, it)
	}
	return out, "", nil
}

// list lists pk's items that keep takes; with pk "", every pk's.
func (m *Memory) list(pk string, keep func(sk string) bool) []Item {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Item
	for k, it := range m.items {
		if (pk == "" || k[0] == pk) && keep(k[1]) && m.live(it) {
			out = append(out, it)
		}
	}
	slices.SortFunc(out, func(a, b Item) int { return strings.Compare(a.SK, b.SK) })
	return out
}

// Dynamo is KV on one DynamoDB table with string keys pk and sk.
type Dynamo struct {
	Table string
	API   *awsapi.Client
	Now   func() time.Time
	// Backoff, when set, replaces the pause before a throttled read's try n.
	Backoff func(n int) time.Duration
}

type av map[string]any

func (d *Dynamo) key(pk, sk string) av {
	return av{"pk": av{"S": pk}, "sk": av{"S": sk}}
}

func encode(it Item) av {
	m := av{"pk": av{"S": it.PK}, "sk": av{"S": it.SK}, "doc": av{"B": it.Doc},
		"ver": av{"N": strconv.FormatInt(it.Ver, 10)}}
	if it.Lease != 0 {
		m["lease"] = av{"N": strconv.FormatInt(it.Lease, 10)}
	}
	if it.TTL != 0 {
		m["ttl"] = av{"N": strconv.FormatInt(it.TTL, 10)}
	}
	if it.Live != "" {
		m["live"] = av{"S": it.Live}
	}
	return m
}

type attr struct {
	S *string `json:"S"`
	N *string `json:"N"`
	B *string `json:"B"`
}

func decode(m map[string]attr) Item {
	var it Item
	if v := m["pk"].S; v != nil {
		it.PK = *v
	}
	if v := m["sk"].S; v != nil {
		it.SK = *v
	}
	if v := m["live"].S; v != nil {
		it.Live = *v
	}
	if v := m["doc"].B; v != nil {
		it.Doc, _ = base64.StdEncoding.DecodeString(*v)
	}
	num := func(a attr) int64 {
		if a.N == nil {
			return 0
		}
		n, _ := strconv.ParseInt(*a.N, 10, 64)
		return n
	}
	it.Ver, it.Lease, it.TTL = num(m["ver"]), num(m["lease"]), num(m["ttl"])
	return it
}

func (d *Dynamo) live(it Item) bool {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	// DynamoDB deletes expired items lazily; an expired one is absent.
	return it.TTL == 0 || it.TTL > now().Unix()
}

// readTries is how many times a read is sent when the connection drops.
const readTries = 3

// read sends a read again when the connection dropped before DynamoDB answered
// (an EOF, a reset): reading twice changes nothing. An answer from DynamoDB,
// or the request's context ending, is final. Writes are never resent here: a
// conditional write whose answer was lost may already have landed.
//
// A read DynamoDB throttled (ThrottlingException,
// ProvisionedThroughputExceededException) is sent again after a growing
// pause, up to throttleTries times: on-demand tables throttle a burst above
// what they have warmed up to, and reading again changes nothing.
func (d *Dynamo) read(ctx context.Context, action string, in, out any) error {
	var err error
	dropped, throttled := 0, 0
	for {
		if err = d.API.Do(ctx, action, in, out); err == nil || ctx.Err() != nil {
			return err
		}
		var answered *awsapi.Error
		if !errors.As(err, &answered) {
			if dropped++; dropped >= readTries {
				return err
			}
			continue
		}
		if !throttling(answered) {
			return err
		}
		if throttled++; throttled >= throttleTries {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(d.backoff(throttled)):
		}
	}
}

// write sends a write once, and again only when DynamoDB throttled it: a
// throttle is its answer that nothing was written, so sending it again can't
// write twice, a conditional write included. A write whose answer was lost
// (a dropped connection) is never sent again: it may already have landed.
func (d *Dynamo) write(ctx context.Context, action string, in, out any) error {
	for throttled := 0; ; {
		err := d.API.Do(ctx, action, in, out)
		var answered *awsapi.Error
		if err == nil || ctx.Err() != nil || !errors.As(err, &answered) || !throttling(answered) {
			return err
		}
		if throttled++; throttled >= throttleTries {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(d.backoff(throttled)):
		}
	}
}

// throttleTries is how many times a throttled read or write is sent at most.
const throttleTries = 6

func throttling(e *awsapi.Error) bool {
	return e.Type == "ThrottlingException" || e.Type == "ProvisionedThroughputExceededException"
}

// backoff is the pause before a throttled read's try n (1, 2, …): 200 ms,
// doubling, at most 5 s, or Backoff's when set (tests).
func (d *Dynamo) backoff(n int) time.Duration {
	if d.Backoff != nil {
		return d.Backoff(n)
	}
	return min(200*time.Millisecond<<(n-1), 5*time.Second)
}

func (d *Dynamo) Get(ctx context.Context, pk, sk string) (Item, bool, error) {
	var out struct {
		Item map[string]attr `json:"Item"`
	}
	err := d.read(ctx, "GetItem", av{"TableName": d.Table, "Key": d.key(pk, sk), "ConsistentRead": true}, &out)
	if err != nil || out.Item == nil {
		return Item{}, false, err
	}
	it := decode(out.Item)
	return it, d.live(it), nil
}

// getAllMax is how many items DynamoDB reads in one TransactGetItems.
const getAllMax = 100

// GetAll reads by TransactGetItems, which the role's GetItem allows, a hundred at a time, those requests side by side, and
// answers the items in the order asked. DynamoDB refuses one whole where any of its items is just being written, or where
// together they pass 4 MB. Then each of that hundred is read by itself, side by side, so a refusal costs time and never an
// item.
func (d *Dynamo) GetAll(ctx context.Context, pk string, sks []string) ([]Item, error) {
	chunks := slices.Collect(slices.Chunk(sks, getAllMax))
	read := make([][]Item, len(chunks))
	refused := make([]bool, len(chunks))
	if err := SideBySide(len(chunks), func(c int) error {
		gets := make([]av, len(chunks[c]))
		for i, sk := range chunks[c] {
			gets[i] = av{"Get": av{"TableName": d.Table, "Key": d.key(pk, sk)}}
		}
		var out struct {
			Responses []struct {
				Item map[string]attr `json:"Item"`
			} `json:"Responses"`
		}
		err := d.read(ctx, "TransactGetItems", av{"TransactItems": gets}, &out)
		var answered *awsapi.Error
		if errors.As(err, &answered) {
			refused[c] = true
			return nil
		}
		if err != nil {
			return err
		}
		for _, r := range out.Responses {
			if it := decode(r.Item); r.Item != nil && d.live(it) {
				read[c] = append(read[c], it)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	// A hundred refused whole: each by itself, one hundred after another, so no more than sideBySideMax are under way.
	for c, some := range chunks {
		if !refused[c] {
			continue
		}
		each := make([]Item, len(some))
		if err := SideBySide(len(some), func(i int) error {
			it, ok, err := d.Get(ctx, pk, some[i])
			if ok {
				each[i] = it
			}
			return err
		}); err != nil {
			return nil, err
		}
		read[c] = slices.DeleteFunc(each, func(it Item) bool { return it.SK == "" })
	}
	return slices.Concat(read...), nil
}

// sideBySideMax is how many of an account's reads or writes are under way at once.
const sideBySideMax = 16

// SideBySide does n things, a few at a time, and answers their first error
// once none is under way.
func SideBySide(n int, do func(i int) error) error {
	errs := make([]error, n)
	free := make(chan struct{}, sideBySideMax)
	var wg sync.WaitGroup
	for i := range n {
		free <- struct{}{}
		wg.Go(func() {
			defer func() { <-free }()
			errs[i] = do(i)
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (d *Dynamo) Put(ctx context.Context, it Item, c Cond) error {
	in := av{"TableName": d.Table, "Item": encode(it)}
	var conds []string
	vals := av{}
	if c.NotExists {
		// An expired item counts as absent, as in Memory.
		conds = append(conds, "(attribute_not_exists(pk) OR (attribute_exists(#ttl) AND #ttl < :nows))")
		vals[":nows"] = av{"N": strconv.FormatInt(time.Now().Unix(), 10)}
		in["ExpressionAttributeNames"] = av{"#ttl": "ttl"}
	}
	if c.Ver != nil {
		conds = append(conds, "ver = :ver")
		vals[":ver"] = av{"N": strconv.FormatInt(*c.Ver, 10)}
	}
	if c.LeaseFreeAt != 0 {
		conds = append(conds, "(attribute_not_exists(lease) OR lease < :lease)")
		vals[":lease"] = av{"N": strconv.FormatInt(c.LeaseFreeAt, 10)}
	}
	if len(conds) > 0 {
		in["ConditionExpression"] = strings.Join(conds, " AND ")
		in["ExpressionAttributeValues"] = vals
	}
	err := d.write(ctx, "PutItem", in, nil)
	if awsapi.Is(err, "ConditionalCheckFailedException") {
		return ErrCondition
	}
	return err
}

func (d *Dynamo) Delete(ctx context.Context, pk, sk string) (Item, bool, error) {
	var out struct {
		Attributes map[string]attr `json:"Attributes"`
	}
	err := d.write(ctx, "DeleteItem", av{"TableName": d.Table, "Key": d.key(pk, sk), "ReturnValues": "ALL_OLD"}, &out)
	if err != nil || out.Attributes == nil {
		return Item{}, false, err
	}
	it := decode(out.Attributes)
	return it, d.live(it), nil
}

func (d *Dynamo) Query(ctx context.Context, pk, prefix string) ([]Item, error) {
	if prefix == "" { // DynamoDB takes no empty key value, even to begin with
		return d.query(ctx, "pk = :pk", av{":pk": av{"S": pk}})
	}
	return d.query(ctx, "pk = :pk AND begins_with(sk, :p)", av{":pk": av{"S": pk}, ":p": av{"S": prefix}})
}

func (d *Dynamo) QueryKeys(ctx context.Context, pk, prefix string) ([]Item, error) {
	return d.pages(ctx, "Query", av{"TableName": d.Table, "ConsistentRead": true,
		"KeyConditionExpression": "pk = :pk AND begins_with(sk, :p)", "ExpressionAttributeValues": av{":pk": av{"S": pk}, ":p": av{"S": prefix}},
		"ProjectionExpression": "pk, sk, #ttl", "ExpressionAttributeNames": map[string]string{"#ttl": "ttl"}})
}

// LiveIndex is the name of the table's live index, on the "live" attribute.
const LiveIndex = "live"

func (d *Dynamo) QueryLive(ctx context.Context, live string) ([]Item, error) {
	if live == "" {
		return nil, nil
	}
	// A global secondary index can't be read consistently.
	return d.pages(ctx, "Query", av{"TableName": d.Table, "IndexName": LiveIndex,
		"KeyConditionExpression": "live = :l", "ExpressionAttributeValues": av{":l": av{"S": live}}})
}

func (d *Dynamo) QueryLiveKeys(ctx context.Context, live string) ([]Item, error) {
	if live == "" {
		return nil, nil
	}
	return d.pages(ctx, "Query", av{"TableName": d.Table, "IndexName": LiveIndex,
		"KeyConditionExpression": "live = :l", "ExpressionAttributeValues": av{":l": av{"S": live}},
		"ProjectionExpression": "pk, sk, #ttl", "ExpressionAttributeNames": map[string]string{"#ttl": "ttl"}})
}

func (d *Dynamo) QueryTo(ctx context.Context, pk, maxSK string) ([]Item, error) {
	return d.query(ctx, "pk = :pk AND sk <= :max", av{":pk": av{"S": pk}, ":max": av{"S": maxSK}})
}

// ScanPage reads one page, eventually consistent: the clean-up it serves
// writes each record under its version, so a stale read only skips a write.
func (d *Dynamo) ScanPage(ctx context.Context, prefix, start string, limit int) ([]Item, string, error) {
	in := av{"TableName": d.Table, "FilterExpression": "begins_with(sk, :p)", "ExpressionAttributeValues": av{":p": av{"S": prefix}}}
	if limit > 0 {
		in["Limit"] = limit
	}
	if start != "" {
		in["ExclusiveStartKey"] = json.RawMessage(start)
	}
	var out struct {
		Items            []map[string]attr `json:"Items"`
		LastEvaluatedKey json.RawMessage   `json:"LastEvaluatedKey"`
	}
	if err := d.read(ctx, "Scan", in, &out); err != nil {
		return nil, "", err
	}
	var items []Item
	for _, m := range out.Items {
		if it := decode(m); d.live(it) {
			items = append(items, it)
		}
	}
	if len(out.LastEvaluatedKey) == 0 || string(out.LastEvaluatedKey) == "null" {
		return items, "", nil
	}
	return items, string(out.LastEvaluatedKey), nil
}

// query reads every page of a key condition, in SK order.
func (d *Dynamo) query(ctx context.Context, cond string, values av) ([]Item, error) {
	return d.pages(ctx, "Query", av{"TableName": d.Table, "ConsistentRead": true,
		"KeyConditionExpression": cond, "ExpressionAttributeValues": values})
}

// pages reads every page of a Query or a Scan.
func (d *Dynamo) pages(ctx context.Context, action string, base av) ([]Item, error) {
	var items []Item
	var start json.RawMessage
	for {
		in := av{}
		for k, v := range base {
			in[k] = v
		}
		if start != nil {
			in["ExclusiveStartKey"] = start
		}
		var out struct {
			Items            []map[string]attr `json:"Items"`
			LastEvaluatedKey json.RawMessage   `json:"LastEvaluatedKey"`
		}
		if err := d.read(ctx, action, in, &out); err != nil {
			return nil, err
		}
		for _, m := range out.Items {
			if it := decode(m); d.live(it) {
				items = append(items, it)
			}
		}
		if len(out.LastEvaluatedKey) == 0 || string(out.LastEvaluatedKey) == "null" {
			return items, nil
		}
		start = out.LastEvaluatedKey
	}
}
