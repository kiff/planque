package fakes

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/jcs"
	"github.com/kiff/planque/internal/kiff"
)

// KIFF stands in for KIFF's API and the gateway, following their contracts:
// /v1/me, /v1/connections (the gateway's connections),
// and execution permits, minted only for a call the agent's
// Card allows.
type KIFF struct {
	// JobYeses are the confirmed drafts' approvals, by "tenant draft".
	JobYeses map[string]kiff.JobYes
	Issuer   string // the base URL, also the permit issuer
	Key      ed25519.PrivateKey
	KID      string
	Keys     map[string]kiff.Me // KIFF key → who it speaks for
	// Cards: agent key → action → the most one call may move. An action
	// missing from a Card is refused.
	Cards map[string]map[string]int64
	// KeepOnRemove names the tools a DELETE /v1/connections/{name} refuses
	// (502), as a KIFF that couldn't remove them answers; KIFF still lists them.
	KeepOnRemove map[string]bool
	// Devices: the devices people approve with, by KIFF's id,
	// checked at /v1/devices/verify.
	Devices map[string]Device
	// ChromeDevices: the tafs extension's view-only devices, by account
	// and the key it offered ("<tenant> <pub>"), found at /v1/devices/by-key.
	// ChromeDevicesAsked counts those asks.
	ChromeDevices      map[string]string
	ChromeDevicesAsked int
	// Windows: the approval windows open at KIFF, by id, with the device
	// each is open for (kiff/tafs#494); one not here, or of another
	// device, answers open false. WindowsAsked is the window each verify
	// named, in order ("" for none), so a test sees a safe route send none.
	Windows      map[string]string
	WindowsAsked []string
	// PlanqueBase is planque's base as KIFF's configuration holds it: a
	// verify that answers an ask sends the request's fields, never the
	// message, and KIFF rebuilds the message with this base. AsksAnswered
	// are the asks such verifies named, in order.
	PlanqueBase  string
	AsksAnswered []string
	// AskAnswer is what a verify that answers an ask says of it ("done" when
	// unset); a test sets another to see planque act on none.
	AskAnswer string
	// AskBodies are the bodies planque sent with each ask's answer, as sent.
	AskBodies []string

	// Deletions are the account deletions KIFF accepted, intent → signature,
	// as POST /v1/account-deletions/status answers for them.
	Deletions map[string]string

	// DeletionStates are the accounts' deletion states, by tenant, as
	// GET /v1/deletion-steps/{tenant} answers them to KIFF's own step for
	// that account; DeletionStatesDown makes it answer 503. AfterDeletionRead,
	// when set, is called once each answer is written, so a test changes the
	// state between two reads.
	DeletionStates     map[string]kiff.DeletionState
	DeletionStatesDown bool
	AfterDeletionRead  func(tenant string)

	// Classes are the classes POST /v1/classify answers, by the tool's name;
	// a tool not here is classed by classOf, KIFF's rule as it stands, which
	// KIFF's own tests hold. ClassesVersion is the tables' digest it answers
	// ("v1" when unset); ClassifyDown makes it answer 503; Classified counts
	// the tools asked, so a test sees the cache spare a call.
	Classes        map[string]kiff.ToolClass
	ClassesVersion string
	// FirstKeyAsked counts the askings for an account's first connector key (POST /v1/planque/connector-key), and each gives
	// a new one that works; NoFirstKey is the reason it's refused with instead, and FirstKey what the key given may do, a
	// connector when unset. BeforeFirstKey, when set, runs before each answer.
	FirstKeyAsked  int
	NoFirstKey     string
	FirstKey       *kiff.Me
	BeforeFirstKey func()
	// EventSecret signs a classing, as planque's KIFF events are signed: a
	// request it doesn't sign gets 401.
	EventSecret  string
	ClassifyDown bool
	Classified   int
	// Asked are the tools classed, in order.
	Asked []kiff.ClassifyTool
	// ClassesSwapped answers the first two tools in each other's place;
	// ClassesVersionLater answers ClassesVersion+"-later" from the second
	// request on, as KIFF's tables changing between two parts of a listing.
	ClassesSwapped      bool
	ClassesVersionLater bool
	classifyCalls       int

	// SetupReads are the read Cards asked for (kiff/tafs#138), in order;
	// SetupReadsRefused makes KIFF refuse them.
	SetupReads        []kiff.SetupReads
	SetupReadsRefused bool

	// SignedOut are the connections planque said a vendor signed out, in
	// order; SignedOutDown makes KIFF fail them, as KIFF unreachable.
	SignedOut     []kiff.SignedOut
	SignedOutDown bool

	// BrowserCredits are the credits each account has for its hosted
	// browser, by tenant, as KIFF's balance answers them; an account
	// missing here has no plan. BrowserHolds are the holds KIFF made, in
	// order; BrowserHoldsDown makes the hold answer 503, as a KIFF that
	// can't read the credits does.
	BrowserCredits   map[string]int64
	BrowserHolds     []*BrowserHold
	BrowserHoldsDown bool
	// BrowserChecks are the bounds each check asked for, in order.
	BrowserChecks [][]int64

	// RefuseConnect: tool name → the words KIFF refuses its connection with
	// (a 400), for a refusal planque's own checks don't foresee.
	RefuseConnect map[string]string
	// RefuseConnectAfter, when above 0, makes KIFF refuse (a 400) every connect
	// once it holds that many connections: a refusal for a request whose tool
	// names aren't known beforehand.
	RefuseConnectAfter int
	// OnConnect, when set, is called with each connection's name as it's
	// registered, before KIFF answers: a test reads planque meanwhile.
	OnConnect func(name string)
	// ConnectDown makes KIFF answer each connect 503, as KIFF in trouble.
	ConnectDown bool
	// MeDown makes GET /v1/me answer 503 whatever the key, as KIFF in trouble.
	MeDown bool
	// SwitchesOff names KIFF's operator switches read as off (the rest are
	// on), SwitchesDown makes GET /v1/switches answer 503, and SwitchReads
	// counts its reads.
	SwitchesOff  map[string]bool
	SwitchesDown bool
	SwitchReads  int
	// SwitchesSlow holds each switches answer this long.
	SwitchesSlow time.Duration
	// PatchSlow holds each PATCH of a tool this long before it's taken,
	// outside the lock, so PATCHes sent together overlap as at KIFF.
	PatchSlow time.Duration

	// PictureHostsTold are the picture-host registrations taken;
	// PictureHostsDown makes the route answer 503.
	PictureHostsTold []PictureHostsTold
	PictureHostsDown bool

	mu      sync.Mutex
	halts   map[string]halt       // tenant/agent ("" the account) → its halt
	down    bool                  // the halt routes don't answer
	conns   map[string]Connection // tenant/name → connection
	appLast map[string]string
	// Patched counts the relay-owned updates taken (PATCH /v1/connections/{name});
	// RefusePatch, when set, is the status every one is answered with instead.
	Patched     int
	RefusePatch int
	// RefuseTool, by a tool's name, is the status that tool's PATCH is answered with instead, so a test can have some
	// writes fail and others taken.
	RefuseTool map[string]int
	// PatchTries counts every PATCH asked, taken or refused; PatchOrder names each one's tool, in the order asked.
	PatchTries int
	PatchOrder []string
	HTTP       *http.Client
}

// Device is a person's device, as KIFF keeps it.
type Device struct {
	Tenant, Subject, Platform, Name string
	Phone                           *Phone
	// Approval is the phone's approval key, behind its fingerprint
	// (kiff/tafs#494): a signature by it answers key "critical".
	Approval *Phone
	// What the person's role allows: "tools.connect" to connect tools;
	// "account.export" and "account.delete", an admin's, to export or
	// delete the account; "account.settings", an admin's, to change an
	// account-wide setting planque keeps (kept Chrome pictures' off).
	Capabilities []string
	Member       bool // an active member of the account
	Revoked      bool
}

// Connection is a tool registered in the fake gateway.
type Connection struct {
	kiff.Connection
	Tenant string
}

// NewKIFF makes a fake KIFF with a fresh signing key.
func NewKIFF() *KIFF {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	return &KIFF{Key: priv, KID: "test-1", Keys: map[string]kiff.Me{}, Cards: map[string]map[string]int64{}, Devices: map[string]Device{}, ChromeDevices: map[string]string{}, Windows: map[string]string{}}
}

// halt is an agent's halt, or its account's.
type halt struct {
	on bool
	at time.Time
}

// Halt halts agent of tenant ("" the account) at at, as the owner does.
func (k *KIFF) Halt(tenant, agent string, at time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.halts == nil {
		k.halts = map[string]halt{}
	}
	k.halts[tenant+"/"+agent] = halt{on: true, at: at}
}

// Resume resumes it, keeping the halt's time.
func (k *KIFF) Resume(tenant, agent string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	h := k.halts[tenant+"/"+agent]
	h.on = false
	k.halts[tenant+"/"+agent] = h
}

// HaltsDown makes the halt routes fail, as KIFF unreachable.
func (k *KIFF) HaltsDown(down bool) {
	k.mu.Lock()
	k.down = down
	k.mu.Unlock()
}

// signedOut answers as KIFF's API's POST /v1/me/connections/signed-out: only a
// connector key, kept here as said.
func (k *KIFF) signedOut(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok || !slices.Contains(me.Roles, "connector") {
		writeJSON(w, 403, map[string]string{"error": "connector_key_required"})
		return
	}
	var req kiff.SignedOut
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil {
		writeJSON(w, 400, map[string]string{"error": "bad body"})
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.SignedOutDown {
		writeJSON(w, 503, map[string]string{"error": "down"})
		return
	}
	if !slices.Contains([]string{"refresh_refused", "no_refresh_token", "site_signed_out"}, req.Reason) {
		writeJSON(w, 400, map[string]string{"error": "reason"})
		return
	}
	k.SignedOut = append(k.SignedOut, req)
	w.WriteHeader(http.StatusAccepted)
}

// SignedOutSeen is what planque said so far.
func (k *KIFF) SignedOutSeen() []kiff.SignedOut {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.SignedOut)
}

// SetSignedOutDown makes the route fail, or answer again.
func (k *KIFF) SetSignedOutDown(down bool) {
	k.mu.Lock()
	k.SignedOutDown = down
	k.mu.Unlock()
}

// pictureHosts answers as KIFF's API's POST /v1/commerce/picture-hosts:
// only a connector key, the account the key's, exactly the two fields, 1
// to 10 plain lower-case DNS names (no address, port, wildcard or upper
// case). 204, 400 bad_hosts, 403 connector_only, 503 when down.
func (k *KIFF) pictureHosts(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok || !slices.Contains(me.Roles, "connector") {
		writeJSON(w, 403, map[string]string{"error": "connector_only"})
		return
	}
	var req kiff.PictureHosts
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || !plainHost(req.PageHost) || len(req.ImageHosts) < 1 || len(req.ImageHosts) > 10 ||
		slices.ContainsFunc(req.ImageHosts, func(h string) bool { return !plainHost(h) }) {
		writeJSON(w, 400, map[string]string{"error": "bad_hosts"})
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.PictureHostsDown {
		writeJSON(w, 503, map[string]string{"error": "unavailable"})
		return
	}
	k.PictureHostsTold = append(k.PictureHostsTold, PictureHostsTold{Tenant: me.TenantID, PictureHosts: req})
	w.WriteHeader(http.StatusNoContent)
}

// plainHost is a plain lower-case DNS name, as KIFF takes a picture host.
func plainHost(h string) bool {
	if h == "" || len(h) > 253 || !strings.Contains(h, ".") || strings.HasSuffix(h, ".") || net.ParseIP(h) != nil {
		return false
	}
	for _, r := range h {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

// PictureHostsTold is a registration KIFF took, with the account its key
// named.
type PictureHostsTold struct {
	Tenant string
	kiff.PictureHosts
}

// PictureHostsSeen is what planque registered so far.
func (k *KIFF) PictureHostsSeen() []PictureHostsTold {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.PictureHostsTold)
}

// SetPictureHostsDown makes the route answer 503, or answer again.
func (k *KIFF) SetPictureHostsDown(down bool) {
	k.mu.Lock()
	k.PictureHostsDown = down
	k.mu.Unlock()
}

// setupReads answers as KIFF's API's POST /v1/me/setup-reads: a connector key
// asks for Setup's read Card with the owner's approval, kept here as asked.
func (k *KIFF) setupReads(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok || !slices.Contains(me.Roles, "connector") {
		writeJSON(w, 403, map[string]string{"error": "connector_key_required"})
		return
	}
	var req kiff.SetupReads
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil {
		writeJSON(w, 400, map[string]string{"error": "bad body"})
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.SetupReadsRefused {
		writeJSON(w, 403, map[string]string{"error": "the owner's approval doesn't check"})
		return
	}
	// As KIFF reads the approval: planque's own request message, or a
	// kiff.requests.v1 one whose two hashes name the request given beside it.
	if why := setupReadsApproval(req); why != "" {
		writeJSON(w, 403, map[string]string{"error": why})
		return
	}
	k.SetupReads = append(k.SetupReads, req)
	writeJSON(w, 201, map[string]string{"id": "setup-reads-" + req.Grant})
}

// haltHTTP answers as KIFF's API's GET /v1/agents/{id}/halt and GET /v1/halt,
// to a key of the account that isn't an agent's: the agent's halt over its
// account's.
func (k *KIFF) haltHTTP(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok || me.AgentID != "" {
		writeJSON(w, 403, map[string]string{"error": "forbidden"})
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.down {
		writeJSON(w, 503, map[string]string{"error": "the halt could not be read"})
		return
	}
	// A trial (agent~trial) is its agent, as in KIFF's API.
	agent, _ := strings.CutSuffix(r.PathValue("id"), "~trial")
	own, all := k.halts[me.TenantID+"/"+agent], k.halts[me.TenantID+"/"]
	if r.PathValue("id") == "" {
		own = halt{}
	}
	at := own.at
	if all.at.After(at) {
		at = all.at
	}
	out := map[string]any{"state": "running", "halted": false}
	if own.on || all.on {
		out["state"], out["halted"] = "halted", true
	}
	if !at.IsZero() {
		out["halted_at"] = at
	}
	writeJSON(w, 200, out)
}

// connectorRoutes are the routes of KIFF's API a connector key reaches, as
// KIFF's auth middleware lists them (its connectorRoutes, plus PUT
// /v1/me/domains/{name}, GET /v1/agents/{id}/halt and GET
// /v1/me/agent-drafts/{id}/approval): KIFF refuses a
// connector key anywhere else with 403 connector_key_forbidden, before the
// route's own handler runs. A KIFF route planque starts calling with a
// connector key goes here only once KIFF's list has it, or planque's call is
// refused in production while every test here passes.
var connectorRoutes = []string{
	"GET /v1/me",
	"POST /v1/me/domains",
	"PUT /v1/me/permit-targets",
	"POST /v1/devices/verify",
	"POST /v1/devices/by-key",
	"GET /v1/halt",
	"GET /v1/switches",
	"POST /v1/me/setup-reads",
	"POST /v1/me/connections/signed-out",
	"POST /v1/profiles/words",
	"POST /v1/me/profile-approvals",
	"POST /v1/commerce/picture-hosts",
	"POST /v1/browser/holds/check",
	"POST /v1/browser/holds",
}

// connectorAllowed says whether KIFF serves r to a connector key, as KIFF's
// ConnectorRouteAllowed does.
func connectorAllowed(r *http.Request) bool {
	path := strings.TrimRight(r.URL.Path, "/")
	if r.Method == http.MethodPut {
		if name, ok := strings.CutPrefix(path, "/v1/me/domains/"); ok && name != "" && !strings.Contains(name, "/") {
			return true
		}
	}
	if r.Method == http.MethodGet {
		if rest, ok := strings.CutPrefix(path, "/v1/agents/"); ok {
			if agent, ok := strings.CutSuffix(rest, "/halt"); ok && agent != "" && !strings.Contains(agent, "/") {
				return true
			}
		}
		if rest, ok := strings.CutPrefix(path, "/v1/me/agent-drafts/"); ok {
			if draft, ok := strings.CutSuffix(rest, "/approval"); ok && draft != "" && !strings.Contains(draft, "/") {
				return true
			}
		}
	}
	return slices.Contains(connectorRoutes, r.Method+" "+path)
}

// kiffAPI says whether r is for KIFF's API, whose middleware checks a
// connector key's route, and not for the gateway (/v1/connections and
// /v1/classify, which check their caller themselves), the permit keys, or the
// fake's test-only routes.
func kiffAPI(r *http.Request) bool {
	p := r.URL.Path
	return !(p == "/v1/connections" || strings.HasPrefix(p, "/v1/connections/") || p == "/v1/classify" ||
		strings.HasPrefix(p, "/.well-known/") || strings.HasPrefix(p, "/fake/"))
}

// connectorGate refuses a connector key on any route of KIFF's API outside
// connectorRoutes, as KIFF does: 403 connector_key_forbidden.
func (k *KIFF) connectorGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if me, ok := k.who(r); ok && me.APIKey && slices.Contains(me.Roles, "connector") && kiffAPI(r) && !connectorAllowed(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "connector_key_forbidden",
				"message": "a connector key connects tools to the gateway and does nothing else"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Handler serves the fake's routes. A connector key is refused on KIFF's
// API routes outside connectorRoutes, as at KIFF.
func (k *KIFF) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/me", k.me)
	mux.HandleFunc("POST /v1/devices/verify", k.verifyDevice)
	mux.HandleFunc("GET /v1/me/agent-drafts/{id}/approval", k.jobYes)
	mux.HandleFunc("POST /v1/devices/by-key", k.chromeDevice)
	mux.HandleFunc("POST /v1/account-deletions/status", k.deletionStatus)
	mux.HandleFunc("GET /v1/deletion-steps/{tenant}", k.deletionState)
	mux.HandleFunc("GET /.well-known/kiff-permit-keys.json", k.jwks)
	mux.HandleFunc("POST /v1/me/setup-reads", k.setupReads)
	mux.HandleFunc("POST /v1/me/connections/signed-out", k.signedOut)
	mux.HandleFunc("POST /v1/commerce/picture-hosts", k.pictureHosts)
	mux.HandleFunc("POST /v1/browser/holds/check", k.checkBrowserHolds)
	mux.HandleFunc("POST /v1/browser/holds", k.holdBrowser)
	mux.HandleFunc("POST /v1/browser/holds/{id}/settle", k.settleBrowserHold)
	mux.HandleFunc("GET /v1/agents/{id}/halt", k.haltHTTP)
	mux.HandleFunc("GET /v1/halt", k.haltHTTP)
	mux.HandleFunc("GET /v1/switches", k.switches)
	mux.HandleFunc("POST /v1/classify", k.classify)
	mux.HandleFunc("POST /v1/planque/connector-key", k.firstConnector)
	mux.HandleFunc("POST /v1/connections", k.connect)
	mux.HandleFunc("GET /v1/connections", k.list)
	mux.HandleFunc("DELETE /v1/connections/{name}", k.remove)
	mux.HandleFunc("PATCH /v1/connections/{name}", k.patch)
	// Test-only: an agent's tools/call through the gateway.
	mux.HandleFunc("POST /fake/call", k.callHTTP)
	mux.HandleFunc("POST /fake/forward", k.forwardHTTP)
	// Test-only: the owner's app, where a finished sign-in sends the
	// browser with its confirmation code.
	mux.HandleFunc("GET /fake/app", k.appOpened)
	mux.HandleFunc("GET /fake/app/last", k.appLastHTTP)
	return k.connectorGate(mux)
}

func (k *KIFF) who(r *http.Request) (kiff.Me, bool) {
	key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	k.mu.Lock()
	defer k.mu.Unlock()
	me, ok := k.Keys[key]
	return me, ok
}

func (k *KIFF) me(w http.ResponseWriter, r *http.Request) {
	if k.MeDown {
		writeJSON(w, 503, map[string]string{"error": "unavailable"})
		return
	}
	me, ok := k.who(r)
	if !ok {
		writeJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	writeJSON(w, 200, me)
}

// chromeDevice answers as KIFF's /v1/devices/by-key: a connector key finds
// its own account's Chrome device by its key; anything else is one 404.
func (k *KIFF) chromeDevice(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok {
		writeJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	if !me.APIKey || me.AgentID != "" || !slices.Contains(me.Roles, "connector") {
		writeJSON(w, 403, map[string]string{"error": "connector_key_required"})
		return
	}
	var req struct {
		Pub string `json:"pub"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.Pub == "" {
		writeJSON(w, 400, map[string]string{"error": "invalid_request"})
		return
	}
	k.mu.Lock()
	k.ChromeDevicesAsked++
	id, found := k.ChromeDevices[me.TenantID+" "+req.Pub]
	k.mu.Unlock()
	if !found {
		writeJSON(w, 404, map[string]string{"error": "not_found"})
		return
	}
	writeJSON(w, 200, map[string]string{"device_id": id})
}

// verifyDevice answers as KIFF's /v1/devices/verify: a connector key asks about a device of its own account.
// deletionStatus answers whether KIFF accepted a deletion by exactly this
// intent and signature: sessionless, as KIFF's.
func (k *KIFF) deletionStatus(w http.ResponseWriter, r *http.Request) {
	var req struct{ Intent, Signature string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Intent == "" {
		writeJSON(w, 401, map[string]string{"error": "intent_required"})
		return
	}
	k.mu.Lock()
	sig, ok := k.Deletions[req.Intent]
	k.mu.Unlock()
	if !ok || sig != req.Signature {
		writeJSON(w, 403, map[string]string{"error": "not_accepted"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "deleted_pending"})
}

// deletionState answers an account's deletion state to KIFF's own step for
// it (its signature and tenant; the rest is planque's to check).
func (k *KIFF) deletionState(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		writeJSON(w, 401, map[string]string{"error": "step_required"})
		return
	}
	sig, err1 := base64.RawURLEncoding.DecodeString(parts[2])
	body, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct{ Tenant string }
	if err1 != nil || err2 != nil || !ed25519.Verify(k.Key.Public().(ed25519.PublicKey), []byte(parts[0]+"."+parts[1]), sig) || json.Unmarshal(body, &c) != nil || c.Tenant != tenant {
		writeJSON(w, 401, map[string]string{"error": "step_required"})
		return
	}
	k.mu.Lock()
	down, st, ok, after := k.DeletionStatesDown, k.DeletionStates[tenant], false, k.AfterDeletionRead
	_, ok = k.DeletionStates[tenant]
	k.mu.Unlock()
	switch {
	case down:
		writeJSON(w, 503, map[string]string{"error": "unavailable"})
	case !ok:
		writeJSON(w, 200, kiff.DeletionState{State: "active"})
	default:
		writeJSON(w, 200, st)
	}
	if after != nil {
		after(tenant)
	}
}

// SetDeletionState sets tenant's deletion state, as KIFF's dashboard and
// sweep move it.
func (k *KIFF) SetDeletionState(tenant string, st kiff.DeletionState) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.DeletionStates == nil {
		k.DeletionStates = map[string]kiff.DeletionState{}
	}
	k.DeletionStates[tenant] = st
}

// DeletionStep signs KIFF's step for tenant to aud, as KIFF's deletion
// reconcile and sweep do; life 0 is 60 seconds.
func (k *KIFF) DeletionStep(tenant, step, aud string, life time.Duration) string {
	if life == 0 {
		life = 60 * time.Second
	}
	now := time.Now()
	claims := map[string]any{"iss": k.Issuer, "aud": aud, "iat": now.Unix(), "exp": now.Add(life).Unix(), "jti": "dst_" + randHex(8),
		"tenant": tenant, "step": step}
	h, _ := json.Marshal(map[string]string{"alg": "Ed25519", "typ": "kiff-deletion-step+jwt", "kid": k.KID})
	c, _ := json.Marshal(claims)
	in := b64(h) + "." + b64(c)
	return in + "." + b64(ed25519.Sign(k.Key, []byte(in)))
}

func (k *KIFF) verifyDevice(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok {
		writeJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	if !me.APIKey || me.AgentID != "" || !slices.Contains(me.Roles, "connector") {
		writeJSON(w, 403, map[string]string{"error": "connector_key_required"})
		return
	}
	var req struct {
		Device     string `json:"device_id"`
		Message    string `json:"message"`
		Signature  string `json:"signature"`
		Capability string `json:"capability"`
		Window     string `json:"window"`
		// An ask's answer: planque's message as fields (device.Message).
		Method   string  `json:"method"`
		URI      string  `json:"uri"`
		Body     *string `json:"body"`
		SignedAt string  `json:"signed_at"`
		Ask      string  `json:"ask"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_request"})
		return
	}
	if req.Ask != "" {
		// KIFF rebuilds planque's message from the fields, with its own
		// planque base and the key's tenant, never a message sent.
		body, berr := []byte(nil), error(nil)
		if req.Body != nil {
			body, berr = base64.StdEncoding.DecodeString(*req.Body)
		}
		if req.Message != "" || req.Window != "" || req.Method == "" || req.URI == "" || req.Body == nil || berr != nil || req.SignedAt == "" {
			writeJSON(w, 400, map[string]string{"error": "invalid_request"})
			return
		}
		sum := sha256.Sum256(body)
		k.mu.Lock()
		k.AskBodies = append(k.AskBodies, string(body))
		k.mu.Unlock()
		req.Message = base64.StdEncoding.EncodeToString([]byte(strings.Join([]string{"planque.request.v1", strings.TrimRight(k.PlanqueBase, "/"),
			me.TenantID, req.Method, req.URI, hex.EncodeToString(sum[:]), req.SignedAt}, "\n")))
		k.mu.Lock()
		k.AsksAnswered = append(k.AsksAnswered, req.Ask)
		k.mu.Unlock()
	}
	msg, err := base64.StdEncoding.DecodeString(req.Message)
	if err != nil || len(msg) == 0 || (strings.HasPrefix(string(msg), "kiff.") && !strings.HasPrefix(string(msg), "kiff.requests.v1\n") && !draftsConfirm(string(msg), me.TenantID)) || !slices.Contains([]string{"tools.connect", "holds.answer", "account.export", "account.delete", "account.settings"}, req.Capability) {
		writeJSON(w, 400, map[string]string{"error": "invalid_request"})
		return
	}
	no := func(why string) { writeJSON(w, 200, map[string]any{"valid": false, "reason": why}) }
	k.mu.Lock()
	k.WindowsAsked = append(k.WindowsAsked, req.Window)
	k.mu.Unlock()
	d, ok := k.Devices[req.Device]
	key := "device"
	if ok && !d.Phone.Verifies(msg, req.Signature) && d.Approval != nil && d.Approval.Verifies(msg, req.Signature) {
		key = "critical"
	}
	switch {
	case !ok || d.Tenant != me.TenantID || d.Revoked:
		no("unknown_device")
	case key == "device" && !d.Phone.Verifies(msg, req.Signature):
		no("signature_invalid")
	case !d.Member:
		no("not_a_member")
	case !slices.Contains(d.Capabilities, req.Capability):
		no("not_allowed")
	case req.Window != "" && !strings.Contains("\n"+string(msg)+"\n", "\n"+req.Window+"\n"):
		// The window counts only as the signed bytes name it (kiff/tafs#494).
		no("window_not_signed")
	default:
		out := map[string]any{"valid": true, "key": key, "device_id": req.Device, "subject": d.Subject, "platform": d.Platform, "name": d.Name, "attested": false}
		if req.Ask != "" {
			out["ask"] = k.AskAnswer
			if k.AskAnswer == "" {
				out["ask"] = "done"
			}
		}
		if req.Window != "" {
			k.mu.Lock()
			open := key == "device" && k.Windows[req.Window] == req.Device
			k.mu.Unlock()
			out["window"] = map[string]any{"id": req.Window, "open": open}
		}
		writeJSON(w, 200, out)
	}
}

func (k *KIFF) jwks(w http.ResponseWriter, _ *http.Request) {
	pub := k.Key.Public().(ed25519.PublicKey)
	writeJSON(w, 200, map[string]any{"keys": []map[string]string{{"kty": "OKP", "crv": "Ed25519", "alg": "Ed25519",
		"kid": k.KID, "x": base64.RawURLEncoding.EncodeToString(pub)}}})
}

func (k *KIFF) canManage(me kiff.Me) bool {
	return me.AgentID == "" && !me.DeviceSession && slices.Contains(me.Capabilities, "tools.connect")
}

// connect checks a relay connection as the gateway does: the relay lists
// the tool with the transport credential, the idempotency argument is a
// string argument and the amount an integer one.
func (k *KIFF) connect(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok || !k.canManage(me) {
		writeJSON(w, 403, map[string]string{"error": "connecting tools requires tools.connect"})
		return
	}
	var c kiff.Connection
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad body"})
		return
	}
	k.mu.Lock()
	refused, isRefused := k.RefuseConnect[c.Name]
	if k.RefuseConnectAfter > 0 && len(k.conns) >= k.RefuseConnectAfter {
		refused, isRefused = "KIFF refused it for the test", true
	}
	down, onConnect := k.ConnectDown, k.OnConnect
	k.mu.Unlock()
	if onConnect != nil {
		onConnect(c.Name)
	}
	if down {
		writeJSON(w, 503, map[string]string{"error": "KIFF is unavailable"})
		return
	}
	if isRefused {
		writeJSON(w, 400, map[string]string{"error": refused})
		return
	}
	// KIFF's own rules, from its contract module at planque's pin: the request
	// as KIFF decodes it (a field it doesn't know is refused), then every shape
	// rule against the tool the relay lists. The fake keeps no copy of them.
	var reg contract.Registration
	raw, _ := json.Marshal(c)
	rd := json.NewDecoder(bytes.NewReader(raw))
	rd.DisallowUnknownFields()
	if err := rd.Decode(&reg); err != nil {
		writeJSON(w, 400, map[string]string{"error": "KIFF doesn't read this registration: " + err.Error()})
		return
	}
	tools, err := k.listTools(r.Context(), c.URL, c.Credential)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "KIFF could not list the tools at that URL: " + err.Error()})
		return
	}
	var tool, lookup *contract.Tool
	for _, t := range tools {
		if t.Name == c.Tool {
			tool = &contract.Tool{Name: t.Name, InputSchema: t.InputSchema, ReadOnlyHint: t.Annotations.ReadOnlyHint}
		}
		if reg.OutcomeLookupTool != "" && t.Name == reg.OutcomeLookupTool {
			lookup = &contract.Tool{Name: t.Name, InputSchema: t.InputSchema, ReadOnlyHint: t.Annotations.ReadOnlyHint}
		}
	}
	if tool == nil {
		writeJSON(w, 502, map[string]string{"error": "the server has no tool named " + c.Tool})
		return
	}
	if status, msg := contract.Check(reg, *tool, lookup); status != 0 {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.conns == nil {
		k.conns = map[string]Connection{}
	}
	if _, dup := k.conns[me.TenantID+"/"+c.Name]; dup {
		writeJSON(w, 409, map[string]string{"error": "a tool named " + c.Name + " is already connected"})
		return
	}
	k.conns[me.TenantID+"/"+c.Name] = Connection{Connection: c, Tenant: me.TenantID}
	writeJSON(w, 201, map[string]string{"name": c.Name, "mode": c.Mode})
}

func (k *KIFF) list(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok {
		writeJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	// As the gateway lists them: each connection with its name.
	var conns []map[string]string
	for _, c := range k.Connections(me.TenantID) {
		conns = append(conns, map[string]string{"name": c.Name})
	}
	writeJSON(w, 200, map[string]any{"connections": conns})
}

func (k *KIFF) remove(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok || !k.canManage(me) {
		writeJSON(w, 403, map[string]string{"error": "forbidden"})
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	key := me.TenantID + "/" + r.PathValue("name")
	if _, ok := k.conns[key]; !ok {
		writeJSON(w, 404, map[string]string{"error": "no such tool"})
		return
	}
	if k.KeepOnRemove[r.PathValue("name")] {
		writeJSON(w, 502, map[string]string{"error": "the connection could not be removed now"})
		return
	}
	delete(k.conns, key)
	w.WriteHeader(204)
}

// patch takes a relay's update of a tool's own fields: its app, destructive
// hint and pins, and fixed arguments on a tool with none, as the gateway's
// PATCH does.
func (k *KIFF) patch(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok || !k.canManage(me) {
		writeJSON(w, 403, map[string]string{"error": "forbidden"})
		return
	}
	var u kiff.Update
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&u) != nil || u.VendorPins == nil {
		writeJSON(w, 400, map[string]string{"error": "app, destructive_hint and vendor_pins, nothing else"})
		return
	}
	k.mu.Lock()
	slow := k.PatchSlow
	k.mu.Unlock()
	if slow > 0 {
		select {
		case <-time.After(slow):
		case <-r.Context().Done():
			return
		}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	key := me.TenantID + "/" + r.PathValue("name")
	c, ok := k.conns[key]
	if !ok {
		writeJSON(w, 404, map[string]string{"error": "no such tool"})
		return
	}
	k.PatchTries++
	k.PatchOrder = append(k.PatchOrder, r.PathValue("name"))
	if st := cmp.Or(k.RefuseTool[r.PathValue("name")], k.RefusePatch); st != 0 {
		writeJSON(w, st, map[string]string{"error": "refused"})
		return
	}
	if u.FixedArgs != nil {
		// Add-only, as the gateway's: given to a tool with none, never changed.
		if c.FixedArgs != nil && string(c.FixedArgs) != string(u.FixedArgs) {
			writeJSON(w, 409, map[string]string{"error": "fixed arguments are kept as they are"})
			return
		}
		c.FixedArgs = u.FixedArgs
	}
	c.AppName = cmp.Or(u.AppName, c.AppName) // left out, kept, as the gateway's
	c.App, c.DestructiveHint, c.VendorPins, c.VendorArgs = u.App, u.DestructiveHint, u.VendorPins, u.VendorArgs
	k.conns[key] = c
	k.Patched++
	w.WriteHeader(204)
}

// Add registers a connection directly, as if made earlier.
func (k *KIFF) Add(c Connection) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.conns == nil {
		k.conns = map[string]Connection{}
	}
	k.conns[c.Tenant+"/"+c.Name] = c
}

func (k *KIFF) appOpened(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	k.mu.Lock()
	k.appLast = map[string]string{"tenant": q.Get("tenant"), "grant": q.Get("grant"), "confirm": q.Get("confirm")}
	k.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte("Signed in. Confirm in the app."))
}

func (k *KIFF) appLastHTTP(w http.ResponseWriter, r *http.Request) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.appLast == nil || k.appLast["grant"] != r.URL.Query().Get("grant") {
		writeJSON(w, 404, map[string]string{"error": "not yet"})
		return
	}
	writeJSON(w, 200, k.appLast)
}

// Connections lists a tenant's connected tools.
func (k *KIFF) Connections(tenant string) []Connection {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []Connection
	for _, c := range k.conns {
		if c.Tenant == tenant {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b Connection) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Connection returns one connected tool.
func (k *KIFF) Connection(tenant, name string) (Connection, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	c, ok := k.conns[tenant+"/"+name]
	return c, ok
}

// TellPins sets one connected tool's pins as planque's registration tells them (PATCH, vendor_pins), for a test whose
// grant changed in the store where no call or pass told KIFF yet. false where there's no such tool.
func (k *KIFF) TellPins(tenant, name string, pins []kiff.Pin) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	c, ok := k.conns[tenant+"/"+name]
	if ok {
		c.VendorPins = pins
		k.conns[tenant+"/"+name] = c
	}
	return ok
}

// SignedPins are the pins KIFF signs into a permit for one call of a connected tool, as its gateway does for every account:
// each as planque told it, a marker's value the call's op. nil where the tool has none, or isn't connected. For a test that
// mints its own permit.
func (k *KIFF) SignedPins(tenant, name, op string) map[string]any {
	c, _ := k.Connection(tenant, name)
	return signedPins(c.VendorPins, op)
}

func signedPins(vendor []kiff.Pin, op string) map[string]any {
	if len(vendor) == 0 {
		return nil
	}
	pins := map[string]any{}
	for _, pin := range vendor {
		if pin.Marker {
			pins[pin.Path] = op
			continue
		}
		pins[pin.Path] = pin.Value
	}
	return pins
}

// Permit is what Mint signs.
type Permit struct {
	Audience, Tenant, Tool, Sub, Op string
	// Approval is the owner's approval the permit was minted from, as KIFF
	// names it; "" for a call a Card's room allowed.
	Approval string
	// DecidedBy is what KIFF signs of a purchase its Card decided (claim "decided_by"); "" for none.
	DecidedBy string
	// ToBuy is what KIFF signs of a purchase's own step that its Card let go (claim "to_buy", true or not there).
	ToBuy bool
	// Settled is what KIFF signs of earlier pays (claim "settled_pays": a list, each its op and outcome); nil for none.
	Settled any
	// Run is the kiff/agents run the call was made in (claim "run"), as
	// KIFF signs it from the caller's KIFF-Run header; "" for none.
	Run string
	// Does is what KIFF signed the call does (claim "does"): "look" or "change"; "" from a KIFF that doesn't say.
	Does string
	// Pins, when not nil, are signed in the permit's tool-call detail
	// ("pins"), as KIFF's gateway signs them (step 3).
	Pins     map[string]any
	Args     json.RawMessage
	IssuedAt time.Time
	Lifetime time.Duration
}

// AskHaltConfirm signs KIFF's ask that planque confirm agent's halt of
// tenant at at, as KIFF's API's halts.Planques does; life 0 is 60 seconds.
func (k *KIFF) AskHaltConfirm(tenant, agent string, at time.Time, life time.Duration) string {
	if life == 0 {
		life = 60 * time.Second
	}
	now := time.Now()
	claims := map[string]any{"iss": k.Issuer, "iat": now.Unix(), "exp": now.Add(life).Unix(), "jti": "pmt_" + randHex(8),
		"tenant": tenant, "agent": agent, "halted_at": at.UTC().Format(time.RFC3339Nano)}
	h, _ := json.Marshal(map[string]string{"alg": "Ed25519", "typ": "kiff-halt-confirm+jwt", "kid": k.KID})
	c, _ := json.Marshal(claims)
	in := b64(h) + "." + b64(c)
	return in + "." + b64(ed25519.Sign(k.Key, []byte(in)))
}

// Mint signs a permit as KIFF's API does.
func (k *KIFF) Mint(p Permit) string {
	if p.IssuedAt.IsZero() {
		p.IssuedAt = time.Now()
	}
	if p.Lifetime == 0 {
		p.Lifetime = 60 * time.Second
	}
	sum, err := jcs.SHA256(p.Args)
	if err != nil {
		panic(err)
	}
	claims := map[string]any{"iss": k.Issuer, "aud": p.Audience, "sub": p.Sub, "iat": p.IssuedAt.Unix(),
		"exp": p.IssuedAt.Add(p.Lifetime).Unix(), "jti": "pmt_" + randHex(8),
		"authorization_details": []map[string]string{{"type": "https://kiff.dev/permits/tool-call", "tenant": p.Tenant,
			"tool": p.Tool, "args_sha256": sum, "op": p.Op, "card": "crd_test", "decision": "dec_" + randHex(6)}}}
	if p.Approval != "" {
		claims["authorization_details"].([]map[string]string)[0]["approval"] = p.Approval
	}
	if p.DecidedBy != "" {
		claims["authorization_details"].([]map[string]string)[0]["decided_by"] = p.DecidedBy
	}
	if p.Run != "" {
		claims["authorization_details"].([]map[string]string)[0]["run"] = p.Run
	}
	if p.Does != "" {
		claims["authorization_details"].([]map[string]string)[0]["does"] = p.Does
	}
	if p.Pins != nil || p.Settled != nil || p.ToBuy {
		detail := map[string]any{}
		for k, v := range claims["authorization_details"].([]map[string]string)[0] {
			detail[k] = v
		}
		if p.Pins != nil {
			detail["pins"] = p.Pins
		}
		if p.ToBuy {
			detail["to_buy"] = true
		}
		if p.Settled != nil {
			detail["settled_pays"] = p.Settled
		}
		claims["authorization_details"] = []map[string]any{detail}
	}
	h, _ := json.Marshal(map[string]string{"alg": "Ed25519", "typ": "kiff-permit+jwt", "kid": k.KID})
	c, _ := json.Marshal(claims)
	in := b64(h) + "." + b64(c)
	return in + "." + b64(ed25519.Sign(k.Key, []byte(in)))
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// CallResult is what the gateway answers an agent.
type CallResult struct {
	Decision string          `json:"decision"` // allowed, refused
	Op       string          `json:"op,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
}

// Call is an agent's tools/call through the gateway: the Card decides;
// only an allowed call gets a permit and is forwarded to the relay.
func (k *KIFF) Call(ctx context.Context, agentKey, name string, args map[string]any) (CallResult, error) {
	me, ok := k.Keys[agentKey]
	if !ok || me.AgentID == "" {
		return CallResult{}, errors.New("not an agent key")
	}
	c, ok := k.Connection(me.TenantID, name)
	if !ok {
		return CallResult{}, fmt.Errorf("no tool %s", name)
	}
	limit, ok := k.Cards[agentKey][name]
	amount := int64(0)
	if c.AmountArg != "" {
		switch v := args[c.AmountArg].(type) {
		case float64:
			amount = int64(v)
		case int:
			amount = int64(v)
		case int64:
			amount = v
		}
	}
	if !ok || amount > limit {
		return CallResult{Decision: "refused"}, nil
	}
	op := "inv_" + randHex(10)
	fwd := map[string]any{}
	for k, v := range args {
		fwd[k] = v
	}
	fwd[c.IdempotencyArg] = op
	body, _ := json.Marshal(fwd)
	permit := k.Mint(Permit{Audience: c.Audience, Tenant: me.TenantID, Tool: c.Tool, Sub: me.AgentID, Op: op, Args: body, Pins: signedPins(c.VendorPins, op)})
	res, err := k.Forward(ctx, c, body, permit)
	return CallResult{Decision: "allowed", Op: op, Result: res}, err
}

func (k *KIFF) callHTTP(w http.ResponseWriter, r *http.Request) {
	key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	var req struct {
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
		Parallel  int            `json:"parallel"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		writeJSON(w, 400, map[string]string{"error": "bad body"})
		return
	}
	n := max(req.Parallel, 1)
	out := make([]CallResult, n)
	errs := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := k.Call(r.Context(), key, req.Tool, req.Arguments)
			out[i] = res
			if err != nil {
				errs[i] = err.Error()
			}
		}()
	}
	wg.Wait()
	writeJSON(w, 200, map[string]any{"results": out, "errors": errs})
}

// forwardHTTP sends a given permit with the stored transport credential:
// a gateway gone wrong, for testing what the relay refuses.
func (k *KIFF) forwardHTTP(w http.ResponseWriter, r *http.Request) {
	key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	me, ok := k.Keys[key]
	var req struct {
		Name      string          `json:"name"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
		Permit    string          `json:"permit"`
	}
	if !ok || json.NewDecoder(r.Body).Decode(&req) != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	c, ok := k.Connection(me.TenantID, req.Name)
	if !ok {
		writeJSON(w, 404, map[string]string{"error": "no such tool"})
		return
	}
	if req.Tool != "" {
		c.Tool = req.Tool
	}
	res, err := k.Forward(r.Context(), c, req.Arguments, req.Permit)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"result": res, "audience": c.Audience})
}

func (k *KIFF) hc() *http.Client {
	if k.HTTP != nil {
		return k.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// Forward sends one tools/call to a relay the way the gateway's client
// does: server/discover, then a legacy session, the permit on tools/call
// only.
func (k *KIFF) Forward(ctx context.Context, c Connection, args json.RawMessage, permit string) (json.RawMessage, error) {
	var sid string
	post := func(id int, method string, params any, hdr map[string]string) (json.RawMessage, error) {
		m := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
		if id >= 0 {
			m["id"] = id
		}
		b, _ := json.Marshal(m)
		req, _ := http.NewRequestWithContext(ctx, "POST", c.URL, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+c.Credential)
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		for h, v := range hdr {
			req.Header.Set(h, v)
		}
		resp, err := k.hc().Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
			sid = s
		}
		raw, _ := io.ReadAll(resp.Body)
		if id < 0 {
			return nil, nil
		}
		var msg struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			return nil, fmt.Errorf("status %d: %s", resp.StatusCode, raw)
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("rpc %d: %s", msg.Error.Code, msg.Error.Message)
		}
		return msg.Result, nil
	}
	if _, err := post(0, "server/discover", map[string]any{}, nil); err == nil {
		return nil, errors.New("the relay claims the modern revision; this fake speaks the legacy one")
	}
	if _, err := post(1, "initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "kiff-gateway", "version": "1"}}, nil); err != nil {
		return nil, err
	}
	_, _ = post(-1, "notifications/initialized", nil, nil)
	return post(2, "tools/call", map[string]any{"name": c.Tool, "arguments": args}, map[string]string{"KIFF-Permit": permit})
}

type listedTool struct {
	Name        string          `json:"name"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations struct {
		ReadOnlyHint bool `json:"readOnlyHint"`
	} `json:"annotations"`
}

func (k *KIFF) listTools(ctx context.Context, url, cred string) ([]listedTool, error) {
	c := Connection{Connection: kiff.Connection{URL: url, Credential: cred}}
	var out []listedTool
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list", "params": map[string]any{}})
	req, _ := http.NewRequestWithContext(ctx, "POST", c.URL, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cred)
	resp, err := k.hc().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var msg struct {
		Result struct {
			Tools []listedTool `json:"tools"`
		} `json:"result"`
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&msg); err != nil {
		return nil, err
	}
	out = msg.Result.Tools
	return out, nil
}

// setupReadsApproval says why KIFF wouldn't take the approval behind
// Setup's read Card, or "": the request planque had the owner sign, signed
// alone or named by a kiff.requests.v1 message beside another request.
func setupReadsApproval(req kiff.SetupReads) string {
	message := req.Approval.Message
	if strings.HasPrefix(message, "kiff.requests.v1\n") {
		lines := strings.Split(message, "\n")
		sum := sha256.Sum256([]byte(req.Approval.Request))
		own := hex.EncodeToString(sum[:])
		if len(lines) != 5 || req.Approval.Request == "" || (lines[3] != own && lines[4] != own) {
			return "the approval isn't a request planque had the owner sign"
		}
		message = req.Approval.Request
	}
	if !strings.HasPrefix(message, "planque.request.") {
		return "the approval isn't a request planque had the owner sign"
	}
	return ""
}

// switches answers GET /v1/switches as KIFF does, to any signed-in key KIFF's
// middleware lets through (a connector key among them): every
// switch on unless Off names it, and 503 while SwitchesDown.
func (k *KIFF) switches(w http.ResponseWriter, r *http.Request) {
	if _, ok := k.who(r); !ok {
		writeJSON(w, 401, map[string]string{"error": "sign in"})
		return
	}
	k.mu.Lock()
	down, off, slow := k.SwitchesDown, k.SwitchesOff, k.SwitchesSlow
	k.SwitchReads++
	k.mu.Unlock()
	if slow > 0 {
		select {
		case <-time.After(slow):
		case <-r.Context().Done():
			return
		}
	}
	if down {
		writeJSON(w, 503, map[string]string{"error": "the switches couldn't be read; count them off"})
		return
	}
	on := map[string]bool{}
	for _, name := range []string{"purchases", "hosted_browser", "door_sends", "model_fallback"} {
		on[name] = !off[name]
	}
	writeJSON(w, 200, map[string]any{"switches": on, "read_every_seconds": 10})
}

// BrowserHold is one hold the fake KIFF made for a hosted browser session:
// whose, for which session, its bound and credits, and its settle (Settles
// counts every settle asked, the first one's count kept).
type BrowserHold struct {
	ID, Key, Tenant, Session string
	// Run is the kiff/agents run the session's call was made in, as planque
	// names it from the call's permit; "" for a session in no run.
	Run         string
	Bound, Held int64
	// Made is when KIFF made it: KIFF counts a hold from then, and its end
	// is Made plus Bound.
	Made             time.Time
	Settled          bool
	Seconds, Settles int64
	// Asked is the seconds the first settle asked for, before KIFF\'s own
	// cap at the bound.
	Asked int64
}

// checkBrowserHolds answers as KIFF's POST /v1/browser/holds/check: only a
// connector key, for its own account; {bounds}, 1 to 1000 of them, each 1 to
// 600 s; 200 {ok: true} when the credits left after open holds cover them
// all, else 402 browser_credits with why; nothing is held. BrowserChecks
// counts them.
func (k *KIFF) checkBrowserHolds(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok || !me.APIKey || me.AgentID != "" || !slices.Contains(me.Roles, "connector") {
		writeJSON(w, 403, map[string]string{"error": "connector_key_required"})
		return
	}
	var req struct {
		Bounds []int64 `json:"bounds"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || len(req.Bounds) == 0 || len(req.Bounds) > 1000 {
		writeJSON(w, 400, map[string]string{"error": "invalid_bounds"})
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.BrowserChecks = append(k.BrowserChecks, append([]int64(nil), req.Bounds...))
	if k.BrowserHoldsDown {
		writeJSON(w, 503, map[string]string{"error": "browser_hold_unavailable"})
		return
	}
	credits, plan := k.BrowserCredits[me.TenantID]
	if !plan {
		writeJSON(w, 402, map[string]any{"ok": false, "error": "browser_credits", "why": "no_plan"})
		return
	}
	credits -= k.browserUsedLocked(me.TenantID)
	var need int64
	for _, b := range req.Bounds {
		if b < 1 || b > 600 {
			writeJSON(w, 400, map[string]string{"error": "browser_bound"})
			return
		}
		need += browserCredits(b)
	}
	if credits < need {
		writeJSON(w, 402, map[string]any{"ok": false, "error": "browser_credits", "why": "credits_used_up"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// browserCredits is KIFF's 1 credit per browser minute, a session's
// seconds rounded up to a whole credit.
func browserCredits(seconds int64) int64 { return (seconds + 59) / 60 }

// holdBrowser answers as KIFF's POST /v1/browser/holds: only a connector
// key, for its own account; {session, bound_seconds}, the bound 1 to 600; a
// session holds once (409 browser_hold_taken); the whole bound held against
// the credits left after open holds, or 402 browser_credits with why; 503
// browser_hold_unavailable when down. 201 {id, key, bound_seconds,
// held_credits}.
func (k *KIFF) holdBrowser(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok || !me.APIKey || me.AgentID != "" || !slices.Contains(me.Roles, "connector") {
		writeJSON(w, 403, map[string]string{"error": "connector_key_required"})
		return
	}
	var req struct {
		Session string `json:"session"`
		Bound   int64  `json:"bound_seconds"`
		Run     string `json:"run"`
	}
	idChars := func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_-:.", c))
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || req.Session == "" || len(req.Session) > 128 || strings.ContainsFunc(req.Session, idChars) ||
		len(req.Run) > 128 || strings.ContainsFunc(req.Run, idChars) {
		writeJSON(w, 400, map[string]string{"error": "invalid_hold"})
		return
	}
	if req.Bound < 1 || req.Bound > 600 {
		writeJSON(w, 400, map[string]string{"error": "browser_bound"})
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.BrowserHoldsDown {
		writeJSON(w, 503, map[string]string{"error": "browser_hold_unavailable"})
		return
	}
	credits, plan := k.BrowserCredits[me.TenantID]
	if !plan {
		writeJSON(w, 402, map[string]string{"error": "browser_credits", "why": "no_plan"})
		return
	}
	for _, h := range k.BrowserHolds {
		if h.Tenant == me.TenantID && h.Session == req.Session {
			writeJSON(w, 409, map[string]string{"error": "browser_hold_taken"})
			return
		}
	}
	credits -= k.browserUsedLocked(me.TenantID)
	need := browserCredits(req.Bound)
	if credits < need {
		writeJSON(w, 402, map[string]string{"error": "browser_credits", "why": "credits_used_up"})
		return
	}
	n := len(k.BrowserHolds) + 1
	h := &BrowserHold{ID: fmt.Sprintf("bh_%d", n), Key: fmt.Sprintf("kbh_%d_secret", n), Tenant: me.TenantID, Session: req.Session, Run: req.Run, Bound: req.Bound, Held: need, Made: time.Now()}
	k.BrowserHolds = append(k.BrowserHolds, h)
	writeJSON(w, 201, map[string]any{"id": h.ID, "key": h.Key, "bound_seconds": h.Bound, "held_credits": h.Held})
}

// settleBrowserHold answers as KIFF's POST /v1/browser/holds/{id}/settle:
// only the hold's own key, {seconds} 0 or more, counted at most to the
// bound; a hold settles once, and a second settle answers the first.
func (k *KIFF) settleBrowserHold(w http.ResponseWriter, r *http.Request) {
	key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	var req struct {
		Seconds *int64 `json:"seconds"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.Seconds == nil || *req.Seconds < 0 {
		writeJSON(w, 400, map[string]string{"error": "invalid_seconds"})
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, h := range k.BrowserHolds {
		if h.ID != r.PathValue("id") || h.Key != key {
			continue
		}
		h.Settles++
		if !h.Settled {
			h.Settled, h.Seconds, h.Asked = true, min(*req.Seconds, h.Bound), *req.Seconds
		}
		writeJSON(w, 200, map[string]any{"id": h.ID, "seconds": h.Seconds, "credits": browserCredits(h.Seconds), "settled": true})
		return
	}
	writeJSON(w, 404, map[string]string{"error": "browser_hold_not_found"})
}

// BrowserHoldsMade is a copy of the holds KIFF made so far.
// browserUsedLocked is what tenant's browser holds take from its credits:
// an open hold its whole held credits; settled holds their seconds at 1
// credit a minute, a run's settled seconds together, rounded up once (the
// owner's rate: once per run, with its AI credits), and a hold in no run on
// its own. k.mu is held.
func (k *KIFF) browserUsedLocked(tenant string) int64 {
	var used int64
	runs := map[string]int64{}
	for _, h := range k.BrowserHolds {
		switch {
		case h.Tenant != tenant:
		case !h.Settled:
			used += h.Held
		case h.Run == "":
			used += browserCredits(h.Seconds)
		default:
			runs[h.Run] += h.Seconds
		}
	}
	for _, secs := range runs {
		used += browserCredits(secs)
	}
	return used
}

// BrowserCreditsUsed is what tenant's browser holds have taken from its
// credits so far, as KIFF counts them (browserUsedLocked).
func (k *KIFF) BrowserCreditsUsed(tenant string) int64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.browserUsedLocked(tenant)
}

func (k *KIFF) BrowserHoldsMade() []BrowserHold {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]BrowserHold, 0, len(k.BrowserHolds))
	for _, h := range k.BrowserHolds {
		out = append(out, *h)
	}
	return out
}

// firstConnector answers POST /v1/planque/connector-key: a key for the account, on a request to planque that one of its devices
// signed. planque's own signature is its door, and gives nothing alone.
func (k *KIFF) firstConnector(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 16<<10))
	id, ts := r.Header.Get("Planque-Request-Id"), r.Header.Get("Planque-Request-Timestamp")
	if k.EventSecret == "" || id == "" || r.Header.Get("Planque-Request-Signature") != kiff.SignRequest(k.EventSecret, "connector-key:", id, ts, raw) {
		writeJSON(w, 401, map[string]string{"error": "signature_invalid"})
		return
	}
	if k.BeforeFirstKey != nil {
		k.BeforeFirstKey()
	}
	var req struct {
		Account   string `json:"account"`
		Device    string `json:"device_id"`
		Message   string `json:"message"`
		Signature string `json:"signature"`
	}
	_ = json.Unmarshal(raw, &req)
	msg, _ := base64.StdEncoding.DecodeString(req.Message)
	lines := strings.Split(string(msg), "\n")
	k.mu.Lock()
	defer k.mu.Unlock()
	k.FirstKeyAsked++
	d, ok := k.Devices[req.Device]
	why := k.NoFirstKey
	if why == "key_just_made" {
		writeJSON(w, 409, map[string]string{"error": why})
		return
	}
	switch {
	case why != "":
	case len(lines) != 7 || lines[0] != "planque.request.v1" || lines[2] != req.Account:
		why = "not_this_account"
	case !ok || d.Tenant != req.Account:
		why = "unknown_device"
	case !d.Phone.Verifies(msg, req.Signature) && (d.Approval == nil || !d.Approval.Verifies(msg, req.Signature)):
		why = "signature_invalid"
	}
	if why != "" {
		writeJSON(w, 403, map[string]string{"error": why})
		return
	}
	key := "k_first_" + strconv.Itoa(k.FirstKeyAsked)
	me := kiff.Me{APIKey: true, TenantID: req.Account, Roles: []string{"connector"}, Capabilities: []string{"read", "tools.connect"}}
	if k.FirstKey != nil {
		me = *k.FirstKey
	}
	k.Keys[key] = me
	writeJSON(w, 201, map[string]string{"key": key})
}

// classify answers POST /v1/classify: each tool's class, in the order asked.
func (k *KIFF) classify(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	id, ts := r.Header.Get("Planque-Request-Id"), r.Header.Get("Planque-Request-Timestamp")
	if k.EventSecret == "" || id == "" || ts == "" || r.Header.Get("Authorization") != "" ||
		r.Header.Get("Planque-Request-Signature") != kiff.SignClassify(k.EventSecret, id, ts, raw) {
		http.Error(w, "unsigned", http.StatusUnauthorized)
		return
	}
	if at, err := strconv.ParseInt(ts, 10, 64); err != nil || time.Since(time.Unix(at, 0)).Abs() > 5*time.Minute {
		http.Error(w, "stale", http.StatusUnauthorized)
		return
	}
	if len(raw) > 4<<20 { // KIFF's maxClassifyBody
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	var tools []kiff.ClassifyTool
	if json.Unmarshal(raw, &tools) != nil || len(tools) == 0 || len(tools) > kiff.ClassifyMax {
		http.Error(w, "1 to 1000 tools", http.StatusUnprocessableEntity)
		return
	}
	k.mu.Lock()
	down, version := k.ClassifyDown, k.ClassesVersion
	k.Classified += len(tools)
	k.Asked = append(k.Asked, tools...)
	out := make([]kiff.ToolClass, len(tools))
	for i, t := range tools {
		if c, ok := k.Classes[t.Name]; ok {
			out[i] = c
		} else {
			out[i] = classOf(t)
		}
		out[i].VendorTool = t.VendorTool
	}
	k.classifyCalls++
	if k.ClassesSwapped && len(out) > 1 {
		out[0], out[1] = out[1], out[0]
	}
	later := k.ClassesVersionLater && k.classifyCalls > 1
	k.mu.Unlock()
	if down {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	if version == "" {
		version = "v1"
	}
	if later {
		version += "-later"
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": out, "classes_version": version})
}

// classOf is KIFF's rule in short, for the tests that don't name a class: a
// read needs the vendor's read-only hint, a read verb first, no destructive
// hint and no money, and a name or argument that can carry a mutation
// (KIFF's own rule) is never one. Anything else is a write
// no rule places: unknown, so closed.
func classOf(t kiff.ClassifyTool) kiff.ToolClass {
	// The app's own prefix comes off first (GMAIL_LIST_MESSAGES is a list).
	name := strings.TrimPrefix(strings.ToLower(t.Name), strings.ToLower(t.App)+"_")
	first, _, _ := strings.Cut(strings.NewReplacer("-", "_", " ", "_").Replace(name), "_")
	read := map[string]bool{"get": true, "list": true, "search": true, "read": true, "show": true, "fetch": true, "find": true, "retrieve": true}[first]
	mutation := strings.Contains(name, "graphql") || strings.Contains(strings.ToLower(t.Description), "mutation") ||
		bytes.Contains(t.InputSchema, []byte(`"sql"`)) || bytes.Contains(t.InputSchema, []byte(`"mutation"`))
	if t.ReadOnlyHint && read && !t.DestructiveHint && !t.Money && !mutation {
		return kiff.ToolClass{Class: "read", Floor: "read"}
	}
	// A tool its vendor marks read-only that no rule knows (no verb a rule
	// places) is irreversible by "unknown is closed", but the person may say
	// it only reads at setup: its floor is read.
	if t.ReadOnlyHint && !t.DestructiveHint && !t.Money && !mutation && !acts(name) {
		return kiff.ToolClass{Class: "irreversible", Unknown: true, Floor: "read"}
	}
	return kiff.ToolClass{Class: "irreversible", Unknown: true, Floor: "irreversible"}
}

// acts is whether a name carries a verb KIFF's rules place as a write or
// worse, in short: such a tool's floor is its class, never a read.
func acts(name string) bool {
	for _, w := range strings.FieldsFunc(name, func(r rune) bool { return r == '_' || r == '-' || r == ' ' }) {
		switch w {
		case "create", "update", "delete", "send", "add", "remove", "set", "post", "put", "patch", "cancel", "void", "refund", "pay", "charge", "write", "share", "invite", "archive", "move", "approve", "sign", "finalize", "forward", "reset", "request", "execute", "run":
			return true
		}
	}
	return false
}

// draftsConfirm says msg is tenant's own confirm of a draft, the one request of its own KIFF verifies for planque.
func draftsConfirm(msg, tenant string) bool {
	l := strings.Split(msg, "\n")
	return len(l) == 6 && l[0] == "kiff.request.v1" && l[1] == tenant && l[2] == http.MethodPost &&
		strings.HasPrefix(l[3], "/v1/me/agent-drafts/") && strings.HasSuffix(l[3], "/confirm")
}

// jobYes answers GET /v1/me/agent-drafts/{id}/approval as KIFF does: a confirmed draft's approval as signed, to the
// account's connector key alone.
func (k *KIFF) jobYes(w http.ResponseWriter, r *http.Request) {
	me, ok := k.who(r)
	if !ok || !slices.Contains(me.Roles, "connector") {
		writeJSON(w, 403, map[string]string{"error": "connector_key_required"})
		return
	}
	k.mu.Lock()
	y, ok := k.JobYeses[me.TenantID+" "+r.PathValue("id")]
	k.mu.Unlock()
	if !ok {
		writeJSON(w, 404, map[string]string{"error": "no such draft"})
		return
	}
	writeJSON(w, 200, y)
}

// ApproveJob is a person approving draft with p: the version over cs, signed as their app signs KIFF's confirm.
func (k *KIFF) ApproveJob(tenant, agent, draft string, cs []kiff.JobConnection, p *Phone, at time.Time) kiff.JobYes {
	y := kiff.JobYes{Draft: draft, Agent: agent, Inner: strings.Repeat("d", 64), ConfirmedAt: at, Connections: cs}
	y.Approval.DeviceID, y.Approval.Method, y.Approval.URI = p.DeviceID, http.MethodPost, "/v1/me/agent-drafts/"+draft+"/confirm"
	y.Approval.Body = `{"version":"` + kiff.VersionConnecting(y.Inner, cs) + `"}`
	y.Approval.SignedAt = at.UTC().Format(time.RFC3339)
	y.Approval.Signature = p.SignBytes(y.Message(tenant))
	k.SetJobYes(tenant, y)
	return y
}

// SetJobYes has KIFF answer y for its draft.
func (k *KIFF) SetJobYes(tenant string, y kiff.JobYes) { k.SetJobYesFor(tenant, y.Draft, y) }

// SetJobYesFor has KIFF answer y when draft is asked for, whatever draft y says it is.
func (k *KIFF) SetJobYesFor(tenant, draft string, y kiff.JobYes) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.JobYeses == nil {
		k.JobYeses = map[string]kiff.JobYes{}
	}
	k.JobYeses[tenant+" "+draft] = y
}
