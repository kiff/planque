package planque

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kiff/planque/internal/store"
)

// chromeReads counts the store's reads of an account's Chromes.
type chromeReads struct {
	store.KV
	n *atomic.Int64
}

func (k chromeReads) Query(ctx context.Context, pk, prefix string) ([]store.Item, error) {
	if strings.HasPrefix(prefix, "CHROME#") {
		k.n.Add(1)
	}
	return k.KV.Query(ctx, pk, prefix)
}

// The owner's list reads the Chromes a connection could move to once, however many of its rows are in the owner's own
// Chrome: a row asks, and never reads them again for itself.
func TestTheOwnersListReadsItsChromesOnce(t *testing.T) {
	c := newChromeRig(t)
	for i := range 4 {
		c.grantAs(t, fmt.Sprintf("agt_taf%d", i))
	}
	var n atomic.Int64
	c.s.KV = chromeReads{c.s.KV, &n}
	if st, out := c.do("GET", "/v1/accounts/"+tenant+"/grants?n="+randomSuffix(), nil, c.phone, ""); st != 200 || len(out["grants"].([]any)) != 4 {
		t.Fatalf("the list: %d %v", st, out)
	}
	if got := n.Load(); got != 1 {
		t.Fatalf("four rows in the owner's Chrome read the account's Chromes %d times", got)
	}
}
