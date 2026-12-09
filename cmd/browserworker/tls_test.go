package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

// testPEM is a certificate and its key, PEM, one after the other, as the
// deploy writes PLANQUE_WORKER_TLS, and the pin planque would hold.
func testPEM(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	k, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	spki, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	sum := sha256.Sum256(spki)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})) + string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: k})), hex.EncodeToString(sum[:])
}

// The worker's TLS: TLS 1.3 only, and the pin it logs is the public key's
// SPKI SHA-256, the one planque's PLANQUE_BROWSER_PIN must hold.
func TestTheWorkersTLSIsThirteenAndPinsItsKey(t *testing.T) {
	p, want := testPEM(t)
	cfg, pin, err := serverTLS(p)
	if err != nil {
		t.Fatal(err)
	}
	if pin != want {
		t.Errorf("pin %s, want %s", pin, want)
	}
	if cfg.MinVersion != tls.VersionTLS13 || len(cfg.Certificates) != 1 {
		t.Errorf("config %+v", cfg)
	}
}

// A value that isn't a certificate with its key stops the worker, and says
// so without the value.
func TestABadTLSValueStopsTheWorker(t *testing.T) {
	p, _ := testPEM(t)
	certOnly := p[:len(p)/2]
	for _, v := range []string{"secret-ish", certOnly} {
		if _, _, err := serverTLS(v); err == nil || len(err.Error()) > 80 {
			t.Errorf("%q: %v", v, err)
		}
	}
}
