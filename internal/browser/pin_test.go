package browser

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// freshTLS is a TLS server with a key of its own: httptest's servers all
// share one built-in certificate.
func freshTLS(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"example.com"}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	return srv
}

func pinOf(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	sum := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

// planque reaches a worker whose key is the pinned one, and only that
// worker: another key, even on the same address and with a valid TLS
// session, is refused before any request (the shared key included) is sent.
func TestOnlyThePinnedWorkerIsReached(t *testing.T) {
	var sawKey []string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawKey = append(sawKey, r.Header.Get(KeyHeader))
		_, _ = w.Write([]byte(`{"contract":3}`))
	})
	good := httptest.NewTLSServer(h)
	defer good.Close()
	other := freshTLS(t, h)
	defer other.Close()

	c, err := PinnedHTTP([]string{pinOf(t, good)}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, good.URL+"/contract", nil)
	req.Header.Set(KeyHeader, "the-shared-key")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("the pinned worker: %v", err)
	}
	resp.Body.Close()

	// What a person typed never shows in the refusal.
	req, _ = http.NewRequest(http.MethodPost, other.URL+"/sessions/s1/input", strings.NewReader(`{"input":{"kind":"type","text":"typed-secret"}}`))
	req.Header.Set(KeyHeader, "the-shared-key")
	if _, err := c.Do(req); err == nil || !strings.Contains(err.Error(), "isn't the pinned one") || strings.Contains(err.Error(), "typed-secret") || strings.Contains(err.Error(), "the-shared-key") {
		t.Fatalf("another key was reached, or the error tells too much: %v", err)
	}
	if len(sawKey) != 1 {
		t.Fatalf("the shared key reached %d workers, want only the pinned one", len(sawKey))
	}
	// A plain-HTTP listener on the address isn't reached either.
	plain := httptest.NewServer(h)
	defer plain.Close()
	if _, err := c.Get("https://" + strings.TrimPrefix(plain.URL, "http://") + "/contract"); err == nil {
		t.Fatal("a plain-HTTP worker answered a pinned TLS client")
	}
}

// Through a rotation, planque holds the old key's pin and the new one's:
// the worker on either is reached, and a third key still isn't.
func TestTwoPinsHoldThroughARotation(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	old, next, third := freshTLS(t, h), freshTLS(t, h), freshTLS(t, h)
	defer old.Close()
	defer next.Close()
	defer third.Close()
	c, err := PinnedHTTP([]string{pinOf(t, old), pinOf(t, next)}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, srv := range []*httptest.Server{old, next} {
		resp, err := c.Get(srv.URL)
		if err != nil {
			t.Fatalf("a pinned worker: %v", err)
		}
		resp.Body.Close()
	}
	if _, err := c.Get(third.URL); err == nil {
		t.Fatal("an unpinned worker was reached")
	}
}

func TestABadPinIsRefused(t *testing.T) {
	if _, err := PinnedHTTP(nil, time.Second); err == nil {
		t.Error("no pin was taken")
	}
	for _, p := range []string{"", "abc", strings.Repeat("0", 63), strings.Repeat("z", 64)} {
		if _, err := PinnedHTTP([]string{p}, time.Second); err == nil {
			t.Errorf("pin %q was taken", p)
		}
	}
}

// The worker is reached over TLS 1.3 only: a worker that offers no more than
// 1.2 is refused, even with the pinned key.
func TestAWorkerOnTLS12IsRefusedEvenWithThePinnedKey(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	srv := freshTLS(t, h)
	pin := pinOf(t, srv)
	cert := srv.TLS.Certificates
	srv.Close()
	old := httptest.NewUnstartedServer(h)
	old.TLS = &tls.Config{Certificates: cert, MaxVersion: tls.VersionTLS12}
	old.StartTLS()
	defer old.Close()
	if pinOf(t, old) != pin {
		t.Fatal("the 1.2 worker doesn't hold the pinned key")
	}
	c, err := PinnedHTTP([]string{pin}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := c.Get(old.URL); err == nil {
		resp.Body.Close()
		t.Fatal("a worker on TLS 1.2 was reached")
	}
}
