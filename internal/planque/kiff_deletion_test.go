package planque

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// deletionEnv is a connected account with a second connection signed in at
// the same vendor, as KIFF's dashboard finds it.
func deletionEnv(t *testing.T) (*env, *Grant) {
	t.Helper()
	e := newEnv(t)
	g := e.connect()
	_, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{}}, nil, "k_setup")
	if st, out := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 || out["status"] != StatusListed {
		t.Fatalf("the second connection: %d %v", st, out)
	}
	return e, g
}

func (e *env) deletionAud(tnt string) string { return e.url + "/v1/accounts/" + tnt + "/kiff-deletion" }

// step posts KIFF's step to planque as KIFF's reconcile and sweep do.
func (e *env) step(tnt, step, token string) (int, map[string]any) {
	e.t.Helper()
	return e.do("POST", "/v1/accounts/"+tnt+"/kiff-deletion/"+step, map[string]any{"tenant": tnt}, nil, token)
}

func (e *env) signedStep(step string) (int, map[string]any) {
	e.t.Helper()
	return e.step(tenant, step, e.kiff.DeletionStep(tenant, step, e.deletionAud(tenant), 0))
}

func (e *env) refundAfterDeletion(g *Grant, op string) string {
	e.t.Helper()
	args := map[string]any{"charge": "ch_9", "amount": 100, IdempotencyArg: op}
	b, _ := json.Marshal(args)
	return e.relayCall(g, "create_refund", args, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "create_refund", Sub: "agt_taf", Op: op, Args: b}))
}

// Deleted from KIFF's dashboard: the halt revokes every sign-in at the vendor
// at once, a sign-in two connections share included, and keeps the records;
// nothing is connected or signed in to meanwhile. Once the window has ended
// the erase leaves nothing, and asked again it's done.
func TestADashboardDeletionHaltsAtOnceThenErases(t *testing.T) {
	e, g := deletionEnv(t)
	ctx := context.Background()
	sent := e.vendor.CallCount()
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "deleted_pending"})

	st, out := e.signedStep(permit.StepHalt)
	if st != 200 || out["signed_out"] != float64(2) {
		t.Fatalf("halt: %d %v", st, out)
	}
	if ps, _ := out["problems"].([]any); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	if a, r := e.vendor.Live(); a != 0 || r != 0 {
		t.Fatalf("after the halt the vendor still honours %d access and %d refresh tokens", a, r)
	}
	got, err := e.s.loadGrant(ctx, tenant, g.ID)
	if err != nil || got.Status != StatusNeedsReconnect || got.SignedOutCause != CauseAccountDeleted || got.TokenOf != "" {
		t.Fatalf("the connection after the halt: %+v %v", got, err)
	}
	if out := e.refundAfterDeletion(g, "op_halted"); !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "signs in to") {
		t.Fatalf("a call after the halt: %s", out)
	}
	if e.vendor.CallCount() != sent {
		t.Fatal("the vendor was called after the halt")
	}
	// Nothing new: no request, no approval.
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{}}, nil, "k_setup"); st != 409 || out["code"] != "account_deleted" {
		t.Fatalf("a request during the halt: %d %v", st, out)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/approve", map[string]any{"digest": "x"}, e.phone, ""); st != 409 || out["code"] != "account_deleted" {
		t.Fatalf("an approval during the halt: %d %v", st, out)
	}
	// Asked again, the halt stands and signs nothing out twice.
	if st, out := e.signedStep(permit.StepHalt); st != 200 || out["signed_out"] != float64(0) {
		t.Fatalf("halt again: %d %v", st, out)
	}
	// The records are kept until the erase.
	if items, _ := e.kv.Query(ctx, tenantPK(tenant), "GRANT#"); len(items) != 2 {
		t.Fatalf("%d connections kept during the halt, want 2", len(items))
	}
	if st, out := e.signedStep(permit.StepErase); st != 409 || out["code"] != "state_mismatch" {
		t.Fatalf("an erase inside the window: %d %v", st, out)
	}

	ended := time.Now().Add(-time.Minute)
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "erasing", WindowEnds: &ended})
	if st, out := e.signedStep(permit.StepErase); st != 200 || out["grants"] != float64(2) {
		t.Fatalf("erase: %d %v", st, out)
	}
	if items, _ := e.kv.Query(ctx, tenantPK(tenant), ""); len(items) != 0 {
		t.Fatalf("%d records kept after the erase", len(items))
	}
	if n := len(e.kiff.Connections(tenant)); n != 0 {
		t.Fatalf("KIFF still lists %d tools", n)
	}
	if st, _ := e.signedStep(permit.StepErase); st != 204 {
		t.Fatalf("erase again: %d, want 204", st)
	}
}

// An erase that stopped part-way goes on when asked again: the enrolment
// goes last, so what's left is found and erased.
func TestAPartDoneEraseFinishesWhenAskedAgain(t *testing.T) {
	e, g := deletionEnv(t)
	ctx := context.Background()
	ended := time.Now().Add(-time.Minute)
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "erasing", WindowEnds: &ended})
	// The first run got as far as one connection.
	if _, _, err := e.kv.Delete(ctx, tenantPK(tenant), skGrant(g.ID)); err != nil {
		t.Fatal(err)
	}
	if st, out := e.signedStep(permit.StepErase); st != 200 || out["grants"] != float64(1) {
		t.Fatalf("erase: %d %v", st, out)
	}
	if items, _ := e.kv.Query(ctx, tenantPK(tenant), ""); len(items) != 0 {
		t.Fatalf("%d records kept after the erase", len(items))
	}
}

// Restored inside the window: the resume lifts the halt, the connections
// are all there, each needing a new sign-in, and new ones can be made.
func TestARestoreResumesWithEveryConnectionNeedingASignIn(t *testing.T) {
	e, g := deletionEnv(t)
	ctx := context.Background()
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "deleted_pending"})
	if st, out := e.signedStep(permit.StepHalt); st != 200 {
		t.Fatalf("halt: %d %v", st, out)
	}
	if st, out := e.signedStep(permit.StepResume); st != 409 || out["code"] != "state_mismatch" {
		t.Fatalf("a resume before the restore: %d %v", st, out)
	}
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "active"})
	if st, out := e.signedStep(permit.StepResume); st != 200 {
		t.Fatalf("resume: %d %v", st, out)
	}
	got, err := e.s.loadGrant(ctx, tenant, g.ID)
	if err != nil || got.Status != StatusNeedsReconnect || got.SignedOutCause != CauseAccountDeleted {
		t.Fatalf("the connection after the resume: %+v %v", got, err)
	}
	if items, _ := e.kv.Query(ctx, tenantPK(tenant), "GRANT#"); len(items) != 2 {
		t.Fatalf("%d connections after the resume, want 2", len(items))
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{}}, nil, "k_setup"); st != 201 && st != 200 {
		t.Fatalf("a request after the resume: %d %v", st, out)
	}
}

// A restore that lands while the halt runs lifts it: the sign-ins already
// revoked stay revoked.
func TestARestoreDuringTheHaltLiftsIt(t *testing.T) {
	e, _ := deletionEnv(t)
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "deleted_pending"})
	e.kiff.AfterDeletionRead = func(tnt string) {
		e.kiff.AfterDeletionRead = nil
		go e.kiff.SetDeletionState(tnt, kiff.DeletionState{State: "active"})
	}
	if st, out := e.signedStep(permit.StepHalt); st != 409 || out["code"] != "restored" {
		t.Fatalf("halt with a restore meanwhile: %d %v", st, out)
	}
	if halted, err := e.s.deletionHalted(context.Background(), tenant); halted || err != nil {
		t.Fatalf("halt kept after the restore: %v %v", halted, err)
	}
	if a, r := e.vendor.Live(); a != 0 || r != 0 {
		t.Fatalf("the vendor honours %d access and %d refresh tokens", a, r)
	}
}

// Only KIFF's live step, for that step on that account to this planque, is
// taken; anything else does nothing and says nothing about the account.
func TestOnlyKIFFsStepForThatAccountIsTaken(t *testing.T) {
	e, _ := deletionEnv(t)
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "deleted_pending"})
	aud := e.deletionAud(tenant)
	stranger := fakes.NewKIFF()
	stranger.Issuer = e.kiff.Issuer
	for name, c := range map[string]struct{ step, token string }{
		"unsigned":              {permit.StepHalt, ""},
		"signed by another key": {permit.StepHalt, stranger.DeletionStep(tenant, permit.StepHalt, aud, 0)},
		"for another step":      {permit.StepHalt, e.kiff.DeletionStep(tenant, permit.StepErase, aud, 0)},
		"for another account":   {permit.StepHalt, e.kiff.DeletionStep("tnt_other", permit.StepHalt, aud, 0)},
		"to another receiver":   {permit.StepHalt, e.kiff.DeletionStep(tenant, permit.StepHalt, e.deletionAud("tnt_other"), 0)},
		"lives too long":        {permit.StepHalt, e.kiff.DeletionStep(tenant, permit.StepHalt, aud, 10*time.Minute)},
		"a halt confirm":        {permit.StepHalt, e.kiff.AskHaltConfirm(tenant, "agt_taf", time.Now(), 0)},
	} {
		if st, out := e.step(tenant, c.step, c.token); st != 401 || out["code"] != "bad_step" || out["signed_out"] != nil {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	if st, _ := e.step(tenant, "pause", e.kiff.DeletionStep(tenant, "pause", aud, 0)); st != 404 {
		t.Errorf("an unknown step: %d, want 404", st)
	}
	if a, _ := e.vendor.Live(); a == 0 {
		t.Fatal("a refused step revoked a sign-in")
	}
}

// A step KIFF's state doesn't allow, or a state that can't be read, does
// nothing: KIFF's sweep asks again.
func TestAStepKIFFsStateDoesntAllowDoesNothing(t *testing.T) {
	e, _ := deletionEnv(t)
	soon := time.Now().Add(time.Hour)
	for name, c := range map[string]struct {
		step  string
		state kiff.DeletionState
	}{
		"halt on an active account":    {permit.StepHalt, kiff.DeletionState{State: "active"}},
		"halt on an app deletion":      {permit.StepHalt, kiff.DeletionState{State: "deleted_pending", DeletedVia: "app"}},
		"erase inside the window":      {permit.StepErase, kiff.DeletionState{State: "erasing", WindowEnds: &soon}},
		"erase with no window":         {permit.StepErase, kiff.DeletionState{State: "erasing"}},
		"erase on a pending deletion":  {permit.StepErase, kiff.DeletionState{State: "deleted_pending"}},
		"resume on a pending deletion": {permit.StepResume, kiff.DeletionState{State: "deleted_pending"}},
	} {
		e.kiff.SetDeletionState(tenant, c.state)
		if st, out := e.signedStep(c.step); st != 409 || out["code"] != "state_mismatch" {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "deleted_pending"})
	e.kiff.DeletionStatesDown = true
	if st, out := e.signedStep(permit.StepHalt); st != 503 || out["code"] != "state_unread" {
		t.Fatalf("halt with KIFF's state unread: %d %v", st, out)
	}
	if a, _ := e.vendor.Live(); a == 0 {
		t.Fatal("a step KIFF's state didn't allow revoked a sign-in")
	}
	if halted, _ := e.s.deletionHalted(context.Background(), tenant); halted {
		t.Fatal("a step KIFF's state didn't allow halted the account")
	}
}

// failingPut fails the next n writes of one record, as a store in trouble.
type failingPut struct {
	store.KV
	sk string
	n  int
}

func (f *failingPut) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if it.SK == f.sk && f.n > 0 {
		f.n--
		return errors.New("store unavailable")
	}
	return f.KV.Put(ctx, it, c)
}

// A halt that couldn't mark every connection isn't done: 503, so KIFF sends
// it again, and the next one finishes what's left.
func TestAHaltThatDidntFinishSaysSoAndFinishesWhenSentAgain(t *testing.T) {
	e, g := deletionEnv(t)
	ctx := context.Background()
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "deleted_pending"})
	e.s.KV = &failingPut{KV: e.kv, sk: skGrant(g.ID), n: 1}
	if st, out := e.signedStep(permit.StepHalt); st != 503 || out["code"] != "halt_unfinished" {
		t.Fatalf("a halt with a connection not marked: %d %v", st, out)
	}
	if got, _ := e.s.loadGrant(ctx, tenant, g.ID); haltedForDeletion(got) {
		t.Fatal("the connection that wasn't saved reads as halted")
	}
	if st, out := e.signedStep(permit.StepHalt); st != 200 || out["signed_out"] != float64(1) {
		t.Fatalf("the halt sent again: %d %v", st, out)
	}
	if a, r := e.vendor.Live(); a != 0 || r != 0 {
		t.Fatalf("the vendor still honours %d access and %d refresh tokens", a, r)
	}
}

// A halt cancels the account's live purchase cards, and no card is made
// while it stands; a card that can't be canceled leaves the halt unfinished.
func TestAHaltEndsTheAccountsCardsAndMakesNone(t *testing.T) {
	e, _ := deletionEnv(t)
	f := withCards(t, e)
	ctx := context.Background()
	c := purchaseCaseArgs("approved", time.Now().Add(10*time.Minute))
	card, err := e.s.issueCard(ctx, tenant, e.kiff.Mint(fakes.Permit{Audience: e.s.cardsAudience(), Tenant: tenant, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_card", Args: c}), c)
	if err != nil {
		t.Fatal(err)
	}
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "deleted_pending"})
	f.mu.Lock()
	f.cancelFails = 1
	f.mu.Unlock()
	if st, out := e.signedStep(permit.StepHalt); st != 503 || out["code"] != "halt_unfinished" {
		t.Fatalf("a halt whose card couldn't be canceled: %d %v", st, out)
	}
	if f.status(card.ID) != "active" {
		t.Fatalf("the card is %s", f.status(card.ID))
	}
	if st, out := e.signedStep(permit.StepHalt); st != 200 {
		t.Fatalf("the halt sent again: %d %v", st, out)
	}
	if f.status(card.ID) != "canceled" {
		t.Fatalf("after the halt the card is %s", f.status(card.ID))
	}
	var rec issuedCard
	if _, err := getDoc(ctx, e.kv, pkIssuing, skIssuedCard(card.ID), &rec); err != nil || rec.Ended != cardEndedAccountDeleted || rec.EndedAt.IsZero() {
		t.Fatalf("the card's record: %+v %v", rec, err)
	}
	f.mu.Lock()
	made := f.creates
	f.mu.Unlock()
	c2 := purchaseCaseArgs("approved", time.Now().Add(9*time.Minute))
	if _, err := e.s.issueCard(ctx, tenant, e.kiff.Mint(fakes.Permit{Audience: e.s.cardsAudience(), Tenant: tenant, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_card2", Args: c2}), c2); err == nil || !strings.Contains(err.Error(), "deleted") {
		t.Fatalf("a card during the halt: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.creates != made {
		t.Fatal("a card was made at Stripe during the halt")
	}
}
