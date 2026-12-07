//go:build unix

package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// keysVar holds the agent's signing seeds as ECS puts a secret in a task: in
// the environment. keysFD names the pipe they're read from after hideKeys.
const (
	keysVar = "PLANQUE_AGENT_KEYS"
	keysFD  = "PLANQUE_AGENT_KEYS_FD"
)

// hideKeys takes the agent's seeds out of this process's environment for
// good. A process's /proc/<pid>/environ keeps the environment it was
// started with, whatever it unsets later, and any process of the same user
// may read it: a page that broke out of a renderer is such a process. So
// when the seeds are in the environment, the worker starts itself again
// (execve, the same process) with an environment that has no seeds and a
// pipe that holds them, and reads them from the pipe. They are then in the
// worker's memory only, and the worker is made non-dumpable before it reads
// them, so no process of its user can read that memory. Returns the seeds,
// or "" with none.
func hideKeys(self string, args, env []string) (string, error) {
	if fd := os.Getenv(keysFD); fd != "" {
		n, err := strconv.Atoi(fd)
		if err != nil || n < 3 {
			return "", fmt.Errorf("%s isn't a file descriptor", keysFD)
		}
		f := os.NewFile(uintptr(n), "agent-keys")
		defer f.Close()
		// Holding the seeds, the worker can't be read by another process of
		// its user (its memory through /proc/<pid>/mem, process_vm_readv or
		// ptrace): Chromium runs as the same user. A process Chromium
		// starts gets its own setting back at its exec.
		if err := nonDumpable(); err != nil {
			return "", fmt.Errorf("the worker couldn't keep its memory to itself: %w", err)
		}
		b, err := io.ReadAll(io.LimitReader(f, 1<<16))
		if err != nil {
			return "", fmt.Errorf("the agent's keys couldn't be read: %w", err)
		}
		return string(b), nil
	}
	keys := os.Getenv(keysVar)
	if keys == "" {
		return "", nil
	}
	r, w, err := os.Pipe()
	if err != nil {
		return "", err
	}
	// The seeds are a few hundred bytes, far under a pipe's buffer: written
	// whole before the exec, read whole after it.
	if _, err := io.WriteString(w, keys); err != nil {
		return "", err
	}
	w.Close()
	// The read end survives the exec (no close-on-exec), at its own number.
	if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, r.Fd(), syscall.F_SETFD, 0); e != 0 {
		return "", e
	}
	clean := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, keysVar+"=") && !strings.HasPrefix(kv, keysFD+"=") {
			clean = append(clean, kv)
		}
	}
	clean = append(clean, keysFD+"="+strconv.Itoa(int(r.Fd())))
	return "", syscall.Exec(self, args, clean)
}
