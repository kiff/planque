package permit_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/permit"
)

type oneKey struct{ pub ed25519.PublicKey }

func (k oneKey) Key(context.Context, string) (ed25519.PublicKey, error) { return k.pub, nil }

// Invariant: a purchase is paid on its Card's word only where KIFF signed that word, for that very purchase
// Category: money
// Attack: a caller writes the word into a permit KIFF signed without it, or shows a permit for one purchase with another's
// Refused: the signature doesn't check; the arguments aren't the signed ones; and a permit that says nobody, both, or a word
// not known here pays nothing
func TestWhoDecidedAPurchaseIsWhatKIFFSigned(t *testing.T) {
	k := fakes.NewKIFF()
	const aud = "https://planque.test/mcp/t1/g1"
	args := json.RawMessage(`{"purchase":{"lease":{"case":"pc_1"}}}`)
	v := &permit.Verifier{Keys: oneKey{k.Key.Public().(ed25519.PublicKey)}, Issuer: k.Issuer}
	want := permit.Want{Audience: aud, Tenant: "t1", Tool: "browse_pay", Args: args}
	mint := func(by, approval string) string {
		return k.Mint(fakes.Permit{Audience: aud, Tenant: "t1", Tool: "browse_pay", Sub: "agt_1", Op: "tc-1:pay", Args: args, DecidedBy: by, Approval: approval})
	}
	for name, c := range map[string]struct {
		by, approval string
		pays         bool
	}{
		"its Card":        {permit.DecidedByCard, "", true},
		"its owner":       {"", "exc_1", true},
		"nobody":          {"", "", false},
		"both at once":    {permit.DecidedByCard, "exc_1", false},
		"an unknown word": {"card", "", false},
	} {
		p, err := v.Verify(t.Context(), mint(c.by, c.approval), want)
		if err != nil || p.DecidedBy != c.by || p.PaysACase() != c.pays {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
	}
	// Written in by somebody else.
	parts := strings.Split(mint("", ""), ".")
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	parts[1] = base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(raw), `"op":`, `"decided_by":"card_limits","op":`, 1)))
	if _, err := v.Verify(t.Context(), strings.Join(parts, "."), want); !errors.Is(err, permit.ErrSignature) {
		t.Errorf("the word written into a signed permit: %v", err)
	}
	// Shown with another purchase.
	want.Args = json.RawMessage(`{"purchase":{"lease":{"case":"pc_2"}}}`)
	if _, err := v.Verify(t.Context(), mint(permit.DecidedByCard, ""), want); !errors.Is(err, permit.ErrArgs) {
		t.Errorf("another purchase under it: %v", err)
	}
}

// Invariant: a call is a purchase's own step only where KIFF signed that word
// Category: money
// Attack: a caller leaves the word out, or writes it into a permit
// Refused: read only from the signed permit, and one that was changed doesn't check
func TestAPurchasesOwnStepIsWhatKIFFSigned(t *testing.T) {
	k := fakes.NewKIFF()
	const aud = "https://planque.test/mcp/t1/g1"
	args := json.RawMessage(`{"url":"https://shop.example"}`)
	v := &permit.Verifier{Keys: oneKey{k.Key.Public().(ed25519.PublicKey)}, Issuer: k.Issuer}
	want := permit.Want{Audience: aud, Tenant: "t1", Tool: "browse_act", Args: args}
	for _, buys := range []bool{true, false} {
		raw := k.Mint(fakes.Permit{Audience: aud, Tenant: "t1", Tool: "browse_act", Sub: "agt_1", Op: "tc-1", Args: args, ToBuy: buys})
		if p, err := v.Verify(t.Context(), raw, want); err != nil || p.ToBuy != buys {
			t.Errorf("signed %v: %+v, %v", buys, p, err)
		}
		if !buys {
			continue
		}
		parts := strings.Split(raw, ".")
		claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
		parts[1] = base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(claims), `"to_buy":true`, `"to_buy":false`, 1)))
		if _, err := v.Verify(t.Context(), strings.Join(parts, "."), want); !errors.Is(err, permit.ErrSignature) {
			t.Errorf("the word taken out of a signed permit: %v", err)
		}
	}
}
