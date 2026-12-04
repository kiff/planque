package secretstore

import (
	"context"
	"errors"
	"testing"
)

type missingStore struct{ calls int }

func (m *missingStore) Do(context.Context, string, any, any) error {
	m.calls++
	return errors.New("ResourceNotFoundException")
}

// Readable reads the secret each time it's asked (no cache, so a secret
// deleted since shows at the next check) and answers only whether it could.
func TestReadableAnswersOnlyWhetherItCouldRead(t *testing.T) {
	ctx := context.Background()
	there := &fakeStore{raw: `{"composio_api_key":"never-returned"}`}
	check := Readable(there, "planque")
	for range 2 {
		if err := check(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if there.calls != 2 {
		t.Fatalf("%d reads, want one per check", there.calls)
	}
	gone := &missingStore{}
	if Readable(gone, "planque/doors/handoff")(ctx) == nil || gone.calls != 1 {
		t.Fatal("a missing secret read as there")
	}
}
