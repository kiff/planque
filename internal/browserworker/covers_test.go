package browserworker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// picture loads html at https://shop.example/tv and takes its covered picture.
func (r *viewRig) picture(t *testing.T, html string) (image.Image, string) {
	t.Helper()
	ctx := context.Background()
	r.page.Store(html)
	if _, err := r.sess.Open(ctx, "https://shop.example/tv"); err != nil {
		t.Fatal(err)
	}
	jpg, why, err := r.sess.Covered(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if why != "" {
		return nil, why
	}
	if len(jpg) == 0 || len(jpg) > browser.LookMaxBytes {
		t.Fatalf("a picture of %d bytes", len(jpg))
	}
	img, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() > browser.LookMaxWidth {
		t.Fatalf("a picture %d px wide", img.Bounds().Dx())
	}
	return img, ""
}

// covered says the picture is the covers' ink at CSS point (x, y) (the window
// is 1280 wide, so a CSS pixel is a picture pixel), and red says it shows the
// page's red there.
func covered(img image.Image, x, y int) bool {
	r, g, b, _ := img.At(x, y).RGBA()
	near := func(v uint32, want uint32) bool { d := int(v>>8) - int(want); return d > -24 && d < 24 }
	return near(r, 0x20) && near(g, 0x20) && near(b, 0x20)
}

func red(img image.Image, x, y int) bool {
	r, g, b, _ := img.At(x, y).RGBA()
	return r>>8 > 0xc0 && g>>8 < 0x50 && b>>8 < 0x50
}

const coverStyle = `<style>body{margin:0;background:#fff} .s{position:absolute;width:200px;height:40px;background:#f00;border:0}</style>`

// Every secret field shows only as the cover: a password, a card number, one
// inside a closed shadow root, one in a modal dialog; a frame from another
// site is covered whole; the rest of the page shows.
func TestAPictureCoversEverySecretField(t *testing.T) {
	r := newViewRig(t)
	img, why := r.picture(t, coverStyle+`
<div class=s style="left:600px;top:20px" id=plain>Shown</div>
<form><input type=hidden name=csrf value="a8f3k2m9q7w1e5r4t6y8u0i2o4p6s8d0"></form>
<input class=s type=password style="left:20px;top:20px" value="hunter2">
<form><input class=s autocomplete=cc-number style="left:20px;top:100px"></form>
<div id=host style="position:absolute;left:20px;top:180px"></div>
<iframe src="https://other.example/x" style="position:absolute;left:300px;top:100px;width:200px;height:100px;border:0;background:#f00"></iframe>
<dialog id=d style="position:fixed;left:900px;top:300px;margin:0;padding:0;border:0"><input class=s type=password style="position:static;display:block"></dialog>
<script>
const s = document.getElementById('host').attachShadow({mode: 'closed'});
s.innerHTML = '<input type=password style="width:200px;height:40px;background:#f00;border:0">';
document.getElementById('d').showModal();
</script>`)
	if why != "" {
		t.Fatalf("no picture: %s", why)
	}
	for _, p := range []struct {
		name string
		x, y int
	}{{"the password", 120, 40}, {"the card number", 120, 120}, {"the closed shadow root's password", 120, 200}, {"the other site's frame", 400, 150}, {"the dialog's password", 1000, 320}} {
		if !covered(img, p.x, p.y) {
			r, g, b, _ := img.At(p.x, p.y).RGBA()
			t.Errorf("%s isn't covered: %02x%02x%02x", p.name, r>>8, g>>8, b>>8)
		}
	}
	if !red(img, 700, 40) {
		t.Errorf("the page's own red block doesn't show")
	}
}

// No picture of a page whose covers can't be trusted, that takes a payment,
// with a one-time-code field, or whose text holds a card number.
func TestAPictureIsRefusedWhenItCantBeCovered(t *testing.T) {
	r := newViewRig(t)
	for _, c := range []struct{ name, html, want string }{
		{"a password field that keeps moving", coverStyle + `<input class=s type=password id=p style="left:0;top:0"><script>let x = 0; setInterval(() => { x = (x + 7) % 900; document.getElementById('p').style.left = x + 'px'; }, 4);</script>`, browser.LookUncovered},
		{"a checkout", `<form action="/checkout/place"><input name=email><button>Place order</button></form>`, browser.LookPayment},
		{"a one-time-code field", `<input autocomplete=one-time-code>`, browser.LookCode},
		{"a card number in the text", `<p>Your card 4242 4242 4242 4242 is saved</p>`, browser.LookSecretText},
		{"a card number split across elements", `<p>Card <span>4242</span><span>4242</span> 4242 <b>4242</b></p>`, browser.LookSecretText},
		{"a card number in a shown field", `<input name=note value="4242424242424242">`, browser.LookSecretText},
		{"a key in a closed shadow root", `<div id=h></div><script>document.getElementById('h').attachShadow({mode: 'closed'}).innerHTML = '<code>sk_live_51Habcdefghijklmnop</code>';</script>`, browser.LookSecretText},
		{"an IBAN in the text", `<p>Pay to GB82 WEST 1234 5698 7654 32</p>`, browser.LookSecretText},
	} {
		if _, why := r.picture(t, c.html); why != c.want {
			t.Errorf("%s: %q, want %q", c.name, why, c.want)
		}
	}
}

// A picture fits the bytes it's asked for, as the phone's frames are.
func TestAPictureFitsItsBytes(t *testing.T) {
	r := newViewRig(t)
	ctx := context.Background()
	noise := `<canvas id=c width=1280 height=900></canvas><script>const x = document.getElementById('c').getContext('2d'); for (let i = 0; i < 40000; i++) { x.fillStyle = '#' + Math.floor(Math.random()*0xffffff).toString(16).padStart(6, '0'); x.fillRect(Math.random()*1280, Math.random()*900, 6, 6); }</script>`
	r.page.Store(coverStyle + noise)
	if _, err := r.sess.Open(ctx, "https://shop.example/tv"); err != nil {
		t.Fatal(err)
	}
	jpg, why, err := r.sess.Covered(ctx, "", 300<<10)
	if err != nil || why != "" {
		t.Fatalf("%v %s", err, why)
	}
	if len(jpg) > 300<<10 {
		t.Fatalf("%d bytes, asked for at most %d", len(jpg), 300<<10)
	}
}

// The last picture is held for the phone's watch, as Covered answered it:
// a picture, then a refusal in its place.
func TestTheLastPictureIsHeld(t *testing.T) {
	r := newViewRig(t)
	if _, ok, _ := r.sess.LastCovered(context.Background()); ok {
		t.Fatal("a picture held before any was taken")
	}
	r.picture(t, coverStyle+`<p>A page</p>`)
	h, ok, _ := r.sess.LastCovered(context.Background())
	if !ok || len(h.JPEG) == 0 || h.Why != "" || h.At.IsZero() {
		t.Fatalf("after a picture: %v %d %q", ok, len(h.JPEG), h.Why)
	}
	r.picture(t, `<input autocomplete=one-time-code>`)
	if h, _, _ := r.sess.LastCovered(context.Background()); h.JPEG != nil || h.Why != browser.LookCode {
		t.Fatalf("after a refusal: %d bytes, %q", len(h.JPEG), h.Why)
	}
}

// Over the worker's API, the last picture is read while a call holds the
// session (a step running), and reading it doesn't keep the session alive.
func TestTheLastPictureIsReadWhileAStepRuns(t *testing.T) {
	w, s := worker(t), shop(t)
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: w, KeySHA256: hex.EncodeToString(sum[:]), Idle: time.Minute}
	api := httptest.NewServer(srv.Handler())
	defer api.Close()
	defer srv.Shutdown(context.Background())
	ctx := context.Background()
	c := &browser.Client{URL: api.URL, Key: "worker-key"}
	sess, err := c.Start(ctx, browser.Start{Grant: "grt_x"})
	if err != nil {
		t.Fatal(err)
	}
	wt := sess.(browser.Watcher)
	if _, ok, err := wt.LastCovered(ctx); ok || err != nil {
		t.Fatalf("before any picture: %v %v", ok, err)
	}
	if _, err := sess.Open(ctx, s.URL+"/"); err != nil {
		t.Fatal(err)
	}
	jpg, why, err := wt.Covered(ctx, "", 300<<10)
	if err != nil || why != "" || len(jpg) == 0 {
		t.Fatalf("a picture: %d bytes, %q, %v", len(jpg), why, err)
	}
	srv.mu.Lock()
	h := srv.sessions[sess.ID()]
	srv.mu.Unlock()
	h.mu.Lock() // a step runs
	srv.mu.Lock()
	last := h.last
	srv.mu.Unlock()
	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	got, ok, err := wt.LastCovered(short)
	cancel()
	srv.mu.Lock()
	still := h.last
	srv.mu.Unlock()
	h.mu.Unlock()
	if err != nil || !ok || !bytes.Equal(got.JPEG, jpg) || got.Why != "" {
		t.Fatalf("read while a step runs: %v %v %d bytes", err, ok, len(got.JPEG))
	}
	if !still.Equal(last) {
		t.Fatal("reading the last picture kept the session alive")
	}
	resumed, _ := c.Resume(ctx, sess.ID())
	if again, ok, _ := resumed.(browser.Watcher).LastCovered(ctx); !ok || !bytes.Equal(again.JPEG, jpg) {
		t.Fatal("a resumed session doesn't read the last picture")
	}
	_, _ = sess.Close(ctx)
	if _, ok, err := wt.LastCovered(ctx); ok || err == nil {
		t.Fatalf("after the session closed: %v %v", ok, err)
	}
}
