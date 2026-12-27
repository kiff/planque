package planque

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/openapi"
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

// saysCurrency says a name has a currency in it: presentment_currency, settlement.currencyCode.
func saysCurrency(name string) bool { return strings.Contains(strings.ToLower(name), "currenc") }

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
// amount_unit, and nothing else it sends is an amount or a currency. "" for any other tool.
func (t ToolRequest) ownCurrency(op CatalogTool) string {
	if t.AmountArg == "" || t.AmountUnit == "" || t.AmountLookup != nil || t.onMoneyThere(op.Path) || t.otherAmount(op.InputSchema) {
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
	if t.otherCurrency(found) {
		return ""
	}
	return found
}

// otherCurrency says t sends a currency beside the one in the argument own: which of the two the person's money is in,
// nobody said.
func (t ToolRequest) otherCurrency(own string) bool {
	for path, pin := range t.Fixed {
		if path != own && saysCurrency(path) || holdsName(pin, saysCurrency) {
			return true
		}
	}
	return t.setsCurrency()
}

// onMoneyThere says t acts on money that's there: its address says so (/refunds, /charges/{id}), or it sends something
// named after such money, wherever in its arguments.
func (t ToolRequest) onMoneyThere(address string) bool {
	return addressedToMoney(address) || t.sendsMoneysName()
}

// needsMoneysCurrency says the currency of the money that a call of t acts on is to be read. Where the operation itself requires a currency and t fixes that to its amount's, only its address says so,
// and not a field that's named after such money (a new payment's transfer_data).
func (t ToolRequest) needsMoneysCurrency(op CatalogTool) bool {
	if addressedToMoney(op.Path) {
		return true
	}
	return t.sendsMoneysName() && !slices.ContainsFunc(requiredArgs(op.InputSchema), func(name string) bool {
		pin, fixed := t.Fixed[name]
		return fixed && currencyName(name) && isCurrency(pin, t.AmountUnit)
	})
}

// addressedToMoney says a call at address is made on money that's there.
func addressedToMoney(address string) bool {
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
	return false
}

// sendsMoneysName says t sends something named after money that's there, wherever in its arguments.
func (t ToolRequest) sendsMoneysName() bool {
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

// otherAmount says t sends something beside its amount that may be one: a field named as an amount, or one that takes a
// number in the vendor's own schema, by itself or inside a list or an object. The schema says it, never how the request
// writes a value: "100" sent to a whole-number field is a number there.
func (t ToolRequest) otherAmount(schema json.RawMessage) bool {
	for path, pin := range t.Fixed {
		if anyWord(lastPart(path), moneyWords) || holdsNumber(pin, schemaAt(schema, path)) {
			return true
		}
	}
	for name, a := range t.Arguments {
		if name == t.AmountArg {
			continue
		}
		if anyWord(name, moneyWords) || anyWord(lastPart(a.Path), moneyWords) || a.Type == "number" || a.Type == "integer" {
			return true
		}
		if a.Type != "boolean" && (takesNumber(schemaAt(schema, cmp.Or(a.Path, name))) || (a.Type == "array" || a.Type == "object") && takesNumber(a.Schema)) {
			return true
		}
	}
	return false
}

// schemaField is what a schema says of one value: its type or types, and what's inside it.
type schemaField struct {
	Type       json.RawMessage            `json:"type"`
	Properties map[string]json.RawMessage `json:"properties"`
	Items      json.RawMessage            `json:"items"`
}

// fieldOf reads one, with its types; none when it doesn't say, or can't be read.
func fieldOf(schema json.RawMessage) (f schemaField, types []string) {
	if json.Unmarshal(schema, &f) != nil {
		return schemaField{}, nil
	}
	var one string
	if json.Unmarshal(f.Type, &one) == nil {
		return f, []string{one}
	}
	_ = json.Unmarshal(f.Type, &types)
	return f, types
}

// schemaAt is what schema says at a dotted path, nil when it doesn't.
func schemaAt(schema json.RawMessage, path string) json.RawMessage {
	for _, name := range strings.Split(path, ".") {
		f, _ := fieldOf(schema)
		schema = f.Properties[name]
	}
	return schema
}

// holdsNumber says a fixed value is a number where schema has it, or holds one, or an amount's name.
func holdsNumber(raw, schema json.RawMessage) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return true
	}
	var in func(v any, schema json.RawMessage) bool
	in = func(v any, schema json.RawMessage) bool {
		f, _ := fieldOf(schema)
		switch v := v.(type) {
		case float64:
			return true
		case string:
			return takesNumber(schema)
		case []any:
			return slices.ContainsFunc(v, func(x any) bool { return in(x, f.Items) })
		case map[string]any:
			for name, x := range v {
				if anyWord(name, moneyWords) || in(x, f.Properties[name]) {
					return true
				}
			}
		}
		return false
	}
	return in(v, schema)
}

// takesNumber says a field's schema lets a number in: it says so, names one inside, or leaves some field's type unsaid.
func takesNumber(schema json.RawMessage) bool {
	f, types := fieldOf(schema)
	return len(types) == 0 || slices.ContainsFunc(types, func(kind string) bool {
		switch kind {
		case "string", "boolean", "null":
			return false
		case "array":
			return takesNumber(f.Items)
		case "object":
			for name, p := range f.Properties {
				if anyWord(name, moneyWords) || takesNumber(p) {
					return true
				}
			}
			return len(f.Properties) == 0
		}
		return true
	})
}

// isCurrency says a fixed value is the currency an amount is counted in. A space in the value isn't left out: the vendor
// would get it.
func isCurrency(pin json.RawMessage, unit string) bool {
	var s string
	return json.Unmarshal(pin, &s) == nil && strings.EqualFold(s, strings.TrimSpace(unit))
}

// moneyUnitRefusal is what a request's money tools must change for KIFF to know the currency each call is in, or nil.
// pinned are the operations of the description the grant is pinned to, nil for a server a person signs in to: nothing
// says there which currency a call is in, and the read is asked for. byProfile: a profile says itself which of its tools need
// the read, and only a currency fixed to another than the amount's is refused here.
func moneyUnitRefusal(tools []ToolRequest, pinned []CatalogTool, byProfile bool) *toolRefusal {
	var refused faults
	for _, t := range tools {
		refused.add(fixedToAnother(t))
		if !byProfile {
			var op CatalogTool
			if i := slices.IndexFunc(pinned, func(c CatalogTool) bool { return c.Name == t.Tool }); i >= 0 {
				op = pinned[i]
			}
			refused.add(currencyRefusal(t, op))
		}
	}
	refused.add(fixedUnitsNotCurrency(tools))
	return refused.refusal()
}

// listedOperations are an API description's operations as a server's tools are listed.
func listedOperations(snap *openapi.Snapshot) []CatalogTool {
	listed := make([]CatalogTool, 0, len(snap.Operations))
	for _, op := range snap.Operations {
		listed = append(listed, CatalogTool{Name: op.Name, Method: op.Method, Path: op.Path, InputSchema: op.InputSchema})
	}
	return listed
}

// setsCurrency says the taf itself says a currency on each call.
func (t ToolRequest) setsCurrency() bool {
	for name, a := range t.Arguments {
		if saysCurrency(name) || saysCurrency(a.Path) || holdsName(a.Schema, saysCurrency) {
			return true
		}
	}
	return false
}

// fixedCurrency is the currency t fixes on the call beside its amount, "" with none, or with two that differ.
func (t ToolRequest) fixedCurrency() string {
	found := ""
	for path, pin := range t.Fixed {
		var code string
		if !t.currencyBesideAmount(path) || json.Unmarshal(pin, &code) != nil {
			continue
		}
		code = strings.ToUpper(strings.TrimSpace(code))
		if found != "" && found != code {
			return ""
		}
		found = code
	}
	return found
}

// fixedToAnother refuses a call whose currency is fixed to another than the one its amount is counted in.
func fixedToAnother(t ToolRequest) *toolRefusal {
	if t.AmountArg == "" || t.AmountUnit == "" || t.AmountLookup != nil {
		return nil
	}
	for path, pin := range t.Fixed {
		if t.currencyBesideAmount(path) && !isCurrency(pin, t.AmountUnit) {
			return &toolRefusal{Code: refAmountUnit, Tool: refTool(t), Field: "amount_unit", Want: "the currency the call is fixed to",
				Msg: t.Tool + " fixes " + path + " to " + string(pin) + " and counts its amount in " + t.AmountUnit + ": make them the same currency"}
		}
	}
	return nil
}

// currencyRefusal is what t must change for KIFF to know the currency its amount is in. One that gives its amount's scale and
// left out the unit is told that by unitInvalid: here it's judged by the currency it fixes beside the amount, so what else
// it needs is said in the same answer.
func currencyRefusal(t ToolRequest, op CatalogTool) *toolRefusal {
	if t.AmountUnit == "" && t.AmountScale != nil {
		t.AmountUnit = t.fixedCurrency()
	}
	if t.AmountArg == "" || t.AmountUnit == "" && t.AmountScale == nil || t.AmountLookup != nil {
		return nil
	}
	in, unit := " in "+t.AmountUnit, t.AmountUnit
	if unit == "" {
		in, unit = "", "its amount_unit"
	}
	own := t.ownCurrency(op) != ""
	switch {
	case own && t.UnitLookup != nil:
		return &toolRefusal{Code: refLookup, Tool: refTool(t), Field: "unit_lookup", Want: "no unit_lookup",
			Msg: t.Tool + " makes a new payment in the currency it fixes, so there is nothing to read yet: leave out unit_lookup, and the read too if nothing else needs it"}
	case !own && t.UnitLookup == nil && (t.ResourceArg != "" || t.needsMoneysCurrency(op)):
		// What the call is made on decides, by the operation itself, and not whether whoever asked named it.
		on, of, name := "a "+t.ResourceArg, "the "+t.ResourceArg, ""
		if t.ResourceArg == "" {
			on, of, name = "money that's there", "it", "name the argument that says which payment in resource_argument, "
		}
		return &toolRefusal{Code: refLookup, Tool: refTool(t), Field: "unit_lookup", Want: "the read that says the currency of " + of,
			Msg: t.Tool + " moves money on " + on + in + " but names no unit_lookup: " + name + "add the read that takes " + of +
				" (one read of it, in this request) and name it in unit_lookup with the path of its currency, so KIFF refuses a payment in another currency. " +
				"A new payment has nothing to read yet: on an API with a key, use the operation that requires its currency, fix that to " + unit +
				" in fixed_arguments, send no other amount or currency, and leave out unit_lookup"}
	case !own && t.UnitLookup == nil && t.setsCurrency():
		return &toolRefusal{Code: refAmountUnit, Tool: refTool(t), Field: "fixed_arguments", Want: "the currency, fixed to " + unit,
			Msg: t.Tool + " counts its amount" + in + " and lets the taf say which currency it is in: fix currency in fixed_arguments, to " + unit +
				", and never leave it to the taf"}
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
