// Package webbotauth signs the hosted browser's requests so a site can tell
// it's KIFF's agent (Web Bot Auth: HTTP Message Signatures, RFC 9421, with
// Ed25519 keys published in a signed key directory). It says who the agent
// is; it hides nothing. The private keys stay in the process that holds the
// Signer: the browser only ever receives a request's three headers.
package webbotauth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Tags name what a signature is for: a request the agent makes, or the key
// directory planque serves.
const (
	TagRequest   = "web-bot-auth"
	TagDirectory = "http-message-signatures-directory"
	// DirectoryPath is where the key directory is served, on the agent's
	// own origin.
	DirectoryPath = "/.well-known/http-message-signatures-directory"
	// DirectoryType is the directory's content type.
	DirectoryType = "application/http-message-signatures-directory+json"
)

// Signer holds the agent's keys: the first signs requests, and every one is
// listed in the directory and signs it, so a new key is published (second)
// before it signs (first), and an old one is dropped after.
type Signer struct {
	keys []ed25519.PrivateKey
	ids  []string
	// Agent is the agent's origin, as the Signature-Agent header names it
	// ("https://agent.example"): where its directory is.
	Agent string
	// Validity is how long a signature holds after it's made.
	Validity time.Duration
	// Now and Nonce are the clock and the nonce; tests set them.
	Now   func() time.Time
	Nonce func() string
}

// New is a Signer for agent, whose keys are Ed25519 seeds (32 bytes each,
// base64url, as KeysFrom reads them).
func New(agent string, keys ...ed25519.PrivateKey) (*Signer, error) {
	if len(keys) == 0 {
		return nil, errors.New("web bot auth needs at least one key")
	}
	if !strings.HasPrefix(agent, "https://") || strings.ContainsAny(agent, "\"\\ \r\n") || strings.Count(agent, "/") != 2 {
		return nil, errors.New(`the agent is an https origin, such as "https://agent.example"`)
	}
	s := &Signer{Agent: agent, Validity: time.Minute}
	for _, k := range keys {
		s.keys = append(s.keys, k)
		s.ids = append(s.ids, Thumbprint(k.Public().(ed25519.PublicKey)))
	}
	return s, nil
}

// KeysFrom reads keys from a setting: Ed25519 seeds in base64url, separated
// by commas, the signing key first. The setting is a secret; nothing here
// writes it anywhere.
func KeysFrom(setting string) ([]ed25519.PrivateKey, error) {
	var out []ed25519.PrivateKey
	for _, part := range strings.Split(setting, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		seed, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(part, "="))
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, errors.New("each web bot auth key is a 32-byte Ed25519 seed in base64url")
		}
		out = append(out, ed25519.NewKeyFromSeed(seed))
	}
	if len(out) == 0 {
		return nil, errors.New("no web bot auth key is set")
	}
	return out, nil
}

// Thumbprint is a public key's JWK thumbprint (RFC 7638, SHA-256,
// base64url), the keyid its signatures name.
func Thumbprint(pub ed25519.PublicKey) string {
	// The required members only, in lexicographic order, with no spaces.
	canon := `{"crv":"Ed25519","kty":"OKP","x":"` + base64.RawURLEncoding.EncodeToString(pub) + `"}`
	sum := sha256.Sum256([]byte(canon))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// KeyID is the signing key's keyid.
func (s *Signer) KeyID() string { return s.ids[0] }

func (s *Signer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Signer) nonce() string {
	if s.Nonce != nil {
		return s.Nonce()
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// Authority is a URL's host as @authority covers it: lower-case, with its
// port only when it isn't the scheme's default.
func Authority(scheme, host string) string {
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		h, port = host, ""
	}
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	if port == "" || scheme == "https" && port == "443" || scheme == "http" && port == "80" {
		return h
	}
	return h + ":" + port
}

// AgentHeader is the Signature-Agent field's value: the agent's origin as a
// structured-field string.
func (s *Signer) AgentHeader() string { return strconv.Quote(s.Agent) }

// Request signs one request to authority, and answers the three headers it
// carries: Signature-Agent, Signature-Input and Signature.
func (s *Signer) Request(authority string) map[string]string {
	agent := s.AgentHeader()
	created := s.now().Unix()
	params := fmt.Sprintf(`("@authority" "signature-agent");created=%d;expires=%d;keyid=%q;alg="ed25519";nonce=%q;tag=%q`,
		created, created+int64(s.Validity/time.Second), s.ids[0], s.nonce(), TagRequest)
	base := `"@authority": ` + authority + "\n" + `"signature-agent": ` + agent + "\n" + `"@signature-params": ` + params
	sig := ed25519.Sign(s.keys[0], []byte(base))
	return map[string]string{
		"Signature-Agent": agent,
		"Signature-Input": "sig1=" + params,
		"Signature":       "sig1=:" + base64.StdEncoding.EncodeToString(sig) + ":",
	}
}

// jwk is a public key as the directory lists it: never a private member.
type jwk struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Kid string `json:"kid"`
}

// Directory is the key directory as served to authority (the request's own
// @authority, which its signatures cover): every key's public half, and one
// signature by each key over the answer's request authority.
func (s *Signer) Directory(authority string) (body []byte, headers map[string]string) {
	var set struct {
		Keys []jwk `json:"keys"`
	}
	for i, k := range s.keys {
		set.Keys = append(set.Keys, jwk{Kty: "OKP", Crv: "Ed25519", X: base64.RawURLEncoding.EncodeToString(k.Public().(ed25519.PublicKey)), Kid: s.ids[i]})
	}
	body, _ = json.Marshal(set)
	created := s.now().Unix()
	var inputs, sigs []string
	for i, k := range s.keys {
		label := "sig" + strconv.Itoa(i+1)
		params := fmt.Sprintf(`("@authority";req);created=%d;expires=%d;keyid=%q;alg="ed25519";tag=%q`,
			created, created+int64(s.Validity/time.Second), s.ids[i], TagDirectory)
		base := `"@authority";req: ` + authority + "\n" + `"@signature-params": ` + params
		inputs = append(inputs, label+"="+params)
		sigs = append(sigs, label+"=:"+base64.StdEncoding.EncodeToString(ed25519.Sign(k, []byte(base)))+":")
	}
	return body, map[string]string{
		"Content-Type":    DirectoryType,
		"Signature-Input": strings.Join(inputs, ", "),
		"Signature":       strings.Join(sigs, ", "),
		"Cache-Control":   "max-age=60",
	}
}

// AgentToken is the agent's product token: its User-Agent's last product,
// the bot name sites and robots.txt know it by.
const AgentToken = "KIFF-agent/1"

// FromSettings is the Signer the settings name: origin
// (PLANQUE_AGENT_ORIGIN) and keys (PLANQUE_AGENT_KEYS, a secret). Neither
// set is no agent (nil, nil); one without the other is an error. No error
// carries a key.
func FromSettings(origin, keys string) (*Signer, error) {
	origin, keys = strings.TrimSpace(origin), strings.TrimSpace(keys)
	switch {
	case origin == "" && keys == "":
		return nil, nil
	case origin == "" || keys == "":
		return nil, errors.New("PLANQUE_AGENT_ORIGIN and PLANQUE_AGENT_KEYS go together: the agent's https origin, and its Ed25519 keys")
	}
	ks, err := KeysFrom(keys)
	if err != nil {
		return nil, errors.New("PLANQUE_AGENT_KEYS: " + err.Error())
	}
	s, err := New(origin, ks...)
	if err != nil {
		return nil, errors.New("PLANQUE_AGENT_ORIGIN: " + err.Error())
	}
	return s, nil
}
