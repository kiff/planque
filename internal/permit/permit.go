// Package permit verifies KIFF's execution permits:
// a JWT signed with Ed25519 that authorizes at most one execution of one
// exact call. planque checks one before every call it makes to a vendor.
package permit

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kiff/planque/internal/jcs"
)

// Header carries the permit on the gateway's tools/call request.
const Header = "KIFF-Permit"

const (
	typ        = "kiff-permit+jwt"
	alg        = "Ed25519"
	detailType = "https://kiff.dev/permits/tool-call"
	// Tolerance is the clock skew allowed on iat and exp.
	Tolerance = 30 * time.Second
	// MaxLifetime is the most exp-iat any verifier accepts.
	MaxLifetime = 300 * time.Second
)

// Permit is what a verified permit authorizes.
type Permit struct {
	ID       string // jti
	Subject  string // sub: on whose authority (the agent)
	Tenant   string
	Tool     string
	ArgsHash string
	Op       string
	Card     string
	Decision string
	// Approval is the held call the owner approved, when KIFF minted this
	// permit from that approval; "" when a Card's room allowed the call.
	Approval string
	// DecidedBy is DecidedByCard where KIFF signed that a purchase's own Card decided it, inside the figure and the total its
	// owner signed; "" everywhere else, a permit that names an approval too. Only a purchase KIFF built whole is paid on it.
	DecidedBy string
	// ToBuy is that KIFF signed that this call is a purchase's own step, which a Card that buys by itself let go with nobody
	// asked (claim "to_buy"). False on a call its owner approved, on any other, and from a KIFF that doesn't say.
	ToBuy bool
	// NotOrdered are the operations of earlier pays that their owner told KIFF never ordered (claim "settled_pays", each with
	// the outcome "not_ordered"): the account's, so not all of them planque's to know here, nor this purchase's. None where
	// KIFF signed no such word.
	NotOrdered []string
	// Run is the kiff/agents run the call was made in, as KIFF signed it
	// from the caller's KIFF-Run header (claim "run"); "" when it names none,
	// or names something that isn't a run's id.
	Run string
	// Does is what KIFF signed the call does (its claim "does"): "look", "change", or "hand_over", a read whose answer
	// comes with the links in it. Whether or not its person was asked; "" from a KIFF that doesn't say.
	Does string
	// Pins are the values KIFF signed for the relay to set in the vendor's body (its claim "pins": a dotted
	// path to a string, a boolean, a number as written (json.Number), or a list or object as its JSON
	// (json.RawMessage); a marker's value is the permit's op), and PinsSigned whether the claim was there
	// at all: a tenant KIFF doesn't sign pins for sends none.
	Pins       map[string]any
	PinsSigned bool
	IssuedAt   time.Time
	Expires    time.Time
}

// DecidedByCard is DecidedBy's one word.
const DecidedByCard = "card_limits"

// PaysACase says on whose word a purchase KIFF built whole is paid: its owner's approval, or its Card, as KIFF signed it. A
// permit that says neither, both, or a word this doesn't know pays nothing.
func (p Permit) PaysACase() bool {
	if p.Approval != "" {
		return p.DecidedBy == ""
	}
	return p.DecidedBy == DecidedByCard
}

// Looks says the call only looked, so what it answers is somebody else's to have written: whatever KIFF doesn't sign as
// a change, a permit that doesn't say included.
func (p Permit) Looks() bool { return p.Does != "change" }

// HandsOver says KIFF signed this one call to hand its links over: its person said yes to it, or their Card opens it.
// That word alone, exactly: any other is a look or a change, and its answer is cut.
func (p Permit) HandsOver() bool { return p.Does == "hand_over" }

// Live reports whether the permit may start a new execution at now:
// unexpired, with the clock tolerance (D5 step 6).
func (p Permit) Live(now time.Time) bool { return now.Before(p.Expires.Add(Tolerance)) }

// Want is the call a permit must name exactly.
type Want struct {
	Audience string
	Tenant   string
	Tool     string
	Args     json.RawMessage // the arguments as received, before any change
}

// Keys returns a trusted public key by kid.
type Keys interface {
	Key(ctx context.Context, kid string) (ed25519.PublicKey, error)
}

// Verifier checks a permit's authenticity (signature, key, type and time).
type Verifier struct {
	Issuer string
	Keys   Keys
	// Lifetime is the longest exp-iat accepted: 60 seconds by default,
	// never above MaxLifetime.
	Lifetime time.Duration
	Now      func() time.Time
}

// Refusals. None is a reason to send anything.
var (
	ErrMissing   = errors.New("no execution permit: planque calls the vendor only with KIFF's permit for that exact call")
	ErrMalformed = errors.New("the permit is not a well-formed KIFF permit")
	ErrSignature = errors.New("the permit's signature does not verify with a key KIFF publishes")
	ErrIssuer    = errors.New("the permit is not from the configured KIFF issuer")
	ErrAudience  = errors.New("the permit is for another audience")
	ErrTenant    = errors.New("the permit is for another KIFF account")
	ErrTool      = errors.New("the permit is for another tool")
	ErrArgs      = errors.New("the permit is for other arguments")
	ErrLifetime  = errors.New("the permit's lifetime is longer than this relay accepts, or it was issued in the future")
)

type header struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid"`
}

type claims struct {
	Iss     string          `json:"iss"`
	Aud     json.RawMessage `json:"aud"`
	Sub     string          `json:"sub"`
	Iat     *int64          `json:"iat"`
	Exp     *int64          `json:"exp"`
	Jti     string          `json:"jti"`
	Details []struct {
		Type       string `json:"type"`
		Tenant     string `json:"tenant"`
		Tool       string `json:"tool"`
		ArgsSHA256 string `json:"args_sha256"`
		Op         string `json:"op"`
		Card       string `json:"card"`
		Decision   string `json:"decision"`
		Approval   string `json:"approval"`
		DecidedBy  string `json:"decided_by"`
		ToBuy      bool   `json:"to_buy"`
		// SettledPays is read entry by entry (notOrdered).
		SettledPays json.RawMessage `json:"settled_pays"`
		Run         string          `json:"run"`
		Does        string          `json:"does"`
		// Pins KIFF signed (kiff/cloud step 3): read as pinsOf has them.
		Pins map[string]json.RawMessage `json:"pins"`
	} `json:"authorization_details"`
}

// Verify checks that token is a permit KIFF issued for exactly want. It
// does not check expiry: an expired authentic permit may still learn how
// its operation ended (D5 step 5). Use Permit.Live before sending.
func (v *Verifier) Verify(ctx context.Context, token string, want Want) (Permit, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Permit{}, ErrMissing
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Permit{}, ErrMalformed
	}
	var h header
	if !decodePart(parts[0], &h) || h.Typ != typ || h.Alg != alg || h.Kid == "" {
		return Permit{}, ErrMalformed
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Permit{}, ErrMalformed
	}
	key, err := v.Keys.Key(ctx, h.Kid)
	if err != nil {
		return Permit{}, fmt.Errorf("%w: %v", ErrSignature, err)
	}
	if !ed25519.Verify(key, []byte(parts[0]+"."+parts[1]), sig) {
		return Permit{}, ErrSignature
	}
	var c claims
	if !decodePart(parts[1], &c) || c.Iat == nil || c.Exp == nil || len(c.Details) != 1 {
		return Permit{}, ErrMalformed
	}
	d := c.Details[0]
	if d.Type != detailType || d.Op == "" || d.ArgsSHA256 == "" {
		return Permit{}, ErrMalformed
	}
	if c.Iss != v.Issuer {
		return Permit{}, ErrIssuer
	}
	if !audienceIs(c.Aud, want.Audience) {
		return Permit{}, ErrAudience
	}
	if d.Tenant != want.Tenant {
		return Permit{}, ErrTenant
	}
	if d.Tool != want.Tool {
		return Permit{}, ErrTool
	}
	sum, err := jcs.SHA256(want.Args)
	if err != nil || sum != d.ArgsSHA256 {
		return Permit{}, ErrArgs
	}
	iat, exp := time.Unix(*c.Iat, 0), time.Unix(*c.Exp, 0)
	life := v.Lifetime
	if life <= 0 {
		life = 60 * time.Second
	}
	life = min(life, MaxLifetime)
	if exp.Sub(iat) > life || exp.Before(iat) || iat.After(v.now().Add(Tolerance)) {
		return Permit{}, ErrLifetime
	}
	return Permit{ID: c.Jti, Subject: c.Sub, Tenant: d.Tenant, Tool: d.Tool, ArgsHash: d.ArgsSHA256,
		Op: d.Op, Card: d.Card, Decision: d.Decision, Approval: d.Approval, DecidedBy: d.DecidedBy, ToBuy: d.ToBuy, NotOrdered: notOrdered(d.SettledPays), Run: runOf(d.Run), Does: d.Does,
		Pins: pinsOf(d.Pins), PinsSigned: d.Pins != nil, IssuedAt: iat, Expires: exp}, nil
}

// notOrdered are the operations a permit's settled pays say weren't ordered. An entry that can't be read, or says anything
// else, names none and leaves the others as they are.
func notOrdered(raw json.RawMessage) []string {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var ops []string
	for _, one := range list {
		var p struct {
			Op      string `json:"op"`
			Outcome string `json:"outcome"`
		}
		if json.Unmarshal(one, &p) == nil && p.Outcome == "not_ordered" && p.Op != "" {
			ops = append(ops, p.Op)
		}
	}
	return ops
}

// pinsOf is a permit's pins as the relay compares them: each a string or a boolean, as KIFF signs them; a
// value of any other kind is left out, so it reads as not signed.
func pinsOf(raw map[string]json.RawMessage) map[string]any {
	if raw == nil {
		return nil
	}
	out := make(map[string]any, len(raw))
	for path, v := range raw {
		var s string
		var b bool
		var n json.Number
		switch {
		case !json.Valid(v) || bytes.Equal(bytes.TrimSpace(v), []byte("null")):
			// Not signed: a null would read as an empty text below, since it unmarshals into anything.
		case json.Unmarshal(v, &s) == nil:
			out[path] = s
		case json.Unmarshal(v, &b) == nil:
			out[path] = b
		case json.Unmarshal(v, &n) == nil:
			// A number as KIFF wrote it, never through a float: 0.1 stays 0.1.
			out[path] = n
		default:
			out[path] = json.RawMessage(v)
		}
	}
	return out
}

// runID is what a run's id may be: kiff/agents' ids are short and plain.
var runID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// runOf is a permit's run claim, or "" for one that isn't a run's id: the
// claim is KIFF's, signed, but only an id goes any further.
func runOf(r string) string {
	if !runID.MatchString(r) {
		return ""
	}
	return r
}

func (v *Verifier) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

func decodePart(s string, v any) bool {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	return dec.Decode(v) == nil
}

// audienceIs accepts aud as one string or an array holding exactly want.
func audienceIs(raw json.RawMessage, want string) bool {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one == want && want != ""
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return len(many) == 1 && many[0] == want && want != ""
	}
	return false
}

// JWKS trusts the keys KIFF publishes: refetched at least
// every 5 minutes, and on an unknown kid at most once a minute. A kid
// missing from the latest fetch is not trusted. If refetching fails, the
// last good set is trusted for at most an hour from its fetch.
type JWKS struct {
	URL  string
	HTTP *http.Client
	Now  func() time.Time

	mu          sync.Mutex
	keys        map[string]ed25519.PublicKey
	fetchedAt   time.Time // last successful fetch
	lastUnknown time.Time // last refetch for an unknown kid
}

const (
	jwksRefresh  = 5 * time.Minute
	jwksUnknown  = time.Minute
	jwksStaleMax = time.Hour
)

// Key returns the trusted key named kid.
func (j *JWKS) Key(ctx context.Context, kid string) (ed25519.PublicKey, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now()
	if j.keys == nil || now.Sub(j.fetchedAt) >= jwksRefresh {
		j.refetch(ctx, now)
	}
	if _, ok := j.keys[kid]; !ok && now.Sub(j.lastUnknown) >= jwksUnknown {
		j.lastUnknown = now
		j.refetch(ctx, now)
	}
	if j.keys == nil || now.Sub(j.fetchedAt) >= jwksStaleMax {
		return nil, errors.New("KIFF's permit keys could not be fetched recently")
	}
	k, ok := j.keys[kid]
	if !ok {
		return nil, errors.New("unknown key " + kid)
	}
	return k, nil
}

func (j *JWKS) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

// refetch replaces the key set on success and keeps it on failure.
func (j *JWKS) refetch(ctx context.Context, now time.Time) {
	keys, err := j.fetch(ctx)
	if err != nil {
		return
	}
	j.keys, j.fetchedAt = keys, now
}

func (j *JWKS) fetch(ctx context.Context) (map[string]ed25519.PublicKey, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.URL, nil)
	if err != nil {
		return nil, err
	}
	hc := j.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks: status %d", resp.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kty, Crv, X, Kid, Alg string
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&set); err != nil {
		return nil, err
	}
	keys := map[string]ed25519.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "OKP" || k.Crv != "Ed25519" || k.Kid == "" || (k.Alg != "" && k.Alg != alg) {
			continue
		}
		x, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(x) != ed25519.PublicKeySize {
			continue
		}
		keys[k.Kid] = ed25519.PublicKey(x)
	}
	return keys, nil
}
