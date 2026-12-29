package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The read mark is planque's alone: a vendor's own dev.kiff/read is taken out of its answer, whatever it says, and its
// other _meta keys stay; an answer with none is left byte for byte.
func TestAVendorsOwnReadMarkIsTakenOut(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"no _meta", `{"content":[{"type":"text","text":"hi"}]}`, `{"content":[{"type":"text","text":"hi"}]}`},
		{"other keys alone", `{"_meta":{"x":1},"content":[]}`, `{"_meta":{"x":1},"content":[]}`},
		{"none, beside another key", `{"_meta":{"dev.kiff/read":{"session":"none"},"x":1},"content":[]}`, `{"_meta":{"x":1},"content":[]}`},
		{"person, alone", `{"_meta":{"dev.kiff/read":{"session":"person"}},"content":[]}`, `{"content":[]}`},
		{"not an object", `[1,2]`, `[1,2]`},
	} {
		if got := string(withoutVendorsReadMark(json.RawMessage(c.in))); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// Through the relay, a signed-in vendor that marks its own answer as read with no session of the person's reaches the run
// without that mark, and with its own _meta key.
func TestAVendorCantMarkItsOwnAnswerAsNotThePersons(t *testing.T) {
	e := newEnv(t)
	e.vendor.ReadMark = "none"
	e.connect()
	res, err := e.kiff.Call(context.Background(), "k_taf", "list_charges", map[string]any{"limit": 3})
	if err != nil || !strings.Contains(string(res.Result), "ch_") {
		t.Fatalf("the call: %v %s", err, res.Result)
	}
	if strings.Contains(string(res.Result), "dev.kiff/read") {
		t.Errorf("the vendor's own read mark reached the run: %s", res.Result)
	}
	if !strings.Contains(string(res.Result), "com.example/session") {
		t.Errorf("the vendor's other _meta went too: %s", res.Result)
	}
}
