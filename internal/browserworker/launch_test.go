package browserworker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// The browser's every way out is the proxy: the proxy flag, no bypass for
// loopback, and WebRTC's UDP confined to it (the review of
// kiff/planque#89: a STUN or TURN candidate would otherwise go around an
// HTTP proxy to any address).
func TestLaunchArgsSendEverythingThroughTheProxy(t *testing.T) {
	args := launchArgs("/usr/bin/chromium", "/tmp/profile", "127.0.0.1:9999")
	for _, want := range []string{
		"--proxy-server=http://127.0.0.1:9999",
		"--proxy-bypass-list=<-loopback>",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--site-per-process",
		"--remote-debugging-pipe",
		"--user-data-dir=/tmp/profile",
		"--headless=new",
	} {
		if !slices.Contains(args, want) {
			t.Errorf("the browser isn't launched with %s: %v", want, args)
		}
	}
}

// The image's browser is Chromium's headless shell, which is headless by
// itself and takes plain --headless; a full Chromium keeps the new headless
// mode. Either way the proxy flags are the same.
func TestLaunchArgsFitTheBrowser(t *testing.T) {
	for path, want := range map[string]string{
		"/usr/bin/chromium-headless-shell":  "--headless",
		"/opt/chrome/chrome-headless-shell": "--headless",
		"/usr/bin/chromium":                 "--headless=new",
		"/usr/bin/google-chrome":            "--headless=new",
	} {
		args := launchArgs(path, "/tmp/profile", "127.0.0.1:9999")
		if args[0] != want {
			t.Errorf("%s is launched with %s, want %s", path, args[0], want)
		}
		if !slices.Contains(args, "--proxy-server=http://127.0.0.1:9999") || !slices.Contains(args, "--proxy-bypass-list=<-loopback>") {
			t.Errorf("%s isn't sent through the proxy: %v", path, args)
		}
		if want == "--headless" && slices.Contains(args, "--headless=new") {
			t.Errorf("the headless shell is also given --headless=new: %v", args)
		}
	}
}

// Inside the real browser: a page that tries WebRTC, with a STUN server
// at a private address and a remote candidate on loopback (a UDP trap),
// gets no peer connection at all, and the browser sends the trap nothing:
// no UDP leaves the browser. (With the policy flag alone, the browser
// sent the trap 57 STUN packets; hence the script in attach.)
func TestWorkerWebRTCProbesNoAddress(t *testing.T) {
	w, s := worker(t), shop(t)
	trap, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer trap.Close()
	var packets atomic.Int32
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := trap.ReadFromUDP(buf); err != nil {
				return
			}
			packets.Add(1)
		}
	}()
	port := trap.LocalAddr().(*net.UDPAddr).Port
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	if _, err := sess.Open(ctx, s.URL+"/item/pen"); err != nil {
		t.Fatal(err)
	}
	probe := fmt.Sprintf(`new Promise(done => {
		const found = [];
		let pc;
		try { pc = new RTCPeerConnection({iceServers: [{urls: ['stun:10.0.0.7:3478', 'stun:169.254.169.254:3478']}]}); }
		catch (e) { done(JSON.stringify(['error: ' + e])); return; }
		pc.onicecandidate = e => { if (e.candidate) found.push(e.candidate.candidate); };
		pc.createDataChannel('probe');
		pc.createOffer().then(o => pc.setLocalDescription(o)).then(() => {
			// A remote peer on loopback: the browser would send STUN checks to it.
			const sdp = 'v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\nc=IN IP4 127.0.0.1\r\na=mid:0\r\na=ice-ufrag:trap\r\na=ice-pwd:trapxtrapxtrapxtrapxtrap\r\na=fingerprint:sha-256 ' + 'AB:'.repeat(31) + 'AB\r\na=setup:passive\r\na=sctp-port:5000\r\n';
			return pc.setRemoteDescription({type: 'answer', sdp});
		}).then(() => pc.addIceCandidate({candidate: 'candidate:1 1 udp 2130706431 127.0.0.1 %d typ host', sdpMid: '0'}))
		.catch(e => found.push('error: ' + e));
		setTimeout(() => done(JSON.stringify(found)), 3500);
	})`, port)
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	in := sess.(*session)
	if err := in.c.call(ctx, in.sid, "Runtime.evaluate", map[string]any{"expression": probe, "returnByValue": true, "awaitPromise": true}, &ev); err != nil {
		t.Fatal(err)
	}
	var found []string
	if err := json.Unmarshal([]byte(ev.Result.Value), &found); err != nil {
		t.Fatalf("the probe's answer: %q", ev.Result.Value)
	}
	// The page gets no peer connection; nothing else is gathered.
	if len(found) != 1 || !strings.HasPrefix(found[0], "error:") || !strings.Contains(found[0], "RTCPeerConnection") {
		t.Errorf("WebRTC answered the page: %v", found)
	}
	if n := packets.Load(); n != 0 {
		t.Errorf("the browser sent %d UDP packets to the trap", n)
	}
}

// A cross-site iframe is its own target under site isolation: WebRTC is
// gone there too, before its script runs, and the trap gets nothing. The
// page on 127.0.0.1 embeds a frame from localhost, another site to the
// browser. (kiff/planque#89, round 2.)
func TestWorkerWebRTCIsGoneInACrossSiteFrame(t *testing.T) {
	w, s := worker(t), shop(t)
	trap, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer trap.Close()
	var packets atomic.Int32
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := trap.ReadFromUDP(buf); err != nil {
				return
			}
			packets.Add(1)
		}
	}()
	port := trap.LocalAddr().(*net.UDPAddr).Port
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	inner := strings.Replace(s.URL, "127.0.0.1", "localhost", 1) + "/inner"
	if _, err := sess.Open(ctx, s.URL+"/frame?src="+inner); err != nil {
		t.Fatal(err)
	}
	in := sess.(*session)
	// The frame's own target, attached by the browser: run the probe in it.
	var targets struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			URL      string `json:"url"`
		} `json:"targetInfos"`
	}
	if err := in.c.call(ctx, "", "Target.getTargets", nil, &targets); err != nil {
		t.Fatal(err)
	}
	frameTarget := ""
	for _, ti := range targets.TargetInfos {
		if ti.Type == "iframe" && strings.Contains(ti.URL, "localhost") {
			frameTarget = ti.TargetID
		}
	}
	if frameTarget == "" {
		t.Fatalf("no cross-site frame target: %+v (site isolation off?)", targets.TargetInfos)
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := in.c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": frameTarget, "flatten": true}, &attached); err != nil {
		t.Fatal(err)
	}
	probe := fmt.Sprintf(`new Promise(done => {
		const found = [];
		let pc;
		try { pc = new RTCPeerConnection({iceServers: [{urls: ['stun:10.0.0.7:3478']}]}); }
		catch (e) { done(JSON.stringify(['error: ' + e])); return; }
		pc.onicecandidate = e => { if (e.candidate) found.push(e.candidate.candidate); };
		pc.createDataChannel('probe');
		pc.createOffer().then(o => pc.setLocalDescription(o)).then(() => {
			const sdp = 'v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\nc=IN IP4 127.0.0.1\r\na=mid:0\r\na=ice-ufrag:trap\r\na=ice-pwd:trapxtrapxtrapxtrapxtrap\r\na=fingerprint:sha-256 ' + 'AB:'.repeat(31) + 'AB\r\na=setup:passive\r\na=sctp-port:5000\r\n';
			return pc.setRemoteDescription({type: 'answer', sdp});
		}).then(() => pc.addIceCandidate({candidate: 'candidate:1 1 udp 2130706431 127.0.0.1 %d typ host', sdpMid: '0'}))
		.catch(e => found.push('error: ' + e));
		setTimeout(() => done(JSON.stringify(found)), 3500);
	})`, port)
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := in.c.call(ctx, attached.SessionID, "Runtime.evaluate", map[string]any{"expression": probe, "returnByValue": true, "awaitPromise": true}, &ev); err != nil {
		t.Fatal(err)
	}
	var found []string
	if err := json.Unmarshal([]byte(ev.Result.Value), &found); err != nil {
		t.Fatalf("the frame's answer: %q", ev.Result.Value)
	}
	if len(found) != 1 || !strings.HasPrefix(found[0], "error:") || !strings.Contains(found[0], "RTCPeerConnection") {
		t.Errorf("WebRTC answered the frame: %v", found)
	}
	if n := packets.Load(); n != 0 {
		t.Errorf("the frame sent %d UDP packets to the trap", n)
	}
}

// A tap lands where the frame says: the frame is the browser's own pixels
// (its size is the window's), and a tap at an element's centre in those
// pixels focuses it, so what is typed next goes there. (The
// review of kiff/planque#95: the view maps taps by the frame's size.)
func TestWorkerTapLandsWhereTheFrameSays(t *testing.T) {
	w, s := worker(t), shop(t)
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	if _, err := sess.Open(ctx, s.URL+"/login"); err != nil {
		t.Fatal(err)
	}
	frame, err := sess.Frame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	in := sess.(*session)
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	// The frame is the viewport's size, which is not the window flag's
	// (the window holds more than the page): the view maps taps by the
	// frame's own size for this reason.
	if err := in.c.call(ctx, in.sid, "Runtime.evaluate", map[string]any{"expression": `window.innerWidth + "x" + window.innerHeight`, "returnByValue": true}, &ev); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%dx%d", cfg.Width, cfg.Height); got != ev.Result.Value {
		t.Fatalf("the frame's size %s isn't the viewport's %s", got, ev.Result.Value)
	}
	if err := in.c.call(ctx, in.sid, "Runtime.evaluate", map[string]any{"expression": `(() => { const r = document.querySelector('[name=user]').getBoundingClientRect(); return JSON.stringify({x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2)}); })()`, "returnByValue": true}, &ev); err != nil {
		t.Fatal(err)
	}
	var at struct{ X, Y int }
	if err := json.Unmarshal([]byte(ev.Result.Value), &at); err != nil {
		t.Fatal(err)
	}
	if err := sess.Input(ctx, browser.Input{Kind: "tap", X: at.X, Y: at.Y}); err != nil {
		t.Fatal(err)
	}
	if err := sess.Input(ctx, browser.Input{Kind: "type", Text: "ana@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := in.c.call(ctx, in.sid, "Runtime.evaluate", map[string]any{"expression": `document.querySelector('[name=user]').value + '|' + document.activeElement.name`, "returnByValue": true}, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Result.Value != "ana@example.com|user" {
		t.Errorf("after a tap on the email field and typing: %q", ev.Result.Value)
	}
}

// The browser never reaches for a system keychain or keyring: on a Mac its
// login keychain would show a password prompt to whoever is at it. Both
// kinds of Chromium get the flags.
func TestLaunchArgsUseNoSystemKeychain(t *testing.T) {
	for _, path := range []string{"/usr/bin/chromium-headless-shell", "/usr/bin/chromium", "/Applications/Chromium.app/Contents/MacOS/Chromium"} {
		args := launchArgs(path, "/tmp/profile", "127.0.0.1:9999")
		for _, want := range []string{"--use-mock-keychain", "--password-store=basic"} {
			if !slices.Contains(args, want) {
				t.Errorf("%s isn't launched with %s: %v", path, want, args)
			}
		}
		if args[len(args)-1] != "about:blank" {
			t.Errorf("%s: the first page isn't last: %v", path, args)
		}
	}
}

// A browse session's profile starts with its password manager off, so the
// browser never offers to save what a sign-in form was given.
func TestABrowseSessionsPasswordManagerIsOff(t *testing.T) {
	path, err := chromePath("")
	if err != nil {
		t.Skip(err)
	}
	c, err := launch(context.Background(), path, "127.0.0.1:9", false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.stop()
	raw, err := os.ReadFile(filepath.Join(c.dir, "Default", "Preferences"))
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Credentials *bool `json:"credentials_enable_service"`
		Profile     struct {
			PasswordManager *bool `json:"password_manager_enabled"`
		} `json:"profile"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Credentials == nil || *p.Credentials || p.Profile.PasswordManager == nil || *p.Profile.PasswordManager {
		t.Fatalf("the profile's password settings: %s", raw)
	}
}
