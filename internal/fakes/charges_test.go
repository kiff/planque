package fakes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// toolCall calls the fake's tool through its own MCP route, with a live access token, and answers the result's text
// and whether it is an error.
func toolCall(t *testing.T, v *Vendor, h http.Handler, name string, args map[string]any) (string, bool) {
	t.Helper()
	if err := v.keep(context.Background(), kvAccess, "tok", []byte(time.Now().Add(time.Hour).Format(time.RFC3339Nano)), time.Hour); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer tok")
	h.ServeHTTP(rec, req)
	var out struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Result.Content) == 0 {
		t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
	}
	return out.Result.Content[0].Text, out.Result.IsError
}

func readCharge(t *testing.T, v *Vendor, h http.Handler, id string) (map[string]any, string) {
	t.Helper()
	text, isErr := toolCall(t, v, h, "stripe_api_read", map[string]any{"stripe_api_operation_id": "GetChargesCharge", "parameters": map[string]any{"id": id}})
	if isErr {
		return nil, text
	}
	var c map[string]any
	_ = json.Unmarshal([]byte(text), &c)
	return c, ""
}

// The outside review of the setup benchmark: the fake answered any charge id as an unrefunded 1,000.00 EUR charge, so a
// lookup by the wrong id passed. Its own charges are now each what they say, through its own route: the tasks' euro
// charges, two in pounds, one refunded in full, one with no currency, and an unknown id refused as Stripe refuses it.
func TestTheFakesChargesAreEachTheirOwn(t *testing.T) {
	v, h := NewVendorAt("https://vendor.test")
	for id, want := range map[string]struct {
		currency string
		refunded bool
	}{"ch_customer_1": {"eur", false}, "ch_customer_gbp_1": {"gbp", false}, "ch_refunded": {"eur", true}} {
		c, why := readCharge(t, v, h, id)
		if why != "" || c["currency"] != want.currency || c["refunded"] != want.refunded || c["id"] != id {
			t.Errorf("%s: %v %q", id, c, why)
		}
	}
	if c, why := readCharge(t, v, h, "ch_no_currency"); why != "" || c["amount"] != float64(5000) {
		t.Errorf("no currency: %v %q", c, why)
	} else if _, has := c["currency"]; has {
		t.Errorf("no currency, yet it names one: %v", c)
	}
	if _, why := readCharge(t, v, h, UnknownCharge); !strings.Contains(why, `"code":"resource_missing"`) || !strings.Contains(why, "No such charge: 'ch_unknown'") {
		t.Errorf("an unknown id: %q", why)
	}
	// Any other id reads as before, for the checks that ask about any charge; strict, it is refused too.
	if c, why := readCharge(t, v, h, "ch_1"); why != "" || c["currency"] != "eur" {
		t.Errorf("another id, not strict: %v %q", c, why)
	}
	v.StrictCharges = true
	if _, why := readCharge(t, v, h, "ch_1"); !strings.Contains(why, "No such charge: 'ch_1'") {
		t.Errorf("another id, strict: %q", why)
	}
}

// A refund of a charge refunded in full, or of one the fake has none of, is refused as Stripe refuses it and never
// recorded; a refund of one of its own charges is recorded once.
func TestTheFakeRefusesARefundStripeWould(t *testing.T) {
	v, h := NewVendorAt("https://vendor.test")
	if text, isErr := toolCall(t, v, h, "create_refund", map[string]any{"charge": "ch_refunded", "amount": 100}); !isErr || !strings.Contains(text, "charge_already_refunded") {
		t.Fatalf("a refunded charge: %v %q", isErr, text)
	}
	if text, isErr := toolCall(t, v, h, "stripe_api_write", map[string]any{"stripe_api_operation_id": "PostRefunds", "parameters": map[string]any{"charge": UnknownCharge, "amount": 100}}); !isErr || !strings.Contains(text, "No such charge") {
		t.Fatalf("an unknown charge, narrowed: %v %q", isErr, text)
	}
	if text, isErr := toolCall(t, v, h, "create_refund", map[string]any{"charge": "ch_customer_1", "amount": 500}); isErr {
		t.Fatalf("one of its charges: %q", text)
	}
	calls, err := v.CallsSoFar(context.Background())
	if err != nil || len(calls) != 1 || calls[0].Args["charge"] != "ch_customer_1" {
		t.Fatalf("recorded: %v %v", calls, err)
	}
}
