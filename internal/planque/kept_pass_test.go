package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
)

// laggingIndex is a live index a moment behind: it doesn't know the grants in late yet.
type laggingIndex struct {
	store.KV
	late string
}

func (l laggingIndex) QueryLiveKeys(ctx context.Context, live string) ([]store.Item, error) {
	items, err := l.KV.QueryLiveKeys(ctx, live)
	out := items[:0]
	for _, it := range items {
		if it.SK != skGrant(l.late) {
			out = append(out, it)
		}
	}
	return out, err
}

// Invariant: a sign-in that a living connection uses is never given back, whichever moment it's asked at
// Category: identity
// Attack: the one that uses it was made a moment ago, so the index doesn't have it yet; or its own row was never written
// Refused: the sign-in stays, and the connection goes on
func TestAUserTheIndexMissesKeepsTheSignIn(t *testing.T) {
	for name, hide := range map[string]func(e *env, id string){
		"the index is a moment behind": func(e *env, id string) { e.s.KV = laggingIndex{e.kv, id} },
		"its row was never written": func(e *env, id string) {
			if _, _, err := e.kv.Delete(context.Background(), tenantPK(tenant), skLive(id)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		e, f := newConnectorFixture(t)
		ctx := context.Background()
		ended := connectConnector(t, e, f)
		e.s.LiveIndex = true
		if _, err := e.s.liveGrants(ctx, tenant); err != nil {
			t.Fatal(err)
		}
		endWithoutRevoking(t, e, ended.ID)
		user, c := *ended, *ended.Connector
		user.ID, user.Status, user.Connector, user.ver = "grt_user", StatusConnected, &c, 0
		if err := e.s.saveGrant(ctx, &user); err != nil {
			t.Fatal(err)
		}
		hide(e, user.ID)
		if n, err := e.s.SweepKept(ctx); err != nil || n != 0 || f.revocations != 0 {
			t.Errorf("%s: %d given back, %v, %d revocations", name, n, err, f.revocations)
		}
	}
}

// keptOnVendors are n ended connections with a sign-in of their own each, kept for one that has ended too, oldest first.
func keptAlone(t *testing.T, e *env, n int) []string {
	t.Helper()
	ctx := context.Background()
	var ids []string
	for i := range n {
		g := &Grant{ID: fmt.Sprintf("grt_alone_%02d", i), Tenant: tenant, Status: StatusDisconnected, Request: Request{Tenant: tenant, Kind: KindAPIKey, Server: "https://api.example"}}
		if err := e.s.saveGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
		k := keptFor{For: "grt_gone", Since: int64(1000 + i)}
		if err := putDoc(ctx, e.kv, store.Item{PK: pkKept, SK: keptSK(tenant, g.ID)}, k, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, g.ID)
	}
	return ids
}

// slowDrop stops the pass's time at the drop of one grant's token, as a vendor that never answers does.
type slowDrop struct {
	store.KV
	at   string
	stop func()
}

func (s slowDrop) Delete(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	if sk == skToken(s.at) {
		if s.stop != nil {
			s.stop()
		}
		<-ctx.Done()
		return store.Item{}, false, ctx.Err()
	}
	return s.KV.Delete(ctx, pk, sk)
}

// A pass that runs out of time has given back what it reached, the one kept longest first; the next begins after the one it
// stopped at, so that one that never answers has the others wait once and no more.
func TestAPassThatRunsOutOfTimeGoesOnWhereItStopped(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	ids := keptAlone(t, e, 5)
	waiting := func() string {
		items, err := e.kv.Query(context.Background(), pkKept, "")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range items {
			out = append(out, strings.TrimPrefix(it.SK, tenant+"#grt_alone_"))
		}
		return strings.Join(out, " ")
	}
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	said := func() (line struct {
		GivenBack  int `json:"given_back"`
		Waiting    int `json:"waiting"`
		NotReached int `json:"not_reached"`
	}) {
		t.Helper()
		for _, l := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
			if strings.Contains(l, `"msg":"sweep: kept sign-ins"`) {
				if err := json.Unmarshal([]byte(l), &line); err != nil {
					t.Fatal(err)
				}
			}
		}
		logs.Reset()
		return line
	}

	ctx, cancel := context.WithCancel(context.Background())
	e.s.KV = slowDrop{e.kv, ids[2], cancel}
	n, err := e.s.SweepKept(ctx)
	if n != 2 || !errors.Is(err, context.Canceled) || waiting() != "02 03 04" {
		t.Fatalf("cut at the third: %d given back, %v, still waiting %q", n, err, waiting())
	}
	if l := said(); l.GivenBack != 2 || l.Waiting != 3 || l.NotReached != 3 {
		t.Errorf("said %+v of a pass that left three", l)
	}
	// The third still never answers, and is the last this one comes to.
	ctx, cancel = context.WithCancel(context.Background())
	e.s.KV = slowDrop{e.kv, ids[2], cancel}
	if n, _ := e.s.SweepKept(ctx); n != 2 || waiting() != "02" {
		t.Fatalf("the next pass: %d given back, still waiting %q", n, waiting())
	}
	said()
	e.s.KV = e.kv
	if n, err := e.s.SweepKept(context.Background()); n != 1 || err != nil || waiting() != "" {
		t.Fatalf("once it answers: %d, %v, %q", n, err, waiting())
	}
	if l := said(); l.GivenBack != 1 || l.Waiting != 0 {
		t.Errorf("said %+v of a pass that left none", l)
	}
	if _, ok, _ := e.kv.Get(context.Background(), sweepKeptAt.PK, sweepKeptAt.SK); ok {
		t.Error("a pass that came to the end left a place to begin from")
	}
}

// A vendor that never answers takes its own few seconds, and the pass goes on to the others in the same run.
func TestOneVendorThatNeverAnswersHoldsNoOther(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	ids := keptAlone(t, e, 3)
	e.s.KV = slowDrop{KV: e.kv, at: ids[0]}
	start := time.Now()
	if n, err := e.s.SweepKept(context.Background()); n != 2 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%d given back, %v", n, err)
	}
	if took := time.Since(start); took > keptEach+2*time.Second {
		t.Errorf("one vendor held the pass for %s", took)
	}
	if keptEntries(t, e) != 1 {
		t.Errorf("%d entries left, want the one whose vendor never answered", keptEntries(t, e))
	}
}

// Invariant: an ended connection's sign-in is used for nothing while it waits to be given back
// Category: identity
// Attack: a call or a renewal asks for the token of a connection its person disconnected, whose sign-in is still kept
// Refused: no token, and nothing asked of the vendor
func TestAnEndedConnectionGetsNoToken(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	g := e.connect()
	if tok, ver, err := e.s.accessToken(ctx, g, 0); err != nil || tok == "" || ver == 0 {
		t.Fatalf("setup, a living one: %v", err)
	}
	endWithoutRevoking(t, e, g.ID)
	ended, err := e.s.loadGrant(ctx, tenant, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := e.vendor.Live()
	for _, stale := range []int64{0, 1} { // 1: the vendor refused that version, so it would be renewed
		if tok, _, err := e.s.accessToken(ctx, ended, stale); !errors.Is(err, errNoToken) || tok != "" {
			t.Errorf("asked with %d: a token %v, %v", stale, tok != "", err)
		}
	}
	if after, _ := e.vendor.Live(); after != before {
		t.Errorf("the vendor gave a new token: %d, then %d", before, after)
	}
	if _, _, err := e.s.openToken(ctx, ended); err != nil {
		t.Errorf("what gives it back can't read it: %v", err)
	}
}
