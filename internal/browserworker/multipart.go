package browserworker

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"strings"

	"github.com/kiff/planque/internal/browser"
)

// boundary is the boundary the browser gave a multipart request, or "" for a
// request that isn't one. It's the browser's own, new at each send, so no
// read can say it beforehand.
func boundary(p requestPaused) string {
	for k, v := range p.Request.Headers {
		if strings.EqualFold(k, "Content-Type") {
			mt, params, err := mime.ParseMediaType(v)
			if err == nil && mt == browser.FormMultipart {
				return params["boundary"]
			}
		}
	}
	return ""
}

// partName writes a field's name as a browser does in a part's header.
var partName = strings.NewReplacer("\r", "%0D", "\n", "%0A", `"`, "%22")

// multipartBody is the body a browser sends for parts, byte for byte, as the
// HTML standard writes one: a form with a file in it is never held so.
func multipartBody(parts [][2]string, bound string) string {
	var b strings.Builder
	for _, part := range parts {
		b.WriteString("--" + bound + "\r\nContent-Disposition: form-data; name=\"" + partName.Replace(part[0]) + "\"\r\n\r\n" + part[1] + "\r\n")
	}
	return b.String() + "--" + bound + "--\r\n"
}

// multipartNames counts each name body sends, read from the request itself. A
// body that isn't whole, or has a file in it, isn't one.
func multipartNames(body, bound string) (map[string]int, bool) {
	// The reader takes a body that ends early for a whole one.
	if !strings.HasSuffix(body, "--"+bound+"--\r\n") {
		return nil, false
	}
	names, r := map[string]int{}, multipart.NewReader(strings.NewReader(body), bound)
	for {
		part, err := r.NextRawPart()
		if errors.Is(err, io.EOF) {
			return names, true
		}
		if err != nil || part.FormName() == "" || part.FileName() != "" {
			return nil, false
		}
		names[strings.ReplaceAll(part.FormName(), "%22", `"`)]++
	}
}
