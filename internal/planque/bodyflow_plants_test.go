package planque

import (
	"os"
	"path/filepath"
	"testing"
)

// plantPrelude is the package a planted form is built in: planque's own
// shapes (a server, a signed request, a body reader, the strict reader).
const plantPrelude = `package planque

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"

	"github.com/kiff/planque/internal/profile"
)

type Server struct{ last []byte }

type signedRequest struct{ body []byte }

func readSmall(r *http.Request) []byte { b, _ := io.ReadAll(io.LimitReader(r.Body, 16<<10)); return b }

func decodeStrict(b []byte, v any) error { return nil }

var _ = bytes.NewBuffer
var _ = binary.Read
var _ = json.Valid
var _ = profile.Parse
`

// Every form a request body's bytes can take to a lenient read lands where
// it's read, and a strict read or a byte buffer doesn't: each form is built
// as a handler in a package of its own and run through bodyLandings.
func TestEveryPlantedFormLands(t *testing.T) {
	for _, c := range []struct {
		name, src, want string // want: the function the landing is in; "" for a control
	}{
		// Fills: only into a byte buffer are they exempt.
		{"io.Copy into another type's Write", `type sinkW struct{}
func (k *sinkW) Write(p []byte) (int, error) { var v any; _ = json.Unmarshal(p, &v); return len(p), nil }
func plantW(w http.ResponseWriter, r *http.Request) { k := &sinkW{}; _, _ = io.Copy(k, r.Body) }`, "plantW"},
		{"another type's WriteString", `type sinkW2 struct{}
func (k *sinkW2) WriteString(s string) (int, error) { var v any; _ = json.Unmarshal([]byte(s), &v); return 0, nil }
func plantW2(w http.ResponseWriter, r *http.Request) { k := &sinkW2{}; k.WriteString(string(readSmall(r))) }`, "WriteString"},
		{"binary.Read", `func plantBR(w http.ResponseWriter, r *http.Request) { var n int32; _ = binary.Read(r.Body, binary.BigEndian, &n) }`, "plantBR"},
		{"a local named like a package", `func plantX(w http.ResponseWriter, r *http.Request) { profile, _ := io.ReadAll(r.Body); var v any; _ = json.Unmarshal(profile, &v) }`, "plantX"},
		// Kept beyond the call.
		{"stored on the receiver", `func (s *Server) plantRecv(w http.ResponseWriter, r *http.Request) { s.last = readSmall(r) }`, "plantRecv"},
		{"stored in a package variable", `var lastBody []byte
func plantPkg(w http.ResponseWriter, r *http.Request) { lastBody = readSmall(r) }`, "plantPkg"},
		// Requests and bytes through variables, fields, pointers, closures.
		{"var req = r", `func plantA(w http.ResponseWriter, r *http.Request) { var req = r; var v any; _ = json.NewDecoder(req.Body).Decode(&v) }`, "plantA"},
		{"a request in a struct", `type boxA struct{ r *http.Request }
func plantB(w http.ResponseWriter, r *http.Request) { b := boxA{r: r}; var v any; _ = json.NewDecoder(b.r.Body).Decode(&v) }`, "plantB"},
		{"q := r", `func plantQ(w http.ResponseWriter, r *http.Request) { q := r; var v any; _ = json.NewDecoder(q.Body).Decode(&v) }`, "plantQ"},
		{"h.raw = b", `type holdA struct{ raw []byte }
func plantC(w http.ResponseWriter, r *http.Request) { var h holdA; h.raw = readSmall(r); var v any; _ = json.Unmarshal(h.raw, &v) }`, "plantC"},
		{"m[k] = b", `func plantD(w http.ResponseWriter, r *http.Request) { m := map[string][]byte{}; m["k"] = readSmall(r); var v any; _ = json.Unmarshal(m["k"], &v) }`, "plantD"},
		{"*p = b", `func plantE(w http.ResponseWriter, r *http.Request) { var b []byte; p := &b; *p = readSmall(r); var v any; _ = json.Unmarshal(b, &v) }`, "plantE"},
		{"an own function returning a struct", `type holdB struct{ raw []byte }
func wrapB(b []byte) holdB { return holdB{raw: b} }
func plantF(w http.ResponseWriter, r *http.Request) { h := wrapB(readSmall(r)); var v any; _ = json.Unmarshal(h.raw, &v) }`, "plantF"},
		{"a reader returning string", `func readStr(r *http.Request) string { b, _ := io.ReadAll(r.Body); return string(b) }
func plantG(w http.ResponseWriter, r *http.Request) { var v any; _ = json.Unmarshal([]byte(readStr(r)), &v) }`, "plantG"},
		{"a reader returning (int, []byte)", `func readPair(r *http.Request) (int, []byte) { b, _ := io.ReadAll(r.Body); return len(b), b }
func plantH(w http.ResponseWriter, r *http.Request) { _, b := readPair(r); var v any; _ = json.Unmarshal(b, &v) }`, "plantH"},
		{"a reader on another receiver", `type other struct{}
func (o *other) slurpO(r *http.Request) []byte { b, _ := io.ReadAll(r.Body); return b }
func plantI(w http.ResponseWriter, r *http.Request) { o := &other{}; var v any; _ = json.Unmarshal(o.slurpO(r), &v) }`, "plantI"},
		{"a reader decoding loosely inside", `func plantM(r *http.Request) []byte { b, _ := io.ReadAll(r.Body); var v any; _ = json.Unmarshal(b, &v); return b }`, "plantM"},
		{"a closure", `func plantJ(w http.ResponseWriter, r *http.Request) { b := readSmall(r); get := func() []byte { return b }; var v any; _ = json.Unmarshal(get(), &v) }`, "plantJ"},
		{"copy(buf, b)", `func plantK(w http.ResponseWriter, r *http.Request) { b := readSmall(r); buf := make([]byte, len(b)); copy(buf, b); var v any; _ = json.Unmarshal(buf, &v) }`, "plantK"},
		{"a channel", `func plantL(w http.ResponseWriter, r *http.Request) { ch := make(chan []byte, 1); ch <- readSmall(r); var v any; _ = json.Unmarshal(<-ch, &v) }`, "plantL"},
		{"the second slot", `func plantO(w http.ResponseWriter, r *http.Request) { n, raw := 0, readSmall(r); var v any; _ = json.Unmarshal(raw[n:], &v) }`, "plantO"},
		{"r.Body.Read(buf)[:n]", `func plantP(w http.ResponseWriter, r *http.Request) { buf := make([]byte, 64); n, _ := r.Body.Read(buf); var v any; _ = json.Unmarshal(buf[:n], &v) }`, "plantP"},
		{"a buffer filled, then Bytes", `func plantBuf(w http.ResponseWriter, r *http.Request) { var b bytes.Buffer; _, _ = b.ReadFrom(r.Body); var v any; _ = json.Unmarshal(b.Bytes(), &v) }`, "plantBuf"},
		{"ParseForm", `func plantR(w http.ResponseWriter, r *http.Request) { _ = r.ParseForm() }`, "plantR"},
		{"loose beside strict", `func plantS(w http.ResponseWriter, r *http.Request) { b := readSmall(r); var v struct{}; _ = decodeStrict(b, &v); var u any; _ = json.Unmarshal(b, &u) }`, "plantS"},
		{"a signed body", `func plantT(w http.ResponseWriter, r *http.Request, sr signedRequest) { var v any; _ = json.Unmarshal(sr.body, &v) }`, "plantT"},
		{"another package's parser", `func plantU(w http.ResponseWriter, r *http.Request) { b := readSmall(r); _ = json.Valid(b) }`, "plantU"},
		// A buffer is one by its declaration, never by its name elsewhere.
		{"a name a buffer had in another block", `type sinkK struct{}
func (k *sinkK) Write(p []byte) (int, error) { var v any; _ = json.Unmarshal(p, &v); return len(p), nil }
func plantK2(w http.ResponseWriter, r *http.Request) { if r == nil { k := make([]byte, 8); _ = k }; k := &sinkK{}; _, _ = io.Copy(k, r.Body) }`, "plantK2"},
		// Planque's own reader is never a fill's source: its Read may decode.
		{"io.ReadFull from an own reader", `type ownR struct{ src io.Reader }
func (o ownR) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantOR(w http.ResponseWriter, r *http.Request) { buf := make([]byte, 64); _, _ = io.ReadFull(ownR{r.Body}, buf) }`, "plantOR"},
		{"io.Copy from an own reader", `type ownR2 struct{ src io.Reader }
func (o ownR2) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantOR2(w http.ResponseWriter, r *http.Request) { var b bytes.Buffer; _, _ = io.Copy(&b, ownR2{r.Body}) }`, "plantOR2"},
		{"an own reader's Read", `type ownR3 struct{ src io.Reader }
func (o *ownR3) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantOR3(w http.ResponseWriter, r *http.Request) { o := &ownR3{r.Body}; buf := make([]byte, 64); _, _ = o.Read(buf) }`, "plantOR3"},
		// A fill reads only from a plain reader: an own reader wrapped, made, or held is never one.
		{"an own reader wrapped in io.LimitReader", `type ownW struct{ src io.Reader }
func (o ownW) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantOW(w http.ResponseWriter, r *http.Request) { var b bytes.Buffer; _, _ = io.Copy(&b, io.LimitReader(ownW{r.Body}, 64)) }`, "plantOW"},
		{"an own reader made by an own function", `type ownM struct{ src io.Reader }
func (o ownM) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func mk(src io.Reader) io.Reader { return ownM{src} }
func plantOM(w http.ResponseWriter, r *http.Request) { var b bytes.Buffer; _, _ = io.Copy(&b, mk(r.Body)) }`, "plantOM"},
		{"io.ReadAll of an own reader", `type ownA struct{ src io.Reader }
func (o ownA) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantOA(w http.ResponseWriter, r *http.Request) { _, _ = io.ReadAll(ownA{r.Body}) }`, "plantOA"},
		{"an own reader held as an io.Reader", `type ownH struct{ src io.Reader }
func (o ownH) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantOH(w http.ResponseWriter, r *http.Request) { var rd io.Reader = ownH{r.Body}; _, _ = io.ReadAll(rd) }`, "plantOH"},
		{"ReadFrom an own reader into a buffer", `type ownF1 struct{ src io.Reader }
func (o ownF1) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantF1(w http.ResponseWriter, r *http.Request) { var b bytes.Buffer; _, _ = b.ReadFrom(ownF1{r.Body}) }`, "plantF1"},
		{"ReadFrom an own reader into new(bytes.Buffer)", `type ownF2 struct{ src io.Reader }
func (o ownF2) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantF2(w http.ResponseWriter, r *http.Request) { b := new(bytes.Buffer); _, _ = b.ReadFrom(ownF2{r.Body}) }`, "plantF2"},
		{"ReadFrom an own reader held as an io.Reader", `type ownF3 struct{ src io.Reader }
func (o ownF3) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantF3(w http.ResponseWriter, r *http.Request) { var rd io.Reader = ownF3{r.Body}; var b bytes.Buffer; _, _ = b.ReadFrom(rd) }`, "plantF3"},
		{"ReadFrom an own reader an own function makes", `type ownF4 struct{ src io.Reader }
func (o ownF4) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func mkF(src io.Reader) io.Reader { return ownF4{src} }
func plantF4(w http.ResponseWriter, r *http.Request) { var b bytes.Buffer; _, _ = b.ReadFrom(mkF(r.Body)) }`, "plantF4"},
		{"ReadFrom the body, read strictly (control)", `func readFromOK(w http.ResponseWriter, r *http.Request) { var b bytes.Buffer; _, _ = b.ReadFrom(r.Body); var v struct{}; _ = decodeStrict(b.Bytes(), &v) }`, ""},
		{"an own reader in a field named Body", `type ownB1 struct{ src io.Reader }
func (o ownB1) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantB1(w http.ResponseWriter, r *http.Request) { x := struct{ Body io.Reader }{ownB1{r.Body}}; var b bytes.Buffer; _, _ = io.Copy(&b, x.Body) }`, "plantB1"},
		{"r.Body set to an own reader", `type ownB2 struct{ src io.Reader }
func (o ownB2) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func plantB2(w http.ResponseWriter, r *http.Request) { r.Body = io.NopCloser(ownB2{r.Body}); var b bytes.Buffer; _, _ = io.Copy(&b, r.Body) }`, "plantB2"},
		{"r.Body set to an own ReadCloser", `type ownB3 struct{ src io.Reader }
func (o ownB3) Read(p []byte) (int, error) { var v any; _ = json.NewDecoder(o.src).Decode(&v); return 0, io.EOF }
func (o ownB3) Close() error { return nil }
func plantB3(w http.ResponseWriter, r *http.Request) { r.Body = ownB3{r.Body}; var b bytes.Buffer; _, _ = io.Copy(&b, r.Body) }`, "plantB3"},
		{"a handler literal's body, read strictly (control)", `func mountOK(mux *http.ServeMux) { mux.HandleFunc("/x", func(w http.ResponseWriter, r *http.Request) { var b bytes.Buffer; _, _ = io.Copy(&b, r.Body); var v struct{}; _ = decodeStrict(b.Bytes(), &v) }) }`, ""},
		{"a limited body read (control)", `func limitedOK(w http.ResponseWriter, r *http.Request) { var b bytes.Buffer; _, _ = io.Copy(&b, io.LimitReader(r.Body, 64)); var v struct{}; _ = decodeStrict(b.Bytes(), &v) }`, ""},
		// Controls: a strict read, and bytes filled into a buffer and read strictly.
		{"a body drained into io.Discard (control)", `func drainOK(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) }`, ""},
		{"a strict read (control)", `func strictOK(w http.ResponseWriter, r *http.Request) { var v struct{}; _ = decodeStrict(readSmall(r), &v) }`, ""},
		{"a buffer read strictly (control)", `func bufferOK(w http.ResponseWriter, r *http.Request) { var b bytes.Buffer; _, _ = io.Copy(&b, r.Body); var v struct{}; _ = decodeStrict(b.Bytes(), &v) }`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "plant.go"), []byte(plantPrelude+"\n"+c.src+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			landings, err := bodyLandings(dir)
			if err != nil {
				t.Fatal(err)
			}
			var in []string
			for _, l := range landings {
				if l.fn != "readSmall" {
					in = append(in, l.fn+" ("+l.callee+")")
				}
			}
			found := false
			for _, l := range landings {
				found = found || l.fn == c.want
			}
			switch {
			case c.want == "" && len(in) > 0:
				t.Errorf("a control landed: %v", in)
			case c.want != "" && !found:
				t.Errorf("no landing in %s; landed: %v", c.want, in)
			}
		})
	}
}
