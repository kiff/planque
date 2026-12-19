package profile

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// A value of the wrong kind is refused in the profile's own words: the field
// and what it takes, never Go's struct and type names (Setup Eval run 23: an
// amount sent as a string, refused as "cannot unmarshal string into Go struct
// field Operation.operations.amount of type profile.Amount").
func TestAWrongKindOfValueSaysTheFieldAndWhatItTakes(t *testing.T) {
	raw := `{"v":"kiff.profile.v1","vendor":"Notion","transport":"mcp","pin":{"kind":"none"},"source":"drafted","test_proven":false,"operations":[{"tool":"create_refund","title":"Refund","kind":"write","amount":"amount"}]}`
	_, err := Parse([]byte(raw))
	if err == nil || !strings.Contains(err.Error(), "operations.amount is an object, not string") || strings.Contains(err.Error(), "Go struct") {
		t.Fatalf("%v", err)
	}
}

// Each refusal of a drafted amount's from, format or unit ends with one whole
// amount, and that amount passes: put in a money operation's place, the
// profile parses (Setup Eval run 23's loop: three refusals with nothing whole
// to send).
func TestAnAmountsRefusalGivesAWholeAmountThatPasses(t *testing.T) {
	raw, err := os.ReadFile("testdata/stripe-refunds.json")
	if err != nil {
		t.Fatal(err)
	}
	withAmount := func(a map[string]any) error {
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		for _, o := range p["operations"].([]any) {
			if op := o.(map[string]any); op["tool"] == "create_refund" {
				op["amount"] = a
			}
		}
		b, _ := json.Marshal(p)
		_, err := Parse(b)
		return err
	}
	if err := withAmount(map[string]any{"from": "argument", "arg": "amount", "format": "integer_minor", "scale": 2,
		"unit_read": map[string]any{"tool": "get_payment_intent", "args": map[string]any{"payment_intent": "$args.payment_intent"}, "path": "currency"}}); err != nil {
		t.Fatalf("the profile as it is: %v", err)
	}
	for name, bad := range map[string]map[string]any{
		"from":   {"from": "args", "arg": "amount", "format": "integer_minor", "scale": 2, "unit": "EUR"},
		"format": {"from": "argument", "arg": "amount", "format": "cents", "scale": 2, "unit": "EUR"},
		"unit":   {"from": "argument", "arg": "amount", "format": "integer_minor", "scale": 2},
	} {
		err := withAmount(bad)
		if err == nil {
			t.Fatalf("%s: a bad amount passed", name)
		}
		msg := err.Error()
		i := strings.Index(msg, ", such as ")
		if i < 0 || !strings.HasSuffix(msg, WholeAmount) {
			t.Fatalf("%s: no whole amount at the refusal's end: %s", name, msg)
		}
		var whole map[string]any
		if err := json.Unmarshal([]byte(msg[i+len(", such as "):]), &whole); err != nil {
			t.Fatalf("%s: the example isn't one JSON object: %v", name, err)
		}
		if err := withAmount(whole); err != nil {
			t.Fatalf("%s: the refusal's own example is refused: %v", name, err)
		}
	}
}

// A profile's fixed amount.unit is a currency's ISO 4217 code at its own
// scale: JPY at 2 would count 800 yen as 8.
func TestAProfilesFixedUnitIsACurrencyAtItsScale(t *testing.T) {
	raw, err := os.ReadFile("testdata/stripe-refunds.json")
	if err != nil {
		t.Fatal(err)
	}
	withUnit := func(unit string, scale int) error {
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		for _, o := range p["operations"].([]any) {
			if op := o.(map[string]any); op["tool"] == "create_refund" {
				op["amount"] = map[string]any{"from": "argument", "arg": "amount", "format": "integer_minor", "scale": scale, "unit": unit}
			}
		}
		b, _ := json.Marshal(p)
		_, err := Parse(b)
		return err
	}
	for _, c := range []struct {
		unit  string
		scale int
		says  string
	}{
		{"JPY", 2, "amount.scale for JPY is 0"},
		{"EUR", 0, "amount.scale for EUR is 2"},
		{"ABC", 2, "amount.unit ABC isn't an ISO 4217 currency code"},
	} {
		if err := withUnit(c.unit, c.scale); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s at %d: %v", c.unit, c.scale, err)
		}
	}
	for _, c := range []struct {
		unit  string
		scale int
	}{{"EUR", 2}, {"JPY", 0}} {
		if err := withUnit(c.unit, c.scale); err != nil {
			t.Errorf("%s at %d refused: %v", c.unit, c.scale, err)
		}
	}
}
