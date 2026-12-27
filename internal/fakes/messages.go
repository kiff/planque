package fakes

import (
	"maps"
	"slices"
)

// MessageTool writes to the shop's customer: a subject and a text, which the stand-in keeps as they came and says back. It
// reaches nobody. It shows what a taf's message is once everything of ours has had a hand in it, and never what a mail app
// makes of it. It takes no address, so it never keeps one.
const MessageTool = "message_customer"

var messageTool = map[string]any{"name": MessageTool, "title": "Message the customer", "description": "Send the shop's customer one message, with a subject and a text.",
	"inputSchema": map[string]any{"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"subject": map[string]any{"type": "string", "description": "The message's subject, on one line."},
			"text":    map[string]any{"type": "string", "description": "What the message says."}},
		"required": []string{"subject", "text"}}}

// tools are what the vendor lists: the message among them only where it's switched on.
func (v *Vendor) tools() []map[string]any {
	if !v.Messages {
		return vendorTools
	}
	return append(slices.Clone(vendorTools), maps.Clone(messageTool))
}

// message is a call of MessageTool, answered with what was kept, field by field as it came, or with why it wasn't taken.
func (v *Vendor) message(args map[string]any) (kept map[string]any, refusal string) {
	if !v.Messages {
		return nil, "unknown tool: " + MessageTool
	}
	for _, f := range []string{"subject", "text"} {
		if _, is := args[f].(string); !is {
			return nil, f + " is required, as text"
		}
	}
	if len(args) != 2 {
		return nil, "a message takes a subject and a text, and nothing else"
	}
	return map[string]any{"object": "message", "delivered": false, "kept": args}, ""
}
