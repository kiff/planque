package browserworker

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// The worker's page read takes the field kinds of tafs' vectors/page-look.json
// (internal/browser/testdata), in real Chromium: every field row is drawn on
// one page with a value, and a row the vector calls secret comes back as that
// kind, masked, with no value; any other row comes back with its value. A
// row that was a password (was_password) is drawn as one and switched to
// text by the page's own script before any read, as a show-password toggle
// does: it stays a password. A row's label is a <label> around its field.
func TestTheReadTakesThePageLookKindsAndNeverReadsAShownPassword(t *testing.T) {
	raw, err := os.ReadFile("../browser/testdata/page-look.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Fields []struct {
			Name   string            `json:"name"`
			Attrs  map[string]string `json:"attrs"`
			Expect struct {
				Kind string `json:"kind"`
			} `json:"expect"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><title>Fields</title></head><body><form>")
	for i, f := range v.Fields {
		b.WriteString("<p>")
		if l, ok := f.Attrs["label"]; ok {
			fmt.Fprintf(&b, "<label>%s ", html.EscapeString(l))
		}
		b.WriteString("<input")
		typ := f.Attrs["type"]
		if f.Attrs["was_password"] == "true" {
			typ = "password"
			b.WriteString(" data-toggle")
		}
		for k, val := range f.Attrs {
			if k == "type" || k == "was_password" || k == "label" {
				continue
			}
			fmt.Fprintf(&b, ` %s="%s"`, k, html.EscapeString(val))
		}
		fmt.Fprintf(&b, ` type="%s" data-row="%d" value="row-%d-value">`, html.EscapeString(typ), i, i)
		if _, ok := f.Attrs["label"]; ok {
			b.WriteString("</label>")
		}
		b.WriteString("</p>")
	}
	b.WriteString(`</form><script>for (const el of document.querySelectorAll("[data-toggle]")) el.type = "text";</script></body></html>`)
	page := b.String()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, page)
	}))
	defer srv.Close()

	w := worker(t)
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Fields) != len(v.Fields) {
		t.Fatalf("%d fields read, %d rows", len(p.Fields), len(v.Fields))
	}
	secret := map[string]bool{"password": true, "card": true, "code": true}
	for i, f := range v.Fields {
		got := p.Fields[i]
		value := fmt.Sprintf("row-%d-value", i)
		switch {
		case f.Expect.Kind != "":
			if got.Kind != f.Expect.Kind || !got.Masked || got.Value != "" || !got.Filled {
				t.Errorf("%s: kind %q masked %v value %q filled %v, want %s, masked, no value", f.Name, got.Kind, got.Masked, got.Value, got.Filled, f.Expect.Kind)
			}
		case secret[got.Kind] || got.Masked:
			t.Errorf("%s: read as %s, want no secret kind", f.Name, got.Kind)
		case got.Kind != "checkbox" && got.Kind != "number" && got.Value != value:
			t.Errorf("%s: value %q, want %q", f.Name, got.Value, value)
		}
	}
	// Nothing anywhere in the read holds a secret row's value.
	all, _ := json.Marshal(p)
	for i, f := range v.Fields {
		if f.Expect.Kind != "" && strings.Contains(string(all), fmt.Sprintf("row-%d-value", i)) {
			t.Errorf("%s: its value is in the read", f.Name)
		}
	}
}

//go:embed page.js
var pageJSForTest string

// Both page reads hold the vector's kinds word for word: the password, card
// and code names, the word and phrase lists, and the split, run in Chromium on every
// row of the vector's words.
func TestBothReadsHoldThePageLookKindsWordForWord(t *testing.T) {
	raw, err := os.ReadFile("../browser/testdata/page-look.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Kinds  map[string]json.RawMessage `json:"kinds"`
		Labels json.RawMessage            `json:"labels"`
		Words  []struct {
			Name  string `json:"name"`
			Words string `json:"words"`
		} `json:"words"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	pattern := func(k string) string {
		var s string
		_ = json.Unmarshal(v.Kinds[k], &s)
		return "/" + s + "/i"
	}
	names := make([]string, len(v.Words))
	for i, w := range v.Words {
		names[i] = w.Name
	}
	tt := newTreeTab(t)
	tt.load(t, "https://shop.example/", "<p>Words</p>")
	for script, src := range map[string]string{"tree.js": treeJSForTest, "page.js": pageJSForTest} {
		for _, k := range []string{"password_names", "card_names", "code_names"} {
			if !strings.Contains(src, pattern(k)) {
				t.Errorf("%s doesn't hold kinds.%s as %s", script, k, pattern(k))
			}
		}
		from := strings.Index(src, "  const PASSWORD_NAMES")
		to := strings.Index(src, "  const typable")
		if from < 0 || to < from {
			t.Fatalf("%s: no kinds block", script)
		}
		in, _ := json.Marshal(names)
		got := tt.eval(t, "(() => {"+src[from:to]+"; return {words: "+string(in)+".map(nameWords), password: PASSWORD_WORDS, phrases: PASSWORD_PHRASES, labels: {most: LABELS_MOST, chars: LABEL_CHARS}, card: CARD_WORDS, code: CODE_WORDS}; })()")
		var out struct {
			Words    []string        `json:"words"`
			Password json.RawMessage `json:"password"`
			Phrases  json.RawMessage `json:"phrases"`
			Labels   json.RawMessage `json:"labels"`
			Card     json.RawMessage `json:"card"`
			Code     json.RawMessage `json:"code"`
		}
		if err := json.Unmarshal(got, &out); err != nil {
			t.Fatal(err)
		}
		for i, w := range v.Words {
			if i >= len(out.Words) || out.Words[i] != w.Words {
				t.Errorf("%s: words of %q: %q, want %q", script, w.Name, out.Words, w.Words)
			}
		}
		var gotL, wantL struct{ Most, Chars int }
		if json.Unmarshal(out.Labels, &gotL) != nil || json.Unmarshal(v.Labels, &wantL) != nil || gotL != wantL {
			t.Errorf("%s: labels %s, the vector's %s", script, out.Labels, v.Labels)
		}
		for k, got := range map[string]json.RawMessage{"password_words": out.Password, "password_phrases": out.Phrases, "card_words": out.Card, "code_words": out.Code} {
			var a, b []string
			_ = json.Unmarshal(got, &a)
			_ = json.Unmarshal(v.Kinds[k], &b)
			if strings.Join(a, "|") != strings.Join(b, "|") {
				t.Errorf("%s: kinds.%s is %q, the vector's %q", script, k, a, b)
			}
		}
	}
}
