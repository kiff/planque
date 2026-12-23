package planque

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
)

// lostAnswers is a store whose answer to a token's write is lost, for the next so many writes: whether each landed first or not.
type lostAnswers struct {
	store.KV
	next   *int
	landed bool
	unread *int // the next so many reads of a token, unanswered
}

func (k lostAnswers) Get(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	if k.unread != nil && *k.unread > 0 && strings.HasPrefix(sk, "TOKEN#") {
		*k.unread--
		return store.Item{}, false, io.EOF
	}
	return k.KV.Get(ctx, pk, sk)
}

func (k lostAnswers) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if *k.next == 0 || !strings.HasPrefix(it.SK, "TOKEN#") {
		return k.KV.Put(ctx, it, c)
	}
	*k.next--
	if k.landed {
		if err := k.KV.Put(ctx, it, c); err != nil {
			return err
		}
	}
	return io.EOF
}

// Invariant: a sign-in a person did isn't lost to one answer of the store that didn't come back
// Category: reliability
// Attack: the store's connection drops as the token is written, once, before it lands or after
// Refused: what's there says whether it landed; if not, it's written again, and the person is connected with one sign-in
func TestASignInIsKeptWhenTheStoresAnswerIsLost(t *testing.T) {
	for _, landed := range []bool{false, true} {
		e := newEnv(t)
		e.enrol()
		id, digest := e.request()
		next := 1
		e.s.KV = lostAnswers{KV: e.s.KV, next: &next, landed: landed}
		if st, out := e.approveAndSignIn(id, digest); st != 200 || out["status"] != StatusConnected || next != 0 {
			t.Fatalf("landed %v: %d %v, %d answers still to lose", landed, st, out, next)
		}
		if res, err := e.kiff.Call(t.Context(), "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300}); err != nil || res.Decision != "allowed" {
			t.Fatalf("landed %v: the connection doesn't work: %+v %v", landed, res, err)
		}
	}
}

// Invariant: a sign-in planque can't keep says so, gives back what the app gave, and is done again from the same card
// Category: reliability
// Attack: the store is out as a person comes back from the app's page; or it took the write, and planque can't read it back
// Refused: they read what happened and where to start again; the connection isn't ended, the log names the kind of error, and
// what was given back isn't left in the next sign-in's place
func TestASignInThatCantBeKeptIsDoneAgain(t *testing.T) {
	t.Run("never written", func(t *testing.T) { notKeptThenAgain(t, false, "writing the token: EOF") })
	t.Run("written, and never read back", func(t *testing.T) { notKeptThenAgain(t, true, "writing the token: ") })
}

func notKeptThenAgain(t *testing.T, landed bool, said string) {
	var logged bytes.Buffer
	e := newEnv(t)
	e.s.Logger = slog.New(slog.NewTextHandler(&logged, nil))
	e.enrol()
	id, digest := e.request()
	next, unread := 2, 0
	if landed {
		unread = 2
	}
	e.s.KV = lostAnswers{KV: e.s.KV, next: &next, landed: landed, unread: &unread}
	approve := func() string {
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, e.phone, "")
		if st != 200 {
			t.Fatalf("approve: %d %v", st, out)
		}
		return out["sign_in_url"].(string)
	}
	client := e.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Get(approve())
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 500 || !strings.Contains(string(page), "start the sign-in again from there") {
		t.Fatalf("the page: %d %s", resp.StatusCode, page)
	}
	if len(e.vendor.Revoked) == 0 {
		t.Fatal("what the app gave wasn't given back")
	}
	if l := logged.String(); !strings.Contains(l, "token_not_kept") || !strings.Contains(l, said) {
		t.Fatalf("the log doesn't say what failed: %s", l)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil || g.Status != StatusApproved {
		t.Fatalf("the connection is %v, %v", g.Status, err)
	}
	e.phone.Now = func() time.Time { return time.Now().Add(time.Second) } // a signature of its own
	code := e.signIn(approve())
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/confirm", map[string]string{"confirm": code}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("done again: %d %v", st, out)
	}
}

// Another's token in the same place is never taken for ours, nor written over.
func TestATokenInItsPlaceIsNotWrittenOver(t *testing.T) {
	kv := &store.Memory{}
	next := 1
	s := &Server{KV: lostAnswers{KV: kv, next: &next}}
	it := store.Item{PK: tenantPK(tenant), SK: skToken("grt_a"), Ver: 1}
	if err := putDoc(t.Context(), kv, it, tokenRecord{Sealed: []byte("another's")}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if err := s.putToken(t.Context(), it, tokenRecord{Sealed: []byte("ours")}, store.Cond{NotExists: true}); !errors.Is(err, store.ErrCondition) {
		t.Fatalf("written over: %v", err)
	}
}
