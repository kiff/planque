package planque

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/store"
)

const releasedManifest = "aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11"

func p256Key(t *testing.T) (string, string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	return base64.RawURLEncoding.EncodeToString(der), hex.EncodeToString(sum[:])
}

func b64(n int) string { return base64.RawURLEncoding.EncodeToString(make([]byte, n)) }

func chromeEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.enrol()
	e.s.ChromeBuilds = map[string]ChromeBuild{releasedManifest: {ManifestSHA256: releasedManifest, Version: "1.0.0", Screenshots: true}}
	e.s.ChromeOffer = ChromeOffer{All: true}
	return e
}

// extensionPosts is the extension's post of its key, from the build the
// manifest's line lists (1.0.0 for one that isn't listed).
func extensionPosts(e *env, lookup, key string, manifest string) (int, map[string]any) {
	version := "1.0.0"
	if b, ok := e.s.ChromeBuilds[manifest]; ok {
		version = b.Version
	}
	return e.do("POST", "/v1/extension/pairings/"+lookup, map[string]any{"key": key, "version": version, "manifest_hash": manifest,
		"browser": "Chrome 131", "os": "macOS 15", "proof": b64(32)}, nil, "")
}

// The whole pairing: the phone opens it, the extension posts its key, the
// phone reads and confirms it, the extension collects the phone's key and
// proofs once; the Chrome is listed, and unpairing removes it.
func TestAChromeIsPairedByThePhoneAndPlanqueRelaysBothKeys(t *testing.T) {
	e := chromeEnv(t)
	acct := "/v1/accounts/" + tenant
	st, out := e.do("POST", acct+"/chromes/pairings", map[string]any{}, e.phone, "")
	if st != 201 || !lookupPattern.MatchString(out["lookup"].(string)) {
		t.Fatalf("open: %d %v", st, out)
	}
	pairing, lookup := out["pairing"].(string), out["lookup"].(string)

	extKey, extSum := p256Key(t)
	if st, out := extensionPosts(e, lookup, extKey, releasedManifest); st != 202 {
		t.Fatalf("the extension's key: %d %v", st, out)
	}
	// Before the phone confirms, the extension learns nothing.
	if st, out := e.do("GET", "/v1/extension/pairings/"+lookup+"?key="+extKey, nil, nil, ""); st != 202 || out["status"] != "waiting_for_phone" {
		t.Fatalf("collect early: %d %v", st, out)
	}
	st, out = e.do("GET", acct+"/chromes/pairings/"+pairing, nil, e.phone, "")
	if st != 200 || out["key"] != extKey || out["key_sha256"] != extSum || out["proof"] == "" || out["browser"] != "Chrome 131" {
		t.Fatalf("the phone's read: %d %v", st, out)
	}
	phoneKey, _ := p256Key(t)
	st, out = e.do("POST", acct+"/chromes/pairings/"+pairing+"/confirm", map[string]any{"chrome_key_sha256": extSum, "name": "Work Mac",
		"phone_key": phoneKey, "phone_proof": b64(32), "phone_sig": b64(64)}, e.phone, "")
	if st != 200 || !chromeIDRe.MatchString(out["chrome_id"].(string)) {
		t.Fatalf("confirm: %d %v", st, out)
	}
	chrome := out["chrome_id"].(string)

	// Another key collects nothing; the posting key collects the phone's
	// key and proofs, once.
	if st, _ := e.do("GET", "/v1/extension/pairings/"+lookup+"?key="+phoneKey, nil, nil, ""); st != 404 {
		t.Fatalf("another key collected: %d", st)
	}
	st, out = e.do("GET", "/v1/extension/pairings/"+lookup+"?key="+extKey, nil, nil, "")
	if st != 200 || out["chrome_id"] != chrome || out["phone_key"] != phoneKey || out["name"] != "Work Mac" || out["phone_sig"] != b64(64) {
		t.Fatalf("collect: %d %v", st, out)
	}
	if st, _ := e.do("GET", "/v1/extension/pairings/"+lookup+"?key="+extKey, nil, nil, ""); st != 404 {
		t.Fatalf("collected twice: %d", st)
	}

	st, out = e.do("GET", acct+"/chromes", nil, e.phone, "")
	if list := out["chromes"].([]any); st != 200 || len(list) != 1 || list[0].(map[string]any)["name"] != "Work Mac" {
		t.Fatalf("list: %d %v", st, out)
	}
	if st, _ := e.do("DELETE", acct+"/chromes/"+chrome, nil, e.phone, ""); st != 200 {
		t.Fatalf("unpair: %d", st)
	}
	// The phone signs each request anew: the same request in the same second
	// is a replay.
	anew := func() { time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second))) }
	anew()
	if _, out := e.do("GET", acct+"/chromes", nil, e.phone, ""); len(out["chromes"].([]any)) != 0 {
		t.Fatalf("still listed after unpairing: %v", out)
	}
	anew()
	if st, _ := e.do("DELETE", acct+"/chromes/"+chrome, nil, e.phone, ""); st != 404 {
		t.Fatalf("unpaired twice: %d", st)
	}
}

// Each refusal: off with no released build; an unreleased build; a second
// Chrome on the same code; a confirmation of another key than the one the
// phone checked; an expired code; the phone's own routes need its
// signature.
func TestAChromePairingRefusesWhatItCantTrust(t *testing.T) {
	acct := "/v1/accounts/" + tenant
	t.Run("off", func(t *testing.T) {
		e := newEnv(t)
		e.enrol()
		if st, _ := e.do("POST", acct+"/chromes/pairings", map[string]any{}, e.phone, ""); st != 404 {
			t.Fatalf("offered with no released build: %d", st)
		}
	})
	open := func(t *testing.T, e *env) (string, string) {
		_, out := e.do("POST", acct+"/chromes/pairings", map[string]any{}, e.phone, "")
		return out["pairing"].(string), out["lookup"].(string)
	}
	t.Run("unreleased build", func(t *testing.T) {
		e := chromeEnv(t)
		_, lookup := open(t, e)
		key, _ := p256Key(t)
		if st, out := extensionPosts(e, lookup, key, strings.Repeat("b", 64)); st != 403 || !strings.Contains(out["error"].(string), "isn't a released one") {
			t.Fatalf("an unreleased build: %d %v", st, out)
		}
	})
	t.Run("a second Chrome", func(t *testing.T) {
		e := chromeEnv(t)
		pairing, lookup := open(t, e)
		first, firstSum := p256Key(t)
		second, _ := p256Key(t)
		if st, _ := extensionPosts(e, lookup, first, releasedManifest); st != 202 {
			t.Fatal("first")
		}
		// The second post answers as an unknown code does, and spends it.
		if st, _ := extensionPosts(e, lookup, second, releasedManifest); st != 404 {
			t.Fatalf("a second Chrome took the code: %d", st)
		}
		if _, out := e.do("GET", acct+"/chromes/pairings/"+pairing, nil, e.phone, ""); out["status"] != "contested" || out["key"] != nil {
			t.Fatalf("the phone wasn't told: %v", out)
		}
		if st, _ := e.do("GET", "/v1/extension/pairings/"+lookup+"?key="+first, nil, nil, ""); st != 404 {
			t.Fatalf("the first Chrome still collects a contested code: %d", st)
		}
		phoneKey, _ := p256Key(t)
		st, _ := e.do("POST", acct+"/chromes/pairings/"+pairing+"/confirm", map[string]any{"chrome_key_sha256": firstSum, "name": "Work Mac",
			"phone_key": phoneKey, "phone_proof": b64(32), "phone_sig": b64(64)}, e.phone, "")
		if st != 409 {
			t.Fatalf("a contested code was confirmed: %d", st)
		}
	})
	t.Run("another key confirmed", func(t *testing.T) {
		e := chromeEnv(t)
		pairing, lookup := open(t, e)
		key, _ := p256Key(t)
		extensionPosts(e, lookup, key, releasedManifest)
		phoneKey, _ := p256Key(t)
		_, otherSum := p256Key(t)
		if st, _ := e.do("POST", acct+"/chromes/pairings/"+pairing+"/confirm", map[string]any{"chrome_key_sha256": otherSum, "name": "Work Mac",
			"phone_key": phoneKey, "phone_proof": b64(32), "phone_sig": b64(64)}, e.phone, ""); st != 409 {
			t.Fatalf("confirmed a key the phone didn't check: %d", st)
		}
		if _, out := e.do("GET", acct+"/chromes", nil, e.phone, ""); len(out["chromes"].([]any)) != 0 {
			t.Fatal("a Chrome was kept")
		}
	})
	t.Run("expired", func(t *testing.T) {
		e := chromeEnv(t)
		_, lookup := open(t, e)
		e.s.Now = func() time.Time { return time.Now().Add(chromePairingTTL + time.Minute) }
		key, _ := p256Key(t)
		if st, _ := extensionPosts(e, lookup, key, releasedManifest); st != 404 {
			t.Fatalf("an expired code: %d", st)
		}
	})
	t.Run("the phone's routes are signed", func(t *testing.T) {
		e := chromeEnv(t)
		if st, _ := e.do("POST", acct+"/chromes/pairings", map[string]any{}, nil, ""); st != 401 {
			t.Fatalf("opened without the phone: %d", st)
		}
		if st, _ := e.do("GET", acct+"/chromes", nil, nil, ""); st != 401 {
			t.Fatalf("listed without the phone: %d", st)
		}
	})
}

func TestChromeBuildsFrom(t *testing.T) {
	got, err := ChromeBuildsFrom(strings.NewReader("# released\n" + releasedManifest + " 1.0.0\n\n"))
	if err != nil || got[releasedManifest].Version != "1.0.0" || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := ChromeBuildsFrom(strings.NewReader("ABC 1.0.0\n")); err == nil {
		t.Fatal("a bad line was taken")
	}
	// "full" is a mark of its own, in any order, at most once.
	for line, want := range map[string]ChromeBuild{
		releasedManifest + " 0.2.42 screenshots look full": {Screenshots: true, Look: true, Full: true},
		releasedManifest + " 0.2.42 full":                  {Full: true},
		releasedManifest + " 0.2.42 full screenshots":      {Screenshots: true, Full: true},
		releasedManifest + " 0.2.42 screenshots look":      {Screenshots: true, Look: true},
	} {
		got, err := ChromeBuildsFrom(strings.NewReader(line + "\n"))
		b := got[releasedManifest]
		if err != nil || b.Screenshots != want.Screenshots || b.Look != want.Look || b.Full != want.Full || b.Version != "0.2.42" {
			t.Fatalf("%q: %+v %v", line, b, err)
		}
	}
	for _, line := range []string{" 0.2.42 full full", " 0.2.42 screenshots look full full", " 0.2.42 fulll"} {
		if _, err := ChromeBuildsFrom(strings.NewReader(releasedManifest + line + "\n")); err == nil {
			t.Fatalf("%q was taken", line)
		}
	}
}

func TestChromeOfferFrom(t *testing.T) {
	for _, c := range []struct {
		offer, tenants string
		want           ChromeOffer
	}{
		{"", "", ChromeOffer{}},
		{"off", "tenants:tnt_a", ChromeOffer{}},
		{"on", "", ChromeOffer{All: true}},
		{"on", "tenants:tnt_a", ChromeOffer{All: true}},
		{"test", "tenants:tnt_a, tnt_b", ChromeOffer{Tenants: map[string]bool{"tnt_a": true, "tnt_b": true}}},
	} {
		got, err := ChromeOfferFrom(c.offer, c.tenants)
		if err != nil || got.All != c.want.All || len(got.Tenants) != len(c.want.Tenants) {
			t.Fatalf("%q %q: %+v %v", c.offer, c.tenants, got, err)
		}
		for id := range c.want.Tenants {
			if !got.Tenants[id] {
				t.Fatalf("%q %q: %s missing from %+v", c.offer, c.tenants, id, got)
			}
		}
	}
	for _, c := range [][2]string{{"test", ""}, {"test", "tnt_a"}, {"test", "tenants:not a tenant"}, {"yes", ""}, {"ON", ""}} {
		if _, err := ChromeOfferFrom(c[0], c[1]); err == nil {
			t.Fatalf("%q %q was taken", c[0], c[1])
		}
	}
}

// Offered to some accounts, the Chrome is the same as off for every other:
// a listed build alone offers it to none, and an account off the list can't
// open, read, confirm or list, nor carry on a pairing opened before, nor
// see its Chromes in the connections. It can still unpair.
func TestTheChromeIsOfferedOnlyToTheAccountsNamed(t *testing.T) {
	acct := "/v1/accounts/" + tenant
	e := chromeEnv(t)
	e.s.ChromeOffer = ChromeOffer{}
	// Each signed request is new: the same one twice is refused as replayed.
	if st, _ := e.do("POST", acct+"/chromes/pairings", map[string]any{"try": 1}, e.phone, ""); st != 404 {
		t.Fatalf("a listed build with no offer: %d", st)
	}
	e.s.ChromeOffer = ChromeOffer{Tenants: map[string]bool{tenant: true}}
	st, out := e.do("POST", acct+"/chromes/pairings", map[string]any{}, e.phone, "")
	if st != 201 {
		t.Fatalf("named: %d %v", st, out)
	}
	pairing, lookup := out["pairing"].(string), out["lookup"].(string)
	if _, out := e.do("GET", acct+"/connections", nil, nil, "k_setup"); out["chromes"] == nil {
		t.Fatalf("named: the connections have no Chromes: %v", out)
	}

	e.s.ChromeOffer = ChromeOffer{Tenants: map[string]bool{"tnt_other": true}}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", acct + "/chromes/pairings", map[string]any{"try": 2}},
		{"GET", acct + "/chromes/pairings/" + pairing, nil},
		{"POST", acct + "/chromes/pairings/" + pairing + "/confirm", map[string]any{}},
		{"GET", acct + "/chromes", nil},
	} {
		if st, out := e.do(c.method, c.path, c.body, e.phone, ""); st != 404 || out["error"] != "a browser in your own Chrome isn't offered here" {
			t.Fatalf("not named, %s %s: %d %v", c.method, c.path, st, out)
		}
	}
	// A pairing opened before answers as an unknown code, so a sweep can't
	// tell it from none.
	extKey, _ := p256Key(t)
	if st, out := extensionPosts(e, lookup, extKey, releasedManifest); st != 404 || out["error"] != "no pairing has that code, or it expired: start again on your phone" {
		t.Fatalf("not named, the extension's key on a pairing opened before: %d %v", st, out)
	}
	if _, out := e.do("GET", acct+"/connections", nil, nil, "k_setup"); out["chromes"] != nil {
		t.Fatalf("not named: the connections name Chromes: %v", out)
	}
	if st, out := e.do("DELETE", acct+"/chromes/chr_workmac0001", nil, e.phone, ""); st == 404 && out["error"] == "a browser in your own Chrome isn't offered here" {
		t.Fatalf("not named, unpair is refused as not offered: %v", out)
	}
}

// A pairing the phone confirmed while its account was offered the Chrome,
// collected after the account is taken off: the extension gets the answer
// for a pairing that isn't its own, never the confirmed Chrome.
func TestAConfirmedPairingIsntCollectedOnceItsAccountIsntOffered(t *testing.T) {
	acct := "/v1/accounts/" + tenant
	e := chromeEnv(t)
	e.s.ChromeOffer = ChromeOffer{Tenants: map[string]bool{tenant: true}}
	_, out := e.do("POST", acct+"/chromes/pairings", map[string]any{}, e.phone, "")
	pairing, lookup := out["pairing"].(string), out["lookup"].(string)
	extKey, extSum := p256Key(t)
	if st, out := extensionPosts(e, lookup, extKey, releasedManifest); st != 202 {
		t.Fatalf("the extension's key: %d %v", st, out)
	}
	phoneKey, _ := p256Key(t)
	if st, out := e.do("POST", acct+"/chromes/pairings/"+pairing+"/confirm", map[string]any{"chrome_key_sha256": extSum, "name": "Work Mac",
		"phone_key": phoneKey, "phone_proof": b64(32), "phone_sig": b64(64)}, e.phone, ""); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	e.s.ChromeOffer = ChromeOffer{Tenants: map[string]bool{"tnt_other": true}}
	st, out := e.do("GET", "/v1/extension/pairings/"+lookup+"?key="+extKey, nil, nil, "")
	if st != 404 || out["error"] != "no pairing for this Chrome" || out["chrome_id"] != nil || out["phone_key"] != nil {
		t.Fatalf("collect once not offered: %d %v", st, out)
	}
}

// Codes are drawn only from the 30 characters the extension and the phones
// read, each about as often as another.
func TestALookupIsInTheContractsAlphabet(t *testing.T) {
	const contract = "23456789ABCDEFGHJKMNPQRSTVWXYZ"
	seen := map[rune]int{}
	for range 3000 {
		l := newLookup()
		if !lookupPattern.MatchString(l) {
			t.Fatalf("%q isn't a lookup", l)
		}
		for _, c := range l {
			if !strings.ContainsRune(contract, c) {
				t.Fatalf("%q has %q, which the extension can't read", l, c)
			}
			seen[c]++
		}
	}
	if len(seen) != len(contract) {
		t.Fatalf("drew %d of %d characters", len(seen), len(contract))
	}
	if lookupPattern.MatchString("UUUU") {
		t.Fatal("the pattern takes U")
	}
}

// A byte at or above 240 (8·30) would favour the first characters; it's
// drawn again, never folded in.
func TestALookupDrawsAgainOverTheLastWholeRound(t *testing.T) {
	bytes := []byte{240, 255, 0, 29, 30, 241, 59}
	i := 0
	if got := lookupFrom(func() byte { i++; return bytes[i-1] }); got != "2Z2Z" {
		t.Fatalf("%q", got)
	}
}

// The extension's routes carry no signature, so a sweep is limited: per
// address on posts and on collects, and across every address on posts.
func TestTheExtensionsRoutesAreLimited(t *testing.T) {
	// Each count is kept per window of the server's clock, so the clock stands
	// still here, at the moment the test starts: on a running clock, a loop that
	// crosses into the next window starts a new count, and the request over the
	// limit is let through. It stands at now, not at a fixed date, because the
	// store drops a count once its expiry has passed on the real clock.
	limitedEnv := func(t *testing.T) *env {
		e := chromeEnv(t)
		at := time.Now().UTC()
		e.s.Now = func() time.Time { return at }
		return e
	}
	t.Run("posts from one address", func(t *testing.T) {
		e := limitedEnv(t)
		key, _ := p256Key(t)
		for i := range chromePostsPerAddress {
			if st, _ := extensionPosts(e, "2222", key, releasedManifest); st != 404 {
				t.Fatalf("post %d: %d", i, st)
			}
		}
		if st, _ := extensionPosts(e, "2223", key, releasedManifest); st != 429 {
			t.Fatalf("post over the limit: %d", st)
		}
	})
	t.Run("collects from one address", func(t *testing.T) {
		e := limitedEnv(t)
		for i := range chromeReadsPerAddress {
			if st, _ := e.do("GET", "/v1/extension/pairings/2222?key=x", nil, nil, ""); st != 404 {
				t.Fatalf("collect %d: %d", i, st)
			}
		}
		if st, _ := e.do("GET", "/v1/extension/pairings/2222?key=x", nil, nil, ""); st != 429 {
			t.Fatalf("collect over the limit: %d", st)
		}
	})
	t.Run("posts from many addresses", func(t *testing.T) {
		e := limitedEnv(t)
		h := e.s.Handler()
		post := func(addr string) int {
			r := httptest.NewRequest("POST", "/v1/extension/pairings/2222", strings.NewReader(`{}`))
			r.RemoteAddr = addr
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w.Code
		}
		for i := range chromePostsInAll {
			if st := post(fmt.Sprintf("198.51.%d.%d:443", i/250, i%250)); st == 429 {
				t.Fatalf("post %d refused under the limit", i)
			}
		}
		if st := post("203.0.113.9:443"); st != 429 {
			t.Fatalf("post over the limit in all: %d", st)
		}
	})
}

// The extension's view-only KIFF device offer rides its key post and reaches
// the phone as given; the collect answer names the pairing the phone signed,
// which the extension needs to check that signature (kiff/tafs docs/chrome.md).
func TestTheKiffOfferReachesThePhoneAndTheCollectNamesThePairing(t *testing.T) {
	e := chromeEnv(t)
	acct := "/v1/accounts/" + tenant
	_, out := e.do("POST", acct+"/chromes/pairings", map[string]any{}, e.phone, "")
	pairing, lookup := out["pairing"].(string), out["lookup"].(string)
	extKey, extSum := p256Key(t)
	offer := `{"exp":"2026-11-21T12:04:30Z","key_store":"software","kind":"extension","name":"tafs for Chrome","platform":"chrome","v":"kiff.pair.v1"}`

	big := strings.Repeat("x", chromeKiffOfferMax+1)
	if st, _ := e.do("POST", "/v1/extension/pairings/"+lookup, map[string]any{"key": extKey, "version": "1.0.0", "manifest_hash": releasedManifest,
		"browser": "Chrome 131", "os": "macOS 15", "proof": b64(32), "kiff_offer": big}, nil, ""); st != 400 {
		t.Fatalf("an offer over 4 KiB: %d", st)
	}
	if st, out := e.do("POST", "/v1/extension/pairings/"+lookup, map[string]any{"key": extKey, "version": "1.0.0", "manifest_hash": releasedManifest,
		"browser": "Chrome 131", "os": "macOS 15", "proof": b64(32), "kiff_offer": offer}, nil, ""); st != 202 {
		t.Fatalf("the extension's key with its KIFF offer: %d %v", st, out)
	}
	if st, out := e.do("GET", acct+"/chromes/pairings/"+pairing, nil, e.phone, ""); st != 200 || out["kiff_offer"] != offer {
		t.Fatalf("the phone reads the offer as given: %d %v", st, out)
	}
	phoneKey, _ := p256Key(t)
	if st, out := e.do("POST", acct+"/chromes/pairings/"+pairing+"/confirm", map[string]any{"chrome_key_sha256": extSum, "name": "Work Mac",
		"phone_key": phoneKey, "phone_proof": b64(32), "phone_sig": b64(64)}, e.phone, ""); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	st, out := e.do("GET", "/v1/extension/pairings/"+lookup+"?key="+extKey, nil, nil, "")
	if st != 200 || out["pairing"] != pairing || out["phone_key"] != phoneKey {
		t.Fatalf("the collect names the pairing: %d %v", st, out)
	}
}

// The account's connections name its paired Chromes, by name alone, while
// the owner's own Chrome is offered, and say nothing of them otherwise: Coach
// offers a taf in Chrome only when one is paired.
func TestTheConnectionsNameThePairedChromesOnlyWhileOffered(t *testing.T) {
	path := "/v1/accounts/" + tenant + "/connections"
	off := newEnv(t)
	off.enrol()
	if st, out := off.do("GET", path, nil, nil, "k_setup"); st != 200 || out["chromes"] != nil {
		t.Fatalf("off: %d %v", st, out)
	}
	e := chromeEnv(t)
	if _, out := e.do("GET", path, nil, nil, "k_setup"); out["chromes"] == nil || len(out["chromes"].([]any)) != 0 {
		t.Fatalf("offered, none paired: %v", out)
	}
	c := Chrome{ID: "chr_workmac0001", Tenant: tenant, Name: "Work Mac", Key: "k", KeySHA256: "s"}
	if err := putDoc(context.Background(), e.s.KV, store.Item{PK: tenantPK(tenant), SK: skChrome(c.ID)}, c, store.Cond{NotExists: true}); err != nil {
		t.Fatal(err)
	}
	_, out := e.do("GET", path, nil, nil, "k_setup")
	list := out["chromes"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["name"] != "Work Mac" || len(list[0].(map[string]any)) != 1 {
		t.Fatalf("paired: %v", out)
	}
	// A person's own session reads each Chrome's id beside its name, from any
	// device, the account's own Chrome included: tafs cloud keeps a Chrome's
	// choices by it. A key, or a key or session bound to an agent, reads the
	// name alone.
	e.kiff.Keys["s_person"] = kiff.Me{TenantID: tenant, Capabilities: []string{"read"}}
	e.kiff.Keys["s_phone"] = kiff.Me{TenantID: tenant, DeviceSession: true, DevicePlatform: "android", Capabilities: []string{"read"}}
	e.kiff.Keys["s_chrome"] = kiff.Me{TenantID: tenant, DeviceSession: true, DevicePlatform: "chrome", Capabilities: []string{"read"}}
	e.kiff.Keys["s_agent"] = kiff.Me{TenantID: tenant, AgentID: "agt_taf", Capabilities: []string{"read"}}
	e.kiff.Keys["k_api"] = kiff.Me{TenantID: tenant, APIKey: true, Capabilities: []string{"read"}}
	for key, want := range map[string]bool{"s_person": true, "s_phone": true, "s_chrome": true, "s_agent": false, "k_api": false, "k_setup": false} {
		st, out := e.do("GET", path, nil, nil, key)
		row := out["chromes"].([]any)[0].(map[string]any)
		if st != 200 || row["name"] != "Work Mac" {
			t.Fatalf("%s: %d %v", key, st, out)
		}
		if id, ok := row["chrome_id"]; ok != want || ok && id != c.ID || !want && len(row) != 1 {
			t.Fatalf("%s reads %v, want the id: %v", key, row, want)
		}
	}
}
