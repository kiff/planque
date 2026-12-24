package planque

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
)

// writePacked answers body, a JSON answer already written out, and says how many bytes went. A reader that takes gzip gets it
// so: a list of connections says the same again and again, a catalog for each connection of one app, and an app on a weak
// signal waits for every byte. What's unpacked is body itself, so a digest over a part of it stands as it did.
func writePacked(w http.ResponseWriter, r *http.Request, body []byte) int {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Add("Vary", "Accept-Encoding")
	if takesGzip(r.Header.Values("Accept-Encoding")) {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		if _, err := z.Write(body); err == nil && z.Close() == nil {
			body = b.Bytes()
			h.Set("Content-Encoding", "gzip")
		}
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
	return len(body)
}

// takesGzip is whether an Accept-Encoding names gzip, and doesn't refuse it (q=0).
func takesGzip(accept []string) bool {
	for _, one := range strings.Split(strings.Join(accept, ","), ",") {
		name, params, _ := strings.Cut(one, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		q, said := strings.CutPrefix(strings.ToLower(strings.ReplaceAll(params, " ", "")), "q=")
		n, err := strconv.ParseFloat(q, 64)
		return !said || err == nil && n > 0
	}
	return false
}
