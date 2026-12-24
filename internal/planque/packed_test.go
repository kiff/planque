package planque

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// Invariant: what an app unpacks is the very answer, byte for byte, and one that takes no gzip gets it plain
// Category: correctness
// Attack: thirty connections on one mailbox, each with the app's whole catalog, over a weak signal; and an app that can't unpack
// Refused: the bytes are the same either way, many times fewer on the way, and nothing is packed for a reader that didn't ask
func TestAListIsSentPackedToWhoeverTakesIt(t *testing.T) {
	row := `{"id":"g","request":{"connector":{"tools":[` + strings.Repeat(`{"name":"GMAIL_FETCH_EMAILS","title":"Fetch emails · é"},`, 60) + `{}]}}}`
	body := []byte(`{"grants":[` + strings.Repeat(row+",", 30) + row + `]}`)
	for accept, packed := range map[string]bool{"gzip": true, "br;q=1.0, GZIP;q=0.5, *;q=0.1": true, "gzip, deflate, br": true, "": false, "identity": false,
		"gzip;q=0": false, "gzip; q=0.0, br": false, "br, *": false, "xgzip": false} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if accept != "" {
			r.Header.Set("Accept-Encoding", accept)
		}
		w := httptest.NewRecorder()
		sent := writePacked(w, r, body)
		got := w.Body.Bytes()
		if sent != len(got) || (w.Header().Get("Content-Encoding") == "gzip") != packed || w.Header().Get("Vary") != "Accept-Encoding" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%q: %d sent, %v", accept, sent, w.Header())
		}
		if packed {
			if len(got)*20 > len(body) {
				t.Errorf("%q: %d of %d bytes", accept, len(got), len(body))
			}
			if utf8.Valid(got) { // internal/lambda answers what isn't text in base64
				t.Errorf("%q: would go as text", accept)
			}
			z, err := gzip.NewReader(bytes.NewReader(got))
			if err != nil {
				t.Fatal(err)
			}
			if got, err = io.ReadAll(z); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(got, body) {
			t.Errorf("%q: another answer", accept)
		}
	}
}
