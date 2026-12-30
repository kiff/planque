package planque

import (
	"context"
	"time"
)

// listParts is where one list of the owner's spends its time, in parts that each grow with its records in their own way: the
// index's query, the read of the records it names, decoding them, and the definitions put back. Counts and times alone.
type listParts struct {
	index, records, decode, putBack time.Duration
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
