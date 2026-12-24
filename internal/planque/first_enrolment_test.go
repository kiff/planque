package planque

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/profile"
	"github.com/kiff/planque/internal/store"
)

// givesKeys is a planque that KIFF gives an account's first key.
func (e *env) givesKeys() {
	e.s.KIFF.EventSecret = func(context.Context) (string, error) { return e.kiff.EventSecret, nil }
}

func (e *env) hasKey() bool {
	e.t.Helper()
	_, ok, err := e.kv.Get(context.Background(), tenantPK(tenant), skEnrolment)
	if err != nil {
		e.t.Fatal(err)
	}
	return ok
}

const listGrants = "/v1/accounts/" + tenant + "/grants"

// Invariant: an account that no app set up is set up by the first request a device of its person's signs, and by nothing less
// Category: authority
// Attack: Coach asks for an app, a person's session reads what's there or opens a sign-in, or somebody asks with no signature
// Refused: each has its answer, and none makes a key; the phone's silent look does, once, and its yes connects as on any account
func TestTheFirstSignatureSetsAnAccountUp(t *testing.T) {
	e := newEnv(t)
	e.givesKeys()
	e.tappers()
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, "s_computer")
	if list, ok := out["connections"].([]any); st != 200 || !ok || len(list) != 0 {
		t.Fatalf("a person's own look at an account with no key: %d %v", st, out)
	}
	id, digest := e.request()
	st, out = e.do("GET", "/v1/accounts/"+tenant+"/agents/agt_taf/grants", nil, nil, "k_setup")
	if list, _ := out["grants"].([]any); st != 200 || len(list) != 1 {
		t.Fatalf("what Coach asked for, read by Coach: %d %v", st, out)
	}
	if st, _ := e.do("GET", listGrants, nil, nil, "k_setup"); st != 403 {
		t.Fatalf("the list with a key and no signature: %d", st)
	}
	if e.hasKey() || e.kiff.FirstKeyAsked != 0 {
		t.Fatalf("a key was made before any signature: KIFF was asked %d times", e.kiff.FirstKeyAsked)
	}
	st, out = e.do("GET", listGrants, nil, e.phone, "")
	if list, _ := out["grants"].([]any); st != 200 || len(list) != 1 || e.kiff.FirstKeyAsked != 1 || !e.hasKey() {
		t.Fatalf("the phone's look: %d %v, KIFF asked %d times", st, out, e.kiff.FirstKeyAsked)
	}
	if len(e.kiff.Connections(tenant)) != 0 {
		t.Fatal("the key alone connected something")
	}
	if st, out := e.approveAndSignIn(id, digest); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("its yes: %d %v", st, out)
	}
	if st, _ := e.do("GET", listGrants, nil, e.device("dev_ipad"), ""); st != 200 || e.kiff.FirstKeyAsked != 1 {
		t.Fatalf("another device: %d, KIFF asked %d times", st, e.kiff.FirstKeyAsked)
	}
}

// Invariant: a sign-in by a tap needs no key, makes none, and gives nothing till a device signs
// Category: authority
// Attack: a newcomer's computer opens and finishes an app's sign-in before anything set the account up
// Refused: nothing reaches KIFF by it; the phone then reads the card and its yes connects it
func TestATapNeedsNoKeyAndMakesNone(t *testing.T) {
	e, f := newConnectorFixtureNotSetUp(t)
	e.givesKeys()
	e.tappers()
	v := requestConnector(t, e)
	id := v["id"].(string)
	if st, out := e.tap(id, "open", "s_computer", map[string]any{"digest": v["digest"]}); st != 200 || out["sign_in_url"] == nil {
		t.Fatalf("open: %d %v", st, out)
	}
	code := map[string]string{"confirm": e.codeOnThePage(f.callback + "&connected_account_id=untrusted&status=ACTIVE")}
	if st, out := e.tap(id, "confirm", "s_computer", code); st != 200 || out["status"] != StatusListed {
		t.Fatalf("confirm: %d %v", st, out)
	}
	if e.hasKey() || e.kiff.FirstKeyAsked != 0 || len(e.kiff.Connections(tenant)) != 0 {
		t.Fatalf("a tap set the account up: KIFF asked %d times, %d tools there", e.kiff.FirstKeyAsked, len(e.kiff.Connections(tenant)))
	}
	if st, out := e.do("GET", listGrants, nil, e.phone, ""); st != 200 {
		t.Fatalf("the phone's look: %d %v", st, out)
	}
	setConnectorTools(t, e, id)
	g, _ := e.s.loadGrant(context.Background(), tenant, id)
	ph, _ := profile.Digest(g.Request.Profile)
	yes := map[string]any{"digest": g.Digest, "kiff_profile": ProfileDigests{ProfileSHA256: ph, WordsSHA256: strings.Repeat("a", 64)}}
	if st, out := e.do("POST", listGrants+"/"+id+"/approve", yes, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("its yes: %d %v", st, out)
	}
}

// Invariant: tools set before the account is set up are declared by the request that sets it up, so their card stands at that
// person's first look; until then whoever set them hears what's missing
// Category: honesty
// Attack: somebody new signs in at their computer, and their phone is opened only once there's something to approve
func TestWhatWaitedForTheKeyIsDeclaredWithIt(t *testing.T) {
	for name, comes := range map[string]func(*testing.T, *env){
		"by the phone's first look": func(t *testing.T, e *env) {
			if st, out := e.do("GET", listGrants, nil, e.phone, ""); st != 200 || !strings.Contains(mustJSONString(out), `"job_connection":{`) {
				t.Fatalf("the phone's first look: %d %v", st, out)
			}
		},
		"by an app's own key": func(t *testing.T, e *env) {
			e.kiff.NoFirstKey = "key_before"
			e.enrol()
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newConnectorFixtureNotSetUp(t)
			e.givesKeys()
			e.tappers()
			v := requestConnector(t, e)
			id := v["id"].(string)
			if st, out := e.tap(id, "open", "s_computer", map[string]any{"digest": v["digest"]}); st != 200 {
				t.Fatalf("open: %d %v", st, out)
			}
			code := map[string]string{"confirm": e.codeOnThePage(f.callback + "&connected_account_id=untrusted&status=ACTIVE")}
			if st, out := e.tap(id, "confirm", "s_computer", code); st != 200 {
				t.Fatalf("confirm: %d %v", st, out)
			}
			p := profile.Profile{V: profile.Version, Vendor: "Support desk", Transport: "rest", Pin: profile.Pin{Kind: "none"}, Source: "drafted", Operations: []profile.Operation{{Tool: "reply_ticket", Title: "Reply to a ticket", Kind: "write", Effect: profile.EffectSends, Shape: "single", Resource: &profile.Resource{Arg: "ticket", Noun: "ticket", Outside: new(true)}, RequiredArguments: []string{"ticket", "text"}}}}
			set := map[string]any{"tools": []ToolRequest{{Tool: "DESK_DEMO_REPLY", Title: "Reply ticket", Name: "reply_ticket"}}, "profile": p}
			if st, out := e.do("POST", listGrants+"/"+id+"/tools", set, nil, "k_setup"); st != 200 || out["reason"] != waitsForAPhone || out["job_connection"] != nil {
				t.Fatalf("set with no key: %d %v", st, out)
			}
			comes(t, e)
			g, err := e.s.loadGrant(context.Background(), tenant, id)
			if err != nil || !g.Declared || len(e.kiff.Connections(tenant)) == 0 {
				t.Fatalf("declared %v, %d tools in KIFF, %v", g.Declared, len(e.kiff.Connections(tenant)), err)
			}
			if _, ok := e.s.jobConnection(g); !ok {
				t.Fatal("no draft can name it")
			}
			if st, out := e.do("POST", listGrants+"/"+id+"/tools", set, nil, "k_setup"); st != 200 || out["reason"] != nil {
				t.Errorf("set again, with the key there: %d %v", st, out)
			}
			g, _ = e.s.loadGrant(context.Background(), tenant, id)
			ph, _ := profile.Digest(g.Request.Profile)
			yes := map[string]any{"digest": g.Digest, "kiff_profile": ProfileDigests{ProfileSHA256: ph, WordsSHA256: strings.Repeat("a", 64)}}
			if st, out := e.do("POST", listGrants+"/"+id+"/approve", yes, e.phone, ""); st != 200 || out["status"] != StatusConnected {
				t.Fatalf("its yes: %d %v", st, out)
			}
		})
	}
}

// Invariant: where KIFF gives no key nothing is kept, and the answer says what's so
// Category: truth
// Attack: a device that isn't the account's, a computer that only views, a key somebody took away, a KIFF that's out of reach, a
// planque with no secret, a key that isn't a connector's, an account being deleted, an old signature
// Refused: each with its own answer, and the next one asks anew
func TestAnAccountIsntSetUpWithoutKIFFsKey(t *testing.T) {
	gone := kiff.Me{APIKey: true, TenantID: tenant, Roles: []string{"admin"}, Capabilities: []string{"read", "tools.connect", "keys.manage"}}
	for name, c := range map[string]struct {
		shut  func(*env)
		st    int
		asked int
	}{
		"a device KIFF doesn't know": {func(e *env) { e.kiff.NoFirstKey = "unknown_device" }, 401, 1},
		"not theirs to connect":      {func(e *env) { e.kiff.NoFirstKey = "not_allowed" }, 403, 1},
		"it only views":              {func(e *env) { e.kiff.NoFirstKey = "view_only" }, 403, 1},
		"somebody took it away":      {func(e *env) { e.kiff.NoFirstKey = "key_before" }, 403, 1},
		"one was just given":         {func(e *env) { e.kiff.NoFirstKey = "key_just_made" }, 503, 1},
		"planque holds no secret":    {func(e *env) { e.s.KIFF.EventSecret = nil }, 403, 0},
		"KIFF takes another secret":  {func(e *env) { e.s.KIFF.EventSecret = func(context.Context) (string, error) { return "another", nil } }, 403, 0},
		"KIFF is out of reach":       {func(e *env) { e.s.KIFF.API = "http://127.0.0.1:1" }, 502, 0},
		"more than a connector":      {func(e *env) { e.kiff.FirstKey = &gone }, 403, 1},
		"another account's": {func(e *env) {
			e.kiff.FirstKey = &kiff.Me{APIKey: true, TenantID: "tnt_other", Roles: []string{"connector"}, Capabilities: []string{"tools.connect"}}
		}, 403, 1},
		"being deleted": {func(e *env) {
			if err := putDoc(context.Background(), e.kv, store.Item{PK: tenantPK(tenant), SK: skDeletionHalt}, deletionHalt{By: "x"}, store.Cond{}); err != nil {
				e.t.Fatal(err)
			}
		}, 409, 0},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.givesKeys()
			c.shut(e)
			if st, out := e.do("GET", listGrants, nil, e.phone, ""); st != c.st || e.kiff.FirstKeyAsked != c.asked || e.hasKey() {
				t.Errorf("%d %v, KIFF asked %d times, kept %v", st, out, e.kiff.FirstKeyAsked, e.hasKey())
			}
			if _, held, _ := e.kv.Get(context.Background(), tenantPK(tenant), skFirstKey); held {
				t.Error("nobody can ask again")
			}
		})
	}
	e := newEnv(t)
	e.givesKeys()
	req, _ := http.NewRequest("GET", e.url+listGrants, nil)
	e.phone.Now = func() time.Time { return time.Now().Add(-time.Hour) }
	e.phone.Sign(req, tenant, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 || e.kiff.FirstKeyAsked != 0 {
		t.Errorf("an hour old: %d, KIFF asked %d times", res.StatusCode, e.kiff.FirstKeyAsked)
	}
}

// Invariant: an account has one key, however many of its devices sign at once
// Category: correctness
// Attack: a phone, a tablet and a computer open tafs in the same second, on two servers; whoever asked first never came back
// Refused: KIFF is asked once and the others wait for its answer; a lease that nobody gave back ends by itself
func TestDevicesAtOnceSetAnAccountUpOnce(t *testing.T) {
	e := newEnv(t)
	e.givesKeys()
	left := store.Item{PK: tenantPK(tenant), SK: skFirstKey, Ver: 1, Lease: time.Now().Add(-time.Second).UnixMilli()}
	if err := putDoc(context.Background(), e.kv, left, struct{}{}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.kiff.BeforeFirstKey = func() { time.Sleep(300 * time.Millisecond) }
	var phones []*fakes.Phone
	for _, id := range []string{"dev_a", "dev_b", "dev_c", "dev_d"} {
		phones = append(phones, e.device(id))
	}
	said := make([]int, len(phones))
	var wg sync.WaitGroup
	for i, p := range phones {
		wg.Go(func() { said[i], _ = e.do("GET", listGrants, nil, p, "") })
	}
	wg.Wait()
	if slices.ContainsFunc(said, func(st int) bool { return st != 200 }) || e.kiff.FirstKeyAsked != 1 {
		t.Fatalf("%v, KIFF asked %d times", said, e.kiff.FirstKeyAsked)
	}
}

// Invariant: a key that an app hands over while KIFF is asked for one stands
// Category: correctness
// Attack: an app of before enrols its own in between
// Refused: the one it handed over isn't overwritten, and the look that waited is answered with it
func TestAnAppsOwnKeyStandsOverTheFirst(t *testing.T) {
	e := newEnv(t)
	e.givesKeys()
	ipad := e.device("dev_ipad")
	e.kiff.BeforeFirstKey = func() {
		if st, out := e.enrolAs(ipad); st != 201 {
			t.Errorf("the app's own: %d %v", st, out)
		}
	}
	if st, out := e.do("GET", listGrants, nil, e.phone, ""); st != 200 {
		t.Fatalf("%d %v", st, out)
	}
	if key, err := e.s.connectorKey(context.Background(), tenant); err != nil || key != "k_connector" {
		t.Fatalf("the account's key is %q, %v", key, err)
	}
}

// Invariant: an app that asks whether it has to make a key hears that it hasn't
// Category: correctness
// Attack: the version with people sets an account up as it always did
// Refused: it makes none, since its own question set the account up; where KIFF gives none it's told to, as before
func TestAnAppsQuestionSetsTheAccountUp(t *testing.T) {
	e := newEnv(t)
	e.givesKeys()
	path := "/v1/accounts/" + tenant + "/enrolment"
	if st, out := e.do("POST", path, map[string]string{}, e.phone, ""); st != 200 || out["kept"] != true || !e.hasKey() {
		t.Fatalf("%d %v", st, out)
	}
	none := newEnv(t)
	none.givesKeys()
	none.kiff.NoFirstKey = "key_before"
	if st, out := none.do("POST", path, map[string]string{}, none.phone, ""); st != 409 || out["code"] != "needs_key" {
		t.Fatalf("%d %v", st, out)
	}
	down := newEnv(t)
	down.givesKeys()
	down.s.KIFF.API = "http://127.0.0.1:1"
	if st, out := down.do("POST", path, map[string]string{}, down.phone, ""); st != 502 {
		t.Fatalf("KIFF out of reach: %d %v, and it would make a second key", st, out)
	}
	coming := newEnv(t)
	coming.givesKeys()
	coming.kiff.NoFirstKey = "key_just_made"
	if st, out := coming.do("POST", path, map[string]string{}, coming.phone, ""); st != 503 {
		t.Fatalf("one on its way: %d %v, and it would make a second key", st, out)
	}
}

// Invariant: an account that's deleted before anything set it up leaves nothing here
// Category: truth
// Attack: its person asked for an app and signed in to it by a tap, never signed, and deletes their account
// Refused: the request, the sign-in and the name of their account there are gone; asked again, there's nothing
func TestAnAccountDeletedBeforeItsKeyLeavesNothing(t *testing.T) {
	e, f := newConnectorFixtureNotSetUp(t)
	e.givesKeys()
	e.tappers()
	v := requestConnector(t, e)
	id := v["id"].(string)
	if st, out := e.tap(id, "open", "s_computer", map[string]any{"digest": v["digest"]}); st != 200 {
		t.Fatalf("open: %d %v", st, out)
	}
	code := map[string]string{"confirm": e.codeOnThePage(f.callback + "&connected_account_id=untrusted&status=ACTIVE")}
	if st, out := e.tap(id, "confirm", "s_computer", code); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "deleted_pending"})
	if st, out := e.signedStep(permit.StepHalt); st != 200 {
		t.Fatalf("halt: %d %v", st, out)
	}
	ended := time.Now().Add(-time.Minute)
	e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "erasing", WindowEnds: &ended})
	if st, out := e.signedStep(permit.StepErase); st != 200 || out["grants"] != float64(1) {
		t.Fatalf("erase: %d %v", st, out)
	}
	if left, err := e.kv.Query(context.Background(), tenantPK(tenant), ""); err != nil || len(left) != 0 {
		t.Fatalf("%d records are left, the first %s, %v", len(left), left[0].SK, err)
	}
	if st, _ := e.signedStep(permit.StepErase); st != 204 {
		t.Fatalf("erase again: %d", st)
	}
	if e.kiff.FirstKeyAsked != 0 {
		t.Error("a key was made to delete it")
	}
}

// Invariant: KIFF is asked for first keys no more than a network's devices could need, and an account that's set up isn't held by it
// Category: availability
// Attack: made-up devices on made-up accounts, one after the other, from one network
// Refused: past the bound, with the answer of an account KIFF gives no key for, and KIFF isn't asked
func TestMadeUpDevicesHaveKIFFAskedABoundedNumberOfTimes(t *testing.T) {
	e := newEnv(t)
	e.givesKeys()
	if st, _ := e.do("GET", listGrants, nil, e.phone, ""); st != 200 {
		t.Fatalf("a person's phone: %d", st)
	}
	stranger := e.device("dev_stranger")
	stranger.DeviceID = "dev_nobody"
	for i := range firstKeyAsks + 5 {
		st, out := e.do("GET", fmt.Sprintf("/v1/accounts/t_made_up_%d/grants", i), nil, stranger, "")
		if st < 400 {
			t.Fatalf("made up, %d: %d %v", i, st, out)
		}
	}
	if e.kiff.FirstKeyAsked != firstKeyAsks {
		t.Errorf("KIFF was asked %d times; want %d", e.kiff.FirstKeyAsked, firstKeyAsks)
	}
	if st, out := e.do("GET", listGrants+"?include=disconnected", nil, e.phone, ""); st != 200 {
		t.Errorf("the person's phone, after: %d %v", st, out)
	}
	now := e.s.now()
	e.s.Now = func() time.Time { return now.Add(firstKeyWindow) }
	stranger.Now = e.s.Now
	e.do("GET", "/v1/accounts/t_made_up_later/grants", nil, stranger, "")
	if e.kiff.FirstKeyAsked != firstKeyAsks+1 {
		t.Errorf("in the next window KIFF was asked %d times", e.kiff.FirstKeyAsked)
	}
}
