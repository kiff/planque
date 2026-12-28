package browserworker

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// newHoldRig is the fence rig whose session holds sends for the person.
func newHoldRig(t *testing.T) *fenceRig {
	t.Helper()
	w, _ := agentWorker(t)
	return newFenceRigWith(t, w, true)
}

// heldBy is the step's held send, failing the test when the step didn't
// answer one.
func heldBy(t *testing.T, err error) *browser.HeldSendError {
	t.Helper()
	var held *browser.HeldSendError
	if !errors.As(err, &held) {
		t.Fatalf("the step answered %v, not a held send", err)
	}
	return held
}

// arrivedNow is what reached the rig's servers.
func (r *fenceRig) arrivedNow() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.arrived...)
}

// waitArrived waits a moment for n sends to have arrived.
func (r *fenceRig) waitArrived(n int) []string {
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) && len(r.arrivedNow()) < n {
		time.Sleep(50 * time.Millisecond)
	}
	return r.arrivedNow()
}

const jsonSend = `<button onclick="fetch('/submit?ref=7', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({qty: 500, note: 'shown 5', card: {iban: 'FR7630006000011234567890189'}})})">Order</button>`

// Exact: a held send waits paused, nothing reaches the site, the view reads
// its fields from the request itself (500 where the page drew 5), and Send it
// lets it go on as held, once: the same method, address and body.
func TestAHeldSendGoesOnExactlyAsHeldOnce(t *testing.T) {
	r := newHoldRig(t)
	ctx := context.Background()
	held := heldBy(t, r.click(t, `<p>Quantity: 5</p>`+jsonSend, "Order"))
	if held.Hold == "" || len(held.Digest) != 64 || held.Unshown != "" || held.Method != "POST" || held.Origin != "https://shop.example" {
		t.Fatalf("the held send: %+v", held)
	}
	time.Sleep(300 * time.Millisecond)
	if got := r.arrivedNow(); len(got) != 0 {
		t.Fatalf("a held send reached the site: %q", got)
	}
	v, err := r.sess.Held(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.Hold != held.Hold || v.Digest != held.Digest || v.Method != "POST" || v.Origin != "https://shop.example" || v.Path != "/submit" {
		t.Fatalf("the view: %+v", v)
	}
	fields := map[string]browser.HeldField{}
	for _, f := range append(v.Fields, v.Query...) {
		fields[f.Name] = f
	}
	if fields["qty"].Value != "500" || fields["note"].Value != "shown 5" || fields["ref"].Value != "7" {
		t.Fatalf("the fields aren't the body's: %+v", v)
	}
	if iban := fields["card.iban"]; !iban.Masked || iban.Value != "" || iban.Length != 27 || iban.Last4 != "0189" {
		t.Fatalf("an IBAN-shaped value isn't masked with its length and last 4: %+v", iban)
	}
	if _, err := r.sess.Release(ctx, held.Hold, held.Digest); err != nil {
		t.Fatal(err)
	}
	got := r.waitArrived(1)
	want := `POST shop.example /submit?ref=7 {"qty":500,"note":"shown 5","card":{"iban":"FR7630006000011234567890189"}}`
	if len(got) != 1 || got[0] != want {
		t.Fatalf("what arrived isn't what was held:\n got %q\nwant %q", got, want)
	}
	// Once: a second Send it finds nothing to release.
	if _, err := r.sess.Release(ctx, held.Hold, held.Digest); !errors.Is(err, browser.ErrHeldGone) {
		t.Fatalf("a second release answered %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := r.arrivedNow(); len(got) != 1 {
		t.Fatalf("a second release sent again: %q", got)
	}
}

// Two presses at once release one request at most.
func TestTwoReleasesAtOnceSendOneRequest(t *testing.T) {
	r := newHoldRig(t)
	ctx := context.Background()
	held := heldBy(t, r.click(t, jsonSend, "Order"))
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = r.sess.Release(ctx, held.Hold, held.Digest)
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, browser.ErrHeldGone) {
			t.Fatalf("a release answered %v", err)
		}
	}
	time.Sleep(500 * time.Millisecond)
	if got := r.arrivedNow(); ok != 1 || len(got) != 1 {
		t.Fatalf("%d releases answered sent and %d requests arrived: %q", ok, len(got), got)
	}
}

// A digest that isn't the hold's sends nothing and fails the hold.
func TestAnotherDigestSendsNothing(t *testing.T) {
	r := newHoldRig(t)
	ctx := context.Background()
	held := heldBy(t, r.click(t, jsonSend, "Order"))
	other := strings.Repeat("0", 64)
	if _, err := r.sess.Release(ctx, held.Hold, other); !errors.Is(err, browser.ErrHeldMismatch) {
		t.Fatalf("another digest answered %v", err)
	}
	if _, err := r.sess.Release(ctx, held.Hold, held.Digest); !errors.Is(err, browser.ErrHeldGone) {
		t.Fatalf("after a wrong digest, the hold's own answered %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := r.arrivedNow(); len(got) != 0 {
		t.Fatalf("something arrived: %q", got)
	}
}

// newHoldRigLogged is newHoldRig with the worker's log kept in buf. The
// log keeps no time: a clock reading like 14:30:41.500 would otherwise
// match a value the test looks for.
func newHoldRigLogged(t *testing.T, buf *lockedBuf) *fenceRig {
	t.Helper()
	w, _ := agentWorker(t)
	w.Logger = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{
		Level: slog.LevelDebug,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	}))
	return newFenceRigWith(t, w, true)
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// From the hold, not the view: the window counts from the hold, and a view
// opened late doesn't extend it. Past it, nothing is sent.
func TestAHeldSendsWindowCountsFromTheHold(t *testing.T) {
	old := holdWindow
	holdWindow = 1500 * time.Millisecond
	t.Cleanup(func() { holdWindow = old })
	r := newHoldRig(t)
	ctx := context.Background()
	held := heldBy(t, r.click(t, jsonSend, "Order"))
	time.Sleep(1100 * time.Millisecond)
	// The view, opened just before the window ends.
	if _, err := r.sess.Held(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond)
	if _, err := r.sess.Release(ctx, held.Hold, held.Digest); !errors.Is(err, browser.ErrHeldGone) && !errors.Is(err, browser.ErrHeldLapsed) {
		t.Fatalf("a release past the hold's window answered %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := r.arrivedNow(); len(got) != 0 {
		t.Fatalf("a lapsed hold sent: %q", got)
	}
}

// Fenced after: what the page sends once its held send is released (a
// retry, a beacon, a second form) is held again, failed, and makes no hold
// of its own until the next act.
func TestWhatAPageSendsAfterAReleaseIsFencedAgain(t *testing.T) {
	r := newHoldRig(t)
	ctx := context.Background()
	page := `<button onclick="fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: '{&quot;a&quot;:1}'}).then(() => fetch('/again', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: '{&quot;b&quot;:2}'}))">Order</button>`
	held := heldBy(t, r.click(t, page, "Order"))
	if _, err := r.sess.Release(ctx, held.Hold, held.Digest); err != nil {
		t.Fatal(err)
	}
	time.Sleep(800 * time.Millisecond)
	got := r.arrivedNow()
	if len(got) != 1 || !strings.HasPrefix(got[0], "POST shop.example /submit ") {
		t.Fatalf("after the release, what arrived: %q", got)
	}
	if r.sess.holdOpen() {
		t.Fatal("the page's second send made a hold of its own")
	}
}

// No input: while a held send waits, the view takes scrolling only, and a
// scroll leaves the fence armed.
func TestAHeldSendsViewTakesScrollingOnly(t *testing.T) {
	r := newHoldRig(t)
	ctx := context.Background()
	heldBy(t, r.click(t, jsonSend, "Order"))
	for _, in := range []browser.Input{{Kind: "tap", X: 10, Y: 10}, {Kind: "type", Text: "x"}, {Kind: "key", Key: "Enter"}, {Kind: "go", URL: "https://shop.example/elsewhere"}} {
		if err := r.sess.Input(ctx, in); !errors.Is(err, errHeldInput) {
			t.Fatalf("%s while a send is held answered %v", in.Kind, err)
		}
	}
	if err := r.sess.Input(ctx, browser.Input{Kind: "scroll", X: 10, Y: 10, DeltaY: 100}); err != nil {
		t.Fatal(err)
	}
	if !r.sess.fence.armed() {
		t.Fatal("a scroll opened the fence")
	}
	if !r.sess.holdOpen() {
		t.Fatal("an input ended the hold")
	}
}

// A password is never handed over: a body tied to a field the page marks
// as a password, by its key, by its value under another key or in the
// query, or because the field holds a value, is failed and says so.
func TestASendTiedToAPasswordIsNeverHandedOver(t *testing.T) {
	const pw = `<input type=password name=pass id=pass>`
	for name, c := range map[string]struct{ page string }{
		// 1: the password field's name as a key, at any depth.
		"its name, nested": {`<input type=password name=secretword><button onclick="fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({a: {secretword: 'x'}})})">Order</button>`},
		// 2: its value under another key, nested.
		"its value under p2": {pw + `<button onclick="document.getElementById('pass').value = 'FR7630006000011234567890189'; fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({x: {p2: document.getElementById('pass').value}})})">Order</button>`},
		// 2: its value as a query value.
		"its value in the query": {pw + `<button onclick="const f = document.getElementById('pass'); f.value = 'hunter22secret'; fetch('/submit?q=' + encodeURIComponent(f.value), {method: 'POST', headers: {'Content-Type': 'application/json'}, body: '{}'})">Order</button>`},
		// 3: a filled password field, whatever is sent.
		"a filled field": {pw + `<button onclick="document.getElementById('pass').value = 'anything'; fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({qty: 1})})">Order</button>`},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHoldRig(t)
			held := heldBy(t, r.click(t, c.page, "Order"))
			if held.Hold != "" || held.Unshown != browser.UnshownPassword {
				t.Fatalf("%s: %+v", name, held)
			}
			if r.sess.holdOpen() {
				t.Fatal("it was kept")
			}
			time.Sleep(300 * time.Millisecond)
			if got := r.arrivedNow(); len(got) != 0 {
				t.Fatalf("it reached the site: %q", got)
			}
		})
	}
}

// Can't be shown, not sent: a body the worker doesn't read in full is
// failed and says so.
func TestABodyThatCantBeReadIsNeverHandedOver(t *testing.T) {
	long := strings.Repeat("a", browser.HeldMaxValue+1)
	for name, script := range map[string]string{
		"a file in parts":         `const d = new FormData(); d.append('a', new File(['1'], 'a.txt')); fetch('/submit', {method: 'POST', body: d})`,
		"plain text":              `fetch('/submit', {method: 'POST', headers: {'Content-Type': 'text/plain'}, body: 'hello'})`,
		"binary":                  `fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/octet-stream'}, body: new Uint8Array([0, 255, 1])})`,
		"too long":                `fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({a: '` + long + `'})})`,
		"too many":                `const o = {}; for (let i = 0; i < 51; i++) o['k' + i] = i; fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(o)})`,
		"a repeated key":          `fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: '{"iban":"DE00 1111","iban":"GB99 2222","amount":"10"}'})`,
		"a repeated key at depth": `fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: '{"to":{"iban":"A"},"to":{"iban":"B"}}'})`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newHoldRig(t)
			held := heldBy(t, r.click(t, `<button onclick="`+strings.ReplaceAll(script, `"`, "&quot;")+`">Order</button>`, "Order"))
			if held.Hold != "" || held.Unshown != browser.UnshownUnreadable {
				t.Fatalf("%s: %+v", name, held)
			}
			time.Sleep(300 * time.Millisecond)
			if got := r.arrivedNow(); len(got) != 0 {
				t.Fatalf("it reached the site: %q", got)
			}
		})
	}
}

// A body in parts with no file is read whole, so its person sees each value.
func TestABodyInPartsIsShownWhole(t *testing.T) {
	r := newHoldRig(t)
	held := heldBy(t, r.click(t, `<button onclick="const d = new FormData(); d.append('a', '1'); fetch('/submit', {method: 'POST', body: d})">Order</button>`, "Order"))
	v, err := r.sess.Held(context.Background())
	if held.Hold == "" || err != nil || len(v.Fields) != 1 || v.Fields[0] != (browser.HeldField{Name: "a", Value: "1"}) {
		t.Fatalf("%+v, the view %+v, %v", held, v, err)
	}
}

// A form's own post (a navigation) is held and released as any send.
func TestAFormsPostIsHeldAndReleased(t *testing.T) {
	r := newHoldRig(t)
	ctx := context.Background()
	held := heldBy(t, r.click(t, `<form method=post action=/submit><input name=qty value=3><button>Order</button></form>`, "Order"))
	if held.Hold == "" {
		t.Fatalf("a form's post wasn't kept: %#v", *held)
	}
	v, err := r.sess.Held(ctx)
	if err != nil || len(v.Fields) != 1 || v.Fields[0] != (browser.HeldField{Name: "qty", Value: "3"}) {
		t.Fatalf("the view: %+v, %v", v, err)
	}
	// The page is mid-navigation: a read of it says so at once, never
	// waited out, and its frames still come.
	t0 := time.Now()
	if _, err := r.sess.Look(ctx); !errors.Is(err, browser.ErrHeldNavigation) || time.Since(t0) > time.Second {
		t.Fatalf("a read of a page whose post is held: %v after %v", err, time.Since(t0))
	}
	if f, err := r.sess.Frame(ctx); err != nil || len(f) == 0 {
		t.Fatalf("a frame of a page whose post is held: %d bytes, %v", len(f), err)
	}
	p, err := r.sess.Release(ctx, held.Hold, held.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.waitArrived(1); len(got) != 1 || got[0] != "POST shop.example /submit qty=3" {
		t.Fatalf("what arrived: %q", got)
	}
	if p.Title != "Sent" {
		t.Fatalf("the page after: %q", p.Title)
	}
}

// The page gives up: a held send whose page moved on is gone, and Send it
// sends nothing.
func TestAHeldSendWhosePageMovedOnSendsNothing(t *testing.T) {
	r := newHoldRig(t)
	ctx := context.Background()
	page := `<button onclick="const c = new AbortController(); setTimeout(() => c.abort(), 300); fetch('/submit', {method: 'POST', signal: c.signal, headers: {'Content-Type': 'application/json'}, body: '{&quot;a&quot;:1}'}).catch(() => {})">Order</button>`
	held := heldBy(t, r.click(t, page, "Order"))
	time.Sleep(800 * time.Millisecond)
	if _, err := r.sess.Release(ctx, held.Hold, held.Digest); !errors.Is(err, browser.ErrHeldGone) {
		t.Fatalf("releasing a send its page gave up answered %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := r.arrivedNow(); len(got) != 0 {
		t.Fatalf("it reached the site: %q", got)
	}
}

// A send to a payment host is never kept for the person: it's failed, as
// before.
func TestASendToAPaymentHostIsNeverKept(t *testing.T) {
	var f sendFence
	f.init([]string{"shop.example", "pay.stripe.com"}, nil, true)
	f.step(nil)
	block, first := f.check("POST", "https://pay.stripe.com/v1/x", true, true)
	if !block || first != nil {
		t.Fatalf("a send to a payment host: blocked %v, kept for the person %v", block, first != nil)
	}
	f.step(nil)
	if block, first := f.check("POST", "https://shop.example/x", true, true); !block || first == nil {
		t.Fatalf("a send to a site: blocked %v, kept for the person %v", block, first != nil)
	}
	f.decided(&browser.HeldSendError{}, "", "", "")
	f.step(nil)
	if block, first := f.check("OPTIONS", "https://shop.example/x", false, true); !block || first != nil {
		t.Fatalf("a preflight: blocked %v, kept for the person %v", block, first != nil)
	}
}

// Another hold's digest: hold A is failed, the next act's send is hold B,
// and Send it on B with A's digest sends nothing.
func TestAnEarlierHoldsDigestDoesntReleaseTheNext(t *testing.T) {
	r := newHoldRig(t)
	ctx := context.Background()
	a := heldBy(t, r.click(t, jsonSend, "Order"))
	if err := r.sess.Drop(ctx, a.Hold); err != nil {
		t.Fatal(err)
	}
	page := `<button onclick="fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: '{&quot;qty&quot;:2}'})">Again</button>`
	b := heldBy(t, r.click(t, page, "Again"))
	if b.Hold == "" || b.Hold == a.Hold || b.Digest == a.Digest {
		t.Fatalf("hold B: %+v, hold A: %+v", b, a)
	}
	if _, err := r.sess.Release(ctx, b.Hold, a.Digest); !errors.Is(err, browser.ErrHeldMismatch) {
		t.Fatalf("B with A's digest answered %v", err)
	}
	if _, err := r.sess.Release(ctx, a.Hold, a.Digest); !errors.Is(err, browser.ErrHeldGone) {
		t.Fatalf("A after its drop answered %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := r.arrivedNow(); len(got) != 0 {
		t.Fatalf("something arrived: %q", got)
	}
}

// The last 4 stay in the view: the worker's log holds none of a masked
// value's characters, nor any field's value.
func TestAMaskedValueStaysInTheView(t *testing.T) {
	var buf lockedBuf
	r := newHoldRigLogged(t, &buf)
	ctx := context.Background()
	held := heldBy(t, r.click(t, jsonSend, "Order"))
	if _, err := r.sess.Held(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.sess.Drop(ctx, held.Hold); err != nil {
		t.Fatal(err)
	}
	log := buf.String()
	if !strings.Contains(log, "a held send was kept") {
		t.Fatalf("the log isn't this rig's:\n%s", log)
	}
	for _, v := range []string{"0189", "FR76", "shown 5", "500"} {
		if strings.Contains(log, v) {
			t.Fatalf("the log holds %q:\n%s", v, log)
		}
	}
}

// Don't send and Not now: Drop fails the paused request, and nothing
// arrives.
func TestADroppedHeldSendSendsNothing(t *testing.T) {
	r := newHoldRig(t)
	ctx := context.Background()
	held := heldBy(t, r.click(t, jsonSend, "Order"))
	if err := r.sess.Drop(ctx, held.Hold); err != nil {
		t.Fatal(err)
	}
	if r.sess.holdOpen() {
		t.Fatal("the hold is still open")
	}
	time.Sleep(500 * time.Millisecond)
	if got := r.arrivedNow(); len(got) != 0 {
		t.Fatalf("a dropped send arrived: %q", got)
	}
}

// A session that doesn't hold sends fails a held send as before.
func TestASessionThatDoesntHoldSendsFailsThemAsBefore(t *testing.T) {
	r := newFenceRig(t)
	held := heldBy(t, r.click(t, jsonSend, "Order"))
	if held.Hold != "" || held.Unshown != "" || r.sess.holdOpen() {
		t.Fatalf("%+v", held)
	}
}

// The name rules of held.js are page.js's.
func TestHeldJSNamesAreThePageReadsNames(t *testing.T) {
	for _, name := range []string{"PASSWORD_NAMES", "CARD_NAMES", "CODE_NAMES"} {
		line := func(src string) string {
			i := strings.Index(src, "const "+name+" = ")
			if i < 0 {
				t.Fatalf("%s isn't there", name)
			}
			return src[i : i+strings.Index(src[i:], "\n")]
		}
		if line(heldJS) != line(pageJS) {
			t.Fatalf("%s differs:\n held.js %s\n page.js %s", name, line(heldJS), line(pageJS))
		}
	}
}

// The session isn't ended for being idle while a send waits, or while
// planque keeps it.
func TestAHeldOrKeptSessionOutlivesItsIdleTime(t *testing.T) {
	r := newHoldRig(t)
	if !time.Now().After(r.sess.keptUntil()) {
		t.Fatal("a session with no hold and no keep is kept")
	}
	if err := r.sess.Keep(context.Background(), time.Now().Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if k := time.Until(r.sess.keptUntil()); k < 4*time.Minute {
		t.Fatalf("kept for %v", k)
	}
	if err := r.sess.Keep(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if k := time.Until(r.sess.keptUntil()); k > holdWindow+2*time.Minute {
		t.Fatalf("a keep went past its bound: %v", k)
	}
}

// Each of the three ties holds on its own: by name, by value (under another
// key, nested, or in the query), and by a filled field.
func TestEachPasswordTieHoldsOnItsOwn(t *testing.T) {
	sec := func(name, value string) pageSecrets {
		var s pageSecrets
		s.Passwords = append(s.Passwords, struct {
			Name  string `json:"n"`
			ID    string `json:"i"`
			Value string `json:"v"`
		}{Name: name, Value: value})
		return s
	}
	pairs := []heldPair{{"x.p2", "FR7630006000011234567890189"}, {"qty", "1"}}
	for _, c := range []struct {
		name  string
		sec   pageSecrets
		pairs []heldPair
		keys  []string
		query []heldPair
		want  string
	}{
		{"a key at depth", sec("p2", ""), pairs, []string{"x", "p2"}, nil, "name"},
		{"a query name", sec("pw", ""), nil, nil, []heldPair{{"pw", "1"}}, "name"},
		{"its value under another key", sec("pass", "FR7630006000011234567890189"), pairs, []string{"x", "p2", "qty"}, nil, "value"},
		{"its value in the query", sec("pass", "hunter22secret"), nil, nil, []heldPair{{"q", "hunter22secret"}}, "value"},
		{"a filled field", sec("pass", "elsewhere"), pairs, []string{"x", "p2", "qty"}, nil, "filled"},
		{"none", sec("pass", ""), pairs, []string{"x", "p2", "qty"}, nil, ""},
	} {
		if got := passwordTied(c.sec, c.pairs, c.keys, c.query); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A JSON body whose objects repeat a key, at any depth, isn't read: a map
// keeps one value while the request carries each, so the view and the
// password checks would miss one. The same key in two objects is fine.
func TestAJSONBodyThatRepeatsAKeyIsntRead(t *testing.T) {
	json := map[string]string{"Content-Type": "application/json"}
	for _, body := range []string{
		`{"iban":"DE00 1111","iban":"GB99 2222","amount":"10"}`,
		`{"to":{"iban":"A"},"to":{"iban":"B"}}`,
		`{"to":{"iban":"A","iban":"B"}}`,
		`{"a":[{"x":1},{"y":{"k":1,"k":2}}]}`,
		`{"iban":"A","\u0069ban":"B"}`,
	} {
		if _, _, ok := readBody(json, []byte(body)); ok {
			t.Errorf("read: %s", body)
		}
	}
	for _, body := range []string{
		`{"to":{"iban":"A"},"from":{"iban":"B"}}`,
		`[{"iban":"A"},{"iban":"B"}]`,
		`{"a":{"a":{"a":1}}}`,
		`{"k":"k","v":["k","k"]}`,
	} {
		if _, _, ok := readBody(json, []byte(body)); !ok {
			t.Errorf("not read: %s", body)
		}
	}
}
