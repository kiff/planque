package profile

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// filled is what a drafter puts where the shape says what a field holds: one value for each says tag, so a tag that's new or
// says something else has none here, and fails.
var filled = map[string]string{
	"the tool's name, as it stands in this request's tools": "act",
	"what it does, in a few words, 1 to 80 characters":      "Do the work",
	"read, or write": "write",
	"a write's alone, and left out of a read: sends (a message or an email leaves), writes (it changes a record), none_until_approved (a draft), records_money or moves_money": "EFFECT",
	"single, or batch": "single",
	"the argument that carries its id or address; or give path":                                          "invoice",
	"its dotted path in the arguments; or give arg":                                                      "",
	"what it is, one word: thread, invoice":                                                              "invoice",
	"on a send or a draft alone: true where it can reach people outside the owner's company, else false": "OUTSIDE",
	"argument, path or read":                                                                             "argument",
	"with argument: the argument's name":                                                                 "amount",
	"with path: its dotted path in the arguments":                                                        "",
	"integer_minor (8000 is 80.00) or decimal_string (80.00)":                                            "integer_minor",
	"the currency's decimals: 2 for EUR, 0 for JPY":                                                      "2",
	"its ISO 4217 code: EUR":                                                                             "EUR",
	"a read of this profile":                                                                             "look",
	"that read's argument":                                                                               "id",
	"$args. and an argument of the call":                                                                 "$args.invoice",
	"the value's dotted path in the answer":                                                              "name",
	"where the answer has the amount; or give done_when":                                                 "amount",
	"a dotted path in the answer":                                                                        "status",
	"what stands there once it's done":                                                                   "done",
	"its dotted path in the arguments":                                                                   "metadata.operation",
	"where the answer has the operation's id":                                                            "metadata.operation",
	"in place of the three: the vendor's own words that there's no way to check":                         "",
	"an argument's name":                                                                                 "invoice",
	"its kind of action, lowercase letters and _":                                                        "reminder",
	"refund": "refund",
	"the charge's dotted path in what the amount's read answers": "charge",
	"the event's slug": "render_done",
	"where the call's answer has the id to match":       "id",
	"where the event has the same id":                   "render.id",
	"how long to wait, 60 to 259200 seconds":            "600",
	"what's waited for, in the owner's words, one line": "the document is ready",
}

var holder = regexp.MustCompile(`<[^>]*>`)

func fill(t *testing.T, shape, effect string) string {
	t.Helper()
	s := holder.ReplaceAllStringFunc(shape, func(h string) string {
		v, ok := filled[h[1:len(h)-1]]
		if !ok {
			t.Errorf("nothing to put for %s", h)
		}
		return v
	})
	return strings.NewReplacer("EFFECT", effect, "OUTSIDE", fmt.Sprint(effect == EffectSends)).Replace(s)
}

// What the shape shows, filled in, is taken: the profile with nothing but what each operation carries, and with each field that
// only some do. So nobody is told a form that Parse refuses, and a field that's new has to be said or named as nobody's.
func TestTheShapeShownIsTaken(t *testing.T) {
	shape := Shape(Profile{Vendor: "Desk", Transport: "rest", Pin: Pin{Kind: "none"}}, []string{"act", "look"})
	whole, some, ok := strings.Cut(shape, " with one operation for each tool: act, look. An operation also carries, only where it's so, ")
	if !ok {
		t.Fatal(shape)
	}
	// The read that some of the fields name, in the shape's own form.
	whole = strings.TrimSuffix(whole, "]}")
	head, op, _ := strings.Cut(whole, `"operations":[`)
	taken := func(name, effect, more string) {
		t.Helper()
		look := strings.NewReplacer(`"act"`, `"look"`, `"write"`, `"read"`).Replace(fill(t, op, ""))
		raw := fill(t, head, effect) + `"operations":[` + strings.TrimSuffix(fill(t, op, effect), "}") + more + "}," + look + "]}"
		if _, err := Parse([]byte(raw)); err != nil {
			t.Errorf("%s: %v\n%s", name, err, raw)
		}
		if all := Faults([]byte(raw)); len(all) != 0 {
			t.Errorf("%s: %v", name, all)
		}
	}
	taken("no more than each carries", EffectWrites, "")

	// What each needs beside it, and where two of a field's own stand in each other's place, the one that's left out.
	resource := `,"resource":{"arg":"invoice","noun":"invoice"}`
	with := map[string]struct{ effect, beside, without string }{
		"resource":           {effect: EffectSends},
		"amount":             {effect: EffectRecordsMoney, without: `,"read":{"tool":"look","args":{"id":"$args.invoice"},"path":"name"}`},
		"verify_read":        {effect: EffectWrites, beside: resource, without: `,"amount_path":"amount"`},
		"marker":             {effect: EffectWrites},
		"status_read":        {effect: EffectWrites, beside: resource + `,"marker":{"field":"metadata.operation"}`},
		"required_arguments": {effect: EffectWrites},
		"label_read":         {effect: EffectWrites, beside: resource},
		"claim":              {effect: EffectWrites, beside: resource},
		"ask_each_call":      {effect: EffectWrites},
		"claim_related": {effect: EffectMovesMoney, beside: resource + `,"claim":"refund","amount":{"from":"read","read":{"tool":"look",` +
			`"args":{"id":"$args.invoice"},"path":"amount"},"format":"integer_minor","scale":2,"unit":"EUR"}`},
		"completes": {effect: EffectWrites},
	}
	for f := range reflect.TypeFor[Operation]().Fields() {
		when := f.Tag.Get("when")
		if when == "" {
			continue
		}
		name := fieldName(f)
		w, ok := with[name]
		_, value, said := strings.Cut(some, when+`: "`+name+`":`)
		if !ok || !said {
			t.Errorf("%s isn't shown, or nothing here tries it: %s", name, shape)
			continue
		}
		var one json.RawMessage
		if err := json.NewDecoder(strings.NewReader(fill(t, value, w.effect))).Decode(&one); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		more := `,"` + name + `":` + string(one)
		if w.without != "" && !strings.Contains(more, w.without) {
			t.Errorf("%s doesn't show %s: %s", name, w.without, more)
		}
		taken(name, w.effect, w.beside+strings.Replace(more, w.without, "", 1))
	}
}

// Each of a profile's fields is told to whoever drafts one, or stands here as nobody's to send. A new one with neither would
// be learned by a refusal.
func TestAProfilesFieldIsSaidOrNobodysToSend(t *testing.T) {
	notADraftersOwn := map[string]bool{
		"Profile.v": true, "Profile.pin": true, "Pin.kind": true, "Pin.value": true, "Profile.source": true, "Profile.operations": true, // filled in the shape
		"Profile.test_proven": true, "Profile.catalog_entry": true, "Operation.no_effect": true, "Operation.record_url": true, "Operation.case": true, // a reviewed profile's
		"Resource.only": true, "Amount.unit_read": true, "Operation.card_may_buy": true, // planque's own, or refused of a drafter
	}
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(s reflect.Type) {
		for s.Kind() == reflect.Pointer || s.Kind() == reflect.Slice {
			s = s.Elem()
		}
		if s.Kind() != reflect.Struct || seen[s] {
			return
		}
		seen[s] = true
		for f := range s.Fields() {
			at := s.Name() + "." + fieldName(f)
			if notADraftersOwn[at] {
				if f.Name != "Operations" && f.Name != "Pin" {
					continue
				}
			} else if f.Tag.Get("says") == "" && f.Tag.Get("when") == "" {
				t.Errorf("%s has no says and no when", at)
			}
			walk(f.Type)
		}
	}
	walk(reflect.TypeFor[Profile]())
}

func TestFaultsNamesEachAtOnce(t *testing.T) {
	for _, c := range []struct {
		name, raw string
		want      []string
	}{
		{"fields of a guess", `{"schema":"1","version":2,"app":"desk","operations":[{"tool":"act","slug":"ACT","title":7,"kind":"write"}]}`, []string{
			`no such field: "app", "operations[act].slug", "schema", "version"`, "operations[act].title is a string", "vendor", "transport", "pin", "source", "effect"}},
		{"one operation's own", `{"v":"kiff.profile.v1","vendor":"Desk","transport":"rest","pin":{"kind":"none"},"source":"drafted","test_proven":false,"operations":[
			{"tool":"act","kind":"write","effect":"moves_money","shape":"one","amount":{"from":"args","format":"cents","scale":2},"resource":{"noun":"invoice"},"completes":{"timeout_s":"ten"}},
			{"tool":"look up","title":"Look","kind":"look"}]}`, []string{
			"act: title ", "act: shape ", "amount.from ", "amount.format ", "amount gives its unit", "resource names its arg", "completes.timeout_s is a whole number",
			"completes.event ", "completes.words ", `tool "look up"`, "operation look up: kind "}},
		{"no object", `"x"`, []string{"a profile is an object"}},
		{"nothing", `null`, []string{"a profile is an object"}},
		{"broken", `{`, []string{"unexpected EOF"}},
	} {
		all := Faults([]byte(c.raw))
		said := fmt.Sprint(all)
		for _, w := range c.want {
			if !strings.Contains(said, w) {
				t.Errorf("%s: %q isn't said: %s", c.name, w, said)
			}
		}
		for _, once := range []string{"title is a string", "act].title", "completes.timeout_s", WholeAmount} {
			if strings.Count(said, once) > 1 {
				t.Errorf("%s: %q is said twice: %s", c.name, once, said)
			}
		}
	}
	// What was sent is named to a bound, however much there is of it.
	many := map[string]any{}
	for i := range 400 {
		many[fmt.Sprintf("%03d%s", i, strings.Repeat("x", 200))] = 1
	}
	raw, _ := json.Marshal(many)
	if said := fmt.Sprint(Faults(raw)); len(said) > 3000 || !strings.Contains(said, "and 380 more") {
		t.Errorf("%d bytes: %.300s", len(said), said)
	}
}
