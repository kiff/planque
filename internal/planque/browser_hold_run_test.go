package planque

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
)

// callInRun is call with the permit naming the kiff/agents run the call was
// made in, as KIFF signs it from the caller's KIFF-Run header.
func (e *browserEnv) callInRun(g *Grant, tool string, args map[string]any, run string) (string, map[string]any) {
	e.t.Helper()
	op := "op_" + strings.ToLower(tool) + "_" + randomSuffix()
	args[IdempotencyArg] = op
	raw := mustJSON(args)
	mint := fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: tool, Sub: g.Request.Agent, Op: op, Args: raw, Run: run}
	return textOf(e.s.call(context.Background(), g, tool, raw, e.kiff.Mint(mint)))
}

// Browser minutes are rounded once per run, with its AI credits (the owner's
// yes, d-2026-12-15-owner-browser-rate): each call's hold names the run KIFF
// signed on its permit, so KIFF counts the run's browser seconds together
// and rounds them once. Twenty calls of a few seconds in one run use one
// credit, not twenty. The holds stay one a call: they only reserve.
func TestACallsHoldNamesItsRunSoKIFFRoundsOncePerRun(t *testing.T) {
	e := holdsEnv(t, 100)
	g := e.connect()
	const calls = 5
	for i := range calls {
		if out, sc := e.callInRun(g, browseOpen, map[string]any{"url": fakes.ShopItem}, "run_one"); code(sc) != "" {
			t.Fatalf("open %d in the run: %s %v", i, out, sc)
		}
	}
	holds := e.kiff.BrowserHoldsMade()
	if len(holds) != calls {
		t.Fatalf("one hold a call: %+v", holds)
	}
	var secs int64
	for _, h := range holds {
		if h.Run != "run_one" || !h.Settled {
			t.Fatalf("a call's hold doesn't name its run, or wasn't settled: %+v", h)
		}
		secs += h.Seconds
	}
	if secs >= 60 {
		t.Fatalf("the calls ran %d s: the test needs them under a minute together", secs)
	}
	if used := e.kiff.BrowserCreditsUsed(tenant); used != 1 {
		t.Fatalf("five short calls in one run used %d credits, want 1 (rounded once per run)", used)
	}

	// Another run is rounded on its own.
	if out, sc := e.callInRun(g, browseOpen, map[string]any{"url": fakes.ShopItem}, "run_two"); code(sc) != "" {
		t.Fatalf("an open in another run: %s %v", out, sc)
	}
	if used := e.kiff.BrowserCreditsUsed(tenant); used != 2 {
		t.Fatalf("two runs used %d credits, want 2", used)
	}
}

// A session that's in no run (a call whose permit names none, the owner's
// sign-in view) names none, and KIFF rounds it on its own, as before.
func TestASessionInNoRunNamesNone(t *testing.T) {
	e := holdsEnv(t, 100)
	g := e.connect()
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("an open with no run: %s %v", out, sc)
	}
	if st, view := e.startView(g.ID, map[string]any{"url": fakes.ShopItem}); st != 200 {
		t.Fatalf("the view: %d %v", st, view)
	}
	for _, h := range e.kiff.BrowserHoldsMade() {
		if h.Run != "" {
			t.Fatalf("a session in no run named one: %+v", h)
		}
	}
}

// A hand-over's window is a second hold of the same call: it names the
// call's run, so its seconds join the run's.
func TestAHandOversHoldNamesTheCallsRun(t *testing.T) {
	e, g := sendEnv(t)
	e.s.BrowserHolds = true
	e.kiff.BrowserCredits = map[string]int64{tenant: 100}
	e.run = "run_hand"
	e.handed(g)
	holds := e.kiff.BrowserHoldsMade()
	if len(holds) != 2 || holds[1].Session != holds[0].Session+":hand" {
		t.Fatalf("the hand-over's holds: %+v", holds)
	}
	for _, h := range holds {
		if h.Run != "run_hand" {
			t.Fatalf("a hold of the call didn't name its run: %+v", h)
		}
	}
}
