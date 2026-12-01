package planque

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/stepkey"
)

// checkoutV2Vector is the shared test vector for planque/checkout/v2: one
// block planque signs for a pay, and blocks each refused for one reason, every
// one with its own valid signature, so a verifier's refusals are tested on
// real bytes and real signatures. KIFF mirrors it (api/internal/purchase/
// testdata) and checks the same cases. The key is a test key: only its
// public half is kept.
const checkoutV2Vector = "testdata/checkout-v2.json"

type vectorPay struct {
	Tenant string   `json:"tenant"`
	Op     string   `json:"op"`
	Grant  string   `json:"grant"`
	URL    string   `json:"url"`
	Ref    string   `json:"ref"`
	Sites  []string `json:"sites"`
}

type vectorCase struct {
	Name  string          `json:"name"`
	Why   string          `json:"why"`
	Label string          `json:"label"`
	Block json.RawMessage `json:"block"`
	Sig   string          `json:"sig"`
}

type vectorFile struct {
	Note     string          `json:"note"`
	Label    string          `json:"label"`
	SPKI     string          `json:"spki"`
	Now      time.Time       `json:"now"`
	Pay      vectorPay       `json:"pay"`
	Block    json.RawMessage `json:"block"`
	Sig      string          `json:"sig"`
	BytesB64 string          `json:"bytes_b64"`
	Refused  []vectorCase    `json:"refused"`
	// DescribeOps are the describe permits' ops planque takes for pay.op, and
	// ones it refuses: a later describe is "<op>:describe:<[0-9a-z]{1,16}>".
	DescribeOps struct {
		Valid   []string `json:"valid"`
		Refused []string `json:"refused"`
	} `json:"describe_ops"`
}

// writeCheckoutV2Vector makes the vector anew with a fresh test key
// (PLANQUE_WRITE_VECTORS=1 go test -run TestTheCheckoutV2Vector).
func writeCheckoutV2Vector(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer := stepkey.Local{Key: key}
	read := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	pay := vectorPay{Tenant: "tnt_vector", Op: "op_vector_pay", Grant: "grt_vector", URL: "https://shop.example/checkout", Ref: "place", Sites: []string{"shop.example"}}
	b := checkoutBlock{V: labelCheckout, Tenant: pay.Tenant, Op: pay.Op, Grant: pay.Grant, Site: "shop.example", URL: pay.URL, Ref: pay.Ref,
		Lines: []browser.Line{{Item: "Blue pen", Quantity: 2, Price: "12.00"}}, Total: "12.00", TotalMinor: 1200, Scale: 2, Currency: "EUR",
		Merchant:   &browser.Merchant{Name: "Shop Example", Country: "FR"},
		Delivery:   &browser.Address{Name: "Test Person", Line1: "1 Test Street", PostalCode: "75001", City: "Paris", Country: "FR"},
		SiteDomain: "shop.example", ReadAt: read, Expires: read.Add(describedKept), Nonce: "q83vEjRWeJCrze8SNFZ4kA"}
	ctx := context.Background()
	sig, err := stepkey.SignBody(ctx, signer, labelCheckout, b)
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := stepkey.Bytes(labelCheckout, b)
	raw, _ := json.Marshal(b)
	v := vectorFile{
		Note: "planque/checkout/v2 test vector: block is valid at now for pay; each of refused is signed validly and refused for its why. " +
			"A line's price is the line's total (the row's last amount), so lines add up to total. Signed bytes are label, 0x00, JCS(block); sig is raw r||s, base64url; spki is the test key's public half. Test data only.",
		Label: labelCheckout, SPKI: signer.PublicKey(), Now: read.Add(5 * time.Minute), Pay: pay, Block: raw, Sig: sig,
		BytesB64: base64.StdEncoding.EncodeToString(msg)}
	refuse := func(name, why, label string, change func(m map[string]any)) {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		change(m)
		s, err := stepkey.SignBody(ctx, signer, label, m)
		if err != nil {
			t.Fatal(err)
		}
		v.Refused = append(v.Refused, vectorCase{Name: name, Why: why, Label: label, Block: mustJSON(m), Sig: s})
	}
	refuse("scale_3", "scale isn't EUR's ISO 4217 exponent (2)", labelCheckout, func(m map[string]any) { m["scale"], m["total_minor"] = 3, 12000 })
	refuse("eur_scale_0", "scale isn't EUR's ISO 4217 exponent (2)", labelCheckout, func(m map[string]any) { m["scale"], m["total_minor"] = 0, 12 })
	refuse("total_minor_off_total", "total_minor isn't total at scale (12.00 is 1200)", labelCheckout, func(m map[string]any) { m["total_minor"] = 1250 })
	refuse("expired", "expires has passed at now", labelCheckout, func(m map[string]any) {
		m["read_at"], m["expires"] = read.Add(-20*time.Minute).Format(time.RFC3339), read.Add(-5*time.Minute).Format(time.RFC3339)
	})
	refuse("expires_past_15_minutes", "expires is more than 15 minutes after read_at", labelCheckout, func(m map[string]any) {
		m["expires"] = read.Add(16 * time.Minute).Format(time.RFC3339)
	})
	refuse("nonce_not_22", "nonce isn't 16 bytes in base64url without padding (22 characters)", labelCheckout, func(m map[string]any) { m["nonce"] = "q83vEjRWeJCrze8S" })
	refuse("site_domain_not_the_hosts", "the url's host isn't site_domain or under it", labelCheckout, func(m map[string]any) { m["site_domain"] = "other.example" })
	refuse("another_url", "url isn't the pay's own url, byte for byte", labelCheckout, func(m map[string]any) { m["url"] = pay.URL + "?step=2" })
	refuse("v1_decimal_total", "a v1 block (decimal total, no total_minor) is no browser pay's amount", "planque/checkout/v1", func(m map[string]any) {
		m["v"] = "planque/checkout/v1"
		for _, k := range []string{"total_minor", "scale", "site_domain", "expires", "nonce"} {
			delete(m, k)
		}
	})
	// The label that verifies is the block's own v: a block signed under the
	// other version's label is refused, either way round.
	refuse("v2_block_under_v1_label", "a v2 block signed under the v1 label: v isn't the label that verifies", "planque/checkout/v1", func(m map[string]any) {})
	refuse("v1_block_under_v2_label", "a v1 block signed under the v2 label: v isn't the label that verifies", labelCheckout, func(m map[string]any) {
		m["v"] = "planque/checkout/v1"
		for _, k := range []string{"total_minor", "scale", "site_domain", "expires", "nonce"} {
			delete(m, k)
		}
	})
	v.DescribeOps.Valid, v.DescribeOps.Refused = describeOps(pay.Op)
	out, _ := json.MarshalIndent(v, "", "  ")
	if err := os.WriteFile(checkoutV2Vector, append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// checkV2 is a browser pay's amount check, as KIFF makes it (CheckoutBlock v2
// and checkoutBlockOf), written here to prove the vector: "" for a block that
// counts, else why it doesn't.
func checkV2(spki, label string, raw json.RawMessage, sig string, now time.Time, pay vectorPay) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return "unreadable"
	}
	if !stepkey.Verify(spki, label, m, sig) {
		return "signature"
	}
	if m["v"] != label {
		return "label"
	}
	if label != labelCheckout {
		return "not v2"
	}
	var b checkoutBlock
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil {
		return "fields"
	}
	scale, ok := isoExponent(b.Currency)
	switch {
	case !ok || b.Scale != scale:
		return "scale"
	case b.TotalMinor < 0:
		return "total_minor"
	}
	if minor, ok := minorOf(b.Total, scale); !ok || minor != b.TotalMinor {
		return "total_minor"
	}
	switch {
	case !b.Expires.After(b.ReadAt) || b.Expires.Sub(b.ReadAt) > describedKept:
		return "expires"
	case !now.Before(b.Expires):
		return "expired"
	}
	if n, err := base64.RawURLEncoding.DecodeString(b.Nonce); err != nil || len(n) != 16 || len(b.Nonce) != 22 {
		return "nonce"
	}
	if b.URL != pay.URL || b.Op != pay.Op || b.Tenant != pay.Tenant || b.Grant != pay.Grant || b.Ref != pay.Ref {
		return "url"
	}
	u, err := url.Parse(b.URL)
	if err != nil {
		return "url"
	}
	host := u.Hostname()
	if host != b.SiteDomain && !strings.HasSuffix(host, "."+b.SiteDomain) {
		return "site_domain"
	}
	if !slices.ContainsFunc(pay.Sites, func(s string) bool { return host == s || strings.HasSuffix(host, "."+s) }) {
		return "site"
	}
	return ""
}

// The vector holds: its block counts, its signed bytes are planque's
// canonical bytes, and each refused block is validly signed and refused for
// exactly one reason.
func TestTheCheckoutV2Vector(t *testing.T) {
	if os.Getenv("PLANQUE_WRITE_VECTORS") != "" {
		writeCheckoutV2Vector(t)
	}
	raw, err := os.ReadFile(checkoutV2Vector)
	if err != nil {
		t.Fatal(err)
	}
	var v vectorFile
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if v.Label != labelCheckout {
		t.Fatalf("label %q", v.Label)
	}
	var b checkoutBlock
	if err := json.Unmarshal(v.Block, &b); err != nil {
		t.Fatal(err)
	}
	msg, _ := stepkey.Bytes(labelCheckout, b)
	if base64.StdEncoding.EncodeToString(msg) != v.BytesB64 {
		t.Fatal("bytes_b64 isn't planque's label ‖ 0x00 ‖ JCS(block)")
	}
	if why := checkV2(v.SPKI, v.Label, v.Block, v.Sig, v.Now, v.Pay); why != "" {
		t.Fatalf("the block doesn't count: %s", why)
	}
	want := map[string]string{"scale_3": "scale", "eur_scale_0": "scale", "total_minor_off_total": "total_minor", "expired": "expired",
		"expires_past_15_minutes": "expires", "nonce_not_22": "nonce", "site_domain_not_the_hosts": "site_domain", "another_url": "url", "v1_decimal_total": "not v2",
		"v2_block_under_v1_label": "label", "v1_block_under_v2_label": "label"}
	if len(v.Refused) != len(want) {
		t.Fatalf("%d refused cases; want %d", len(v.Refused), len(want))
	}
	for _, c := range v.Refused {
		var m map[string]any
		_ = json.Unmarshal(c.Block, &m)
		if !stepkey.Verify(v.SPKI, c.Label, m, c.Sig) {
			t.Errorf("%s: its signature doesn't verify, so it proves nothing", c.Name)
		}
		if got := checkV2(v.SPKI, c.Label, c.Block, c.Sig, v.Now, v.Pay); got != want[c.Name] {
			t.Errorf("%s: refused for %q; want %q", c.Name, got, want[c.Name])
		}
	}
	// The describe permits it lists are the ones planque takes and refuses.
	for _, o := range v.DescribeOps.Valid {
		if !describePermitFor(o, v.Pay.Op) {
			t.Errorf("describe_ops.valid %s: refused", o)
		}
	}
	for _, o := range v.DescribeOps.Refused {
		if describePermitFor(o, v.Pay.Op) {
			t.Errorf("describe_ops.refused %s: taken", o)
		}
	}
	if len(v.DescribeOps.Valid) == 0 || len(v.DescribeOps.Refused) == 0 {
		t.Error("the vector lists no describe_ops")
	}
	// The block's fields are the ones planque's describe answers.
	e := newBrowserEnv(t)
	e.s.ChromeSigner = stepkey.Local{Key: mustKey(t)}
	g := e.connect()
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": "https://shop.example/checkout"}); code(sc) != "" {
		t.Fatalf("read: %v", sc)
	}
	_, sc := e.describePay(g, "op_v", "op_v:describe", map[string]any{"url": "https://shop.example/checkout", "ref": "place"})
	bb, _ := sc["browser_block"].(map[string]any)
	if bb == nil {
		t.Fatalf("describe: %v", sc)
	}
	var mine, theirs map[string]any
	_ = json.Unmarshal(mustJSON(bb["block"]), &mine)
	_ = json.Unmarshal(v.Block, &theirs)
	optional := []string{"shipping", "tax", "tax_included", "merchant", "delivery", "stripe_profile", "stripe_profile_from"}
	for k := range theirs {
		if _, ok := mine[k]; !ok && !slices.Contains(optional, k) {
			t.Errorf("the vector has %s; planque's describe doesn't", k)
		}
	}
	for k := range mine {
		if _, ok := theirs[k]; !ok && !slices.Contains(optional, k) {
			t.Errorf("planque's describe has %s; the vector doesn't", k)
		}
	}
	if why := checkV2(e.s.ChromeSigner.(stepkey.Local).PublicKey(), labelCheckout, mustJSON(bb["block"]), bb["sig"].(string), time.Now(),
		vectorPay{Tenant: tenant, Op: "op_v", Grant: g.ID, URL: "https://shop.example/checkout", Ref: "place", Sites: []string{"shop.example"}}); why != "" {
		t.Errorf("planque's own describe doesn't count: %s", why)
	}
}

func mustKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
