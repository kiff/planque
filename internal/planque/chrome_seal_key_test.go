package planque

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/stepkey"
)

// The sealed fill's shared bytes: kiff/tafs vectors/chrome-seal.json and
// vectors/chrome-release.json, vendored byte for byte, as chrome-relay.json
// is. The extension and the phones run the same files.
const (
	sealVectorPath      = "testdata/chrome-seal.json"
	sealVectorSHA256    = "b56e867edce41129e6a15e1aaaf373d8124c9b1f6cc4dce3d312ec811f2adbfa"
	releaseVectorPath   = "testdata/chrome-release.json"
	releaseVectorSHA256 = "e2265132fd5875265e52046514cccc2f968c627092ceb211b89c5c13ad1dd02d"
	sealVectorCommit    = "1351b5ba151a7dac5d912b80ab6a72068bd2a9ee"
)

func readPinned(t *testing.T, path, sum string, v any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := sha256.Sum256(raw); hex.EncodeToString(got[:]) != sum {
		t.Fatalf("%s isn't kiff/tafs' copy at %s: take it again from there and pin its hash", path, sealVectorCommit[:7])
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

type sealVector struct {
	ExtensionKey struct {
		SignedBody     ChromeSealKey `json:"signed_body"`
		SigningKeySPKI string        `json:"signing_key_spki"`
		Sig            string        `json:"sig"`
		MustNotSeal    []struct {
			Name       string        `json:"name"`
			SignedBody ChromeSealKey `json:"signed_body"`
			Sig        string        `json:"sig"`
		} `json:"must_not_seal"`
	} `json:"extension_key"`
	Seals []struct {
		Seal string `json:"seal"`
	} `json:"seals"`
}

type releaseVector struct {
	V2 struct {
		Body       json.RawMessage `json:"body"`
		MustRefuse struct {
			HonestAllow json.RawMessage `json:"honest_allow"`
		} `json:"must_refuse"`
	} `json:"v2"`
}

// planque keeps the extension's signed seal key exactly as the shared vector
// signs it, under the Chrome's own key, and refuses the vector's must-not
// case: the same bytes the phone checks against the key it pinned.
func TestTheSealKeyVectorHoldsUnderTheChromesKey(t *testing.T) {
	var v sealVector
	readPinned(t, sealVectorPath, sealVectorSHA256, &v)
	k := v.ExtensionKey
	c := Chrome{ID: k.SignedBody.ChromeID, Key: k.SigningKeySPKI}
	key := k.SignedBody
	key.Sig = k.Sig
	raw, _ := json.Marshal(key)
	got, why := sealKeyOf(raw, c)
	if got == nil || why != "" || *got != key {
		t.Fatalf("the vector's seal key: %v %q", got, why)
	}
	for _, bad := range k.MustNotSeal {
		b := bad.SignedBody
		b.Sig = bad.Sig
		raw, _ := json.Marshal(b)
		if got, _ := sealKeyOf(raw, c); got != nil {
			t.Errorf("%s: kept", bad.Name)
		}
	}
	// Each of the vector's seals is a seal's shape as planque checks it.
	for _, s := range v.Seals {
		if !sealShape(s.Seal) {
			t.Errorf("a vector seal isn't a seal's shape: %.12s…", s.Seal)
		}
	}
}

// planque's block names release v2's fields as the vector's body does, and
// an allow made to the vector decodes under planque's strict release.
func TestReleaseV2DecodesAsTheVectorWritesIt(t *testing.T) {
	var r releaseVector
	readPinned(t, releaseVectorPath, releaseVectorSHA256, &r)
	var body struct {
		Fields []releaseField `json:"fields"`
	}
	if err := json.Unmarshal(r.V2.Body, &body); err != nil || len(body.Fields) != 2 {
		t.Fatalf("the vector's body: %v %s", err, r.V2.Body)
	}
	// The same keys and values, field by field: planque's struct writes
	// nothing the vector's body doesn't have, and leaves nothing out.
	var want struct {
		Fields []map[string]any `json:"fields"`
	}
	_ = json.Unmarshal(r.V2.Body, &want)
	got, _ := json.Marshal(body.Fields)
	if wantRaw, _ := json.Marshal(want.Fields); string(got) != string(wantRaw) {
		t.Fatalf("planque writes the fields as %s, the vector as %s", got, wantRaw)
	}
	var allow map[string]any
	_ = json.Unmarshal(r.V2.MustRefuse.HonestAllow, &allow)
	allow["sig"] = "SIGNED-BY-THE-PHONE"
	raw, _ := json.Marshal(allow)
	var rel sealedRelease
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rel); err != nil || rel.V != 2 || len(rel.Seals) != 2 || rel.ReadID == "" {
		t.Fatalf("the vector's allow under planque's release: %v %+v", err, rel)
	}
}

// Invariant: the phone's Chromes list carries the extension's seal key byte for byte, only as that Chrome's own key signed it, and never an older one
// Category: authority
// Attack: a hello (or anyone writing to the relay) puts in a seal key the Chrome didn't sign, one for another Chrome, or an older one, so the phone seals to a key someone else holds
// Refused: the key is kept only after the hello's own proof and only under the Chrome's signing key over its own chrome_id; a newer created replaces it, an older one is dropped; the hello connects either way; the list shows it only for that account's Chrome
func TestAHellosSealKeyIsKeptOnlyWhenItsChromeSignedIt(t *testing.T) {
	r := newRelayRig(t)
	var logs bytes.Buffer
	r.e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := context.Background()
	signed := func(key stepkey.Local, chrome, pub string, created int64) map[string]any {
		body := map[string]any{"chrome_id": chrome, "seal_pub": pub, "created": created}
		sig, err := stepkey.SignBody(ctx, key, labelSealKey, body)
		if err != nil {
			t.Fatal(err)
		}
		body["sig"] = sig
		return body
	}
	connectWith := func(conn string, sealKey any) {
		t.Helper()
		if st := r.event("$connect", conn, r.chrome); st != 200 {
			t.Fatalf("$connect: %d", st)
		}
		r.event("$default", conn, map[string]any{"type": "open"})
		h := r.hello(t, r.ext, r.poster.last(conn)["nonce_p"].(string), releasedManifest)
		if sealKey != nil {
			h["seal_key"] = sealKey
		}
		r.event("$default", conn, h)
		if w := r.poster.last(conn); w["type"] != "welcome" {
			t.Fatalf("the hello with a seal key didn't connect: %v", w)
		}
	}
	kept := func() *ChromeSealKey {
		var c Chrome
		if _, err := getDoc(ctx, r.e.s.KV, tenantPK(tenant), skChrome(r.chrome), &c); err != nil {
			t.Fatal(err)
		}
		return c.SealKey
	}
	now := time.Now().UnixMilli()

	// Refused, each on its own connection: the hello still connects.
	other := newRelayRig(t).ext
	for i, bad := range []any{
		signed(other, r.chrome, "BPUB-other", now),                // another key
		signed(r.ext, "chr_someoneelse01", "BPUB-elsewhere", now), // another Chrome
		map[string]any{"chrome_id": r.chrome, "seal_pub": "BPUB-x", "created": now, "sig": "AAAA"},
		map[string]any{"chrome_id": r.chrome, "seal_pub": "BPUB-x", "created": now, "sig": "AAAA", "extra": 1},
		strings.Repeat("x", maxSealKey+1),
	} {
		connectWith("cb"+string(rune('0'+i)), bad)
		if k := kept(); k != nil {
			t.Fatalf("case %d: a seal key the Chrome didn't sign was kept: %v", i, k)
		}
	}

	// Kept: signed by the Chrome's own key, over its own chrome_id.
	first := signed(r.ext, r.chrome, "BPUB-first", now)
	connectWith("c1", first)
	if k := kept(); k == nil || k.SealPub != "BPUB-first" || k.Sig != first["sig"] {
		t.Fatalf("the Chrome's own seal key wasn't kept as it came: %v", k)
	}
	// An older one is dropped; a newer one replaces it.
	connectWith("c2", signed(r.ext, r.chrome, "BPUB-older", now-1000))
	if k := kept(); k.SealPub != "BPUB-first" {
		t.Fatalf("an older seal key replaced the kept one: %v", k)
	}
	newer := signed(r.ext, r.chrome, "BPUB-newer", now+1000)
	connectWith("c3", newer)
	if k := kept(); k.SealPub != "BPUB-newer" {
		t.Fatalf("a newer seal key wasn't kept: %v", k)
	}
	// A hello without one keeps what's there.
	connectWith("c4", nil)
	if k := kept(); k == nil || k.SealPub != "BPUB-newer" {
		t.Fatalf("a hello without a seal key dropped the kept one: %v", k)
	}

	// The phone's list carries it byte for byte.
	st, out := r.e.do("GET", "/v1/accounts/"+tenant+"/chromes", nil, r.e.phone, "")
	if st != 200 {
		t.Fatalf("list: %d %v", st, out)
	}
	rows := out["chromes"].([]any)
	if len(rows) != 1 || mustJSONString(rows[0].(map[string]any)["seal_key"]) != mustJSONString(newer) {
		t.Fatalf("the listed seal key: %v (want %v)", rows, newer)
	}
	// The log names why a key was dropped, never the key.
	for _, s := range []string{"BPUB-other", "BPUB-elsewhere", "BPUB-older", newer["sig"].(string)} {
		if strings.Contains(logs.String(), s) {
			t.Errorf("a seal key is in planque's logs: %s", s)
		}
	}
}
