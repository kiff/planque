package webbotauth

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
)

func testKey(b byte) ed25519.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = b
	}
	return ed25519.NewKeyFromSeed(seed)
}

func fixed(t *testing.T, keys ...ed25519.PrivateKey) *Signer {
	t.Helper()
	s, err := New("https://agent.example", keys...)
	if err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return time.Unix(1764000000, 0) }
	s.Nonce = func() string { return "bm9uY2U=" }
	return s
}

// A request's signature covers its authority and the Signature-Agent header,
// is made by the first key, names that key by its JWK thumbprint, and holds
// for a minute; a verifier rebuilding the base from what was sent checks it.
func TestARequestIsSignedOverItsAuthorityAndAgent(t *testing.T) {
	k := testKey(1)
	s := fixed(t, k, testKey(2))
	h := s.Request("shop.example")
	if h["Signature-Agent"] != `"https://agent.example"` {
		t.Fatalf("Signature-Agent: %s", h["Signature-Agent"])
	}
	want := `sig1=("@authority" "signature-agent");created=1764000000;expires=1764000060;keyid="` + s.KeyID() + `";alg="ed25519";nonce="bm9uY2U=";tag="web-bot-auth"`
	if h["Signature-Input"] != want {
		t.Fatalf("Signature-Input:\n%s\nwant\n%s", h["Signature-Input"], want)
	}
	sig := regexp.MustCompile(`^sig1=:([A-Za-z0-9+/=]+):$`).FindStringSubmatch(h["Signature"])
	if sig == nil {
		t.Fatalf("Signature: %s", h["Signature"])
	}
	raw, _ := base64.StdEncoding.DecodeString(sig[1])
	base := `"@authority": shop.example` + "\n" + `"signature-agent": "https://agent.example"` + "\n" + `"@signature-params": ` + strings.TrimPrefix(want, "sig1=")
	if !ed25519.Verify(k.Public().(ed25519.PublicKey), []byte(base), raw) {
		t.Fatal("the signature doesn't verify over the rebuilt base")
	}
	// Another authority, the same signature: refused by the verifier.
	if ed25519.Verify(k.Public().(ed25519.PublicKey), []byte(strings.Replace(base, "shop.example", "other.example", 1)), raw) {
		t.Fatal("verified for another authority")
	}
	// Each request has its own nonce by default.
	s.Nonce = nil
	if a, b := s.Request("shop.example")["Signature-Input"], s.Request("shop.example")["Signature-Input"]; a == b {
		t.Fatal("two requests, one nonce")
	}
}

// The keyid is RFC 7638's thumbprint of the public key: SHA-256 over the
// required members, sorted, with no spaces. RFC 8037's Ed25519 example key
// (appendix A.2) has the thumbprint A.3 gives.
func TestTheKeyIDIsTheJWKThumbprint(t *testing.T) {
	x, _ := base64.RawURLEncoding.DecodeString("11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo")
	if got := Thumbprint(ed25519.PublicKey(x)); got != "kPrK_qmxVWaYVA9wwBF6Iuo3vVzz7TxHCTwXBygrS4k" {
		t.Fatalf("thumbprint %s", got)
	}
}

// The directory lists every key's public half and nothing else, and each key
// signs it over the request's authority, tagged as a directory.
func TestTheDirectoryListsPublicKeysOnlyAndIsSignedByEach(t *testing.T) {
	k1, k2 := testKey(1), testKey(2)
	s := fixed(t, k1, k2)
	body, h := s.Directory("agent.example")
	if h["Content-Type"] != DirectoryType {
		t.Fatalf("content type %s", h["Content-Type"])
	}
	var set struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(body, &set); err != nil || len(set.Keys) != 2 {
		t.Fatalf("directory %s: %v", body, err)
	}
	for i, k := range set.Keys {
		for m := range k {
			if m != "kty" && m != "crv" && m != "x" && m != "kid" {
				t.Errorf("key %d has member %q", i, m)
			}
		}
		if k["kty"] != "OKP" || k["crv"] != "Ed25519" {
			t.Errorf("key %d: %v", i, k)
		}
	}
	if strings.Contains(string(body), `"d"`) {
		t.Fatal("a private member in the directory")
	}
	inputs := strings.Split(h["Signature-Input"], ", ")
	sigs := strings.Split(h["Signature"], ", ")
	if len(inputs) != 2 || len(sigs) != 2 {
		t.Fatalf("signatures: %v %v", inputs, sigs)
	}
	for i, k := range []ed25519.PrivateKey{k1, k2} {
		label := []string{"sig1=", "sig2="}[i]
		params := strings.TrimPrefix(inputs[i], label)
		if !strings.Contains(params, `tag="http-message-signatures-directory"`) || !strings.Contains(params, `keyid="`+Thumbprint(k.Public().(ed25519.PublicKey))+`"`) {
			t.Errorf("input %d: %s", i, params)
		}
		raw, _ := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(sigs[i], label+":"), ":"))
		base := `"@authority";req: agent.example` + "\n" + `"@signature-params": ` + params
		if !ed25519.Verify(k.Public().(ed25519.PublicKey), []byte(base), raw) {
			t.Errorf("signature %d doesn't verify", i)
		}
	}
}

// Keys come from a setting of base64url seeds; anything else starts nothing.
func TestKeysAndAgentAreChecked(t *testing.T) {
	seed := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if ks, err := KeysFrom(seed + ", " + seed); err != nil || len(ks) != 2 {
		t.Fatalf("two keys: %v %v", ks, err)
	}
	for _, bad := range []string{"", " , ", "short", base64.RawURLEncoding.EncodeToString(make([]byte, 64))} {
		if _, err := KeysFrom(bad); err == nil {
			t.Errorf("%q read as keys", bad)
		}
	}
	for _, agent := range []string{"http://agent.example", "https://agent.example/path", `https://agent"x`, "agent.example"} {
		if _, err := New(agent, testKey(1)); err == nil {
			t.Errorf("agent %q accepted", agent)
		}
	}
	for in, want := range map[[2]string]string{
		{"https", "Shop.Example"}: "shop.example", {"https", "shop.example:443"}: "shop.example",
		{"https", "shop.example:8443"}: "shop.example:8443", {"http", "shop.example:80"}: "shop.example",
		{"https", "shop.example."}: "shop.example",
	} {
		if got := Authority(in[0], in[1]); got != want {
			t.Errorf("Authority(%v) = %s, want %s", in, got, want)
		}
	}
}

// The settings go together, and no refusal repeats a key, however close to
// one it is.
func TestTheSettingsNeverPrintAKey(t *testing.T) {
	if s, err := FromSettings("", ""); s != nil || err != nil {
		t.Fatalf("no settings: %v %v", s, err)
	}
	seed := base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	if s, err := FromSettings("https://agent.example", seed); err != nil || s == nil {
		t.Fatalf("both: %v %v", s, err)
	}
	for _, c := range [][2]string{
		{"https://agent.example", seed + "x"}, {"https://agent.example", seed[:40]}, {"", seed}, {"http://agent.example", seed},
		{"https://agent.example", seed + "," + seed[:10]},
	} {
		_, err := FromSettings(c[0], c[1])
		if err == nil {
			t.Errorf("%q accepted", c)
			continue
		}
		if strings.Contains(err.Error(), seed[:10]) {
			t.Errorf("the refusal carries the key: %v", err)
		}
	}
}
