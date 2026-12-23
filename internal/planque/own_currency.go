package planque

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

// A call that makes a new payment says its own currency: there is no item yet to read one from. A call on money that's
// already there (a refund) is paid in that money's currency, whatever it says itself, so its currency is read.
//
// Which one a tool is, is the vendor's to say, in the API description the grant is pinned to by its digest
// (APIRequest.Digest): never in what a server lists when it's asked, which it can change. Whatever isn't sure keeps the
// read. The names below only ever keep it, never take it away.

// moneyItems are what holds money already: a call that names one by its id, or is made at one's address, acts on it.
var moneyItems = map[string]bool{"charge": true, "payment": true, "invoice": true, "intent": true, "refund": true, "transaction": true,
	"capture": true, "dispute": true, "reversal": true, "payout": true, "transfer": true}

// moneyBack are what an address says when a call is made on money that's there, with no id of it in the address.
var moneyBack = map[string]bool{"refund": true, "refunds": true, "reversal": true, "reversals": true, "reverse": true, "capture": true,
	"captures": true, "dispute": true, "disputes": true, "void": true, "cancel": true}

// moneyWords are in the name of an amount: one beside the counted amount is in a currency nobody named.
var moneyWords = map[string]bool{"amount": true, "fee": true, "price": true, "tax": true, "tip": true, "total": true, "discount": true,
	"cost": true, "surcharge": true, "rate": true, "sum": true}

// currencyName says an argument's name is a currency's, as KIFF reads one on a call (its carriedUnit).
func currencyName(name string) bool {
	n := strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(name))
	return n == "currency" || n == "currencycode"
}

func lastPart(path string) string { return path[strings.LastIndex(path, ".")+1:] }

// vendorAmountPath is where t's amount goes in the vendor's own arguments.
func (t ToolRequest) vendorAmountPath() string {
	if a, ok := t.Arguments[t.AmountArg]; ok {
		return a.Path
	}
	if t.AmountPath != "" {
		return t.AmountPath
	}
	return t.AmountArg
}

// currencyBesideAmount says path is a currency on the call itself, or in the object t's amount is in.
func (t ToolRequest) currencyBesideAmount(path string) bool {
	in := strings.TrimSuffix(path, lastPart(path))
	amount := t.vendorAmountPath()
	return currencyName(lastPart(path)) && (in == "" || in == strings.TrimSuffix(amount, lastPart(amount)))
}

// ownCurrency is the top-level argument in which every call of t says the currency it is in: op, the operation as the
// grant's pinned description has it, makes a new payment and requires a currency on the call, t fixes that to its
// amount_unit, and nothing else it sends is an amount. "" for any other tool.
func (t ToolRequest) ownCurrency(op CatalogTool) string {
	if t.AmountArg == "" || t.AmountUnit == "" || t.AmountLookup != nil || t.onMoneyThere(op.Path) || t.otherAmount() {
		return ""
	}
	found := ""
	for _, name := range requiredArgs(op.InputSchema) {
		if !currencyName(name) || !hasArg(op.InputSchema, name) {
			continue
		}
		if pin, fixed := t.Fixed[name]; !fixed || !isCurrency(pin, t.AmountUnit) || found != "" {
			return ""
		}
		found = name
	}
	return found
}

// onMoneyThere says t acts on money that's there: its address says so (/refunds, /charges/{id}), or it sends something
// named after such money, wherever in its arguments.
func (t ToolRequest) onMoneyThere(address string) bool {
	parts := strings.Split(address, "/")
	for i, p := range parts {
		if !strings.Contains(p, "{") {
			if anyWord(p, moneyBack) {
				return true
			}
			continue
		}
		if namesMoney(strings.Trim(p, "{}")) || i > 0 && namesMoney(parts[i-1]) {
			return true
		}
	}
	for path, pin := range t.Fixed {
		if namesMoney(path) || holdsName(pin, namesMoney) {
			return true
		}
	}
	for name, a := range t.Arguments {
		if namesMoney(name) || namesMoney(a.Path) || holdsName(a.Schema, namesMoney) {
			return true
		}
	}
	return false
}

// namesMoney says a name, or any part of a path, is after money that's there: charge_id, invoice_number, payment.id. How a
// payment is made isn't (payment_method, capture_method).
func namesMoney(name string) bool {
	words := nameWords(name)
	for i, w := range words {
		how := i+1 < len(words) && strings.TrimSuffix(words[i+1], "s") == "method"
		if moneyItems[strings.TrimSuffix(w, "s")] && !how {
			return true
		}
	}
	return false
}

// holdsName says some object in raw, a fixed value or a schema, has a field whose name is so. What can't be read is.
func holdsName(raw json.RawMessage, so func(string) bool) bool {
	if len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return true
	}
	var in func(v any) bool
	in = func(v any) bool {
		switch v := v.(type) {
		case []any:
			return slices.ContainsFunc(v, in)
		case map[string]any:
			for name, x := range v {
				if so(name) || in(x) {
					return true
				}
			}
		}
		return false
	}
	return in(v)
}

// otherAmount says t sends something beside its amount that may be one: a number, by itself or inside a list or an
// object, or a field named as an amount.
func (t ToolRequest) otherAmount() bool {
	for path, pin := range t.Fixed {
		if anyWord(lastPart(path), moneyWords) || holdsNumber(pin) {
			return true
		}
	}
	for name, a := range t.Arguments {
		if name == t.AmountArg {
			continue
		}
		if anyWord(name, moneyWords) || anyWord(lastPart(a.Path), moneyWords) || a.Type == "number" || a.Type == "integer" ||
			(a.Type == "array" || a.Type == "object") && takesNumber(a.Schema) {
			return true
		}
	}
	return false
}

// holdsNumber says a fixed value is a number, or has one or an amount's name in it.
func holdsNumber(raw json.RawMessage) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return true
	}
	var in func(v any) bool
	in = func(v any) bool {
		switch v := v.(type) {
		case float64:
			return true
		case []any:
			return slices.ContainsFunc(v, in)
		case map[string]any:
			for name, x := range v {
				if anyWord(name, moneyWords) || in(x) {
					return true
				}
			}
		}
		return false
	}
	return in(v)
}

// takesNumber says a list's or an object's schema lets a number in: it names one, or leaves some field's type unsaid.
func takesNumber(schema json.RawMessage) bool {
	var s struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Items      json.RawMessage            `json:"items"`
	}
	if len(bytes.TrimSpace(schema)) == 0 || json.Unmarshal(schema, &s) != nil {
		return true
	}
	switch s.Type {
	case "string", "boolean":
		return false
	case "array":
		return takesNumber(s.Items)
	case "object":
		for name, p := range s.Properties {
			if anyWord(name, moneyWords) || takesNumber(p) {
				return true
			}
		}
		return len(s.Properties) == 0
	}
	return true
}

func isCurrency(pin json.RawMessage, unit string) bool {
	var s string
	return json.Unmarshal(pin, &s) == nil && strings.EqualFold(s, unit)
}

// moneyUnitRefusal is what a request's money tools must change for KIFF to know the currency each call is in, or nil.
// pinned are the operations of the description the grant is pinned to, nil for a server a person signs in to: nothing
// says there which currency a call is in, and the read is asked for. byProfile: a profile sets its tools' money itself.
func moneyUnitRefusal(tools []ToolRequest, pinned []CatalogTool, byProfile bool) *toolRefusal {
	if !byProfile {
		for _, t := range tools {
			var op CatalogTool
			if i := slices.IndexFunc(pinned, func(c CatalogTool) bool { return c.Name == t.Tool }); i >= 0 {
				op = pinned[i]
			}
			if r := currencyRefusal(t, op); r != nil {
				return r
			}
		}
	}
	return fixedUnitsNotCurrency(tools)
}

func currencyRefusal(t ToolRequest, op CatalogTool) *toolRefusal {
	if t.AmountArg == "" || t.AmountUnit == "" || t.AmountLookup != nil {
		return nil
	}
	for path, pin := range t.Fixed {
		if t.currencyBesideAmount(path) && !isCurrency(pin, t.AmountUnit) {
			return &toolRefusal{Code: refAmountUnit, Tool: refTool(t), Field: "amount_unit", Want: "the currency the call is fixed to",
				Msg: t.Tool + " fixes " + path + " to " + string(pin) + " and counts its amount in " + t.AmountUnit + ": make them the same currency"}
		}
	}
	own := t.ownCurrency(op) != ""
	switch {
	case own && t.UnitLookup != nil:
		return &toolRefusal{Code: refLookup, Tool: refTool(t), Field: "unit_lookup", Want: "no unit_lookup",
			Msg: t.Tool + " makes a new payment in the currency it fixes, so there is nothing to read yet: leave out unit_lookup, and the read too if nothing else needs it"}
	case !own && t.UnitLookup == nil && t.ResourceArg != "":
		return &toolRefusal{Code: refLookup, Tool: refTool(t), Field: "unit_lookup", Want: "the read that says the " + t.ResourceArg + "'s currency",
			Msg: t.Tool + " moves money on a " + t.ResourceArg + " in " + t.AmountUnit + " but names no unit_lookup: add the read that takes the " + t.ResourceArg +
				" (one read of it, in this request) and name it in unit_lookup with the path of its currency, so KIFF refuses a payment in another currency. " +
				"A new payment has nothing to read yet: on an API with a key, use the operation that requires its currency, fix that to " + t.AmountUnit +
				" in fixed_arguments, send no other amount, and leave out unit_lookup"}
	}
	return nil
}

// pinnedAPI says g's operations are those of an API description pinned by its digest, not a server's or a provider's list.
func pinnedAPI(g *Grant) bool { return g.Request.API != nil && g.Request.Connector == nil }

func pinnedOperations(g *Grant) []CatalogTool {
	if !pinnedAPI(g) {
		return nil
	}
	return g.Catalog
}
