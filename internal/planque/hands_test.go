package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
)

// handOp is the operation of the browse_hand call that made hand: KIFF signed it, and asks by it.
func handOp(t *testing.T, c *chromeRig, g *Grant) string {
	t.Helper()
	items, err := c.s.KV.Query(context.Background(), tenantPK(g.Tenant), "OP#"+g.ID+"#")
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
func askHands(t *testing.T, c *chromeRig, g *Grant, asked ...handAsked) []handEnd {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"hands": asked})
	out, err := c.s.handsAnswer(context.Background(), g, b)
	if err != nil {
		t.Fatal(err)
	}
	return out["hands"].([]handEnd)
}

// opLine is the hand-over's line on its call's record, or nil.
func opLine(t *testing.T, c *chromeRig, g *Grant, op string) *handOutcome {
	t.Helper()
	var rec operation
	if _, err := getDoc(context.Background(), c.s.KV, tenantPK(g.Tenant), skOp(g.ID, op), &rec); err != nil {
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
	op := handOp(t, c, g)

	if got := askHands(t, c, g, handAsked{Op: op, Hand: hand}); len(got) != 1 || got[0] != (handEnd{Op: op, State: handWaiting}) {
		t.Fatalf("open: %+v", got)
	}
	if opLine(t, c, g, op) != nil {
		t.Fatal("a hand-over still open was written as ended")
	}

	// Its half hour over, nobody having read it: expired, written once, and the taf still reads it.
	at := time.Now().Add(handOpenFor + time.Minute)
	c.s.Now = func() time.Time { return at }
	if got := askHands(t, c, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handExpired}) {
		t.Fatalf("lapsed: %+v", got)
	}
	if line := opLine(t, c, g, op); line == nil || line.Outcome != handExpired {
		t.Fatalf("its line: %+v", line)
	}
	// The taf's own read (browse_hand_result's), after KIFF's: still there, and expired.
	if h, err := c.s.readHand(context.Background(), g.Request.Browser.Chrome, hand, g.ID); err != nil || h.Outcome != handExpired {
		t.Fatalf("the taf's own read after KIFF's: %+v %v", h, err)
	}
	// Asked again with the hand gone: from the record alone.
	if got := askHands(t, c, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handExpired}) {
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
	op := handOp(t, c, g)
	if m := c.answerHandAs(c.r.ext, hand, handDeclined, nil); m["type"] != "hand_kept" {
		t.Fatalf("the answer: %v", m)
	}
	if got := askHands(t, c, g, handAsked{Op: op, Hand: hand}); got[0] != (handEnd{Op: op, State: handDeclined}) {
		t.Fatalf("declined: %+v", got)
	}
	first := opLine(t, c, g, op)
	// A later end said of it changes nothing.
	h := chromeHand{Tenant: g.Tenant, Grant: g.ID, Op: op, Outcome: handExpired}
	c.s.noteHandOutcome(context.Background(), h)
	if line := opLine(t, c, g, op); line == nil || line.Outcome != handDeclined || !line.At.Equal(first.At) {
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
	op := handOp(t, c, g)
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
	if got := askHands(t, c, g, handAsked{Op: open, Hand: hand}); got[0] != (handEnd{Op: open, State: handUnknown}) {
		t.Fatalf("another call's hand-over: %+v", got)
	}
	if opLine(t, c, g, open) != nil {
		t.Fatal("another call's end was written onto this call's record")
	}
	got := askHands(t, c, g, handAsked{Op: "op_nobody", Hand: hand}, handAsked{Op: op, Hand: "hh_nobody"})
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
	h := chromeHand{Tenant: g.Tenant, Grant: g.ID, Op: "op_send", Hand: "hh_send", Opened: time.Now().Add(-time.Minute),
		Send: &handSend{Method: "POST", Origin: "https://shop.example"}}
	if err := putDoc(ctx, e.s.KV, store.Item{PK: pkHostedHand(g.ID, "hh_send"), SK: "-"}, h, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"hands": []handAsked{{Op: "op_send", Hand: "hh_send"}}})
	out, err := e.s.handsAnswer(ctx, g, b)
	if err != nil {
		t.Fatal(err)
	}
	if got := out["hands"].([]handEnd); got[0] != (handEnd{Op: "op_send", State: handExpired, Why: sendLapsed}) {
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
