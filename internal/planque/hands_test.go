package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
)

// handOp is the operation of the browse_hand call that made hand: KIFF signed it, and asks by it.
func handOp(t *testing.T, srv *Server, g *Grant) string {
	t.Helper()
	items, err := srv.KV.Query(context.Background(), tenantPK(g.Tenant), "OP#"+g.ID+"#")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		var op operation
		if json.Unmarshal(it.Doc, &op) == nil && strings.HasSuffix(op.Tool, browseHand) {
			return strings.TrimPrefix(it.SK, "OP#"+g.ID+"#")
		}
	}
	t.Fatal("no browse_hand call on the record")
	return ""
}

// askHands is KIFF's question, as the relay hands it to handsAnswer.
func askHands(t *testing.T, srv *Server, g *Grant, asked ...handAsked) []handEnd {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"hands": asked})
	out, err := srv.handsAnswer(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	return out["hands"].([]handEnd)
}

// opLine is the hand-over's line on its call's record, or nil.
func opLine(t *testing.T, srv *Server, g *Grant, op string) *handOutcome {
	t.Helper()
	var rec operation
	if _, err := getDoc(context.Background(), srv.KV, tenantPK(g.Tenant), skOp(g.ID, op), &rec); err != nil {
		t.Fatal(err)
	}
	return rec.Hand
}

// KIFF asks how a step handed to a person ended, and hears it from the call's own record: waiting while it's open, its answer
// once given, and expired once its half hour is over though nobody read it, written onto the record once. Asking uses up
// nothing: the taf's own read of its hand-over is the same after it.
//
// Category: authority
// Attack: KIFF's Activity says "Waiting for you" under a step that's over, or KIFF's question eats the taf's one read of it
// Refused: each end is answered as it is, written once, and the taf still reads its answer
func TestKIFFHearsHowAHandOverEnded(t *testing.T) {
	c, g, read := handRig(t)
	_, sc := c.call(g, browseHand, map[string]any{"url": "https://shop.example/", "read": read, "words": "Pay, then tap Done"})
	hand, _ := sc["hand"].(string)
	waitFor(t, func() bool { return slices.Contains(c.ops(), "hand") })
	op := handOp(t, c.s, g)
	var rec operation
	if _, err := getDoc(context.Background(), c.s.KV, tenantPK(g.Tenant), skOp(g.ID, op), &rec); err != nil || !rec.HandsOver {
		t.Fatalf("the call's record doesn't say it handed a step over: %+v %v", rec, err)
	}

	if got := askHands(t, c.s, g, handAsked{Op: op, Hand: hand}); len(got) != 1 || got[0] != (handEnd{Op: op, State: handWaiting}) {
		t.Fatalf("open: %+v", got)
	}
	if opLine(t, c.s, g, op) != nil {
		t.Fatal("a hand-over still open was written as ended")
	}

	// Its half hour over, nobody having read it: expired, written once, and the taf still reads it.
	at := time.Now().Add(handOpenFor + time.Minute)
	c.s.Now = func() time.Time { return at }
	if got := askHands(t, c.s, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handExpired}) {
		t.Fatalf("lapsed: %+v", got)
	}
	if line := opLine(t, c.s, g, op); line == nil || line.Outcome != handExpired {
		t.Fatalf("its line: %+v", line)
	}
	// The taf's own read (browse_hand_result's), after KIFF's: still there, and expired.
	if h, err := c.s.readHand(context.Background(), g.Request.Browser.Chrome, hand, g.ID); err != nil || h.Outcome != handExpired {
		t.Fatalf("the taf's own read after KIFF's: %+v %v", h, err)
	}
	// Asked again with the hand gone: from the record alone.
	if got := askHands(t, c.s, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handExpired}) {
		t.Fatalf("asked again: %+v", got)
	}
}

// An answered hand-over is said as answered, and its line is written once whoever reads it first: KIFF's question never
// writes over the person's answer.
func TestAHandOversAnswerIsWrittenOnceWhoeverReadsItFirst(t *testing.T) {
	c, g, read := handRig(t)
	_, sc := c.call(g, browseHand, map[string]any{"url": "https://shop.example/", "read": read, "words": "Pay, then tap Done"})
	hand, _ := sc["hand"].(string)
	waitFor(t, func() bool { return slices.Contains(c.ops(), "hand") })
	op := handOp(t, c.s, g)
	if m := c.answerHandAs(c.r.ext, hand, handDeclined, nil); m["type"] != "hand_kept" {
		t.Fatalf("the answer: %v", m)
	}
	if got := askHands(t, c.s, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handDeclined}) {
		t.Fatalf("declined: %+v", got)
	}
	first := opLine(t, c.s, g, op)
	// A later end said of it changes nothing.
	h := chromeHand{Tenant: g.Tenant, Grant: g.ID, Op: op, Outcome: handExpired}
	c.s.noteHandOutcome(context.Background(), h)
	if line := opLine(t, c.s, g, op); line == nil || line.Outcome != handDeclined || !line.At.Equal(first.At) {
		t.Fatalf("written over: %+v", line)
	}
}

// What isn't this connection's and this call's is unknown, never another's end: a call of no record, a hand-over named with
// another call, one of no hand-over at all. A question that names none, more than twenty, or one with no op is refused.
func TestKIFFHearsNothingOfAHandOverThatIsntThisCallsOwn(t *testing.T) {
	c, g, read := handRig(t)
	_, sc := c.call(g, browseHand, map[string]any{"url": "https://shop.example/", "read": read, "words": "Pay, then tap Done"})
	hand, _ := sc["hand"].(string)
	waitFor(t, func() bool { return slices.Contains(c.ops(), "hand") })
	op := handOp(t, c.s, g)
	if m := c.answerHandAs(c.r.ext, hand, handDone, nil); m["type"] != "hand_kept" {
		t.Fatalf("the answer: %v", m)
	}
	// The open call's own record names no hand-over: the hand-over named with it is another call's, so unknown.
	open := ""
	items, _ := c.s.KV.Query(context.Background(), tenantPK(g.Tenant), "OP#"+g.ID+"#")
	for _, it := range items {
		var rec operation
		if json.Unmarshal(it.Doc, &rec) == nil && strings.HasSuffix(rec.Tool, browseOpen) {
			open = strings.TrimPrefix(it.SK, "OP#"+g.ID+"#")
		}
	}
	if open == "" {
		t.Fatal("no browse_open call on the record")
	}
	if got := askHands(t, c.s, g, handAsked{Op: open, Hand: hand}); got[0] != (handEnd{Op: open, State: handUnknown}) {
		t.Fatalf("another call's hand-over: %+v", got)
	}
	if opLine(t, c.s, g, open) != nil {
		t.Fatal("another call's end was written onto this call's record")
	}
	got := askHands(t, c.s, g, handAsked{Op: "op_nobody", Hand: hand}, handAsked{Op: op, Hand: "hh_nobody"})
	if got[0] != (handEnd{Op: "op_nobody", State: handUnknown}) {
		t.Fatalf("a call of no record: %+v", got[0])
	}
	if got[1].State != handDone {
		t.Fatalf("a call whose own line is written: %+v", got[1])
	}
	for name, params := range map[string]string{
		"none":       `{"hands":[]}`,
		"no op":      `{"hands":[{"hand":"` + hand + `"}]}`,
		"twenty-one": `{"hands":[` + strings.Repeat(`{"op":"a"},`, 20) + `{"op":"a"}]}`,
		"not json":   `[`,
	} {
		if _, err := c.s.handsAnswer(context.Background(), g, json.RawMessage(params)); err == nil {
			t.Errorf("%s: answered", name)
		}
	}
}

// A held send in the hosted browser that nobody answered is over once its view is no longer open for it: expired, and lapsed,
// since nothing was sent, written onto its call's record once.
func TestKIFFHearsAHeldSendNobodyAnsweredLapsed(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skOp(g.ID, "op_send")}, operation{Tool: "browse_act", State: OpDone}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	opened := time.Now()
	h := chromeHand{Tenant: g.Tenant, Grant: g.ID, Op: "op_send", Hand: "hh_send", Opened: opened,
		Send: &handSend{Method: "POST", Origin: "https://shop.example"}}
	if err := putDoc(ctx, e.s.KV, store.Item{PK: pkHostedHand(g.ID, "hh_send"), SK: "-"}, h, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	// Its view is gone, but a Send tapped in time may still be on its way: it waits till its window and a margin are past.
	e.s.Now = func() time.Time { return opened.Add(browser.HoldWindow + time.Minute) }
	if got := askHands(t, e.s, g, handAsked{Op: "op_send", Hand: "hh_send"}); got[0] != (handEnd{Op: "op_send", State: handWaiting}) {
		t.Fatalf("just past its window: %+v", got)
	}
	e.s.Now = func() time.Time { return opened.Add(browser.HoldWindow + sendSettles) }
	if got := askHands(t, e.s, g, handAsked{Op: "op_send", Hand: "hh_send"}); got[0] != (handEnd{Op: "op_send", State: handExpired, Why: sendLapsed}) {
		t.Fatalf("its end: %+v", got)
	}
	var rec operation
	if _, err := getDoc(ctx, e.s.KV, tenantPK(g.Tenant), skOp(g.ID, "op_send"), &rec); err != nil || rec.Hand == nil || rec.Hand.Outcome != handExpired || rec.Hand.Why != sendLapsed {
		t.Fatalf("its line: %+v %v", rec.Hand, err)
	}
}

// KIFF asks on the connection's own relay, with the credential its gateway holds for it; any other is refused before anything
// is read.
func TestKIFFAsksHowHandOversEndedOnTheRelayAlone(t *testing.T) {
	e := newEnv(t)
	e.connect()
	ask := func(credential string) (int, map[string]any) {
		c, _ := e.kiff.Connection(tenant, "list_charges")
		if credential == "" {
			credential = c.Credential
		}
		req, _ := http.NewRequest("POST", c.URL, bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"kiff/hands","params":{"hands":[{"op":"op_nobody","hand":"hh_x"}]}}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+credential)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Result map[string]any `json:"result"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out.Result
	}
	if st, out := ask(""); st != 200 || fmt.Sprint(out["hands"]) != "[map[op:op_nobody state:unknown]]" {
		t.Fatalf("KIFF's own: %d %v", st, out)
	}
	if st, out := ask("not-kiffs"); st == 200 && out != nil {
		t.Fatalf("another credential answered: %d %v", st, out)
	}
}

// The person's own answer, coming after an end judged to have lapsed, takes its place on the record; nothing else is written
// over an end.
func TestAnAnswerTakesThePlaceOfALapseOnTheRecord(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skOp(g.ID, "op_late")}, operation{Tool: browseAct, State: OpDone}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	h := chromeHand{Tenant: g.Tenant, Grant: g.ID, Op: "op_late"}
	for _, step := range []struct{ outcome, want string }{
		{handExpired, handExpired}, {handSent, handSent}, {handExpired, handSent}, {handDeclined, handSent},
	} {
		h.Outcome = step.outcome
		e.s.noteHandOutcome(ctx, h)
		if line := opLine(t, e.s, g, "op_late"); line == nil || line.Outcome != step.want {
			t.Fatalf("after %s: %+v, want %s", step.outcome, line, step.want)
		}
	}
}

// A hand-over that can't be found any more, gone after its hour or kept under a Chrome the connection no longer has, is over
// once its call is older than any hand-over stays open, and said so; younger, it's unknown. A call that hands nothing over is
// never given an end.
func TestAHandOverThatCantBeFoundIsOverOnceItsCallIsOld(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	started := time.Now()
	// op_hand handed a step over and says so; op_before handed one over before a call's record carried its end, so it may
	// have been answered, and nobody can say; op_list handed nothing over.
	for op, rec := range map[string]operation{
		"op_hand":   {Tool: browseHand, HandsOver: true},
		"op_before": {Tool: browseHand},
		"op_list":   {Tool: "list_charges"},
	} {
		rec.State, rec.StartedAt = OpDone, started
		if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skOp(g.ID, op)}, rec, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	e.s.Now = func() time.Time { return started.Add(handOpenFor - time.Minute) }
	if got := askHands(t, e.s, g, handAsked{Op: "op_hand", Hand: "hh_gone"}); got[0].State != handUnknown {
		t.Fatalf("young: %+v", got)
	}
	e.s.Now = func() time.Time { return started.Add(handOpenFor) }
	got := askHands(t, e.s, g, handAsked{Op: "op_hand", Hand: "hh_gone"}, handAsked{Op: "op_list", Hand: "hh_gone"}, handAsked{Op: "op_before", Hand: "hh_gone"})
	if got[0] != (handEnd{Op: "op_hand", State: handExpired}) || got[1].State != handUnknown || got[2].State != handUnknown {
		t.Fatalf("old: %+v", got)
	}
	if opLine(t, e.s, g, "op_before") != nil {
		t.Fatal("a hand-over that may have been answered was given an end")
	}
	if line := opLine(t, e.s, g, "op_hand"); line == nil || line.Outcome != handExpired {
		t.Fatalf("its line: %+v", line)
	}
	if opLine(t, e.s, g, "op_list") != nil {
		t.Fatal("a call that hands nothing over was given an end")
	}
}

// A step handed over in the hosted browser is written onto its own call's record once the person answers it, as one in the
// owner's Chrome is, and KIFF hears it from there.
func TestAHostedHandOversEndReachesItsCallsRecord(t *testing.T) {
	e, g := newHandEnv(t)
	_, sc := e.call(g, browseHand, map[string]any{"url": fakes.ShopLogin, "words": "Sign in here, then tap Done"})
	hand, _ := sc["hand"].(string)
	op := handOp(t, e.s, g)
	var rec operation
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(g.Tenant), skOp(g.ID, op), &rec); err != nil || !rec.HandsOver {
		t.Fatalf("the call's record doesn't say it handed a step over: %+v %v", rec, err)
	}
	if got := askHands(t, e.s, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handWaiting}) {
		t.Fatalf("open: %+v", got)
	}
	_, v := e.handView(g, hand, "view")
	viewURL, _ := v["view"].(string)
	if st, _, raw := e.view("POST", viewURL+"/done", nil); st != 200 {
		t.Fatalf("done: %d %s", st, raw)
	}
	if line := opLine(t, e.s, g, op); line == nil || line.Outcome != handDone || line.Site != "shop.example" {
		t.Fatalf("its line: %+v", line)
	}
	if got := askHands(t, e.s, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handDone}) {
		t.Fatalf("done: %+v", got)
	}
}

// A record that can't be read now says so, for the whole question, and never as unknown: KIFF asks again, where unknown would
// have it leave the row as nothing kept.
func TestARecordThatCantBeReadIsNoUnknown(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.s.KV = failingReads{e.s.KV}
	b, _ := json.Marshal(map[string]any{"hands": []handAsked{{Op: "op_any", Hand: "hh_any"}}})
	if out, err := e.s.handsAnswer(context.Background(), g, b); !errors.Is(err, errHandsUnread) {
		t.Fatalf("a store that can't be read: %v %v", out, err)
	}
}

// A held send its person let go, whose end wasn't written after (the process ended between, or the write failed), may have
// reached the site: it's unknown, with its hand-over still kept past its window and margin, and once that's gone, and no
// end is written for it.
func TestASendLetGoWithNoEndWrittenIsUnknown(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	opened := time.Now()
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skOp(g.ID, "op_sent")}, operation{Tool: browseAct, State: OpDone, StartedAt: opened, HandsOver: true, SendLetGo: true}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	h := chromeHand{Tenant: g.Tenant, Grant: g.ID, Op: "op_sent", Hand: "hh_sent", Opened: opened, Send: &handSend{Method: "POST", Origin: "https://shop.example"}}
	if err := putDoc(ctx, e.s.KV, store.Item{PK: pkHostedHand(g.ID, "hh_sent"), SK: "-"}, h, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.s.Now = func() time.Time { return opened.Add(browser.HoldWindow + sendSettles) }
	if got := askHands(t, e.s, g, handAsked{Op: "op_sent", Hand: "hh_sent"}); got[0] != (handEnd{Op: "op_sent", State: handUnknown}) {
		t.Fatalf("its hand-over kept: %+v", got)
	}
	// The taf's own read, its view gone, says unknown too, and never expired.
	if _, out := e.s.browseHandResult(ctx, g, browserArgs{Hand: "hh_sent"}); fmt.Sprint(out.(map[string]any)["structuredContent"].(map[string]any)["state"]) != handUnknown {
		t.Fatalf("the taf's read: %v", out)
	}
	if err := putDoc(ctx, e.s.KV, store.Item{PK: pkHostedHand(g.ID, "hh_sent"), SK: "-"}, h, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.KV.Delete(ctx, pkHostedHand(g.ID, "hh_sent"), "-"); err != nil {
		t.Fatal(err)
	}
	e.s.Now = func() time.Time { return opened.Add(handOpenFor) }
	if got := askHands(t, e.s, g, handAsked{Op: "op_sent", Hand: "hh_sent"}); got[0] != (handEnd{Op: "op_sent", State: handUnknown}) {
		t.Fatalf("its hand-over gone: %+v", got)
	}
	if line := opLine(t, e.s, g, "op_sent"); line != nil {
		t.Fatalf("an end was written for a send that may have gone: %+v", line)
	}
}

// A send its person let go takes no end beside it but "sent": settled as expired by whoever reads it first, the record
// stays as it was, and KIFF's question and the taf's read both say unknown from it.
func TestASendLetGoTakesNoEndButSent(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skOp(g.ID, "op_go")}, operation{Tool: browseAct, State: OpDone, StartedAt: time.Now(), HandsOver: true, SendLetGo: true}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	h := chromeHand{Tenant: g.Tenant, Grant: g.ID, Op: "op_go", Hand: "hh_go", Opened: time.Now(), Send: &handSend{Method: "POST", Origin: "https://shop.example"}}
	for _, why := range []string{sendLapsed, sendGaveUp, ""} {
		h.Outcome, h.Why = handExpired, why
		e.s.noteHandOutcome(ctx, h)
		if line := opLine(t, e.s, g, "op_go"); line != nil {
			t.Fatalf("expired (%q) was written beside a send let go: %+v", why, line)
		}
	}
	if got := askHands(t, e.s, g, handAsked{Op: "op_go", Hand: "hh_go"}); got[0] != (handEnd{Op: "op_go", State: handUnknown}) {
		t.Fatalf("KIFF's question: %+v", got)
	}
	h.Outcome, h.Why = handExpired, sendLapsed
	if !e.s.sendMayHaveGone(ctx, g, h) {
		t.Fatal("the taf's read would say expired")
	}
	h.Outcome, h.Why = handSent, ""
	e.s.noteHandOutcome(ctx, h)
	if line := opLine(t, e.s, g, "op_go"); line == nil || line.Outcome != handSent {
		t.Fatalf("sent wasn't written: %+v", line)
	}
}
