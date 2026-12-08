package planque

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/kiff/planque/internal/stepkey"
	"github.com/kiff/planque/internal/store"
)

// The relay's contract, shared with the extension: kiff/tafs
// vectors/chrome-relay.json, vendored byte for byte. The extension's
// chrome/test/vectors.test.js reads the same file, so a field either side
// signs, sends or checks differently fails one of the two suites.
const (
	relayVectorPath = "testdata/chrome-relay.json"
	// relayVectorSHA256 is the vendored file's hash, from kiff/tafs at
	// relayVectorCommit: a copy edited here, not taken again from there, fails.
	relayVectorSHA256 = "c5f5a85efd558836b8df51b119b49ea0f8ff6bcb1a5a6f086a4ea8cb1b5aeaf7"
	relayVectorCommit = "d5cc34b8fcc02e8f3ad2a152f2ff109c26164f74"
)

type relayVectorEntry struct {
	Name         string                     `json:"name"`
	Label        string                     `json:"label"`
	Body         json.RawMessage            `json:"body"`
	SigningBytes string                     `json:"signing_bytes"`
	Sig          string                     `json:"sig"`
	Wire         map[string]json.RawMessage `json:"wire"`
}

type relayVector struct {
	PlanqueKey   string             `json:"planque_key"`
	ExtensionKey string             `json:"extension_key"`
	ChromeID     string             `json:"chrome_id"`
	Steps        []relayVectorEntry `json:"steps"`
	Results      []relayVectorEntry `json:"results"`
	HandResults  []relayVectorEntry `json:"hand_results"`
	LookUploads  []relayVectorEntry `json:"look_uploads"`
}

func readRelayVector(t *testing.T) relayVector {
	t.Helper()
	raw, err := os.ReadFile(relayVectorPath)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != relayVectorSHA256 {
		t.Fatalf("%s isn't kiff/tafs' vectors/chrome-relay.json at %s: take it again from there and pin its hash", relayVectorPath, relayVectorCommit[:7])
	}
	var v relayVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Steps) == 0 || len(v.Results) == 0 || len(v.HandResults) == 0 || len(v.LookUploads) == 0 {
		t.Fatal("the vector has no steps, results, hand results or look uploads")
	}
	return v
}

// signedBytes checks that label ‖ 0 ‖ JCS(body) is the vector's signing_bytes.
func signedBytes(t *testing.T, e relayVectorEntry, body any) {
	t.Helper()
	got, err := stepkey.Bytes(e.Label, body)
	if err != nil {
		t.Fatal(err)
	}
	want, err := base64.RawURLEncoding.DecodeString(e.SigningBytes)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s: planque signs\n%q\nthe extension\n%q", e.Name, got, want)
	}
}

func TestEveryStepInTheRelayVectorIsOnePlanqueSignsAndSends(t *testing.T) {
	v := readRelayVector(t)
	for _, e := range v.Steps {
		if e.Label != labelStep {
			t.Fatalf("%s: label %q", e.Name, e.Label)
		}
		// The step as it travels decodes as planque's chromeStep, and planque
		// signs exactly the extension's bytes for it: no field is lost or added.
		var wireType string
		_ = json.Unmarshal(e.Wire["type"], &wireType)
		if wireType != "step" {
			t.Fatalf("%s: a step travels as {type: \"step\", step, sig}, got type %q", e.Name, wireType)
		}
		var st chromeStep
		dec := json.NewDecoder(bytes.NewReader(e.Wire["step"]))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&st); err != nil {
			t.Fatalf("%s: the step doesn't decode as planque's: %v", e.Name, err)
		}
		signedBytes(t, e, st)
		var sig string
		_ = json.Unmarshal(e.Wire["sig"], &sig)
		if sig != e.Sig || !stepkey.Verify(v.PlanqueKey, labelStep, st, sig) {
			t.Fatalf("%s: the step's signature doesn't verify under planque_key", e.Name)
		}
		if st.ChromeID != v.ChromeID {
			t.Fatalf("%s: chrome_id %q", e.Name, st.ChromeID)
		}
	}
}

func TestEveryResultInTheRelayVectorIsOnePlanqueVerifiesAndReads(t *testing.T) {
	v := readRelayVector(t)
	// Each result's step, by id: a look's answer is read as one.
	ops := map[string]string{}
	for _, e := range v.Steps {
		var st chromeStep
		_ = json.Unmarshal(e.Wire["step"], &st)
		ops[st.ID] = st.Op
	}
	uploaded := map[string]bool{}
	for _, e := range v.LookUploads {
		var b map[string]string
		_ = json.Unmarshal(e.Body, &b)
		uploaded[b["sha256"]] = true
	}
	for _, e := range v.Results {
		if e.Label != labelResult {
			t.Fatalf("%s: label %q", e.Name, e.Label)
		}
		// What relayResult verifies: the body built from the wire message.
		body, ok := resultBody(e.Wire)
		if !ok {
			t.Fatalf("%s: a field relayResult needs is missing", e.Name)
		}
		signedBytes(t, e, body)
		var sig string
		_ = json.Unmarshal(e.Wire["sig"], &sig)
		if !stepkey.Verify(v.ExtensionKey, labelResult, body, sig) {
			t.Fatalf("%s: the result doesn't verify under extension_key", e.Name)
		}
		// A changed field breaks it: the signature covers the whole body.
		tampered := map[string]json.RawMessage{}
		for k, x := range body {
			tampered[k] = x
		}
		tampered["chrome_id"] = json.RawMessage(`"chr_other"`)
		if stepkey.Verify(v.ExtensionKey, labelResult, tampered, sig) {
			t.Fatalf("%s: verified with another chrome_id", e.Name)
		}

		// Then read as the step it answers.
		var okField bool
		_ = json.Unmarshal(body["ok"], &okField)
		_, handed := body["handed"]
		switch {
		case handed:
			if err := readHandedResult(body); err != nil {
				t.Fatalf("%s: a handed answer reads as %v", e.Name, err)
			}
			delete(body, "handed")
			if err := readHandedResult(body); err == nil {
				t.Fatalf("%s: an answer without handed was taken as handed", e.Name)
			}
		case okField && ops[resultID(body)] == "look":
			// A look answers in its signed page: a picture's hash and address, or why none.
			p, err := readChromeLook(body)
			if err != nil || p.Look == nil || (p.Look.Why == "") == (p.Look.SHA256 == "") {
				t.Fatalf("%s: a look reads as %+v, %v", e.Name, p.Look, err)
			}
			// A picture's answer names the picture the upload carried.
			if p.Look.SHA256 != "" && !uploaded[p.Look.SHA256] {
				t.Fatalf("%s: the answer's hash %s is no upload's", e.Name, p.Look.SHA256)
			}
		case okField:
			if _, err := readChromeResult(body); err != nil {
				t.Fatalf("%s: a page reads as %v", e.Name, err)
			}
		default:
			_, err := readChromeResult(body)
			var r *chromeRefusal
			if !errors.As(err, &r) || r.Code == "" {
				t.Fatalf("%s: a refusal reads as %v", e.Name, err)
			}
		}
	}
}

func TestEveryHandResultInTheRelayVectorIsOnePlanqueVerifies(t *testing.T) {
	v := readRelayVector(t)
	for _, e := range v.HandResults {
		if e.Label != labelHand {
			t.Fatalf("%s: label %q", e.Name, e.Label)
		}
		signed, sig, ok := handSigned(e.Wire)
		if !ok {
			t.Fatalf("%s: relayHandResult reads no hand-over or signature", e.Name)
		}
		signedBytes(t, e, signed)
		if !stepkey.Verify(v.ExtensionKey, labelHand, signed, sig) {
			t.Fatalf("%s: the hand result doesn't verify under extension_key", e.Name)
		}
		signed.Outcome += "x"
		if stepkey.Verify(v.ExtensionKey, labelHand, signed, sig) {
			t.Fatalf("%s: verified with another outcome", e.Name)
		}
	}
}

func TestEveryLookUploadInTheRelayVectorIsOnePlanqueVerifies(t *testing.T) {
	v := readRelayVector(t)
	for _, e := range v.LookUploads {
		if e.Label != labelLook {
			t.Fatalf("%s: label %q", e.Name, e.Label)
		}
		// What postChromeLook verifies: {chrome_id, step, sha256}, the step
		// from the address and the hash from the picture's own bytes.
		var signed map[string]string
		dec := json.NewDecoder(bytes.NewReader(e.Body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&signed); err != nil || len(signed) != 3 || signed["chrome_id"] != v.ChromeID || signed["step"] == "" || !sha256Hex.MatchString(signed["sha256"]) {
			t.Fatalf("%s: the signed body isn't {chrome_id, step, sha256}: %s", e.Name, e.Body)
		}
		signedBytes(t, e, signed)
		var sig string
		_ = json.Unmarshal(e.Wire["sig"], &sig)
		if sig != e.Sig || !stepkey.Verify(v.ExtensionKey, labelLook, signed, sig) {
			t.Fatalf("%s: the upload's signature doesn't verify under extension_key", e.Name)
		}
		var wire map[string]json.RawMessage
		raw, _ := json.Marshal(e.Wire)
		_ = json.Unmarshal(raw, &wire)
		for _, k := range []string{"chrome_id", "image", "sha256", "sig"} {
			if _, ok := wire[k]; !ok || len(wire) != 4 {
				t.Fatalf("%s: the upload travels as {chrome_id, image, sha256, sig}, got %v", e.Name, e.Wire)
			}
		}
		// The picture travels encrypted, never as its bytes, and the hash it
		// names is the one signed.
		var image map[string]string
		var sum string
		if json.Unmarshal(wire["image"], &image) != nil || len(image) != 3 || image["epk"] == "" || image["iv"] == "" || image["ct"] == "" {
			t.Fatalf("%s: image isn't {epk, iv, ct}: %s", e.Name, wire["image"])
		}
		if json.Unmarshal(wire["sha256"], &sum) != nil || sum != signed["sha256"] {
			t.Fatalf("%s: the body's sha256 isn't the signed one", e.Name)
		}
		// Not a kept screenshot's, nor another step's or Chrome's.
		if stepkey.Verify(v.ExtensionKey, labelScreenshot, signed, sig) {
			t.Fatalf("%s: verified under the screenshots' label", e.Name)
		}
		for _, k := range []string{"step", "chrome_id"} {
			other := map[string]string{}
			for x, y := range signed {
				other[x] = y
			}
			other[k] += "x"
			if stepkey.Verify(v.ExtensionKey, labelLook, other, sig) {
				t.Fatalf("%s: verified with another %s", e.Name, k)
			}
		}
	}
}

// resultID is the id a result answers.
func resultID(body map[string]json.RawMessage) string {
	var id string
	_ = json.Unmarshal(body["id"], &id)
	return id
}

// The extension's sealed look (kiff/tafs vectors/chrome-look-seal.json,
// vendored byte for byte): planque opens it with the vector's test-only
// recipient key as takeChromeLook opens an upload, and gets the plain WebP;
// the relay vector's look step carries that recipient's look_key.
const lookSealSHA256 = "c86023e9cce672a9dcccc8440306b3a13bd36504dc7d8e0fac98a120e0d21ef2"

func TestTheExtensionsSealedLookOpensWithItsStepsKey(t *testing.T) {
	raw, err := os.ReadFile("testdata/chrome-look-seal.json")
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != lookSealSHA256 {
		t.Fatalf("testdata/chrome-look-seal.json isn't kiff/tafs' at %s: take it again and pin its hash", relayVectorCommit[:7])
	}
	var v struct {
		ChromeID string            `json:"chrome_id"`
		Step     string            `json:"step"`
		LookKey  string            `json:"look_key"`
		Private  string            `json:"test_only_recipient_private_key"`
		Info     string            `json:"info"`
		Image    map[string]string `json:"image"`
		SHA256   string            `json:"sha256"`
		Plain    string            `json:"plain"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	der, _ := base64.RawURLEncoding.DecodeString(v.Private)
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		t.Fatal(err)
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		t.Fatalf("the recipient key is a %T", k)
	}
	priv, err := ek.ECDH()
	if err != nil {
		t.Fatal(err)
	}
	if base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()) != v.LookKey {
		t.Fatal("look_key isn't the recipient key's public half")
	}
	if info, _ := base64.RawURLEncoding.DecodeString(v.Info); !bytes.Equal(info, lookInfo(v.ChromeID, v.Step)) {
		t.Fatalf("the extension binds %q, planque %q", info, lookInfo(v.ChromeID, v.Step))
	}
	c := newChromeRig(t)
	ctx := context.Background()
	put := func(image map[string]string) {
		t.Helper()
		var pic chromeLookPicture
		pic.SHA256 = v.SHA256
		pic.EPK, _ = base64.RawURLEncoding.DecodeString(image["epk"])
		pic.IV, _ = base64.RawURLEncoding.DecodeString(image["iv"])
		pic.CT, _ = base64.RawURLEncoding.DecodeString(image["ct"])
		if err := putDoc(ctx, c.s.KV, store.Item{PK: pkChromeLookPicture(v.ChromeID, v.Step), SK: "-"}, pic, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	put(v.Image)
	img, ok := c.s.takeChromeLook(ctx, v.ChromeID, v.Step, v.SHA256, priv)
	plain, _ := base64.RawURLEncoding.DecodeString(v.Plain)
	if !ok || !bytes.Equal(img, plain) {
		t.Fatal("planque didn't open the extension's sealed look to its plain bytes")
	}
	// Opened for another step, it doesn't.
	put(v.Image)
	if _, ok := c.s.takeChromeLook(ctx, v.ChromeID, v.Step+"x", v.SHA256, priv); ok {
		t.Fatal("the sealed look opened for another step")
	}

	// The relay vector's look step carries this look_key, and its picture
	// answer names this hash.
	rv := readRelayVector(t)
	var found bool
	for _, e := range rv.Steps {
		var st chromeStep
		_ = json.Unmarshal(e.Wire["step"], &st)
		if st.Op == "look" {
			found = st.LookKey == v.LookKey && st.ID == v.Step
		}
	}
	if !found {
		t.Fatal("the relay vector's look step doesn't carry the sealed look's key")
	}
}
