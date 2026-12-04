package planque

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
)

// watchStart is the phone's signed ask to watch the grant's runs.
func (e *browserEnv) watchStart(g *Grant) (int, map[string]any) {
	e.t.Helper()
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/watch", map[string]any{"nonce": randomSuffix()}, e.phone, "")
}

// Coach step 4b: the owner watches a hosted run. The worker keeps the latest
// step's covered picture in its memory; planque's table holds only which
// session and step, never a picture; the phone's poll gets the picture from
// the worker, a held step's why, idle between calls, or ended.
func TestTheOwnerWatchesARunWithNoPictureStored(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := context.Background()
	// A worker that takes covered pictures (contract 5).
	e.b.Picture = []byte("\xff\xd8COVERED shop.example")

	// Off by default: no watch.
	if st, _ := e.watchStart(g); st != 404 {
		t.Fatalf("watch while off: %d", st)
	}
	e.s.Watch = true
	// Unsigned is refused.
	if st, _ := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/watch", nil, nil, "k_setup"); st != 401 {
		t.Fatalf("unsigned watch: %d", st)
	}
	st, v := e.watchStart(g)
	link, _ := v["watch"].(string)
	if st != 200 || !strings.HasPrefix(link, e.url+"/browser/watch/") || v["expires"] == "" {
		t.Fatalf("watch: %d %v", st, v)
	}
	poll := func() (int, string, []byte) {
		st, h, raw := e.view("GET", link+"/frame", nil)
		return st, h.Get("Content-Type"), raw
	}
	// No call running: idle.
	if st, _, raw := poll(); st != 200 || !strings.Contains(string(raw), `"idle":true`) {
		t.Fatalf("idle: %d %s", st, raw)
	}

	// A call's step ends on a page: the worker keeps its covered picture.
	sess, err := e.b.Start(ctx, browser.Start{Grant: g.ID, Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := sess.Open(ctx, fakes.ShopItem)
	if err != nil {
		t.Fatal(err)
	}
	e.s.noteWatch(ctx, g, "run_1", sess, page, watchStep(1, 2, page))
	// The table holds the session and the step, never a picture.
	var item map[string]any
	it, err := getDoc(ctx, e.kv, pkWatch(g.ID), "-", &item)
	if err != nil || item["session"] != sess.ID() || item["jpeg"] != nil {
		t.Fatalf("the table's item: %v %s", err, it.Doc)
	}
	if strings.Contains(string(it.Doc), "COVERED") {
		t.Fatalf("a picture is in the table: %s", it.Doc)
	}
	st, ct, raw := poll()
	if st != 200 || ct != "image/jpeg" || string(raw) != string(e.b.Picture) || len(e.b.PicturesAsked) != 1 || e.b.PicturesAsked[0] != "" {
		t.Fatalf("frame: %d %s %q", st, ct, raw)
	}
	_, h, _ := e.view("GET", link+"/frame", nil)
	if step, _ := base64.StdEncoding.DecodeString(h.Get("Watch-Step")); !strings.HasPrefix(string(step), "step 1 of 2: https://shop.example/") {
		t.Fatalf("the step: %q", step)
	}

	// The worker withholds its picture (the boxes moved): the why, no picture.
	keep := e.b.Picture
	e.b.Picture, e.b.PictureWhy = nil, "look_uncovered"
	e.s.noteWatch(ctx, g, "run_1", sess, page, watchStep(1, 2, page))
	if st, ct, raw := poll(); st != 200 || ct == "image/jpeg" || !strings.Contains(string(raw), `"held":"look_uncovered"`) {
		t.Fatalf("held: %d %s %s", st, ct, raw)
	}
	e.b.Picture, e.b.PictureWhy = keep, ""

	// A picture past the watch's size (browse_look's, up to 1 MB) is never served: held.
	e.b.Picture = append(append([]byte{}, keep...), make([]byte, watchMaxBytes)...)
	e.s.noteWatch(ctx, g, "run_1", sess, page, watchStep(1, 2, page))
	if st, ct, raw := poll(); st != 200 || ct == "image/jpeg" || !strings.Contains(string(raw), `"held":"look_too_big"`) {
		t.Fatalf("too big: %d %s %.80s", st, ct, raw)
	}
	e.b.Picture = keep

	// A page that takes a payment is never pictured.
	pay, err := sess.Open(ctx, fakes.ShopCheckout)
	if err != nil {
		t.Fatal(err)
	}
	if !browser.Payment(pay) {
		t.Fatalf("the shop's checkout doesn't read as taking a payment: %+v", pay)
	}
	e.s.noteWatch(ctx, g, "run_1", sess, pay, watchStep(2, 2, pay))
	if st, ct, raw := poll(); st != 200 || ct == "image/jpeg" || !strings.Contains(string(raw), `"held":"look_payment"`) {
		t.Fatalf("payment page: %d %s %s", st, ct, raw)
	}

	// The call's end deletes the item at once: idle, whatever the TTL.
	e.s.endWatch(ctx, g)
	if st, _, raw := poll(); st != 200 || !strings.Contains(string(raw), `"idle":true`) {
		t.Fatalf("after the call: %d %s", st, raw)
	}
	// An item the table still holds past its time is idle too.
	_ = putDoc(ctx, e.kv, store.Item{PK: pkWatch(g.ID), SK: "-", Ver: 1, TTL: time.Now().Add(-time.Minute).Unix()}, watchItem{Session: sess.ID(), Step: "old", At: time.Now()}, store.Cond{})
	if st, _, raw := poll(); st != 200 || !strings.Contains(string(raw), `"idle":true`) || strings.Contains(string(raw), "old") {
		t.Fatalf("an expired item: %d %s", st, raw)
	}

	// A second ask ends the first link.
	st, v = e.watchStart(g)
	second, _ := v["watch"].(string)
	if st != 200 || second == link {
		t.Fatalf("second watch: %d %v", st, v)
	}
	if st, _, raw := poll(); st != 404 || !strings.Contains(string(raw), `"ended":true`) {
		t.Fatalf("the first link after a second ask: %d %s", st, raw)
	}
	link = second
	if st, _, raw := poll(); st != 200 || !strings.Contains(string(raw), `"idle":true`) {
		t.Fatalf("the second link: %d %s", st, raw)
	}

	// KIFF's switch pauses the hosted browser: no watch opens, and the open one ends.
	e.s.KIFFSwitches = true
	e.kiff.SwitchesOff = map[string]bool{SwitchHostedBrowser: true}
	if st, v := e.watchStart(g); st != 503 || v["code"] != CodeBrowserPaused {
		t.Fatalf("watch while paused: %d %v", st, v)
	}
	if st, _, raw := poll(); st != 404 || !strings.Contains(string(raw), CodeBrowserPaused) {
		t.Fatalf("the link while paused: %d %s", st, raw)
	}

	// A link nobody was given, or one past its time, answers nothing.
	if st, _, raw := e.view("GET", e.url+"/browser/watch/not-a-token/frame", nil); st != 404 || !strings.Contains(string(raw), `"ended":true`) {
		t.Fatalf("another token: %d %s", st, raw)
	}
}

// The watch pictures a page only with the account's yes for pictures, read at
// each step and each poll, as browse_look does: no yes, a failed read or a yes
// withdrawn after the watch opened means no picture taken and none served. A
// run nobody watches is never pictured either.
func TestTheWatchNeverPicturesWithoutTheAccountsYes(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := context.Background()
	e.b.Picture = []byte("\xff\xd8COVERED shop.example")
	e.s.Watch = true
	sess, err := e.b.Start(ctx, browser.Start{Grant: g.ID, Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := sess.Open(ctx, fakes.ShopItem)
	if err != nil {
		t.Fatal(err)
	}

	// No watch open: the step isn't pictured, and nothing is noted.
	e.s.noteWatch(ctx, g, "run_1", sess, page, watchStep(1, 2, page))
	if len(e.b.PicturesAsked) != 0 {
		t.Fatalf("a run nobody watches was pictured: %v", e.b.PicturesAsked)
	}
	if _, err := getDoc(ctx, e.kv, pkWatch(g.ID), "-", &map[string]any{}); err == nil {
		t.Fatal("a step was noted with no watch open")
	}

	// No yes, and a failed read: no watch opens.
	e.pics.yes.Store(false)
	if st, v := e.watchStart(g); st != 409 || v["code"] != CodeLookNotConsented {
		t.Fatalf("watch with no yes: %d %v", st, v)
	}
	e.pics.yes.Store(true)
	e.pics.later(2 * time.Minute) // past the kept answer
	e.pics.answering(func(w http.ResponseWriter, r *http.Request) bool { w.WriteHeader(http.StatusBadGateway); return true })
	if st, v := e.watchStart(g); st != 409 || v["code"] != CodeLookNotConsented {
		t.Fatalf("watch on a failed read: %d %v", st, v)
	}
	e.pics.answering(nil)
	e.pics.later(2 * time.Minute)

	// With the yes, the watch opens and the step is pictured.
	st, v := e.watchStart(g)
	link, _ := v["watch"].(string)
	if st != 200 || link == "" {
		t.Fatalf("watch with the yes: %d %v", st, v)
	}
	poll := func() (string, []byte) {
		_, h, raw := e.view("GET", link+"/frame", nil)
		return h.Get("Content-Type"), raw
	}
	e.s.noteWatch(ctx, g, "run_1", sess, page, watchStep(1, 2, page))
	if ct, raw := poll(); ct != "image/jpeg" || len(e.b.PicturesAsked) != 1 {
		t.Fatalf("with the yes: %s %.60s", ct, raw)
	}

	// The yes withdrawn after the watch opened: the picture the worker still keeps is never served, and the next step
	// isn't pictured.
	e.pics.yes.Store(false)
	e.pics.later(2 * time.Minute)
	if ct, raw := poll(); ct == "image/jpeg" || !strings.Contains(string(raw), `"held":"`+CodeLookNotConsented+`"`) {
		t.Fatalf("after the yes was withdrawn: %s %.80s", ct, raw)
	}
	e.s.noteWatch(ctx, g, "run_1", sess, page, watchStep(2, 2, page))
	if len(e.b.PicturesAsked) != 1 {
		t.Fatalf("a step was pictured after the yes was withdrawn: %v", e.b.PicturesAsked)
	}

	// A read that fails at poll time serves no picture either.
	e.pics.yes.Store(true)
	e.pics.later(2 * time.Minute)
	e.pics.answering(func(w http.ResponseWriter, r *http.Request) bool { w.WriteHeader(http.StatusBadGateway); return true })
	if ct, raw := poll(); ct == "image/jpeg" || !strings.Contains(string(raw), CodeLookNotConsented) {
		t.Fatalf("on a failed read: %s %.80s", ct, raw)
	}
}
