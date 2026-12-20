package planque

import (
	"encoding/json"
	"strings"
)

// A tool's kind, from its structure alone, never its name (d-2026-12-05-no-word-enforcement): what tafs cloud's
// Approve reads to refuse a draft that lists or searches a job's items with no read of one. A kind only ever adds a
// refusal; an empty kind is never refused.
const (
	ToolKindList  = "list"  // a list or search: a read that names no item
	ToolKindOne   = "one"   // a read of one item, by its id
	ToolKindWrite = "write" // anything that isn't a read
)

// toolKindOf is t's kind: an API-key grant's operation by its method and path (a GET whose path ends in a parameter reads
// one item, any other GET lists, the rest write), and any other tool by its read flag and its schema's required
// arguments (none: a list; exactly one plain value: one item). Anything else is "", unknown. It errs toward unknown,
// never toward list: a read of one item always takes its id, so it's never taken for a list.
func toolKindOf(t CatalogTool) string {
	if t.Method != "" {
		switch strings.ToUpper(t.Method) {
		case "GET", "HEAD":
			path := strings.TrimRight(t.Path, "/")
			if last := path[strings.LastIndex(path, "/")+1:]; strings.HasPrefix(last, "{") && strings.HasSuffix(last, "}") {
				return ToolKindOne
			}
			return ToolKindList
		}
		return ToolKindWrite
	}
	if !t.ReadOnly && !t.MoneyLookup {
		return ToolKindWrite
	}
	var s struct {
		Properties map[string]struct {
			Type any `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if len(t.InputSchema) == 0 || json.Unmarshal(t.InputSchema, &s) != nil {
		return ""
	}
	for _, p := range s.Properties {
		if typ, _ := p.Type.(string); typ == "object" || typ == "array" {
			return "" // a generic tool (an operation and its parameters): its kind is the operation's, unknown here
		}
	}
	switch len(s.Required) {
	case 0:
		return ToolKindList
	case 1:
		if typ, _ := s.Properties[s.Required[0]].Type.(string); typ == "string" || typ == "integer" || typ == "number" {
			return ToolKindOne
		}
	}
	return ""
}

// MarshalJSON writes a catalog tool with its kind, so every answer that lists a grant's tools carries it.
func (t CatalogTool) MarshalJSON() ([]byte, error) {
	type plain CatalogTool
	return json.Marshal(struct {
		plain
		Kind string `json:"kind,omitempty"`
	}{plain(t), toolKindOf(t)})
}
