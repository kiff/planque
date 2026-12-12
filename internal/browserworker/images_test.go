package browserworker

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// A page's image hosts are those the worker saw answer an image in the
// page's own frame: https, a 2xx, an image type, a name. A host the page
// only named, a frame's image, a script, an address and an http image are
// never kept (row 24).
func TestTheWorkerKeepsOnlyTheHostsThatAnsweredAnImage(t *testing.T) {
	s := &session{sid: "S", target: "T", proxy: &Proxy{}}
	ev := func(sid, method string, params map[string]any) {
		raw, _ := json.Marshal(params)
		s.watchRefusals(cdpMessage{SessionID: sid, Method: method, Params: raw})
	}
	nav := func() {
		ev("S", "Network.requestWillBeSent", map[string]any{"type": "Document", "frameId": "T", "request": map[string]any{"url": "https://shop.example/"}})
	}
	resp := func(kind, frame, u string, status int, mime string) {
		ev("S", "Network.responseReceived", map[string]any{"type": kind, "frameId": frame,
			"response": map[string]any{"url": u, "status": status, "mimeType": mime}})
	}
	nav()
	resp("Image", "T", "https://img.shop.example/a.jpg", 200, "image/jpeg")
	resp("Image", "T", "https://CDN.Example./b.webp", 200, "image/webp")
	resp("Image", "child", "https://ads.example/b.webp", 200, "image/webp") // a frame's image doesn't count
	resp("Image", "T", "https://img.shop.example/c.jpg", 200, "image/jpeg") // once
	resp("Image", "T", "https://named.example/d.jpg", 404, "image/jpeg")    // named, never answered
	resp("Image", "T", "https://moved.example/d.jpg", 301, "image/jpeg")
	resp("Image", "T", "https://wrongtype.example/e.jpg", 200, "text/html")
	resp("Script", "T", "https://script.example/f.js", 200, "image/png")
	resp("Image", "T", "https://192.0.2.1/g.jpg", 200, "image/jpeg")
	resp("Image", "T", "https://[2001:db8::1]/g.jpg", 200, "image/jpeg")
	resp("Image", "T", "http://plain.example/h.jpg", 200, "image/jpeg")
	resp("Image", "T", "https://port.example:8443/i.jpg", 200, "image/jpeg")
	resp("Image", "T", "https://localhost/j.jpg", 200, "image/jpeg")
	ev("X", "Network.responseReceived", map[string]any{"type": "Image", "frameId": "T",
		"response": map[string]any{"url": "https://other.example/k.jpg", "status": 200, "mimeType": "image/png"}}) // another session
	if got := s.images.list(); !slices.Equal(got, []string{"img.shop.example", "cdn.example"}) {
		t.Fatalf("kept: %v", got)
	}
	// A new main document starts clean; a frame's document doesn't.
	ev("S", "Network.requestWillBeSent", map[string]any{"type": "Document", "frameId": "child", "request": map[string]any{"url": "https://ads.example/"}})
	if got := s.images.list(); len(got) != 2 {
		t.Fatalf("a frame's document reset: %v", got)
	}
	nav()
	if got := s.images.list(); len(got) != 0 {
		t.Fatalf("after a new page: %v", got)
	}
	for i := range maxImageHosts + 5 {
		resp("Image", "T", "https://h"+strconv.Itoa(i)+".example/x.png", 200, "image/png")
	}
	if got := s.images.list(); len(got) != maxImageHosts || got[0] != "h0.example" {
		t.Fatalf("capped: %d %v", len(got), got[:1])
	}
}

// The page read carries the hosts, and Mask drops them: no taf's answer
// holds them.
func TestImageHostsNeverReachATafsPage(t *testing.T) {
	p := browser.Page{URL: "https://shop.example/", ImageHosts: []string{"img.shop.example"}}
	if got := browser.Mask(p, 0); got.ImageHosts != nil {
		t.Fatalf("masked page: %v", got.ImageHosts)
	}
}
