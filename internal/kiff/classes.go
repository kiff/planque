package kiff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// ClassifyTool is what KIFF's classing reads of one tool (POST /v1/classify):
// the vendor's facts only, never planque's opinion of them. KIFF runs the
// same rules on them it runs at connect, so the class planque shows before a
// connection is the one KIFF stores after.
type ClassifyTool struct {
	VendorTool      string          `json:"vendor_tool"`
	Name            string          `json:"name"`
	App             string          `json:"app,omitempty"`
	Description     string          `json:"description,omitempty"`
	InputSchema     json.RawMessage `json:"input_schema,omitempty"`
	OutputSchema    json.RawMessage `json:"output_schema,omitempty"`
	ReadOnlyHint    bool            `json:"read_only_hint"`
	DestructiveHint bool            `json:"destructive_hint"`
	// Money: planque declares an amount for the tool.
	Money bool `json:"money"`
	// Operation is the vendor operation a narrowed tool pins
	// (stripe_api_write's PostInvoicesInvoiceVoid).
	Operation string `json:"operation,omitempty"`
}

// ToolClass is KIFF's class of one tool, in the order asked.
type ToolClass struct {
	Class       string          `json:"class"`
	Opens       json.RawMessage `json:"opens,omitempty"`
	Conditioned bool            `json:"conditioned"`
	Unknown     bool            `json:"unknown"`
	Floor       string          `json:"floor"`
}

// Reads is whether KIFF lets the tool be signed as a read: its floor, the
// lowest kind a Card may sign for it, is read. That's a read by KIFF's rules,
// a conditioned read (KIFF raises the call that sends what hands out a
// link), or a tool its vendor marks read-only that no rule knows, which the
// person may say only reads at setup (KIFF's PersonMaySayRead). Only then
// does planque mark it read-only.
func (t ToolClass) Reads() bool { return t.Floor == "read" }

// Classes is KIFF's answer: each tool's class, in the order asked, and the
// digest of the class tables that gave them (a reviewed table's change
// changes it).
type Classes struct {
	Tools   []ToolClass `json:"tools"`
	Version string      `json:"classes_version"`
}

// ErrClassesShape is an answer that doesn't class each tool asked.
var ErrClassesShape = errors.New("kiff: the classes answer doesn't class each tool asked")

// Classify asks KIFF to class tools as it would at connect, with the
// account's connector key.
func (c *Client) Classify(ctx context.Context, connectorKey string, tools []ClassifyTool) (Classes, error) {
	var out Classes
	if _, err := c.do(ctx, http.MethodPost, c.Gateway+"/v1/classify", connectorKey, tools, &out); err != nil {
		return Classes{}, err
	}
	if len(out.Tools) != len(tools) || out.Version == "" {
		return Classes{}, ErrClassesShape
	}
	return out, nil
}
