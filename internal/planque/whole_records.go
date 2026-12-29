package planque

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// maxAnswerText is how long an answer's text may be when it leaves. A page of a hundred records of a busy shop is some 260 KB,
// so it goes whole; KIFF takes 4 MB of an answer, and a text in JSON can be twice as long as it reads.
const maxAnswerText = 1 << 20

// notWhole names the field, first in a shortened answer, that says so.
const notWhole = "not_the_whole_answer"

// partOfIt ends a text that isn't an answer in JSON, where it's cut.
const partOfIt = "\n(This isn't all of it: the answer was too long. Ask for fewer at a time, or with a filter, for what's missing.)"

// shortened is an app's answer with each text of it at most max bytes long. It's the way out's last step (finish), so it holds
// for every way that an app is joined, and what may not be handed over is out of the answer before.
//
// An answer that something was taken out of comes as the JSON it was written to again (withoutLinksIn), and goes on in that
// form. One no longer than max holds no text that is.
func shortened(res any, max int) any {
	if raw, ok := res.(json.RawMessage); ok {
		if len(raw) <= max {
			return res
		}
		v, err := readAnswer(raw)
		if err != nil {
			return res
		}
		out, err := writeAnswer(shortened(v, max))
		if err != nil {
			return res
		}
		return out
	}
	m, ok := res.(map[string]any)
	if !ok {
		return res
	}
	switch blocks := m["content"].(type) {
	case []map[string]string:
		for _, b := range blocks {
			if t, ok := b["text"]; ok {
				b["text"] = fitting(t, max)
			}
		}
	case []any:
		for _, b := range blocks {
			switch b := b.(type) {
			case map[string]string:
				if t, ok := b["text"]; ok {
					b["text"] = fitting(t, max)
				}
			case map[string]any:
				if t, ok := b["text"].(string); ok {
					b["text"] = fitting(t, max)
				}
			}
		}
	}
	return m
}

// fitting is text when it's no longer than max. Of a longer JSON answer it's the longest list's first records, each whole, and
// all that the app says beside that list, still JSON: whoever reads it next reads it as an answer. It says what's missing
// first, and the list isn't left under its own name, so nothing that looks for the whole list takes a part of it for all of it.
// JSON that itself came cut, since more came than is read, ends the same way at the last record that came whole. Any other text
// ends at a whole line where it has lines, and says that it goes on.
func fitting(text string, max int) string {
	if len(text) <= max {
		return text
	}
	raw, cutShort := json.RawMessage(strings.TrimSpace(text)), false
	if !json.Valid(raw) {
		raw, cutShort = toItsLastRecord(raw), true
	}
	if short, ok := firstRecords(raw, max, cutShort); ok {
		return short
	}
	cut := max - len(partOfIt)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	if line := strings.LastIndexByte(text[:cut], '\n'); line > cut/2 {
		cut = line
	}
	return text[:cut] + partOfIt
}

// toItsLastRecord is JSON that came cut, closed after the last record that came whole of a list that isn't inside another. It's
// nothing where no list of it has one.
func toItsLastRecord(raw []byte) json.RawMessage {
	var open []byte // what's still to be closed, outermost first
	var closed json.RawMessage
	lists, quoted := 0, false
	end, still := 0, ""
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '{':
			open = append(open, '}')
		case c == '[':
			open = append(open, ']')
			lists++
		case (c == '}' || c == ']') && len(open) > 0:
			if c == ']' {
				lists--
			}
			open = open[:len(open)-1]
		case c == ',' && lists == 1 && len(open) > 0 && open[len(open)-1] == ']':
			end, still = i, string(open)
		}
	}
	if end > 0 {
		closed = append(append(closed, raw[:end]...), still...)
		slices.Reverse(closed[end:])
	}
	return closed
}

// firstRecords is a JSON answer with as many of its longest list's records as fit max, or false where it isn't JSON, holds no
// list, or not one record fits. cutShort says that more came than was read: how many, and what the app says after them, nobody
// knows.
func firstRecords(raw json.RawMessage, max int, cutShort bool) (string, bool) {
	if !json.Valid(raw) {
		return "", false
	}
	l := longestList(raw)
	if l == nil {
		return "", false
	}
	all := len(l.records)
	with := func(n int) string {
		in := ""
		if l.name != "" {
			in = fmt.Sprintf(" in %q", l.name)
		}
		note, _ := json.Marshal(fmt.Sprintf("The app's answer was too long. This holds the first %d of the %d records%s that came; the other %d are missing here, whatever the app says of more, and its own next page starts after all %d. "+
			"To miss none, go on after the last one here, or ask again for at most %d at a time.", n, all, in, all-n, all, n))
		part := fmt.Sprintf("the first %d of %d", n, all)
		if cutShort {
			note, _ = json.Marshal(fmt.Sprintf("The app's answer was too long to read to its end. This holds the first %d records%s, each whole. More came, and they are missing here, with whatever the app says after them. "+
				"To miss none, go on after the last one here, or ask again for at most %d at a time.", n, in, n))
			part = fmt.Sprintf("the first %d, and more came", n)
		}
		if l.name != "" {
			part = l.name + " (" + part + ")"
		}
		return string(l.put(part, note, l.records[:n]))
	}
	// Each figure is longest where it's all of them, so what fits beside such a note fits beside its own.
	left, n := max-len(with(0))-6*len(fmt.Sprint(all)), 0
	for n < all && left >= len(l.records[n])+1 {
		left -= len(l.records[n]) + 1
		n++
	}
	if n == 0 {
		return "", false
	}
	return with(n), true
}

// aList is a list in an answer: its records, the name it stands under ("" where the answer is that list), and the answer with
// some of them in its place, under another name, and a note first.
type aList struct {
	name    string
	records []json.RawMessage
	size    int
	put     func(name string, note json.RawMessage, records []json.RawMessage) json.RawMessage
}

// longestList is the longest list of an answer that isn't inside another list, or nil.
func longestList(raw json.RawMessage) *aList {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	if raw[0] == '[' {
		l := &aList{size: len(raw)}
		if json.Unmarshal(raw, &l.records) != nil || len(l.records) == 0 {
			return nil
		}
		l.put = func(name string, note json.RawMessage, records []json.RawMessage) json.RawMessage {
			return anObject([]aField{{notWhole, note}, {name, aJSONList(records)}})
		}
		return l
	}
	fields, ok := fieldsOf(raw)
	if !ok {
		return nil
	}
	var longest *aList
	for i, f := range fields {
		l := longestList(f.value)
		if l == nil || longest != nil && l.size <= longest.size {
			continue
		}
		inner, itself := l.put, l.name == "" && bytes.TrimSpace(f.value)[0] == '['
		longest = l
		if itself {
			l.name = f.name
		}
		l.put = func(name string, note json.RawMessage, records []json.RawMessage) json.RawMessage {
			out := append([]aField{}, fields...)
			if itself {
				out[i] = aField{name, aJSONList(records)}
			} else {
				out[i].value = inner(name, nil, records)
			}
			if note != nil {
				out = append([]aField{{notWhole, note}}, out...)
			}
			return anObject(out)
		}
	}
	return longest
}

type aField struct {
	name  string
	value json.RawMessage
}

// fieldsOf is a JSON object's fields in their order, each value as it's written.
func fieldsOf(raw json.RawMessage) ([]aField, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	var out []aField
	for d.More() {
		name, err := d.Token()
		var v json.RawMessage
		if err != nil || d.Decode(&v) != nil {
			return nil, false
		}
		s, _ := name.(string)
		out = append(out, aField{s, v})
	}
	return out, true
}

func anObject(fields []aField) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			b.WriteByte(',')
		}
		name, _ := json.Marshal(f.name)
		b.Write(name)
		b.WriteByte(':')
		b.Write(f.value)
	}
	b.WriteByte('}')
	return b.Bytes()
}

func aJSONList(records []json.RawMessage) json.RawMessage {
	out := []byte{'['}
	for i, r := range records {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, r...)
	}
	return append(out, ']')
}
