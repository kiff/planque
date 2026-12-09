package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
)

// tlsVar holds the worker's TLS certificate and its private key, PEM, one
// after the other, as ECS puts a secret in a task: in the environment. Like
// the agent's seeds, it leaves the environment before Chromium starts
// (hideKeys). Set, the worker serves TLS only; planque pins the
// certificate's public key (PLANQUE_BROWSER_PIN), so a host on the private
// network can neither read what crosses (typed text, pages, the sign-ins
// the worker loads) nor stand in for the worker.
const tlsVar = "PLANQUE_WORKER_TLS"

// hidden is what leaves the environment: the agent's seeds and the TLS
// certificate with its key.
type hidden struct {
	Agent string `json:"agent,omitempty"`
	TLS   string `json:"tls,omitempty"`
}

// serverTLS is the worker's TLS from the PEM in tlsVar: TLS 1.3 only, and
// the pin planque must hold, for the log and the deploy's read-back (it's
// public: a hash of the public key).
func serverTLS(pemData string) (*tls.Config, string, error) {
	cert, err := tls.X509KeyPair([]byte(pemData), []byte(pemData))
	if err != nil {
		return nil, "", errors.New(tlsVar + " must hold a PEM certificate and its private key")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, "", errors.New(tlsVar + "'s certificate couldn't be read")
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}, hex.EncodeToString(sum[:]), nil
}
