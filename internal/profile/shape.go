package profile

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// Shape is the profile that goes with a request's tools, for whoever drafts one: known's fields as they stand, and each
// other field with what it holds, between < and >. It's made from the types above: a field's says tag is what it holds, and
// its when tag marks one that only some operations carry, and says which. A field with neither, and none in known, is no
// drafter's to send. tools are the operations' names, one for each.
func Shape(known Profile, tools []string) string {
	known.V, known.Source = Version, "drafted"
	op := reflect.ValueOf(Operation{})
	s := shapeOf(reflect.ValueOf(known), false)
	s = s[:len(s)-1] + `,"operations":[` + shapeOf(op, false) + `]}`
	if len(tools) > 0 {
		s += " with one operation for each tool: " + strings.Join(tools, ", ")
	}
	var some []string
	for i := range op.NumField() {
		if f := op.Type().Field(i); f.Tag.Get("when") != "" {
			some = append(some, f.Tag.Get("when")+`: "`+fieldName(f)+`":`+holds(f, op.Field(i)))
		}
	}
	return s + ". An operation also carries, only where it's so, " + strings.Join(some, "; ")
}

// shapeOf is the object v, by its fields: those with a when tag alone where some, and else those without.
func shapeOf(v reflect.Value, some bool) string {
	var fields []string
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if (f.Tag.Get("when") != "") != some {
			continue
		}
		said := f.Tag.Get("says") != ""
		if v.Field(i).IsZero() && !said && (strings.Contains(f.Tag.Get("json"), "omitempty") || f.Type.Kind() == reflect.Slice) {
			continue
		}
		fields = append(fields, `"`+fieldName(f)+`":`+holds(f, v.Field(i)))
	}
	return "{" + strings.Join(fields, ",") + "}"
}

// holds is what field f holds: v where it's known, else its says tag in the field's own kind.
func holds(f reflect.StructField, v reflect.Value) string {
	says, t := "<"+f.Tag.Get("says")+">", f.Type
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case !v.IsZero() || says == "<>" && t.Kind() != reflect.Struct:
		b, err := json.Marshal(v.Interface())
		if err != nil {
			return says
		}
		return string(b)
	case t.Kind() == reflect.Struct:
		return shapeOf(reflect.New(t).Elem(), false)
	case t.Kind() == reflect.String:
		return `"` + says + `"`
	case t.Kind() == reflect.Bool && says == "<true>":
		return "true"
	case t.Kind() == reflect.Slice:
		return `["` + says + `"]`
	case t.Kind() == reflect.Map:
		return `{"` + strings.Replace(says, ": ", `>":"<`, 1) + `"}`
	}
	return says
}

func fieldName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	return name
}

// Faults is everything that keeps raw from being read as a profile, and none where Parse takes it. Parse names the first
// alone: who drafted it puts one right, is refused for the next, and the person waits.
func Faults(raw []byte) []error {
	_, first := Parse(raw)
	if first == nil {
		return nil
	}
	var v any
	if len(raw) > MaxBytes || json.Unmarshal(raw, &v) != nil {
		return []error{first}
	}
	var r read
	r.object(v, reflect.TypeFor[Profile](), "")
	var all []error
	if len(r.unknown) > 0 {
		all = append(all, errors.New("no such field: "+someOf(r.unknown)))
	}
	for _, k := range r.kinds {
		all = append(all, errors.New(k.says))
	}
	if _, isObject := v.(map[string]any); isObject {
		var p Profile
		_ = json.Unmarshal(raw, &p) // what's of the wrong kind is said already, and the rest is read
		for _, f := range p.faults() {
			if !slices.ContainsFunc(r.kinds, func(k fault) bool { return inside(k.at, f.at) || inside(f.at, k.at) }) {
				all = append(all, errors.New(strings.TrimSuffix(strings.TrimPrefix(f.err.Error(), "profile: "), WholeAmount)))
			}
		}
	}
	if len(all) == 0 {
		return []error{first}
	}
	return all
}

// read is what's wrong with a profile's fields, before what they hold is.
type read struct {
	unknown []string
	kinds   []fault
}

// fault is one thing wrong, and the field it's in, from the profile's own: "pin", "operations[refund].amount.scale".
type fault struct {
	at, says string
	err      error
}

// inside says the field at is the field of, or one in it.
func inside(at, of string) bool { return at == of || strings.HasPrefix(at, of+".") }

// object is v held against t's fields, as encoding/json reads them: a name in any letter case.
func (r *read) object(v any, t reflect.Type, at string) {
	o, ok := v.(map[string]any)
	if !ok {
		r.kinds = append(r.kinds, fault{at: at, says: cmp.Or(at, "a profile") + " is an object"})
		return
	}
	names := make([]string, 0, len(o))
	for name := range o {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		f, ok := t.FieldByNameFunc(func(goName string) bool {
			f, _ := t.FieldByName(goName)
			return strings.EqualFold(fieldName(f), name)
		})
		in := strings.TrimPrefix(at+"."+name, ".")
		if !ok {
			r.unknown = append(r.unknown, in)
			continue
		}
		r.value(o[name], f.Type, in)
	}
}

func (r *read) value(v any, t reflect.Type, at string) {
	if v == nil {
		return // read as nothing said
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	ok := true
	switch t.Kind() {
	case reflect.Struct:
		r.object(v, t, at)
	case reflect.Slice:
		var list []any
		if list, ok = v.([]any); ok {
			for i, one := range list {
				o, _ := one.(map[string]any)
				tool, _ := o["tool"].(string)
				r.value(one, t.Elem(), listed(at, i, tool))
			}
		}
	case reflect.Map:
		var o map[string]any
		if o, ok = v.(map[string]any); ok {
			for name, one := range o {
				r.value(one, t.Elem(), at+"."+name)
			}
		}
	case reflect.String:
		_, ok = v.(string)
	case reflect.Bool:
		_, ok = v.(bool)
	default:
		var n float64
		n, ok = v.(float64)
		ok = ok && n == float64(int(n))
	}
	if !ok {
		r.kinds = append(r.kinds, fault{at: at, says: at + " is " + kindOf(t)})
	}
}

// listed is where the i-th of at stands: an operation by its tool, as who sent it knows it, and what names none by its place.
func listed(at string, i int, tool string) string {
	if tool == "" {
		return fmt.Sprintf("%s[%d]", at, i)
	}
	return fmt.Sprintf("%s[%.60s]", at, tool)
}

// maxNamed bounds the unknown fields one answer names, and how much of each: they're whatever was sent.
const maxNamed = 20

func someOf(names []string) string {
	said := make([]string, 0, maxNamed)
	for _, n := range names[:min(len(names), maxNamed)] {
		said = append(said, fmt.Sprintf("%.60q", n))
	}
	s := strings.Join(said, ", ")
	if more := len(names) - len(said); more > 0 {
		s += fmt.Sprintf(" and %d more", more)
	}
	return s
}
