package profile

import (
	"strings"
	"testing"
)

// A value of the wrong kind is refused in the profile's own words: the field
// and what it takes, never Go's struct and type names (Setup Eval run 23: an
// amount sent as a string, refused as "cannot unmarshal string into Go struct
// field Operation.operations.amount of type profile.Amount").
func TestAWrongKindOfValueSaysTheFieldAndWhatItTakes(t *testing.T) {
	raw := `{"v":"kiff.profile.v1","vendor":"Notion","transport":"mcp","pin":{"kind":"none"},"source":"drafted","test_proven":false,"operations":[{"tool":"create_refund","title":"Refund","kind":"write","amount":"amount"}]}`
	_, err := Parse([]byte(raw))
	if err == nil || !strings.Contains(err.Error(), "operations.amount is an object, not string") || strings.Contains(err.Error(), "Go struct") {
		t.Fatalf("%v", err)
	}
}
