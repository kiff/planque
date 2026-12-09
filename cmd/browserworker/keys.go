//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// keysVar holds the agent's signing seeds as ECS puts a secret in a task: in
// the environment. keysFD names the pipe they're read from after hideKeys.
// initVar names the init the worker starts under when it is a container's
// first process (tini in the image): see underInit.
const (
	keysVar = "PLANQUE_AGENT_KEYS"
	keysFD  = "PLANQUE_AGENT_KEYS_FD"
	initVar = "PLANQUE_WORKER_INIT"
)

// underInit makes a container's first process the named init, with the
// worker as its child, and the agent's seeds out of every environment on
// the way. The container's first process keeps, in /proc/1/environ, the
// environment it was started with for the task's whole life, and Chromium
// runs as the same user: an init started with the seeds would hold them
// there. So the worker is the image's entrypoint, and as the first process
// it moves the seeds into a pipe and becomes the init (execve, the same
// process) with an environment that has none: the init's environ, and the
// worker's under it, never held them. The init passes the pipe on to the
// worker it starts, which reads the seeds from it (hideKeys). Returns only
// on an error; when this process isn't the first one, or no init is named,
// it does nothing and returns nil.
func underInit(self string, args, env []string) error {
	init := os.Getenv(initVar)
	if init == "" || os.Getpid() != 1 {
		return nil
	}
	argv := append([]string{init, "--", self}, args[1:]...)
	return startClean(init, argv, env)
}

// hideKeys takes the agent's seeds out of this process's environment for
// good. A process's /proc/<pid>/environ keeps the environment it was
// started with, whatever it unsets later, and any process of the same user
// may read it: a page that broke out of a renderer is such a process. So
// when the seeds are in the environment, the worker starts itself again
// (execve, the same process) with an environment that has no seeds and a
// pipe that holds them, and reads them from the pipe. They are then in the
// worker's memory only, and the worker is made non-dumpable before it reads
// them, so no process of its user can read that memory. Returns the seeds,
// or "" with none, and the worker's TLS certificate and key (tlsVar) the
// same way.
func hideKeys(self string, args, env []string) (hidden, error) {
	if fd := os.Getenv(keysFD); fd != "" {
		n, err := strconv.Atoi(fd)
		if err != nil || n < 3 {
			return hidden{}, fmt.Errorf("%s isn't a file descriptor", keysFD)
		}
		f := os.NewFile(uintptr(n), "agent-keys")
		defer f.Close()
		// Holding the seeds, the worker can't be read by another process of
		// its user (its memory through /proc/<pid>/mem, process_vm_readv or
		// ptrace): Chromium runs as the same user. A process Chromium
		// starts gets its own setting back at its exec.
		if err := nonDumpable(); err != nil {
			return hidden{}, fmt.Errorf("the worker couldn't keep its memory to itself: %w", err)
		}
		b, err := io.ReadAll(io.LimitReader(f, 1<<16))
		if err != nil {
			return hidden{}, fmt.Errorf("the agent's keys couldn't be read: %w", err)
		}
		var h hidden
		if err := json.Unmarshal(b, &h); err != nil {
			return hidden{}, fmt.Errorf("the agent's keys couldn't be read: %w", err)
		}
		return h, nil
	}
	if os.Getenv(keysVar) == "" && os.Getenv(tlsVar) == "" {
		return hidden{}, nil
	}
	return hidden{}, startClean(self, args, env)
}

// startClean starts exe in this process (execve) with an environment that
// holds no seed: the seeds, when there are any, go into a pipe whose read
// end exe inherits, its number in keysFD. Returns only on an error.
func startClean(exe string, argv, env []string) error {
	h := hidden{Agent: os.Getenv(keysVar), TLS: os.Getenv(tlsVar)}
	clean := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, keysVar+"=") && !strings.HasPrefix(kv, keysFD+"=") && !strings.HasPrefix(kv, tlsVar+"=") {
			clean = append(clean, kv)
		}
	}
	if h == (hidden{}) {
		return syscall.Exec(exe, argv, clean)
	}
	keys, err := json.Marshal(h)
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	// The seeds and the certificate are a few kilobytes, far under a pipe's
	// buffer: written whole before the exec, read whole after it.
	if _, err := w.Write(keys); err != nil {
		return err
	}
	w.Close()
	// The read end survives the exec (no close-on-exec), at its own number.
	if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, r.Fd(), syscall.F_SETFD, 0); e != 0 {
		return e
	}
	clean = append(clean, keysFD+"="+strconv.Itoa(int(r.Fd())))
	return syscall.Exec(exe, argv, clean)
}
