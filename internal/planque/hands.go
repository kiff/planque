package planque

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// methodHands is KIFF's question of how steps handed to a person ended (kiff/hands): its Activity says "Waiting for you" under
// one until it hears. Like kiff/ready it's no tool: no taf, Card or catalog sees it, the relay's transport credential lets only
// KIFF's gateway ask, and it takes no permit. It answers from the call's own record, where each end is written once
// (noteHandOutcome), and deletes nothing: the taf's own read of its hand-over (browse_hand_result) is the same after it.
const methodHands = "kiff/hands"

// sendSettles is how long past its window a held send's Send, tapped in time, may still be on its way: no lapse is judged
// before it.
const sendSettles = 5 * time.Minute

// answered is whether an end is the person's own answer, never one judged to have lapsed.
func answered(outcome string) bool {
	return outcome == handDone || outcome == handDeclined || outcome == handSent
}

// maxHandsAsked is how many hand-overs one question names at most.
const maxHandsAsked = 20

// handUnknown: nothing kept says how it ended, nor that it still waits. KIFF leaves its row as it is.
const handUnknown = "unknown"

var errHandsAsked = errors.New(`kiff/hands takes {"hands": [{"op", "hand"}]}, 1 to 20 of them, each with its op`)

// errHandsUnread: a record couldn't be read now, so nothing is said of any, rather than unknown: ask again.
var errHandsUnread = errors.New("planque couldn't read the calls' records now; nothing is said of them: ask again")

// handAsked is one hand-over KIFF asks of: the operation it signed for the browse_hand call, and the hand's id that call
// answered, to find one whose end isn't written yet.
type handAsked struct {
	Op   string `json:"op"`
	Hand string `json:"hand"`
}

// handEnd is how one ended: waiting, done, sent, declined, expired or unknown, and for a held send that sent nothing, why.
type handEnd struct {
	Op    string `json:"op"`
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
}

// handsAnswer answers KIFF's question for each hand-over it names on this connection, in its order.
func (s *Server) handsAnswer(ctx context.Context, g *Grant, params json.RawMessage) (map[string]any, error) {
	var p struct {
		Hands []handAsked `json:"hands"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.Hands) == 0 || len(p.Hands) > maxHandsAsked {
		return nil, errHandsAsked
	}
	out := make([]handEnd, 0, len(p.Hands))
	for _, a := range p.Hands {
		if a.Op == "" {
			return nil, errHandsAsked
		}
		end, err := s.handEnded(ctx, g, a)
		if err != nil {
			return nil, errHandsUnread
		}
		out = append(out, end)
	}
	return map[string]any{"hands": out}, nil
}

// handEnded reads how a hand-over ended from its call's record. Where no end is written yet, it looks at the hand-over itself,
// without using up the taf's read of it: one answered, or past its window, has its end written onto the record now, once, and
// said; one still open waits. A call of no record, or a hand-over that isn't this connection's and this call's, is unknown; a
// record or a hand-over that can't be read now is an error, never unknown.
func (s *Server) handEnded(ctx context.Context, g *Grant, a handAsked) (handEnd, error) {
	end := handEnd{Op: a.Op, State: handUnknown}
	var op operation
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skOp(g.ID, a.Op), &op); errors.Is(err, errNotFound) {
		return end, nil
	} else if err != nil {
		return end, err
	}
	if op.Hand != nil {
		end.State, end.Why = op.Hand.Outcome, op.Hand.Why
		return end, nil
	}
	if op.SendLetGo {
		// A Send let it go and no end came after: it may have reached the site, and nobody can say.
		return end, nil
	}
	if a.Hand == "" {
		return end, nil
	}
	pk := pkHostedHand(g.ID, a.Hand)
	if chromeGrant(g) {
		pk = pkChromeHand(g.Request.Browser.Chrome, a.Hand)
	}
	var h chromeHand
	_, err := getDoc(ctx, s.KV, pk, "-", &h)
	if errors.Is(err, errNotFound) && op.HandsOver && s.now().Sub(op.StartedAt) >= handOpenFor {
		// Gone, or kept under a Chrome the connection no longer has, and its call older than any hand-over stays open: over,
		// and nothing of it was answered, or its answer would be on the record.
		h = chromeHand{Tenant: g.Tenant, Grant: g.ID, Op: a.Op, Outcome: handExpired}
		s.noteHandOutcome(ctx, h)
		end.State = handExpired
		return end, nil
	}
	if err != nil && !errors.Is(err, errNotFound) {
		return end, err
	}
	if err != nil || h.Grant != g.ID || h.Op != a.Op || h.Tenant != g.Tenant {
		return end, nil
	}
	switch {
	case h.Outcome != "":
		// Answered, and its line not written (a write that failed): written now.
	case s.handLapsed(ctx, g, h, a.Hand):
		h.Outcome = handExpired
		if h.Send != nil && h.Why == "" {
			h.Why = sendLapsed // a held send nobody answered: nothing was sent
		}
	default:
		end.State = handWaiting
		return end, nil
	}
	s.noteHandOutcome(ctx, h)
	end.State, end.Why = h.Outcome, h.Why
	return end, nil
}

// handLapsed is whether a hand-over nobody answered is over: past its half hour, or, in the hosted browser, with its view no
// longer open for it, as the taf's own read has it (readHostedHand). A held send lapses only once its window and a margin
// have passed, since a Send tapped in time may still be on its way. A view that can't be read is no lapse: it waits.
func (s *Server) handLapsed(ctx context.Context, g *Grant, h chromeHand, hand string) bool {
	if s.now().Sub(h.Opened) >= handOpenFor {
		return true
	}
	if chromeGrant(g) {
		return false
	}
	if h.Send != nil {
		return s.now().Sub(h.Opened) >= browser.HoldWindow+sendSettles
	}
	open, err := s.openSignIn(ctx, g)
	return err == nil && (open == nil || open.Hand != hand)
}

// sendMayHaveGone says h is a send its person let go whose end nobody wrote: its why says it can't be told, or its call's
// record says it was let go with no end beside it. A record that can't be read says so too, rather than "nothing went".
func (s *Server) sendMayHaveGone(ctx context.Context, g *Grant, h chromeHand) bool {
	if h.Why == sendNotKnown {
		return true
	}
	if h.Op == "" {
		return false
	}
	var op operation
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skOp(g.ID, h.Op), &op); errors.Is(err, errNotFound) {
		return false
	} else if err != nil {
		return true
	}
	return op.SendLetGo && op.Hand == nil
}
