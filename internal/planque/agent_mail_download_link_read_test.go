package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Agent Mail's attachment and file reads answer download_url, a signed link
// that opens the file to whoever holds it until it expires, with no sign-in.
// KIFF's reviewed table already holds each one. The shape rule catches the
// link only when the schema names its expiry beside it, so with no schema,
// or a data-only one, it's sent as a read: on an account without KIFF's
// mark, none is.
func TestAnAgentMailDownloadLinkReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	schemas := []json.RawMessage{
		nil,
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object"}}}`),
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"attachment_id":{"type":"string"},"size":{"type":"integer"},"download_url":{"type":"string"},"expires_at":{"type":"string"}}}}}`),
	}
	const ten = "ten_floor"
	for _, slug := range []string{
		"AGENT_MAIL_GET_FILE",
		"AGENT_MAIL_GET_MESSAGE_ATTACHMENT",
		"AGENT_MAIL_GET_THREAD_ATTACHMENT",
		"AGENT_MAIL_GET_DRAFT_ATTACHMENT",
	} {
		for i, o := range schemas {
			tool := connector.Tool{Toolkit: "agent_mail", Slug: slug, ReadOnly: true, Output: o}
			if tool.Reads() {
				t.Errorf("%s (schema %d): counted a read, so it would run with no ask", slug, i)
			}
		}
	}
}
