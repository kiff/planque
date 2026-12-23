package planque

import (
	"encoding/json"
	"slices"
	"strings"
)

// What a taf writes to somebody says that an AI agent wrote it, in a field of
// the message's own (kiff.dev's privacy page promises it, without exception). A
// request can fix every word of a message, and the taf then sets none: the line
// has nowhere to stand. Such a tool is refused when it's asked for
// (fixedWordsRefusal), and a call of one approved before that is refused before
// anything is sent. planque decides it alone: only planque knows what a
// request fixes.

// fixedWordsWhy is why, and the way on.
const fixedWordsWhy = "it writes to somebody, and every word of its message is fixed, so the line that says an AI agent wrote it has nowhere to stand: leave the message's text open, as one of the tool's arguments, and say in the taf's instructions what it writes"

// fixedWordsRefusal refuses t when it sends somebody words fixed whole; schema
// is the tool's own, as its vendor lists it.
func fixedWordsRefusal(t ToolRequest, schema json.RawMessage) *toolRefusal {
	if !t.fixedWordsReachSomebody(schema) {
		return nil
	}
	return &toolRefusal{Code: refWordsFixed, Tool: refTool(t), Field: "fixed_arguments", Want: "the message's text among the tool's arguments",
		Msg: t.Tool + " can't be asked for this way: " + fixedWordsWhy}
}

// fixedWordsListed is fixedWordsRefusal for the first of tools it refuses,
// each by its schema as the server listed it.
func fixedWordsListed(tools []ToolRequest, listed []CatalogTool) *toolRefusal {
	for _, t := range tools {
		if i := slices.IndexFunc(listed, func(c CatalogTool) bool { return c.Name == t.Tool }); i >= 0 && !listed[i].ReadOnly {
			if r := fixedWordsRefusal(t, listed[i].InputSchema); r != nil {
				return r
			}
		}
	}
	return nil
}

// fixedWordsReachSomebody says whether a call of t sends somebody words the
// request fixed, and none of the taf's: a text field of the vendor's schema is
// fixed, no other is the taf's to set, and the call is a reply or carries a
// recipient, whoever sets it. A payment with a fixed description, and nobody
// written to, isn't one.
func (t ToolRequest) fixedWordsReachSomebody(schema json.RawMessage) bool {
	if len(t.Fixed) == 0 || t.ReadOnly {
		return false
	}
	if own, sure := textFields(schema, t.settable); !sure || len(own) > 0 {
		return false
	}
	if fixed, sure := textFields(schema, func(path string) (string, bool) { return path, t.fixes(path) }); sure && len(fixed) == 0 {
		return false
	}
	return t.RecipientLookup != nil || replyName(t.Tool) || namesRecipient(schema, 1, "", func(path string) bool {
		_, can := t.settable(path)
		return can || t.fixes(path)
	})
}

// namesRecipient says whether a call carries an argument that names who it
// reaches (recipientWords), as deep as textFields reads; carries says whether
// the call has the field at a path.
func namesRecipient(schema json.RawMessage, depth int, prefix string, carries func(path string) bool) bool {
	var n struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Items      json.RawMessage            `json:"items"`
	}
	if json.Unmarshal(schema, &n) != nil {
		return false
	}
	if len(n.Items) > 0 {
		return namesRecipient(n.Items, depth, prefix+"[]", carries)
	}
	for name, p := range n.Properties {
		path := strings.TrimPrefix(prefix+"."+name, ".")
		if anyWord(name, recipientWords) && (carries(path) || carries(path+"[]")) {
			return true
		}
		if depth < 3 && namesRecipient(p, depth+1, path, carries) {
			return true
		}
	}
	return false
}
