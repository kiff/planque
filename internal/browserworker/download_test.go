package browserworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// dlSite serves files as attachments, and a page linking each; dlTLSSite
// the same over TLS, for a browser reaching it as a named site.
func dlSite(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(dlHandler())
	t.Cleanup(srv.Close)
	return srv
}

func dlTLSSite(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(dlHandler())
	t.Cleanup(srv.Close)
	return srv
}

func dlHandler() http.Handler {
	var pic bytes.Buffer
	_ = png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	files := map[string][]byte{
		"invoice.pdf": []byte("%PDF-1.4\n1 0 obj<< /Type /Catalog >>endobj\ntrailer<<>>\n%%EOF\n"),
		"active.pdf":  []byte("%PDF-1.4\n1 0 obj<< /OpenAction << /S /JavaScript /JS (app.alert(1)) >> >>endobj\n%%EOF\n"),
		"export.csv":  []byte("date,amount\n2026-11-01,12.50\n"),
		"tool.exe":    append([]byte("MZ\x90\x00\x03"), bytes.Repeat([]byte{0}, 64)...),
		"pic.png":     pic.Bytes(),
		"big.pdf":     append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("0"), browser.MaxDownload+1024)...),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/files", func(w http.ResponseWriter, r *http.Request) {
		var links strings.Builder
		for name := range files {
			fmt.Fprintf(&links, `<p><a href="/dl/%s">%s</a></p>`, name, name)
		}
		fmt.Fprintf(&links, `<p><a href="%s">offsite</a></p>`, r.URL.Query().Get("off"))
		fmt.Fprint(w, "<!doctype html><html><head><title>Files</title></head><body>"+links.String()+"</body></html>")
	})
	mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/dl/")
		b, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		_, _ = w.Write(b)
	})
	return mux
}

// clickLink clicks the link with that label and hands over the downloads.
func clickLink(t *testing.T, sess browser.Session, page browser.Page, label string) []browser.Download {
	t.Helper()
	ref := mustLink(t, page, label)
	_, _ = sess.Do(context.Background(), browser.Step{Click: ref})
	d, ok := sess.(browser.Downloader)
	if !ok {
		t.Fatal("the session takes no downloads")
	}
	list, err := d.Downloads(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// A download is taken only as a PDF, CSV, PNG or JPEG, typed by its bytes,
// with nothing that runs or opens, under 5 MB; anything else is refused
// with why, and its file is gone after.
func TestDownloadsAreTypedCheckedAndCapped(t *testing.T) {
	w, srv := worker(t), dlSite(t)
	ctx := context.Background()
	sess, err := w.Start(ctx, browser.Start{Grant: "grt_test", Downloads: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	page, err := sess.Open(ctx, srv.URL+"/files")
	if err != nil {
		t.Fatal(err)
	}
	for label, want := range map[string]string{"invoice.pdf": browser.TypePDF, "export.csv": browser.TypeCSV, "pic.png": browser.TypePNG} {
		list := clickLink(t, sess, page, label)
		if len(list) != 1 || list[0].Type != want || list[0].Refused != "" || len(list[0].Data) == 0 || list[0].SHA256 == "" || list[0].Name != label {
			t.Errorf("%s: %+v", label, list)
		}
	}
	for label, why := range map[string]string{"active.pdf": "script", "tool.exe": "only a PDF", "big.pdf": "larger than 5 MB"} {
		list := clickLink(t, sess, page, label)
		if len(list) != 1 || !strings.Contains(list[0].Refused, why) || len(list[0].Data) != 0 {
			t.Errorf("%s: %+v", label, list)
		}
	}
	// Chromium removes a canceled download's .crdownload on its own time,
	// a moment after the worker has handed the download over: give it up to
	// 3 s, and anything still there then is a file left behind.
	dir := filepath.Join(sess.(*session).c.dir, "downloads")
	var left []os.DirEntry
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if left, _ = os.ReadDir(dir); len(left) == 0 || time.Now().After(deadline) {
			break
		}
	}
	if len(left) != 0 {
		t.Errorf("files left after they were handed over: %v", left)
	}
}

// Off, a download is denied: nothing is saved and none is handed over.
func TestDownloadsAreDeniedUnlessOn(t *testing.T) {
	w, srv := worker(t), dlSite(t)
	ctx := context.Background()
	sess, err := w.Start(ctx, browser.Start{Grant: "grt_test"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	page, err := sess.Open(ctx, srv.URL+"/files")
	if err != nil {
		t.Fatal(err)
	}
	if list := clickLink(t, sess, page, "invoice.pdf"); len(list) != 0 {
		t.Errorf("handed over with downloads off: %+v", list)
	}
	time.Sleep(300 * time.Millisecond)
	var found []string
	_ = filepath.Walk(sess.(*session).c.dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.Contains(p, "invoice") {
			found = append(found, p)
		}
		return nil
	})
	if len(found) != 0 {
		t.Errorf("saved with downloads off: %v", found)
	}
}

// A file from a site the session doesn't reach never arrives: the egress
// refuses it, and nothing is taken; a file from the listed site, in the
// same session, is.
func TestADownloadOffTheSitesNeverArrives(t *testing.T) {
	if _, err := chromePath(""); err != nil {
		t.Skip(err)
	}
	site, other := dlTLSSite(t), dlTLSSite(t)
	w := &Local{Options: Options{AllowLocal: true, NavigateWait: 20 * time.Second,
		Map:     map[string]string{"files.example:443": site.Listener.Addr().String(), "other.example:443": other.Listener.Addr().String()},
		Resolve: func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no resolver in tests") }}}
	ctx := context.Background()
	sess, err := w.Start(ctx, browser.Start{Grant: "grt_test", Downloads: true, Sites: []string{"files.example"}})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	page, err := sess.Open(ctx, "https://files.example/files?off=https://other.example/dl/invoice.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if list := clickLink(t, sess, page, "invoice.pdf"); len(list) != 1 || list[0].Type != browser.TypePDF {
		t.Errorf("the listed site's file in the same session: %+v", list)
	}
	before := sess.(*session).proxy.Refused()
	for _, d := range clickLink(t, sess, page, "offsite") {
		if d.Refused == "" || len(d.Data) != 0 {
			t.Errorf("an off-site file was taken: %+v", d)
		}
	}
	if sess.(*session).proxy.Refused() <= before {
		t.Error("the egress refused nothing: the off-site file wasn't asked for")
	}
}

// A secret field says whether it holds anything, never what: the shop's
// sign-in has its password typed in, so no picture of it is taken.
func TestASecretFieldSaysItsFilledNeverWhat(t *testing.T) {
	w, s := worker(t), shop(t)
	ctx := context.Background()
	sess, err := w.Start(ctx, browser.Start{Grant: "grt_test"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, s.URL+"/login")
	if err != nil {
		t.Fatal(err)
	}
	pw := find(p.Fields, "Password")
	if pw == nil || !pw.Filled || !pw.Masked || pw.Value != "" {
		t.Fatalf("the password field: %+v", pw)
	}
	if browser.Pictured(p) {
		t.Error("a picture would be taken with the password typed in")
	}
	item, err := sess.Open(ctx, s.URL+"/item/pen")
	if err != nil {
		t.Fatal(err)
	}
	if !browser.Pictured(item) {
		t.Error("the item page wasn't pictured")
	}
}

// A download whose first event comes after the step answered is still
// handed over: Downloads waits a moment after a step when it knows of none.
// Without a step, or once it has answered after one, it doesn't wait.
func TestADownloadHeardOfJustAfterItsStepIsHandedOver(t *testing.T) {
	dir := t.TempDir()
	s := &session{dl: &downloads{dir: dir, items: map[string]*download{}}}
	ctx := context.Background()
	event := func(method, params string) {
		s.followDownload(cdpMessage{Method: method, Params: []byte(params)})
	}

	// No step: nothing to wait for.
	start := time.Now()
	if list, err := s.Downloads(ctx); err != nil || len(list) != 0 || time.Since(start) > 200*time.Millisecond {
		t.Fatalf("with no step: %v %v after %v", list, err, time.Since(start))
	}

	// The step ran; the browser hears of the file 300 ms later.
	s.dl.stepped()
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(dir, "g-1"), []byte("date,amount\n2026-11-01,12.50\n"), 0o600)
		event("Browser.downloadWillBegin", `{"guid":"g-1","suggestedFilename":"export.csv"}`)
		event("Browser.downloadProgress", `{"guid":"g-1","receivedBytes":29,"totalBytes":29,"state":"completed"}`)
	}()
	list, err := s.Downloads(ctx)
	if err != nil || len(list) != 1 || list[0].Name != "export.csv" || list[0].Type != browser.TypeCSV {
		t.Fatalf("the late download: %+v %v", list, err)
	}

	// Answered once after that step: the next ask doesn't wait again.
	start = time.Now()
	if list, _ := s.Downloads(ctx); len(list) != 0 || time.Since(start) > 200*time.Millisecond {
		t.Fatalf("a second ask: %v after %v", list, time.Since(start))
	}

	// A step that starts no download costs at most the grace.
	s.dl.stepped()
	start = time.Now()
	if list, _ := s.Downloads(ctx); len(list) != 0 || time.Since(start) > downloadStartGrace+500*time.Millisecond {
		t.Fatalf("a step with no download: %v after %v", list, time.Since(start))
	}
}

// A late event for a download already handed over (a canceled file's last
// progress, after the ask that handed it over) never makes it again: the
// next ask, after the next step, doesn't hand it over a second time.
func TestALateEventForAHandedDownloadIsDropped(t *testing.T) {
	old := downloadStartGrace
	downloadStartGrace = 0
	t.Cleanup(func() { downloadStartGrace = old })
	s := &session{dl: &downloads{dir: t.TempDir(), items: map[string]*download{}}}
	event := func(method string, params map[string]any) {
		b, _ := json.Marshal(params)
		s.followDownload(cdpMessage{Method: method, Params: b})
	}
	event("Browser.downloadWillBegin", map[string]any{"guid": "g-1", "suggestedFilename": "big.pdf"})
	event("Browser.downloadProgress", map[string]any{"guid": "g-1", "receivedBytes": 10, "totalBytes": 10, "state": "canceled"})
	first, err := s.Downloads(context.Background())
	if err != nil || len(first) != 1 {
		t.Fatalf("the first ask: %+v %v", first, err)
	}
	event("Browser.downloadProgress", map[string]any{"guid": "g-1", "receivedBytes": 10, "totalBytes": 10, "state": "canceled"})
	event("Browser.downloadWillBegin", map[string]any{"guid": "g-1", "suggestedFilename": "big.pdf"})
	if next, err := s.Downloads(context.Background()); err != nil || len(next) != 0 {
		t.Fatalf("a handed-over download came back: %+v %v", next, err)
	}
}
