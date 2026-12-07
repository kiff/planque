//go:build unix && !linux

package main

// nonDumpable has no prctl to call here: the worker runs on Linux, and
// elsewhere it's a developer's own machine.
func nonDumpable() error { return nil }

// dumpable can't be read without prctl: say so as the default, readable.
func dumpable() (bool, error) { return true, nil }
