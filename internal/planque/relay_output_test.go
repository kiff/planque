package planque

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// outputProvider answers Tool with each slug@version's own description, and
// counts the reads.
type outputProvider struct {
	connector.Provider
	outputs map[string]json.RawMessage
	fail    error
	reads   int
}

func (p *outputProvider) Platform() connector.Platform {
	return connector.Platform{Name: "Test", URL: "https://provider.example"}
}

func (p *outputProvider) Tool(_ context.Context, slug, version string) (connector.Tool, error) {
	p.reads++
	if p.fail != nil {
		return connector.Tool{}, p.fail
	}
	return connector.Tool{Slug: slug, Version: version, Output: p.outputs[slug+"@"+version]}, nil
}

func outputGrant(tools ...GrantedTool) *Grant {
	return &Grant{Tenant: "ten_1", Tools: tools,
		Request: Request{Server: "https://provider.example", Connector: &ConnectorRequest{Provider: "composio", Toolkit: "acme"}}}
}

func pinnedTool(name, slug, version string) GrantedTool {
	return GrantedTool{ToolRequest: ToolRequest{Name: name, Tool: slug}, Connector: &connector.Tool{Slug: slug, Toolkit: "acme", Version: version}}
}

func listedOutput(t *testing.T, s *Server, g *Grant, name string) json.RawMessage {
	t.Helper()
	for _, l := range s.relayTools(context.Background(), g) {
		if l.Name == name {
			return l.OutputSchema
		}
	}
	t.Fatalf("%s isn't listed", name)
	return nil
}

// Invariant: a connector's granted tool is listed to KIFF with what a call
// returns, from its provider's description at the grant's pinned version, so
// KIFF can read a link or a file in the answer from the same definition every
// call is checked against, with no reconnect.
// Category: links
// Attack: a read whose answer hands out a link is listed with no outputSchema,
// so KIFF classes it a plain read
func TestARelayListCarriesAConnectorToolsOutputSchema(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"receipt_url":{"type":"string"}}}`)
	p := &outputProvider{outputs: map[string]json.RawMessage{"ACME_GET_CHARGE@20251201_00": schema}}
	s := &Server{Connectors: map[string]connector.Provider{"composio": p}}
	g := outputGrant(pinnedTool("get_charge_ab12", "ACME_GET_CHARGE", "20251201_00"))

	if got := listedOutput(t, s, g, "get_charge_ab12"); string(got) != string(schema) {
		t.Fatalf("outputSchema %s, want the provider's %s", got, schema)
	}
	// A pinned version never changes: the second list reads nothing.
	listedOutput(t, s, g, "get_charge_ab12")
	if p.reads != 1 {
		t.Errorf("the provider was read %d times for one pinned version, want 1", p.reads)
	}
	// Another version of the same tool is read on its own.
	g2 := outputGrant(pinnedTool("get_charge_cd34", "ACME_GET_CHARGE", "20260101_00"))
	if got := listedOutput(t, s, g2, "get_charge_cd34"); got != nil {
		t.Errorf("a version the provider has no description for: %s, want none", got)
	}
}

// Invariant: a description the provider sent that couldn't be read is listed
// as the provider's "unread", so KIFF can hold it; it's never dropped as if
// there were none.
// Category: links
// Attack: an unreadable output description is listed as no description, and
// read as a plain read
func TestAnUnreadOutputIsListedAsUnread(t *testing.T) {
	p := &outputProvider{outputs: map[string]json.RawMessage{"ACME_GET_FILE@1": connector.UnreadOutput}}
	s := &Server{Connectors: map[string]connector.Provider{"composio": p}}
	got := listedOutput(t, s, outputGrant(pinnedTool("get_file_ab12", "ACME_GET_FILE", "1")), "get_file_ab12")
	if string(got) != string(connector.UnreadOutput) {
		t.Fatalf("outputSchema %s, want %s", got, connector.UnreadOutput)
	}
}

// Invariant: a provider that can't be reached lists the tool as before, with
// no outputSchema, and nothing is kept, so the next list reads again; a tool
// that isn't a connector's carries none.
// Category: availability
// Attack: one failed read makes the tools/list fail, or a failure is kept for
// the life of the process
func TestARelayListWithoutTheProviderListsTheToolAsBefore(t *testing.T) {
	p := &outputProvider{fail: errors.New("unreachable")}
	s := &Server{Connectors: map[string]connector.Provider{"composio": p}}
	g := outputGrant(pinnedTool("get_charge_ab12", "ACME_GET_CHARGE", "1"))
	if got := listedOutput(t, s, g, "get_charge_ab12"); got != nil {
		t.Fatalf("outputSchema %s with the provider unreachable, want none", got)
	}
	p.fail = nil
	p.outputs = map[string]json.RawMessage{"ACME_GET_CHARGE@1": json.RawMessage(`{"type":"object"}`)}
	if got := listedOutput(t, s, g, "get_charge_ab12"); string(got) != `{"type":"object"}` {
		t.Fatalf("after the provider came back: %s, want its description", got)
	}

	plain := outputGrant(GrantedTool{ToolRequest: ToolRequest{Name: "list_items", Tool: "list_items"}})
	before := p.reads
	if got := listedOutput(t, s, plain, "list_items"); got != nil || p.reads != before {
		t.Errorf("a tool with no connector definition: %s after %d reads, want none and no read", got, p.reads-before)
	}
}
