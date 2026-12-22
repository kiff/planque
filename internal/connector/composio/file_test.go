package composio

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/egress"
)

const keeper = "files.example-keeper.com"

// downloadTool is a tool whose description says its answer is a file, as the provider writes one: by a reference, or in place.
const fileShape = `{"type":"object","file_downloadable":true,"properties":{"name":{"type":"string"},"mimetype":{"type":"string"},"s3url":{"type":"string"}}}`

func outputs(props string) json.RawMessage {
	return json.RawMessage(`{"type":"object","$defs":{"F":` + fileShape + `},"properties":{` + props + `}}`)
}

type storage struct {
	asked []*http.Request
	give  func(*http.Request) *http.Response
}

func (s *storage) files() Files {
	return Files{Host: keeper, HTTP: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		s.asked = append(s.asked, r)
		if s.give != nil {
			return s.give(r), nil
		}
		return response(200, "%PDF-1.7 a receipt"), nil
	})}}
}

const link = "https://" + keeper + "/p/abc/receipt.pdf?X-Amz-Signature=deadbeef"

func answered(l string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"id": "f1", "content": map[string]any{"name": "receipt.pdf", "mimetype": "image/png", "s3url": l}})
	return b
}

var oneFile = outputs(`"id":{"type":"string"},"content":{"$ref":"#/$defs/F"}`)

// The person asks for what's in a receipt: planque reads the file, says its type from its bytes, and the link is gone.
func TestAFileAToolAnswersIsFetchedAndItsLinkGoes(t *testing.T) {
	for name, schema := range map[string]json.RawMessage{
		"by a reference": oneFile,
		"in place":       json.RawMessage(`{"type":"object","properties":{"content":` + fileShape + `}}`),
		"or nothing":     outputs(`"content":{"anyOf":[{"$ref":"#/$defs/F"},{"type":"null"}]}`),
	} {
		s := &storage{}
		out, f, ok := s.files().takeFile(context.Background(), schema, answered(link))
		if !ok || f == nil || f.Name != "receipt.pdf" || f.Type != "application/pdf" || string(f.Bytes) != "%PDF-1.7 a receipt" {
			t.Fatalf("%s: %+v %v %s", name, f, ok, out)
		}
		if strings.Contains(string(out), keeper) || strings.Contains(string(out), "deadbeef") || !strings.Contains(string(out), "given with this answer") || !strings.Contains(string(out), `"f1"`) {
			t.Errorf("%s: %s", name, out)
		}
		if len(s.asked) != 1 {
			t.Errorf("%s: fetched %d times", name, len(s.asked))
		}
		for k, v := range s.asked[0].Header {
			if strings.Join(v, "") != "" {
				t.Errorf("%s: a header of ours went with it: %s", name, k)
			}
		}
	}
}

// Only the provider's own storage is ever asked, whatever the answer names, and what it named is gone all the same.
func TestNoOtherAddressIsFetched(t *testing.T) {
	for name, l := range map[string]string{
		"another host":       "https://evil.example.com/x?t=deadbeef",
		"a host inside ours": "https://" + keeper + ".evil.example.com/x?t=deadbeef",
		"another port":       "https://" + keeper + ":8443/x?t=deadbeef",
		"a user":             "https://u@" + keeper + "/x?t=deadbeef",
		"a fragment":         "https://" + keeper + "/x?t=deadbeef#a",
		"not https":          "http://" + keeper + "/x?t=deadbeef",
		"the cloud's own":    "https://169.254.169.254/latest/meta-data?t=deadbeef",
	} {
		s := &storage{}
		out, f, ok := s.files().takeFile(context.Background(), oneFile, answered(l))
		if !ok || f != nil || len(s.asked) != 0 || strings.Contains(string(out), "deadbeef") || !strings.Contains(string(out), "not opened") {
			t.Errorf("%s: %+v %v asked %d: %s", name, f, ok, len(s.asked), out)
		}
	}
}

// The storage says one thing and does another: a redirect isn't followed, a stream stops at the size, a refusal is said.
func TestAFetchThatGoesWrongIsSaidAndNothingIsGiven(t *testing.T) {
	read := 0
	for name, c := range map[string]struct {
		give func(*http.Request) *http.Response
		says string
	}{
		"a redirect": {func(q *http.Request) *http.Response {
			if q.URL.Path == "/elsewhere" {
				return response(200, "%PDF-1.7 somebody else's")
			}
			r := response(302, "")
			r.Header.Set("Location", "https://"+keeper+"/elsewhere")
			return r
		}, "couldn't be fetched (302)"},
		"past the size, saying it's small": {func(*http.Request) *http.Response {
			r := response(200, "")
			r.ContentLength = 10
			r.Body = io.NopCloser(readerFunc(func(p []byte) (int, error) { read += len(p); return len(p), nil }))
			return r
		}, "over 3 MB"},
		"expired": {func(*http.Request) *http.Response { return response(403, "expired") }, "couldn't be fetched (403)"},
		"empty":   {func(*http.Request) *http.Response { return response(200, "") }, "empty"},
	} {
		s := &storage{give: c.give}
		out, f, ok := s.files().takeFile(context.Background(), oneFile, answered(link))
		if !ok || f != nil || len(s.asked) != 1 || !strings.Contains(string(out), c.says) || strings.Contains(string(out), keeper) {
			t.Errorf("%s: %+v %v asked %d: %s", name, f, ok, len(s.asked), out)
		}
	}
	if read > MaxFile+(1<<20) {
		t.Errorf("read %d bytes of an endless file", read)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// The real client reaches no address inside, whatever name leads there.
func TestAPrivateAddressIsNeverReached(t *testing.T) {
	reached := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	for _, h := range []*http.Client{nil, egress.Client(fileWait)} {
		if b, err := (Files{Host: u.Host, HTTP: h}).fetch(context.Background(), srv.URL+"/x"); err == nil || reached {
			t.Errorf("a private address was reached: %q", b)
		}
	}
}

// The link is gone wherever the answer repeats it: another field, a sentence, a list, inside another link, a field's name.
func TestTheLinkIsGoneFromTheWholeAnswer(t *testing.T) {
	data, _ := json.Marshal(map[string]any{
		"id": "f1", "content": map[string]any{"name": "receipt.pdf", "s3url": link},
		"message": "Downloaded to " + link, "links": []any{link, "kept"}, "view": "https://app.example.com/open?u=" + url.QueryEscape(url.QueryEscape(link)),
		"deep": map[string]any{"a": []any{map[string]any{"href": link}}}, link: "x", "pages": 3,
	})
	out, f, ok := (&storage{}).files().takeFile(context.Background(), oneFile, data)
	if !ok || f == nil || strings.Contains(string(out), "deadbeef") || strings.Contains(string(out), keeper) {
		t.Fatalf("%v %s", ok, out)
	}
	if !strings.Contains(string(out), `"kept"`) || !strings.Contains(string(out), `"pages":3`) {
		t.Errorf("more than the link went: %s", out)
	}
	// An answer planque can't read isn't passed on.
	if _, _, ok := (&storage{}).files().takeFile(context.Background(), oneFile, json.RawMessage(`{"content":`)); ok {
		t.Error("an answer that can't be read was passed on")
	}
}

// A list of files is a look at what's there: none is opened. Nor when one call answers several.
func TestAListOpensNoFile(t *testing.T) {
	file := map[string]any{"name": "a.pdf", "s3url": link}
	for name, c := range map[string]struct {
		schema json.RawMessage
		data   map[string]any
	}{
		"a list": {outputs(`"files":{"type":"array","items":{"$ref":"#/$defs/F"}}`), map[string]any{"files": []any{file, file}}},
		"two":    {outputs(`"a":{"$ref":"#/$defs/F"},"b":{"$ref":"#/$defs/F"}`), map[string]any{"a": file, "b": map[string]any{"name": "b.pdf", "s3url": link + "2"}}},
	} {
		if one, list := fileFields(c.schema); name == "a list" && (len(one) != 0 || !list) {
			t.Errorf("a list is read as one file: %v %v", one, list)
		}
		raw, _ := json.Marshal(c.data)
		s := &storage{}
		out, f, ok := s.files().takeFile(context.Background(), c.schema, raw)
		if !ok || f != nil || len(s.asked) != 0 || strings.Contains(string(out), keeper) || !strings.Contains(string(out), "a.pdf") {
			t.Errorf("%s: %+v %v %d %s", name, f, ok, len(s.asked), out)
		}
	}
}

// A field only shaped like a file, that the tool's description doesn't say is one, is never fetched: a vendor's text can
// hold any link. And with no host set, every answer is as it came, and the log learns the host alone.
func TestOnlyWhatTheDescriptionSaysIsAFile(t *testing.T) {
	s := &storage{}
	plain := json.RawMessage(strings.Replace(`{"type":"object","properties":{"content":`+fileShape+`}}`, `"file_downloadable":true,`, "", 1))
	if out, f, ok := s.files().takeFile(context.Background(), plain, answered(link)); !ok || f != nil || len(s.asked) != 0 || string(out) != string(answered(link)) {
		t.Errorf("%+v %v %s", f, ok, out)
	}
	var seen []string
	unset := Files{Seen: func(_ context.Context, h string) { seen = append(seen, h) }}
	if out, f, ok := unset.takeFile(context.Background(), oneFile, answered(link)); !ok || f != nil || string(out) != string(answered(link)) || len(seen) != 1 || seen[0] != keeper {
		t.Errorf("unset: %+v %v %v %s", f, ok, seen, out)
	}
}

func TestAFilesTypeIsReadFromItsBytes(t *testing.T) {
	for want, b := range map[string]string{
		"application/pdf": "%PDF-1.7", "image/jpeg": "\xff\xd8\xff\xe0", "image/png": "\x89PNG\r\n\x1a\n", "image/heic": "\x00\x00\x00\x18ftypheic\x00\x00",
		"text/plain": "date,total\n1 Dec,12.50", "application/octet-stream": "\x00\x01\x02\xff\xfe",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":       "PK\x03\x04 xl/workbook.xml",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document": "PK\x03\x04 word/document.xml",
	} {
		if got := kindOf([]byte(b)); got != want {
			t.Errorf("%q: %s, want %s", b[:4], got, want)
		}
	}
	for in, want := range map[string]string{"../../etc/passwd": "passwd", `C:\x\r.pdf`: "r.pdf", "": "file", "a\nb.pdf": "ab.pdf", "reçu.pdf": "reçu.pdf"} {
		if got := plainName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// A whole call: the file is fetched after it, once, from the description read at the call itself.
func TestACallThatAnswersAFileGivesIt(t *testing.T) {
	s := &storage{}
	tool := strings.TrimSuffix(toolJSON, "}") + `,"output_parameters":{"type":"object","properties":{"data":` + string(oneFile) + `,"error":{"type":"string"},"successful":{"type":"boolean"}}}}`
	c := testClient(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v3.1/connected_accounts/account_one":
			return response(200, accountJSON), nil
		case "/api/v3.1/tools/DESK_REPLY":
			return response(200, tool), nil
		}
		return response(200, `{"data":`+string(answered(link))+`,"successful":true,"error":null}`), nil
	})
	c.Files = s.files()
	got, err := c.Execute(context.Background(), connector.Identity{User: "owner_one", Toolkit: "desk"}, "account_one", approvedTool(t), json.RawMessage(`{"ticket":"a","text":"b"}`), func() bool { return true })
	if err != nil || got.Withheld || got.File == nil || got.File.Type != "application/pdf" || strings.Contains(string(got.Data), keeper) || len(s.asked) != 1 {
		t.Fatalf("%+v %v asked %d", got, err, len(s.asked))
	}
}
