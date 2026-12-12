package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/profile"
)

// A browser pay's amount is KIFF's to read from planque's signed checkout
// block, in the profile's unit and scale: its tool takes no amount argument,
// so it declares no amount, unit or scale (KIFF refuses a unit or scale with
// no argument for it to describe).
func TestACheckoutBlockPayDeclaresNoAmountUnitOrScale(t *testing.T) {
	b, tools, raw, msg := browserAsk(&BrowserRequest{Sites: []string{"shop.example"}, Currency: "EUR"}, nil, false, false, true, false)
	if msg != "" {
		t.Fatal(msg)
	}
	out, err := deriveProfileFields(raw, tools, true)
	if err != nil {
		t.Fatal(err)
	}
	g := &Grant{Request: Request{Browser: b}}
	found := false
	for _, tr := range tools {
		if tr.Tool != browsePay {
			continue
		}
		found = true
		c := kiffConnection(g, GrantedTool{ToolRequest: tr}, "", "")
		if c.AmountArg != "" || c.AmountPath != "" || c.AmountUnit != "" || c.AmountScale != nil || c.AmountFormat != "" || c.AmountLookup != nil {
			t.Fatalf("browse_pay declares an amount: arg %q path %q unit %q scale %v format %q", c.AmountArg, c.AmountPath, c.AmountUnit, c.AmountScale, c.AmountFormat)
		}
	}
	if !found {
		t.Fatal("no browse_pay in a paying grant's tools")
	}
	// The profile KIFF counts the pay by still says where the amount is and
	// in what: the checkout block, integer minor units, EUR at scale 2.
	p, err := profile.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range p.Operations {
		if op.Tool != browsePay {
			continue
		}
		if a := op.Amount; a == nil || a.From != "checkout_block" || a.Unit != "EUR" || a.Scale != 2 || a.Format != "integer_minor" {
			t.Fatalf("browse_pay's profile amount: %+v", op.Amount)
		}
	}
}

// Every other amount source still declares the tool's unit and scale,
// beside the argument (or path) they describe.
func TestEveryOtherAmountSourceStillDeclaresItsUnitAndScale(t *testing.T) {
	cases := map[string]profile.Amount{
		"argument": {From: "argument", Arg: "amount", Format: "integer_minor", Scale: 2, Unit: "EUR"},
		"path":     {From: "path", Path: "payment.amount", Format: "integer_minor", Scale: 2, Unit: "EUR"},
	}
	for name, a := range cases {
		t.Run(name, func(t *testing.T) {
			p := refundProfile()
			p.Operations[0].Amount = &a
			if a.From == "path" {
				p.Operations[0].RequiredArguments = []string{"payment"}
			}
			raw, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			tools := []ToolRequest{{Tool: "createRefund", Name: "refund", Title: "Refund a charge"}}
			if _, err := deriveProfileFields(raw, tools, false); err != nil {
				t.Fatal(err)
			}
			tr := tools[0]
			if tr.AmountUnit != "EUR" || tr.AmountScale == nil || *tr.AmountScale != 2 {
				t.Fatalf("unit %q scale %v", tr.AmountUnit, tr.AmountScale)
			}
			if tr.AmountArg == "" && tr.AmountPath == "" {
				t.Fatal("the unit and scale describe no argument")
			}
		})
	}
}
