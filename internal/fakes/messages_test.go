package fakes

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// says asks the vendor's MCP server once, signed in, and gives its whole answer.
func says(t *testing.T, v *Vendor, method string, params any) string {
	t.Helper()
	if err := v.keep(context.Background(), kvAccess, "at_test", []byte(time.Now().Add(time.Hour).Format(time.RFC3339Nano)), time.Hour); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest(http.MethodPost, v.MCPURL(), bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer at_test")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return out.String()
}

// The message is listed only where it's switched on, and it's kept as it came: an empty subject, a line put first in the
// text and its line breaks are what the reader has to see.
func TestAMessageIsKeptAsItCame(t *testing.T) {
	v := NewVendor()
	defer v.Close()
	call := func(args map[string]any) string {
		return says(t, v, "tools/call", map[string]any{"name": MessageTool, "arguments": args})
	}
	whole := map[string]any{"subject": "Second mail check", "text": "Written by an AI agent.\n\nHello <b>Ana</b>"}
	if got := says(t, v, "tools/list", nil); strings.Contains(got, MessageTool) || !strings.Contains(got, "create_refund") {
		t.Errorf("it's listed, or nothing is, while it's off: %.200s", got)
	}
	if got := call(whole); !strings.Contains(got, `"isError":true`) || v.CallCount() != 0 {
		t.Errorf("a message is taken while it's off: %s", got)
	}

	v.Messages = true
	if got := says(t, v, "tools/list", nil); strings.Count(got, `"`+MessageTool+`"`) != 1 || !strings.Contains(got, "create_refund") {
		t.Errorf("it isn't listed once, beside the others: %.200s", got)
	}
	for name, args := range map[string]map[string]any{
		"no subject":           {"text": "Hello"},
		"a text that isn't":    {"subject": "Hi", "text": 4},
		"an address beside it": {"subject": "Hi", "text": "Hello", "to": "ana@home.example"},
	} {
		if got := call(args); !strings.Contains(got, `"isError":true`) || v.CallCount() != 0 {
			t.Errorf("%s: taken: %s", name, got)
		}
	}
	for i, args := range []map[string]any{whole, {"subject": "", "text": "Written by an AI agent."}} {
		got := call(args)
		var out struct {
			Result struct {
				Content []struct{ Text string }
			}
		}
		var said struct {
			ID        string
			Delivered bool
			Kept      map[string]any
		}
		if json.Unmarshal([]byte(got), &out) != nil || len(out.Result.Content) != 1 || json.Unmarshal([]byte(out.Result.Content[0].Text), &said) != nil {
			t.Fatalf("answered %s", got)
		}
		if said.ID == "" || said.Delivered || !reflect.DeepEqual(said.Kept, args) {
			t.Errorf("said back as %+v, sent %v", said, args)
		}
		calls, err := v.CallsSoFar(context.Background())
		if err != nil || len(calls) != i+1 || calls[i].Tool != MessageTool || !reflect.DeepEqual(calls[i].Args, args) {
			t.Errorf("kept %v %v, sent %v", calls, err, args)
		}
	}
	// A refund still answers as one.
	if got := says(t, v, "tools/call", map[string]any{"name": "create_refund", "arguments": map[string]any{"charge": "ch_1", "amount": 5}}); !strings.Contains(got, `\"object\":\"refund\"`) {
		t.Errorf("a refund answers %s", got)
	}
}
