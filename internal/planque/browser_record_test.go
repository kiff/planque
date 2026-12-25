package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// A browser grant's record lines and refusal reasons name its sites, never
// its worker's host: that host is an address of planque's own
// infrastructure, and it reached the owner's record through the lines that
// named "the tools at <host>".
func TestABrowserGrantsRecordNamesItsSites(t *testing.T) {
	const worker = "https://abcdefghijk.lambda-url.eu-west-1.on.aws/mcp"
	e := newBrowserEnv(t)
	st, out := e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}, "currency": "EUR"}})
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	ctx := context.Background()
	g, err := e.s.loadGrant(ctx, tenant, out["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	// A new ask names no server, but a grant stored before that rule holds
	// its worker's address, as run 1's did.
	g.Request.Server = worker
	// Nor were its tools in KIFF before its yes.
	if err := e.s.undeclare(ctx, g); err != nil {
		t.Fatal(err)
	}
	// A tool the browser doesn't serve fails the connect, and the reason
	// names where its tools are.
	g.Request.Tools = append(g.Request.Tools, ToolRequest{Tool: "browse_fly", Title: "Browse fly"})
	if err := e.s.connect(ctx, g, "unused"); err == nil {
		t.Fatal("a tool the browser doesn't serve connected")
	}
	g, err = e.s.loadGrant(ctx, tenant, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	record, _ := json.Marshal(map[string]any{"reason": g.Reason, "events": g.Events})
	if g.Status != StatusFailed || !strings.Contains(g.Reason, "shop.example has no tool named browse_fly") {
		t.Errorf("failed: %s %q", g.Status, g.Reason)
	}
	if strings.Contains(string(record), "lambda-url") || strings.Contains(string(record), "abcdefghijk") {
		t.Errorf("the record names the worker: %s", record)
	}
	// The words a call's result and a refused read give.
	lost := unknownResult(g)["content"].([]map[string]string)[0]["text"]
	for what, words := range map[string]string{
		"a lost answer":  lost,
		"a read refused": notReadOnly(g, "browse_act"),
	} {
		if !strings.Contains(words, "shop.example") || strings.Contains(words, "lambda-url") {
			t.Errorf("%s: %s", what, words)
		}
	}
	// Any other grant is named by its host, as before.
	other := &Grant{Request: Request{Server: "https://mcp.vendor.example/mcp"}}
	if got := serverOf(other); got != "mcp.vendor.example" {
		t.Errorf("another grant: %q", got)
	}
}
