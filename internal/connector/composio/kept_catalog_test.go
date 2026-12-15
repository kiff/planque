package composio

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/store"
)

// keptProvider is the provider for these tests: one sign-in (desk's, whose id
// the test may change) and a catalog of desk, set up, and wiki, which the
// provider signs people in to itself. It counts the catalog's reads.
type keptProvider struct {
	config  atomic.Value // string: desk's sign-in id
	catalog atomic.Int32
}

func newKeptProvider() *keptProvider {
	p := &keptProvider{}
	p.config.Store("ac_desk")
	return p
}

func (p *keptProvider) client(kv store.KV, now *time.Time) *Client {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v3.1/auth_configs" {
			return response(200, `{"items":[{"id":"`+p.config.Load().(string)+`","auth_scheme":"API_KEY","status":"ENABLED","toolkit":{"slug":"desk"}}]}`), nil
		}
		p.catalog.Add(1)
		return response(200, `{"items":[{"slug":"desk","name":"Support desk","meta":{"logo":"https://assets.example/desk.png","description":"Tickets"}},`+
			`{"slug":"wiki","name":"Wiki","composio_managed_auth_schemes":["OAUTH2"]},{"slug":"shop","name":"Shop"}]}`), nil
	})
	c.Pages = kv
	c.Now = func() time.Time { return *now }
	return c
}

func firstPage(t *testing.T, c *Client) connector.Page[connector.App] {
	t.Helper()
	page, err := c.Catalog(context.Background(), "", "")
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("first page: %+v %v", page, err)
	}
	return page
}

// A second instance answers Connect apps' first page from the one the first
// kept, with no catalog read, and it's the same page: the sign-in each app
// is pinned to included.
func TestASecondInstanceAnswersConnectAppsFromTheKeptPage(t *testing.T) {
	now := time.Unix(1800000000, 0)
	kv := &store.Memory{Now: func() time.Time { return now }}
	p := newKeptProvider()
	read := firstPage(t, p.client(kv, &now))
	if p.catalog.Load() != 1 || read.Items[0].AuthConfig != "ac_desk" || read.Items[0].Setup != connector.SetupReady ||
		read.Items[1].Slug != "wiki" || !read.Items[1].Managed || read.Items[1].Setup != connector.SetupOnDemand {
		t.Fatalf("live read: %+v, %d catalog reads", read, p.catalog.Load())
	}
	now = now.Add(30 * time.Minute)
	kept := firstPage(t, p.client(kv, &now))
	if p.catalog.Load() != 1 {
		t.Fatalf("the second instance read the catalog again: %d reads", p.catalog.Load())
	}
	if !reflect.DeepEqual(kept, read) {
		t.Fatalf("kept page differs:\n%+v\n%+v", kept, read)
	}
}

// The sign-ins are read again every configuredFor; when they're the same, the
// page filtered with them is still answered, here and from the table.
func TestAnUnchangedSignInReadKeepsThePage(t *testing.T) {
	for _, kv := range []store.KV{nil, &store.Memory{}} {
		now := time.Unix(1800000000, 0)
		p := newKeptProvider()
		c := p.client(kv, &now)
		firstPage(t, c)
		now = now.Add(configuredFor + time.Minute)
		firstPage(t, c)
		if p.catalog.Load() != 1 {
			t.Fatalf("an unchanged sign-in read the catalog again (table %v): %d reads", kv != nil, p.catalog.Load())
		}
	}
}

// A sign-in that changed is a new page at once, on this instance and on any
// other once it reads the sign-ins: never the page filtered with the old one.
func TestAChangedSignInReadsTheCatalogAgain(t *testing.T) {
	now := time.Unix(1800000000, 0)
	kv := &store.Memory{Now: func() time.Time { return now }}
	p := newKeptProvider()
	c := p.client(kv, &now)
	firstPage(t, c)
	p.config.Store("ac_desk_new")
	now = now.Add(configuredFor + time.Minute)
	after := firstPage(t, c)
	other := firstPage(t, p.client(kv, &now))
	if p.catalog.Load() != 2 || after.Items[0].AuthConfig != "ac_desk_new" || other.Items[0].AuthConfig != "ac_desk_new" {
		t.Fatalf("changed sign-in: %+v %+v, %d catalog reads", after, other, p.catalog.Load())
	}
}

// A page read an hour ago is read again, kept here or in the table, and so is
// one that says it was read in the future.
func TestAnHourOldPageIsReadAgain(t *testing.T) {
	now := time.Unix(1800000000, 0)
	kv := &store.Memory{}
	p := newKeptProvider()
	c := p.client(kv, &now)
	firstPage(t, c)
	now = now.Add(firstKept)
	firstPage(t, c)
	if p.catalog.Load() != 2 {
		t.Fatalf("an hour-old page was answered here: %d reads", p.catalog.Load())
	}
	now = now.Add(firstKept)
	firstPage(t, p.client(kv, &now))
	if p.catalog.Load() != 3 {
		t.Fatalf("an hour-old page was answered from the table: %d reads", p.catalog.Load())
	}
}

// failingKV fails every read and write, or answers a page that isn't one.
type failingKV struct {
	store.Memory
	doc []byte
}

var errTable = errors.New("table unavailable")

func (f *failingKV) Get(_ context.Context, pk, sk string) (store.Item, bool, error) {
	if f.doc != nil {
		return store.Item{PK: pk, SK: sk, Doc: f.doc}, true, nil
	}
	return store.Item{}, false, errTable
}
func (f *failingKV) Put(context.Context, store.Item, store.Cond) error { return errTable }

// A table that can't be read, or holds something that isn't a whole page for
// these sign-ins, is a miss: the catalog is read as before, and its page is
// answered, never an empty one.
func TestATableThatFailsFallsBackToTheLiveCatalog(t *testing.T) {
	for name, kv := range map[string]*failingKV{"error": {}, "not gzip": {doc: []byte("{}")}, "empty gzip": {doc: gzipped(t, "")},
		"other key": {doc: gzipped(t, `{"key":"other","at":1800000000,"items":[{"slug":"old","name":"Old"}]}`)}, "no items": {doc: gzipped(t, `{"key":"`+deskKey()+`","at":1800000000}`)},
		"read in the future": {doc: gzipped(t, `{"key":"`+deskKey()+`","at":1800007200,"items":[{"slug":"old","name":"Old"}]}`)}} {
		now := time.Unix(1800000000, 0)
		p := newKeptProvider()
		page := firstPage(t, p.client(kv, &now))
		if p.catalog.Load() != 1 || page.Items[0].Slug != "desk" {
			t.Fatalf("%s: %+v, %d catalog reads", name, page, p.catalog.Load())
		}
	}
}

// A search or a later page is always read live: only the first page is kept.
func TestASearchOrALaterPageIsNeverKept(t *testing.T) {
	now := time.Unix(1800000000, 0)
	kv := &store.Memory{}
	p := newKeptProvider()
	c := p.client(kv, &now)
	for range 2 {
		if _, err := c.Catalog(context.Background(), "desk", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Catalog(context.Background(), "", "page-two"); err != nil {
			t.Fatal(err)
		}
	}
	if p.catalog.Load() != 4 {
		t.Fatalf("a search or later page was kept: %d reads", p.catalog.Load())
	}
	if items, _ := kv.Query(context.Background(), pkCatalog, ""); len(items) != 0 {
		t.Fatalf("kept: %+v", items)
	}
}

func gzipped(t *testing.T, s string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(s)); err != nil || zw.Close() != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func deskKey() string {
	return signInsKey(map[string]authConfig{"desk": {ID: "ac_desk", Scheme: "API_KEY"}})
}

// The kept page's hour is an hour, whatever firstKept says: a page kept at T
// is answered at T+59 min and read again at T+61 min, from this instance's
// memory and from the table. One stamped more than a minute ahead of now is
// a miss.
func TestTheKeptPageLastsAnHour(t *testing.T) {
	for _, shared := range []bool{false, true} {
		start := time.Unix(1800000000, 0)
		now := start
		kv := &store.Memory{Now: func() time.Time { return now }}
		p := newKeptProvider()
		firstPage(t, p.client(kv, &now))
		at := func(d time.Duration) *Client {
			now = start.Add(d)
			if shared {
				return p.client(kv, &now) // another instance: only the table
			}
			return nil
		}
		c := p.client(kv, &now)
		if !shared {
			firstPage(t, c) // this instance's memory holds it
		}
		for _, step := range []struct {
			d     time.Duration
			reads int32
		}{{59 * time.Minute, 1}, {61 * time.Minute, 2}} {
			other := at(step.d)
			if other == nil {
				other = c
			}
			firstPage(t, other)
			if got := p.catalog.Load(); got != step.reads {
				t.Fatalf("shared=%v at T+%v: %d catalog reads, want %d", shared, step.d, got, step.reads)
			}
		}
	}
	key := deskKey()
	now := time.Unix(1800000000, 0)
	kv := &failingKV{}
	for _, d := range []time.Duration{2 * time.Minute, time.Hour} {
		kv.doc = gzipped(t, fmt.Sprintf(`{"key":%q,"at":%d,"items":[{"slug":"desk","name":"Support desk"}]}`, key, now.Add(d).Unix()))
		if _, _, ok := (&Client{Pages: kv}).keptFirstPage(context.Background(), key, now); ok {
			t.Fatalf("a page stamped %v ahead was answered", d)
		}
	}
	kv.doc = gzipped(t, fmt.Sprintf(`{"key":%q,"at":%d,"items":[{"slug":"desk","name":"Support desk"}]}`, key, now.Add(30*time.Second).Unix()))
	if _, _, ok := (&Client{Pages: kv}).keptFirstPage(context.Background(), key, now); !ok {
		t.Fatal("a page stamped within the minute's clock skew was refused")
	}
}

// The key holds each sign-in's scheme and whether it's the provider's own,
// not only its id: either changing under the same id reads the catalog again.
func TestASchemeOrManagedChangeUnderTheSameIdReadsTheCatalogAgain(t *testing.T) {
	for _, change := range []string{`"auth_scheme":"OAUTH2"`, `"is_composio_managed":true`} {
		now := time.Unix(1800000000, 0)
		kv := &store.Memory{Now: func() time.Time { return now }}
		var extra atomic.Value
		extra.Store(`"auth_scheme":"API_KEY"`)
		reads := 0
		client := func() *Client {
			c := testClient(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/v3.1/auth_configs" {
					return response(200, `{"items":[{"id":"ac_desk",`+extra.Load().(string)+`,"status":"ENABLED","toolkit":{"slug":"desk"}}]}`), nil
				}
				reads++
				return response(200, `{"items":[{"slug":"desk","name":"Support desk"}]}`), nil
			})
			c.Pages, c.Now = kv, func() time.Time { return now }
			return c
		}
		if _, err := client().Catalog(context.Background(), "", ""); err != nil {
			t.Fatal(err)
		}
		if change == `"is_composio_managed":true` {
			extra.Store(`"auth_scheme":"API_KEY",` + change)
		} else {
			extra.Store(change)
		}
		now = now.Add(configuredFor + time.Minute)
		page, err := client().Catalog(context.Background(), "", "")
		if err != nil || reads != 2 || len(page.Items) != 1 {
			t.Fatalf("%s under the same id: %+v %v, %d catalog reads", change, page, err, reads)
		}
	}
}

// An empty first page, from the provider or with every app skipped, isn't
// kept: the next open reads the catalog again, on this instance and another,
// and an empty page in the table is a miss.
func TestAnEmptyFirstPageIsNeverKept(t *testing.T) {
	for _, body := range []string{`{"items":[]}`, `{"items":[{"slug":"Not a slug!","name":"x"}]}`} {
		now := time.Unix(1800000000, 0)
		kv := &store.Memory{Now: func() time.Time { return now }}
		reads := 0
		c := testClient(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/v3.1/auth_configs" {
				return response(200, `{"items":[]}`), nil
			}
			reads++
			return response(200, body), nil
		})
		c.Pages, c.Now = kv, func() time.Time { return now }
		for range 2 {
			if page, err := c.Catalog(context.Background(), "", ""); err != nil || len(page.Items) != 0 {
				t.Fatalf("%s: %+v %v", body, page, err)
			}
		}
		if reads != 2 {
			t.Fatalf("%s: an empty page was kept: %d catalog reads", body, reads)
		}
		if items, _ := kv.Query(context.Background(), pkCatalog, ""); len(items) != 0 {
			t.Fatalf("%s: an empty page went to the table", body)
		}
	}
	kv := &failingKV{doc: gzipped(t, `{"key":"`+deskKey()+`","at":1800000000,"items":[]}`)}
	if _, _, ok := (&Client{Pages: kv}).keptFirstPage(context.Background(), deskKey(), time.Unix(1800000000, 0)); ok {
		t.Fatal("an empty kept page was answered")
	}
}
