package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/kiff/cloud/contract"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/permit"
)

// toolPins are the values planque sets in a tool's vendor body after the
// permit, as KIFF's gateway registers them (vendor_pins) to sign into each
// permit: the account a Stripe tool acts
// in (callAccount), and a profile's marker (profileMarker), whose value is
// the permit's op. They're read from the same steps the relay runs, on empty
// arguments, so what's registered is exactly what the relay sets. And each
// value the grant fixes in the body (t.Fixed), as the JSON it is, fixed: true,
// but those KIFF holds already as the tool's fixed arguments (kiffFixed): a
// coupon's percent_off 50 is signed into the permit and said with a held call,
// and never added after KIFF decides without KIFF knowing it.
func toolPins(g *Grant, t GrantedTool) []kiff.Pin {
	var pins []kiff.Pin
	if held, _, _, why := callAccount(g, t.Tool, json.RawMessage(`{}`)); why == "" && !bytes.Equal(bytes.TrimSpace(held), []byte(`{}`)) {
		var set map[string]any
		if json.Unmarshal(held, &set) == nil {
			if acct, ok := set[stripeContext].(string); ok {
				pins = append(pins, kiff.Pin{Path: stripeContext, Value: acct})
			}
		}
	}
	if op, ok := profileOperation(activeProfile(g), t.Name); ok && op.Marker != nil {
		pins = append(pins, kiff.Pin{Path: op.Marker.Field, Marker: true})
	}
	told := t.kiffHeldPaths()
	for _, path := range slices.Sorted(maps.Keys(t.Fixed)) {
		// A value fixed at null is no figure to sign, and KIFF takes none (any JSON value but null).
		if held := told[path]; held || nullJSON(t.Fixed[path]) || slices.ContainsFunc(pins, func(p kiff.Pin) bool { return p.Path == path }) {
			continue
		}
		var v bytes.Buffer
		if json.Compact(&v, t.Fixed[path]) != nil {
			v.Reset()
			v.Write(t.Fixed[path])
		}
		pins = append(pins, kiff.Pin{Path: path, Value: json.RawMessage(v.Bytes()), Fixed: true})
	}
	return pins
}

// nullJSON says whether v is JSON's null.
func nullJSON(v json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(v), []byte("null")) }

// fixedPins are the values a request fixes, as KIFF is sent them to sign (toolPins), each at most: those it holds as the
// tool's fixed arguments are among them, so what they take is never less than what goes. Before them stands room for the two
// pins planque sets itself (an account a call acts in, and a profile's marker), each at the longest KIFF takes, since KIFF
// holds all of a tool's pins to its bounds together.
func fixedPins(fixed map[string]json.RawMessage) []contract.Pin {
	pins := []contract.Pin{
		{Path: "planque_account_room", Value: strings.Repeat("a", contract.MaxPinValueSize)},
		{Path: strings.Repeat("m", 63) + "." + strings.Repeat("m", 63), Marker: true},
	}
	for _, path := range slices.Sorted(maps.Keys(fixed)) {
		if nullJSON(fixed[path]) {
			continue
		}
		var v any
		dec := json.NewDecoder(bytes.NewReader(fixed[path]))
		dec.UseNumber()
		if dec.Decode(&v) != nil {
			continue
		}
		pins = append(pins, contract.Pin{Path: path, Value: v, Fixed: true})
	}
	return pins
}

// pinKey is a pin's value as one text to compare by: a text byte for byte, a yes or no, a number by its exact decimal
// value (50 and 50.0 alike, read as json.Number and never through a float), and a list or object as its compact JSON with
// its numbers read the same way. ok is false for a value that isn't JSON, which is never the same as anything.
func pinKey(v any) (string, bool) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var w any
	if dec.Decode(&w) != nil {
		return "", false
	}
	return keyOf(w)
}

func keyOf(w any) (string, bool) {
	switch x := w.(type) {
	case string:
		return "s" + x, true
	case bool:
		if x {
			return "b1", true
		}
		return "b0", true
	case json.Number:
		r, ok := new(big.Rat).SetString(string(x))
		if !ok {
			return "", false
		}
		return "n" + r.RatString(), true
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			k, ok := keyOf(e)
			if !ok {
				return "", false
			}
			parts[i] = k
		}
		b, _ := json.Marshal(parts)
		return "l" + string(b), true
	case map[string]any:
		parts := map[string]string{}
		for name, e := range x {
			k, ok := keyOf(e)
			if !ok {
				return "", false
			}
			parts[name] = k
		}
		b, _ := json.Marshal(parts)
		return "o" + string(b), true
	case nil:
		return "z", true
	}
	return "", false
}

// samePin says a and b are one value, as pinKey compares them.
func samePin(a, b any) bool {
	ka, oka := pinKey(a)
	kb, okb := pinKey(b)
	return oka && okb && ka == kb
}

// sentBody is a vendor body as pins are read in it, its numbers as json.Number.
func sentBody(body json.RawMessage) map[string]any {
	var sent map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	_ = dec.Decode(&sent)
	return sent
}

// fixedPinRefusal is why a call is refused, for every account, where a value the grant fixes (a pin with fixed: true) was
// signed by KIFF at another value, isn't signed though KIFF took the tool's pins (taken: KIFF then signs each into every
// permit, so one missing is a real mismatch), or the body about to be sent doesn't carry what KIFF signed: what its person
// was shown and KIFF permitted would then not be what goes out. A fixed value KIFF was never told (not yet, or it refused
// the tool's pins) goes as before, logged (logPinDiffs): never refused for what planque itself hasn't told. taken is asked
// only where a fixed value is unsigned. Paths only, never a value. "" when the tool fixes nothing, or every fixed one holds.
func fixedPinRefusal(want []kiff.Pin, p permit.Permit, body json.RawMessage, taken func() bool) string {
	sent := sentBody(body)
	var out []string
	for _, w := range want {
		if !w.Fixed {
			continue
		}
		signed, ok := p.Pins[w.Path]
		if !p.PinsSigned || !ok {
			if taken() {
				out = append(out, w.Path+": not signed by KIFF")
			}
			continue
		}
		if !samePin(signed, w.Value) {
			out = append(out, w.Path+": signed with another value")
		}
		if got, ok := valueAt(sent, w.Path); !ok || !samePin(got, withOwnPins(signed, w.Path, want, sent)) {
			out = append(out, w.Path+": the body sent doesn't carry the signed value")
		}
	}
	if len(out) == 0 {
		return ""
	}
	slices.Sort(out)
	return "a value the connection fixes doesn't hold (" + strings.Join(out, "; ") + ")"
}

// pinValue reports whether v can be pinned: a permit signs only strings and
// booleans.
func pinValue(v any) bool {
	switch v.(type) {
	case string, bool:
		return true
	}
	return false
}

func mapsKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// pinDiffs compares what planque pins for a tool with what KIFF signed in
// the permit and with the body about to be sent, both ways. Each difference
// is "<path>: <what differs>", never a value. Empty when they agree, or when
// neither side has a pin.
func pinDiffs(want []kiff.Pin, p permit.Permit, body json.RawMessage) []string {
	sent := sentBody(body)
	var out []string
	pinned := map[string]bool{}
	for _, w := range want {
		pinned[w.Path] = true
		expect := w.Value
		if w.Marker {
			expect = p.Op
		}
		signed, ok := p.Pins[w.Path]
		switch {
		case !ok:
			out = append(out, w.Path+": pinned here, not signed")
		case !samePin(signed, expect):
			out = append(out, w.Path+": signed with another value")
		}
		if w.Fixed {
			expect = withOwnPins(expect, w.Path, want, sent)
		}
		if got, ok := valueAt(sent, w.Path); !ok || !samePin(got, expect) {
			out = append(out, w.Path+": the body sent doesn't carry the pinned value")
		}
	}
	for path := range p.Pins {
		if !pinned[path] {
			out = append(out, path+": signed, not pinned here")
		}
	}
	slices.Sort(out)
	return out
}

// argumentPins is p with only the pins that are argument paths: on a browser
// grant's pay, KIFF also signs the amount it released (checkout_total_minor
// and checkout_currency), which no argument carries and the pay itself checks
// (approvedTotal), so the argument comparison leaves them out.
func argumentPins(g *Grant, tool GrantedTool, p permit.Permit) permit.Permit {
	if g.Request.Kind != KindBrowser || tool.Tool != browsePay || p.Pins == nil {
		return p
	}
	pins := map[string]any{}
	for k, v := range p.Pins {
		if k != PinApprovedMinor && k != PinApprovedCurrency {
			pins[k] = v
		}
	}
	p.Pins = pins
	return p
}

// withOwnPins is v, a value fixed at path, with each pin planque sets itself inside it (a profile's marker, a call's account)
// written in as the body sent carries it: planque sets those after the value is fixed, and checks each by its own pin. So a
// fixed object that planque writes its marker into is compared whole, and anything else added to it still differs.
func withOwnPins(v any, path string, want []kiff.Pin, sent map[string]any) any {
	var inside []kiff.Pin
	for _, q := range want {
		if !q.Fixed && strings.HasPrefix(q.Path, path+".") {
			inside = append(inside, q)
		}
	}
	if len(inside) == 0 {
		return v
	}
	var obj map[string]any
	if raw, err := json.Marshal(v); err != nil || unmarshalNumbers(raw, &obj) != nil || obj == nil {
		return v
	}
	for _, q := range inside {
		if got, ok := valueAt(sent, q.Path); ok {
			setAt(obj, strings.Split(strings.TrimPrefix(q.Path, path+"."), "."), got)
		}
	}
	return obj
}

// unmarshalNumbers reads raw into v with its numbers as they're written.
func unmarshalNumbers(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(v)
}

// setAt sets v at parts in m, making each object on the way that isn't there.
func setAt(m map[string]any, parts []string, v any) {
	for _, part := range parts[:len(parts)-1] {
		next, ok := m[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[part] = next
		}
		m = next
	}
	m[parts[len(parts)-1]] = v
}

// valueAt reads a dotted path of object keys in a JSON object.
func valueAt(m map[string]any, path string) (any, bool) {
	parts := strings.Split(path, ".")
	var cur any = m
	for _, part := range parts {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = obj[part]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// pinRefusal is why a call whose pins don't hold is refused, for an account
// that enforces pins: a tool with pins whose permit carries none signed, or
// any difference pinDiffs finds (pinned here and not signed, signed with
// another value, the body not carrying the pinned value, or signed and not
// pinned here). Paths only, never a value. "" when nothing is pinned on
// either side, or every pin holds.
func pinRefusal(want []kiff.Pin, p permit.Permit, body json.RawMessage) string {
	if len(want) == 0 && len(p.Pins) == 0 {
		return ""
	}
	if !p.PinsSigned {
		return "the tool's pinned values weren't signed by KIFF"
	}
	if d := pinDiffs(want, p, body); len(d) > 0 {
		return "the pinned values don't hold (" + strings.Join(d, "; ") + ")"
	}
	return ""
}

// enforcesPins reports whether tenant's calls are refused on any pin
// difference (EnforcePins; "*" is every account).
func (s *Server) enforcesPins(tenant string) bool {
	return s.EnforcePins[tenant] || s.EnforcePins["*"]
}

// logPinDiffs logs, for one call, each difference between what planque pins
// and what KIFF signed (pinDiffs), or that KIFF signed no pins for a tool
// that has some. Paths only, never a value. It decides nothing yet.
func (s *Server) logPinDiffs(ctx context.Context, g *Grant, tool GrantedTool, p permit.Permit, body json.RawMessage) {
	want := toolPins(g, tool)
	if len(want) == 0 && len(p.Pins) == 0 {
		return
	}
	if !p.PinsSigned {
		s.log().InfoContext(ctx, "pins unsigned", slog.String("grant", g.ID), slog.String("tool", tool.Name))
		return
	}
	for _, d := range pinDiffs(want, p, body) {
		s.log().WarnContext(ctx, "pin differs", slog.String("grant", g.ID), slog.String("tool", tool.Name), slog.String("diff", d))
	}
}
