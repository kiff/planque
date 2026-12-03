package planque

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// pngSignature is the eight bytes every PNG starts with.
var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// The evidence pictures, kept sealed: a write's picture is kept under the
// grant with the operation, read back as a PNG by the account's person who
// manages its tafs (never a taf's key, Setup's or an API key), and
// gone after 30 days and with the grant; a picture that isn't a PNG isn't
// kept.
func TestEvidencePicturesAreKeptSealed(t *testing.T) {
	e := newBrowserEnv(t)
	e.people()
	e.s.Evidence = e.s.SealedEvidence()
	var pic bytes.Buffer
	_ = png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	e.b.ScreenshotPNG = pic.Bytes()
	g := e.connect()
	out, sc := e.act(g)
	ev, _ := sc["evidence"].(map[string]any)
	ref, _ := ev["screenshot"].(string)
	if code(sc) != "" || !strings.HasPrefix(ref, "ev_") {
		t.Fatalf("act: %s", out)
	}
	items, _ := e.s.KV.Query(context.Background(), tenantPK(tenant), "BFILEPART#"+g.ID+"#")
	for _, it := range items {
		// In the clear, a part holds the picture's own bytes or their base64,
		// which starts with the PNG signature's ("iVBORw0KGgo"). Three letters
		// "PNG" can occur in sealed bytes' base64 by chance, so they prove nothing.
		if bytes.Contains(it.Doc, pngSignature) || bytes.Contains(it.Doc, []byte(base64.StdEncoding.EncodeToString(pngSignature))[:11]) ||
			bytes.Contains(it.Doc, []byte(base64.StdEncoding.EncodeToString(pic.Bytes()))[:40]) || it.TTL == 0 {
			t.Fatal("a picture's part in the clear, or with no TTL")
		}
	}
	getAs := func(key, path string) (int, []byte, http.Header) {
		req, _ := http.NewRequest("GET", e.url+"/v1/accounts/"+tenant+"/grants/"+g.ID+path, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res, err := e.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b, res.Header
	}
	get := func(path string) (int, []byte, http.Header) { return getAs("s_owner", path) }
	// Only the account's person who manages its tafs opens a picture: what the browser saw never reaches a taf's key,
	// so never a model, by refusal.
	for _, key := range []string{"k_setup", "k_taf", "k_admin", "s_viewer", "s_agent_manager", "s_other_owner", "k_other", ""} {
		if st, body, _ := getAs(key, "/evidence/"+ref); st == 200 || bytes.Equal(body, pic.Bytes()) {
			t.Errorf("%q read the picture: %d", key, st)
		}
	}
	st, body, hdr := get("/evidence/" + ref)
	if st != 200 || !bytes.Equal(body, pic.Bytes()) || hdr.Get("Content-Type") != browser.TypePNG || hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("read back: %d %v", st, hdr)
	}
	// A picture isn't a download: the files route doesn't serve it.
	if st, _, _ := get("/files/" + ref); st != 404 {
		t.Fatalf("a picture through the files route: %d", st)
	}
	later := time.Now().Add(browserFileKept + time.Hour)
	e.s.Now = func() time.Time { return later }
	if st, _, _ := get("/evidence/" + ref); st != 404 {
		t.Fatalf("after 30 days: %d", st)
	}
	e.s.Now = nil
	e.s.dropBrowser(context.Background(), g)
	if items, _ := e.s.KV.Query(context.Background(), tenantPK(tenant), "BFILE"); len(items) != 0 {
		t.Fatalf("left after the grant: %d", len(items))
	}
	if _, err := e.s.SealedEvidence().Put(context.Background(), tenant, g.ID, "op_x", []byte("\x89PNG not one")); err == nil {
		t.Fatal("a picture that isn't a PNG was kept")
	}
}
