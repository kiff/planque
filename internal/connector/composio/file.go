package composio

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/egress"
)

// A tool that answers a file answers a link to it: the provider puts the file in its own storage, and the link opens it
// with no sign-in, for whoever holds it. planque fetches the file itself, once, for the call that was allowed, and the
// link goes nowhere. Which field is a file is the tool's own description's word (file_downloadable), for every app.

// maxAnswer is what KIFF's gateway reads of one answer, whole (its limit is 4 MB), with room kept for what's written
// around it. A file goes encoded, beside the answer's own text, so it's the two together that must fit.
const maxAnswer = 4<<20 - 16<<10

// MaxFile is the most a file may weigh, in bytes, with an answer of no length beside it.
const MaxFile = maxAnswer / 4 * 3

// tooBig says so in the size a person reads.
const tooBig = "it's over 3 MB"

// fileWait is how long one fetch may take, whole.
const fileWait = 20 * time.Second

// Files is where the provider keeps the files its tools answer: one host, exact, from planque's own settings. Without it
// nothing is fetched, and an answer is passed on as it came.
type Files struct {
	Host string
	// HTTP fetches; nil is a client that reaches public addresses only and follows no redirect.
	HTTP *http.Client
	// Seen, when set and Host isn't, is told the host a file's link names, and nothing else of it: how the setting is learned.
	Seen func(ctx context.Context, host string)
}

// outside is the one client every fetch goes through: public addresses only.
var outside = sync.OnceValue(func() *http.Client { return egress.Client(fileWait) })

// fetching bounds how many files are read at once, since each is held whole.
var fetching = make(chan struct{}, 8)

func (f Files) client() *http.Client {
	c := f.HTTP
	if c == nil {
		c = outside()
	}
	own := *c
	own.Timeout = fileWait
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &own
}

// address is raw as an address in the provider's storage, or why it isn't one.
func (f Files) address(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Scheme != "https" || u.Opaque != "":
		return nil, errors.New("its address isn't one planque reads")
	case u.Host != f.Host: // the port too, when one is named
		return nil, errors.New("it isn't where the provider keeps files")
	case u.User != nil || u.Fragment != "":
		return nil, errors.New("its address isn't one planque reads")
	}
	return u, nil
}

// fetch reads the file at raw: no header of ours goes with it, and it stops at MaxFile whatever the storage says of its
// size. No error it answers holds the address.
func (f Files) fetch(ctx context.Context, raw string) ([]byte, error) {
	u, err := f.address(raw)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, fileWait)
	defer cancel()
	select {
	case fetching <- struct{}{}:
		defer func() { <-fetching }()
	case <-ctx.Done():
		return nil, errors.New("too many files were being read at once; try again")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("its address isn't one planque reads")
	}
	req.Header.Set("User-Agent", "") // none
	res, err := f.client().Do(req)
	if err != nil {
		return nil, errors.New("it couldn't be fetched")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("it couldn't be fetched (%d)", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, MaxFile+1))
	switch {
	case err != nil:
		return nil, errors.New("it couldn't be fetched whole")
	case len(b) > MaxFile:
		return nil, errors.New(tooBig)
	case len(b) == 0:
		return nil, errors.New("it's empty")
	}
	return b, nil
}

// maxFileDepth is how deep a tool's description is read for its files.
const maxFileDepth = 24

// fileFields are the fields of schema that are one file each, as paths. A file inside a list isn't one (list): a list of
// files is a look at what's there, and each is opened by a call of its own.
func fileFields(schema json.RawMessage) (one [][]string, list bool) {
	var root map[string]any
	if json.Unmarshal(schema, &root) != nil {
		return nil, false
	}
	var walk func(node any, at []string, inList bool, depth int)
	walk = func(node any, at []string, inList bool, depth int) {
		m, ok := node.(map[string]any)
		if !ok || depth > maxFileDepth {
			return
		}
		if m["file_downloadable"] == true {
			if inList {
				list = true
			} else if !hasPath(one, at) {
				one = append(one, at)
			}
			return
		}
		if ref, ok := m["$ref"].(string); ok {
			walk(resolve(root, ref), at, inList, depth+1)
		}
		for _, k := range []string{"anyOf", "oneOf", "allOf"} {
			for _, v := range asList(m[k]) {
				walk(v, at, inList, depth+1)
			}
		}
		if items, ok := m["items"]; ok {
			walk(items, at, true, depth+1)
		}
		if props, ok := m["properties"].(map[string]any); ok {
			for name, v := range props {
				walk(v, append(append([]string(nil), at...), name), inList, depth+1)
			}
		}
	}
	walk(root, nil, false, 0)
	return one, list
}

func hasPath(all [][]string, p []string) bool {
	for _, q := range all {
		if strings.Join(q, "\x00") == strings.Join(p, "\x00") {
			return true
		}
	}
	return false
}

func asList(v any) []any { l, _ := v.([]any); return l }

func resolve(root map[string]any, ref string) any {
	parts, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return nil
	}
	var at any = root
	for _, p := range strings.Split(parts, "/") {
		m, ok := at.(map[string]any)
		if !ok {
			return nil
		}
		at = m[strings.NewReplacer("~1", "/", "~0", "~").Replace(p)]
	}
	return at
}

// takeFile is data with its one file fetched and its link gone. A call that answers more than one file, or a list of
// them, fetches none. The links are gone in every case, wherever the answer repeats them; when that can't be said for
// sure, ok is false and nothing is passed on.
func (f Files) takeFile(ctx context.Context, schema, data json.RawMessage) (out json.RawMessage, file *connector.File, ok bool) {
	paths, list := fileFields(schema)
	if len(paths) == 0 && !list || f.Host == "" && f.Seen == nil {
		return data, nil, true
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil, nil, false
	}
	var found []map[string]any
	for _, p := range paths {
		if m, is := at(v, p).(map[string]any); is {
			if s, _ := m["s3url"].(string); s != "" {
				found = append(found, m)
			}
		}
	}
	if f.Host == "" {
		for _, m := range found {
			if u, err := url.Parse(m["s3url"].(string)); err == nil && u.Host != "" {
				f.Seen(ctx, u.Host)
			}
		}
		return data, nil, true
	}
	said := "not opened: this call answers several files, and each is opened by a call of its own"
	if len(found) == 1 {
		m := found[0]
		link, _ := m["s3url"].(string)
		b, err := f.fetch(ctx, link)
		if err == nil && !slices.Contains(fileKinds, kindOf(b)) {
			err = errors.New("it isn't a kind that can be read: a PDF, a photo, text, Word or Excel is")
		}
		if err == nil {
			name, _ := m["name"].(string)
			file = &connector.File{Name: plainName(name), Type: kindOf(b), Bytes: b}
			said = "given with this answer"
		} else {
			said = "not opened: " + err.Error()
		}
	}
	for _, m := range found {
		m["file"] = said
	}
	names := f.namesStored(found)
	v = without(v, names)
	out, err := json.Marshal(v)
	if err != nil {
		return nil, nil, false
	}
	if file != nil && encodedLen(out, file.Bytes) > maxAnswer {
		// Fetched, but it would be cut on its way: said, never half given.
		file = nil
		for _, m := range found {
			m["file"] = "not opened: with the rest of its answer, " + tooBig
		}
		if out, err = json.Marshal(v); err != nil {
			return nil, nil, false
		}
	}
	return out, file, true
}

// fileKinds are the types a file may be given as.
var fileKinds = []string{"application/pdf", "image/jpeg", "image/png", "image/gif", "image/webp", "text/plain",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"}

// encodedLen is what text and a file take of an answer: the text as a JSON string, the file in base64.
func encodedLen(text, file []byte) int {
	s, _ := json.Marshal(string(text))
	return len(s) + base64.StdEncoding.EncodedLen(len(file))
}

// namesStored says a text names the provider's storage, or a link one of found held: as it is, or as a link carries another.
func (f Files) namesStored(found []map[string]any) func(string) bool {
	gone := []string{strings.ToLower(f.Host)}
	for _, m := range found {
		if s, _ := m["s3url"].(string); s != "" {
			gone = append(gone, strings.ToLower(s))
		}
	}
	return func(s string) bool {
		for range 3 {
			low := strings.ToLower(s)
			if slices.ContainsFunc(gone, func(g string) bool { return strings.Contains(low, g) }) {
				return true
			}
			un, err := url.QueryUnescape(s)
			if err != nil || un == s {
				return false
			}
			s = un
		}
		return false
	}
}

// refused is the answer of a call that was refused, with no file read for it and no link into the storage left: a refusal
// can hold one too. One that can't be read is nothing.
func (f Files) refused(raw json.RawMessage) json.RawMessage {
	if f.Host == "" || len(raw) == 0 {
		return raw
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil
	}
	if s, ok := v.(string); ok {
		v = f.said(s)
	}
	var found []map[string]any
	filesIn(v, &found)
	out, err := json.Marshal(without(v, f.namesStored(found)))
	if err != nil {
		return nil
	}
	return out
}

// filesIn are the objects in v shaped as a file, at any depth.
func filesIn(v any, found *[]map[string]any) {
	switch v := v.(type) {
	case map[string]any:
		if s, _ := v["s3url"].(string); s != "" {
			*found = append(*found, v)
		}
		for _, x := range v {
			filesIn(x, found)
		}
	case []any:
		for _, x := range v {
			filesIn(x, found)
		}
	}
}

// said is a sentence with each word that names the storage left out.
func (f Files) said(s string) string {
	if f.Host == "" {
		return s
	}
	names := f.namesStored(nil)
	words := strings.Fields(s)
	if !slices.ContainsFunc(words, names) {
		return s
	}
	return strings.Join(slices.DeleteFunc(words, names), " ")
}

func at(v any, p []string) any {
	for _, k := range p {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// without is v with every text gone that names says to leave out, at any depth: a field's value, a list's, or a field's name.
func without(v any, names func(string) bool) any {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if s, ok := x.(string); ok && names(s) || names(k) {
				delete(v, k)
				continue
			}
			v[k] = without(x, names)
		}
	case []any:
		kept := v[:0]
		for _, x := range v {
			if s, ok := x.(string); ok && names(s) {
				continue
			}
			kept = append(kept, without(x, names))
		}
		return kept
	}
	return v
}

// kindOf is a file's type from its first bytes, never from what the app says of it. A Word or an Excel file is a zip
// whose parts name it.
func kindOf(b []byte) string {
	head := string(b[:min(len(b), 64)])
	switch {
	case strings.HasPrefix(head, "%PDF-"):
		return "application/pdf"
	case strings.HasPrefix(head, "PK\x03\x04"):
		switch whole := string(b); {
		case strings.Contains(whole, "word/document.xml"):
			return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		case strings.Contains(whole, "xl/workbook.xml"):
			return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		}
		return "application/zip"
	case len(head) >= 12 && head[4:8] == "ftyp" && (strings.HasPrefix(head[8:], "hei") || strings.HasPrefix(head[8:], "hev") || strings.HasPrefix(head[8:], "mif1")):
		return "image/heic"
	}
	if t, _, _ := strings.Cut(http.DetectContentType(b), ";"); t != "text/plain" && !strings.HasPrefix(t, "text/") {
		return t
	}
	if utf8.Valid(b) {
		return "text/plain"
	}
	return "application/octet-stream"
}

// plainName is a file's own name with no path in it, and nothing a line can't show.
func plainName(s string) string {
	s, _, _ = strings.Cut(s, "?") // a name with its address's query
	s = path.Base(strings.ReplaceAll(strings.ToValidUTF8(s, ""), `\`, "/"))
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if s == "" || s == "." || s == "/" {
		return "file"
	}
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	return s
}
