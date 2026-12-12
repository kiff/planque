package planque

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/store"
)

const (
	productsKeyA = "tafs-products-key-one-0123456789abcdef"
	productsKeyB = "tafs-products-key-two-0123456789abcdef"
)

// keepProduct keeps a read as browse_product does, for tenant t.
func keepProduct(t *testing.T, e *env, rec productRecord) {
	t.Helper()
	it := store.Item{PK: tenantPK(rec.Tenant), SK: skProduct(rec.ID), Ver: 1, TTL: rec.ReadAt.Add(productKept).Unix()}
	if err := putDoc(context.Background(), e.s.KV, it, rec, store.Cond{}); err != nil {
		t.Fatal(err)
	}
}

func aProductRecord(at time.Time) productRecord {
	days := 4
	return productRecord{ID: "prd_ABC234", Tenant: tenant, Grant: "g_secret_grant", Agent: "taf_1", Run: "run_01", Op: "op_7",
		Site: "shop.example", URL: "https://shop.example/tv?variant=black", Source: "json-ld", ReadAt: at,
		Product: browser.Product{Name: "TV", Image: "https://img.example/tv.jpg", Price: &browser.Money{Minor: 37900, Currency: "EUR"},
			Seller: "Shop Example", Delivery: &browser.Delivery{MaxDays: &days}, Returns: &browser.Returns{Window: "finite", Days: 30, Free: true}}}
}

// tafs cloud reads a kept product read with its own key: the facts and the
// read's taf, run, site, address and time, and nothing of the grant, the
// call or the page.
func TestTafsCloudReadsAKeptProductWithItsOwnKey(t *testing.T) {
	e := newEnv(t)
	base := time.Unix(time.Now().Unix(), 0).UTC()
	e.s.Now = func() time.Time { return base.Add(10 * time.Minute) }
	e.s.ProductsKeys = func(context.Context) (string, error) { return productsKeyA, nil }
	keepProduct(t, e, aProductRecord(base))
	path := "/v1/accounts/" + tenant + "/products/prd_ABC234"

	st, out := e.do("GET", path, nil, nil, productsKeyA)
	if st != 200 || out["read_id"] != "prd_ABC234" || out["agent"] != "taf_1" || out["run"] != "run_01" || out["site"] != "shop.example" ||
		out["url"] != "https://shop.example/tv?variant=black" || out["read_at"] != base.Format(time.RFC3339) {
		t.Fatalf("read: %d %v", st, out)
	}
	pr, _ := out["product"].(map[string]any)
	if pr["name"] != "TV" || pr["seller"] != "Shop Example" {
		t.Fatalf("facts: %v", pr)
	}
	b := mustJSONString(out)
	for _, never := range []string{"g_secret_grant", "op_7", "json-ld", "grant", "tenant", "source"} {
		if strings.Contains(b, never) {
			t.Errorf("%q went out: %s", never, b)
		}
	}
	if len(out) != 7 {
		t.Errorf("fields: %v", out)
	}
	// The key opens nothing else: another account route reads it as no one's.
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/catalog", nil, nil, productsKeyA); st != 401 && st != 403 {
		t.Errorf("the products key read the catalog: %d", st)
	}
}

// Another account's read, a missing one, one past its hour and a malformed
// id all answer the same 404, so the key can't tell one from another.
func TestAProductReadOfAnotherAccountIsTheSameAsNone(t *testing.T) {
	e := newEnv(t)
	base := time.Unix(time.Now().Unix(), 0).UTC()
	now := base.Add(time.Minute)
	e.s.Now = func() time.Time { return now }
	e.s.ProductsKeys = func(context.Context) (string, error) { return productsKeyA, nil }
	keepProduct(t, e, aProductRecord(base))
	other := aProductRecord(base)
	other.ID, other.Tenant = "prd_OTHER2", "t_other"
	keepProduct(t, e, other)
	// A record kept under this account that names another one isn't this account's.
	moved := aProductRecord(base)
	moved.ID, moved.Tenant = "prd_MOVED2", "t_other"
	it := store.Item{PK: tenantPK(tenant), SK: skProduct(moved.ID), Ver: 1, TTL: base.Add(productKept).Unix()}
	if err := putDoc(context.Background(), e.s.KV, it, moved, store.Cond{}); err != nil {
		t.Fatal(err)
	}

	_, gone := e.do("GET", "/v1/accounts/"+tenant+"/products/prd_NONE22", nil, nil, productsKeyA)
	for _, path := range []string{
		"/v1/accounts/" + tenant + "/products/prd_OTHER2",
		"/v1/accounts/t_other/products/prd_ABC234",
		"/v1/accounts/" + tenant + "/products/prd_MOVED2",
		"/v1/accounts/" + tenant + "/products/not_a_read",
		"/v1/accounts/" + tenant + "/products/prd_" + strings.Repeat("A", 65),
	} {
		st, out := e.do("GET", path, nil, nil, productsKeyA)
		if st != 404 || mustJSONString(out) != mustJSONString(gone) {
			t.Errorf("%s: %d %v, want the same 404 as a missing read (%v)", path, st, out, gone)
		}
	}
	// Past its hour, though the store still holds it.
	now = base.Add(productKept)
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/products/prd_ABC234", nil, nil, productsKeyA); st != 404 || mustJSONString(out) != mustJSONString(gone) {
		t.Errorf("an expired read: %d %v", st, out)
	}
}

// With no key set, or a part that holds none, nothing is served; a wrong
// key is refused; during a rotation both keys open it.
func TestTheProductKeyIsSetAndRotatedOnlyAsAPartAllows(t *testing.T) {
	e := newEnv(t)
	base := time.Unix(time.Now().Unix(), 0).UTC()
	e.s.Now = func() time.Time { return base }
	keepProduct(t, e, aProductRecord(base))
	path := "/v1/accounts/" + tenant + "/products/prd_ABC234"

	// No reader at all.
	if st, _ := e.do("GET", path, nil, nil, productsKeyA); st != 503 {
		t.Fatalf("unset: %d", st)
	}
	part := ""
	e.s.ProductsKeys = func(context.Context) (string, error) { return part, nil }
	for _, bad := range []string{"", "short", `["` + productsKeyA + `","` + productsKeyB + `","` + productsKeyA + `x"]`,
		`["` + productsKeyA + `", "short"]`, `[]`, `{"k":"` + productsKeyA + `"}`, productsKeyA + "\"", `["` + productsKeyA + `"`} {
		part = bad
		if st, _ := e.do("GET", path, nil, nil, productsKeyA); st != 503 {
			t.Errorf("part %q: %d, want 503", bad, st)
		}
	}
	part = `["` + productsKeyA + `", "` + productsKeyB + `"]`
	for _, k := range []string{productsKeyA, productsKeyB} {
		if st, _ := e.do("GET", path, nil, nil, k); st != 200 {
			t.Errorf("rotation, key %q: %d", k[:12], st)
		}
	}
	part = productsKeyB
	for _, k := range []string{"", productsKeyA, productsKeyB + "x", productsKeyB[:MinProductsKey], strings.ToUpper(productsKeyB)} {
		if st, _ := e.do("GET", path, nil, nil, k); st != 401 {
			t.Errorf("key %q after the rotation: %d, want 401", k, st)
		}
	}
	// The key goes as a Bearer, nothing else: the bare key, or under another scheme, opens nothing.
	for _, h := range []string{productsKeyB, "Basic " + productsKeyB, "bearer " + productsKeyB} {
		req, _ := http.NewRequest("GET", e.url+path, nil)
		req.Header.Set("Authorization", h)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Errorf("Authorization %q: %d, want 401", h[:8], resp.StatusCode)
		}
	}
}

func TestProductsKeysTakesOnlyTokensOfTheirLength(t *testing.T) {
	if got := ProductsKeys("  " + productsKeyA + " "); len(got) != 1 || got[0] != productsKeyA {
		t.Errorf("one key: %v", got)
	}
	if got := ProductsKeys(strings.Repeat("a", MinProductsKey-1)); got != nil {
		t.Errorf("a short key: %v", got)
	}
	if got := ProductsKeys(strings.Repeat("a", MinProductsKey-1) + " b"); got != nil {
		t.Errorf("a key with a space: %v", got)
	}
}
