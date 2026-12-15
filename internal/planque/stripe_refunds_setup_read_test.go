package planque

import (
	"encoding/json"
	"testing"
)

// A refund asked on a sign-in that already connected Setup's field read keeps
// that read, under its name, in place of the request's own: the first of the
// five, and never another. If the request didn't start with its field read,
// swapping blindly would replace the refund or a case read, so it's refused.
func TestARefundOnSetupsFieldReadReplacesOnlyTheFirst(t *testing.T) {
	tools := stripeRefundTools("acct_1", false, "g_1", "refund", "Refund")
	if len(tools) != 5 || tools[0].Tool != stripeDetails {
		t.Fatalf("stripeRefundTools: want 5 tools, the field read first; got %d, first %q", len(tools), tools[0].Tool)
	}
	details := tools[0]
	details.Name = "setup_field_read"
	details.Fixed = map[string]json.RawMessage{stripeOperation: json.RawMessage(`"held"`)}

	got, err := refundKeepsSetupRead(tools, details)
	if err != nil {
		t.Fatalf("a request that starts with its field read: %v", err)
	}
	if len(got) != len(tools) || got[0].Name != "setup_field_read" {
		t.Fatalf("want %d tools with Setup's read first; got %d, first %q", len(tools), len(got), got[0].Name)
	}
	for i := 1; i < len(tools); i++ {
		if got[i].Name != tools[i].Name || got[i].Tool != tools[i].Tool {
			t.Errorf("tool %d changed: %q → %q", i, tools[i].Name, got[i].Name)
		}
	}
	if tools[0].Name == "setup_field_read" {
		t.Errorf("the caller's list was changed in place")
	}

	// The same five with the refund first, then none: refused, nothing replaced.
	rotated := append(append([]ToolRequest{}, tools[4]), tools[:4]...)
	for name, in := range map[string][]ToolRequest{"refund first": rotated, "no tools": nil} {
		if out, err := refundKeepsSetupRead(in, details); err == nil || out != nil {
			t.Errorf("%s: want a refusal and no tools; got %d tools, err %v", name, len(out), err)
		}
	}
}
