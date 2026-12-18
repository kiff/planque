package planque

import (
	"context"
	"io"
	"net/http"
	"testing"
)

// Table P: a sign-in and a grant end where they should. Each case is a known
// input and its exact outcome; the regression rows are at the end.

// cachedClient is planque's registration at the test vendor, "" with none.
func (e *env) cachedClient() string {
	e.t.Helper()
	var c struct {
		ClientID string `json:"client_id"`
	}
	m, err := e.s.OAuth.Discover(context.Background(), e.vendor.MCPURL())
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := getDoc(context.Background(), e.kv, pkClient(m.Issuer, e.s.redirect(), ClientName), "-", &c); err != nil {
		return ""
	}
	return c.ClientID
}

// P1: the first sign-in at a vendor registers planque's client and keeps it;
// the next sign-in there uses the same client, with no registration of its own.
func TestP1ASignInRegistersOnceAndTheNextReusesIt(t *testing.T) {
	e := newEnv(t)
	first := e.connect()
	cached := e.cachedClient()
	if cached == "" || first.ClientID != cached {
		t.Fatalf("after the first sign-in: grant's client %q, cached %q", first.ClientID, cached)
	}
	id, digest := e.request()
	if st, out := e.approveAndSignIn(id, digest); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("the second sign-in: %d %v", st, out)
	}
	second, _ := e.s.loadGrant(context.Background(), tenant, id)
	if second.ClientID != cached || e.cachedClient() != cached {
		t.Fatalf("the second sign-in registered again: %q, cached %q, first %q", second.ClientID, e.cachedClient(), cached)
	}
}

// P3: a vendor that no longer knows planque's client answers the code's
// exchange invalid_client. The grant fails, saying so; planque drops its cached
// registration (a new sign-in with it would fail the same way); and the next
// sign-in registers a new client and connects.
func TestP3AClientTheVendorForgotAtTheExchangeIsRegisteredAgain(t *testing.T) {
	e := newEnv(t)
	first := e.connect()
	old := e.cachedClient()
	e.vendor.TokenInvalidClient = 1
	id, digest := e.request()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, e.phone, "")
	if st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	resp, err := http.Get(out["sign_in_url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode == 200 && string(page) == "app opened" {
		t.Fatal("a sign-in whose code the vendor refused reached the app")
	}
	g, _ := e.s.loadGrant(context.Background(), tenant, id)
	if g.Status != StatusFailed {
		t.Fatalf("the grant after invalid_client: %s", g.Status)
	}
	if e.cachedClient() != "" {
		t.Fatal("the forgotten client is still cached")
	}
	next, digest := e.request()
	if st, out := e.approveAndSignIn(next, digest); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("the next sign-in: %d %v", st, out)
	}
	ng, _ := e.s.loadGrant(context.Background(), tenant, next)
	if ng.ClientID == "" || ng.ClientID == old || e.cachedClient() != ng.ClientID {
		t.Fatalf("the next sign-in didn't register again: %q (old %q, cached %q)", ng.ClientID, old, e.cachedClient())
	}
	if f, _ := e.s.loadGrant(context.Background(), tenant, first.ID); f.Status != StatusConnected {
		t.Fatalf("the earlier connection changed: %s", f.Status)
	}
}

// P4: the same answer to a refresh signs the grant out with its own cause
// (read as the vendor's doing) and drops the cached client, so connecting again
// registers a new one.
func TestP4AClientTheVendorForgotAtARefreshSignsOutAndIsDropped(t *testing.T) {
	e := newEnv(t)
	id := e.connectedRefunds()
	if e.cachedClient() == "" {
		t.Fatal("no client cached after connecting")
	}
	e.vendor.Expire()
	e.vendor.TokenInvalidClient = 1
	acct := "/v1/accounts/" + tenant + "/grants/" + id
	e.do("POST", acct+"/tools", map[string]any{"tools": []any{map[string]any{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true}}}, nil, "k_setup")
	g, _ := e.s.loadGrant(context.Background(), tenant, id)
	if g.Status != StatusNeedsReconnect || g.SignedOutCause != CauseClientForgotten || !vendorEndedIt(g) {
		t.Fatalf("after invalid_client on a refresh: %s %q", g.Status, g.SignedOutCause)
	}
	if e.cachedClient() != "" {
		t.Fatal("the forgotten client is still cached")
	}
}

// A client planque doesn't hold in its cache, or holds as another's, is never
// dropped on another grant's invalid_client.
func TestP3AnotherClientsCacheIsKept(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	cached := e.cachedClient()
	other := *g
	other.ClientID = "client_not_cached"
	e.s.forgetClient(context.Background(), &other)
	if e.cachedClient() != cached {
		t.Fatal("a grant on another client dropped the cached one")
	}
}

// Regression rows (E2, runs 1–21, planque's own), each its own test:
//   - run 20 (and 18 Nov), the fake vendor forgot its clients: fakes TestARegisteredClientIsKeptPastAMonth (P2);
//   - run 21, create_refund named no unit_lookup: TestARefundNamesTheReadOfItsChargesCurrency (P6);
//   - run 21, GetChargesCharge named by the path's word: TestANarrowedWriteTakesOnlyTheOperationsFields (P7);
//   - run 17, amount_scale with no amount_unit: TestEveryOtherAmountSourceStillDeclaresItsUnitAndScale (P8).
