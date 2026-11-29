package planque

import (
	"crypto/ed25519"
	"encoding/base64"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/webbotauth"
)

// planque serves the hosted browser's key directory on the agent's origin:
// public keys only, signed over the agent origin's authority; with no agent
// configured there's none, and no other answer carries the key.
func TestPlanqueServesTheAgentsKeyDirectory(t *testing.T) {
	e := newEnv(t)
	h := e.s.Handler()
	get := func(path, host string) (int, string, map[string]string) {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		body, _ := io.ReadAll(w.Result().Body)
		out := map[string]string{}
		for k := range w.Result().Header {
			out[k] = w.Result().Header.Get(k)
		}
		return w.Code, string(body), out
	}
	if st, _, _ := get(webbotauth.DirectoryPath, "agent.example"); st != 404 {
		t.Fatalf("no agent: %d", st)
	}
	seed := []byte("0123456789abcdef0123456789abcdef")
	k := ed25519.NewKeyFromSeed(seed)
	signer, err := webbotauth.New("https://agent.example", k)
	if err != nil {
		t.Fatal(err)
	}
	e.s.Agent = signer
	h = e.s.Handler()
	st, body, hd := get(webbotauth.DirectoryPath, "Agent.Example")
	if st != 200 || hd["Content-Type"] != webbotauth.DirectoryType || !strings.Contains(body, `"kid":"`+signer.KeyID()+`"`) {
		t.Fatalf("directory: %d %v %s", st, hd, body)
	}
	if strings.Contains(body, `"d"`) {
		t.Fatal("a private member in the directory")
	}
	input := strings.TrimPrefix(hd["Signature-Input"], "sig1=")
	sig, _ := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(hd["Signature"], "sig1=:"), ":"))
	if !ed25519.Verify(k.Public().(ed25519.PublicKey), []byte(`"@authority";req: agent.example`+"\n"+`"@signature-params": `+input), sig) {
		t.Fatal("the directory's signature doesn't verify over the agent origin's authority")
	}
	// No other answer carries the key: the seed and the private key in any
	// encoding stay out of /healthz.
	_, health, _ := get("/healthz", "agent.example")
	for _, enc := range []string{base64.RawURLEncoding.EncodeToString(seed), base64.StdEncoding.EncodeToString(k), base64.RawURLEncoding.EncodeToString(k)} {
		if strings.Contains(health+body, enc) {
			t.Fatal("the key is in an answer")
		}
	}
}

// Behind the CDN planque is reached at its function's own address, so the
// request's Host is never the agent origin a verifier fetched the directory
// from: it's signed over the origin's authority whatever Host planque sees.
func TestTheAgentDirectoryIsSignedForTheAgentOriginWhateverTheHost(t *testing.T) {
	e := newEnv(t)
	k := ed25519.NewKeyFromSeed([]byte("0123456789abcdef0123456789abcdef"))
	signer, err := webbotauth.New("https://agent.example", k)
	if err != nil {
		t.Fatal(err)
	}
	e.s.Agent = signer
	h := e.s.Handler()
	for _, host := range []string{"abc123.lambda-url.eu-west-1.on.aws", "planque.example", "agent.example"} {
		r := httptest.NewRequest("GET", webbotauth.DirectoryPath, nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d", host, w.Code)
		}
		input := strings.TrimPrefix(w.Header().Get("Signature-Input"), "sig1=")
		sig, _ := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(w.Header().Get("Signature"), "sig1=:"), ":"))
		if !ed25519.Verify(k.Public().(ed25519.PublicKey), []byte(`"@authority";req: agent.example`+"\n"+`"@signature-params": `+input), sig) {
			t.Fatalf("fetched through %s: the directory isn't signed for agent.example", host)
		}
	}
}
