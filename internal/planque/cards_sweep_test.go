package planque

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
)

// A card whose pay was handed to planque-pay (PayingAt) is no different to
// the sweep: once its case's window has passed it's canceled, and its
// records say why (3 Dec, a test purchase: a handed-over pay's card outlived
// its window).
func TestTheSweepCancelsAHandedOverCardPastItsWindow(t *testing.T) {
	e := newEnv(t)
	f := withCards(t, e)
	ctx := context.Background()
	c := purchaseCaseArgs("approved", time.Now().Add(10*time.Minute))
	card, err := e.s.issueCard(ctx, tenant, e.kiff.Mint(fakes.Permit{Audience: e.s.cardsAudience(), Tenant: tenant, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_1", Args: c}), c)
	if err != nil {
		t.Fatal(err)
	}
	var rec issuedCard
	if _, err := getDoc(ctx, e.kv, pkIssuing, skIssuedCard(card.ID), &rec); err != nil {
		t.Fatal(err)
	}
	if !e.s.markCardPaying(ctx, rec) {
		t.Fatal("the card wasn't marked handed over")
	}
	// Within its window, it stays.
	if n, err := e.s.sweepCards(ctx); err != nil || n != 0 || f.status(card.ID) != "active" {
		t.Fatalf("within its window: swept %d, %v, card %s", n, err, f.status(card.ID))
	}
	at := time.Now().Add(11 * time.Minute)
	e.s.Now = func() time.Time { return at }
	if n, err := e.s.sweepCards(ctx); err != nil || n != 1 || f.status(card.ID) != "canceled" {
		t.Fatalf("past its window: swept %d, %v, card %s", n, err, f.status(card.ID))
	}
	for _, sk := range []string{skIssuedCard(card.ID), skCaseCard(rec.Tenant, rec.Case, rec.Version)} {
		var after issuedCard
		if _, err := getDoc(ctx, e.kv, pkIssuing, sk, &after); err != nil || after.Ended != cardEndedWindow || after.PayingAt.IsZero() {
			t.Fatalf("%s: %+v, %v", sk, after, err)
		}
	}
}

// logLines is a Server's log, kept to read back while a request may still be
// writing its last line: that one comes after its answer.
type logLines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *logLines) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }
func (l *logLines) Reset()         { l.mu.Lock(); defer l.mu.Unlock(); l.b.Reset() }
func (l *logLines) Len() int       { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Len() }

// failingSweepRecord is a store whose write of the cards' sweep record fails
// (not on its condition), and every other call is the store's own.
type failingSweepRecord struct{ store.KV }

func (k failingSweepRecord) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if it.SK == skCardsSweep {
		return errors.New("throttled")
	}
	return k.KV.Put(ctx, it, c)
}

// The cards' own sweep never fails silently: the hourly sweep says when it
// has never run, or hasn't for 15 minutes (its five-minute schedule is made
// only by deploy/aws.sh up, never by a deploy of the code), and a run it
// skips for anything but another run says why.
func TestTheCardsSweepSaysWhenItDoesntRun(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 23, 24, 0, 0, time.UTC)
	s := payServer(&now)
	var l logLines
	s.Logger = slog.New(slog.NewTextHandler(&l, nil))
	took := func() string { out := l.String(); l.mu.Lock(); l.b.Reset(); l.mu.Unlock(); return out }

	// No Issuing connection: no cards, so nothing to say.
	if s.checkCardsSweep(ctx) || took() != "" {
		t.Fatal("an alert with no Issuing connection")
	}
	e := newEnv(t)
	withCards(t, e)
	s.Issuing = e.s.Issuing

	if !s.checkCardsSweep(ctx) || !strings.Contains(took(), "issuing alert: the cards' sweep has never run") {
		t.Fatal("no alert for a sweep that never ran")
	}
	if !s.cardsSweepDue(ctx) {
		t.Fatal("the first run wasn't taken")
	}
	if s.checkCardsSweep(ctx) || took() != "" {
		t.Fatal("an alert right after a run")
	}
	now = now.Add(cardsSweepLate)
	if s.checkCardsSweep(ctx) || took() != "" {
		t.Fatal("an alert at exactly 15 minutes")
	}
	now = now.Add(time.Minute)
	if !s.checkCardsSweep(ctx) || !strings.Contains(took(), "issuing alert: the cards' sweep hasn't run for 15 minutes") {
		t.Fatal("no alert after 16 minutes")
	}

	// Another run within the floor is skipped quietly; a write that fails says so.
	if !s.cardsSweepDue(ctx) {
		t.Fatal("a run after 16 minutes wasn't taken")
	}
	if s.cardsSweepDue(ctx) || took() != "" {
		t.Fatal("a run within the floor was taken, or logged")
	}
	now = now.Add(cardsSweepFloor)
	s.KV = failingSweepRecord{s.KV}
	if s.cardsSweepDue(ctx) || !strings.Contains(took(), "the cards' sweep skipped: its run couldn't be written") {
		t.Fatal("a failed write wasn't said")
	}
}
