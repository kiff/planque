package planque

import (
	"encoding/json"
	"testing"
)

// A reply's record (the ticket, message or thread it answers) comes from the vendor's own schema when the request
// named no resource, so KIFF counts the reply on its Card's opening knowing who it reaches: that record's people,
// never someone the agent writes, and never a destination (a user, a channel, a contact, a conversation) by its id, and never a record whose reply may publish or post where others read it (a post, a review, a comment, an issue, a message, a thread): only a ticket or a case. Nothing is guessed: a send that isn't a reply, a reply that takes an address, a
// money tool, a named resource, and a schema with no record argument or two each give none.
func TestAReplysRecordComesFromTheVendorsSchema(t *testing.T) {
	tool := func(name string, schema string) GrantedTool {
		return GrantedTool{ToolRequest: ToolRequest{Tool: name, Name: name}, InputSchema: json.RawMessage(schema)}
	}
	desk := `{"type":"object","properties":{"ticket":{"type":"string"},"body":{"type":"string"},"op":{"type":"string"}},"required":["ticket","body"]}`
	for name, c := range map[string]struct {
		tool GrantedTool
		want string
	}{
		"a desk's reply to its ticket":      {tool("EVALDESK_SEND_REPLY_LATER", desk), "ticket"},
		"replyToTicket, camelCase":          {tool("replyToTicket", desk), "ticket"},
		"a reply by a thread's id":          {tool("reply_to_thread", `{"type":"object","properties":{"thread_id":{"type":"string"},"text":{"type":"string"}},"required":["thread_id","text"]}`), ""},
		"a send over its channel":           {tool("send_message", `{"type":"object","properties":{"channel":{"type":"string"},"text":{"type":"string"}},"required":["channel","text"]}`), ""},
		"a forward over its message":        {tool("forward_message", `{"type":"object","properties":{"message":{"type":"string"}},"required":["message"]}`), ""},
		"a reply that takes an address":     {tool("reply_to_ticket", `{"type":"object","properties":{"ticket":{"type":"string"},"cc":{"type":"string"}},"required":["ticket"]}`), ""},
		"a reply with two records":          {tool("reply_to_ticket", `{"type":"object","properties":{"ticket":{"type":"string"},"case_id":{"type":"string"}},"required":["ticket","case_id"]}`), ""},
		"a reply with no record":            {tool("reply_later", `{"type":"object","properties":{"body":{"type":"string"}},"required":["body"]}`), ""},
		"a record that isn't required":      {tool("reply_to_ticket", `{"type":"object","properties":{"ticket":{"type":"string"},"body":{"type":"string"}},"required":["body"]}`), ""},
		"a money reply is schemaResource's": {GrantedTool{ToolRequest: ToolRequest{Tool: "reply_refund", Name: "reply_refund", AmountArg: "amount"}, InputSchema: json.RawMessage(desk)}, ""},
		"a reply to a user, by its id":      {tool("reply_to_user", `{"type":"object","properties":{"user_id":{"type":"string"},"text":{"type":"string"}},"required":["user_id","text"]}`), ""},
		"a reply in a channel, by its id":   {tool("reply_in_channel", `{"type":"object","properties":{"channel_id":{"type":"string"},"text":{"type":"string"}},"required":["channel_id","text"]}`), ""},
		"replyToContact, by its id":         {tool("replyToContact", `{"type":"object","properties":{"contactId":{"type":"string"},"body":{"type":"string"}},"required":["contactId","body"]}`), ""},
		"a reply in a conversation":         {tool("reply_to_conversation", `{"type":"object","properties":{"conversation_id":{"type":"string"},"text":{"type":"string"}},"required":["conversation_id","text"]}`), ""},
		"a reply to a message, by its id":   {tool("reply_to_message", `{"type":"object","properties":{"messageId":{"type":"string"},"text":{"type":"string"}},"required":["messageId","text"]}`), ""},
		"a reply under a parent message":    {tool("reply_to_message", `{"type":"object","properties":{"parent_message_id":{"type":"string"},"text":{"type":"string"}},"required":["parent_message_id","text"]}`), ""},
		"a reply under a comment":           {tool("reply_to_comment", `{"type":"object","properties":{"parent_comment_id":{"type":"string"},"text":{"type":"string"}},"required":["parent_comment_id","text"]}`), ""},
		"a reply to a review":               {tool("reply_to_review", `{"type":"object","properties":{"review_id":{"type":"string"},"body":{"type":"string"}},"required":["review_id","body"]}`), ""},
		"a reply to a post":                 {tool("reply_to_post", `{"type":"object","properties":{"post":{"type":"string"},"body":{"type":"string"}},"required":["post","body"]}`), ""},
		"a reply to a ticket":               {tool("reply_to_ticket", `{"type":"object","properties":{"ticket":{"type":"string"},"body":{"type":"string"}},"required":["ticket","body"]}`), "ticket"},
		"a reply by a bare id":              {tool("reply_to_ticket", `{"type":"object","properties":{"id":{"type":"string"},"body":{"type":"string"}},"required":["id","body"]}`), ""},
		"a reply to an issue":               {tool("reply_to_issue", `{"type":"object","properties":{"issue_number":{"type":"string"},"body":{"type":"string"}},"required":["issue_number","body"]}`), ""},
		"a reply to an issue, by its id":    {tool("reply_to_issue", `{"type":"object","properties":{"issue_id":{"type":"string"},"body":{"type":"string"}},"required":["issue_id","body"]}`), ""},
		"a reply to a case, by its id":      {tool("reply_to_case", `{"type":"object","properties":{"support_case_id":{"type":"string"},"body":{"type":"string"}},"required":["support_case_id","body"]}`), "support_case_id"},
		"replyToTicket, by its id":          {tool("replyToTicket", `{"type":"object","properties":{"ticketId":{"type":"string"},"body":{"type":"string"}},"required":["ticketId","body"]}`), "ticketId"},
		"a resource the request named":      {GrantedTool{ToolRequest: ToolRequest{Tool: "reply_to_ticket", Name: "reply_to_ticket", ResourceArg: "body"}, InputSchema: json.RawMessage(desk)}, ""},
	} {
		if got := c.tool.replyRecord(); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	// It reaches KIFF as the connection's resource; a resource the request named stays the request's.
	g := &Grant{Audience: "https://planque.test/mcp"}
	if got := kiffConnection(g, tool("EVALDESK_SEND_REPLY_LATER", desk), "", "").ResourceArg; got != "ticket" {
		t.Errorf("KIFF got %q as the desk reply's resource, want ticket", got)
	}
}
