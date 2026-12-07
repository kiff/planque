package main

import "syscall"

// prSetDumpable and prGetDumpable are prctl's options (linux/prctl.h).
const (
	prGetDumpable = 3
	prSetDumpable = 4
)

// nonDumpable makes this process non-dumpable: its /proc/<pid> files are
// root's, and no process of the same user may read its memory or trace it.
// It needs no capability.
func nonDumpable() error {
	if _, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0); e != 0 {
		return e
	}
	return nil
}

// dumpable says whether this process may be read by another of its user.
func dumpable() (bool, error) {
	r, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, prGetDumpable, 0, 0)
	if e != 0 {
		return false, e
	}
	return r != 0, nil
}
