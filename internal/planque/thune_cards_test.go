package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/issuing"
	"github.com/kiff/planque/internal/jcs"
	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// cardStripe is a fake Stripe Issuing: it makes, lists and cancels cards and
// counts what it was asked.
type cardStripe struct {
	mu      sync.Mutex
	creates int
	cards   map[string]map[string]any
	n       int
	// on is the account (Stripe-Account) each card was made on, and calls
	// every account each request named, "" for the platform's.
	on    map[string]string
	calls []string
	// cancelFails is how many cancels to answer 503 first.
	cancelFails int
}

func (f *cardStripe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(b))
	f.mu.Lock()
	defer f.mu.Unlock()
	acct := r.Header.Get("Stripe-Account")
	f.calls = append(f.calls, acct)
	if f.on == nil {
		f.on = map[string]string{}
	}
	// A card is reached only on the account it was made on, as Stripe does.
	if id := strings.TrimPrefix(r.URL.Path, "/v1/issuing/cards/"); id != r.URL.Path && f.cards[id] != nil && f.on[id] != acct {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":{"message":"No such card"}}`))
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/issuing/cards":
		f.creates++
		f.n++
		id := "ic_" + strings.Repeat("x", f.n)
		f.on[id] = acct
		f.cards[id] = map[string]any{"id": id, "status": "active", "last4": "4242", "currency": form.Get("currency"),
			"metadata": map[string]string{"case": form.Get("metadata[case]"), "case_version": form.Get("metadata[case_version]"), "permit": form.Get("metadata[permit]")}}
		_ = json.NewEncoder(w).Encode(f.cards[id])
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/issuing/cards/") && f.cancelFails > 0:
		f.cancelFails--
		w.WriteHeader(503)
		_, _ = w.Write([]byte(`{"error":{"message":"unavailable"}}`))
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/issuing/cards/"):
		c := f.cards[strings.TrimPrefix(r.URL.Path, "/v1/issuing/cards/")]
		c["status"] = form.Get("status")
		_ = json.NewEncoder(w).Encode(c)
	case r.Method == http.MethodGet:
		var data []map[string]any
		for id, c := range f.cards {
			if c["status"] == "active" && f.on[id] == acct {
				data = append(data, c)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}
}

func (f *cardStripe) status(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.cards[id]; c != nil {
		return c["status"].(string)
	}
	return ""
}

func withCards(t *testing.T, e *env) *cardStripe {
	t.Helper()
	f := &cardStripe{cards: map[string]map[string]any{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cl, err := issuing.New("rk_test_cards", "ich_test")
	if err != nil {
		t.Fatal(err)
	}
	cl.Base, cl.HTTP = srv.URL, srv.Client()
	e.s.Issuing = cl
	return f
}

// cardArgs is issue_card's arguments for a kiff.purchase.v1 case, as
// contracts/purchase.json writes it, with change applied to the case first.
func cardArgs(state string, ends time.Time, change func(map[string]any)) []byte {
	c := map[string]any{"schema": "kiff.purchase.v1", "case_id": "case_7", "version": 1, "path": "token", "currency": "EUR",
		"price": map[string]any{"total": 1899, "max": 1999},
		"grant": map[string]any{"kind": "single_use_card", "cap": 1999, "categories": []string{"book_stores"}, "uses": 1}}
	if change != nil {
		change(c)
	}
	raw, _ := json.Marshal(c)
	sum, _ := jcs.SHA256(raw)
	b, _ := json.Marshal(map[string]any{"case": json.RawMessage(raw), "digest": sum, "state": state, "valid_until": ends.UTC().Format(time.RFC3339)})
	return b
}

func purchaseCaseArgs(state string, ends time.Time) []byte { return cardArgs(state, ends, nil) }

// A card is made only under KIFF's permit for exactly that case: the right
// audience, account, tool and arguments, still live. Every other permit
// sends nothing to Stripe, and a made card is recorded with its case and
// permit.
func TestACardIsMadeOnlyUnderKIFFsPermitForThatCase(t *testing.T) {
	e := newEnv(t)
	f := withCards(t, e)
	ctx := context.Background()
	c := purchaseCaseArgs("approved", time.Now().Add(10*time.Minute))
	mint := func(change func(*fakes.Permit)) string {
		p := fakes.Permit{Audience: e.s.cardsAudience(), Tenant: tenant, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_card", Args: c}
		if change != nil {
			change(&p)
		}
		return e.kiff.Mint(p)
	}
	for name, token := range map[string]string{
		"no permit":        "",
		"another account":  mint(func(p *fakes.Permit) { p.Tenant = "t_other" }),
		"another tool":     mint(func(p *fakes.Permit) { p.Tool = "browse_pay" }),
		"another case":     mint(func(p *fakes.Permit) { p.Args = purchaseCaseArgs("approved", time.Now().Add(5*time.Minute)) }),
		"another audience": mint(func(p *fakes.Permit) { p.Audience = e.s.BaseURL + "/mcp/x" }),
		"expired":          mint(func(p *fakes.Permit) { p.IssuedAt = time.Now().Add(-5 * time.Minute) }),
	} {
		if _, err := e.s.issueCard(ctx, tenant, token, c); err == nil {
			t.Errorf("%s: a card was made", name)
		}
	}
	// A permit for a case that isn't approved: verified, and still no card.
	pending := purchaseCaseArgs("pending", time.Now().Add(10*time.Minute))
	if _, err := e.s.issueCard(ctx, tenant, e.kiff.Mint(fakes.Permit{Audience: e.s.cardsAudience(), Tenant: tenant, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_p", Args: pending}), pending); err == nil {
		t.Error("a card for a pending case")
	}
	// A permit for arguments that don't hold: a digest that isn't the
	// case's, a merchant code where Stripe's category name goes, a cap above
	// the case's maximum, no single-use card. Each is signed, and still no card.
	ends := time.Now().Add(10 * time.Minute)
	badDigest := func() []byte {
		var m map[string]any
		_ = json.Unmarshal(cardArgs("approved", ends, nil), &m)
		m["digest"] = strings.Repeat("0", 64)
		b, _ := json.Marshal(m)
		return b
	}()
	for name, args := range map[string][]byte{
		"a digest that isn't the case's": badDigest,
		"a merchant code":                cardArgs("approved", ends, func(c map[string]any) { c["grant"].(map[string]any)["categories"] = []string{"5943"} }),
		"a cap above the maximum":        cardArgs("approved", ends, func(c map[string]any) { c["grant"].(map[string]any)["cap"] = 2500 }),
		"two uses":                       cardArgs("approved", ends, func(c map[string]any) { c["grant"].(map[string]any)["uses"] = 2 }),
		"no payment path":                cardArgs("approved", ends, func(c map[string]any) { c["path"] = "none" }),
		"another schema":                 cardArgs("approved", ends, func(c map[string]any) { c["schema"] = "kiff.purchase.v0" }),
	} {
		tok := e.kiff.Mint(fakes.Permit{Audience: e.s.cardsAudience(), Tenant: tenant, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_x", Args: args})
		if _, err := e.s.issueCard(ctx, tenant, tok, args); err == nil {
			t.Errorf("%s: a card was made", name)
		}
	}
	if f.creates != 0 {
		t.Fatalf("%d cards were asked of Stripe", f.creates)
	}

	card, err := e.s.issueCard(ctx, tenant, mint(nil), c)
	if err != nil {
		t.Fatal(err)
	}
	var rec issuedCard
	if _, err := getDoc(ctx, e.kv, pkIssuing, skIssuedCard(card.ID), &rec); err != nil {
		t.Fatalf("no record: %v", err)
	}
	if rec.Tenant != tenant || rec.Case != "case_7" || rec.Version != 1 || rec.Permit == "" || rec.Permit != card.Permit {
		t.Fatalf("record: %+v, card %+v", rec, card)
	}
}

// The sweep cancels a card whose case has ended and any active card planque
// has no record of; a card whose case still runs stays.
func TestTheSweepCancelsCardsPastTheirCaseAndCardsWithNoRecord(t *testing.T) {
	e := newEnv(t)
	f := withCards(t, e)
	ctx := context.Background()
	c := purchaseCaseArgs("approved", time.Now().Add(10*time.Minute))
	running, err := e.s.issueCard(ctx, tenant, e.kiff.Mint(fakes.Permit{Audience: e.s.cardsAudience(), Tenant: tenant, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_1", Args: c}), c)
	if err != nil {
		t.Fatal(err)
	}
	// One made outside planque (by hand, or with a stolen key).
	f.mu.Lock()
	f.cards["ic_stray"] = map[string]any{"id": "ic_stray", "status": "active", "last4": "0005", "metadata": map[string]string{}}
	f.mu.Unlock()

	n, err := e.s.sweepCards(ctx)
	if err != nil || n != 1 {
		t.Fatalf("swept %d, %v", n, err)
	}
	if f.status("ic_stray") != "canceled" || f.status(running.ID) != "active" {
		t.Fatalf("stray %s, running %s", f.status("ic_stray"), f.status(running.ID))
	}
	// After its case ends, the running card goes too, on the cards' own
	// sweep (every 5 minutes), and its records say why. Only the schedule's
	// own event runs it: a request to the URL, or one naming the schedule's
	// host in a header, gets a 404 and sends nothing to Stripe.
	at := time.Now().Add(11 * time.Minute)
	e.s.Now = func() time.Time { return at }
	calls := func() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }
	before := calls()
	if st, _ := e.do("POST", "/v1/sweep/cards", nil, nil, ""); st != 404 || calls() != before {
		t.Fatalf("a request to the URL: %d, Stripe calls %d → %d", st, before, calls())
	}
	sweepEvent := func(domain string, headers map[string]string) lambda.Event {
		var ev lambda.Event
		ev.RawPath, ev.Headers = "/v1/sweep/cards", headers
		ev.RequestContext.DomainName = domain
		ev.RequestContext.HTTP.Method = "POST"
		return ev
	}
	if res, err := lambda.Serve(ctx, e.s.Handler(), sweepEvent("planque.example", map[string]string{"host": lambda.ScheduleDomain})); err != nil || res.StatusCode != 404 || calls() != before {
		t.Fatalf("a URL request naming the schedule's host: %d %v, Stripe calls %d → %d", res.StatusCode, err, before, calls())
	}
	res, err := lambda.Serve(ctx, e.s.Handler(), sweepEvent(lambda.ScheduleDomain, nil))
	if err != nil || res.StatusCode != 200 || !strings.Contains(res.Body, `"canceled":1`) || f.status(running.ID) != "canceled" {
		t.Fatalf("the schedule's event: %d %s %v, status %s", res.StatusCode, res.Body, err, f.status(running.ID))
	}
	// Another run within the floor is skipped, with nothing sent; after it, it runs.
	before = calls()
	if res, _ := lambda.Serve(ctx, e.s.Handler(), sweepEvent(lambda.ScheduleDomain, nil)); res.StatusCode != 200 || !strings.Contains(res.Body, `"skipped":true`) || calls() != before {
		t.Fatalf("again within a minute: %d %s, Stripe calls %d → %d", res.StatusCode, res.Body, before, calls())
	}
	at = at.Add(cardsSweepFloor)
	if res, _ := lambda.Serve(ctx, e.s.Handler(), sweepEvent(lambda.ScheduleDomain, nil)); res.StatusCode != 200 || !strings.Contains(res.Body, `"canceled":0`) || calls() == before {
		t.Fatalf("after the floor: %d %s, Stripe calls %d → %d", res.StatusCode, res.Body, before, calls())
	}
	var rec issuedCard
	if _, err := getDoc(ctx, e.kv, pkIssuing, skIssuedCard(running.ID), &rec); err != nil || rec.Ended != cardEndedWindow || rec.EndedAt.IsZero() {
		t.Fatalf("its record: %+v, %v", rec, err)
	}
	if n, err := e.s.sweepCards(ctx); err != nil || n != 0 {
		t.Fatalf("swept again: %d, %v", n, err)
	}
}

// With no Issuing connection, no card and no sweep.
func TestNoCardsWithoutAnIssuingConnection(t *testing.T) {
	e := newEnv(t)
	if _, err := e.s.issueCard(context.Background(), tenant, "x", nil); err != errCardsOff {
		t.Fatalf("got %v", err)
	}
	if n, err := e.s.sweepCards(context.Background()); n != 0 || err != nil {
		t.Fatalf("swept %d, %v", n, err)
	}
}

// KIFF's gateway asks for a case's card on the grant's relay
// (planque/issue_card): with the relay's transport credential and KIFF's
// permit for exactly that case; anything else makes no card. It's no tool.
func TestACardOnTheRelay(t *testing.T) {
	e := newEnv(t)
	f := withCards(t, e)
	ctx := context.Background()
	sum := sha256.Sum256([]byte("relay-cred"))
	g := Grant{ID: "g1", Tenant: tenant, Status: StatusConnected, Transport: hex.EncodeToString(sum[:])}
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skGrant(g.ID), Ver: 1}, g, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	c := purchaseCaseArgs("approved", time.Now().Add(10*time.Minute))
	call := func(cred, token string, args []byte) map[string]any {
		req := httptest.NewRequest(http.MethodPost, "/mcp/"+tenant+"/g1", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"planque/issue_card","params":`+string(args)+`}`))
		if cred != "" {
			req.Header.Set("Authorization", "Bearer "+cred)
		}
		if token != "" {
			req.Header.Set(permit.Header, token)
		}
		rec := httptest.NewRecorder()
		e.s.Handler().ServeHTTP(rec, req)
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		out["status"] = float64(rec.Code)
		return out
	}
	good := e.kiff.Mint(fakes.Permit{Audience: e.s.cardsAudience(), Tenant: tenant, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_card", Args: c})
	if out := call("", good, c); out["status"] != float64(401) || len(f.cards) != 0 {
		t.Fatalf("no transport credential: %v", out)
	}
	relay := e.kiff.Mint(fakes.Permit{Audience: e.s.BaseURL + "/mcp/" + tenant + "/g1", Tenant: tenant, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_card", Args: c})
	for name, tok := range map[string]string{"no permit": "", "the relay's audience": relay} {
		if out := call("relay-cred", tok, c); out["error"] == nil || len(f.cards) != 0 {
			t.Errorf("%s: %v", name, out)
		}
	}
	other := purchaseCaseArgs("approved", time.Now().Add(9*time.Minute))
	if out := call("relay-cred", good, other); out["error"] == nil || len(f.cards) != 0 {
		t.Errorf("other arguments than the permit's: %v", out)
	}
	out := call("relay-cred", good, c)
	res, _ := out["result"].(map[string]any)
	if res == nil || !strings.HasPrefix(res["card_id"].(string), "ic_") || len(f.cards) != 1 {
		t.Fatalf("the case's card: %v", out)
	}
	tools := relayCall(t, e.s.Handler(), tenant, "g1", "relay-cred", "tools/list", `{}`)
	if b, _ := json.Marshal(tools); strings.Contains(string(b), "issue_card") {
		t.Errorf("tools/list names it: %s", b)
	}
}

// A tenant with its own test account has its card made, swept and canceled
// there (Stripe-Account), never on the platform's; a tenant without one stays
// on the platform's; and no shared payment token is issued for a card on a
// tenant's own account.
func TestATenantsOwnAccountHoldsItsCardsAndThePlatformNone(t *testing.T) {
	e := newEnv(t)
	f := withCards(t, e)
	e.s.IssuingAccounts = map[string]issuing.Account{tenant: {ID: "acct_testtenant", Cardholder: "ich_testtenant"}}
	ctx := context.Background()
	c := purchaseCaseArgs("approved", time.Now().Add(10*time.Minute))
	card, err := e.s.issueCard(ctx, tenant, e.kiff.Mint(fakes.Permit{Audience: e.s.cardsAudience(), Tenant: tenant, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_own", Args: c}), c)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	on, calls := f.on[card.ID], slices.Clone(f.calls)
	f.mu.Unlock()
	if on != "acct_testtenant" || slices.Contains(calls, "") {
		t.Fatalf("the card was made on %q; calls named %q", on, calls)
	}
	var rec issuedCard
	if _, err := getDoc(ctx, e.kv, pkIssuing, skIssuedCard(card.ID), &rec); err != nil || rec.Account != "acct_testtenant" {
		t.Fatalf("the record: %+v %v", rec, err)
	}
	// Another tenant's card stays on the platform's account.
	other := "t_platform"
	plat, err := e.s.issueCard(ctx, other, e.kiff.Mint(fakes.Permit{Audience: e.s.cardsAudience(), Tenant: other, Tool: toolIssueCard, Sub: "agt_taf", Op: "op_plat", Args: c}), c)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	platOn := f.on[plat.ID]
	f.mu.Unlock()
	if platOn != "" {
		t.Fatalf("the other tenant's card went to %q", platOn)
	}
	// The sweep reads each account: after both cases end, both cards go,
	// each canceled where it was made.
	e.s.Now = func() time.Time { return time.Now().Add(11 * time.Minute) }
	if n, err := e.s.sweepCards(ctx); err != nil || n != 2 || f.status(card.ID) != "canceled" || f.status(plat.ID) != "canceled" {
		t.Fatalf("swept %d, %v: own %s, platform %s", n, err, f.status(card.ID), f.status(plat.ID))
	}
}
