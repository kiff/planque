package main

import (
	"context"
	"testing"
)

// The classing's signer: the event secret when no classify key is named, the
// classify key's own {secret} on a planque with no event secret, and a
// refusal when both are named.
func TestTheClassingIsSignedByOneKey(t *testing.T) {
	event := func(context.Context) (string, error) { return "event", nil }
	var asked []string
	own := func(reference, field string) func(context.Context) (string, error) {
		asked = append(asked, reference+"#"+field)
		return func(context.Context) (string, error) { return "classify", nil }
	}
	sign := func(f func(context.Context) (string, error)) string {
		if f == nil {
			return "none"
		}
		v, _ := f(context.Background())
		return v
	}

	got, err := classifySecret("", event, own)
	if err != nil || sign(got) != "event" {
		t.Fatalf("no classify key: %q, %v; want the event secret", sign(got), err)
	}
	if got, err := classifySecret("", nil, own); err != nil || got != nil {
		t.Fatalf("neither: %q, %v; want none (no tool is classed a read)", sign(got), err)
	}
	got, err = classifySecret("arn:classify", nil, own)
	if err != nil || sign(got) != "classify" {
		t.Fatalf("classify key alone: %q, %v; want its own secret", sign(got), err)
	}
	if len(asked) != 1 || asked[0] != "arn:classify#secret" {
		t.Fatalf("read %v; want the classify reference's {secret} once", asked)
	}
	if got, err := classifySecret("arn:classify", event, own); err == nil || got != nil {
		t.Fatalf("both: %q, %v; want a refusal", sign(got), err)
	}
}
