package planque

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
)

// The lookups and proofs of tafs's vectors/chrome-qr-pairing.json: planque
// never sees the secret, so it checks only their shapes and relays them as
// given. (The vector's keys are byte patterns, not P-256 keys, so the tests
// make their own.)
const (
	qrLookup       = "K7QF29XMDPQRT"
	typedLookup    = "K7QF29XM"
	qrExtProof     = "EdIMuM-TRmSdj_M9hn7faBf2WUCuuyHrCLdVOgIbQ4A"
	qrPhoneProof   = "UOW2XfA1rIo_bJ9XsS4DaLpnVXFPTIpdwAjG4Pp7pmg"
	typedExtProof  = "aRO0ZguETMVDlzJPg8BWXC63BkuCV8SQ8UXHO9jy0Os"
	typedPhoneProf = "QC9-o4RdeIckz4Q6Cv7MuTbhrZ2knHDF9NxcqBzzIdE"
)

func extensionStarts(e *env, lookup, key, proof string) (int, map[string]any) {
	return e.do("POST", "/v1/extension/pairings", map[string]any{"lookup": lookup, "key": key, "version": "1.0.0", "manifest_hash": releasedManifest,
		"browser": "Chrome 150", "os": "macOS 15", "proof": proof}, nil, "")
}

// The whole pairing by QR: Chrome starts it on a lookup it drew, the phone
// claims it with its key and proof and reads Chrome's, Chrome reads the
// phone's (to check it and show the match code), the phone confirms with the
// key it claimed with, and Chrome collects the confirmation once.
func TestAChromeStartsAPairingAndThePhoneClaimsIt(t *testing.T) {
	for name, c := range map[string]struct{ lookup, extProof, phoneProof string }{
		"qr":    {qrLookup, qrExtProof, qrPhoneProof},
		"typed": {typedLookup, typedExtProof, typedPhoneProf},
	} {
		t.Run(name, func(t *testing.T) {
			e := chromeEnv(t)
			acct := "/v1/accounts/" + tenant
			extKey, extSum := p256Key(t)
			st, out := extensionStarts(e, c.lookup, extKey, c.extProof)
			if st != 201 || out["expires_in"] != float64(120) {
				t.Fatalf("start: %d %v", st, out)
			}
			collect := func(key string) (int, map[string]any) {
				return e.do("GET", "/v1/extension/pairings/"+c.lookup+"?key="+key, nil, nil, "")
			}
			if st, out := collect(extKey); st != 202 || out["status"] != "waiting_for_phone" {
				t.Fatalf("collect before the claim: %d %v", st, out)
			}
			phoneKey, _ := p256Key(t)
			st, out = e.do("POST", acct+"/chromes/pairings/"+c.lookup+"/claim", map[string]any{"phone_key": phoneKey, "phone_proof": c.phoneProof}, e.phone, "")
			if st != 200 || out["key"] != extKey || out["key_sha256"] != extSum || out["proof"] != c.extProof || out["browser"] != "Chrome 150" || out["status"] != "waiting_for_phone" {
				t.Fatalf("claim: %d %v", st, out)
			}
			pairing := out["pairing"].(string)
			// Chrome reads the phone's key and proof as the phone gave them; another
			// key reads nothing.
			if st, _ := collect(phoneKey); st != 404 {
				t.Fatalf("another key read the claim: %d", st)
			}
			if st, out := collect(extKey); st != 200 || out["claimed"] != true || out["phone_key"] != phoneKey || out["phone_proof"] != c.phoneProof {
				t.Fatalf("collect after the claim: %d %v", st, out)
			}
			// The claimed pairing is the account's for chromePairingTTL from the claim.
			e.s.Now = func() time.Time { return time.Now().Add(chromeUnclaimedTTL + time.Minute) }
			if st, out := e.do("GET", acct+"/chromes/pairings/"+pairing, nil, e.phone, ""); st != 200 || out["key"] != extKey {
				t.Fatalf("the phone's read after 3 minutes: %d %v", st, out)
			}
			e.s.Now = nil
			confirm := func(phone string) (int, map[string]any) {
				return e.do("POST", acct+"/chromes/pairings/"+pairing+"/confirm", map[string]any{"chrome_key_sha256": extSum, "name": "Work Mac",
					"phone_key": phone, "phone_proof": c.phoneProof, "phone_sig": b64(64)}, e.phone, "")
			}
			other, _ := p256Key(t)
			if st, out := confirm(other); st != 409 || !strings.Contains(mustJSONString(out), "claimed with") {
				t.Fatalf("confirmed with another phone key: %d %v", st, out)
			}
			st, out = confirm(phoneKey)
			if st != 200 || !chromeIDRe.MatchString(out["chrome_id"].(string)) {
				t.Fatalf("confirm: %d %v", st, out)
			}
			chrome := out["chrome_id"].(string)
			if st, out := collect(extKey); st != 200 || out["chrome_id"] != chrome || out["phone_key"] != phoneKey || out["pairing"] != pairing {
				t.Fatalf("collect the confirmation: %d %v", st, out)
			}
			if st, _ := collect(extKey); st != 404 {
				t.Fatalf("collected twice: %d", st)
			}
			var c2 Chrome
			if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skChrome(chrome), &c2); err != nil || c2.Key != extKey || c2.Name != "Work Mac" {
				t.Fatalf("the Chrome kept: %+v %v", c2, err)
			}
		})
	}
}

// What a start is refused for: no offer, a lookup of another shape, an
// unreleased build, a lookup already live; and a started pairing takes no
// key post (it came with its key), nor is it spent by one.
func TestAStartIsRefused(t *testing.T) {
	e := chromeEnv(t)
	key, _ := p256Key(t)
	for _, l := range []string{"K7QF", "K7QF29XMDPQR", "K7QF29XMDPQRTV", "K7QF29XMDPQRU", "k7qf29xm", ""} {
		if st, out := extensionStarts(e, l, key, qrExtProof); st != 400 {
			t.Errorf("lookup %q: %d %v", l, st, out)
		}
	}
	st, out := e.do("POST", "/v1/extension/pairings", map[string]any{"lookup": qrLookup, "key": key, "version": "1.0.0", "manifest_hash": strings.Repeat("b", 64),
		"proof": qrExtProof}, nil, "")
	if st != 403 {
		t.Errorf("an unreleased build: %d %v", st, out)
	}
	if st, out := extensionStarts(e, qrLookup, key, "short"); st != 400 {
		t.Errorf("a proof that isn't an HMAC: %d %v", st, out)
	}
	if st, out := extensionStarts(e, qrLookup, key, qrExtProof); st != 201 {
		t.Fatalf("start: %d %v", st, out)
	}
	other, _ := p256Key(t)
	if st, out := extensionStarts(e, qrLookup, other, qrExtProof); st != 409 {
		t.Errorf("a live lookup started again: %d %v", st, out)
	}
	if st, out := extensionPosts(e, qrLookup, other, releasedManifest); st != 404 {
		t.Errorf("a key post on a started lookup: %d %v", st, out)
	}
	if st, out := e.do("GET", "/v1/extension/pairings/"+qrLookup+"?key="+key, nil, nil, ""); st != 202 {
		t.Errorf("the start after a key post: %d %v", st, out)
	}
	e.s.ChromeOffer = ChromeOffer{}
	if st, out := extensionStarts(e, typedLookup, key, qrExtProof); st != 404 {
		t.Errorf("not offered: %d %v", st, out)
	}
}

// A claim says one thing for any code it can't take: unknown, not a started
// one, past its two unclaimed minutes, or claimed already.
func TestAClaimTakesALiveStartedCodeOnce(t *testing.T) {
	e := chromeEnv(t)
	acct := "/v1/accounts/" + tenant
	claim := func(lookup string) (int, map[string]any) {
		phoneKey, _ := p256Key(t)
		return e.do("POST", acct+"/chromes/pairings/"+lookup+"/claim", map[string]any{"phone_key": phoneKey, "phone_proof": qrPhoneProof}, e.phone, "")
	}
	gone := func(what string, st int, out map[string]any) {
		t.Helper()
		if st != 404 || !strings.Contains(mustJSONString(out), "show a new code") {
			t.Errorf("%s: %d %v", what, st, out)
		}
	}
	st, out := claim(qrLookup)
	gone("unknown", st, out)
	// A code the phone opened (step 1 of the typed pairing) is no started one.
	st, out = e.do("POST", acct+"/chromes/pairings", map[string]any{}, e.phone, "")
	if st != 201 {
		t.Fatalf("open: %d %v", st, out)
	}
	st, out = claim(out["lookup"].(string))
	gone("a phone-opened code", st, out)

	key, _ := p256Key(t)
	if st, out := extensionStarts(e, qrLookup, key, qrExtProof); st != 201 {
		t.Fatalf("start: %d %v", st, out)
	}
	e.s.Now = func() time.Time { return time.Now().Add(chromeUnclaimedTTL + time.Second) }
	st, out = claim(qrLookup)
	gone("past two minutes", st, out)
	e.s.Now = nil

	if st, out := extensionStarts(e, typedLookup, key, qrExtProof); st != 201 {
		t.Fatalf("start: %d %v", st, out)
	}
	if st, out := claim(typedLookup); st != 200 {
		t.Fatalf("claim: %d %v", st, out)
	}
	st, out = claim(typedLookup)
	gone("claimed already", st, out)
	if st, out := e.do("POST", acct+"/chromes/pairings/"+typedLookup+"/claim", map[string]any{"phone_key": "x", "phone_proof": qrPhoneProof}, e.phone, ""); st != 400 {
		t.Errorf("a phone key that isn't one: %d %v", st, out)
	}
	// Unsigned, a claim is the phone's own route like the others.
	if st, _ := e.do("POST", acct+"/chromes/pairings/"+typedLookup+"/claim", map[string]any{"phone_key": key, "phone_proof": qrPhoneProof}, nil, ""); st != 401 {
		t.Errorf("an unsigned claim: %d", st)
	}
}

// The phone's No, and Chrome refusing the phone's proof, each end the
// pairing: Chrome reads 410, nothing confirms it, its lookup isn't used
// again, and planque keeps nothing a step reads.
func TestANoOrARefusedProofEndsThePairing(t *testing.T) {
	for _, how := range []string{"no", "refused"} {
		t.Run(how, func(t *testing.T) {
			e := chromeEnv(t)
			acct := "/v1/accounts/" + tenant
			extKey, extSum := p256Key(t)
			if st, out := extensionStarts(e, qrLookup, extKey, qrExtProof); st != 201 {
				t.Fatalf("start: %d %v", st, out)
			}
			refused := func(key string) (int, map[string]any) {
				return e.do("POST", "/v1/extension/pairings/"+qrLookup+"/refused?key="+key, map[string]any{}, nil, "")
			}
			if st, _ := refused(extKey); st != 404 {
				t.Fatalf("a refusal before any claim: %d", st)
			}
			phoneKey, _ := p256Key(t)
			st, out := e.do("POST", acct+"/chromes/pairings/"+qrLookup+"/claim", map[string]any{"phone_key": phoneKey, "phone_proof": qrPhoneProof}, e.phone, "")
			if st != 200 {
				t.Fatalf("claim: %d %v", st, out)
			}
			pairing := out["pairing"].(string)
			switch how {
			case "no":
				if st, out := e.do("DELETE", acct+"/chromes/pairings/"+pairing, nil, e.phone, ""); st != 200 || out["status"] != "ended" {
					t.Fatalf("no: %d %v", st, out)
				}
			case "refused":
				if st, _ := refused(phoneKey); st != 404 {
					t.Fatalf("a refusal by another key: %d", st)
				}
				if st, out := refused(extKey); st != 200 {
					t.Fatalf("refused: %d %v", st, out)
				}
			}
			if st, _ := e.do("GET", "/v1/extension/pairings/"+qrLookup+"?key="+extKey, nil, nil, ""); st != 410 {
				t.Errorf("Chrome's read after it ended: %d", st)
			}
			if st, out := e.do("POST", acct+"/chromes/pairings/"+pairing+"/confirm", map[string]any{"chrome_key_sha256": extSum, "name": "Work Mac",
				"phone_key": phoneKey, "phone_proof": qrPhoneProof, "phone_sig": b64(64)}, e.phone, ""); st != 404 {
				t.Errorf("confirmed after it ended: %d %v", st, out)
			}
			if st, out := e.do("GET", acct+"/chromes/pairings/"+pairing, nil, e.phone, ""); st != 200 || out["status"] != "ended" || out["key"] != nil {
				t.Errorf("the phone's read after it ended: %d %v", st, out)
			}
			other, _ := p256Key(t)
			if st, _ := extensionStarts(e, qrLookup, other, qrExtProof); st != 409 {
				t.Errorf("the lookup started again: %d", st)
			}
			var p ChromePairing
			if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skChromePairing(pairing), &p); err != nil || !p.Ended ||
				p.PhoneKey != "" || p.PhoneProof != "" || p.Proof != "" || p.KiffOffer != "" || p.Browser != "" {
				t.Errorf("kept after it ended: %+v %v", p, err)
			}
		})
	}
}

// A confirmed pairing isn't ended by a No: the Chrome is removed instead.
func TestANoAfterTheConfirmIsRefused(t *testing.T) {
	e := chromeEnv(t)
	acct := "/v1/accounts/" + tenant
	extKey, extSum := p256Key(t)
	if st, out := extensionStarts(e, qrLookup, extKey, qrExtProof); st != 201 {
		t.Fatalf("start: %d %v", st, out)
	}
	phoneKey, _ := p256Key(t)
	_, out := e.do("POST", acct+"/chromes/pairings/"+qrLookup+"/claim", map[string]any{"phone_key": phoneKey, "phone_proof": qrPhoneProof}, e.phone, "")
	pairing := out["pairing"].(string)
	if st, out := e.do("POST", acct+"/chromes/pairings/"+pairing+"/confirm", map[string]any{"chrome_key_sha256": extSum, "name": "Work Mac",
		"phone_key": phoneKey, "phone_proof": qrPhoneProof, "phone_sig": b64(64)}, e.phone, ""); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	if st, out := e.do("DELETE", acct+"/chromes/pairings/"+pairing, nil, e.phone, ""); st != 409 {
		t.Errorf("no after the confirm: %d %v", st, out)
	}
}

// Starts are counted per address and in all, 409s too; claims per account,
// per address and in all.
func TestStartsAndClaimsAreLimited(t *testing.T) {
	t.Run("starts from one address, a taken lookup counted", func(t *testing.T) {
		e := chromeEnv(t)
		key, _ := p256Key(t)
		if st, _ := extensionStarts(e, qrLookup, key, qrExtProof); st != 201 {
			t.Fatal(st)
		}
		for i := 1; i < chromeStartsPerAddress; i++ {
			if st, _ := extensionStarts(e, qrLookup, key, qrExtProof); st != 409 {
				t.Fatalf("start %d: %d", i, st)
			}
		}
		if st, _ := extensionStarts(e, typedLookup, key, qrExtProof); st != 429 {
			t.Fatalf("a start over the limit: %d", st)
		}
	})
	t.Run("starts from many addresses", func(t *testing.T) {
		e := chromeEnv(t)
		h := e.s.Handler()
		start := func(addr string) int {
			r := httptest.NewRequest("POST", "/v1/extension/pairings", strings.NewReader(`{}`))
			r.RemoteAddr = addr
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w.Code
		}
		for i := range chromeStartsInAll {
			if st := start(fmt.Sprintf("198.51.%d.%d:443", i/250, i%250)); st == 429 {
				t.Fatalf("start %d refused under the limit", i)
			}
		}
		if st := start("203.0.113.9:443"); st != 429 {
			t.Fatalf("a start over the limit in all: %d", st)
		}
	})
	t.Run("claims by one account", func(t *testing.T) {
		e := chromeEnv(t)
		acct := "/v1/accounts/" + tenant
		for i := range chromeClaimsPerAccount {
			phoneKey, _ := p256Key(t)
			if st, _ := e.do("POST", acct+"/chromes/pairings/"+qrLookup+"/claim", map[string]any{"phone_key": phoneKey, "phone_proof": qrPhoneProof}, e.phone, ""); st != 404 {
				t.Fatalf("claim %d: %d", i, st)
			}
		}
		phoneKey, _ := p256Key(t)
		if st, _ := e.do("POST", acct+"/chromes/pairings/"+qrLookup+"/claim", map[string]any{"phone_key": phoneKey, "phone_proof": qrPhoneProof}, e.phone, ""); st != 429 {
			t.Fatalf("a claim over the limit: %d", st)
		}
	})
}

// A taken lookup counts toward the address's starts as a new one does: a
// sweep of 409s alone reaches the 429, with no start made.
func TestTakenLookupsCountTowardTheStartLimit(t *testing.T) {
	e := chromeEnv(t)
	key, _ := p256Key(t)
	// The lookup is live under another pairing already.
	if err := putDoc(context.Background(), e.s.KV, store.Item{PK: pkChromeLookup(qrLookup), SK: "-", TTL: time.Now().Add(time.Hour).Unix()},
		chromeLookupRef{Pairing: "pr_other"}, store.Cond{NotExists: true}); err != nil {
		t.Fatal(err)
	}
	for i := range chromeStartsPerAddress {
		if st, _ := extensionStarts(e, qrLookup, key, qrExtProof); st != 409 {
			t.Fatalf("start %d on a taken lookup: %d", i, st)
		}
	}
	if st, _ := extensionStarts(e, typedLookup, key, qrExtProof); st != 429 {
		t.Fatalf("a free lookup after %d taken ones: %d, want 429", chromeStartsPerAddress, st)
	}
}

// A lookup another account claimed is never claimed again, even while the
// started row is still there (a claim whose delete of it failed).
func TestAClaimedLookupIsNeverClaimedAgain(t *testing.T) {
	e := chromeEnv(t)
	acct := "/v1/accounts/" + tenant
	key, _ := p256Key(t)
	if st, out := extensionStarts(e, qrLookup, key, qrExtProof); st != 201 {
		t.Fatalf("start: %d %v", st, out)
	}
	var ref chromeLookupRef
	if _, err := getDoc(context.Background(), e.s.KV, pkChromeLookup(qrLookup), "-", &ref); err != nil {
		t.Fatal(err)
	}
	var started ChromePairing
	startedIt, err := getDoc(context.Background(), e.s.KV, pkChromeStarted(ref.Pairing), "-", &started)
	if err != nil {
		t.Fatal(err)
	}
	phoneKey, _ := p256Key(t)
	if st, out := e.do("POST", acct+"/chromes/pairings/"+qrLookup+"/claim", map[string]any{"phone_key": phoneKey, "phone_proof": qrPhoneProof}, e.phone, ""); st != 200 {
		t.Fatalf("claim: %d %v", st, out)
	}
	// The started row comes back, as if the claim's delete of it had failed.
	if err := e.s.KV.Put(context.Background(), startedIt, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	other, _ := p256Key(t)
	st, out := e.do("POST", acct+"/chromes/pairings/"+qrLookup+"/claim", map[string]any{"phone_key": other, "phone_proof": qrPhoneProof}, e.phone, "")
	if st != 404 {
		t.Fatalf("a second claim with the started row there: %d %v", st, out)
	}
	var p ChromePairing
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skChromePairing(ref.Pairing), &p); err != nil || p.PhoneKey != phoneKey {
		t.Fatalf("the first claim's phone key was replaced: %v %v", p.PhoneKey == other, err)
	}
}

// Before it claims, the owner's phone reads the Chrome behind the code it
// scanned: its key, its proof, its browser and system, and its KIFF offer,
// exactly those, so it can check Chrome's proof with the code's secret and
// then make its own, which binds Chrome's key. The read claims nothing (the
// claim after it works), says nothing of the account or the pairing's state,
// answers the same 404 for a code that's unknown, past its two minutes,
// claimed, contested, ended or of another shape, is limited as claims are, and is the phone's
// signed route.
func TestThePhoneReadsTheStartedChromeBeforeItClaims(t *testing.T) {
	e := chromeEnv(t)
	acct := "/v1/accounts/" + tenant
	// Each read is its own signed request (the query keeps two in one second
	// apart: a signature is taken once).
	n := 0
	read := func(lookup string) (int, map[string]any) {
		n++
		return e.do("GET", acct+"/chromes/pairings/"+lookup+"/chrome?try="+fmt.Sprint(n), nil, e.phone, "")
	}
	key, _ := p256Key(t)
	st, out := e.do("POST", "/v1/extension/pairings", map[string]any{"lookup": qrLookup, "key": key, "version": "1.0.0", "manifest_hash": releasedManifest,
		"browser": "Chrome 150", "os": "macOS 15", "proof": qrExtProof, "kiff_offer": "kiff-offer-text"}, nil, "")
	if st != 201 {
		t.Fatalf("start: %d %v", st, out)
	}
	st, out = read(qrLookup)
	want := map[string]any{"key": key, "proof": qrExtProof, "browser": "Chrome 150", "os": "macOS 15", "kiff_offer": "kiff-offer-text"}
	if st != 200 || len(out) != len(want) {
		t.Fatalf("the read: %d %v", st, out)
	}
	for k, v := range want {
		if out[k] != v {
			t.Fatalf("the read's %s: %v, want %v (%v)", k, out[k], v, out)
		}
	}
	// The read claimed nothing: the claim after it takes the code.
	phoneKey, _ := p256Key(t)
	if st, out := e.do("POST", acct+"/chromes/pairings/"+qrLookup+"/claim", map[string]any{"phone_key": phoneKey, "phone_proof": qrPhoneProof}, e.phone, ""); st != 200 || out["key"] != key {
		t.Fatalf("the claim after the read: %d %v", st, out)
	}
	// Claimed, unknown, past its two minutes, another shape: one answer.
	var gone []string
	st, out = read(qrLookup)
	gone = append(gone, fmt.Sprint(st, mustJSONString(out)))
	st, out = read("ZZZZZZZZZZZZZ")
	gone = append(gone, fmt.Sprint(st, mustJSONString(out)))
	if st, out := extensionStarts(e, typedLookup, key, qrExtProof); st != 201 {
		t.Fatalf("start: %d %v", st, out)
	}
	e.s.Now = func() time.Time { return time.Now().Add(chromeUnclaimedTTL + time.Second) }
	st, out = read(typedLookup)
	gone = append(gone, fmt.Sprint(st, mustJSONString(out)))
	e.s.Now = nil
	st, out = read("not-a-lookup")
	gone = append(gone, fmt.Sprint(st, mustJSONString(out)))
	// Contested, or ended, while live and unclaimed: the same 404; the same
	// pairing with neither reads again, so the flag is what refused it.
	ctx := context.Background()
	var ref chromeLookupRef
	if _, err := getDoc(ctx, e.s.KV, pkChromeLookup(typedLookup), "-", &ref); err != nil {
		t.Fatal(err)
	}
	set := func(change func(*ChromePairing)) {
		t.Helper()
		var p ChromePairing
		it, err := getDoc(ctx, e.s.KV, pkChromeStarted(ref.Pairing), "-", &p)
		if err != nil {
			t.Fatal(err)
		}
		change(&p)
		if err := putDoc(ctx, e.s.KV, it, &p, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, flag := range []func(*ChromePairing, bool){
		func(p *ChromePairing, on bool) { p.Contested = on },
		func(p *ChromePairing, on bool) { p.Ended = on },
	} {
		set(func(p *ChromePairing) { flag(p, true) })
		st, out = read(typedLookup)
		gone = append(gone, fmt.Sprint(st, mustJSONString(out)))
		set(func(p *ChromePairing) { flag(p, false) })
		if st, out := read(typedLookup); st != 200 {
			t.Fatalf("the live pairing with the flag off: %d %v", st, out)
		}
	}
	for i, g := range gone {
		if !strings.HasPrefix(g, "404") || g != gone[0] {
			t.Fatalf("answer %d isn't the one 404: %q (first: %q)", i, g, gone[0])
		}
	}
	// Unsigned, it's refused like the phone's other routes.
	if st, _ := e.do("GET", acct+"/chromes/pairings/"+typedLookup+"/chrome", nil, nil, ""); st != 401 {
		t.Errorf("an unsigned read: %d", st)
	}
	// Limited as claims are, per account.
	e2 := chromeEnv(t)
	for i := range chromeClaimsPerAccount {
		if st, _ := e2.do("GET", acct+"/chromes/pairings/"+qrLookup+"/chrome?try="+fmt.Sprint(i), nil, e2.phone, ""); st != 404 {
			t.Fatalf("read %d under the limit: %d", i, st)
		}
	}
	if st, _ := e2.do("GET", acct+"/chromes/pairings/"+qrLookup+"/chrome?try=over", nil, e2.phone, ""); st != 429 {
		t.Fatalf("a read over the account's limit: %d", st)
	}
}
