package planque

import (
	"context"
	"sync/atomic"
	"time"
)

// listParts is where one list of the owner's spends its time, in parts that each grow with its records in their own way: the
// index's query, the read of the records it names, decoding them, and the definitions put back. Counts and times alone.
type listParts struct {
	index, records, decode, putBack time.Duration
	// writes is the time the list took writing records again before its rows (grantViews), and saves how many records it
	// saved in all, side by side or not.
	writes time.Duration
	saves  atomic.Int32
	// uses is the read of the account's last uses; rows every row's view in all, and of it text, terms and digest what each
	// row's words, terms and digest took (viewWith): what a person waits on, by name.
	uses, rows, text, terms, digest time.Duration
}

type listPartsKey struct{}

func withListParts(ctx context.Context) (context.Context, *listParts) {
	p := &listParts{}
	return context.WithValue(ctx, listPartsKey{}, p), p
}

// partsOf is ctx's, or one nobody reads.
func partsOf(ctx context.Context) *listParts {
	if p, ok := ctx.Value(listPartsKey{}).(*listParts); ok {
		return p
	}
	return &listParts{}
}

// since adds the time since began to the part at, and is the time now.
func since(at *time.Duration, began time.Time) time.Time {
	now := time.Now()
	*at += now.Sub(began)
	return now
}
