package planque

import (
	"encoding/json"
	"maps"
	"slices"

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
			tools[i].DraftFixed = &kiff.DraftFixed{Field: field, Value: draftValue, DescriptionSHA256: snap.Digest}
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
	inPath := map[string]bool{}
	for _, p := range op.Params {
		inPath[p.Name] = true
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
