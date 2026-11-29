package main

import (
	"context"
	"encoding/json"
	"testing"
)

// secretsAPI answers GetSecretValue with one secret's string.
type secretsAPI struct{ text string }

func (f secretsAPI) Do(_ context.Context, action string, _ any, out any) error {
	b, _ := json.Marshal(map[string]string{"SecretString": f.text})
	return json.Unmarshal(b, out)
}

// The key is read from planque's bundle the way the function reads it: a
// JSON object of several values and "apps", the field named. A secret of
// that field alone still reads, and a bundle without the field reads none.
func TestTheKeyIsReadFromThePlanqueBundleAsTheFunctionDoes(t *testing.T) {
	ctx := context.Background()
	bundle := `{"composio_api_key":"cmp_x","door_secret":"door_y","issuing_test_key":"rk_test_fromthebundle","kiff_event_secret":"ev_z",` +
		`"apps":{"googlesheets":{"client_id":"id","client_secret":"sec"}}}`
	if key, err := keyReader(secretsAPI{bundle}, "planque/secret", "issuing_test_key")(ctx); err != nil || key != "rk_test_fromthebundle" {
		t.Fatalf("from the bundle: %q, %v", key, err)
	}
	if key, err := keyReader(secretsAPI{`{"key":"rk_test_alone"}`}, "planque/issuing", "key")(ctx); err != nil || key != "rk_test_alone" {
		t.Fatalf("a secret of one field: %q, %v", key, err)
	}
	if key, err := keyReader(secretsAPI{`{"door_secret":"door_y","other":"x"}`}, "planque/secret", "issuing_test_key")(ctx); err == nil || key != "" {
		t.Fatalf("a bundle without the field: %q, %v", key, err)
	}
}
