package composio

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/store"
)

// Two of the provider's lists stand behind every page of apps: which apps have their sign-in set up, and the catalog's first
// page. They're the same for everybody, so planque's own schedule reads them ahead for every instance, and nobody at a page
// waits while the provider's are walked.

// signInsKept is how long the sign-ins one instance read stand for the others. Read ahead every five minutes, they're never
// that old; past it, whoever asks reads the provider's own, as they do when nothing reads ahead.
const signInsKept = 15 * time.Minute

// firstAhead is the age at which the first page is read again ahead of anybody, well before firstKept ends it.
const firstAhead = firstKept / 2

const (
	skSignIns = "signins"
	skListed  = "listed"
)

// keptSignIns are the project's sign-ins as they were read, at At.
type keptSignIns struct {
	At     int64                 `json:"at"`
	SetUp  map[string]authConfig `json:"set_up"`
	Scoped map[string]authConfig `json:"scoped"`
}

// keptSignIns reads what an instance kept, and the condition for the next one to take its place: that nothing was written
// since. Anything short of a whole, recent list has no SetUp; an error is the store's.
func (c *Client) keptSignIns(ctx context.Context, now time.Time) (keptSignIns, store.Cond, error) {
	if c.Pages == nil {
		return keptSignIns{}, store.Cond{}, nil
	}
	it, ok, err := c.Pages.Get(ctx, pkCatalog, skSignIns)
	if err != nil {
		return keptSignIns{}, store.Cond{}, err
	}
	if !ok {
		return keptSignIns{}, store.Cond{NotExists: true}, nil
	}
	next := store.Cond{Ver: &it.Ver}
	var kept keptSignIns
	zr, err := gzip.NewReader(bytes.NewReader(it.Doc))
	if err != nil || json.NewDecoder(io.LimitReader(zr, maxResponse)).Decode(&kept) != nil || kept.SetUp == nil || kept.Scoped == nil {
		return keptSignIns{}, next, nil
	}
	if at := time.Unix(kept.At, 0); at.After(now.Add(time.Minute)) || now.Sub(at) >= signInsKept {
		return keptSignIns{}, next, nil
	}
	return kept, next, nil
}

// keepSignIns keeps them for every instance, where before still holds. A failed or too large write leaves them in this one.
func (c *Client) keepSignIns(ctx context.Context, kept keptSignIns, before store.Cond) {
	if c.Pages == nil {
		return
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if json.NewEncoder(zw).Encode(kept) != nil || zw.Close() != nil || buf.Len() > firstKeptMax {
		return
	}
	_ = c.putSignIns(ctx, buf.Bytes(), before)
}

// forgetSignIns puts nothing in the place of what's kept, once a sign-in is made here: no instance goes on from a list
// without it, and a read that began before it doesn't bring that list back.
func (c *Client) forgetSignIns(ctx context.Context) {
	if c.Pages != nil {
		_ = c.putSignIns(ctx, []byte("{}"), store.Cond{})
	}
}

// putSignIns writes the row under a version nobody has had.
func (c *Client) putSignIns(ctx context.Context, doc []byte, holds store.Cond) error {
	return c.Pages.Put(ctx, store.Item{PK: pkCatalog, SK: skSignIns, Doc: doc, Ver: rand.Int64(), TTL: c.now().Add(2 * signInsKept).Unix()}, holds)
}

// ReadAhead reads the sign-ins from the provider, and the catalog's first page where the kept one is firstAhead old or for
// other sign-ins, and keeps both for every instance (connector.Ahead).
func (c *Client) ReadAhead(ctx context.Context) (newApps []string, err error) {
	now := c.now()
	setUp, err := c.readSignIns(ctx, now)
	if err != nil {
		return nil, err
	}
	if _, at, ok := c.keptFirstPage(ctx, signInsKey(setUp), now); ok && now.Sub(at) < firstAhead {
		return nil, nil
	}
	_, listed, err := c.readCatalog(ctx, setUp, "", "")
	if err != nil {
		return nil, err
	}
	return c.neverListed(ctx, listed)
}

// neverListed are the apps of listed that no read ahead has met, each named once: they're kept as met with the same write.
// The first read of all meets every app, and names none. One that leaves the provider's list and comes back isn't new.
func (c *Client) neverListed(ctx context.Context, listed []string) ([]string, error) {
	if c.Pages == nil || len(listed) == 0 {
		return nil, nil
	}
	it, there, err := c.Pages.Get(ctx, pkCatalog, skListed)
	if err != nil {
		return nil, err
	}
	var met []string
	holds := store.Cond{NotExists: true}
	if there {
		if err := json.Unmarshal(it.Doc, &met); err != nil {
			return nil, err
		}
		holds = store.Cond{Ver: &it.Ver}
	}
	var fresh []string
	for _, app := range listed {
		if !slices.Contains(met, app) {
			met, fresh = append(met, app), append(fresh, app)
		}
	}
	if len(fresh) == 0 {
		return nil, nil
	}
	doc, err := json.Marshal(met)
	if err != nil {
		return nil, err
	}
	if err := c.Pages.Put(ctx, store.Item{PK: pkCatalog, SK: skListed, Doc: doc, Ver: it.Ver + 1}, holds); err != nil || !there {
		return nil, err
	}
	return fresh, nil
}

var _ connector.Ahead = (*Client)(nil)
