package permit_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/permit"
)

// Invariant: an earlier pay counts as not ordered only where KIFF signed that its person said so, by that pay's operation
// Category: money
// Attack: the word written into a permit KIFF signed without it, another pay's operation put in its place, or an outcome that
// says something else
// Refused: the signature doesn't check, and any other outcome names no pay
func TestAPayThatWasntOrderedIsWhatKIFFSigned(t *testing.T) {
	k := fakes.NewKIFF()
	const aud = "https://planque.test/mcp/t1/g1"
	args := json.RawMessage(`{"url":"https://shop.example/checkout"}`)
	v := &permit.Verifier{Keys: oneKey{k.Key.Public().(ed25519.PublicKey)}, Issuer: k.Issuer}
	want := permit.Want{Audience: aud, Tenant: "t1", Tool: "browse_pay", Args: args}
	mint := func(settled any) string {
		return k.Mint(fakes.Permit{Audience: aud, Tenant: "t1", Tool: "browse_pay", Sub: "agt_1", Op: "tc-2:describe:2", Args: args, Settled: settled})
	}
	// The cases are KIFF's own, kept there as contract/testdata/settled-pays.json.
	raw, err := os.ReadFile("testdata/settled-pays.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID    string          `json:"id"`
		Claim json.RawMessage `json:"claim"`
		Lifts []string        `json:"lifts"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) < 10 {
		t.Fatalf("%d cases, %v", len(cases), err)
	}
	for _, c := range cases {
		var claim any
		if c.Claim != nil {
			claim = c.Claim
		}
		p, err := v.Verify(t.Context(), mint(claim), want)
		if err != nil || !slices.Equal(p.NotOrdered, c.Lifts) {
			t.Errorf("%s: lifts %q, not %q, %v", c.ID, p.NotOrdered, c.Lifts, err)
		}
	}
	edited := func(from, to string, settled any) error {
		parts := strings.Split(mint(settled), ".")
		raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		body := strings.Replace(string(raw), from, to, 1)
		if body == string(raw) {
			t.Fatalf("%s isn't in %s", from, raw)
		}
		parts[1] = base64.RawURLEncoding.EncodeToString([]byte(body))
		_, err := v.Verify(t.Context(), strings.Join(parts, "."), want)
		return err
	}
	if err := edited(`"op":"tc-2`, `"settled_pays":[{"op":"tc-1","outcome":"not_ordered"}],"op":"tc-2`, nil); !errors.Is(err, permit.ErrSignature) {
		t.Errorf("written into a signed permit: %v", err)
	}
	if err := edited(`"op":"tc-1"`, `"op":"tc-9"`, []map[string]string{{"op": "tc-1", "outcome": "not_ordered"}}); !errors.Is(err, permit.ErrSignature) {
		t.Errorf("another pay put in its place: %v", err)
	}
}
