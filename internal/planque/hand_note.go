package planque

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/kiff/planque/internal/trace"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/stepkey"
)

// A hand-over's answer, told to the run that waits for it (tafs docs, "resume
// on reply"): once the person answers a hand-over in their own Chrome (or the
// hosted browser's view), planque signs a note that it was answered and posts
// it to tafs cloud, which hands it, bytes and signature unchanged, to
// kiff/agents. kiff/agents checks the signature with planque's pinned public
// key and continues the run that paused on the hand-over.
//
// The note is built from planque's own stored hand-over alone (settleHandAt
// reads it back before any note goes): its tenant, the kiff/agents run KIFF
// signed into the call's permit, and the hand-over's id. Nothing the
// extension or a caller sends is copied into it. It is signed with a key of
// its own in KMS, HandNotes.Signer: never the Chrome step key, and under a
// label of its own.

// labelHandAnswered is what a hand-over's note is signed under; no step,
// welcome or describe is ever signed under it.
const labelHandAnswered = "planque/hand_answered/v1"

// HandNotes is where and how planque tells a hand-over's answer. Both set, or
// neither (cmd/planque): without them no note is sent, and the run that
// waits for a hand-over reads planque at its half hour's end, as before.
type HandNotes struct {
	// Signer is planque's hand-over key (KMS, ECC P-256, Sign only): never
	// the Chrome step key.
	Signer stepkey.Signer
	// URL is tafs cloud's POST /v1/planque/hands, https.
	URL string
	// Client posts the note; nil is a client with handNoteTimeout. Either
	// way a redirect is never followed.
	Client *http.Client
}

// on is whether notes are sent at all: a signer and tafs cloud's URL.
func (n *HandNotes) on() bool { return n != nil && n.Signer != nil && n.URL != "" }

// handNote is the note as it is signed and sent: JCS orders its keys.
type handNote struct {
	Answer string `json:"answer"`
	At     string `json:"at"`
	Hand   string `json:"hand"`
	Run    string `json:"run"`
	Tenant string `json:"tenant"`
}

// noteAnswer is what a hand-over's outcome says in a note: done (a step done,
// or a held send sent), skipped (the person said not now), expired (a held
// send that lapsed or moved). Anything else isn't told.
// handAnswer is what the note says of h: unknown for a send its person let go whose release can't say whether it went, which
// no other answer is true of, so the waiting run reads planque at once; otherwise its outcome's (noteAnswer).
func handAnswer(h chromeHand) string {
	if h.Why == sendNotKnown {
		return "unknown"
	}
	return noteAnswer(h.Outcome)
}

func noteAnswer(outcome string) string {
	switch outcome {
	case handDone, handSent:
		return "done"
	case handDeclined:
		return "skipped"
	case handExpired:
		return "expired"
	}
	return ""
}

// handNoteTimeout bounds one post; handNoteTries and handNoteBackoff are how
// often an early or failed note is sent again, within the person's answer:
// a note is early only in the second between the run's "waiting" read and
// its pause being stored. At worst a note holds the answer's reply about 12
// seconds (three posts of 3s, waits of 1s and 2s), and only while tafs cloud
// can't take it.
const (
	handNoteTimeout = 3 * time.Second
	handNoteTries   = 3
)

var handNoteBackoff = []time.Duration{time.Second, 2 * time.Second}

// errHandNoteFinal is a note tafs cloud refused for good: sent again, it
// would be refused again.
var errHandNoteFinal = errors.New("hand note refused")

// tellHand signs and sends the note for the hand-over h, as kept: best
// effort, never part of the person's answer, which is kept already. A note
// tafs cloud takes (200) is done; one it says is early (409) or couldn't hand
// on (502), or a post that gets no answer, is sent again up to handNoteTries
// times; any other answer (400, 401, 413, 422, ...) is final. One never told leaves the run to read planque at
// its half hour's end.
func (s *Server) tellHand(ctx context.Context, h chromeHand) {
	n := s.HandNotes
	answer := handAnswer(h)
	if !n.on() || answer == "" || !noteID(h.Tenant) || !noteID(h.AgentRun) || !noteID(h.Hand) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	note := handNote{Answer: answer, At: s.now().UTC().Format(time.RFC3339), Hand: h.Hand, Run: h.AgentRun, Tenant: h.Tenant}
	signed, err := stepkey.Bytes(labelHandAnswered, note)
	if err != nil {
		s.log().WarnContext(ctx, "hand note: not built", logerr.Err(err))
		return
	}
	body := signed[len(labelHandAnswered)+1:]
	sig, err := n.Signer.Sign(ctx, signed)
	if err != nil {
		s.log().WarnContext(ctx, "hand note: not signed", slog.String("grant", h.Grant), logerr.Err(err))
		return
	}
	sig64 := base64.RawURLEncoding.EncodeToString(sig)
	// An unknown is told once: it comes after a release that failed, in its person's answer, and its run paused long before,
	// so it's never early; a post that isn't taken leaves the run to read planque at its half hour's end, as before.
	tries := handNoteTries
	if answer == "unknown" {
		tries = 1
	}
	for try := 1; ; try++ {
		err := n.post(ctx, body, sig64)
		if err == nil {
			s.log().InfoContext(ctx, "hand note: told", slog.String("grant", h.Grant), slog.String("answer", answer))
			return
		}
		if errors.Is(err, errHandNoteFinal) || try >= tries {
			s.log().WarnContext(ctx, "hand note: not told", slog.String("grant", h.Grant), slog.Int("tries", try), logerr.Err(err))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(handNoteBackoff[min(try-1, len(handNoteBackoff)-1)]):
		}
	}
}

// post sends one note: nil when tafs cloud took it, errHandNoteFinal when it
// refused it for good, any other error when it may be sent again.
func (n *HandNotes) post(ctx context.Context, body []byte, sig string) error {
	// A redirect is never followed, a caller's client's included: the note
	// and its signature go to tafs cloud's URL alone, and a 3xx is final.
	c := http.Client{Timeout: handNoteTimeout}
	if n.Client != nil {
		c = *n.Client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(ctx, handNoteTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: %v", errHandNoteFinal, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Planque-Signature", sig)
	// The request's trace onward to tafs cloud, ours: ids only.
	if tp := trace.Header(ctx); tp != "" {
		req.Header.Set(trace.HeaderName, tp)
	}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	switch {
	case res.StatusCode == http.StatusOK:
		return nil
	case res.StatusCode == http.StatusConflict, res.StatusCode == http.StatusBadGateway:
		return fmt.Errorf("tafs cloud answered %d", res.StatusCode)
	default:
		return fmt.Errorf("%w: tafs cloud answered %d", errHandNoteFinal, res.StatusCode)
	}
}

// noteID is whether v can go in a note as an id: 1 to 128 of A-Z, a-z, 0-9,
// '.', '_' and '-', as kiff/agents takes them.
func noteID(v string) bool {
	if v == "" || len(v) > 128 {
		return false
	}
	for _, c := range v {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// HandNotesURL checks tafs cloud's hand route: an https URL, or "" for none.
func HandNotesURL(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if !strings.HasPrefix(v, "https://") || strings.ContainsAny(v, " \t\r\n") {
		return "", errors.New("PLANQUE_HANDS_URL must be tafs cloud's https URL for planque's hand notes")
	}
	return v, nil
}
