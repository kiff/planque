package planque

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/openapi"
)

// draftValue is the one value a create's switch may be fixed to for its call
// to be classed a write: the owner's own term, "creating a draft that sends
// nothing". Any other, a finalized or open one included, keeps it as it was.
const draftValue = "draft"

// markDraftFixed sets each tool's DraftFixed from its operation in snap
// (draftFixed), replacing whatever the asking agent sent, as TextFields is:
// it is planque's own reading, never a caller's.
func markDraftFixed(snap *openapi.Snapshot, tools []ToolRequest) {
	for i := range tools {
		tools[i].DraftFixed = nil
		j := slices.IndexFunc(snap.Operations, func(o openapi.Operation) bool { return o.Name == tools[i].Tool })
		if j < 0 {
			continue
		}
		if field, ok := draftFixed(snap.Operations[j], tools[i].Fixed); ok {
			tools[i].DraftFixed = &kiff.DraftFixed{Field: field, Value: draftValue, DescriptionSHA256: snap.DigestOf(snap.Operations[j])}
		}
	}
}

// draftFixed is the field of op whose fixed value makes its call a draft that
// leaves nothing to send it, read from the vendor's schema's types alone,
// never a field's name or description: op creates (POST) with a JSON body of
// listed fields; the body's only switch (a boolean, or a field with an enum)
// is one top-level enum holding "draft", fixed by the grant to "draft"; no
// other switch, fixed or not, at any depth, inside objects and array items;
// no object whose fields the schema doesn't list. A field the agent sets is
// then content (a string, a number, or a list or object of them). Anything
// else, or a schema it can't read, is no draft.
func draftFixed(op openapi.Operation, fixed map[string]json.RawMessage) (string, bool) {
	if op.Method != "POST" || op.Body != "fields" {
		return "", false
	}
	var schema map[string]json.RawMessage
	if json.Unmarshal(op.InputSchema, &schema) != nil {
		return "", false
	}
	var props map[string]json.RawMessage
	if json.Unmarshal(schema["properties"], &props) != nil || len(props) == 0 {
		return "", false
	}
	// A path parameter names the object, never what the call does; a query
	// parameter is walked like a body field (a ?send=true is a switch).
	inPath := map[string]bool{}
	for _, p := range op.Params {
		if p.In == "path" {
			inPath[p.Name] = true
		}
	}
	field := ""
	for _, name := range slices.Sorted(maps.Keys(props)) {
		if inPath[name] {
			continue
		}
		var node map[string]json.RawMessage
		if json.Unmarshal(props[name], &node) != nil {
			return "", false
		}
		if isSwitch(node) {
			if field != "" || !enumHolds(node, draftValue) {
				return "", false
			}
			field = name
			continue
		}
		if !contentOnly(node, 0) {
			return "", false
		}
	}
	var value string
	if field == "" || json.Unmarshal(fixed[field], &value) != nil || value != draftValue {
		return "", false
	}
	return field, true
}

// isSwitch says node is a boolean or holds an enum: a field whose value picks
// what a call does, by its type alone.
func isSwitch(node map[string]json.RawMessage) bool {
	var typ string
	_ = json.Unmarshal(node["type"], &typ)
	_, enum := node["enum"]
	return typ == "boolean" || enum
}

// enumHolds says node's enum lists v.
func enumHolds(node map[string]json.RawMessage, v string) bool {
	var enum []any
	return json.Unmarshal(node["enum"], &enum) == nil && slices.Contains(enum, any(v))
}

// contentOnly says node, at depth, is content and nothing else: a string or
// number with no enum, or an array or object whose every part is, with each
// object's fields listed (an open one can hold a switch its schema doesn't
// show). A schema combinator, a reference left unresolved, or anything else
// isn't.
func contentOnly(node map[string]json.RawMessage, depth int) bool {
	if depth > 8 || isSwitch(node) {
		return false
	}
	for _, k := range []string{"anyOf", "oneOf", "allOf", "not", "$ref", "patternProperties"} {
		if _, ok := node[k]; ok {
			return false
		}
	}
	var typ string
	_ = json.Unmarshal(node["type"], &typ)
	switch typ {
	case "string", "number", "integer":
		return true
	case "array":
		var items map[string]json.RawMessage
		return json.Unmarshal(node["items"], &items) == nil && contentOnly(items, depth+1)
	case "object":
		var props map[string]json.RawMessage
		if json.Unmarshal(node["properties"], &props) != nil || len(props) == 0 {
			return false
		}
		if extra, ok := node["additionalProperties"]; ok && string(extra) != "false" {
			return false
		}
		for _, p := range props {
			var child map[string]json.RawMessage
			if json.Unmarshal(p, &child) != nil || !contentOnly(child, depth+1) {
				return false
			}
		}
		return true
	}
	return false
}

// draftCallRefused says why a call of tool, marked draft_fixed, is refused
// before anything is sent, or "": the mark was read from another description
// than op's snapshot (it changed since); the draft field isn't "draft"; or an
// argument the schema doesn't list, at any depth, would reach the vendor (a
// switch the schema leaves out, such as an auto-send flag, is still one). An
// unmarked tool is left as it was.
func draftCallRefused(tool GrantedTool, op openapi.Operation, digest string, args map[string]any) (argument, why string) {
	d := tool.DraftFixed
	if d == nil {
		return "", ""
	}
	if d.DescriptionSHA256 != digest {
		return "", tool.Name + "'s draft mark was read from another version of the API description: ask for it again"
	}
	if v, _ := args[d.Field].(string); v != d.Value {
		return d.Field, tool.Name + " makes drafts only: " + d.Field + " must be " + d.Value
	}
	var schema map[string]json.RawMessage
	if json.Unmarshal(op.InputSchema, &schema) != nil {
		return "", tool.Name + "'s fields couldn't be read"
	}
	if path := unlisted(schema, args, ""); path != "" {
		return path, tool.Name + " takes no field " + path + ": it makes drafts only, with the fields its description lists"
	}
	return "", ""
}

// unlisted is the first argument in v that node's schema doesn't list, by
// its dotted path under at, or "": an object's keys against its properties,
// and each array item against its items, at every depth.
func unlisted(node map[string]json.RawMessage, v any, at string) string {
	switch x := v.(type) {
	case map[string]any:
		var props map[string]json.RawMessage
		_ = json.Unmarshal(node["properties"], &props)
		for _, k := range slices.Sorted(maps.Keys(x)) {
			path := k
			if at != "" {
				path = at + "." + k
			}
			raw, ok := props[k]
			if !ok {
				return path
			}
			var child map[string]json.RawMessage
			_ = json.Unmarshal(raw, &child)
			if p := unlisted(child, x[k], path); p != "" {
				return p
			}
		}
	case []any:
		var items map[string]json.RawMessage
		_ = json.Unmarshal(node["items"], &items)
		for i, e := range x {
			if p := unlisted(items, e, at+"["+strconv.Itoa(i)+"]"); p != "" {
				return p
			}
		}
	}
	return ""
}
