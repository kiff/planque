//go:build unix

package main

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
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
	// The environ is read before hideKeys: once the worker holds the seeds it
	// is non-dumpable, and a process that isn't root may then not open its own
	// /proc entries. The process that returns from hideKeys is the one started
	// again, so what it read here is the environment it was started with.
	raw, err := os.ReadFile("/proc/self/environ")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := hideKeys(self, os.Args, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	d, err := dumpable()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout.WriteString("KEYS=" + keys.Agent + "\nTLS=" + keys.TLS + "\nDUMPABLE=" + strconv.FormatBool(d) + "\nENVIRON=" + strings.ReplaceAll(string(raw), "\x00", " ") + "\n")
}

// The worker starts itself again without the seeds in its environment: its
// /proc environ, which any process of its user can read, holds no seed, the
// seeds still reach the worker, whole, and the worker holding them is
// non-dumpable.
func TestTheAgentsKeysLeaveTheEnvironment(t *testing.T) {
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		t.Skip("no /proc here")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHideKeysHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "HIDE_KEYS_HELPER=1", "PLANQUE_AGENT_KEYS=seed-one,seed-two", "PLANQUE_WORKER_TLS=tls-key-pem")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got := string(out)
	if !strings.Contains(got, "KEYS=seed-one,seed-two\n") {
		t.Errorf("the seeds didn't reach the worker whole: %s", got)
	}
	if !strings.Contains(got, "TLS=tls-key-pem\n") {
		t.Errorf("the TLS key didn't reach the worker whole: %s", got)
	}
	environ := got[strings.Index(got, "ENVIRON="):]
	environ = environ[:strings.Index(environ, "\n")]
	if strings.Contains(environ, "seed-one") || strings.Contains(environ, "PLANQUE_AGENT_KEYS=") {
		t.Errorf("the seeds are still in the worker's /proc environ: %s", environ)
	}
	if strings.Contains(environ, "tls-key-pem") || strings.Contains(environ, "PLANQUE_WORKER_TLS=") {
		t.Errorf("the TLS key is still in the worker's /proc environ: %s", environ)
	}
	if !strings.Contains(environ, "PLANQUE_AGENT_KEYS_FD=") {
		t.Errorf("the worker wasn't started again with the pipe: %s", environ)
	}
	// Holding the seeds, the worker's memory is its own: no process of its
	// user (Chromium's) may read it or trace it.
	if runtime.GOOS == "linux" && !strings.Contains(got, "DUMPABLE=false\n") {
		t.Errorf("the worker holding the seeds is still dumpable: %s", got)
	}
}

// Without seeds, nothing is started again and nothing is read.
func TestNoKeysNoRestart(t *testing.T) {
	t.Setenv("PLANQUE_AGENT_KEYS", "")
	t.Setenv("PLANQUE_AGENT_KEYS_FD", "")
	t.Setenv("PLANQUE_WORKER_TLS", "")
	keys, err := hideKeys("/nonexistent", nil, nil)
	if err != nil || keys != (hidden{}) {
		t.Fatalf("%q %v", keys, err)
	}
}
