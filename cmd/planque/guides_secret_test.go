package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// secretsByID answers GetSecretValue by the secret's id; an id it doesn't hold
// is a missing secret.
type secretsByID map[string]string

func (s secretsByID) Do(_ context.Context, operation string, in, out any) error {
	if operation != "GetSecretValue" {
		panic("unexpected operation " + operation)
	}
	raw, ok := s[in.(map[string]string)["SecretId"]]
	if !ok {
		return errors.New("ResourceNotFoundException")
	}
	b, _ := json.Marshal(map[string]string{"SecretString": raw})
	return json.Unmarshal(b, out)
}

// planque guides reads Composio's key as the server does: the one secret's
// composio_api_key first, the key's own secret only while the one secret
// lacks it, and nothing when neither is named.
func TestGuidesReadComposioAsTheServerDoes(t *testing.T) {
	ctx := context.Background()
	store := secretsByID{
		"planque":             `{"composio_api_key":"from-one"}`,
		"planque-no-key":      `{"door_secret":"d"}`,
		"connectors/composio": `{"api_key":"from-own"}`,
	}
	for _, c := range []struct{ one, own, want string }{
		{"planque", "", "from-one"},
		{"planque", "gone/composio", "from-one"}, // a dead reference beside it changes nothing
		{"planque-no-key", "connectors/composio", "from-own"},
		{"", "connectors/composio", "from-own"},
	} {
		got, err := guidesComposioSecret(store, c.one, c.own)(ctx)
		if err != nil || got != c.want {
			t.Fatalf("%q %q: %q %v, want %q", c.one, c.own, got, err, c.want)
		}
	}
	if _, err := guidesComposioSecret(store, "planque-no-key", "gone/composio")(ctx); err == nil {
		t.Fatal("a key read from nowhere")
	}
	if guidesComposioSecret(store, " ", "") != nil {
		t.Fatal("a key with neither secret named")
	}
}
