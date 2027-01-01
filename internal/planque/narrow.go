package planque

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/profile"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/jcs"
	"github.com/kiff/planque/internal/kiff"
)

const maxPathParts = 4

var argTypes = []string{"string", "integer", "number", "boolean", "array", "object"}

// argTypeWant is what an argument_type refusal asks for: both ways to give a
// vendor's object (a sheet row's values, column → text), so a retry works
// whichever one the taf picks.
const argTypeWant = `string, integer, number, boolean, array or object. An object names each field it may set: {"path": "values", "type": "object", "schema": {"type": "object", "properties": {"Status": {"type": "string"}}}}. Or name each field as its own argument at its path: {"status": {"path": "values.Status", "type": "string"}}`

func pathParts(p string) ([]string, bool) {
	parts := strings.Split(p, ".")
	if len(parts) == 0 || len(parts) > maxPathParts {
		return nil, false
	}
	for _, s := range parts {
		if s == "" || len(s) > 64 || strings.ContainsAny(s, " \t\r\n") {
			return nil, false
		}
	}
	return parts, true
}

// checkPin says what is wrong with one of a tool's fixed arguments, or nil.
// The words are for Coach, which fixes the request: they name the tool and
// the pin, say which part is wrong, and show the form planque wants.
func checkPin(t ToolRequest, p string, v json.RawMessage) *toolRefusal {
	tool := refTool(t)
	if _, ok := pathParts(p); !ok {
		return &toolRefusal{Code: refPinShape, Tool: tool, Field: p, Want: "dotted path → JSON value",
			Msg: fmt.Sprintf("%s: fixed argument %q isn't a dotted path: name the vendor's argument (up to %d names joined by dots, no spaces), and give its value as JSON, like {\"author\": \"urn:li:person:…\"} or {\"content.visibility\": \"PUBLIC\"}", tool, p, maxPathParts)}
	}
	if !json.Valid(v) {
		return &toolRefusal{Code: refPinShape, Tool: tool, Field: p, Want: "dotted path → JSON value",
			Msg: fmt.Sprintf("%s: fixed argument %q's value isn't JSON: write the value itself as JSON, a string in quotes, like {%q: \"urn:li:person:…\"}", tool, p, p)}
	}
	// An id past 2^53 - 1 (a bookkeeping administration's) isn't one number to
	// the request's hash, so its only exact form is text: refused here, with
	// the way to write it, not later as a failure Coach reads as planque's.
	if _, err := jcs.Canonical(v); err != nil {
		return &toolRefusal{Code: refPinShape, Tool: tool, Field: p, Want: "a number within 2^53 - 1, or text",
			Msg: fmt.Sprintf("%s: fixed argument %q holds a whole number beyond 2^53 - 1, which can't be told from its neighbours: write it as text, in quotes, like {%q: \"123456789012345678\"}", tool, p, p)}
	}
	return nil
}

// vendorShaped gives each array or object argument that names no schema the vendor's own at its path, as the app listed
// the tool: the request names the field, and planque, which served the vendor's schema, keeps it, so nobody writes it back
// in another form. An argument with a schema of its own, or a path the vendor's schema doesn't hold, is left as it came.
func vendorShaped(tools []ToolRequest, listed []CatalogTool) {
	for _, t := range tools {
		i := slices.IndexFunc(listed, func(c CatalogTool) bool { return c.Name == t.Tool || c.Slug != "" && c.Slug == t.Tool })
		if i < 0 {
			continue
		}
		for name, a := range t.Arguments {
			if a.Type != "array" && a.Type != "object" || len(a.Schema) > 0 {
				continue
			}
			if s := schemaAt(listed[i].InputSchema, cmp.Or(a.Path, name)); len(s) > 0 && readable(s, 0) {
				a.Schema, a.vendors = s, true
				t.Arguments[name] = a
			}
		}
	}
}

// readable says fits can check every value schema takes: each part a plain type, null, an object naming its fields, an array
// with its items, alternatives (anyOf, oneOf, a list of types) of those, or nothing said, which takes plain values. A part
// written another way (a $ref, allOf, an object naming no field, an array with no items) isn't: such a schema isn't taken, and
// the ask is refused naming the field, as before, rather than every call after the person's yes.
func readable(raw json.RawMessage, depth int) bool {
	var m map[string]json.RawMessage
	if depth > maxShapeDepth+4 || json.Unmarshal(raw, &m) != nil {
		return false
	}
	for _, k := range []string{"$ref", "allOf", "not", "if", "then", "else", "$defs", "definitions", "patternProperties"} {
		if _, has := m[k]; has {
			return false
		}
	}
	for _, k := range []string{"anyOf", "oneOf"} {
		if alt, has := m[k]; has {
			var ways []json.RawMessage
			if json.Unmarshal(alt, &ways) != nil || len(ways) == 0 {
				return false
			}
			for _, w := range ways {
				if !readable(w, depth+1) {
					return false
				}
			}
		}
	}
	var types []string
	if t, has := m["type"]; has {
		var one string
		if json.Unmarshal(t, &one) == nil {
			types = []string{one}
		} else if json.Unmarshal(t, &types) != nil || len(types) == 0 {
			return false
		}
	} else {
		// Nothing said: plain values only, so nothing that shapes an object or a list may stand beside it.
		_, props := m["properties"]
		_, items := m["items"]
		return !props && !items
	}
	for _, typ := range types {
		switch typ {
		case "string", "integer", "number", "boolean", "null":
		case "object":
			var props map[string]json.RawMessage
			if json.Unmarshal(m["properties"], &props) != nil || len(props) == 0 {
				return false
			}
			for _, p := range props {
				if !readable(p, depth+1) {
					return false
				}
			}
		case "array":
			if len(m["items"]) == 0 || !readable(m["items"], depth+1) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// refTool is the tool a refusal names: the request's name for it, else its
// vendor tool.
func refTool(t ToolRequest) string { return cmp.Or(t.Name, t.Tool) }

// checkNarrowing says what is wrong with a tool's fixed and lifted
// arguments, or nil.
func checkNarrowing(t ToolRequest) *toolRefusal {
	var refused faults
	tool := refTool(t)
	arg := func(code, name, want, msg string) *toolRefusal {
		r := &toolRefusal{Code: code, Tool: tool, Field: name, Want: want, Msg: msg}
		if code == refArgumentType || code == refArgumentSchema {
			r.Shape = argShape(t.Arguments[name])
		}
		return r
	}
	refused.add(checkHeld(t))
	paths := map[string]bool{}
	// In a set order, so a request names the same pin each time.
	for _, p := range slices.Sorted(maps.Keys(t.Fixed)) {
		refused.add(checkPin(t, p, t.Fixed[p]))
		paths[p] = true
	}
	// Two fixed values where one is inside the other can't both be sent as fixed: the outer one's value would never be the
	// body's. Refused as they're asked, naming both.
	if len(refused.each()) == 0 {
		fixedPaths := slices.Sorted(maps.Keys(t.Fixed))
		for i, outer := range fixedPaths {
			if j := slices.IndexFunc(fixedPaths[i+1:], func(p string) bool { return strings.HasPrefix(p, outer+".") }); j >= 0 {
				inner := fixedPaths[i+1+j]
				refused.add(&toolRefusal{Code: refPinShape, Tool: tool, Field: inner, Want: "fixed values that don't overlap",
					Msg: fmt.Sprintf("%s: fixed arguments %q and %q overlap: fix the whole object at %q with %q's value inside it, or fix only the values inside it", tool, outer, inner, outer, inner)})
				break
			}
		}
	}
	// Each value fixed is signed by KIFF, which shows it with a call held: held to KIFF's own bounds (how many, how long
	// together, each number exact), a tool KIFF couldn't register is refused here, with why, and never granted with a figure
	// nobody is shown.
	if len(refused.each()) == 0 {
		pins := fixedPins(t.Fixed)
		why := contract.VendorPinsRefusal(pins)
		// All of them together, planque's own two among them, whatever KIFF counts today.
		if size := 0; why == "" {
			for _, p := range pins {
				b, _ := json.Marshal(p)
				if size += len(b); size > contract.MaxPinsBytes {
					why = fmt.Sprintf("with %s they take more than %d bytes together", p.Path, contract.MaxPinsBytes)
					break
				}
			}
		}
		if why != "" {
			refused.add(&toolRefusal{Code: refPinShape, Tool: tool, Want: fmt.Sprintf("at most %d fixed values, about %d bytes together", contract.MaxVendorPins-2, contract.MaxPinsBytes-256),
				Msg: tool + ": its fixed arguments can't all be signed for the person to see: " + strings.TrimPrefix(why, "vendor_pins: ") + ". Fix fewer, or let the taf give the rest as arguments"})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(t.Arguments)) {
		a := t.Arguments[name]
		switch {
		case !toolName.MatchString(name) || name == IdempotencyArg:
			refused.add(arg(refArgumentName, name, "letters, digits and underscores, starting with a letter", argumentNameMsg(name)))
		case !slices.Contains(argTypes, a.Type):
			refused.add(arg(refArgumentType, name, argTypeWant, "argument "+name+" must be a "+argTypeWant))
		case a.vendors && (a.Type == "array" || a.Type == "object"):
			// The vendor's own, as planque served it: nothing to hold to a hand-written shape.
		case a.Type == "array" && checkShape(a.Schema, true) != "":
			refused.add(arg(refArgumentSchema, name, "an array of plain values, of rows of plain values, or of objects naming their fields", "argument "+name+"'s schema: "+checkShape(a.Schema, true)))
		case a.Type == "object" && checkObject(a.Schema) != "":
			refused.add(arg(refArgumentSchema, name, objectWant, "argument "+name+"'s schema: "+checkObject(a.Schema)))
		case a.Type != "array" && a.Type != "object" && len(a.Schema) > 0:
			refused.add(arg(refArgumentSchema, name, "no schema", "argument "+name+" is a "+a.Type+": only an array or object argument has a schema"))
		case a.OneOf != nil && (a.Type != "string" || !toolName.MatchString(a.OneOf.Tool) || !pathExpr(a.OneOf.Path)):
			refused.add(arg(refArgumentOneOf, name, "a string argument's {tool, path}", "argument "+name+"'s one_of is a string argument's read (a tool of the same request) and the dotted path of its values"))
		}
		if _, ok := pathParts(a.Path); !ok {
			refused.add(arg(refArgumentPath, name, "dotted path", "argument "+name+" needs a dotted path in the vendor's arguments"))
			continue
		}
		for _, p := range slices.Sorted(maps.Keys(paths)) {
			if p == a.Path || strings.HasPrefix(p, a.Path+".") || strings.HasPrefix(a.Path, p+".") {
				refused.add(arg(refArgumentOverlap, name, "", "argument "+name+" overlaps another argument at "+p))
				break
			}
		}
		paths[a.Path] = true
	}
	if t.AmountLookup != nil {
		// KIFF reads the amount from the resource: the agent never sets it.
		if _, set := t.Arguments[t.AmountArg]; set {
			refused.add(arg(refAmountArgument, "amount_argument", "not one of the tool's arguments", "amount_argument "+t.AmountArg+" is read by amount_lookup, so it can't also be one of the tool's arguments"))
		}
	} else if t.AmountArg != "" && t.narrowed() {
		want := "integer"
		if t.AmountFormat == "decimal_string" {
			want = "string"
		}
		if r := pathNotName(tool, "amount_argument", t.AmountArg, want); r != nil {
			refused.add(r)
		} else if t.Arguments[t.AmountArg].Type != want {
			refused.add(arg(refAmountArgument, "amount_argument", "one of the tool's "+want+" arguments", "amount_argument "+t.AmountArg+" must be one of the tool's "+want+" arguments"))
		}
	}
	if r := t.ResourceArg; r != "" {
		if refusal := pathNotName(tool, "resource_argument", r, "string"); refusal != nil {
			refused.add(refusal)
			return refused.refusal()
		}
		switch {
		case !toolName.MatchString(r) || r == t.AmountArg || r == IdempotencyArg:
			refused.add(arg(refResourceArgument, "resource_argument", "", "resource_argument "+r+" is not a valid name"))
		case t.narrowed() && t.Arguments[r].Type != "string":
			refused.add(arg(refResourceArgument, "resource_argument", "one of the tool's string arguments", "resource_argument "+r+" must be one of the tool's string arguments"))
		}
	}
	return refused.refusal()
}

// pathNotName is the refusal of a field that names one of the tool's arguments (resource_argument,
// amount_argument) given a dotted path in the vendor's arguments instead (Setup Eval run 11:
// resource_argument "parameters.id"): it says how to name it, an argument of the tool's own at
// that path, so one retry fixes it. Nil for anything that isn't a dotted path.
func pathNotName(tool, field, value, typ string) *toolRefusal {
	name, ok := pathName(value)
	if !ok {
		return nil
	}
	return &toolRefusal{Code: refFieldOf(field), Tool: tool, Field: field, Want: "the name of one of the tool's own " + typ + " arguments, never a path",
		Msg: field + " " + value + " is a path, not a name: add an argument at that path, under a name of its own, in arguments " +
			`({"` + name + `": {"path": "` + value + `", "type": "` + typ + `"}}), and give that name here (` + field + `: "` + name + `")`}
}

// pathName is the name to give an argument at value, when value is a dotted path where a name
// goes: the path's last part, when it is a name planque takes, else a plain one. False for
// anything that isn't a dotted path.
func pathName(value string) (string, bool) {
	parts, ok := pathParts(value)
	if !ok || len(parts) < 2 {
		return "", false
	}
	name := parts[len(parts)-1]
	if !toolName.MatchString(name) || name == IdempotencyArg {
		name = "value"
	}
	return name, true
}

// refFieldOf is the refusal code for a field that names an argument.
func refFieldOf(field string) string {
	if field == "amount_argument" {
		return refAmountArgument
	}
	return refResourceArgument
}

// unitInvalid is the refusal of a request's tool whose amount_unit and
// amount_scale KIFF won't take, in KIFF's own words (contract.CheckUnit): a
// scale with no unit, a unit or scale with no amount_argument, a unit that
// isn't letters, or a scale outside 0 to 6. Checked at the request, before
// the owner is asked (Setup Eval run 17: KIFF refused a scale with no unit
// only at the owner's approval). Nothing is filled in: the unit is the
// request's to name.
func unitInvalid(tools []ToolRequest) *toolRefusal {
	var refused faults
	for _, t := range tools {
		if _, why := contract.CheckUnit(t.AmountArg, t.AmountUnit, t.AmountScale); why != "" {
			refused.add(&toolRefusal{Code: refAmountUnit, Tool: refTool(t), Field: "amount_unit", Want: "amount_unit and amount_scale as KIFF takes them",
				Msg: t.Tool + ": " + why})
		}
	}
	return refused.refusal()
}

// checkLookups says what is wrong with the tools' unit and amount lookups,
// or nil: each names a read of the same request, by its name or its vendor
// tool, and the read's string argument that takes the resource.
func checkLookups(tools []ToolRequest) *toolRefusal {
	var refused faults
	for k, t := range tools {
		if l := t.UnitLookup; l != nil {
			if t.AmountArg == "" || t.AmountUnit == "" || t.ResourceArg == "" {
				refused.add(&toolRefusal{Code: refLookup, Tool: refTool(t), Field: "unit_lookup", Want: "amount_argument, amount_unit and resource_argument",
					Msg: t.Tool + "'s unit_lookup needs its amount_argument, amount_unit and resource_argument"})
			} else {
				refused.add(unitNotCurrency(t))
			}
			refused.add(checkLookup(tools, k, *l, "unit_lookup", "currency"))
		}
		if l := t.AmountLookup; l != nil {
			if t.AmountArg == "" || t.ResourceArg == "" {
				refused.add(&toolRefusal{Code: refLookup, Tool: refTool(t), Field: "amount_lookup", Want: "amount_argument and resource_argument",
					Msg: t.Tool + "'s amount_lookup needs its amount_argument (the name its Card counts) and resource_argument"})
			}
			refused.add(checkLookup(tools, k, *l, "amount_lookup", "amount"))
		}
		if l := t.RecipientLookup; l != nil {
			refused.add(checkRecipientLookup(tools, k, *l))
		}
	}
	return refused.refusal()
}

// checkRecipientLookup checks tools[k]'s recipient lookup: a send of the
// request, its recipient one of its own string arguments, and a read-only tool
// of the same request whose string argument takes the address, with dotted
// paths in its answer. KIFF checks the rest against the send's schema.
func checkRecipientLookup(tools []ToolRequest, k int, l kiff.RecipientLookup) *toolRefusal {
	t := tools[k]
	ref := func(sub, want, msg string) *toolRefusal {
		return &toolRefusal{Code: refLookup, Tool: refTool(t), Field: "recipient_lookup" + sub, Want: want, Msg: msg}
	}
	if t.ReadOnly {
		return ref("", "a send", t.Tool+"'s recipient_lookup is for a send: a read reaches no one")
	}
	if !toolName.MatchString(l.RecipientArg) || (len(t.Arguments) > 0 && t.Arguments[l.RecipientArg].Type != "string") {
		return ref(".recipient_argument", "one of "+t.Tool+"'s string arguments", t.Tool+"'s recipient_lookup.recipient_argument must be one of its own string arguments")
	}
	for _, o := range l.Others {
		if !toolName.MatchString(o) || o == l.RecipientArg {
			return ref(".others", "the names of "+t.Tool+"'s other arguments that reach someone", t.Tool+"'s recipient_lookup.others must name its other arguments that reach someone, never the recipient_argument")
		}
	}
	if r := checkLookup(tools, k, kiff.UnitLookup{Tool: l.Tool, Argument: l.Argument, Path: l.Items}, "recipient_lookup", "data"); r != nil {
		return r
	}
	for name, p := range map[string]string{"from": l.From, "received": l.Received, "authenticated": l.Authenticated} {
		if _, ok := pathParts(p); !ok {
			return ref("."+name, "a dotted path in each listed message", t.Tool+"'s recipient_lookup."+name+" must be a dotted path in each message the read lists")
		}
	}
	return nil
}

// checkLookup checks one lookup of tools[k]: a read-only tool of the same
// request, its string argument, and a dotted path in its answer.
func checkLookup(tools []ToolRequest, k int, l kiff.UnitLookup, field, example string) *toolRefusal {
	t := tools[k]
	ref := func(sub, want, msg string) *toolRefusal {
		return &toolRefusal{Code: refLookup, Tool: refTool(t), Field: field + sub, Want: want, Msg: msg}
	}
	i := lookupIndex(tools, l.Tool)
	if i < 0 || i == k || !tools[i].ReadOnly {
		return ref(".tool", "a read-only tool of the same request", t.Tool+"'s "+field+" must name a read-only tool of the same request")
	}
	read := tools[i]
	// A dotted path where the read's argument's name goes: said as for resource_argument, with
	// the read's own arguments to name it in, so one retry fixes it.
	if name, ok := pathName(l.Argument); ok {
		return ref(".argument", "the name of one of "+read.Tool+"'s own string arguments, never a path",
			t.Tool+"'s "+field+".argument "+l.Argument+" is a path, not a name: add an argument at that path to "+read.Tool+
				", under a name of its own, in its arguments ({\""+name+"\": {\"path\": \""+l.Argument+"\", \"type\": \"string\"}}), and give that name here ("+
				field+".argument: \""+name+"\")")
	}
	if !toolName.MatchString(l.Argument) || (len(read.Arguments) > 0 && read.Arguments[l.Argument].Type != "string") {
		return ref(".argument", "one of "+read.Tool+"'s string arguments", t.Tool+"'s "+field+".argument must be one of "+read.Tool+"'s string arguments")
	}
	if _, ok := pathParts(l.Path); !ok {
		return ref(".path", "dotted path, such as "+example, t.Tool+"'s "+field+".path must be a dotted path in the read's answer, such as "+example)
	}
	return nil
}

// lookupIndex is the tool a unit lookup names: by its name, else its
// vendor tool. -1 when none, or the vendor tool is asked for twice.
func lookupIndex(tools []ToolRequest, name string) int {
	at := -1
	for i, t := range tools {
		if t.Name == name && name != "" {
			return i
		}
		if t.Tool == name {
			if at >= 0 {
				return -1
			}
			at = i
		}
	}
	return at
}

// resolveLookups points each unit and amount lookup at its read's name in
// KIFF, once every tool has one.
func resolveLookups(tools []ToolRequest) {
	for i := range tools {
		for _, l := range []**kiff.UnitLookup{&tools[i].UnitLookup, &tools[i].AmountLookup} {
			if *l == nil {
				continue
			}
			if j := lookupIndex(tools, (*l).Tool); j >= 0 {
				*l = &kiff.UnitLookup{Tool: tools[j].Name, Argument: (*l).Argument, Path: (*l).Path}
			}
		}
		if l := tools[i].RecipientLookup; l != nil {
			if j := lookupIndex(tools, l.Tool); j >= 0 {
				c := *l
				c.Tool = tools[j].Name
				tools[i].RecipientLookup = &c
			}
		}
	}
}

// narrowed reports whether the agent sees planque's own argument list: the
// arguments it names, or none when every argument the tool takes is pinned
// (a read of fulfilled orders, its status fixed), so the taf sets nothing.
func (t ToolRequest) narrowed() bool { return len(t.Arguments) > 0 || len(t.Fixed) > 0 }

// settable is the name a call of t gives the vendor's field at path (as
// textFields writes one, "[]" after a list), and whether a call can set it: any
// field of a tool that isn't narrowed, by the vendor's own name; else only one
// that is an argument's, or inside an object or a list argument whose schema
// names it. A fixed one never is.
func (t ToolRequest) settable(path string) (string, bool) {
	if !t.narrowed() {
		return path, true
	}
	for name, a := range t.Arguments {
		rest, in := strings.CutPrefix(path, a.Path)
		if in && (rest == "" || rest[0] == '.' || rest[0] == '[') && shapeNames(a.Schema, rest) {
			return name + rest, true
		}
	}
	return "", false
}

// fixes says whether t's request fixes the vendor's field at path (as
// textFields writes one), itself or the whole object or list it's in.
func (t ToolRequest) fixes(path string) bool {
	for at := range t.Fixed {
		if rest, in := strings.CutPrefix(path, at); in && (rest == "" || rest[0] == '.' || rest[0] == '[') {
			return true
		}
	}
	return false
}

// shapeNames says whether a call can set the field at rest ("[].text",
// ".note") of an argument with this schema: false only when the schema lists
// its fields and leaves that one out.
func shapeNames(schema json.RawMessage, rest string) bool {
	for _, part := range strings.FieldsFunc(strings.ReplaceAll(rest, "[]", ".[]"), func(r rune) bool { return r == '.' }) {
		var s shape
		if len(schema) == 0 || json.Unmarshal(schema, &s) != nil {
			return true
		}
		if part == "[]" {
			schema = s.Items
			continue
		}
		next, named := s.Properties[part]
		if !named {
			return len(s.Properties) == 0
		}
		schema = next
	}
	return true
}

// kiffFixed is what KIFF holds as t's fixed arguments: the operation a broad
// tool is narrowed to (stripe_api_read's GetInvoices), by its top-level name,
// as t pins it. KIFF classes the call by it (a read pinned to a read is a
// read), signs it into the permit, sends it on every call and refuses an
// agent that sets it; the relay takes it back only at this same value
// (takeKIFFFixed), and planque sets its own pin into the vendor's body as
// before. With it goes the currency a new payment is fixed to (OwnCurrency),
// so KIFF knows what the amount is in: never a refund's, which is paid in its
// charge's currency whatever the grant fixes, and the field an operation's
// row holds (actHolds; OwnHold on a person's own key). A dotted pin, or any other, stays planque's alone. nil when there is none.
func (t GrantedTool) kiffFixed() map[string]json.RawMessage {
	f, _ := t.kiffFixedFrom()
	return f
}

// kiffFixedFrom is kiffFixed, and for each value the path in t.Fixed it's held from: its own name, or for the field that
// decides what the vendor does by itself after it (actHolds), another. One place says both, so what KIFF holds and what
// isn't told it again as a pin (kiffHeldPaths) can't come apart.
func (t GrantedTool) kiffFixedFrom() (f map[string]json.RawMessage, from map[string]string) {
	put := func(name, path string, pin json.RawMessage) {
		if f == nil {
			f, from = map[string]json.RawMessage{}, map[string]string{}
		}
		f[name], from[name] = pin, path
	}
	hold := func(name string) { put(name, name, t.Fixed[name]) }
	if d, _, _, ok := narrowedTo(t.ToolRequest); ok && !strings.Contains(d.OpArg, ".") {
		hold(d.OpArg)
		// And the field that decides what the vendor does by itself after it (actHolds), as the grant holds it.
		if h, ok := actHoldOf(t.ToolRequest); ok && sameJSON(t.Fixed[h.path], h.value) {
			text, _ := json.Marshal(h.text)
			put(h.name, h.path, text)
		}
	}
	if t.OwnCurrency != "" {
		hold(t.OwnCurrency)
	}
	for _, name := range t.Settings {
		if _, fixed := t.Fixed[name]; fixed {
			hold(name)
		}
	}
	if t.OwnHold != "" {
		text, _ := json.Marshal(string(t.Fixed[t.OwnHold]))
		put(t.OwnHold, t.OwnHold, text)
	}
	return f, from
}

// plainSettings are the arguments t fixes at the top level of a managed app's tool, each at one text value or a yes or no
// (GrantedTool.Settings, such as a calendar event's create_meeting_room: false): what KIFF can hold as the tool's fixed
// arguments, typed as they are (relay's listing). A dotted pin, a number, a list or an object stays planque's alone, and KIFF
// then holds the tool for the worst it can do, as before.
func plainSettings(t ToolRequest) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(t.Fixed)) {
		if !strings.Contains(name, ".") && settingType(t.Fixed[name]) != "" {
			out = append(out, name)
		}
	}
	return out
}

// settingType is the JSON Schema type a fixed setting is told to KIFF as: "string" for a text, "boolean" for a yes or no, ""
// for anything KIFF can't hold.
func settingType(pin json.RawMessage) string {
	var v any
	if json.Unmarshal(pin, &v) != nil {
		return ""
	}
	switch v.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	}
	return ""
}

// kiffFixedJSONWithoutYesOrNo is kiffFixedJSON with no setting that's fixed at a yes or no: what KIFF was told of t before a
// yes or no was told (stamp 6), which KIFF keeps where its reviewed row takes no further setting. ok is false where t fixes
// none, since nothing differs then.
func (t GrantedTool) kiffFixedJSONWithoutYesOrNo() (json.RawMessage, bool) {
	f := t.kiffFixed()
	cut := false
	for _, name := range t.Settings {
		if v, ok := f[name]; ok && settingType(v) == "boolean" {
			delete(f, name)
			cut = true
		}
	}
	if !cut || len(f) == 0 {
		return nil, cut
	}
	b, _ := json.Marshal(f)
	return b, true
}

// kiffHeldPaths are the paths in t.Fixed whose value KIFF holds already as the tool's fixed arguments, by the same name or
// another (kiffFixedFrom): a fixed value there isn't told again as a pin, so a held call never says it twice.
func (t GrantedTool) kiffHeldPaths() map[string]bool {
	held := map[string]bool{}
	_, from := t.kiffFixedFrom()
	for _, path := range from {
		if _, fixed := t.Fixed[path]; fixed {
			held[path] = true
		}
	}
	return held
}

// kiffFixedJSON is kiffFixed as KIFF is sent it, nil when there's none.
func (t GrantedTool) kiffFixedJSON() json.RawMessage {
	f := t.kiffFixed()
	if f == nil {
		return nil
	}
	b, _ := json.Marshal(f)
	return b
}

// sendsAsNamed says that what a call of t names is what its vendor gets, name
// for name, and all of it: KIFF then reads a call by its own arguments (an event
// with no guest). A managed app's tool, whose request renames no argument, puts
// none inside another and fixes none but the operation KIFF is told of
// (kiffFixed), whose vendor names no argument the agent's model couldn't take
// (argNames), and whose body planque sets nothing in (toolPins). Anything else
// is false: KIFF then holds each call for the worst the tool can do.
func sendsAsNamed(g *Grant, t GrantedTool) bool {
	if g.Request.Connector == nil || len(toolPins(g, t)) > 0 {
		return false
	}
	told := t.kiffFixed()
	for path := range t.Fixed {
		if _, ok := told[path]; !ok {
			return false
		}
	}
	for name, a := range t.Arguments {
		if a.Path != name {
			return false
		}
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	if json.Unmarshal(t.InputSchema, &schema) != nil {
		return false
	}
	for vendor, agent := range argNames(schema.Properties) {
		if vendor != agent {
			return false
		}
	}
	return true
}

// takeKIFFFixed takes the fixed arguments KIFF sends with a call out of args,
// each only at the value t pins: one KIFF holds at another value (a pin that
// changed after the tool was registered) is refused, so the operation KIFF
// classed and the one the vendor runs are always the same.
func (t GrantedTool) takeKIFFFixed(args map[string]any) error {
	for name, pin := range t.kiffFixed() {
		v, sent := args[name]
		if !sent {
			continue
		}
		got, err := json.Marshal(v)
		if err != nil || !sameJSON(got, pin) {
			return argumentErrorf(name, "argument %s is fixed by the grant to %s, not %s", name, pin, got)
		}
		delete(args, name)
	}
	return nil
}

// schema is the input schema of a narrowed tool: its arguments, nothing
// else.
func (t ToolRequest) schema() json.RawMessage { return t.schemaOver(nil) }

// schemaOver is schema with each scalar argument's allowed values, as the
// vendor's input schema lists them at its path (its enum): the agent sees
// "open, pending or solved", not a bare string it has to guess, and a call
// with another value is refused before the vendor gets it (outsideEnum).
func (t ToolRequest) schemaOver(vendor json.RawMessage) json.RawMessage {
	props := map[string]any{}
	required := []string{}
	for _, name := range slices.Sorted(maps.Keys(t.Arguments)) {
		a := t.Arguments[name]
		p := map[string]any{"type": a.Type}
		if a.Type == "array" || a.Type == "object" {
			p = map[string]any{}
			_ = json.Unmarshal(a.Schema, &p)
			if a.Type == "object" {
				p["additionalProperties"] = false // as planque checks it: only the fields it names
			}
		} else if e := vendorEnum(vendor, a.Path, a.Type); e != nil {
			p["enum"] = e
		}
		if a.Description != "" {
			p["description"] = a.Description
		}
		props[name] = p
		if a.Required {
			required = append(required, name)
		}
	}
	b, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false})
	return b
}

// vendorArgs builds what the vendor receives from the agent's arguments
// (planque's operation argument already removed). It refuses an argument
// the grant does not name, of the wrong type, or a missing required one.
func (t ToolRequest) vendorArgs(args map[string]any) (json.RawMessage, error) {
	out := map[string]any{}
	if !t.narrowed() {
		maps.Copy(out, args)
	} else {
		for name, v := range args {
			a, ok := t.Arguments[name]
			if !ok {
				return nil, argumentErrorf(name, "argument %s is not part of this grant", name)
			}
			if a.Type == "array" || a.Type == "object" {
				if why := fits(v, a.Schema, name); why != "" {
					return nil, argumentErrorf(name, "argument %s", why)
				}
			} else if !hasType(v, a.Type) {
				return nil, argumentErrorf(name, "argument %s must be a %s", name, a.Type)
			}
			parts, _ := pathParts(a.Path)
			set(out, parts, v)
		}
		for name, a := range t.Arguments {
			// The amount its Card counts is always given: a refund with none is of the whole charge.
			if _, ok := args[name]; !ok && (a.Required || name == t.AmountArg) {
				return nil, argumentErrorf(name, "argument %s is required", name)
			}
			// A read sends the object an argument goes in even when the
			// agent set none of its arguments: called with {} (a schedule's
			// check), Stripe's read still gets its parameters object, which
			// its tool requires. Never a write's: an empty object there could
			// mean something the owner didn't approve.
			if parts, _ := pathParts(a.Path); t.ReadOnly && len(parts) > 1 {
				parents(out, parts[:len(parts)-1])
			}
		}
	}
	for p, raw := range t.Fixed {
		var v any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		_ = dec.Decode(&v)
		parts, _ := pathParts(p)
		set(out, parts, v)
	}
	return json.Marshal(out)
}

// parents makes sure the nested objects at path exist in m, empty when new.
// It only adds what's absent: a value already at a key, of any kind, is never
// replaced, so nothing the owner approved is dropped.
func parents(m map[string]any, path []string) {
	for _, k := range path {
		v, ok := m[k]
		if !ok {
			next := map[string]any{}
			m[k] = next
			m = next
			continue
		}
		next, isObject := v.(map[string]any)
		if !isObject {
			return
		}
		m = next
	}
}

func set(m map[string]any, parts []string, v any) {
	for _, k := range parts[:len(parts)-1] {
		next, ok := m[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[k] = next
		}
		m = next
	}
	m[parts[len(parts)-1]] = v
}

func hasType(v any, typ string) bool {
	switch typ {
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		_, err := n.Int64()
		return err == nil
	case "number":
		_, ok := v.(json.Number)
		return ok
	}
	return false
}

// narrowingText says how a tool is narrowed, by the vendor's own name for it:
// a narrowed tool's description in KIFF.
func narrowingText(t ToolRequest) string {
	fixed, sets := narrowing(t)
	if fixed != "" {
		fixed = " with " + fixed
	}
	return " (" + t.Tool + fixed + "; " + sets + ")"
}

// narrowing is what a narrowed tool is held to: its fixed values, "" for
// none, and what the taf sets. A fixed argument the vendor's catalog
// describes comes with the vendor's own words for it (kiff/tafs#89), so the
// owner reads what the value means whatever the vendor calls it, and the
// words aren't the asking agent's.
func narrowing(t ToolRequest, catalog ...CatalogTool) (fixed, sets string) {
	var schema json.RawMessage
	if i := slices.IndexFunc(catalog, func(c CatalogTool) bool { return c.Name == t.Tool }); i >= 0 {
		schema = catalog[i].InputSchema
	}
	var values []string
	for _, p := range slices.Sorted(maps.Keys(t.Fixed)) {
		f := p + " = " + string(t.Fixed[p])
		if d := argDescription(schema, p); d != "" {
			f += ` (the vendor says: "` + d + `")`
		}
		values = append(values, f)
	}
	fixed = strings.Join(values, ", ")
	if len(t.Arguments) == 0 {
		return fixed, "the taf sets nothing"
	}
	var names []string
	for _, name := range slices.Sorted(maps.Keys(t.Arguments)) {
		if fields := objectFields(t.Arguments[name]); len(fields) > 0 {
			name += " (" + strings.Join(fields, ", ") + ")"
		}
		names = append(names, name)
	}
	return fixed, "the taf sets only " + strings.Join(names, ", ")
}

// argDescription is the vendor's description of the argument at a dotted
// path in a tool's input schema, on one line and at most 200 characters; ""
// when the schema doesn't describe it.
func argDescription(schema json.RawMessage, path string) string {
	var leaf struct {
		Description string `json:"description"`
	}
	if json.Unmarshal(vendorLeaf(schema, path), &leaf) != nil {
		return ""
	}
	d := strings.Join(strings.Fields(leaf.Description), " ")
	d = strings.ReplaceAll(d, `"`, "'")
	if r := []rune(d); len(r) > 200 {
		d = strings.TrimSpace(string(r[:199])) + "…"
	}
	return d
}

// vendorLeaf is the schema at a dotted path in a tool's input schema, through
// its properties; nil when the schema doesn't have it.
func vendorLeaf(schema json.RawMessage, path string) json.RawMessage {
	for _, name := range strings.Split(path, ".") {
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if json.Unmarshal(schema, &s) != nil {
			return nil
		}
		next, ok := s.Properties[name]
		if !ok {
			return nil
		}
		schema = next
	}
	return schema
}

// maxEnum bounds the allowed values an argument carries from the vendor's
// schema, and the length of each: a longer list, or a value of another type
// than the argument's, isn't carried, and the argument stays as it was.
const (
	maxEnum      = 50
	maxEnumValue = 128
)

// vendorEnum is the vendor's allowed values for the argument at path, each of
// the argument's type, or nil.
func vendorEnum(schema json.RawMessage, path, typ string) []any {
	leaf := vendorLeaf(schema, path)
	if leaf == nil {
		return nil
	}
	var s struct {
		Enum []json.RawMessage `json:"enum"`
	}
	if json.Unmarshal(leaf, &s) != nil || len(s.Enum) == 0 || len(s.Enum) > maxEnum {
		return nil
	}
	out := make([]any, 0, len(s.Enum))
	for _, raw := range s.Enum {
		var v any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&v) != nil || !hasType(v, typ) {
			return nil
		}
		if str, ok := v.(string); ok && len([]rune(str)) > maxEnumValue {
			return nil
		}
		out = append(out, v)
	}
	return out
}

// maxFieldDescription bounds a field's description carried from the vendor's schema: what the field takes, not a page.
const maxFieldDescription = 500

// vendorDescription is the vendor's own description of the field at path in its input schema, one line of at most
// maxFieldDescription characters; "" when it gives none.
func vendorDescription(schema json.RawMessage, path string) string {
	leaf := vendorLeaf(schema, path)
	if leaf == nil {
		return ""
	}
	var s struct {
		Description string `json:"description"`
	}
	if json.Unmarshal(leaf, &s) != nil {
		return ""
	}
	d := strings.Join(strings.Fields(s.Description), " ")
	if r := []rune(d); len(r) > maxFieldDescription {
		d = string(r[:maxFieldDescription-1]) + "…"
	}
	return d
}

// outsideEnum says which argument of a call has a value its tool's schema
// doesn't allow, naming the values it does, or nil. The schema is the one
// the agent was given (GrantedTool.InputSchema), whose enums schemaOver
// carried from the vendor's.
func outsideEnum(schema json.RawMessage, args map[string]any) error {
	var s struct {
		Properties map[string]struct {
			Enum []json.RawMessage `json:"enum"`
		} `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(args)) {
		allowed := s.Properties[name].Enum
		if len(allowed) == 0 {
			continue
		}
		// Compared as canonical JSON, so the same number written two ways
		// (1 and 1.0, 10 and 1e1) is the same value, and so is a string
		// escaped two ways.
		raw, err := json.Marshal(args[name])
		if err != nil {
			return argumentErrorf(name, "argument %s can't be read", name)
		}
		got, err := jcs.Canonical(raw)
		if err != nil {
			return argumentErrorf(name, "argument %s can't be read", name)
		}
		if slices.ContainsFunc(allowed, func(a json.RawMessage) bool {
			c, err := jcs.Canonical(a)
			return err == nil && bytes.Equal(c, got)
		}) {
			continue
		}
		words := make([]string, len(allowed))
		for i, a := range allowed {
			var v any
			dec := json.NewDecoder(bytes.NewReader(a))
			dec.UseNumber()
			if dec.Decode(&v) == nil {
				words[i] = fmt.Sprint(v)
			} else {
				words[i] = string(a)
			}
		}
		return argumentErrorf(name, "argument %s must be one of %s", name, strings.Join(words, ", "))
	}
	return nil
}

// shape is the part of JSON Schema an array argument's reviewed schema may
// use: a type, an object's named fields and which are required, an array's
// items, a string's allowed values and length.
type shape struct {
	Type        string                     `json:"type"`
	Properties  map[string]json.RawMessage `json:"properties,omitempty"`
	Required    []string                   `json:"required,omitempty"`
	Items       json.RawMessage            `json:"items,omitempty"`
	Enum        []string                   `json:"enum,omitempty"`
	MaxLength   *int                       `json:"maxLength,omitempty"`
	MaxItems    *int                       `json:"maxItems,omitempty"`
	Description string                     `json:"description,omitempty"`
	// AdditionalProperties is always false, written or not: a field the
	// schema doesn't name is refused.
	AdditionalProperties *bool `json:"additionalProperties,omitempty"`
}

const maxShapeDepth = 4

// itemTypes are what an array argument's items may be: objects naming their
// fields, or plain values (a draft's cc addresses), which have no fields to
// hide and are checked as a plain argument is.
var itemTypes = []string{"object", "string", "integer", "number", "boolean"}

// plainTypes are a row's items: an array argument may also be rows of plain values (a sheet's values), one level deep.
var plainTypes = []string{"string", "integer", "number", "boolean"}

// annotations are JSON Schema keywords that describe a value without
// restricting what planque lets through: a provider's generated schema
// carries them (an email draft's cc has a title, a default and examples), and
// an agent copies them into an argument's schema. format is one: planque has
// never checked it (fits doesn't), and the vendor still checks its own.
var annotations = []string{"title", "default", "examples", "example", "$comment", "deprecated", "readOnly", "writeOnly", "nullable", "format"}

// normaliseArguments puts each array argument's schema in the form planque
// checks and keeps (normaliseSchema), in place: what is stored, declared in
// KIFF, shown to the owner and signed is the normalised schema.
func normaliseArguments(t ToolRequest) {
	for name, a := range t.Arguments {
		if (a.Type == "array" || a.Type == "object") && len(a.Schema) > 0 {
			a.Schema = normaliseSchema(a.Schema)
			if a.Type == "object" {
				a.Schema = closedObject(a.Schema)
			}
			t.Arguments[name] = a
		}
	}
}

// closedObject is an object argument's schema closed: additionalProperties
// false, whatever it was (true, a schema such as a sheet's "a text per
// column", or none), once properties names at least one field. Closing only
// narrows it: the taf sets only the fields named, as planque checks anyway,
// and what is stored and signed says so. A taf that copied the vendor's open
// object (the Eval's intros) connects on its first try. An object naming no
// field is left as it came, for checkObject to refuse.
func closedObject(raw json.RawMessage) json.RawMessage {
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&m) != nil || m == nil || m["type"] != "object" {
		return raw
	}
	if props, ok := m["properties"].(map[string]any); !ok || len(props) == 0 || m["additionalProperties"] == false {
		return raw
	}
	m["additionalProperties"] = false
	b, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return b
}

// normaliseSchema drops a schema's annotations, at every level, and reads an
// optional value written as anyOf (or oneOf) of it and {"type": "null"} as
// the value alone: the argument is optional already when not required, and
// planque refuses a null. Nothing that restricts a value is dropped; any other
// anyOf, oneOf or keyword stays, for checkShape to refuse. The schema is
// rewritten only when something was dropped, else returned as it came.
func normaliseSchema(raw json.RawMessage) json.RawMessage {
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&m) != nil || m == nil || !normaliseNode(m, 0) {
		return raw
	}
	b, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return b
}

func normaliseNode(m map[string]any, depth int) bool {
	if depth > 2*maxShapeDepth {
		return false // refused as too deep anyway
	}
	changed := false
	for _, k := range []string{"anyOf", "oneOf"} {
		if x := optionalOf(m[k]); x != nil && !overlaps(m, x, k) {
			delete(m, k)
			for kx, v := range x {
				if _, ok := m[kx]; !ok || kx != "description" {
					m[kx] = v // the outer description, when both have one
				}
			}
			changed = true
		}
	}
	for _, k := range annotations {
		if _, ok := m[k]; ok {
			delete(m, k)
			changed = true
		}
	}
	if props, ok := m["properties"].(map[string]any); ok {
		for _, p := range props {
			if pm, ok := p.(map[string]any); ok && normaliseNode(pm, depth+1) {
				changed = true
			}
		}
	}
	if items, ok := m["items"].(map[string]any); ok && normaliseNode(items, depth+1) {
		changed = true
	}
	return changed
}

// optionalOf is X when alts is exactly [X, {"type": "null"}] (in either
// order, annotations aside), else nil.
func optionalOf(alts any) map[string]any {
	list, ok := alts.([]any)
	if !ok || len(list) != 2 {
		return nil
	}
	for i, alt := range list {
		if isNull(alt) {
			x, _ := list[1-i].(map[string]any)
			if isNull(x) {
				return nil
			}
			return x
		}
	}
	return nil
}

// isNull reports whether v is the schema {"type": "null"}, annotations aside.
func isNull(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || m["type"] != "null" {
		return false
	}
	for k := range m {
		if k != "type" && !slices.Contains(annotations, k) {
			return false
		}
	}
	return true
}

// overlaps reports whether x sets a keyword m sets too, its words
// (description, annotations) and the anyOf being read aside: then neither
// can be taken for the other, and the anyOf stays, to be refused.
func overlaps(m, x map[string]any, of string) bool {
	for k := range x {
		if _, ok := m[k]; ok && k != of && k != "description" && !slices.Contains(annotations, k) {
			return true
		}
	}
	return false
}

// checkShape says what is wrong with a reviewed schema, or "": only the
// keywords shape has, an array at the top (top) with object items, every
// object naming its fields, and at most maxShapeDepth levels.
func checkShape(raw json.RawMessage, top bool) string {
	return checkShapeAt(raw, top, 0)
}

func checkShapeAt(raw json.RawMessage, top bool, depth int) string {
	var s shape
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) == 0 || dec.Decode(&s) != nil {
		return "it must be a JSON Schema of type, properties, required, items, enum, maxLength, maxItems and description only"
	}
	if depth > maxShapeDepth {
		return "it nests too deep"
	}
	if s.AdditionalProperties != nil && *s.AdditionalProperties {
		return "an object takes only the fields it names"
	}
	if top && s.Type != "array" {
		return "an array argument's schema is an array"
	}
	switch s.Type {
	case "array":
		if top {
			var it shape
			if json.Unmarshal(s.Items, &it) != nil || !slices.Contains(itemTypes, it.Type) && it.Type != "array" {
				return "its items are objects, plain values (string, integer, number or boolean), or rows of plain values"
			}
			// A row of plain values (a sheet's values: [["Ana", 12]]): one level, its items plain, never objects or rows.
			if it.Type == "array" {
				var cell shape
				if json.Unmarshal(it.Items, &cell) != nil || !slices.Contains(plainTypes, cell.Type) {
					return "a row's items are plain values (string, integer, number or boolean), never objects or rows"
				}
			}
		}
		return checkShapeAt(s.Items, false, depth+1)
	case "object":
		if len(s.Properties) == 0 {
			return "an object names its fields"
		}
		for _, r := range s.Required {
			if _, ok := s.Properties[r]; !ok {
				return "required field " + r + " isn't one of its fields"
			}
		}
		for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
			if why := checkShapeAt(s.Properties[name], false, depth+1); why != "" {
				return name + ": " + why
			}
		}
	case "string", "integer", "number", "boolean":
	default:
		return "type " + s.Type + " isn't one an argument can have"
	}
	return ""
}

// maxObjectFields bounds an object argument's fields, which its approval
// lists one by one.
const maxObjectFields = 50

// objectNamesFields is what an object naming no field is told, with or
// without a schema: which fields to name, and how (the Eval's intros declared
// a sheet row's values as an object with no schema, then with no properties).
const objectNamesFields = `an object names each field the taf writes, by the name the job or the owner gives it (the column it marks), in properties: {"type": "object", "properties": {"Status": {"type": "string"}}}`

// objectWant is what an object argument's schema must be.
const objectWant = `an object naming each field it may set, each a string, integer, number, boolean or array: {"type": "object", "properties": {"Status": {"type": "string"}}}`

// checkObject says what is wrong with an object argument's schema, or "":
// an object naming its fields (a field it doesn't name is refused, written
// or not), each a plain value or an array as an array argument's schema is.
// Never an object in it: a nested object's fields are arguments of their own,
// at their paths.
func checkObject(raw json.RawMessage) string {
	// An open object naming no field (the vendor's "a text per column",
	// copied): closedObject closes one that names its fields, so say what to
	// name rather than the keywords.
	var open struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Additional json.RawMessage            `json:"additionalProperties"`
	}
	if len(raw) == 0 {
		return "it has no schema: " + objectNamesFields
	}
	if json.Unmarshal(raw, &open) == nil && len(open.Properties) == 0 && len(open.Additional) > 0 && string(open.Additional) != "false" {
		return "an open object can't be checked: " + objectNamesFields
	}
	var s shape
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) == 0 || dec.Decode(&s) != nil {
		return "it must be a JSON Schema of type, properties, required, items, enum, maxLength, maxItems and description only"
	}
	if s.Type != "object" {
		return "an object argument's schema is an object"
	}
	if s.AdditionalProperties != nil && *s.AdditionalProperties {
		return "an object takes only the fields it names"
	}
	// What fits checks of an object: the list and length keywords are a
	// field's, never shown on the object where nothing would apply them.
	if len(s.Enum) > 0 || len(s.Items) > 0 || s.MaxLength != nil || s.MaxItems != nil {
		return "an object takes type, properties, required and description only"
	}
	if len(s.Properties) == 0 {
		return objectNamesFields
	}
	if len(s.Properties) > maxObjectFields {
		return fmt.Sprintf("an object names at most %d fields", maxObjectFields)
	}
	for _, r := range s.Required {
		if _, ok := s.Properties[r]; !ok {
			return "required field " + r + " isn't one of its fields"
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
		// A field's path is the argument's and its name, split on dots: by
		// the disclosure line's placing, among others. A name with a dot, or
		// none, would point somewhere else, and the line would find no text.
		// Spaces stay: a sheet's column is "First name".
		if name == "" || strings.Contains(name, ".") || len(name) > 64 {
			return fmt.Sprintf("field %q: a field's name is 1 to 64 characters, with no dot", name)
		}
		var f shape
		_ = json.Unmarshal(s.Properties[name], &f)
		var why string
		switch f.Type {
		case "array":
			why = checkShape(s.Properties[name], true)
		case "object":
			why = "a field is never an object: name its fields as arguments of their own, at their paths (" + name + ".Field)"
		default: // a plain value; anything else is refused as no argument's type
			why = checkShapeAt(s.Properties[name], false, 1)
		}
		if why != "" {
			return name + ": " + why
		}
	}
	return ""
}

// objectFields are an object argument's field names, in order; nil for any
// other argument.
func objectFields(a Argument) []string {
	if a.Type != "object" {
		return nil
	}
	var s shape
	if json.Unmarshal(a.Schema, &s) != nil {
		return nil
	}
	return slices.Sorted(maps.Keys(s.Properties))
}

// fits says how v doesn't fit a reviewed schema, naming where (at), or ""
// when it does. A field the schema doesn't name doesn't fit.
func fits(v any, raw json.RawMessage, at string) string {
	var s shape
	_ = json.Unmarshal(raw, &s)
	// A vendor's own schema may say a value one of several ways (anyOf, oneOf, a list of types), or not at all: it fits one
	// of them, and where nothing says, only a plain value fits. Never anything that can't be read.
	var either struct {
		AnyOf []json.RawMessage `json:"anyOf"`
		OneOf []json.RawMessage `json:"oneOf"`
		Type  []string          `json:"type"`
	}
	if s.Type == "" && json.Unmarshal(raw, &either) == nil {
		ways := append(either.AnyOf, either.OneOf...)
		if len(either.Type) > 0 {
			// A list of types keeps the rest of the schema with each of them (its items, its fields).
			var whole map[string]json.RawMessage
			_ = json.Unmarshal(raw, &whole)
			for _, typ := range either.Type {
				whole["type"], _ = json.Marshal(typ)
				b, _ := json.Marshal(whole)
				ways = append(ways, b)
			}
		}
		if len(ways) == 0 {
			if !plainValue(v) {
				return at + " must be a plain value"
			}
			return ""
		}
		why := at + " is none of the forms it takes"
		for _, w := range ways {
			if fits(v, w, at) == "" {
				return ""
			}
		}
		return why
	}
	switch s.Type {
	case "null":
		// Only where the schema says so: a sheet's empty cell, as its vendor asks for one.
		if v != nil {
			return at + " must be empty (null)"
		}
		return ""
	case "array":
		list, ok := v.([]any)
		if !ok {
			return at + " must be an array"
		}
		if s.MaxItems != nil && len(list) > *s.MaxItems {
			return fmt.Sprintf("%s takes at most %d items", at, *s.MaxItems)
		}
		for i, e := range list {
			if why := fits(e, s.Items, fmt.Sprintf("%s[%d]", at, i)); why != "" {
				return why
			}
		}
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return at + " must be an object"
		}
		for _, k := range slices.Sorted(maps.Keys(m)) {
			p, named := s.Properties[k]
			if !named {
				return at + "." + k + " is not part of this grant"
			}
			if why := fits(m[k], p, at+"."+k); why != "" {
				return why
			}
		}
		for _, r := range s.Required {
			if _, ok := m[r]; !ok {
				return at + "." + r + " is required"
			}
		}
	case "string":
		str, ok := v.(string)
		if !ok {
			return at + " must be a string"
		}
		if len(s.Enum) > 0 && !slices.Contains(s.Enum, str) {
			return at + " must be one of " + strings.Join(s.Enum, ", ")
		}
		if s.MaxLength != nil && len([]rune(str)) > *s.MaxLength {
			return fmt.Sprintf("%s takes at most %d characters", at, *s.MaxLength)
		}
	default:
		if !hasType(v, s.Type) {
			return at + " must be a " + s.Type
		}
	}
	return ""
}

// plainValue says v is a string, a number or a boolean.
func plainValue(v any) bool {
	switch v.(type) {
	case string, bool, json.Number, float64:
		return true
	}
	return false
}

// pathExpr says whether p is a dotted path of plain field names.
func pathExpr(p string) bool {
	parts, ok := pathParts(p)
	if !ok {
		return false
	}
	for _, k := range parts {
		if !toolName.MatchString(k) {
			return false
		}
	}
	return true
}

// checkOneOf says what is wrong with the tools' one_of reads, or nil: each
// names a read-only tool of the same request, by its vendor tool.
func checkOneOf(tools []ToolRequest) *toolRefusal {
	var refused faults
	for _, t := range tools {
		for _, name := range slices.Sorted(maps.Keys(t.Arguments)) {
			o := t.Arguments[name].OneOf
			if o == nil {
				continue
			}
			i := slices.IndexFunc(tools, func(r ToolRequest) bool { return r.Tool == o.Tool })
			if i < 0 || !tools[i].ReadOnly {
				refused.add(&toolRefusal{Code: refOneOf, Tool: refTool(t), Field: name, Want: "a read-only tool of the same request",
					Msg: t.Tool + "'s argument " + name + ": one_of must name a read-only tool of the same request"})
			}
		}
	}
	return refused.refusal()
}

// valuesAt is every string at a dotted path in v, going through lists.
func valuesAt(v any, parts []string) []string {
	if len(parts) == 0 {
		switch x := v.(type) {
		case string:
			return []string{x}
		case []any:
			var out []string
			for _, e := range x {
				out = append(out, valuesAt(e, nil)...)
			}
			return out
		}
		return nil
	}
	switch x := v.(type) {
	case map[string]any:
		return valuesAt(x[parts[0]], parts[1:])
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, valuesAt(e, parts)...)
		}
		return out
	}
	return nil
}

// sameValue compares an argument with an allowed value as people write
// them: spaces dropped, letters in any case ("FR76 3000…" is "fr763000…").
func sameValue(a, b string) bool {
	norm := func(s string) string { return strings.ToUpper(strings.Join(strings.Fields(s), "")) }
	return norm(a) != "" && norm(a) == norm(b)
}

// oneOfWithoutKey says why tools can't carry a one_of on a grant of this
// kind, or nil: the check runs only where planque calls the vendor's API with
// the grant's key, so anywhere else it would be signed and never run.
func oneOfWithoutKey(kind string, tools []ToolRequest) *toolRefusal {
	if kind == KindAPIKey {
		return nil
	}
	var refused faults
	for _, t := range tools {
		for _, name := range slices.Sorted(maps.Keys(t.Arguments)) {
			if t.Arguments[name].OneOf != nil {
				refused.add(&toolRefusal{Tool: refTool(t), Field: name, Want: "no one_of",
					Msg: t.Tool + "'s argument " + name + ": one_of is checked only on an API-key grant, so it can't be set here"})
			}
		}
	}
	return refused.refusal()
}

// maxShape bounds a refused argument's shape in the log.
const maxShape = 600

// argShape is an argument's declaration by its keys and types alone: its type,
// and its schema's keys, with each field's name and type. Never a value: an
// enum is its count, a description and a const are left out, so nothing the
// taf wrote in them is logged.
func argShape(a Argument) string {
	s := "type=" + a.Type
	if len(a.Schema) > 0 {
		var v any
		if json.Unmarshal(a.Schema, &v) != nil {
			s += " schema=(not JSON)"
		} else {
			s += " schema=" + shapeOf(v, 0)
		}
	}
	if r := []rune(s); len(r) > maxShape {
		s = string(r[:maxShape-1]) + "…"
	}
	return s
}

func shapeOf(v any, depth int) string {
	m, ok := v.(map[string]any)
	if !ok {
		return kindOf(v)
	}
	if depth > maxShapeDepth+2 {
		return "{…}"
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		switch k {
		case "description", "title", "examples", "example", "default", "const", "pattern", "$comment":
			parts = append(parts, k)
		case "type":
			if t, ok := m[k].(string); ok {
				parts = append(parts, "type:"+t)
			} else {
				parts = append(parts, "type:"+kindOf(m[k]))
			}
		case "enum", "required":
			if l, ok := m[k].([]any); ok {
				parts = append(parts, fmt.Sprintf("%s:%d", k, len(l)))
			} else {
				parts = append(parts, k+":"+kindOf(m[k]))
			}
		case "properties":
			props, ok := m[k].(map[string]any)
			if !ok {
				parts = append(parts, "properties:"+kindOf(m[k]))
				continue
			}
			var fs []string
			for _, name := range slices.Sorted(maps.Keys(props)) {
				fs = append(fs, name+":"+shapeOf(props[name], depth+1))
			}
			parts = append(parts, "properties:{"+strings.Join(fs, ",")+"}")
		default:
			if _, isMap := m[k].(map[string]any); isMap {
				parts = append(parts, k+":"+shapeOf(m[k], depth+1))
			} else {
				parts = append(parts, k+":"+kindOf(m[k]))
			}
		}
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// kindOf is a JSON value's kind, never the value.
func kindOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case string:
		return "string"
	case float64, json.Number:
		return "number"
	case []any:
		return "list"
	case map[string]any:
		return "object"
	}
	return "?"
}

// argumentNameMsg says why name isn't an argument's name, and for a nested
// field's path (parameters.id, items[0].sku) what to send instead: a name of
// its own, and the field in its path. Coach reads only the message, so the
// fix is in it (Setup Eval: "parameters.id is not a valid name", three tries).
func argumentNameMsg(name string) string {
	msg := "argument " + name + " is not a valid name: an argument's name is letters, digits and underscores, starting with a letter"
	if strings.ContainsAny(name, ".[]") {
		field := name
		if i := strings.LastIndexAny(name, ".]"); i >= 0 && i+1 < len(name) {
			field = strings.TrimLeft(name[i+1:], ".")
		}
		if !toolName.MatchString(field) {
			field = "id"
		}
		msg += "; for a nested field, name it (" + field + ") and give the field in its path (\"" + field + "\": {\"path\": \"" + name + "\"})"
	}
	return msg
}

// unitNotCurrency is the refusal of a money tool whose unit is read from its
// resource (unit_lookup) but whose amount_unit isn't a currency's ISO 4217
// code at that currency's scale: KIFF reads the resource's currency (EUR) and
// refuses every call whose unit isn't it, so a tool registered in "cent" or
// "euro" makes a signed Card that can never move anything (Setup Eval run 23:
// three refunds refused, amount_unit_mismatch). The scale carries the minor
// unit: EUR at amount_scale 2 counts 800 as 8.00.
func unitNotCurrency(t ToolRequest) *toolRefusal {
	code := strings.ToUpper(strings.TrimSpace(t.AmountUnit))
	exp, iso := profile.ISOExponent(code)
	if iso && len(code) == 3 && t.AmountScale != nil && *t.AmountScale == exp {
		return nil
	}
	want := "the currency's ISO 4217 code with its scale, e.g. amount_unit \"EUR\" and amount_scale 2"
	msg := t.Tool + "'s unit_lookup reads the " + t.ResourceArg + "'s currency, so its amount_unit is that currency's ISO 4217 code (EUR, USD, JPY), never \"" +
		t.AmountUnit + "\", and its amount_scale is the currency's minor unit: EUR is 2, so 800 is 8.00"
	if iso && len(code) == 3 {
		msg = scaleWords(t.Tool, code, exp)
	}
	return &toolRefusal{Code: refAmountUnit, Tool: refTool(t), Field: "amount_unit", Want: want, Msg: msg}
}

// scaleWords says a currency's minor unit with its own example, built from the
// currency's exponent: "800 at scale 2 is 8.00 EUR", "800 at scale 0 is 800 JPY".
func scaleWords(tool, code string, exp int) string {
	return fmt.Sprintf("%s's amount_scale for %s is %d, its minor unit: 800 at scale %d is %s", tool, code, exp, exp, MajorAmount(big.NewInt(800), code, exp))
}

// fixedUnitsNotCurrency are the tools' fixedUnitNotCurrency
// refusals, all in one, checked after KIFF's own unit check (unitInvalid) and the missing
// unit_lookup, so each of those keeps its words for what it covers.
//
// fixedUnitNotCurrency is the refusal of a money tool whose unit is fixed
// (no unit_lookup) but isn't a currency at its own scale: a currency's ISO
// 4217 code (any case) whose amount_scale isn't that currency's exponent
// (JPY at 2 counts 800 yen as 8, so the owner's limits hold 100 times what
// they read; EUR with no scale counts 800 cents as 800 euros), or a unit
// that isn't a currency's code at all ("yen", "cent", "XYZ"). KIFF checks a
// unit against the resource's currency only with a unit_lookup, so a fixed
// word unit is counted raw at its declared scale ("yen" at 2 is JPY at 2's
// 100 times), and planque can't tell a tool that counts points from one that
// moves money: every fixed unit is a currency's code.
func fixedUnitsNotCurrency(tools []ToolRequest) *toolRefusal {
	var refused faults
	for _, t := range tools {
		refused.add(fixedUnitNotCurrency(t))
	}
	return refused.refusal()
}

func fixedUnitNotCurrency(t ToolRequest) *toolRefusal {
	if t.AmountArg == "" || t.AmountUnit == "" || t.UnitLookup != nil {
		return nil
	}
	code := strings.ToUpper(strings.TrimSpace(t.AmountUnit))
	exp, iso := profile.ISOExponent(code)
	want := "the currency's ISO 4217 code with its scale, e.g. amount_unit \"EUR\" and amount_scale 2"
	switch {
	case iso && len(code) == 3:
		if t.AmountScale != nil && *t.AmountScale == exp {
			return nil
		}
		return &toolRefusal{Code: refAmountUnit, Tool: refTool(t), Field: "amount_scale", Want: want, Msg: scaleWords(t.Tool, code, exp)}
	}
	return &toolRefusal{Code: refAmountUnit, Tool: refTool(t), Field: "amount_unit", Want: want,
		Msg: t.Tool + "'s amount_unit is a currency's ISO 4217 code (EUR, USD, JPY), never \"" + t.AmountUnit +
			"\", and its amount_scale is the currency's minor unit: EUR is 2, so 800 is 8.00 EUR"}
}
