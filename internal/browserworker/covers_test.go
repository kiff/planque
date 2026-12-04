package browserworker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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

// Every password shows only as the cover: one in the page, one inside a
// closed shadow root, one in a modal dialog; a frame from another site is
// covered whole; the rest of the page shows.
func TestAPictureCoversEverySecretField(t *testing.T) {
	r := newViewRig(t)
	img, why := r.picture(t, coverStyle+`
<div class=s style="left:600px;top:20px" id=plain>Shown</div>
<form><input type=hidden name=csrf value="a8f3k2m9q7w1e5r4t6y8u0i2o4p6s8d0"></form>
<input class=s type=password style="left:20px;top:20px" value="hunter2">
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
	}{{"the password", 120, 40}, {"the closed shadow root's password", 120, 200}, {"the other site's frame", 400, 150}, {"the dialog's password", 1000, 320}} {
		if !covered(img, p.x, p.y) {
			r, g, b, _ := img.At(p.x, p.y).RGBA()
			t.Errorf("%s isn't covered: %02x%02x%02x", p.name, r>>8, g>>8, b>>8)
		}
	}
	if !red(img, 700, 40) {
		t.Errorf("the page's own red block doesn't show")
	}
}

// A password the page shows as text, by its own toggle, after load, is still
// covered: in the page, in an open shadow root and in a closed one (the
// worker watches each root as it's made). So is a text field known only by
// its <label>, by for or around it, in another language.
func TestAPictureCoversAPasswordShownAsText(t *testing.T) {
	r := newViewRig(t)
	img, why := r.picture(t, coverStyle+`
<div class=s style="left:600px;top:20px">Shown</div>
<input class=s id=light name=login_secret type=password style="left:20px;top:20px" value="hunter2">
<div id=open style="position:absolute;left:20px;top:100px"></div>
<div id=closed style="position:absolute;left:20px;top:180px"></div>
<label for=fr style="position:absolute;left:300px;top:0">Mot de passe</label><input class=s id=fr style="left:300px;top:20px" value="hunter3">
<label style="position:absolute;left:300px;top:100px"><input class=s name=x style="position:static;display:block" value="hunter4">비밀번호를 입력하세요</label>
<script>
const field = '<input name=login_secret type=password style="width:200px;height:40px;background:#f00;border:0" value="hunter5">';
const o = document.getElementById('open').attachShadow({mode: 'open'});
o.innerHTML = field;
const c = document.getElementById('closed').attachShadow({mode: 'closed'});
c.innerHTML = field;
setTimeout(() => {
  document.getElementById('light').type = 'text';
  o.querySelector('input').type = 'text';
  c.querySelector('input').type = 'text';
}, 0);
</script>`)
	if why != "" {
		t.Fatalf("no picture: %s", why)
	}
	for _, p := range []struct {
		name string
		x, y int
	}{{"the page's shown password", 120, 40}, {"the open root's shown password", 120, 120}, {"the closed root's shown password", 120, 200}, {"the field labelled Mot de passe", 400, 40}, {"the field inside a Korean label", 400, 120}} {
		if !covered(img, p.x, p.y) {
			r, g, b, _ := img.At(p.x, p.y).RGBA()
			t.Errorf("%s isn't covered: %02x%02x%02x", p.name, r>>8, g>>8, b>>8)
		}
	}
	if !red(img, 700, 40) {
		t.Errorf("the page's own red block doesn't show")
	}
}

// A field inside 5,000 nested labels is read in bounded time: each reader
// takes its first 8 labels, each cut to 256 characters, where read whole
// their text grew with the square of their number. The field is still a
// password by its first label. In Chromium, both page reads finish and give
// no value; the picture's walk can't read a page that deep (CDP's own
// nesting bound), so there's no picture, never one that shows the field.
func TestFiveThousandNestedLabelsAreReadInBoundedTime(t *testing.T) {
	const n = 5000
	// The cover walk's labels, on the tree CDP would give.
	field := &domNode{NodeType: 1, LocalName: "input", BackendNodeID: 1}
	node := field
	for i := 0; i < n; i++ {
		text := strings.Repeat("x", 300)
		if i == n-1 {
			text = "Mot de passe " + text
		}
		node = &domNode{NodeType: 1, LocalName: "label", BackendNodeID: 2 + i, Children: []*domNode{{NodeType: 3, NodeValue: text}, node}}
	}
	start := time.Now()
	labels := labelTexts(&domNode{NodeType: 9, Children: []*domNode{node}})
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("labelTexts took %v", took)
	}
	if got := labels[1]; utf8.RuneCountInString(got) > browser.LookLabelsMost*(browser.LookLabelChars+1) || !strings.HasPrefix(got, " Mot de passe ") {
		t.Errorf("the field's label text: %d characters, %.40q…", utf8.RuneCountInString(got), got)
	}
	if k := browser.SecretKind("text", "", "", "", "", "", "", labels[1], false); k != "password" {
		t.Errorf("the field is %q by its labels", k)
	}

	r := newViewRig(t)
	page := coverStyle + `<div id=d></div><script>
let html = '<input class=s style="left:20px;top:20px" value="hunter7">';
for (let i = 1; i < ` + strconv.Itoa(n) + `; i++) html = '<label>' + 'x'.repeat(300) + html + '</label>';
document.getElementById('d').innerHTML = '<label>Mot de passe ' + html + '</label>';
</script>`
	start = time.Now()
	img, why := r.picture(t, page)
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the picture took %v", took)
	}
	if why == "" && !covered(img, 120, 40) {
		t.Errorf("a picture shows the field")
	}
	start = time.Now()
	p, err := r.sess.Open(context.Background(), "https://shop.example/tv")
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the read took %v", took)
	}
	if all, _ := json.Marshal(p); bytes.Contains(all, []byte("hunter7")) {
		t.Errorf("the field's value is in the read")
	}
}

// On a page that scrolls, the covers sit where the fields are, to their left
// edge: the picture is scaled by the window's width, scrollbar and all (where
// a Chromium shows one: browser.PictureScale's test holds that case).
func TestAPictureOfAScrollingPageCoversToTheEdge(t *testing.T) {
	r := newViewRig(t)
	// The page also redefines its own innerWidth: the scale is read where it can't.
	img, why := r.picture(t, coverStyle+`
<div style="height:3000px"></div>
<input class=s type=password style="left:1060px;top:600px" value="hunter2">
<script>Object.defineProperty(window, 'innerWidth', {get: () => 1265}); Object.defineProperty(window, 'innerHeight', {get: () => 400});</script>`)
	if why != "" {
		t.Fatalf("no picture: %s", why)
	}
	for _, x := range []int{1061, 1064, 1160, 1250} {
		if !covered(img, x, 620) {
			r, g, b, _ := img.At(x, 620).RGBA()
			t.Errorf("the password isn't covered at x=%d: %02x%02x%02x", x, r>>8, g>>8, b>>8)
		}
	}
	if covered(img, 1050, 620) {
		t.Errorf("the cover starts left of the field")
	}
}

// No picture of a page whose covers can't be trusted, that takes a payment or
// shows a card field (filled or empty, anywhere the walk reaches), with a
// code field, or whose text holds a card number: tafs' vectors/page-look.json.
func TestAPictureIsRefusedWhenItCantBeCovered(t *testing.T) {
	r := newViewRig(t)
	for _, c := range []struct{ name, html, want string }{
		{"a password field that keeps moving", coverStyle + `<input class=s type=password id=p style="left:0;top:0"><script>let x = 0; setInterval(() => { x = (x + 7) % 900; document.getElementById('p').style.left = x + 'px'; }, 4);</script>`, browser.LookUncovered},
		{"a checkout", `<form action="/checkout/place"><input name=email><button>Place order</button></form>`, browser.LookPayment},
		{"a one-time-code field", `<input autocomplete=one-time-code>`, browser.LookCode},
		{"a card expiry's select (always filled)", `<select autocomplete=cc-exp-month><option>04</option></select>`, browser.LookPayment},
		{"an empty card number field", `<form><input autocomplete=cc-number></form>`, browser.LookPayment},
		{"a card field known only by its aria-label", `<input aria-label="Card number">`, browser.LookPayment},
		{"an empty card field below the fold", `<div style="height:3000px"></div><input name=cvc>`, browser.LookPayment},
		{"a card field with visibility: hidden still counts", `<input name=cardnumber style="visibility:hidden">`, browser.LookPayment},
		{"a card field in a closed shadow root", `<div id=h></div><script>document.getElementById('h').attachShadow({mode: 'closed'}).innerHTML = '<input autocomplete=cc-number>';</script>`, browser.LookPayment},
		{"a payment provider's frame, by its title", `<iframe src="https://other.example/x" title="Secure payment"></iframe>`, browser.LookPayment},
		{"a PIN field", `<input type=tel name=pin>`, browser.LookCode},
		{"a card field outranks a code field", `<input autocomplete=one-time-code><input name=cvv>`, browser.LookPayment},
		{"a card number in the text", `<p>Your card 4242 4242 4242 4242 is saved</p>`, browser.LookSecretText},
		{"a card number split across elements", `<p>Card <span>4242</span><span>4242</span> 4242 <b>4242</b></p>`, browser.LookSecretText},
		{"a card number in a shown field", `<input name=note value="4242424242424242">`, browser.LookSecretText},
		{"a card number scripted into a field", `<input name=note id=n><script>document.getElementById('n').value = '4242424242424242';</script>`, browser.LookSecretText},
		{"a key scripted into a textarea", `<textarea id=n></textarea><script>document.getElementById('n').value = 'sk_live_51Habcdefghijklmnop';</script>`, browser.LookSecretText},
		{"a card number scripted over a field's default", `<input name=note id=n value="hello"><script>document.getElementById('n').value = '4242 4242 4242 4242';</script>`, browser.LookSecretText},
		{"a key in a closed shadow root", `<div id=h></div><script>document.getElementById('h').attachShadow({mode: 'closed'}).innerHTML = '<code>sk_live_51Habcdefghijklmnop</code>';</script>`, browser.LookSecretText},
		{"an IBAN in the text", `<p>Pay to GB82 WEST 1234 5698 7654 32</p>`, browser.LookSecretText},
	} {
		if _, why := r.picture(t, c.html); why != c.want {
			t.Errorf("%s: %q, want %q", c.name, why, c.want)
		}
	}
}

// A secret set into a shown field after the page loaded, as a step's typing
// sets it (Runtime.evaluate), is read from the field's live value: no picture.
// That the walk sees the live value is Chromium's behaviour, pinned here.
// A card or code field that isn't drawn (display: none) shows nothing, so it
// doesn't keep the picture back; a password next to it is still covered.
func TestAFieldThatIsntDrawnDoesntRefuse(t *testing.T) {
	r := newViewRig(t)
	img, why := r.picture(t, coverStyle+`
<input autocomplete=cc-number style="display:none"><input name=otp style="display:none">
<input class=s type=password style="left:20px;top:20px">`)
	if why != "" {
		t.Fatalf("no picture: %s", why)
	}
	if !covered(img, 120, 40) {
		t.Error("the password isn't covered")
	}
}

func TestAPictureReadsAFieldsLiveValue(t *testing.T) {
	r := newViewRig(t)
	ctx := context.Background()
	for _, c := range []struct{ name, html, value string }{
		{"a card number typed into a field", `<input name=note id=n>`, "4242424242424242"},
		{"a key typed into a textarea", `<textarea id=n></textarea>`, "sk_live_51Habcdefghijklmnop"},
		{"a card number typed over a field's default", `<input name=note id=n value="hello">`, "4242 4242 4242 4242"},
	} {
		r.page.Store(c.html)
		if _, err := r.sess.Open(ctx, "https://shop.example/tv"); err != nil {
			t.Fatal(err)
		}
		if _, why, err := r.sess.Covered(ctx, "", 0); err != nil || why != "" {
			t.Fatalf("%s: before typing, %v %q", c.name, err, why)
		}
		js := `(() => { const e = document.getElementById('n'); e.focus(); e.value = ` + strconv.Quote(c.value) + `; e.dispatchEvent(new Event('input', {bubbles: true})); })()`
		if err := r.sess.c.call(ctx, r.sess.sid, "Runtime.evaluate", map[string]any{"expression": js}, nil); err != nil {
			t.Fatal(err)
		}
		if _, why, err := r.sess.Covered(ctx, "", 0); err != nil || why != browser.LookSecretText {
			t.Errorf("%s: %v %q, want %q", c.name, err, why, browser.LookSecretText)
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
