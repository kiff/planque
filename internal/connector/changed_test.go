package connector

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestChangedNamesThePartThatDiffers(t *testing.T) {
	base := func() Tool {
		return Tool{Slug: "NOTES_LIST", Toolkit: "notes", Version: "20261101_00", Name: "List notebooks",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"filter":{"type":"string"}}}`), Scopes: []string{"read", "user"}, Tagged: true}
	}
	for _, c := range []struct {
		name, field string
		now         func(*Tool)
	}{
		{"nothing", "", func(*Tool) {}},
		{"KIFF's class, which is no word of the provider's", "", func(x *Tool) { x.ReadOnly = true }},
		{"its name and its description", "", func(x *Tool) { x.Name, x.Description = "Notebooks", "Lists them." }},
		{"the schema's spacing and the scopes' order", "", func(x *Tool) {
			x.InputSchema, x.Scopes = json.RawMessage(`{"properties": {"filter": {"type": "string"}}, "type": "object"}`), []string{"user", "read"}
		}},
		{"another tool", "slug", func(x *Tool) { x.Slug = "NOTES_DELETE" }},
		{"another app", "toolkit", func(x *Tool) { x.Toolkit = "other" }},
		{"another version", "version", func(x *Tool) { x.Version = "20261201_00" }},
		{"another field", "input_schema", func(x *Tool) { x.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`) }},
		{"another scope", "scopes", func(x *Tool) { x.Scopes = []string{"read", "user", "write"} }},
		{"its read-only tag gone", "read_only_tag", func(x *Tool) { x.Tagged = false }},
	} {
		now := base()
		c.now(&now)
		err := Changed(base(), now)
		var changed *ChangedError
		if c.field == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if !errors.As(err, &changed) || changed.Field != c.field || !errors.Is(err, ErrChanged) || !errors.Is(err, ErrDefinition) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// One that's new changes nothing that was signed, and a definition kept before the tag was says nothing of it.
	untagged := base()
	untagged.Tagged = false
	if err := Changed(untagged, base()); err != nil {
		t.Errorf("a tag that's new: %v", err)
	}
	broken := base()
	broken.InputSchema = json.RawMessage(`{`)
	if err := Changed(base(), broken); !errors.Is(err, ErrDefinition) || errors.Is(err, ErrChanged) {
		t.Errorf("a schema that can't be read is no change: %v", err)
	}
}
