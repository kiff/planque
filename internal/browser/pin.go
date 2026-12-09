package browser

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net/http"
	"time"
)

// PinnedHTTP is planque's client to the browser worker over TLS: the
// worker's certificate is trusted by its public key alone, whose SPKI
// SHA-256 (hex) is one of pins, as the deploy wrote them and the worker logs
// its own at its start. Two pins hold through a key's rotation: the new
// key's pin is set beside the old one before the worker rolls, and the old
// one goes after. No CA and no name is trusted: planque reaches the worker's tasks by
// their addresses (Client.Lookup), and a certificate any CA signed for any
// name is still refused unless its key is the pinned one. TLS 1.3 only, no
// proxy: the worker is on a private address.
func PinnedHTTP(pins []string, timeout time.Duration) (*http.Client, error) {
	if len(pins) == 0 {
		return nil, errors.New("the worker's pin must be set")
	}
	var want [][]byte
	for _, pin := range pins {
		b, err := hex.DecodeString(pin)
		if err != nil || len(b) != sha256.Size {
			return nil, errors.New("the worker's pin must be the SHA-256, hex, of its public key")
		}
		want = append(want, b)
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.TLSClientConfig = &tls.Config{
		MinVersion: tls.VersionTLS13,
		// The chain and the name aren't checked here: the pin is, below,
		// on every connection, resumed ones included.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("the browser worker presented no certificate")
			}
			if !pinned(cs.PeerCertificates[0], want) {
				return errors.New("the browser worker presented a key that isn't the pinned one")
			}
			return nil
		},
	}
	return &http.Client{Timeout: timeout, Transport: t}, nil
}

func pinned(c *x509.Certificate, want [][]byte) bool {
	sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	for _, w := range want {
		if bytes.Equal(sum[:], w) {
			return true
		}
	}
	return false
}
