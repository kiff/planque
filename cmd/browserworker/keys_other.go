//go:build !unix

package main

import "os"

// hideKeys, where there's no /proc for another process to read the
// environment from and no execve: the seeds as the environment holds them.
func hideKeys(_ string, _, _ []string) (hidden, error) {
	return hidden{Agent: os.Getenv(keysVar), TLS: os.Getenv(tlsVar)}, nil
}

const keysVar = "PLANQUE_AGENT_KEYS"

// underInit, where there's no execve: the worker runs as it was started.
func underInit(_ string, _, _ []string) error { return nil }
