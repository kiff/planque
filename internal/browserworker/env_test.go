package browserworker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The browser gets its own few variables, never the worker's environment:
// the agent's signing keys and the worker's key sum stay out of every
// process a page can reach.
func TestTheBrowserIsGivenNoneOfTheWorkersSecrets(t *testing.T) {
	worker := map[string]string{
		"PATH": "/usr/bin", "TZ": "UTC", "LANG": "C.UTF-8",
		"PLANQUE_AGENT_KEYS": "seed-one,seed-two", "PLANQUE_WORKER_KEY_SHA256": strings.Repeat("a", 64),
		"PLANQUE_AGENT_ORIGIN": "https://agent.example", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "/v2/credentials/x",
	}
	env := chromeEnv(func(k string) string { return worker[k] }, "/profile")
	got := strings.Join(env, "\n")
	for _, want := range []string{"HOME=/profile", "PATH=/usr/bin", "TZ=UTC", "LANG=C.UTF-8"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s missing from the browser's environment: %q", want, env)
		}
	}
	for _, k := range []string{"PLANQUE_", "AWS_", "seed-one"} {
		if strings.Contains(got, k) {
			t.Errorf("%s reached the browser's environment: %q", k, env)
		}
	}
}

// A real browser, started as a session starts one, carries no variable of
// the worker's that it wasn't given: read from its own /proc environ, as a
// page that broke out of a renderer would read it.
func TestALaunchedBrowsersEnvironmentHoldsNoKey(t *testing.T) {
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		t.Skip("no /proc here")
	}
	path, err := chromePath("")
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("PLANQUE_AGENT_KEYS", "seed-that-must-not-leak")
	c, err := launchIn(context.Background(), path, "127.0.0.1:9", false, t.TempDir(), "env-", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.stop()
	raw, err := os.ReadFile(filepath.Join("/proc", itoa(c.cmd.Process.Pid), "environ"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "seed-that-must-not-leak") || strings.Contains(string(raw), "PLANQUE_") {
		t.Fatalf("the browser's environment holds the worker's: %q", strings.ReplaceAll(string(raw), "\x00", " "))
	}
}
