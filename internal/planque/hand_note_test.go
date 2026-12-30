package planque

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/stepkey"
)

// noteSink is tafs cloud's hand route, as a test sees it: each note it was
// sent, and the answers it gives, in order (200 once they run out).
type noteSink struct {
	mu      sync.Mutex
	answers []int
	got     []sentNote
}

type sentNote struct {
	body, sig, kind, method string
}

func (n *noteSink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.got = append(n.got, sentNote{body: string(b), sig: r.Header.Get("Planque-Signature"), kind: r.Header.Get("Content-Type"), method: r.Method})
	code := http.StatusOK
	if len(n.answers) > 0 {
		code, n.answers = n.answers[0], n.answers[1:]
	}
	w.WriteHeader(code)
}

func (n *noteSink) sent() []sentNote {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]sentNote(nil), n.got...)
}

// handNotesRig is a relay rig whose hand notes go to a sink, signed with a
// hand key of their own.
func handNotesRig(t *testing.T, answers ...int) (*relayRig, *noteSink, *ecdsa.PrivateKey) {
	t.Helper()
	r := newRelayRig(t)
	sink := &noteSink{answers: answers}
	srv := httptest.NewServer(sink)
	t.Cleanup(srv.Close)
	key := mustKey(t)
	r.e.s.HandNotes = &HandNotes{Signer: stepkey.Local{Key: key}, URL: srv.URL + "/v1/planque/hands"}
	old := handNoteBackoff
	handNoteBackoff = []time.Duration{0, 0}
	t.Cleanup(func() { handNoteBackoff = old })
	return r, sink, key
}

func spkiOf(t *testing.T, k *ecdsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(der)
}

// A hand-over the person answers is told once, from what planque kept: its
// tenant, the run KIFF named and its own id, with the time it was told, in
// JCS, signed under the note's own label with the hand key. Nothing the
// extension sent, page or field, is in it.
func TestAnAnsweredHandOverIsToldFromWhatPlanqueKept(t *testing.T) {
	r, sink, key := handNotesRig(t)
	ctx := context.Background()
	// The store keeps a hand-over by the wall clock, so the test's own time
	// is now: a fixed date is gone once it is an hour old.
	now := time.Now().UTC().Truncate(time.Second)
	r.e.s.Now = func() time.Time { return now }
	if err := r.e.s.keepHand(ctx, r.chrome, "st_h1", chromeHand{Tenant: tenant, Grant: "g1", Run: "chrome_run", Words: "Fill in the card", Opened: now.Add(-time.Minute), Hand: "st_h1", AgentRun: "run_9f2c"}); err != nil {
		t.Fatal(err)
	}
	if len(sink.sent()) != 0 {
		t.Fatal("told before the person answered")
	}
	page := &browser.Page{URL: "https://shop.example/contact", Text: "Ana Pérez wrote", Fields: []browser.Field{{Ref: "f1", Kind: "text", Value: "Ana Pérez"}}}
	if err := r.e.s.answerHand(ctx, r.chrome, "st_h1", handDone, page); err != nil {
		t.Fatal(err)
	}
	got := sink.sent()
	if len(got) != 1 {
		t.Fatalf("%d notes", len(got))
	}
	n := got[0]
	want := `{"answer":"done","at":"` + now.Format(time.RFC3339) + `","hand":"st_h1","run":"run_9f2c","tenant":"` + tenant + `"}`
	if n.body != want {
		t.Fatalf("the note:\n got %s\nwant %s", n.body, want)
	}
	if n.method != http.MethodPost || n.kind != "application/json" || len(n.sig) != 86 {
		t.Fatalf("sent as %s %q, signature %d characters", n.method, n.kind, len(n.sig))
	}
	var note handNote
	if err := json.Unmarshal([]byte(n.body), &note); err != nil {
		t.Fatal(err)
	}
	if !stepkey.Verify(spkiOf(t, key), "planque/hand_answered/v1", note, n.sig) {
		t.Fatal("the signature doesn't verify under planque/hand_answered/v1 with the hand key")
	}
	if stepkey.Verify(spkiOf(t, r.planque.Key), "planque/hand_answered/v1", note, n.sig) {
		t.Fatal("signed with the Chrome step key")
	}
	for _, label := range []string{"planque/step/v1", "planque/welcome/v1", "planque/hand_answered/v2", ""} {
		if stepkey.Verify(spkiOf(t, key), label, note, n.sig) {
			t.Fatalf("verifies under %q", label)
		}
	}
	if strings.Contains(n.body, "Ana") || strings.Contains(n.body, "shop.example") || strings.Contains(n.body, "chrome_run") || strings.Contains(n.body, "g1") {
		t.Fatalf("the note carries more than it should: %s", n.body)
	}
	// A resend of the answer is refused and tells nothing more.
	_ = r.e.s.answerHand(ctx, r.chrome, "st_h1", handDeclined, nil)
	if len(sink.sent()) != 1 {
		t.Fatal("a refused second answer was told")
	}
}

// kiff/agents' test vector verifies here, byte for byte: the same body and
// label, the same raw r‖s base64url signature.
func TestKiffAgentsHandNoteVectorVerifiesHere(t *testing.T) {
	const spki = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEBNzCZc0R6NX53aF2_I5TP5M5gH3j7cVHBcNfB7Z2H218oszSqOzC-_HQ-OKr60bFTKjL5nt49bh7k3E-PZW4sg"
	const sig = "JdvHiR03rOFwgl_lRUvRsVCZs7-6QG1LTpxN_Cwa8F4wiJV1D39iLrHqczwtVwtB54bfCw7aViqlkmskewDT9Q"
	note := handNote{Answer: "done", At: "2026-12-09T20:30:00Z", Hand: "hnd_4kq7", Run: "run_9f2c", Tenant: "t1"}
	b, err := stepkey.Bytes(labelHandAnswered, note)
	if err != nil {
		t.Fatal(err)
	}
	want := "planque/hand_answered/v1\x00" + `{"answer":"done","at":"2026-12-09T20:30:00Z","hand":"hnd_4kq7","run":"run_9f2c","tenant":"t1"}`
	if string(b) != want {
		t.Fatalf("signed bytes:\n got %q\nwant %q", b, want)
	}
	if !stepkey.Verify(spki, labelHandAnswered, note, sig) {
		t.Fatal("the shared vector doesn't verify")
	}
	note.Answer = "skipped"
	if stepkey.Verify(spki, labelHandAnswered, note, sig) {
		t.Fatal("a changed note verifies")
	}
}

// Each kept outcome says one thing: done and sent are done, declined is
// skipped, a held send that lapsed is expired; nothing else is told.
func TestAHandOversOutcomeIsToldAsDoneSkippedOrExpired(t *testing.T) {
	for outcome, want := range map[string]string{handDone: "done", handSent: "done", handDeclined: "skipped", handExpired: "expired", handWaiting: "", "maybe": ""} {
		if got := noteAnswer(outcome); got != want {
			t.Errorf("%q: %q, want %q", outcome, got, want)
		}
	}
	// A send whose release can't say whether it went is unknown, whatever outcome ended its hand-over; a lapsed one is expired.
	if got := handAnswer(chromeHand{Outcome: handExpired, Why: sendNotKnown}); got != "unknown" {
		t.Errorf("not known: %q", got)
	}
	if got := handAnswer(chromeHand{Outcome: handExpired, Why: sendLapsed}); got != "expired" {
		t.Errorf("lapsed: %q", got)
	}
	r, sink, _ := handNotesRig(t)
	ctx := context.Background()
	now := time.Now()
	r.e.s.Now = func() time.Time { return now }
	_ = r.e.s.keepHand(ctx, r.chrome, "st_h2", chromeHand{Tenant: tenant, Grant: "g1", Opened: now, Hand: "st_h2", AgentRun: "run_1"})
	if err := r.e.s.answerHand(ctx, r.chrome, "st_h2", handDeclined, nil); err != nil {
		t.Fatal(err)
	}
	if got := sink.sent(); len(got) != 1 || !strings.HasPrefix(got[0].body, `{"answer":"skipped",`) {
		t.Fatalf("declined: %+v", got)
	}
	// A held send that lapsed, settled by planque itself (send_hand.go).
	_ = r.e.s.keepHandAt(ctx, pkHostedHand("g9", "hh_1"), chromeHand{Tenant: tenant, Grant: "g9", Opened: now, Hand: "hh_1", AgentRun: "run_2"})
	if err := r.e.s.settleHandAt(ctx, pkHostedHand("g9", "hh_1"), handExpired, sendLapsed, nil); err != nil {
		t.Fatal(err)
	}
	if got := sink.sent(); len(got) != 2 || !strings.HasPrefix(got[1].body, `{"answer":"expired",`) || !strings.Contains(got[1].body, `"hand":"hh_1","run":"run_2"`) {
		t.Fatalf("lapsed: %+v", got)
	}
}

// tafs cloud's early (409) and couldn't-hand-on (502) answers are sent again,
// up to three tries; every other answer is final, sent once.
func TestAHandNoteIsSentAgainOnlyWhenEarlyOrNotHandedOn(t *testing.T) {
	cases := []struct {
		answers []int
		tries   int
	}{
		{nil, 1},
		{[]int{409, 200}, 2},
		{[]int{502, 409, 200}, 3},
		{[]int{409, 409, 409, 200}, 3},
		{[]int{401}, 1},
		{[]int{400}, 1},
		{[]int{413}, 1},
		{[]int{422}, 1},
		{[]int{404}, 1},
		{[]int{500}, 1},
		{[]int{503}, 1},
		{[]int{409, 401, 200}, 2},
	}
	for _, c := range cases {
		r, sink, _ := handNotesRig(t, c.answers...)
		ctx := context.Background()
		now := time.Now()
		r.e.s.Now = func() time.Time { return now }
		_ = r.e.s.keepHand(ctx, r.chrome, "st_h3", chromeHand{Tenant: tenant, Grant: "g1", Opened: now, Hand: "st_h3", AgentRun: "run_3"})
		if err := r.e.s.answerHand(ctx, r.chrome, "st_h3", handDone, nil); err != nil {
			t.Fatalf("%v: the answer itself failed: %v", c.answers, err)
		}
		got := sink.sent()
		if len(got) != c.tries {
			t.Errorf("%v: %d tries, want %d", c.answers, len(got), c.tries)
			continue
		}
		for _, n := range got[1:] {
			if n.body != got[0].body || n.sig != got[0].sig {
				t.Errorf("%v: a try sent another note", c.answers)
			}
		}
		// Whatever tafs cloud said, the answer is kept and read once.
		if h, err := r.e.s.readHand(ctx, r.chrome, "st_h3", "g1"); err != nil || h.Outcome != handDone {
			t.Errorf("%v: the answer after: %+v %v", c.answers, h, err)
		}
	}
}

// No note goes without notes set, a run KIFF named, or ids a note can carry;
// a hand-over past its half hour takes no answer, so tells nothing.
func TestNoHandNoteWithoutItsSettingsItsRunOrPlainIDs(t *testing.T) {
	ctx := context.Background()
	for name, h := range map[string]chromeHand{
		"no run":          {Hand: "st_h4"},
		"no hand":         {AgentRun: "run_4"},
		"a run with a #":  {Hand: "st_h4", AgentRun: "run#4"},
		"a hand too long": {Hand: strings.Repeat("h", 129), AgentRun: "run_4"},
		"a run with a /":  {Hand: "st_h4", AgentRun: "run/../4"},
	} {
		r, sink, _ := handNotesRig(t)
		now := time.Now()
		r.e.s.Now = func() time.Time { return now }
		h.Tenant, h.Grant, h.Opened = tenant, "g1", now
		_ = r.e.s.keepHand(ctx, r.chrome, "st_h4", h)
		if err := r.e.s.answerHand(ctx, r.chrome, "st_h4", handDone, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n := len(sink.sent()); n != 0 {
			t.Errorf("%s: %d notes", name, n)
		}
	}
	// Notes off: nothing is posted, and the answer is kept as before.
	r, sink, _ := handNotesRig(t)
	for _, off := range []*HandNotes{nil, {URL: r.e.s.HandNotes.URL}, {Signer: r.e.s.HandNotes.Signer}} {
		r.e.s.HandNotes = off
		now := time.Now()
		r.e.s.Now = func() time.Time { return now }
		_ = r.e.s.keepHand(ctx, r.chrome, "st_off", chromeHand{Tenant: tenant, Grant: "g1", Opened: now, Hand: "st_off", AgentRun: "run_5"})
		if err := r.e.s.answerHand(ctx, r.chrome, "st_off", handDone, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := r.e.s.readHand(ctx, r.chrome, "st_off", "g1"); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(sink.sent()); n != 0 {
		t.Fatalf("notes off: %d notes", n)
	}
	// Past its half hour.
	r, sink, _ = handNotesRig(t)
	now := time.Now()
	r.e.s.Now = func() time.Time { return now }
	_ = r.e.s.keepHand(ctx, r.chrome, "st_late", chromeHand{Tenant: tenant, Grant: "g1", Opened: now, Hand: "st_late", AgentRun: "run_6"})
	now = now.Add(handOpenFor)
	_ = r.e.s.answerHand(ctx, r.chrome, "st_late", handDone, nil)
	if n := len(sink.sent()); n != 0 {
		t.Fatalf("past its half hour: %d notes", n)
	}
}

// With notes on and a run KIFF named, the taf reads the answer at once and
// its run waits; otherwise it ends its turn, as before.
func TestTheHandOversNextStepSaysTheRunWaitsOnlyWhenItWillBeTold(t *testing.T) {
	r, _, _ := handNotesRig(t)
	g := &Grant{}
	if got := r.e.s.handNext(g, "run_7"); !strings.Contains(got, "your run waits") || strings.Contains(got, "End your turn") {
		t.Fatalf("notes on: %s", got)
	}
	for _, run := range []string{"", "run/7", "run 7", strings.Repeat("r", 129)} {
		// No run, or one a note can't carry: no note comes, so the run isn't
		// told to wait for one.
		if got := r.e.s.handNext(g, run); !strings.Contains(got, "End your turn") {
			t.Fatalf("run %q: %s", run, got)
		}
	}
	r.e.s.HandNotes = nil
	if got := r.e.s.handNext(g, "run_7"); !strings.Contains(got, "End your turn") {
		t.Fatalf("notes off: %s", got)
	}
}

func TestHandNotesURLIsHTTPSOrNone(t *testing.T) {
	for _, ok := range []string{"", "  ", "https://cloud.example/v1/planque/hands"} {
		if _, err := HandNotesURL(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://cloud.example/v1/planque/hands", "cloud.example", "https://cloud.example/a b", "off"} {
		if _, err := HandNotesURL(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// A note is posted to tafs cloud's URL alone: a redirect is final, and the
// note and its signature never reach where it points, whether the client is
// planque's own or a caller's.
func TestAHandNoteNeverFollowsARedirect(t *testing.T) {
	var reached sync.Mutex
	hits := 0
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Lock()
		hits++
		reached.Unlock()
	}))
	t.Cleanup(elsewhere.Close)
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect, http.StatusFound} {
		redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+"/v1/planque/hands", code)
		}))
		t.Cleanup(redirect.Close)
		for _, client := range []*http.Client{nil, {}} {
			n := &HandNotes{URL: redirect.URL + "/v1/planque/hands", Client: client}
			if err := n.post(context.Background(), []byte(`{}`), "SIG"); !errors.Is(err, errHandNoteFinal) {
				t.Fatalf("%d (own client %v): %v, want final", code, client == nil, err)
			}
		}
	}
	reached.Lock()
	defer reached.Unlock()
	if hits != 0 {
		t.Fatalf("a redirect was followed %d times", hits)
	}
}
