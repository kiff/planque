package main

import (
	"context"
	"testing"

	"github.com/kiff/planque/internal/secretstore"
)

// tafs cloud's product keys come from the bundle's own part, tafs_products,
// as one key or a list in rotation, and from no other part; with no bundle,
// there's no reader and the route answers 503.
func TestTheProductKeysComeFromTheirOwnPart(t *testing.T) {
	ctx := context.Background()
	if productsKeys(nil) != nil {
		t.Fatal("a reader without a bundle")
	}
	b := secretstore.NewBundle(oneSecret{`{"tafs_products":["k-in-use","k-next"],"pictures_key":"p","door_secret":"d"}`}, "planque")
	if got, err := productsKeys(b)(ctx); err != nil || got != `["k-in-use","k-next"]` {
		t.Errorf("tafs_products: %q %v", got, err)
	}
	other := secretstore.NewBundle(oneSecret{`{"pictures_key":"p","door_secret":"d"}`}, "planque")
	if got, err := productsKeys(other)(ctx); err == nil {
		t.Errorf("another part read as the product keys: %q", got)
	}
}
