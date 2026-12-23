package planque

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

// The hourly sweep names each setting whose secret can't be read, by the
// setting alone, and says nothing when every one reads.
func TestTheSweepNamesASecretThatCantBeRead(t *testing.T) {
	ctx := context.Background()
	var l logLines
	s := &Server{Logger: slog.New(slog.NewTextHandler(&l, nil))}
	if s.checkSecrets(ctx) != 0 || l.String() != "" {
		t.Fatal("an alert with no secrets named")
	}
	readable := func(context.Context) error { return nil }
	gone := func(context.Context) error {
		return errors.New("ResourceNotFoundException: planque/doors/handoff")
	}
	s.Secrets = map[string]func(context.Context) error{"PLANQUE_SECRET": readable, "PLANQUE_DOOR_SECRET": gone, "PLANQUE_COMPOSIO_SECRET": gone}
	if n := s.checkSecrets(ctx); n != 2 {
		t.Fatalf("%d alerts, want 2", n)
	}
	out := l.String()
	if strings.Count(out, "secret alert: a setting names a secret that can't be read") != 2 ||
		!strings.Contains(out, "setting=PLANQUE_COMPOSIO_SECRET") || !strings.Contains(out, "setting=PLANQUE_DOOR_SECRET") ||
		strings.Contains(out, "setting=PLANQUE_SECRET") || strings.Contains(out, "planque/doors/handoff") {
		t.Fatalf("the alerts: %s", out)
	}
	if strings.Index(out, "PLANQUE_COMPOSIO_SECRET") > strings.Index(out, "PLANQUE_DOOR_SECRET") {
		t.Fatal("not in the settings' order")
	}
}
