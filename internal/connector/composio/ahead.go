package composio

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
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

const skSignIns = "signins"

// keptSignIns are the project's sign-ins as they were read, at At.
type keptSignIns struct {
	At     int64                 `json:"at"`
	SetUp  map[string]authConfig `json:"set_up"`
	Scoped map[string]authConfig `json:"scoped"`
}

// keptSignIns reads what an instance kept. Anything short of a whole, recent list, a read error included, is a miss.
func (c *Client) keptSignIns(ctx context.Context, now time.Time) (kept keptSignIns, ok bool) {
	if c.Pages == nil {
		return kept, false
	}
	it, ok, err := c.Pages.Get(ctx, pkCatalog, skSignIns)
	if err != nil || !ok {
		return kept, false
	}
	zr, err := gzip.NewReader(bytes.NewReader(it.Doc))
	if err != nil || json.NewDecoder(io.LimitReader(zr, maxResponse)).Decode(&kept) != nil || kept.SetUp == nil || kept.Scoped == nil {
		return kept, false
	}
	at := time.Unix(kept.At, 0)
	return kept, !at.After(now.Add(time.Minute)) && now.Sub(at) < signInsKept
}

// keepSignIns keeps them for every instance. A failed or too large write leaves them in this one.
func (c *Client) keepSignIns(ctx context.Context, kept keptSignIns) {
	if c.Pages == nil {
		return
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if json.NewEncoder(zw).Encode(kept) != nil || zw.Close() != nil || buf.Len() > firstKeptMax {
		return
	}
	_ = c.Pages.Put(ctx, store.Item{PK: pkCatalog, SK: skSignIns, Doc: buf.Bytes(), TTL: time.Unix(kept.At, 0).Add(2 * signInsKept).Unix()}, store.Cond{})
}

// forgetSignIns drops what's kept once a sign-in is made here, so no instance goes on from a list without it.
func (c *Client) forgetSignIns(ctx context.Context) {
	if c.Pages != nil {
		_, _, _ = c.Pages.Delete(ctx, pkCatalog, skSignIns)
	}
}

// ReadAhead reads the sign-ins from the provider, and the catalog's first page where the kept one is firstAhead old or for
// other sign-ins, and keeps both for every instance (connector.Ahead).
func (c *Client) ReadAhead(ctx context.Context) error {
	now := c.now()
	setUp, err := c.readSignIns(ctx, now)
	if err != nil {
		return err
	}
	if _, at, ok := c.keptFirstPage(ctx, signInsKey(setUp), now); ok && now.Sub(at) < firstAhead {
		return nil
	}
	_, err = c.readCatalog(ctx, setUp, "", "")
	return err
}

var _ connector.Ahead = (*Client)(nil)
