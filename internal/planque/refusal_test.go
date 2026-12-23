package planque

import (
	"fmt"
	"strings"
	"testing"
)

// A refused connection request answers, beside its words, a code and the
// tool and field at fault, so Coach can say in plain words what to change.
func TestARefusalCarriesItsCodeAndField(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	e.enrol()
	refund := func(extra map[string]any) []map[string]any {
		tool := map[string]any{"tool": "createRefund", "name": "create_refund", "title": "Refund a charge"}
		for k, x := range extra {
			tool[k] = x
		}
		return []map[string]any{tool}
	}
	for name, c := range map[string]struct {
		tools []map[string]any
		extra map[string]any
		want  map[string]string
		words string
	}{
		"a pin that isn't a dotted path": {
			tools: refund(map[string]any{"fixed_arguments": map[string]any{"post author": "x"}}),
			want:  map[string]string{"code": "pin_shape", "tool": "create_refund", "field": "post author", "want": "dotted path → JSON value"},
			words: `create_refund: fixed argument "post author" isn't a dotted path`,
		},
		"a pin the operation doesn't take": {
			tools: refund(map[string]any{"fixed_arguments": map[string]any{"account": "a_1"}, "arguments": map[string]any{"charge": map[string]any{"path": "charge", "type": "string"}}}),
			want:  map[string]string{"code": "pin_unknown", "tool": "create_refund", "field": "account", "want": "amount, charge"},
			words: "fixed argument account isn't one of createRefund's arguments (amount, charge)",
		},
		"a narrowed tool without a required argument": {
			tools: refund(map[string]any{"arguments": map[string]any{"amount": map[string]any{"path": "amount", "type": "integer"}}}),
			want:  map[string]string{"code": "required_argument", "tool": "create_refund", "field": "charge"},
			words: "createRefund requires charge",
		},
		"no agent": {
			tools: refund(nil),
			extra: map[string]any{"agent": " "},
			want:  map[string]string{"code": "agent_required", "field": "agent"},
			words: "agent is required",
		},
	} {
		st, out := e.askAPIGrant(v, c.tools, c.extra)
		if st != 400 {
			t.Errorf("%s: %d %v", name, st, out)
			continue
		}
		for k, w := range c.want {
			if out[k] != w {
				t.Errorf("%s: %s is %v, want %q (%v)", name, k, out[k], w, out)
			}
		}
		if _, named := out["tool"]; c.want["tool"] == "" && named {
			t.Errorf("%s: names a tool: %v", name, out)
		}
		if words, _ := out["error"].(string); !strings.Contains(words, c.words) {
			t.Errorf("%s: words %q, want %q", name, words, c.words)
		}
	}
	if c := e.kiff.Connections(tenant); len(c) != 0 {
		t.Fatalf("a refused request reached KIFF: %+v", c)
	}
}

// A plumber's payment was drafted three times, and refused three times, each for one thing. A refused request says
// everything that's wrong with it at once: what planque sees by itself, and what the app's own description says.
func TestARefusalNamesEveryFaultAtOnce(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	e.enrol()
	st, out := e.askAPIGrant(v, []map[string]any{
		{"tool": "createRefund", "name": "create_refund", "fixed_arguments": map[string]any{"account": "a_1"},
			"arguments": map[string]any{"amount": map[string]any{"path": "amount", "type": "money"}}},
		{"tool": "makeCoffee", "name": "make_coffee", "title": "Make coffee"},
	}, nil)
	if st != 400 || out["code"] == nil {
		t.Fatalf("%d %v", st, out)
	}
	codes := []string{fmt.Sprint(out["code"])}
	also, _ := out["also"].([]any)
	for _, a := range also {
		m, _ := a.(map[string]any)
		if m["code"] != nil {
			codes = append(codes, fmt.Sprint(m["code"]))
		}
		// An agent may read the words alone: they say every fault too.
		if words := strings.TrimSuffix(fmt.Sprint(m["error"]), "."); !strings.Contains(fmt.Sprint(out["error"]), words) {
			t.Errorf("the words leave out %q: %v", words, out["error"])
		}
	}
	for _, want := range []string{refArgumentType, refPinUnknown, refRequiredArgument, refNoOperation} {
		if !strings.Contains(" "+strings.Join(codes, " ")+" ", " "+want+" ") {
			t.Errorf("%s isn't said: %v", want, codes)
		}
	}
	if !strings.Contains(fmt.Sprint(out["error"]), "needs a title") {
		t.Errorf("the missing title isn't said: %v", out["error"])
	}
	if c := e.kiff.Connections(tenant); len(c) != 0 {
		t.Fatalf("a refused request reached KIFF: %+v", c)
	}
}

// One fault is answered as it always was, none is nil, and an answer too long for an agent to be shown whole says how many
// it leaves out, instead of being cut in silence.
func TestFaultsAreOneAnswer(t *testing.T) {
	if (faults{nil, nil}).refusal() != nil {
		t.Error("no fault is a refusal")
	}
	one := &toolRefusal{Code: refToolTwice, Msg: "tool a is asked for twice"}
	if r := (faults{nil, one}).refusal(); r.Msg != one.Msg || r.Also != nil {
		t.Errorf("one fault: %+v", r)
	}
	inner := faults{one, inWords("add a title")}.refusal()
	all := faults{inner, inWords("name an agent.")}.refusal()
	if want := "tool a is asked for twice. Also put right, in the same request: (2) add a title. (3) name an agent."; all.Msg != want || len(all.Also) != 2 || all.Code != refToolTwice {
		t.Errorf("%+v, want %q", all, want)
	}
	if one.Msg != "tool a is asked for twice" {
		t.Errorf("a fault was changed by what it was put with: %q", one.Msg)
	}
	var many faults
	for range 100 {
		many.add(inWords(strings.Repeat("x", 1000)))
	}
	if r := many.refusal(); len(r.Msg) > maxFaultWords+100 || !strings.HasSuffix(r.Msg, fmt.Sprintf(" and %d more.", 99-len(r.Also))) {
		t.Errorf("%d bytes, %d also, ends %q", len(r.Msg), len(r.Also), r.Msg[len(r.Msg)-40:])
	}
}
