package planque

import (
	"context"
	"testing"
)

// A refusal of what the asking agent sent carries a code the agent reads
// before the words: coach_request when the request itself is what to change,
// grant_pending when the owner is already being asked. A grant in any other
// state (failed, disconnected, approved) is a real refusal and carries no code, so the agent's
// person is told.
func TestRefusalsOfTheAgentsOwnRequestCarryACode(t *testing.T) {
	tools := func(name string) map[string]any {
		return map[string]any{"tools": []any{map[string]any{"tool": name, "title": "A tool", "name": name, "read_only": true}}}
	}
	path := func(id string) string { return "/v1/accounts/" + tenant + "/grants/" + id + "/tools" }

	t.Run("asked with its tools at once", func(t *testing.T) {
		e := newEnv(t)
		g := e.connect()
		if st, out := e.do("POST", path(g.ID), tools("stripe_api_read"), nil, "k_setup"); st != 409 || out["code"] != CodeCoachRequest || out["error"] != askedAtOnce {
			t.Fatalf("%d %v", st, out)
		}
	})

	t.Run("a tool the server doesn't list", func(t *testing.T) {
		e := newEnv(t)
		id := e.connectedRefunds()
		if st, out := e.do("POST", path(id), tools("nothing_here"), nil, "k_setup"); st != 400 || out["code"] != CodeCoachRequest {
			t.Fatalf("%d %v", st, out)
		}
	})

	t.Run("a request the owner hasn't answered", func(t *testing.T) {
		e := newEnv(t)
		e.enrol()
		id, _ := e.request()
		if st, out := e.do("POST", path(id), tools("list_charges"), nil, "k_setup"); st != 409 || out["code"] != CodeGrantPending {
			t.Fatalf("%d %v", st, out)
		}
	})

	t.Run("a grant in another state has no code", func(t *testing.T) {
		for _, status := range []string{StatusFailed, StatusDisconnected, StatusApproved} {
			e := newEnv(t)
			e.enrol()
			id, _ := e.request()
			g, err := e.s.loadGrant(context.Background(), tenant, id)
			if err != nil {
				t.Fatal(err)
			}
			g.Status = status
			if err := e.s.saveGrant(context.Background(), g); err != nil {
				t.Fatal(err)
			}
			st, out := e.do("POST", path(id), tools("list_charges"), nil, "k_setup")
			if _, coded := out["code"]; st != 409 || coded {
				t.Fatalf("%s: %d %v", status, st, out)
			}
		}
	})
}
