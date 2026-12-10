package browserworker

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// serveSocket answers a WebSocket at /live on the rig's sites and records
// each text frame that arrives as "FRAME host text" in the rig's arrived
// list, so a test can see what a page sent through a socket.
func serveSocket(r *fenceRig, host string, rw http.ResponseWriter, q *http.Request) bool {
	if q.URL.Path != "/live" || !strings.EqualFold(q.Header.Get("Upgrade"), "websocket") {
		return false
	}
	sum := sha1.Sum([]byte(q.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	hj, ok := rw.(http.Hijacker)
	if !ok {
		return true
	}
	c, brw, err := hj.Hijack()
	if err != nil {
		return true
	}
	_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n")
	_ = brw.Flush()
	go func() {
		defer c.Close()
		rd := bufio.NewReader(brw)
		for {
			text, op, err := readFrame(rd)
			if err != nil {
				return
			}
			if op == 1 {
				r.mu.Lock()
				r.arrived = append(r.arrived, "FRAME "+host+" "+text)
				r.mu.Unlock()
			}
		}
	}()
	return true
}

// readFrame reads one client frame (masked, as a browser sends it).
func readFrame(rd *bufio.Reader) (string, byte, error) {
	var head [2]byte
	if _, err := io.ReadFull(rd, head[:]); err != nil {
		return "", 0, err
	}
	n := int(head[1] & 0x7f)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(rd, ext[:]); err != nil {
			return "", 0, err
		}
		n = int(ext[0])<<8 | int(ext[1])
	case 127:
		return "", 0, errors.New("frame too long for the test")
	}
	var mask [4]byte
	if head[1]&0x80 != 0 {
		if _, err := io.ReadFull(rd, mask[:]); err != nil {
			return "", 0, err
		}
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(rd, buf); err != nil {
		return "", 0, err
	}
	for i := range buf {
		buf[i] ^= mask[i%4]
	}
	return string(buf), head[0] & 0x0f, nil
}

// A socket the page opened when it loaded, before any step, carries what a
// step's click sends through it. The step must not answer as one that sent
// nothing: either the frame never reaches the site, or the step answers a
// held send it doesn't say stopped. A frame that leaves while the step
// answers clean is a send no one was asked about.
func TestAFrameAStepSendsOnASocketOpenedAtLoadIsNeverAnsweredClean(t *testing.T) {
	r := newFenceRig(t)
	html := `<script>window.live = new WebSocket('wss://shop.example/live');</script>` +
		`<button type=button onclick="live.send('remove item 1')">Go</button>`
	err := r.click(t, html, "Go")
	time.Sleep(700 * time.Millisecond)
	r.mu.Lock()
	arrived := strings.Join(r.arrived, "\n")
	r.mu.Unlock()
	if !strings.Contains(arrived, "FRAME shop.example remove item 1") {
		return
	}
	var held *browser.HeldSendError
	if !errors.As(err, &held) || held.Stopped() {
		t.Fatalf("a step's frame reached the site through a socket opened at load, and the step answered %v", err)
	}
}
