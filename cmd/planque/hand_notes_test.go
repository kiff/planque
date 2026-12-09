package main

import (
	"context"
	"testing"

	"github.com/kiff/planque/internal/stepkey"
)

type namedSigner string

func (namedSigner) Sign(context.Context, []byte) ([]byte, error) { return nil, nil }

// Hand notes need both settings, a hand key that isn't the step key, and an
// https URL; neither is off.
func TestHandNotesTakeTheirKeyAndURLTogether(t *testing.T) {
	signer := func(key string) stepkey.Signer { return namedSigner(key) }
	const url = "https://tafs.example/v1/planque/hands"
	n, err := handNotesFrom("alias/planque-hand-notes", url, "alias/planque-chrome-steps", signer)
	if err != nil || n == nil || n.URL != url || n.Signer != namedSigner("alias/planque-hand-notes") {
		t.Fatalf("both: %+v %v", n, err)
	}
	if n, err := handNotesFrom(" ", "", "alias/planque-chrome-steps", signer); err != nil || n != nil {
		t.Fatalf("neither: %+v %v", n, err)
	}
	for name, c := range map[string][2]string{
		"no URL":       {"alias/planque-hand-notes", ""},
		"no key":       {"", url},
		"http":         {"alias/planque-hand-notes", "http://tafs.example/v1/planque/hands"},
		"the step key": {"alias/planque-chrome-steps", url},
	} {
		if n, err := handNotesFrom(c[0], c[1], "alias/planque-chrome-steps", signer); err == nil || n != nil {
			t.Errorf("%s was taken: %+v", name, n)
		}
	}
}
