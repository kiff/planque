package planque

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/store"
)

// Pairing by QR: Chrome starts the pairing, the phone claims it by scanning,
// and both show a match code. The secret S stays where it always did, with
// the owner's two devices: Chrome draws it, shows it in the QR (or as a typed
// code), and never sends it; planque relays both keys and can substitute
// neither.
//
//  1. Chrome starts it (unsigned): its key, a lookup it drew, and a proof
//     HMAC(S, key‖lookup‖offer) planque can't check. An unclaimed pairing
//     lives chromeUnclaimedTTL; Chrome shows a new code each minute.
//  2. The phone scans it in the app and claims it (signed): the lookup is
//     the account's from then on, once, and planque answers Chrome's key
//     and proof, which the phone checks with S. The phone's key and its
//     proof go to Chrome the same way. A claimed pairing lives
//     chromePairingTTL.
//  3. Chrome reads the claim and checks the phone's proof; both compute the
//     match code HMAC(S, "match"‖chrome key‖phone key‖lookup) and show it.
//     A phone whose owner says the codes differ ends the pairing; so does
//     Chrome when the phone's proof fails, and planque logs that.
//  4. The phone confirms with its fingerprint (chrome.go's step 3, keeping
//     the phone key the code was shown for), and Chrome collects the
//     confirmation (step 4).
//
// The start carries no signature, so what guards it is counting: per
// address and in all, 409s included, so a sweep of the typed codes is as
// slow as one of new ones. Nothing in a started pairing reaches an account
// until a signed phone claims it, and claims are counted per account, per
// address and in all. Every row carries its expiry: a read treats a row
// past it as gone, and the store deletes it.

// chromeUnclaimedTTL is how long a code Chrome started waits for a phone.
const chromeUnclaimedTTL = 2 * time.Minute

// A started pairing's lookup, drawn by Chrome from lookupAlphabet: 13
// characters in a QR (never typed), or 8 in a typed code, which carries
// 17 more of S.
var (
	qrLookupPattern    = regexp.MustCompile(`^[2-9A-HJKMNP-TV-Z]{13}$`)
	typedLookupPattern = regexp.MustCompile(`^[2-9A-HJKMNP-TV-Z]{8}$`)
)

// startedLookup says lookup has a started pairing's shape.
func startedLookup(lookup string) bool {
	return qrLookupPattern.MatchString(lookup) || typedLookupPattern.MatchString(lookup)
}

// pkChromeStarted keeps a started pairing until a phone claims it: it has
// no account until then.
func pkChromeStarted(id string) string { return "CHROMESTARTED#" + id }

// Starts and claims, counted as the extension's other routes are.
const (
	chromeStartsPerAddress = 30 // starts per address in chromeStartWindow: three pairing screens' worth
	chromeStartWindow      = time.Hour
	chromeStartsInAll      = 300 // starts across every address per minute
	chromeClaimsPerAccount = 10  // claims per account in chromeClaimWindow
	chromeClaimsPerAddress = 20  // claims per address in chromeClaimWindow
	chromeClaimWindow      = 10 * time.Minute
	chromeClaimsInAll      = 300 // claims across every account per minute
)

// chromeKeyBody is what the extension says of itself with its key, at a
// key post (chrome.go's step 2) or a start.
type chromeKeyBody struct {
	Key           string `json:"key"`
	Version       string `json:"version"`
	ManifestHash  string `json:"manifest_hash"`
	Browser       string `json:"browser"`
	OS            string `json:"os"`
	Proof         string `json:"proof"`
	KiffOffer     string `json:"kiff_offer"`
	ProfileID     string `json:"profile_id"`
	OneTouch      bool   `json:"one_touch"`
	OneTouchProof string `json:"one_touch_proof"`
}

// chromeKeyChecks refuses a key body that isn't a released build's, or
// whose key, proofs, profile id or offer don't have their shapes, and says
// whether it passed.
func (s *Server) chromeKeyChecks(w http.ResponseWriter, r *http.Request, req chromeKeyBody) bool {
	if _, err := spkiP256(req.Key); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	if b, ok := s.ChromeBuilds[req.ManifestHash]; !ok || b.Version != req.Version {
		// What the build said of itself, so a store release's installed hash
		// (which the store's own changes to the manifest make differ from the
		// zip's, and which may differ by system) is read from here to allowlist
		// it. It's what the extension reports, never proof of a genuine build.
		s.log().InfoContext(r.Context(), "chrome build not listed", slog.String("manifest_hash", shown(req.ManifestHash, manifestHashShape)),
			slog.String("version", shown(req.Version, chromeVersionShape)), slog.String("os", shown(req.OS, chromeOSShape)))
		writeErr(w, http.StatusForbidden, "this build of the extension isn't a released one: install it from the Chrome Web Store")
		return false
	}
	if !hmacShape(req.Proof) {
		writeErr(w, http.StatusBadRequest, "proof must be an HMAC-SHA256 in base64url")
		return false
	}
	if req.OneTouch || req.OneTouchProof != "" {
		if !req.OneTouch || !hmacShape(req.OneTouchProof) {
			writeErr(w, http.StatusBadRequest, "one_touch comes with one_touch_proof, an HMAC-SHA256 in base64url")
			return false
		}
	}
	if req.ProfileID != "" && !profileIDShape(req.ProfileID) {
		writeErr(w, http.StatusBadRequest, "profile_id is 32 lower-case hex digits")
		return false
	}
	if len(req.KiffOffer) > chromeKiffOfferMax {
		writeErr(w, http.StatusBadRequest, "kiff_offer is at most 4 KiB, as KIFF's pairing offer is")
		return false
	}
	return true
}

// hmacShape: an HMAC-SHA256 in base64url.
func hmacShape(v string) bool {
	b, err := base64.RawURLEncoding.DecodeString(v)
	return err == nil && len(b) == sha256.Size
}

// startChromePairing is step 1: Chrome starts a pairing on a lookup it drew.
func (s *Server) startChromePairing(w http.ResponseWriter, r *http.Request) {
	if s.chromeOff(w) {
		return
	}
	// Counted before anything is read, so a taken lookup (409) counts as a
	// new one does.
	if !s.chromeCounted(r, "start#"+chromeAddress(r), chromeStartWindow, chromeStartsPerAddress) ||
		!s.chromeCounted(r, "start", time.Minute, chromeStartsInAll) {
		writeErr(w, http.StatusTooManyRequests, "too many codes from this network: wait a few minutes, then show a new code")
		return
	}
	body, err := readBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var req struct {
		Lookup string `json:"lookup"`
		chromeKeyBody
	}
	if err := decodeStrict(body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if !startedLookup(req.Lookup) {
		writeErr(w, http.StatusBadRequest, "lookup is 13 characters (a QR code) or 8 (a typed code) of "+lookupAlphabet)
		return
	}
	if !s.chromeKeyChecks(w, r, req.chromeKeyBody) {
		return
	}
	p := ChromePairing{ID: "pr_" + oauth.Random(12), Lookup: req.Lookup, Expires: s.now().Add(chromeUnclaimedTTL).UTC(), Started: true,
		Key: req.Key, Version: req.Version, ManifestHash: req.ManifestHash, Proof: req.Proof, KiffOffer: req.KiffOffer,
		ProfileID: req.ProfileID, OneTouch: req.OneTouch, OneTouchProof: req.OneTouchProof,
		Browser: oneLine(req.Browser, 60), OS: oneLine(req.OS, 60)}
	// A lookup is unique among live pairings, and used once: the index is
	// written first, conditionally, and Chrome draws a new one on a 409.
	err = putDoc(r.Context(), s.KV, store.Item{PK: pkChromeLookup(p.Lookup), SK: "-", TTL: p.Expires.Unix()},
		chromeLookupRef{Pairing: p.ID}, store.Cond{NotExists: true})
	if errors.Is(err, store.ErrCondition) {
		writeErr(w, http.StatusConflict, "that code is taken: show a new one")
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := putDoc(r.Context(), s.KV, store.Item{PK: pkChromeStarted(p.ID), SK: "-", TTL: p.Expires.Unix()}, p, store.Cond{NotExists: true}); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"expires_in": int(chromeUnclaimedTTL / time.Second), "expires_at": p.Expires})
}

// claimChromePairing is step 2: the owner's phone claims the pairing whose
// code it scanned, with its key and proof, and reads Chrome's.
func (s *Server) claimChromePairing(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	if s.chromeOffFor(w, sr.tenant) {
		return
	}
	if !s.chromeCounted(r, "claim#account#"+sr.tenant, chromeClaimWindow, chromeClaimsPerAccount) ||
		!s.chromeCounted(r, "claim#"+chromeAddress(r), chromeClaimWindow, chromeClaimsPerAddress) ||
		!s.chromeCounted(r, "claim", time.Minute, chromeClaimsInAll) {
		writeErr(w, http.StatusTooManyRequests, "too many codes tried: wait a few minutes, then scan a new one")
		return
	}
	var req struct {
		PhoneKey   string `json:"phone_key"`
		PhoneProof string `json:"phone_proof"`
	}
	if err := decodeStrict(sr.body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := spkiP256(req.PhoneKey); err != nil {
		writeErr(w, http.StatusBadRequest, "phone_key: "+err.Error())
		return
	}
	if !hmacShape(req.PhoneProof) {
		writeErr(w, http.StatusBadRequest, "phone_proof must be an HMAC-SHA256 in base64url")
		return
	}
	// A code that isn't a started one, no longer live, already claimed, or
	// whatever else: one answer, so a sweep learns nothing from it.
	gone := func() {
		writeErr(w, http.StatusNotFound, "no Chrome shows that code now: show a new code in Chrome's tafs side panel, then scan it")
	}
	lookup := r.PathValue("lookup")
	if !startedLookup(lookup) {
		gone()
		return
	}
	var ref chromeLookupRef
	refIt, err := getDoc(r.Context(), s.KV, pkChromeLookup(lookup), "-", &ref)
	if errors.Is(err, errNotFound) || err == nil && ref.Tenant != "" {
		gone()
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	var p ChromePairing
	startedIt, err := getDoc(r.Context(), s.KV, pkChromeStarted(ref.Pairing), "-", &p)
	now := s.now()
	if errors.Is(err, errNotFound) || err == nil && (!now.Before(p.Expires) || p.Lookup != lookup || !p.Started || p.Key == "" || p.Contested || p.Ended) {
		gone()
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Tenant, p.PhoneKey, p.PhoneProof, p.Expires = sr.tenant, req.PhoneKey, req.PhoneProof, now.Add(chromePairingTTL).UTC()
	// The claim itself: the lookup's index moves to the account, on its
	// version, so of two claims at once one wins and the other finds it gone.
	ref.Tenant = sr.tenant
	if err := putDoc(r.Context(), s.KV, store.Item{PK: refIt.PK, SK: refIt.SK, Ver: refIt.Ver + 1, TTL: p.Expires.Unix()}, ref, store.Cond{Ver: &refIt.Ver}); errors.Is(err, store.ErrCondition) {
		gone()
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := putDoc(r.Context(), s.KV, store.Item{PK: tenantPK(p.Tenant), SK: skChromePairing(p.ID), TTL: p.Expires.Unix()}, p, store.Cond{NotExists: true}); err != nil {
		s.fail(w, r, err)
		return
	}
	_, _, _ = s.KV.Delete(r.Context(), startedIt.PK, startedIt.SK)
	writeJSON(w, http.StatusOK, chromePairingView(p))
}

// readStartedChromePairing is step 2's first half: the owner's phone reads
// the Chrome behind the code it scanned (its key, its proof, its browser and
// system, and its KIFF offer) before it makes its own proof, which binds
// Chrome's key. The phone checks Chrome's proof with the code's secret first:
// planque never has the secret, so it can't swap the key unseen. The read
// claims nothing and says nothing of the account or the pairing's state: a
// code that isn't live and unclaimed answers the same 404 whatever the
// reason, and the reads are limited as claims are.
func (s *Server) readStartedChromePairing(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	if s.chromeOffFor(w, sr.tenant) {
		return
	}
	if !s.chromeCounted(r, "read#account#"+sr.tenant, chromeClaimWindow, chromeClaimsPerAccount) ||
		!s.chromeCounted(r, "read#"+chromeAddress(r), chromeClaimWindow, chromeClaimsPerAddress) ||
		!s.chromeCounted(r, "read", time.Minute, chromeClaimsInAll) {
		writeErr(w, http.StatusTooManyRequests, "too many codes tried: wait a few minutes, then scan a new one")
		return
	}
	gone := func() {
		writeErr(w, http.StatusNotFound, "no Chrome shows that code now: show a new code in Chrome's tafs side panel, then scan it")
	}
	lookup := r.PathValue("lookup")
	if !startedLookup(lookup) {
		gone()
		return
	}
	var ref chromeLookupRef
	if _, err := getDoc(r.Context(), s.KV, pkChromeLookup(lookup), "-", &ref); errors.Is(err, errNotFound) || err == nil && ref.Tenant != "" {
		gone()
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	var p ChromePairing
	if _, err := getDoc(r.Context(), s.KV, pkChromeStarted(ref.Pairing), "-", &p); errors.Is(err, errNotFound) ||
		err == nil && (!s.now().Before(p.Expires) || p.Lookup != lookup || !p.Started || p.Key == "" || p.Contested || p.Ended) {
		gone()
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	out := map[string]any{"key": p.Key, "proof": p.Proof, "browser": p.Browser, "os": p.OS}
	if p.KiffOffer != "" {
		out["kiff_offer"] = p.KiffOffer
	}
	writeJSON(w, http.StatusOK, out)
}

// cancelChromePairing is the phone ending a pairing before its confirm: the
// owner said the match code isn't the one their Chrome shows, or stopped.
func (s *Server) cancelChromePairing(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	if s.chromeOffFor(w, sr.tenant) {
		return
	}
	var p ChromePairing
	it, err := getDoc(r.Context(), s.KV, tenantPK(sr.tenant), skChromePairing(r.PathValue("pairing")), &p)
	if errors.Is(err, errNotFound) || err == nil && (!s.now().Before(p.Expires) || p.Ended) {
		writeErr(w, http.StatusNotFound, "no such pairing, or it expired")
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	if p.Confirmed != nil {
		writeErr(w, http.StatusConflict, "this pairing is already confirmed: remove the Chrome instead")
		return
	}
	if !s.endChromePairing(w, r, p, it) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pairing": p.ID, "status": "ended"})
}

// refusedChromePairing is Chrome saying the phone's proof on its claim
// didn't hold: a phone without the code's secret claimed it. The pairing
// ends, and planque logs the lookup and the account, never a proof.
func (s *Server) refusedChromePairing(w http.ResponseWriter, r *http.Request) {
	if s.chromeOff(w) {
		return
	}
	if !s.chromeCounted(r, "read#"+chromeAddress(r), time.Minute, chromeReadsPerAddress) {
		s.chromeTooMany(w)
		return
	}
	p, it, err := s.loadChromeLookup(r, r.PathValue("lookup"))
	// Only the key that started it, on a claim not yet confirmed or ended.
	if errors.Is(err, errNotFound) || err == nil && (!p.Started || p.PhoneKey == "" || p.Confirmed != nil || p.Ended || r.URL.Query().Get("key") != p.Key) {
		writeErr(w, http.StatusNotFound, "no pairing for this Chrome")
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	s.log().WarnContext(r.Context(), "chrome pairing claim refused by the chrome", slog.String("tenant", p.Tenant),
		slog.String("pairing", p.ID), slog.String("lookup", p.Lookup))
	if !s.endChromePairing(w, r, p, it) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ended"})
}

// endChromePairing keeps an ended pairing as only its id, account, lookup,
// Chrome's key and expiry: enough to tell Chrome it ended (410), and to keep
// its lookup from being used again, and nothing a step reads. It says
// whether it did; when not, it answered.
func (s *Server) endChromePairing(w http.ResponseWriter, r *http.Request, p ChromePairing, it store.Item) bool {
	ended := ChromePairing{ID: p.ID, Tenant: p.Tenant, Lookup: p.Lookup, Key: p.Key, Expires: p.Expires, Started: p.Started, Ended: true}
	err := putDoc(r.Context(), s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: p.Expires.Unix()}, ended, store.Cond{Ver: &it.Ver})
	if errors.Is(err, store.ErrCondition) {
		writeErr(w, http.StatusConflict, "the pairing changed meanwhile: read it again")
		return false
	} else if err != nil {
		s.fail(w, r, err)
		return false
	}
	return true
}

// chromePairingView is a pairing as the phone reads it, at a claim or a
// read: Chrome's key, proof and what it said of itself, once posted.
func chromePairingView(p ChromePairing) map[string]any {
	out := map[string]any{"pairing": p.ID, "expires_at": p.Expires, "status": "waiting_for_chrome"}
	if p.Key != "" {
		sum, _ := spkiP256(p.Key)
		out["status"], out["key"], out["key_sha256"], out["proof"] = "waiting_for_phone", p.Key, sum, p.Proof
		out["version"], out["browser"], out["os"] = p.Version, p.Browser, p.OS
		if p.ProfileID != "" {
			out["profile_id"] = p.ProfileID
		}
		if p.OneTouch {
			out["one_touch"], out["one_touch_proof"] = true, p.OneTouchProof
		}
		if p.KiffOffer != "" {
			out["kiff_offer"] = p.KiffOffer
		}
	}
	if p.Confirmed != nil {
		out["status"], out["chrome_id"] = "confirmed", p.Confirmed.ChromeID
	}
	if p.Contested && p.Confirmed == nil {
		out = map[string]any{"pairing": p.ID, "expires_at": p.Expires, "status": "contested"}
	}
	if p.Ended {
		out = map[string]any{"pairing": p.ID, "expires_at": p.Expires, "status": "ended"}
	}
	return out
}
