package planque

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Two records of one tool, each with its definition at five places: every place is counted, and it's one definition.
func TestAListSaysWhereItsRecordsSizeLies(t *testing.T) {
	const words, fields = "Reads the mails of an account", `{"type":"object"}`
	one := len(words) + len(fields)
	tool := connector.Tool{Slug: "MAIL_READ", Description: words, InputSchema: json.RawMessage(fields)}
	g := func() *Grant {
		return &Grant{
			Request:   Request{Connector: &ConnectorRequest{Tools: []connector.Tool{tool}}},
			Connector: &ConnectorState{Tools: []connector.Tool{tool}},
			Tools:     []GrantedTool{{Description: words, InputSchema: json.RawMessage(fields), Connector: &tool}},
			Catalog:   []CatalogTool{{Description: words, InputSchema: json.RawMessage(fields)}},
			Approval:  &Approval{Body: "signed"},
			Events:    []Event{{What: "asked"}},
		}
	}
	var line bytes.Buffer
	slog.New(slog.NewJSONHandler(&line, nil)).Info("the owner's list", keptBytes([]*Grant{g(), g()}))
	var got struct{ Kept map[string]int }
	if err := json.Unmarshal(line.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for place, want := range map[string]int{"request": 2 * one, "account": 2 * one, "catalog": 2 * one, "tools": 4 * one, "pending": 0, "once": one, "signed": 12, "events": 10} {
		if n, ok := got.Kept[place]; !ok || n != want {
			t.Errorf("%s is %d, not %d", place, n, want)
		}
	}
	if strings.Contains(line.String(), words) || strings.Contains(line.String(), "signed\":\"") {
		t.Errorf("the line has the records' own words: %s", line.String())
	}
}
