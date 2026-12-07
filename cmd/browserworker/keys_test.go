//go:build unix

package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The helper: run as the worker's main runs hideKeys, then says what its own
// /proc environ holds and which keys it read.
func TestHideKeysHelper(t *testing.T) {
	if os.Getenv("HIDE_KEYS_HELPER") != "1" {
		t.Skip("run by TestTheAgentsKeysLeaveTheEnvironment")
	}
	self, _ := os.Executable()
	keys, err := hideKeys(self, os.Args, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("/proc/self/environ")
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout.WriteString("KEYS=" + keys + "\nENVIRON=" + strings.ReplaceAll(string(raw), "\x00", " ") + "\n")
}

// The worker starts itself again without the seeds in its environment: its
// /proc environ, which any process of its user can read, holds no seed, and
// the seeds still reach the worker, whole.
func TestTheAgentsKeysLeaveTheEnvironment(t *testing.T) {
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		t.Skip("no /proc here")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHideKeysHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "HIDE_KEYS_HELPER=1", "PLANQUE_AGENT_KEYS=seed-one,seed-two")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got := string(out)
	if !strings.Contains(got, "KEYS=seed-one,seed-two\n") {
		t.Errorf("the seeds didn't reach the worker whole: %s", got)
	}
	environ := got[strings.Index(got, "ENVIRON="):]
	environ = environ[:strings.Index(environ, "\n")]
	if strings.Contains(environ, "seed-one") || strings.Contains(environ, "PLANQUE_AGENT_KEYS=") {
		t.Errorf("the seeds are still in the worker's /proc environ: %s", environ)
	}
	if !strings.Contains(environ, "PLANQUE_AGENT_KEYS_FD=") {
		t.Errorf("the worker wasn't started again with the pipe: %s", environ)
	}
}

// Without seeds, nothing is started again and nothing is read.
func TestNoKeysNoRestart(t *testing.T) {
	t.Setenv("PLANQUE_AGENT_KEYS", "")
	t.Setenv("PLANQUE_AGENT_KEYS_FD", "")
	keys, err := hideKeys("/nonexistent", nil, nil)
	if err != nil || keys != "" {
		t.Fatalf("%q %v", keys, err)
	}
}
