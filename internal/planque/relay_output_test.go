package planque

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
)

// outputProvider answers Tool with each slug@version's own description, and
// counts the reads.
type outputProvider struct {
	connector.Provider
	mu       sync.Mutex
	outputs  map[string]json.RawMessage
	fail     error
	reads    int
	deadline time.Duration // the longest wait a read was given
}

func (p *outputProvider) Platform() connector.Platform {
	return connector.Platform{Name: "Test", URL: "https://provider.example"}
}

func (p *outputProvider) Tool(ctx context.Context, slug, version string) (connector.Tool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reads++
	if d, ok := ctx.Deadline(); !ok {
		p.deadline = time.Hour * 24
	} else if w := time.Until(d); w > p.deadline {
		p.deadline = w
	}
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
// no outputSchema; the failure is kept a minute, so every list doesn't ask a
// provider that's down again, and then it's read again. A tool that isn't a
// connector's carries none and reads nothing.
// Category: availability
// Attack: one failed read makes the tools/list fail, every list waits on a
// provider that's down, or a failure is kept for the life of the process
func TestARelayListWithoutTheProviderListsTheToolAsBefore(t *testing.T) {
	at := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	p := &outputProvider{fail: errors.New("unreachable")}
	s := &Server{Connectors: map[string]connector.Provider{"composio": p}, Now: func() time.Time { return at }}
	g := outputGrant(pinnedTool("get_charge_ab12", "ACME_GET_CHARGE", "1"))
	if got := listedOutput(t, s, g, "get_charge_ab12"); got != nil {
		t.Fatalf("outputSchema %s with the provider unreachable, want none", got)
	}
	p.fail = nil
	p.outputs = map[string]json.RawMessage{"ACME_GET_CHARGE@1": json.RawMessage(`{"type":"object"}`)}
	if got := listedOutput(t, s, g, "get_charge_ab12"); got != nil || p.reads != 1 {
		t.Fatalf("within a minute of a failed read: %s after %d reads, want none and no new read", got, p.reads)
	}
	at = at.Add(59 * time.Second)
	if got := listedOutput(t, s, g, "get_charge_ab12"); got != nil || p.reads != 1 {
		t.Fatalf("59 s after a failed read: %s after %d reads, want none and no new read (the Blast says a minute)", got, p.reads)
	}
	at = at.Add(2 * time.Second)
	if got := listedOutput(t, s, g, "get_charge_ab12"); string(got) != `{"type":"object"}` {
		t.Fatalf("after the provider came back: %s, want its description", got)
	}
	if p.deadline < 4*time.Second || p.deadline > 5*time.Second {
		t.Errorf("a read was given %v, want 5 s (the Blast's figure)", p.deadline)
	}

	plain := outputGrant(GrantedTool{ToolRequest: ToolRequest{Name: "list_items", Tool: "list_items"}})
	before := p.reads
	if got := listedOutput(t, s, plain, "list_items"); got != nil || p.reads != before {
		t.Errorf("a tool with no connector definition: %s after %d reads, want none and no read", got, p.reads-before)
	}
}

// Invariant: a kept description is read again after relayOutputKept, so a
// provider that changes it at a pinned version is listed within that time;
// and two providers' tools with the same slug and version never share one.
// Category: links
// Attack: a description is kept for the life of the process, or one
// provider's description is listed for another's tool
func TestAKeptOutputIsReadAgainAndKeptPerProvider(t *testing.T) {
	at := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	a := &outputProvider{outputs: map[string]json.RawMessage{"ACME_GET@1": json.RawMessage(`{"title":"a"}`)}}
	b := &outputProvider{outputs: map[string]json.RawMessage{"ACME_GET@1": json.RawMessage(`{"title":"b"}`)}}
	s := &Server{Connectors: map[string]connector.Provider{"composio": a, "other": b}, Now: func() time.Time { return at }}
	ga := outputGrant(pinnedTool("get_ab12", "ACME_GET", "1"))
	gb := outputGrant(pinnedTool("get_ab12", "ACME_GET", "1"))
	gb.Request.Connector = &ConnectorRequest{Provider: "other", Toolkit: "acme"}

	if got := listedOutput(t, s, ga, "get_ab12"); string(got) != `{"title":"a"}` {
		t.Fatalf("provider a: %s", got)
	}
	if got := listedOutput(t, s, gb, "get_ab12"); string(got) != `{"title":"b"}` {
		t.Fatalf("provider b was listed %s, want its own description", got)
	}
	a.outputs["ACME_GET@1"] = json.RawMessage(`{"title":"a, changed"}`)
	if got := listedOutput(t, s, ga, "get_ab12"); string(got) != `{"title":"a"}` {
		t.Fatalf("within the hour: %s, want the kept one", got)
	}
	at = at.Add(59 * time.Minute)
	if got := listedOutput(t, s, ga, "get_ab12"); string(got) != `{"title":"a"}` {
		t.Fatalf("59 min on: %s, want the kept one (the Blast says an hour)", got)
	}
	at = at.Add(2 * time.Minute)
	if got := listedOutput(t, s, ga, "get_ab12"); string(got) != `{"title":"a, changed"}` {
		t.Fatalf("after the hour: %s, want the provider's current description", got)
	}
}

// Invariant: a grant with many connector tools is listed with each one's own
// description, read concurrently.
// Category: links
// Attack: concurrent reads swap or drop tools' descriptions
func TestEveryToolOnALargeGrantGetsItsOwnOutput(t *testing.T) {
	p := &outputProvider{outputs: map[string]json.RawMessage{}}
	var tools []GrantedTool
	for i := range 40 {
		slug := "ACME_READ_" + string(rune('A'+i%26)) + string(rune('A'+i/26))
		p.outputs[slug+"@1"] = json.RawMessage(`{"title":"` + slug + `"}`)
		tools = append(tools, pinnedTool("t_"+slug, slug, "1"))
	}
	s := &Server{Connectors: map[string]connector.Provider{"composio": p}}
	g := outputGrant(tools...)
	for _, l := range s.relayTools(context.Background(), g) {
		slug := l.Name[2:]
		if string(l.OutputSchema) != `{"title":"`+slug+`"}` {
			t.Errorf("%s listed %s", l.Name, l.OutputSchema)
		}
	}
	if p.reads != 40 {
		t.Errorf("%d reads for 40 tools, want 40", p.reads)
	}
}

// widthProvider holds each read a moment and records how many ran at once.
type widthProvider struct {
	outputProvider
	inFlight, most int
}

func (p *widthProvider) Tool(_ context.Context, slug, version string) (connector.Tool, error) {
	p.mu.Lock()
	p.inFlight++
	p.most = max(p.most, p.inFlight)
	p.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	p.mu.Lock()
	p.inFlight--
	p.mu.Unlock()
	return connector.Tool{Slug: slug, Version: version, Output: json.RawMessage(`{"type":"object"}`)}, nil
}

// Invariant: a cold list reads its tools' descriptions relayOutputReads at a
// time, never one by one and never more: the latency bound the list's Blast
// gives (⌈N/8⌉ × the wait) and the load on the provider both rest on it.
// Category: availability
// Attack: the reads run one after another, so a large grant's list waits N
// times the wait; or all at once, so one list floods the provider
func TestAColdListReadsEightAtATime(t *testing.T) {
	p := &widthProvider{}
	var tools []GrantedTool
	for i := range 40 {
		slug := "ACME_READ_" + string(rune('A'+i%26)) + string(rune('A'+i/26))
		tools = append(tools, pinnedTool("t_"+slug, slug, "1"))
	}
	s := &Server{Connectors: map[string]connector.Provider{"composio": p}}
	s.relayTools(context.Background(), outputGrant(tools...))
	if p.most != 8 {
		t.Fatalf("%d reads ran at once, want 8 (the Blast's figure)", p.most)
	}
}
