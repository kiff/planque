package planque

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/kiff/planque/internal/jcs"
)

// What a grant's digest covers, as the phones recompute it from the view
// planque lists, shared with them: kiff/tafs vectors/grant-digest.json,
// vendored byte for byte. Its signable cases go through planque's own digest
// code here, and every view planque lists must be one the apps sign, with the
// digest they compute: a view the apps refuse leaves its grant waiting for an
// approval no phone can give.
const (
	grantDigestVectorPath = "testdata/grant-digest.json"
	// grantDigestVectorSHA256 is the vendored file's hash: a copy edited here,
	// not taken again from kiff/tafs, fails.
	grantDigestVectorSHA256 = "09cb2d710091574018b5f548cd28bf85b9ee93f22cc3fbbbd1adf16dcd3626e3"
)

type grantDigestVector struct {
	Request json.RawMessage `json:"request"`
	Cases   []struct {
		Name   string                     `json:"name"`
		View   map[string]json.RawMessage `json:"view"`
		Digest *string                    `json:"digest"`
	} `json:"cases"`
}

func readGrantDigestVector(t *testing.T) grantDigestVector {
	t.Helper()
	raw, err := os.ReadFile(grantDigestVectorPath)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != grantDigestVectorSHA256 {
		t.Fatalf("%s isn't the vendored copy (sha256 %x): take it again from kiff/tafs and update the hash", grantDigestVectorPath, sum)
	}
	var v grantDigestVector
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Request) == 0 || len(v.Cases) == 0 {
		t.Fatalf("the vector: %v, %d cases", err, len(v.Cases))
	}
	return v
}

// jsonString is raw as a JSON string; false for any other kind, null included.
func jsonString(raw json.RawMessage) (string, bool) {
	var s string
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte(`"`)) || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// coveredDigest is the digest an app signs for view, by the vector's rule:
// with no digest_v, the request's canonical JSON (what digest computes); with
// digest_v the number 2, {lang, request, text} through digestV2, lang a
// non-empty string and text a string. Anything else covers nothing (false).
func coveredDigest(view map[string]json.RawMessage, request json.RawMessage) (string, bool) {
	dv, versioned := view["digest_v"]
	if !versioned {
		sum, err := jcs.SHA256(request)
		return sum, err == nil
	}
	var n float64
	if bytes.HasPrefix(bytes.TrimSpace(dv), []byte(`"`)) || json.Unmarshal(dv, &n) != nil || n != 2 {
		return "", false
	}
	lang, ok := jsonString(view["lang"])
	if !ok || lang == "" {
		return "", false
	}
	text, ok := jsonString(view["text"])
	if !ok {
		return "", false
	}
	sum, err := asPlanqueDigests(request, lang, text)
	return sum, err == nil
}

func TestTheSharedGrantDigestVector(t *testing.T) {
	v := readGrantDigestVector(t)
	signable := 0
	for _, c := range v.Cases {
		got, ok := coveredDigest(c.View, v.Request)
		switch {
		case c.Digest == nil && ok:
			t.Errorf("%s: covers %s, want nothing", c.Name, got)
		case c.Digest != nil && (!ok || got != *c.Digest):
			t.Errorf("%s: %s (%v), want %s", c.Name, got, ok, *c.Digest)
		case c.Digest != nil:
			signable++
		}
	}
	// v1, and v2 in two languages and with one word changed: four digests.
	if signable != 4 {
		t.Errorf("%d signable cases, want 4", signable)
	}
}

// Every grant view planque lists, with digest_v 2 or without it and in a
// language planque speaks or one it doesn't, is one the apps sign, and its
// digest is the one they compute from the view itself.
func TestEveryGrantViewIsOneTheAppsSign(t *testing.T) {
	readGrantDigestVector(t)
	for _, c := range []struct {
		name     string
		digestV2 bool
		lang     string
		wantV    bool
	}{
		{"v2 in French", true, "fr-FR,fr;q=0.9,en;q=0.8", true},
		{"v2 in a language planque doesn't speak", true, "sv-SE", true},
		{"v1 before the switch", false, "fr-FR,fr;q=0.9", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			e.s.DigestV2 = c.digestV2
			e.lang = c.lang
			_, listed := browserGrant(t, e)
			b, err := json.Marshal(listed)
			if err != nil {
				t.Fatal(err)
			}
			var view map[string]json.RawMessage
			if err := json.Unmarshal(b, &view); err != nil {
				t.Fatal(err)
			}
			if _, versioned := view["digest_v"]; versioned != c.wantV {
				t.Fatalf("digest_v in the view: %v, want %v", versioned, c.wantV)
			}
			got, ok := coveredDigest(view, view["request"])
			if !ok || got != listed["digest"] {
				t.Fatalf("the apps compute %s (%v) from the view, which says %v", got, ok, listed["digest"])
			}
		})
	}
}
