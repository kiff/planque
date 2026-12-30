package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/stepkey"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// The held send, handed to the person (send_hand.go, and the tests its design
// lists). Each names its plant: the guard whose
// removal makes it fail. The worker's own (exactly as held, once, fenced
// again after a release) are in internal/browserworker/hold_test.go.

const ibanValue = "FR7630006000011234567890189"

// sendEnv is the hand env with the "Add to cart" click sending a held
// request: a form of a quantity, a note and an IBAN the worker masks.
func sendEnv(t *testing.T) (*browserEnv, *Grant) {
	t.Helper()
	e, g := newHandEnv(t)
	e.b.Holds = map[string]*fakes.HeldRequest{"add": {Method: "POST", Origin: "https://api.shop.example", Path: "/cart", Body: "qty=500&note=gift&iban=" + ibanValue,
		Fields: []browser.HeldField{{Name: "qty", Value: "500"}, {Name: "note", Value: "gift"}, {Name: "iban", Masked: true, Length: 27, Last4: "0189"}}, After: fakes.ShopCart}}
	return e, g
}

// act is the taf's click that sends: the step's answer.
func (e *browserEnv) actSend(g *Grant) (string, map[string]any) {
	e.t.Helper()
	return e.call(g, browseAct, map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": []map[string]any{{"click": "add", "label": "Add to cart", "submits": true}}})
}

// handed is a held send handed to the person: its hand.
func (e *browserEnv) handed(g *Grant) string {
	e.t.Helper()
	out, sc := e.actSend(g)
	hand, _ := sc["hand"].(string)
	if code(sc) != browser.CodeHeldSend || sc["state"] != "handed" || !strings.HasPrefix(hand, "hh_") || sc["sent"] != false {
		e.t.Fatalf("a held send wasn't handed over: %s %v", out, sc)
	}
	return hand
}

// sendView opens a held send's view, signed: its URL and the answer.
func (e *browserEnv) sendView(g *Grant, hand string) (string, map[string]any) {
	e.t.Helper()
	st, v := e.handView(g, hand, "view")
	u, _ := v["view"].(string)
	if st != 200 || u == "" {
		e.t.Fatalf("a send's view: %d %v", st, v)
	}
	return u, v
}

// signedSend is the phone's signed Send it with digest.
func (e *browserEnv) signedSend(g *Grant, hand, digest string) (int, map[string]any) {
	e.t.Helper()
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/hands/"+hand+"/send", map[string]any{"digest": digest, "nonce": randomSuffix()}, e.phone, "")
}

// hands is the account's hands list, as tafs cloud reads it.
func (e *browserEnv) hands() []map[string]any {
	e.t.Helper()
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/hands", nil, nil, "k_setup")
	if st != 200 {
		e.t.Fatalf("hands: %d %v", st, out)
	}
	var got []map[string]any
	for _, h := range out["hands"].([]any) {
		got = append(got, h.(map[string]any))
	}
	return got
}

// result is the taf's browse_hand_result, on the grant as stored now (a
// call loads it fresh).
func (e *browserEnv) result(g *Grant, hand string) map[string]any {
	e.t.Helper()
	gv, err := e.s.loadGrant(context.Background(), tenant, g.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	_, sc := e.call(gv, browseHandResult, map[string]any{"hand": hand})
	return sc
}

func (e *browserEnv) events(g *Grant) string {
	e.t.Helper()
	gv, err := e.s.loadGrant(context.Background(), tenant, g.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	b, _ := json.Marshal(gv.Events)
	return string(b)
}

// Exact and once: the person's Send it lets the held request go as it was
// held, once; a second sends nothing; the taf reads sent with the page
// after, and its next call is its own again.
// Plant: the "unused" claim removed (claimSend answering true) sends twice
// with the fake's release-once taken out.
func TestAHeldSendIsSentExactlyAsHeldOnce(t *testing.T) {
	e, g := sendEnv(t)
	hand := e.handed(g)
	if len(e.b.StartedHolding) != 1 || !e.b.StartedHolding[0] {
		t.Fatalf("the act didn't ask its worker to hold: %v", e.b.StartedHolding)
	}
	if got := e.result(g, hand); got["state"] != handWaiting {
		t.Fatalf("while waiting: %v", got)
	}
	u, v := e.sendView(g, hand)
	digest, _ := v["digest"].(string)
	if v["kind"] != kindSend || digest != fakes.HeldDigest("POST", "https://api.shop.example", "/cart", "qty=500&note=gift&iban="+ibanValue) || v["to"] != "api.shop.example" || v["words"] != nil {
		t.Fatalf("the view's answer: %v", v)
	}
	st, _, raw := e.view("POST", u+"/send", map[string]any{"digest": digest})
	if st != 200 || !strings.Contains(string(raw), `"sent":true`) || !strings.Contains(string(raw), "Sent to api.shop.example") {
		t.Fatalf("Send it: %d %s", st, raw)
	}
	if len(e.b.Arrived) != 1 || e.b.Arrived[0] != "POST https://api.shop.example /cart qty=500&note=gift&iban="+ibanValue {
		t.Fatalf("what the site saw: %q", e.b.Arrived)
	}
	// Once: the view and the signed route find nothing more to send.
	if st, _, _ := e.view("POST", u+"/send", map[string]any{"digest": digest}); st != 404 {
		t.Fatalf("a second Send it in the view: %d", st)
	}
	if st, _ := e.signedSend(g, hand, digest); st != 410 {
		t.Fatalf("a second, signed: %d", st)
	}
	if len(e.b.Arrived) != 1 {
		t.Fatalf("sent twice: %q", e.b.Arrived)
	}
	// Its call's record said the send was let go, and then that it was sent.
	if _, rec := e.sentCall(g); !rec.SendLetGo || rec.Hand == nil || rec.Hand.Outcome != handSent {
		t.Fatalf("its call's record: %+v", rec)
	}
	got := e.result(g, hand)
	if got["state"] != handSent || got["site"] != "shop.example" {
		t.Fatalf("the taf's read: %v", got)
	}
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the taf's next call: %s", out)
	}
}

// Two presses at once release exactly one request, and the taf reads sent.
// Plant: the claim made after the release (or not at all) settles the
// second press as expired over the first's sent.
func TestTwoSendItsAtOnceSendOne(t *testing.T) {
	for range 5 {
		e, g := sendEnv(t)
		// planque's own guard: the worker's release-once is taken away.
		e.b.LaxHolds = true
		hand := e.handed(g)
		u, v := e.sendView(g, hand)
		digest := v["digest"].(string)
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for i := range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if i == 0 {
					codes[i], _, _ = e.view("POST", u+"/send", map[string]any{"digest": digest})
				} else {
					codes[i], _ = e.signedSend(g, hand, digest)
				}
			}()
		}
		wg.Wait()
		if len(e.b.Arrived) != 1 {
			t.Fatalf("two presses sent %d (%v)", len(e.b.Arrived), codes)
		}
		if got := e.result(g, hand); got["state"] != handSent {
			t.Fatalf("the taf read %v after two presses (%v)", got["state"], codes)
		}
	}
}

// Digest: Send it with any other digest sends nothing and fails the hold;
// and a digest from an earlier hold never releases the next one.
// Plant: the digest compare removed.
func TestAnotherDigestSendsNothing(t *testing.T) {
	e, g := sendEnv(t)
	// planque's own compare: the worker's is taken away.
	e.b.LaxHolds = true
	hand := e.handed(g)
	u, v := e.sendView(g, hand)
	first := v["digest"].(string)
	if st, _, raw := e.view("POST", u+"/send", map[string]any{"digest": strings.Repeat("0", 64)}); st != 409 || !strings.Contains(string(raw), "held_mismatch") {
		t.Fatalf("another digest: %d %s", st, raw)
	}
	if len(e.b.Arrived) != 0 || e.b.Dropped != 1 {
		t.Fatalf("it sent, or the hold stayed: %q, %d dropped", e.b.Arrived, e.b.Dropped)
	}
	e.b.LaxHolds = false
	if got := e.result(g, hand); got["state"] != handExpired {
		t.Fatalf("the taf's read: %v", got)
	}
	// Hold B, on the same page, with a body of its own: A's digest is not B's.
	e.b.Holds["add"].Body = "qty=501&note=gift&iban=" + ibanValue
	hand2 := e.handed(g)
	_, v2 := e.sendView(g, hand2)
	if v2["digest"] == first {
		t.Fatal("two holds, one digest")
	}
	if st, _ := e.signedSend(g, hand2, first); st != 409 || len(e.b.Arrived) != 0 {
		t.Fatalf("hold A's digest on hold B: %d, %q", st, e.b.Arrived)
	}
}

// From the hold, not the view: held at t0, the view opened at t0+9 min,
// Send it at t0+11 min sends nothing, and the taf reads expired.
// Plant: the window counted from the view's opening (Expires moved there).
func TestAHeldSendsWindowCountsFromTheHold(t *testing.T) {
	e, g := sendEnv(t)
	// planque's own window: the worker's is taken away.
	e.b.LaxHolds = true
	t0 := time.Now().Add(-11 * time.Minute)
	at := func(d time.Duration) {
		e.s.Now = func() time.Time { return t0.Add(d) }
		e.b.Clock, e.kv.Now = e.s.Now, e.s.Now
	}
	at(0)
	hand := e.handed(g)
	at(9 * time.Minute)
	u, v := e.sendView(g, hand)
	at(11 * time.Minute)
	e.s.Now, e.b.Clock, e.kv.Now = nil, nil, nil
	st, _, raw := e.view("POST", u+"/send", map[string]any{"digest": v["digest"]})
	if st == 200 || len(e.b.Arrived) != 0 {
		t.Fatalf("Send it after the window: %d %s, arrived %q", st, raw, e.b.Arrived)
	}
	if got := e.result(g, hand); got["state"] != handExpired {
		t.Fatalf("the taf's read: %v", got)
	}
	if ev := e.events(g); !strings.Contains(ev, "lapsed; nothing was sent") {
		t.Fatalf("the events: %s", ev)
	}
}

// No input: tap, type, key and go on a send's view are refused by the
// server, and nothing reaches the page; scrolling goes; there's no Done.
// Plant: /input letting a tap through on a send view.
func TestASendsViewTakesScrollingOnly(t *testing.T) {
	e, g := sendEnv(t)
	u, _ := e.sendView(g, e.handed(g))
	for _, in := range []map[string]any{{"kind": "tap", "x": 10, "y": 10}, {"kind": "type", "text": "x"}, {"kind": "key", "key": "Enter"}, {"kind": "go", "url": fakes.ShopItem}} {
		if st, _, raw := e.view("POST", u+"/input", in); st != 409 || !strings.Contains(string(raw), "scrolling only") {
			t.Fatalf("%v: %d %s", in["kind"], st, raw)
		}
	}
	if len(e.b.Inputs) != 0 {
		t.Fatalf("reached the page: %+v", e.b.Inputs)
	}
	if st, _, raw := e.view("POST", u+"/input", map[string]any{"kind": "scroll", "x": 10, "y": 10, "delta_y": 400}); st != 200 || len(e.b.Inputs) != 1 {
		t.Fatalf("a scroll: %d %s", st, raw)
	}
	if st, _, _ := e.view("POST", u+"/done", nil); st != 409 {
		t.Fatalf("Done on a send's view: %d", st)
	}
}

// What would be sent: the view shows the request's fields as the worker
// read them, whatever the page draws (500, not the page's 2), and a masked
// value by its length and last 4, never whole; the IBAN's 27 and 0189.
// Plants: the fields read from the page; SendMasked without its length.
func TestTheViewShowsWhatWouldBeSent(t *testing.T) {
	e, g := sendEnv(t)
	u, v := e.sendView(g, e.handed(g))
	fields, _ := json.Marshal(v["fields"])
	if !strings.Contains(string(fields), `"value":"500"`) || strings.Contains(string(fields), ibanValue) {
		t.Fatalf("the view's fields: %s", fields)
	}
	st, _, page := e.view("GET", u, nil)
	html := string(page)
	if st != 200 || !strings.Contains(html, "Send this to api.shop.example?") || !strings.Contains(html, "<dd>500</dd>") || !strings.Contains(html, "length 27, ending 0189") || strings.Contains(html, ibanValue) {
		t.Fatalf("the page: %d %s", st, page)
	}
	if strings.Contains(html, `id="url"`) || strings.Contains(html, `id="text"`) || strings.Contains(html, `id="done"`) {
		t.Fatal("a send's view has an address bar, a text box or Done")
	}
}

// The last 4 stay in the view: the grant's events, the call's record, the
// hand-over's and the log hold the digest and the origin, never a body, a
// field value or a page's words.
// Plant: the body (or a field) written to the event.
func TestAHeldSendsRecordKeepsTheDigestAndOriginOnly(t *testing.T) {
	e, g := sendEnv(t)
	var logs logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	hand := e.handed(g)
	u, v := e.sendView(g, hand)
	_, _, _ = e.view("GET", u, nil)
	digest := v["digest"].(string)
	_, _, _ = e.view("POST", u+"/send", map[string]any{"digest": digest})
	ev := e.events(g)
	if !strings.Contains(ev, "a send to https://api.shop.example was held and handed to the person (digest "+digest[:12]+")") || !strings.Contains(ev, "the person sent the held request to https://api.shop.example") {
		t.Fatalf("the events: %s", ev)
	}
	items, _ := e.kv.Query(context.Background(), tenantPK(tenant), "")
	var all strings.Builder
	for _, it := range items {
		all.Write(it.Doc)
	}
	all.WriteString(logs.String())
	for _, secret := range []string{ibanValue, "qty=500", "gift", "Add to cart\""} {
		if strings.Contains(all.String(), secret) {
			t.Fatalf("%q was kept", secret)
		}
	}
	// The last 4 and the field's 500 are short enough to turn up inside a
	// random digest or id (hex, or a uuid's dashed groups), so they count
	// only standing alone, as a value or in words.
	for _, secret := range []*regexp.Regexp{alone("0189"), regexp.MustCompile(`(^|[^0-9A-Za-z_-])500"`)} {
		if m := secret.FindString(all.String()); m != "" {
			t.Fatalf("%q was kept", m)
		}
	}
}

// alone matches s with no letter, digit, dash or underscore either side.
func alone(s string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[^0-9A-Za-z_-])` + regexp.QuoteMeta(s) + `($|[^0-9A-Za-z_-])`)
}

// Can't be shown, not sent: a body the worker can't read, or one tied to a
// password, is failed and never handed over; Needs you lists it once with
// OK, which clears it; it has no view.
// Plant: the unshown answer handed over as a send.
func TestASendThatCantBeShownIsNeverHandedOver(t *testing.T) {
	for _, why := range []string{browser.UnshownUnreadable, browser.UnshownPassword} {
		e, g := sendEnv(t)
		e.b.Holds["add"].Unshown = why
		out, sc := e.actSend(g)
		if code(sc) != browser.CodeHeldSend || sc["hand"] != nil || sc["unshown"] != why || !strings.Contains(out, "never handed over") || e.b.Dropped != 1 {
			t.Fatalf("%s: %s %v", why, out, sc)
		}
		hs := e.hands()
		if len(hs) != 1 || hs[0]["kind"] != kindSendNotShown || hs[0]["origin"] != "https://api.shop.example" || hs[0]["to"] != "api.shop.example" || hs[0]["words"] != nil || hs[0]["expires"] == "" {
			t.Fatalf("%s: Needs you: %v", why, hs)
		}
		h := hs[0]["hand"].(string)
		if st, _ := e.handView(g, h, "view"); st != 410 {
			t.Fatalf("%s: a view of it: %d", why, st)
		}
		if st, out := e.handView(g, h, "decline"); st != 200 || out["ok"] != true || len(e.hands()) != 0 {
			t.Fatalf("%s: OK: %d %v", why, st, out)
		}
		// The taf's calls aren't held up by it.
		if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
			t.Fatalf("%s: the next call: %s", why, out)
		}
	}
}

// Needs you lists a held send with its kind, where it goes, and no taf
// words, beside the "Your turn" steps; expires is ten minutes from the
// hold.
func TestAHeldSendIsListedInNeedsYou(t *testing.T) {
	e, g := sendEnv(t)
	hand := e.handed(g)
	hs := e.hands()
	if len(hs) != 1 {
		t.Fatalf("listed: %v", hs)
	}
	h := hs[0]
	since, _ := time.Parse(time.RFC3339, h["since"].(string))
	expires, _ := time.Parse(time.RFC3339, h["expires"].(string))
	if h["hand"] != hand || h["kind"] != kindSend || h["site"] != "shop.example" || h["origin"] != "https://api.shop.example" || h["to"] != "api.shop.example" || h["words"] != nil || expires.Sub(since) != browser.HoldWindow {
		t.Fatalf("the entry: %v", h)
	}
	raw, _ := json.Marshal(map[string]any{"hands": hs})
	t.Logf("GET /v1/accounts/{tenant}/hands: %s", raw)
}

// No taf release: browse_hand_result reads only, and nothing a tool takes
// reaches the release.
// Plant: a release reachable from a tool's arguments.
func TestATafCantReleaseAHeldSend(t *testing.T) {
	e, g := sendEnv(t)
	hand := e.handed(g)
	_, v := e.sendView(g, hand)
	if out, sc := e.call(g, browseHandResult, map[string]any{"hand": hand, "url": fakes.ShopItem}); code(sc) != CodeBadArguments {
		t.Fatalf("a result with more: %s", out)
	}
	_, sc := e.call(g, browseHandResult, map[string]any{"hand": hand})
	if sc["state"] != handWaiting || len(e.b.Arrived) != 0 {
		t.Fatalf("the read: %v, arrived %q", sc, e.b.Arrived)
	}
	// Its other calls wait, and none reaches the page: no new session.
	sessions := e.b.Sessions
	if out, sc := e.call(g, browseAct, map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": []map[string]any{{"click": "add"}}, "digest": v["digest"]}); code(sc) == "" || e.b.Sessions != sessions {
		t.Fatalf("an act while handed: %s", out)
	}
	if len(e.b.Arrived) != 0 {
		t.Fatalf("a tool released it: %q", e.b.Arrived)
	}
}

// Don't send and Not now each fail the paused request: the site sees
// nothing, and the taf reads declined.
// Plant: a decline that ends the view and leaves the request paused.
func TestDontSendAndNotNowSendNothing(t *testing.T) {
	for _, how := range []string{"dont-send", "decline"} {
		e, g := sendEnv(t)
		hand := e.handed(g)
		u, _ := e.sendView(g, hand)
		if how == "dont-send" {
			if st, _, raw := e.view("POST", u+"/dont-send", nil); st != 200 || !strings.Contains(string(raw), "You chose not to send it.") {
				t.Fatalf("Don't send: %d %s", st, raw)
			}
		} else if st, out := e.handView(g, hand, "decline"); st != 200 || out["ok"] != true {
			t.Fatalf("Not now: %d %v", st, out)
		}
		if e.b.Dropped != 1 || len(e.b.Arrived) != 0 {
			t.Fatalf("%s: dropped %d, arrived %q", how, e.b.Dropped, e.b.Arrived)
		}
		if got := e.result(g, hand); got["state"] != handDeclined {
			t.Fatalf("%s: the taf's read: %v", how, got)
		}
		if ev := e.events(g); !strings.Contains(ev, "the person didn't send the held request") {
			t.Fatalf("%s: events: %s", how, ev)
		}
	}
}

// Not now only ends: once ComputerWindowRequired is on, a computer's device
// key with no window still ends a held send, nothing sent, the same kind as
// a sign-in's cancel; it can never open the send's view or send it.
// Plant: Not now signed routine again (refused window_required).
func TestAComputerKeyWithNoWindowEndsAHeldSendButNeverOpensOrSendsIt(t *testing.T) {
	for _, platform := range []string{"macos", "windows", "linux", ""} {
		e, g := sendEnv(t)
		e.s.ComputerWindowRequired = true
		computer := e.device("dev_" + cmp.Or(platform, "unnamed"))
		d := e.kiff.Devices[computer.DeviceID]
		d.Platform = platform
		e.kiff.Devices[computer.DeviceID] = d
		hand := e.handed(g)
		as := func(what string, body map[string]any) (int, map[string]any) {
			body["nonce"] = randomSuffix()
			return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/hands/"+hand+"/"+what, body, computer, "")
		}
		if st, out := as("view", map[string]any{}); st != 403 || out["code"] != "window_required" {
			t.Fatalf("%q opens a send's view with no window: %d %v", platform, st, out)
		}
		if st, out := as("send", map[string]any{"digest": "d"}); st != 403 || out["code"] != "window_required" || len(e.b.Arrived) != 0 {
			t.Fatalf("%q sends with no window: %d %v, arrived %q", platform, st, out, e.b.Arrived)
		}
		if st, out := as("decline", map[string]any{}); st != 200 || out["ok"] != true {
			t.Fatalf("%q's Not now with no window: %d %v", platform, st, out)
		}
		if e.b.Dropped != 1 || len(e.b.Arrived) != 0 {
			t.Fatalf("%q's Not now: dropped %d, arrived %q", platform, e.b.Dropped, e.b.Arrived)
		}
		if got := e.result(g, hand); got["state"] != handDeclined {
			t.Fatalf("%q's Not now: the taf's read: %v", platform, got)
		}
	}
}

// The page gives up: its paused request is gone; Send it sends nothing and
// says so, and the taf reads expired, with why.
// Plant: a release of a request that's gone answered as sent.
func TestAHeldSendWhosePageGaveUpSendsNothing(t *testing.T) {
	e, g := sendEnv(t)
	hand := e.handed(g)
	u, v := e.sendView(g, hand)
	e.b.GiveUp(e.b.LastSession())
	st, _, raw := e.view("POST", u+"/send", map[string]any{"digest": v["digest"]})
	if st != 409 || !strings.Contains(string(raw), "held_gone") || !strings.Contains(string(raw), "The page stopped waiting for it") || len(e.b.Arrived) != 0 {
		t.Fatalf("Send it after the page gave up: %d %s", st, raw)
	}
	got := e.result(g, hand)
	if got["state"] != handExpired || got["why"] != sendGaveUp {
		t.Fatalf("the taf's read: %v", got)
	}
}

// A page that pays: a send hand-over whose page moved to a checkout ends at
// its next frame with nothing sent, and Send it sends nothing.
// Plant: handOnPaymentPage not run for a send's view.
func TestASendsViewEndsOnAPageThatPays(t *testing.T) {
	e, g := sendEnv(t)
	hand := e.handed(g)
	u, v := e.sendView(g, hand)
	e.b.MovePage(e.b.LastSession(), fakes.ShopCheckout)
	if st, _, _ := e.view("POST", u+"/frame", nil); st != 404 {
		t.Fatalf("a frame of a page that pays: %d", st)
	}
	if st, _ := e.signedSend(g, hand, v["digest"].(string)); st == 200 || len(e.b.Arrived) != 0 || e.b.Dropped != 1 {
		t.Fatalf("Send it on a page that pays: %d, arrived %q", st, e.b.Arrived)
	}
	if got := e.result(g, hand); got["state"] != handExpired || got["why"] != sendMoved {
		t.Fatalf("the taf's read: %v", got)
	}
	// Send it with no frame between: its own check ends it, nothing sent.
	hand = e.handed(g)
	_, v = e.sendView(g, hand)
	e.b.MovePage(e.b.LastSession(), fakes.ShopCheckout)
	if st, _ := e.signedSend(g, hand, v["digest"].(string)); st == 200 || len(e.b.Arrived) != 0 {
		t.Fatalf("Send it on a page that pays, no frame first: %d, arrived %q", st, e.b.Arrived)
	}
	if got := e.result(g, hand); got["state"] != handExpired || got["why"] != sendMoved {
		t.Fatalf("the taf's read, no frame first: %v", got)
	}
}

// A send held on a page whose own button only says it pays (an address form's
// "Continue to payment", a price beside it) goes on Send it: a word on the
// page it was held on never drops it.
// Plant: the send's hand-over dropped on a page that can pay by a word.
func TestASendHeldOnAPageThatOnlySaysItPaysGoes(t *testing.T) {
	e, g := sendEnv(t)
	hand := e.handed(g)
	_, v := e.sendView(g, hand)
	const order = "https://shop.example/order"
	e.b.Pages = map[string]browser.Page{order: {URL: order, Title: "Your order", Text: "Blue pens. 1.25 EUR each.",
		Fields:   []browser.Field{{Ref: "qty", Label: "Quantity", Kind: "number"}},
		Controls: []browser.Control{{Ref: "go", Label: "Continue to payment", Submits: true, PlacesOrder: true, OrderWords: true}}}}
	if !browser.CanPay(e.b.Pages[order]) || browser.PaysByFact(e.b.Pages[order]) {
		t.Fatal("the page isn't one that says it pays by a word alone")
	}
	e.b.MovePage(e.b.LastSession(), order)
	if st, out := e.signedSend(g, hand, v["digest"].(string)); st != 200 || out["sent"] != true || len(e.b.Arrived) != 1 {
		t.Fatalf("Send it on a page that only says it pays: %d %v, arrived %q", st, out, e.b.Arrived)
	}
}

// Send it only from a view opened for this hold: the signed route before
// any view sends nothing.
// Plant: the view check removed.
func TestASendIsSentOnlyFromItsView(t *testing.T) {
	e, g := sendEnv(t)
	hand := e.handed(g)
	digest := fakes.HeldDigest("POST", "https://api.shop.example", "/cart", "qty=500&note=gift&iban="+ibanValue)
	if st, out := e.signedSend(g, hand, digest); st != 409 || len(e.b.Arrived) != 0 {
		t.Fatalf("Send it with no view: %d %v", st, out)
	}
	_, _ = e.sendView(g, hand)
	if st, out := e.signedSend(g, hand, digest); st != 200 || out["sent"] != true || len(e.b.Arrived) != 1 {
		t.Fatalf("Send it from the view: %d %v", st, out)
	}
}

// Not offered, or an older worker: the step's send is failed as before,
// and nothing is handed over.
func TestAHeldSendIsHandedOverOnlyWhenOffered(t *testing.T) {
	e, g := sendEnv(t)
	e.s.HostedHand = false
	if _, sc := e.actSend(g); code(sc) != browser.CodeHeldSend || sc["hand"] != nil || e.b.StartedHolding[0] {
		t.Fatalf("with the hand-over off: %v", sc)
	}
	e, g = sendEnv(t)
	e.b.Contract = browser.FenceContract
	e.s.worker = workerCheck{}
	if _, sc := e.actSend(g); code(sc) != browser.CodeHeldSend || sc["hand"] != nil || e.b.StartedHolding[0] || e.b.Dropped != 1 {
		t.Fatalf("on an older worker: %v", sc)
	}
}

// A "Your turn" hand-over asks the worker to keep its session until the
// view lapses: the worker ends an idle one after 2 minutes otherwise.
func TestAHandedStepsSessionIsKeptForTheView(t *testing.T) {
	e, g := newHandEnv(t)
	_, sc := e.call(g, browseHand, map[string]any{"url": fakes.ShopLogin, "words": "Sign in here"})
	if sc["hand"] == nil {
		t.Fatalf("hand: %v", sc)
	}
	until, ok := e.b.Kept[e.b.LastSession()]
	if !ok || until.Sub(time.Now()) < signInViewTTL-time.Minute {
		t.Fatalf("kept until %v", until)
	}
}

// sentCall is the id and record of the one call that handed a send over on g.
func (e *browserEnv) sentCall(g *Grant) (string, operation) {
	e.t.Helper()
	items, err := e.s.KV.Query(context.Background(), tenantPK(g.Tenant), "OP#"+g.ID+"#")
	if err != nil {
		e.t.Fatal(err)
	}
	for _, it := range items {
		var op operation
		if json.Unmarshal(it.Doc, &op) == nil && op.HandsOver {
			return strings.TrimPrefix(it.SK, "OP#"+g.ID+"#"), op
		}
	}
	e.t.Fatal("no call handed a send over")
	return "", operation{}
}

// failingOpWrites is a store that can't write any call's record.
type failingOpWrites struct{ store.KV }

func (k failingOpWrites) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if strings.HasPrefix(it.SK, "OP#") {
		return errors.New("the store refused the write")
	}
	return k.KV.Put(ctx, it, c)
}

// A Send whose call's record can't first say that it lets the send go sends nothing: what can't be written before can't be
// said after, so the hand-over ends with nothing sent.
func TestASendWhoseCallCantSaySoFirstSendsNothing(t *testing.T) {
	e, g := sendEnv(t)
	hand := e.handed(g)
	u, v := e.sendView(g, hand)
	digest, _ := v["digest"].(string)
	e.s.KV = failingOpWrites{e.s.KV}
	if st, _, raw := e.view("POST", u+"/send", map[string]any{"digest": digest}); st == 200 && strings.Contains(string(raw), `"sent":true`) {
		t.Fatalf("Send it: %d %s", st, raw)
	}
	if len(e.b.Arrived) != 0 {
		t.Fatalf("what the site saw: %q", e.b.Arrived)
	}
}

// A release whose answer is lost after the request went can't say whether it went: KIFF hears unknown, now and after its
// window and margin, and its call's record keeps the send let go with no end.
func TestASendThatMayHaveGoneIsNeverSaidToHaveLapsed(t *testing.T) {
	e, g := sendEnv(t)
	// tafs cloud couldn't hand it on: an unknown is told once all the same, never again in its person's answer.
	sink := &noteSink{answers: []int{502, 200}}
	srv := httptest.NewServer(sink)
	t.Cleanup(srv.Close)
	e.s.HandNotes = &HandNotes{Signer: stepkey.Local{Key: mustKey(t)}, URL: srv.URL + "/v1/planque/hands"}
	e.b.ReleaseLost = true
	hand := e.handed(g)
	// The hand-over a run waits on, as a call of that run's makes it.
	var h chromeHand
	it, err := getDoc(context.Background(), e.s.KV, pkHostedHand(g.ID, hand), "-", &h)
	if err != nil {
		t.Fatal(err)
	}
	h.AgentRun = "run_waits"
	if err := putDoc(context.Background(), e.s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: it.TTL}, h, store.Cond{Ver: &it.Ver}); err != nil {
		t.Fatal(err)
	}
	u, v := e.sendView(g, hand)
	digest, _ := v["digest"].(string)
	st, _, raw := e.view("POST", u+"/send", map[string]any{"digest": digest})
	var said map[string]any
	_ = json.Unmarshal(raw, &said)
	l := words.For("en")
	// Its person is told nobody knows whether it went, and to look before sending it again: never that nothing was sent.
	if _, says := said["sent"]; st == 200 || says || said["code"] != codeSendNotKnown || said["title"] != l.SendNotKnown || said["words"] != l.SendNotKnownNote {
		t.Fatalf("Send it, its answer lost: %d %s", st, raw)
	}
	// And the run that waits for it is told unknown, once, so it reads the hand-over at once: never done, skipped or expired.
	if got := sink.sent(); len(got) != 1 || !strings.HasPrefix(got[0].body, `{"answer":"unknown",`) || !strings.Contains(got[0].body, `"run":"run_waits"`) {
		t.Fatalf("the waiting run was told %+v", got)
	}
	if len(e.b.Arrived) != 1 {
		t.Fatalf("what the site saw: %q", e.b.Arrived)
	}
	op, rec := e.sentCall(g)
	if !rec.SendLetGo || rec.Hand != nil {
		t.Fatalf("its call's record: %+v", rec)
	}
	// The taf reads the same, and is told not to do the step again before it looks.
	if got := e.result(g, hand); got["state"] != handUnknown || !strings.Contains(fmt.Sprint(got["next"]), "Don't do the step again") {
		t.Fatalf("the taf's read: %v", got)
	}
	if got := askHands(t, e.s, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handUnknown}) {
		t.Fatalf("now: %+v", got)
	}
	e.s.Now = func() time.Time { return time.Now().Add(browser.HoldWindow + sendSettles) }
	if got := askHands(t, e.s, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handUnknown}) {
		t.Fatalf("past its window and margin: %+v", got)
	}
	e.s.Now = func() time.Time { return time.Now().Add(handOpenFor) }
	if got := askHands(t, e.s, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handUnknown}) {
		t.Fatalf("past the half hour: %+v", got)
	}
}
