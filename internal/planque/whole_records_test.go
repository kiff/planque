package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// aPage is a list as a shop's payments come: n records of about 2.5 KB each, with what the app says beside them.
func aPage(n int) string {
	var records []string
	for i := range n {
		records = append(records, fmt.Sprintf(`{"id":"ch_%04d","amount":%d,"currency":"eur","note":%q}`, i, 100+i, strings.Repeat("é", 1300)))
	}
	return `{"object":"list","data":[` + strings.Join(records, ",") + `],"has_more":true,"url":"/v1/charges"}`
}

// Invariant: whoever reads an app's long answer next can read it: it ends at a whole record, keeps what the app says beside its
// list, and says how many are missing and how to go on. An answer that fits comes as the app gave it
// Category: a wrong result
// Attack: a page of a hundred payments, one of six hundred, and one longer than a call reads at all
// Refused: a record cut in two, a sum of a part that reads as the whole, and a list under its own name that isn't whole
func TestALongAnswerEndsAtAWholeRecord(t *testing.T) {
	v := newRESTVendor(t)
	v.lists = map[string]string{"100": aPage(100), "600": aPage(600), "2000": aPage(2000),
		"5000": `{"object":"list","data":[` + strings.Repeat(`{"id":"cs_1","client_secret":"cs_1_secret_`+strings.Repeat("a", 5000)+`"},`, 1000) + `{"id":"last"}],"has_more":true}`}
	e := newEnv(t)
	e.connectAPI(v)
	list := func(limit int) string {
		res, err := e.kiff.Call(context.Background(), "k_taf", "list_charges", map[string]any{"limit": limit})
		if err != nil || res.Decision != "allowed" {
			t.Fatalf("limit %d: %+v %v", limit, res, err)
		}
		text, bad := resultText(t, res.Result)
		if bad {
			t.Fatalf("limit %d is an error: %.200s", limit, text)
		}
		if len(text) > maxAnswerText {
			t.Fatalf("limit %d: %d bytes left", limit, len(text))
		}
		return text
	}

	if len(v.lists["100"]) < 256<<10-10_000 {
		t.Fatalf("a page of a hundred is %d bytes: too short to try the old bound", len(v.lists["100"]))
	}
	if got := list(100); got != v.lists["100"] {
		t.Fatalf("a page of a hundred came changed: %d bytes of %d", len(got), len(v.lists["100"]))
	}

	got := list(600)
	var part struct {
		Note    string `json:"not_the_whole_answer"`
		HasMore bool   `json:"has_more"`
		URL     string `json:"url"`
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(got), &part) != nil || json.Unmarshal([]byte(got), &fields) != nil {
		t.Fatalf("six hundred: what came can't be read: %.200s … %s", got, got[len(got)-80:])
	}
	if _, whole := fields["data"]; whole || !part.HasMore || part.URL != "/v1/charges" || len(got) > maxAnswerText {
		t.Fatalf("six hundred: its own name kept %v, has_more %v, url %q, %d bytes", whole, part.HasMore, part.URL, len(got))
	}
	n := 0
	for name, raw := range fields {
		if !strings.HasPrefix(name, "data (the first ") {
			continue
		}
		var records []struct{ ID, Note string }
		if json.Unmarshal(raw, &records) != nil {
			t.Fatal("six hundred: its records can't be read")
		}
		n = len(records)
		if name != fmt.Sprintf("data (the first %d of 600)", n) {
			t.Errorf("%d records stand under %q", n, name)
		}
		if last := records[n-1]; last.ID != fmt.Sprintf("ch_%04d", n-1) || utf8.RuneCountInString(last.Note) != 1300 {
			t.Errorf("the last record isn't whole: %s", last.ID)
		}
	}
	if n < 350 || n >= 600 {
		t.Fatalf("six hundred: %d came", n)
	}
	for _, says := range []string{fmt.Sprintf("the first %d of the 600 records", n), fmt.Sprintf("the other %d are missing", 600-n),
		"starts after all 600", "go on after the last one here", fmt.Sprintf("at most %d at a time", n)} {
		if !strings.Contains(part.Note, says) {
			t.Errorf("the note doesn't say %q: %s", says, part.Note)
		}
	}
	if !strings.HasPrefix(got, `{"not_the_whole_answer":`) {
		t.Errorf("the note doesn't come first: %.80s", got)
	}

	// More came than a call reads: how many isn't known, and isn't said.
	got = list(2000)
	fields = nil
	if json.Unmarshal([]byte(got), &fields) != nil || len(got) > maxAnswerText || len(fields) != 3 {
		t.Fatalf("one longer than a call reads: %d bytes, %d fields: %.200s", len(got), len(fields), got)
	}
	var records []struct{ ID, Note string }
	part.Note = ""
	_ = json.Unmarshal([]byte(got), &part)
	_ = json.Unmarshal(fields[fmt.Sprintf("data (the first %d, and more came)", n)], &records)
	if len(records) != n || records[n-1].ID != fmt.Sprintf("ch_%04d", n-1) || utf8.RuneCountInString(records[n-1].Note) != 1300 {
		t.Fatalf("one longer than a call reads: %d records, want %d whole ones: %.200s", len(records), n, got)
	}
	if !strings.Contains(part.Note, "too long to read to its end") || strings.Contains(part.Note, " of the ") || strings.Contains(part.Note, "next page") {
		t.Errorf("one longer than a call reads: the note says %q", part.Note)
	}

	// Most of it is what planque never hands over, so what's left would fit: it still says that more came.
	got = list(5000)
	if len(got) > maxAnswerText || strings.Contains(got, "aaaa") || !strings.Contains(got, `"not_the_whole_answer":`) || !json.Valid([]byte(got)) {
		t.Errorf("one longer than a call reads, and short once it's cleared: %d bytes: %.300s", len(got), got)
	}
}

// Invariant: the shape of an answer alone decides where it ends, whatever the app and wherever its list stands
// Category: a wrong result
// Attack: a list that is the whole answer, one deep in it, two lists, no list, one record longer than all that fits, and a text
// Refused: an answer longer than what fits, one that can't be read any more, and one that doesn't say it's a part
func TestAnAnswerIsShortenedByItsShapeAlone(t *testing.T) {
	list := func(n int) string {
		return "[" + strings.TrimSuffix(strings.Repeat(`{"k":"0123456789"},`, n), ",") + "]"
	}
	const max = 2000
	for what, c := range map[string]struct {
		said, has string
		words     bool // it ends as a text, and no longer as JSON
	}{
		"the whole answer is a list": {list(500), `"the first `, false},
		"deep, and what's beside it": {`{"ok":true,"data":{"page":{"items":` + list(500) + `,"next":"tok_2"}},"after":1}`, `"next":"tok_2"}},"after":1}`, false},
		"two lists, the longer one":  {`{"tags":["a","b"],"rows":` + list(500) + `}`, `"tags":["a","b"],"rows (the first `, false},
		"a list in its own records":  {`{"rows":[` + strings.TrimSuffix(strings.Repeat(`{"of":[1,2,3]},`, 500), ",") + `]}`, `{"of":[1,2,3]}]}`, false},
		"no list":                    {`{"text":"` + strings.Repeat("é", 5000) + `"}`, "", true},
		"one record too long":        {`{"rows":[{"k":"` + strings.Repeat("x", 5000) + `"},{"k":1}]}`, "", true},
		"lines":                      {strings.Repeat("a line of words\n", 500), "a line of words\n(This isn't all", true},
		"a text with no lines":       {strings.Repeat("é", 5000), "", true},
	} {
		got := fitting(c.said, max)
		if len(got) > max || !utf8.ValidString(got) || !strings.Contains(got, c.has) {
			t.Errorf("%s: %d bytes, or not whole letters, or without %q: %.300s", what, len(got), c.has, got)
		}
		if c.words {
			if !strings.Contains(got, "This isn't all of it") {
				t.Errorf("%s: doesn't say it's a part: %s", what, got[len(got)-100:])
			}
			continue
		}
		if !json.Valid([]byte(got)) || !strings.Contains(got, `"not_the_whole_answer":`) || strings.Count(got, notWhole) != 1 {
			t.Errorf("%s: it can't be read, or doesn't say once that it's a part: %.300s", what, got)
		}
		if len(got) < max/2 {
			t.Errorf("%s: only %d bytes of the %d that fit", what, len(got), max)
		}
	}
	for _, whole := range []string{"", "a text", list(3), `{"rows":` + list(50) + `}`} {
		if got := fitting(whole, max); got != whole {
			t.Errorf("one that fits came changed: %.100s", got)
		}
	}
}

// Invariant: JSON that came cut ends at its last whole record, and never in one
// Category: a wrong result
// Attack: a cut at each byte of an answer whose texts hold commas, quotes and brackets, and whose records hold lists
// Refused: a record that isn't whole, a figure cut in two, and an answer that can't be read
func TestJSONThatCameCutEndsAtItsLastWholeRecord(t *testing.T) {
	records := []string{`{"id":1,"amount":1200,"of":[1,2],"note":"a, \" ],[ }, \\"}`, `{"id":2,"amount":3400,"in":{"k":[{"n":1},{"n":2}]}}`, `[5,6]`, `7100`, `"one, two"`}
	for _, c := range []struct{ before, after string }{{`{"ok":true,"data":{"items":[`, `]},"more":true}`}, {`[`, `]`}} {
		whole := c.before + strings.Join(records, ",") + c.after
		starts := len(c.before)
		for cut := range len(whole) {
			want, at := 0, starts
			for _, r := range records[:len(records)-1] {
				if at += len(r) + 1; cut >= at {
					want++
				}
			}
			got := toItsLastRecord([]byte(whole[:cut]))
			if want == 0 {
				if got != nil {
					t.Fatalf("cut at %d, before a record was whole: %s", cut, got)
				}
				continue
			}
			l := longestList(got)
			if !json.Valid(got) || l == nil || len(l.records) != want {
				t.Fatalf("cut at %d: want %d records: %s", cut, want, got)
			}
			for i, r := range l.records {
				if string(r) != records[i] {
					t.Fatalf("cut at %d: record %d is %s", cut, i, r)
				}
			}
		}
	}
	for _, not := range []string{"", "a, b", "no, list ] here } at all,", `{"a":1,"b":2`, `{"rows":[{"k":"x`, `],],],`, `[},`} {
		if got := toItsLastRecord([]byte(not)); got != nil {
			t.Errorf("%q became %s", not, got)
		}
	}
}

// Invariant: each way that an app's answer comes in leaves by the same bound
// Category: a wrong result
// Attack: a long list as the text of an app's own server, and as a managed app's
func TestEachWayOutHasTheSameBound(t *testing.T) {
	long := aPage(600)
	again, err := writeAnswer(toolResult(long, false))
	if err != nil {
		t.Fatal(err)
	}
	for way, res := range map[string]any{
		"as planque words it": toolResult(long, false),
		"with a link out":     again,
		"as a server sends":   map[string]any{"content": []any{map[string]any{"type": "text", "text": long}}, "isError": false},
		"with a file beside":  map[string]any{"content": []any{map[string]string{"type": "text", "text": long}, map[string]any{"type": "resource"}}},
	} {
		raw, _ := json.Marshal(shortened(res, maxAnswerText))
		if text, _ := resultText(t, raw); len(text) > maxAnswerText || !json.Valid([]byte(text)) || !strings.Contains(text, notWhole) {
			t.Errorf("%s: %d bytes: %.100s", way, len(text), text)
		}
	}
}

// What may not be handed over is taken out of an answer before it's shortened, and not after: a link that lets its holder
// act is known by its whole shape, so one that the cut had gone through would pass, but for its last characters.
func TestALinkThatTheCutWouldGoThroughLeavesNothing(t *testing.T) {
	const key = "XXXXYYYYZZZZWWWWXXXXYYYY"
	before := "It posts by https://hooks.slack.com/services/T000/B000/"
	for came := 4; came < len(key); came += 5 {
		fill := strings.Repeat("a", maxAnswerText-len(partOfIt)-came-len(before)-1) + " "
		v := newRESTVendor(t)
		v.lists = map[string]string{"1": fill + before + key + strings.Repeat(" and more", 1000)}
		e := newEnv(t)
		e.connectAPI(v)
		res, err := e.kiff.Call(context.Background(), "k_taf", "list_charges", map[string]any{"limit": 1})
		if err != nil || res.Decision != "allowed" {
			t.Fatalf("%+v %v", res, err)
		}
		text, _ := resultText(t, res.Result)
		if !strings.HasSuffix(text, partOfIt) || len(text) > maxAnswerText {
			t.Fatalf("%d of the key: the answer isn't cut: %d bytes, …%s", came, len(text), text[max(0, len(text)-200):])
		}
		if strings.Contains(text, key[:4]) {
			t.Errorf("%d of the key came: …%s", came, text[len(text)-len(partOfIt)-80:])
		}
	}
}
