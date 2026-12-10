package planque

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/issuing"
	"github.com/kiff/planque/internal/spt"
	"github.com/kiff/planque/internal/stepkey"
	"github.com/kiff/planque/internal/store"
)

// describePay is the gateway's describe of a pay: browse_pay with its
// header, under a permit for the op given.
func (e *browserEnv) describePay(g *Grant, header, op string, args map[string]any) (string, map[string]any) {
	e.t.Helper()
	h := http.Header{}
	h.Set(CheckoutDescribeHeader, header)
	args[IdempotencyArg] = op
	// The describe's argument is the header's op, unless the case sets it
	// (nil leaves it out).
	if v, set := args["checkout_describe"]; !set {
		args["checkout_describe"] = header
	} else if v == nil {
		delete(args, "checkout_describe")
	}
	raw := mustJSON(args)
	ctx := withCheckoutHeader(context.Background(), h)
	return textOf(e.s.call(ctx, g, browsePay, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browsePay, Sub: g.Request.Agent, Op: op, Args: raw})))
}

// The gateway's describe of a pay answers the checkout planque read and
// kept, signed under its own label, starting no browser and paying
// nothing; only under a permit for that describe, only after a read, and
// never for a checkout whose pay ended unknown.
func TestAPayIsDescribedFromItsKeptRead(t *testing.T) {
	e := newBrowserEnv(t)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	signer := stepkey.Local{Key: key}
	e.s.ChromeSigner = signer
	g := e.connect()
	e.b.Delivery = &browser.Address{Name: "Acme SAS", Line1: "12 rue des Lilas", PostalCode: "69003", City: "Lyon", Country: "FR"}
	pay := map[string]any{"url": fakes.ShopCheckout, "ref": "place"}

	// Before a read: no block.
	if _, sc := e.describePay(g, "op_pay0", "op_pay0:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != browser.CodeTotalUnread {
		t.Fatalf("before a read: %v", sc)
	}
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("read: %v", sc)
	}
	sessions := e.b.Sessions
	// A permit for another op, a bad header, or steps: refused.
	for name, c := range map[string][3]string{
		"another op":    {"op_pay1", "op_pay1"},
		"a bad header":  {"op pay 1", "op pay 1:describe"},
		"the pay's own": {"op_pay1", "op_pay1:open"},
	} {
		if _, sc := e.describePay(g, c[0], c[1], map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) == "" {
			t.Errorf("%s: described", name)
		}
	}
	// Without its argument, or with another op's: refused (fail closed).
	for name, c := range map[string]struct {
		op  string
		arg any
	}{"no argument": {"op_pay81", nil}, "another op's": {"op_pay82", "op_pay9"}, "empty": {"op_pay83", ""}} {
		if _, sc := e.describePay(g, c.op, c.op+":describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place", "checkout_describe": c.arg}); code(sc) != CodeBadArguments || sc["browser_block"] != nil {
			t.Errorf("%s: %v", name, sc)
		}
	}
	if _, sc := e.describePay(g, "op_pay5", "op_pay5:describe", map[string]any{"url": fakes.ShopCheckout}); sc["browser_block"] != nil {
		t.Errorf("no ref: described %v", sc)
	}

	_, sc := e.describePay(g, "op_pay1", "op_pay1:describe", pay)
	bb, _ := sc["browser_block"].(map[string]any)
	if code(sc) != "" || bb == nil {
		t.Fatalf("describe: %v", sc)
	}
	raw, _ := json.Marshal(bb["block"])
	var b checkoutBlock
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	if b.V != labelCheckout || b.Tenant != tenant || b.Op != "op_pay1" || b.Grant != g.ID || b.Site != "shop.example" || b.Ref != "place" ||
		b.Total != "2.50" || b.Currency != "EUR" || len(b.Lines) != 1 || b.Delivery == nil || b.Delivery.Line1 != "12 rue des Lilas" || b.ReadAt.IsZero() ||
		b.TotalMinor != 250 || b.Scale != 2 || b.SiteDomain != "shop.example" || !b.Expires.Equal(b.ReadAt.Add(15*time.Minute)) || len(b.Nonce) != 22 {
		t.Fatalf("block: %+v", b)
	}
	if !stepkey.Verify(signer.PublicKey(), labelCheckout, b, bb["sig"].(string)) {
		t.Fatal("the block's signature doesn't verify under the checkout label")
	}
	if stepkey.Verify(signer.PublicKey(), labelDescribe, b, bb["sig"].(string)) {
		t.Fatal("the block verifies as a sealed fill's")
	}
	// No browser was started, nothing was paid.
	if e.b.Sessions != sessions || len(e.b.Orders) != 0 {
		t.Fatalf("the describe started %d sessions, placed %d orders", e.b.Sessions-sessions, len(e.b.Orders))
	}
	// Too long after the read: no block.
	var rec checkoutRecord
	it, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
	if err != nil {
		t.Fatal(err)
	}
	rec.ReadAt = rec.ReadAt.Add(-checkoutKept - time.Minute)
	if err := putDoc(context.Background(), e.s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: it.TTL}, rec, store.Cond{Ver: &it.Ver}); err != nil {
		t.Fatal(err)
	}
	if _, sc := e.describePay(g, "op_pay6", "op_pay6:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != browser.CodeTotalUnread {
		t.Errorf("stale: %v", sc)
	}
	// A checkout whose earlier pay ended unknown: no block.
	it, _ = getDoc(context.Background(), e.s.KV, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
	rec.ReadAt, rec.UnknownAt = time.Now().UTC(), time.Now().UTC()
	if err := putDoc(context.Background(), e.s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: it.TTL}, rec, store.Cond{Ver: &it.Ver}); err != nil {
		t.Fatal(err)
	}
	if _, sc := e.describePay(g, "op_pay7", "op_pay7:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != browser.CodeOutcomeUnknown {
		t.Errorf("unknown: %v", sc)
	}
	// The argument without the header: refused, before any browser, and
	// nothing is paid.
	payArgs := map[string]any{"url": fakes.ShopCheckout, "ref": "place", "checkout_describe": "op_pay10", IdempotencyArg: "op_pay10"}
	raw = mustJSON(payArgs)
	if out, sc := textOf(e.s.call(context.Background(), g, browsePay, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browsePay, Sub: g.Request.Agent, Op: "op_pay10", Args: raw}))); code(sc) != CodeBadArguments || e.b.Sessions != sessions || len(e.b.Orders) != 0 {
		t.Errorf("the argument without the header: %s", out)
	}
	// Only browse_pay describes.
	h := http.Header{}
	h.Set(CheckoutDescribeHeader, "op_x")
	args := map[string]any{"url": fakes.ShopCheckout, "checkout_describe": "op_x", IdempotencyArg: "op_x:describe"}
	raw = mustJSON(args)
	if out, sc := textOf(e.s.call(withCheckoutHeader(context.Background(), h), g, "browse_checkout", raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "browse_checkout", Sub: g.Request.Agent, Op: "op_x:describe", Args: raw}))); code(sc) != CodeBadArguments || !strings.Contains(out, "only browse_pay") {
		t.Errorf("another tool: %s", out)
	}
}

// A checkout's block says tokens only where planque can pay it by token:
// the seller names its Stripe profile, and planque's token client and card
// issuer are both set. Otherwise the field is left out, and KIFF pays by
// card fill rather than asking for a token planque can't issue.
func TestTheBlockSaysTokensOnlyWhenPlanqueCanPayByToken(t *testing.T) {
	e := newBrowserEnv(t)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	e.s.ChromeSigner = stepkey.Local{Key: key}
	g := e.connect()
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("read: %v", sc)
	}
	profile := func(p string) {
		var rec checkoutRecord
		it, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
		if err != nil {
			t.Fatal(err)
		}
		rec.Checkout.StripeProfile, rec.Checkout.StripeProfileFrom = p, ""
		if p != "" {
			rec.Checkout.StripeProfileFrom = "shop.example"
		}
		rec.ReadAt = time.Now().UTC()
		if err := putDoc(context.Background(), e.s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: it.TTL}, rec, store.Cond{Ver: &it.Ver}); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	described := func() (bool, bool) {
		t.Helper()
		n++
		op := "op_tok" + strconv.Itoa(n)
		_, sc := e.describePay(g, op, op+":describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
		bb, _ := sc["browser_block"].(map[string]any)
		if bb == nil {
			t.Fatalf("describe: %v", sc)
		}
		block, _ := bb["block"].(map[string]any)
		v, set := block["tokens"]
		return v == true, set
	}
	issuer, err := issuing.New("rk_test_cards", "ich_test")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name            string
		profile         string
		issuing, tokens bool
		want            bool
	}{
		{"a profile, tokens and issuing set", "profile_test_61", true, true, true},
		{"a profile, no token client", "profile_test_61", true, false, false},
		{"a profile, no issuer", "profile_test_61", false, true, false},
		{"a profile, neither", "profile_test_61", false, false, false},
		{"no profile, both set", "", true, true, false},
	} {
		e.s.Issuing, e.s.Tokens = nil, nil
		if c.issuing {
			e.s.Issuing = issuer
		}
		if c.tokens {
			e.s.Tokens = &spt.Client{}
		}
		profile(c.profile)
		got, set := described()
		if got != c.want || set != c.want {
			t.Errorf("%s: tokens %v (set %v), want %v", c.name, got, set, c.want)
		}
	}
}
