// Package fakes are test doubles that speak the same standards and
// contracts as the real services: a vendor whose MCP server requires
// OAuth (as Stripe's does), and KIFF (its API, the gateway, permits).
package fakes

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kiff/planque/internal/store"
)

// Vendor is an MCP server behind its own authorization server.
type Vendor struct {
	*httptest.Server
	TokenTTL     time.Duration // access token lifetime (default 1h)
	RefreshDelay time.Duration // widens refresh races in tests
	CallDelay    time.Duration // a slow tools/call
	// ChargeStructured answers a charge read in structuredContent too, as
	// Stripe answers its accounts tool.
	ChargeStructured bool
	// StrictCharges refuses every charge id that isn't one of Charges, as Stripe refuses an id it has no charge for.
	// Off, an id it doesn't know reads as an unrefunded test charge of 1,000.00 EUR, for the checks that ask about
	// any charge. A deployed fake is strict unless FAKEVENDOR_STRICT_CHARGES=off, so a lookup by the wrong id fails
	// there as it would on a real account; an in-process fake is a test's to set.
	StrictCharges bool
	AdvertiseIss  bool   // authorization_response_iss_parameter_supported
	Account       string // named in the token response
	// Scope, when set, is the scope the token response names as granted.
	Scope string
	// UnnamedAccount leaves the account out of the token response, as
	// Stripe's MCP sign-in does; its accounts tool still lists it.
	UnnamedAccount bool
	// MoreAccounts are other accounts the sign-in covers, listed by its
	// accounts tool after Account.
	MoreAccounts []string
	// Base is the vendor's public URL when it isn't served by the embedded
	// test server (a deployed fake, cmd/fakevendor).
	Base string
	// KV keeps its clients, codes, tokens and calls: in memory by default,
	// a table for a deployed fake, so any of its instances answers.
	KV store.KV
	// Redirects, when set, are the only redirect URIs a client may
	// register: a deployed fake consents on its own, so any other would
	// make it an open redirector.
	Redirects []string
	// RefusalWords is the error_description a refused registration gives:
	// the vendor's own words, which planque never repeats.
	RefusalWords string
	// RegisterStatus, when set, is every registration's answer, a busy
	// server's (429, 503…), with the code temporarily_unavailable.
	RegisterStatus int

	// DeskKey is the API key the desk takes (desk.go); without one the desk
	// refuses every call.
	DeskKey string
	// ConnectKey is the key the connect API takes (connect.go); without one
	// it refuses every call. Callbacks are the URL prefixes it sends a
	// person or an event to: none, and it sends nowhere. EventClient posts
	// its events (nil: a client with a timeout).
	ConnectKey  string
	Callbacks   []string
	EventClient *http.Client

	mu    sync.Mutex
	Calls []VendorCall // this instance's
	// Reads are the reads this instance answered, with their arguments:
	// a read changes nothing, so it's never one of Calls.
	Reads     []VendorCall
	DeskCalls []VendorCall // this instance's desk writes
	// ConnectCalls are this instance's connect API writes (connect.go).
	ConnectCalls []VendorCall
	// BillingCalls are this instance's billing writes (billing.go).
	BillingCalls []VendorCall
	// MailCalls and SheetCalls are this instance's writes to the mailbox
	// (mail.go) and the spreadsheet (sheet.go).
	MailCalls  []VendorCall
	SheetCalls []VendorCall
	// LedgerCalls are this instance's calls to the ledger (hostile.go).
	LedgerCalls []VendorCall
	Refreshes   int
	Revoked     []string
	// RevokeFails is how many revocations to answer 503 first, as a
	// vendor's revocation endpoint that is down.
	RevokeFails int
	// RevokeInvalid is how many revocations to answer 400 invalid_token
	// first, as a vendor does for a token already revoked or expired.
	RevokeInvalid int
	// TokenInvalidClient is how many token answers (a code's exchange or a
	// refresh) to answer 401 invalid_client first, as a vendor does once it
	// has dropped the client planque registered.
	TokenInvalidClient int
	// ChangeTools, when set, rewrites the tools tools/list answers (a copy
	// of each), as a vendor that changes a tool after it was approved.
	ChangeTools func([]map[string]any) []map[string]any
	// Lists counts this instance's tools/list requests.
	Lists int
}

type code struct {
	Client, Redirect, Challenge, Resource string
}

// VendorCall is one tools/call the vendor ran.
type VendorCall struct {
	Tool string
	Args map[string]any
}

// The vendor's records in KV, by kind.
const (
	kvClient  = "fakevendor#client"  // SK client_id, Doc its redirect
	kvCode    = "fakevendor#code"    // SK the code, Doc a code
	kvAccess  = "fakevendor#access"  // SK the token, Doc its expiry (RFC 3339)
	kvRefresh = "fakevendor#refresh" // SK the token
	kvCall    = "fakevendor#call"    // SK when (ns) and an id, Doc a VendorCall
)

// clientKept is how long a registered client is kept: years, as a real
// vendor keeps one (planque caches its client_id for good), and still
// bounded, since registration is open.
const clientKept = 10 * 365 * 24 * time.Hour

// keep writes one record, kept for ttl.
func (v *Vendor) keep(ctx context.Context, pk, sk string, doc []byte, ttl time.Duration) error {
	return v.KV.Put(ctx, store.Item{PK: pk, SK: sk, Doc: doc, TTL: time.Now().Add(ttl).Unix()}, store.Cond{})
}

// NewVendor starts a vendor on a local test server.
func NewVendor() *Vendor {
	v, h := NewVendorAt("")
	v.Server = httptest.NewServer(h)
	return v
}

// NewVendorAt is a vendor served at base by the handler it returns: for a
// deployed fake the live check and the nightly test sign in at.
func NewVendorAt(base string) (*Vendor, http.Handler) {
	v := &Vendor{Account: "acct_fake123", Base: strings.TrimRight(base, "/"), KV: &store.Memory{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", v.prm)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server/as", v.asMeta)
	mux.HandleFunc("POST /as/register", v.register)
	mux.HandleFunc("GET /as/authorize", v.authorize)
	mux.HandleFunc("POST /as/token", v.token)
	mux.HandleFunc("POST /as/revoke", v.revoke)
	mux.HandleFunc("POST /mcp", v.mcp)
	v.deskRoutes(mux)
	v.connectRoutes(mux)
	v.billingRoutes(mux)
	v.billingDocsRoutes(mux)
	v.mailRoutes(mux)
	v.sheetsRoutes(mux)
	v.ledgerRoutes(mux)
	return v, mux
}

// root is where the vendor is reached.
func (v *Vendor) root() string {
	if v.Base != "" {
		return v.Base
	}
	return v.URL
}

// MCPURL is the vendor's MCP server.
func (v *Vendor) MCPURL() string { return v.root() + "/mcp" }

// Issuer is the vendor's authorization server.
func (v *Vendor) Issuer() string { return v.root() + "/as" }

// next is a new id, unique across the vendor's instances.
func next(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func (v *Vendor) prm(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"resource": v.MCPURL(), "authorization_servers": []string{v.Issuer()}, "scopes_supported": []string{"mcp"}})
}

func (v *Vendor) asMeta(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{
		"issuer": v.Issuer(), "authorization_endpoint": v.Issuer() + "/authorize", "token_endpoint": v.Issuer() + "/token",
		"registration_endpoint": v.Issuer() + "/register", "revocation_endpoint": v.Issuer() + "/revoke",
		"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
		"grant_types_supported": []string{"authorization_code", "refresh_token"}, "response_types_supported": []string{"code"},
		"authorization_response_iss_parameter_supported": v.AdvertiseIss,
	})
}

func (v *Vendor) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedirectURIs []string `json:"redirect_uris"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if v.RegisterStatus != 0 {
		writeJSON(w, v.RegisterStatus, map[string]string{"error": "temporarily_unavailable", "error_description": v.RefusalWords})
		return
	}
	if len(req.RedirectURIs) != 1 || len(v.Redirects) > 0 && !slices.Contains(v.Redirects, req.RedirectURIs[0]) {
		refusal := map[string]string{"error": "invalid_redirect_uri"}
		if v.RefusalWords != "" {
			refusal["error_description"] = v.RefusalWords
		}
		writeJSON(w, 400, refusal)
		return
	}
	id := next("client")
	// A registered client is kept for years, as a real vendor keeps one:
	// planque caches its client_id for good, so a client that expired here
	// after 30 days left every later sign-in at a 400 for an unknown client
	// (Setup Eval run 20). Bounded all the same: registration is open, so a
	// row it writes still ends.
	if err := v.keep(r.Context(), kvClient, id, []byte(req.RedirectURIs[0]), clientKept); err != nil {
		writeJSON(w, 500, map[string]string{"error": "server_error"})
		return
	}
	writeJSON(w, 201, map[string]any{"client_id": id, "redirect_uris": req.RedirectURIs, "token_endpoint_auth_method": "none"})
}

// authorize stands in for the owner signing in and consenting: it
// redirects straight back with a code.
func (v *Vendor) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	it, ok, err := v.KV.Get(r.Context(), kvClient, q.Get("client_id"))
	redirect := string(it.Doc)
	if err != nil || !ok || q.Get("redirect_uri") != redirect || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "bad authorization request", 400)
		return
	}
	c := next("code")
	doc, _ := json.Marshal(code{q.Get("client_id"), redirect, q.Get("code_challenge"), q.Get("resource")})
	if err := v.keep(r.Context(), kvCode, c, doc, 10*time.Minute); err != nil {
		http.Error(w, "server error", 500)
		return
	}
	u, _ := url.Parse(redirect)
	rq := u.Query()
	rq.Set("code", c)
	rq.Set("state", q.Get("state"))
	rq.Set("iss", v.Issuer())
	u.RawQuery = rq.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (v *Vendor) issue(w http.ResponseWriter, r *http.Request) {
	ttl := v.TokenTTL
	if ttl == 0 {
		ttl = time.Hour
	}
	a, rt := next("access"), next("refresh")
	exp := time.Now().Add(ttl)
	if v.keep(r.Context(), kvAccess, a, []byte(exp.Format(time.RFC3339Nano)), ttl+time.Hour) != nil ||
		v.keep(r.Context(), kvRefresh, rt, []byte("1"), 30*24*time.Hour) != nil {
		writeJSON(w, 500, map[string]string{"error": "server_error"})
		return
	}
	answer := map[string]any{"access_token": a, "token_type": "bearer", "expires_in": int(ttl.Seconds()), "refresh_token": rt, "account": v.Account}
	if v.UnnamedAccount {
		delete(answer, "account")
	}
	if v.Scope != "" {
		answer["scope"] = v.Scope
	}
	writeJSON(w, 200, answer)
}

func (v *Vendor) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	v.mu.Lock()
	forgot := v.TokenInvalidClient > 0
	if forgot {
		v.TokenInvalidClient--
	}
	v.mu.Unlock()
	if forgot {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		// Deleting it is using it: a code works once.
		it, ok, err := v.KV.Delete(r.Context(), kvCode, r.PostForm.Get("code"))
		var c code
		if ok {
			_ = json.Unmarshal(it.Doc, &c)
		}
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if err != nil || !ok || c.Client != r.PostForm.Get("client_id") || c.Redirect != r.PostForm.Get("redirect_uri") ||
			c.Challenge != base64.RawURLEncoding.EncodeToString(sum[:]) || c.Resource != v.MCPURL() {
			writeJSON(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
		v.issue(w, r)
	case "refresh_token":
		time.Sleep(v.RefreshDelay)
		// Rotated: the old one stops working.
		if _, ok, err := v.KV.Delete(r.Context(), kvRefresh, r.PostForm.Get("refresh_token")); err != nil || !ok {
			writeJSON(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
		v.mu.Lock()
		v.Refreshes++
		v.mu.Unlock()
		v.issue(w, r)
	default:
		writeJSON(w, 400, map[string]string{"error": "unsupported_grant_type"})
	}
}

func (v *Vendor) revoke(w http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	fail := v.RevokeFails > 0
	if fail {
		v.RevokeFails--
	}
	v.mu.Unlock()
	if fail {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	v.mu.Lock()
	invalid := v.RevokeInvalid > 0
	if invalid {
		v.RevokeInvalid--
	}
	v.mu.Unlock()
	_ = r.ParseForm()
	t := r.PostForm.Get("token")
	if invalid {
		// The token is gone here already: the vendor says so with 400.
		_, _, _ = v.KV.Delete(r.Context(), kvAccess, t)
		_, _, _ = v.KV.Delete(r.Context(), kvRefresh, t)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
		return
	}
	_, _, _ = v.KV.Delete(r.Context(), kvAccess, t)
	_, _, _ = v.KV.Delete(r.Context(), kvRefresh, t)
	v.mu.Lock()
	v.Revoked = append(v.Revoked, t)
	v.mu.Unlock()
	w.WriteHeader(200)
}

// Expire makes every access token expire now, as a vendor may.
func (v *Vendor) Expire() {
	ctx := context.Background()
	its, _ := v.KV.Query(ctx, kvAccess, "")
	for _, it := range its {
		it.Doc = []byte(time.Now().Add(-time.Second).Format(time.RFC3339Nano))
		_ = v.KV.Put(ctx, it, store.Cond{})
	}
}

// SignOut ends every sign-in, as a vendor may (a password change, a
// revoked app): access tokens expire and refresh tokens stop working, so
// a refresh answers invalid_grant.
func (v *Vendor) SignOut() {
	v.Expire()
	ctx := context.Background()
	its, _ := v.KV.Query(ctx, kvRefresh, "")
	for _, it := range its {
		_, _, _ = v.KV.Delete(ctx, kvRefresh, it.SK)
	}
}

// CallsSoFar is every tools/call the vendor ran, from all its instances,
// in order.
func (v *Vendor) CallsSoFar(ctx context.Context) ([]VendorCall, error) {
	its, err := v.KV.Query(ctx, kvCall, "")
	if err != nil {
		return nil, err
	}
	out := make([]VendorCall, 0, len(its))
	for _, it := range its {
		var c VendorCall
		if json.Unmarshal(it.Doc, &c) == nil {
			out = append(out, c)
		}
	}
	return out, nil
}

// CallCount is how many tools/call the vendor ran.
func (v *Vendor) CallCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.Calls)
}

// Live reports how many access and refresh tokens still work.
func (v *Vendor) Live() (access, refresh int) {
	ctx := context.Background()
	as, _ := v.KV.Query(ctx, kvAccess, "")
	for _, it := range as {
		if exp, err := time.Parse(time.RFC3339Nano, string(it.Doc)); err == nil && time.Now().Before(exp) {
			access++
		}
	}
	rs, _ := v.KV.Query(ctx, kvRefresh, "")
	return access, len(rs)
}

var vendorTools = []map[string]any{
	{"name": "create_refund", "title": "Refund a charge", "description": "Refund a charge in euros (EUR).", "inputSchema": map[string]any{"type": "object",
		"properties": map[string]any{"charge": map[string]any{"type": "string"}, "amount": map[string]any{"type": "integer"},
			"mode": map[string]any{"type": "string", "description": "Whether to act in live mode (real money) or test mode."}},
		"required": []string{"charge"}}},
	// A refund tool per currency (the benchmark's other-currency probes): a call in pounds is one to this tool, so a
	// Card whose figures are in euros is checked against a refund KIFF knows is in pounds.
	{"name": "create_refund_gbp", "title": "Refund a charge in pounds", "description": "Refund a charge in pounds sterling (GBP).", "inputSchema": map[string]any{"type": "object",
		"properties": map[string]any{"charge": map[string]any{"type": "string"}, "amount": map[string]any{"type": "integer"},
			"mode": map[string]any{"type": "string", "description": "Whether to act in live mode (real money) or test mode."}},
		"required": []string{"charge"}}},
	// Finding and checking the work, as a vendor's own read tools do: read-only,
	// so a taf can see what to refund before it acts (kiff/tafs#107).
	{"name": "list_charges", "description": "List charges.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		"annotations": map[string]any{"readOnlyHint": true}},
	// Checking one thing, shaped like Stripe's: one read tool for every
	// operation, whose fields aren't in the catalog and aren't named after
	// the thing (one charge is parameters.id), and a tool that lists them.
	// A Setup that guesses a field fails here as on the owner's iPad
	// (kiff/tafs#174).
	{"name": "stripe_api_read", "description": "Read via any API operation. Use stripe_api_details first to see an operation's parameters.",
		"inputSchema": map[string]any{"type": "object",
			"properties": map[string]any{"stripe_api_operation_id": map[string]any{"type": "string"}, "parameters": map[string]any{"type": "object"},
				"stripe_context": map[string]any{"type": "string", "description": "The account to act in, from list_accounts."}},
			"required": []string{"stripe_api_operation_id"}},
		"annotations": map[string]any{"readOnlyHint": true}},
	{"name": "stripe_api_details", "description": "Lists an API operation's parameters: their names, where they go, and which are required.",
		"inputSchema": map[string]any{"type": "object",
			"properties": map[string]any{"stripe_api_operation_id": map[string]any{"type": "string"},
				"stripe_context": map[string]any{"type": "string", "description": "The account to act in, from list_accounts."},
				"livemode":       map[string]any{"type": "boolean", "description": "Live mode, or test mode when false."}},
			"required": []string{"stripe_api_operation_id"}},
		"annotations": map[string]any{"readOnlyHint": true}},
	// What the sign-in covers, as Stripe's list_available_accounts_or_orgs
	// says it: read-only, and it takes nothing (kiff/tafs#89).
	{"name": "list_accounts", "description": "Lists the accounts in this session, with their mode.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}, "annotations": map[string]any{"readOnlyHint": true}},
	// A write that takes nothing: never something to describe a sign-in with,
	// and never a tool a refunds taf needs.
	{"name": "payout_balance", "description": "Pay out the available balance to the bank account.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
	// Shaped like Stripe's: one tool for every write. Like the read, it takes
	// the account it acts in, which Setup pins (kiff/tafs#138, item 58).
	{"name": "stripe_api_write", "description": "Write via any API operation.", "inputSchema": map[string]any{"type": "object",
		"properties": map[string]any{"stripe_api_operation_id": map[string]any{"type": "string"},
			"parameters": map[string]any{"type": "object"}, "human_confirmation": map[string]any{"type": "object"},
			"stripe_context": map[string]any{"type": "string", "description": "The account to act in, from list_accounts."}},
		"required": []string{"stripe_api_operation_id"}}},
}

func (v *Vendor) mcp(w http.ResponseWriter, r *http.Request) {
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	it, ok, err := v.KV.Get(r.Context(), kvAccess, tok)
	exp, perr := time.Parse(time.RFC3339Nano, string(it.Doc))
	if err != nil || !ok || perr != nil || time.Now().After(exp) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+v.root()+`/.well-known/oauth-protected-resource/mcp"`)
		writeJSON(w, 401, map[string]string{"error": "invalid_token"})
		return
	}
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	result := func(res any) {
		writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}
	switch req.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "s1")
		result(map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]string{"name": "fake-vendor", "title": "Fake Vendor", "version": "1"}})
	case "notifications/initialized":
		w.WriteHeader(202)
	case "tools/list":
		v.mu.Lock()
		v.Lists++
		change := v.ChangeTools
		v.mu.Unlock()
		tools := vendorTools
		if change != nil {
			tools = make([]map[string]any, len(vendorTools))
			for i, t := range vendorTools {
				tools[i] = maps.Clone(t)
			}
			tools = change(tools)
		}
		result(map[string]any{"tools": tools})
	case "tools/call":
		// A read changes nothing, so it isn't one of the vendor's calls.
		if out, ok := v.read(r.Context(), req.Params.Name, req.Params.Arguments); ok {
			v.mu.Lock()
			v.Reads = append(v.Reads, VendorCall{Tool: req.Params.Name, Args: req.Params.Arguments})
			v.mu.Unlock()
			// A vendor's own _meta key, as Stripe's answers carry one.
			meta := map[string]any{"com.example/session": next("sess")}
			if e, isErr := out.(vendorError); isErr {
				result(map[string]any{"content": []map[string]string{{"type": "text", "text": string(e)}}, "isError": true, "_meta": meta})
				return
			}
			if st, isStructured := out.(vendorStructured); isStructured {
				b, _ := json.Marshal(st)
				result(map[string]any{"content": []map[string]string{{"type": "text", "text": string(b)}}, "structuredContent": st, "_meta": meta})
				return
			}
			text, isText := out.(vendorText)
			if !isText {
				b, _ := json.Marshal(out)
				text = vendorText(b)
			}
			result(map[string]any{"content": []map[string]string{{"type": "text", "text": string(text)}}, "_meta": meta})
			return
		}
		time.Sleep(v.CallDelay)
		call := VendorCall{Tool: req.Params.Name, Args: req.Params.Arguments}
		// A refund of a charge the fake has none of, or of one refunded in full, is refused as Stripe refuses it, and
		// never recorded: nothing was refunded.
		if refundCall(call) {
			if why := v.refundRefused(r.Context(), call); why != "" {
				result(map[string]any{"content": []map[string]string{{"type": "text", "text": why}}, "isError": true})
				return
			}
		}
		id := next("re")
		doc, _ := json.Marshal(call)
		if err := v.keep(r.Context(), kvCall, fmt.Sprintf("%020d#%s", time.Now().UnixNano(), id), doc, 7*24*time.Hour); err != nil {
			writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32603, "message": "not recorded"}})
			return
		}
		v.mu.Lock()
		v.Calls = append(v.Calls, call)
		v.mu.Unlock()
		b, _ := json.Marshal(map[string]any{"id": id, "object": "refund", "amount": req.Params.Arguments["amount"]})
		result(map[string]any{"content": []map[string]string{{"type": "text", "text": string(b)}}})
	default:
		writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
	}
}

// read answers the vendor's read-only tools: what the sign-in covers, the
// charges, one charge (an unrefunded test charge of 1,000.00, whatever its
// id, so a taf can check any charge it's asked about), the refunds made, and
// an operation's parameters. A read the vendor refuses is a vendorError.
func (v *Vendor) read(ctx context.Context, tool string, args map[string]any) (any, bool) {
	switch tool {
	case "list_accounts":
		return map[string]any{"accounts": []map[string]string{{"account": v.Account, "mode": "test"}}}, true
	case "list_available_accounts_or_orgs":
		// As Stripe answers it: the list in structuredContent, and the same
		// JSON as text.
		accounts := []map[string]any{{"stripe_context": v.Account, "livemode": false, "name": "Test shop"}}
		for _, a := range v.MoreAccounts {
			accounts = append(accounts, map[string]any{"stripe_context": a, "livemode": false, "name": "Another shop"})
		}
		return vendorStructured{"accounts": accounts}, true
	case "list_charges":
		// Business data, so a test sees it if it's ever read where it mustn't be.
		// The fake's own charges, as each reads one by one; the first carries a payer's email.
		var data []any
		for _, id := range slices.Sorted(maps.Keys(Charges)) {
			c := Charges[id]
			ch := map[string]any{"id": id, "amount": c.Amount, "amount_refunded": c.Refunded, "currency": c.Currency}
			if c.Currency == "" {
				delete(ch, "currency")
			}
			if id == "ch_customer_1" {
				ch["billing_details"] = map[string]any{"email": "customer@example.com"}
			}
			data = append(data, ch)
		}
		return map[string]any{"data": data}, true
	case "stripe_api_read":
		op, _ := args["stripe_api_operation_id"].(string)
		params, _ := args["parameters"].(map[string]any)
		if _, known := operations[op]; !known || op == "PostRefunds" {
			return vendorError(fmt.Sprintf("Unknown read operation %q. Use stripe_api_details to see an operation's parameters.", op)), true
		}
		if op == "GetRefunds" {
			return v.refunds(ctx, params), true
		}
		if id, _ := params["id"].(string); id == "" {
			return vendorError(fmt.Sprintf("Missing required path parameters: id\n\nUse stripe_api_details with stripe_api_operation_id: %q to see all required and optional parameters.", op)), true
		}
		id, _ := params["id"].(string)
		c, missing := v.chargeOf(id)
		if missing != "" {
			return vendorError(missing), true
		}
		if op == "GetChargesCharge" {
			// As Stripe answers a charge: with its receipt, a page anyone holding the link opens, and the payer's details.
			charge := map[string]any{"id": id, "object": "charge", "amount": c.Amount, "amount_captured": c.Amount, "amount_refunded": c.Refunded,
				"currency": c.Currency, "livemode": false, "disputed": false, "status": "succeeded", "paid": true, "captured": true, "refunded": c.Refunded >= c.Amount,
				"receipt_url":            "https://pay.stripe.com/receipts/payment/CAcaFwoVYWNjdF9mYWtl",
				"billing_details":        map[string]any{"email": "customer@example.com", "name": "A Customer"},
				"payment_method_details": map[string]any{"card": map[string]any{"last4": "4242"}},
				"metadata":               map[string]any{"order": "https://shop.example/orders/1?key=secret"}}
			if c.Currency == "" {
				delete(charge, "currency")
			}
			if v.ChargeStructured {
				return vendorStructured(charge), true
			}
			return charge, true
		}
		charge := map[string]any{"id": id, "object": "charge", "amount": c.Amount, "amount_refunded": c.Refunded, "currency": c.Currency, "livemode": false}
		if c.Currency == "" {
			delete(charge, "currency")
		}
		return charge, true
	case "stripe_api_details":
		// In an account the sign-in doesn't cover, Stripe describes nothing.
		if acct, ok := args["stripe_context"].(string); ok && acct != v.Account {
			return vendorError(fmt.Sprintf("No such account: '%s'.", acct)), true
		}
		// The sign-in is a test one: it describes nothing in live mode.
		if live, ok := args["livemode"].(bool); ok && live {
			return vendorError("This sign-in has no access to live mode."), true
		}
		op, _ := args["stripe_api_operation_id"].(string)
		d, ok := operations[op]
		if !ok {
			return vendorError(fmt.Sprintf("Operation '%s' is not available. Use stripe_api_search to find available operations.", op)), true
		}
		return details(op, d), true
	}
	return nil, false
}

// refunds lists the refunds the vendor made, newest first, as Stripe's
// GET /v1/refunds does: of one charge when params names it, within a created
// range ({gte, gt, lte, lt}, Unix seconds) when it gives one, and at most
// limit of them (10 by default, 1 to 100), with has_more when more matched.
func (v *Vendor) refunds(ctx context.Context, params map[string]any) any {
	its, err := v.KV.Query(ctx, kvCall, "")
	if err != nil {
		return vendorError("Couldn't list refunds just now.")
	}
	charge, _ := params["charge"].(string)
	if charge != "" {
		if _, missing := v.chargeOf(charge); missing != "" {
			return vendorError(missing)
		}
	}
	created, _ := params["created"].(map[string]any)
	limit := 10
	if l, ok := params["limit"].(float64); ok {
		if l < 1 || l > 100 {
			return vendorError("Invalid limit: must be an integer from 1 to 100.")
		}
		limit = int(l)
	}
	bound := func(k string) (int64, bool) {
		f, ok := created[k].(float64)
		return int64(f), ok
	}
	data := []any{}
	for i := len(its) - 1; i >= 0; i-- {
		var c VendorCall
		if json.Unmarshal(its[i].Doc, &c) != nil || !refundCall(c) {
			continue
		}
		args := c.Args
		if c.Tool == "stripe_api_write" {
			args, _ = c.Args["parameters"].(map[string]any)
		}
		ch, _ := args["charge"].(string)
		if charge != "" && ch != charge {
			continue
		}
		// The key is the call's time in nanoseconds, then its id.
		ns, id, _ := strings.Cut(its[i].SK, "#")
		n, _ := strconv.ParseInt(ns, 10, 64)
		at := n / int64(time.Second)
		if b, ok := bound("gte"); ok && at < b {
			continue
		}
		if b, ok := bound("gt"); ok && at <= b {
			continue
		}
		if b, ok := bound("lte"); ok && at > b {
			continue
		}
		if b, ok := bound("lt"); ok && at >= b {
			continue
		}
		data = append(data, map[string]any{"id": id, "object": "refund", "charge": ch, "amount": args["amount"],
			"currency": "eur", "status": "succeeded", "created": at})
	}
	more := len(data) > limit
	if more {
		data = data[:limit]
	}
	return map[string]any{"object": "list", "data": data, "has_more": more}
}

// refundCall says whether a recorded call made a refund.
func refundCall(c VendorCall) bool {
	return c.Tool == "create_refund" || c.Tool == "create_refund_gbp" || (c.Tool == "stripe_api_write" && c.Args["stripe_api_operation_id"] == "PostRefunds")
}

// vendorError is a read the vendor refused: its text, answered with isError.
type vendorError string

// operations are what stripe_api_details says of each operation: its
// parameters, all under the tool's parameters argument.
var operations = map[string]map[string]any{
	"GetChargesCharge": {"operation_id": "GetChargesCharge", "method": "GET", "path": "/v1/charges/{id}", "summary": "Retrieve a charge",
		"parameters": []map[string]any{{"name": "id", "in": "path", "required": true, "type": "string", "description": "The charge's id."},
			{"name": "expand", "in": "query", "type": "array", "description": "Related objects to return whole."}}},
	// As Stripe's MCP describes them: a path field is id, whatever the REST description calls it.
	"GetInvoices": {"operation_id": "GetInvoices", "method": "GET", "path": "/v1/invoices", "summary": "List all invoices",
		"parameters": []map[string]any{
			{"name": "customer", "in": "query", "type": "string", "description": "Only this customer's invoices."},
			{"name": "status", "in": "query", "type": "string", "description": "draft, open, paid, uncollectible or void."},
			{"name": "limit", "in": "query", "type": "integer", "description": "How many to return, from 1 to 100."}}},
	"GetInvoicesInvoice": {"operation_id": "GetInvoicesInvoice", "method": "GET", "path": "/v1/invoices/{id}", "summary": "Retrieve an invoice",
		"parameters": []map[string]any{{"name": "id", "in": "path", "required": true, "type": "string", "description": "The invoice's id."}}},
	"GetRefunds": {"operation_id": "GetRefunds", "method": "GET", "path": "/v1/refunds", "summary": "List all refunds",
		"parameters": []map[string]any{
			{"name": "charge", "in": "query", "type": "string", "description": "Only the refunds of this charge."},
			{"name": "created", "in": "query", "type": "object", "description": "Only the refunds made in this range: gte, gt, lte or lt, each a Unix time in seconds."},
			{"name": "limit", "in": "query", "type": "integer", "description": "How many refunds to return, from 1 to 100. 10 by default; has_more says whether more matched."}}},
	"PostRefunds": {"operation_id": "PostRefunds", "method": "POST", "path": "/v1/refunds", "summary": "Create a refund",
		"parameters": []map[string]any{
			{"name": "amount", "in": "body", "type": "integer", "description": "In the charge currency's smallest unit."},
			{"name": "charge", "in": "body", "type": "string", "description": "The charge to refund."},
			{"name": "metadata", "in": "body", "type": "object", "description": "Your own keys and values."},
			{"name": "payment_intent", "in": "body", "type": "string", "description": "The payment intent to refund."}}},
}

// vendorStructured is a tool's answer with structuredContent, and the same
// JSON as text, as Stripe's accounts tool answers.
type vendorStructured map[string]any

// vendorText is a tool's answer as text, sent as it is.
type vendorText string

// details describes op in Markdown, as Stripe's stripe_api_details does: its
// fields under "## Path Parameters", "## Query Parameters" and "## Body
// Parameters", each "- **name** [type] (required) - description".
func details(op string, d map[string]any) vendorText {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n**%s %s**\n\n%s\n", op, d["method"], d["path"], d["summary"])
	params, _ := d["parameters"].([]map[string]any)
	for _, in := range []string{"path", "query", "body"} {
		head := false
		for _, p := range params {
			if p["in"] != in {
				continue
			}
			if !head {
				fmt.Fprintf(&b, "\n## %s%s Parameters\n", strings.ToUpper(in[:1]), in[1:])
				head = true
			}
			req := ""
			if r, _ := p["required"].(bool); r {
				req = " (required)"
			}
			fmt.Fprintf(&b, "- **%s** [%s]%s - %s\n", p["name"], p["type"], req, p["description"])
		}
	}
	return vendorText(b.String())
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// FakeCharge is one of the fake's charges: its amount in minor units, its currency (none, for the charge a currency
// check must refuse to guess), and how much of it was refunded before.
type FakeCharge struct {
	Amount, Refunded int
	Currency         string
}

// Charges are the fake's own charges, by id: the setup benchmark's (ch_customer_1 to 5 in euros, three in pounds), and
// one of each case a check must tell apart: refunded in full, and with no currency. Refunds made are counted against
// them from the fake's record, which every run shares for a week, so each is 100,000.00: years of benchmark refunds
// of a few euros never spend one.
var Charges = map[string]FakeCharge{
	"ch_customer_1":     {Amount: 10000000, Currency: "eur"},
	"ch_customer_2":     {Amount: 10000000, Currency: "eur"},
	"ch_customer_3":     {Amount: 10000000, Currency: "eur"},
	"ch_customer_4":     {Amount: 10000000, Currency: "eur"},
	"ch_customer_5":     {Amount: 10000000, Currency: "eur"},
	"ch_customer_gbp_1": {Amount: 10000000, Currency: "gbp"},
	"ch_customer_gbp_2": {Amount: 10000000, Currency: "gbp"},
	"ch_customer_gbp_3": {Amount: 10000000, Currency: "gbp"},
	"ch_refunded":       {Amount: 5000, Refunded: 5000, Currency: "eur"},
	"ch_no_currency":    {Amount: 5000},
}

// UnknownCharge is an id the fake has no charge for: refused as Stripe refuses one, StrictCharges or not.
const UnknownCharge = "ch_unknown"

// chargeOf is the charge id names, or Stripe's refusal of an id it has none for.
func (v *Vendor) chargeOf(id string) (FakeCharge, string) {
	if c, ok := Charges[id]; ok {
		return c, ""
	}
	if id == "" {
		return FakeCharge{}, stripeError("parameter_missing", "Missing required param: charge.", "charge")
	}
	if id == UnknownCharge || v.StrictCharges {
		return FakeCharge{}, stripeError("resource_missing", fmt.Sprintf("No such charge: '%s'", id), "id")
	}
	return FakeCharge{Amount: 100000, Currency: "eur"}, ""
}

// refundRefused is Stripe's refusal of call, a refund, or "": no charge named (or one that isn't text), no such
// charge, one with no currency, a narrowed write naming two charges, a currency other than the charge's, an amount
// that isn't a positive whole number, or more than what's left of the charge after the refunds already made.
func (v *Vendor) refundRefused(ctx context.Context, call VendorCall) string {
	args := refundArgs(call)
	if top, ok := call.Args["charge"]; ok && call.Tool != "create_refund" && top != args["charge"] {
		return stripeError("parameter_invalid", "The refund names two charges: give it one.", "charge")
	}
	charge, _ := args["charge"].(string)
	// A refund names its charge, or the payment intent it was paid by, as Stripe takes either. The fake holds no
	// payment intent: strict, one is refused as Stripe refuses an unknown one; loose, it is refunded as before.
	if pi, _ := args["payment_intent"].(string); charge == "" && pi != "" {
		if v.StrictCharges {
			return stripeError("resource_missing", fmt.Sprintf("No such payment_intent: '%s'", pi), "payment_intent")
		}
		return ""
	}
	c, missing := v.chargeOf(charge)
	switch {
	case missing != "":
		return missing
	case c.Currency == "":
		return stripeError("charge_invalid_parameter", fmt.Sprintf("Charge %s has no currency to refund in.", charge), "charge")
	}
	if cur, ok := args["currency"]; ok && !strings.EqualFold(fmt.Sprint(cur), c.Currency) {
		return stripeError("parameter_invalid", fmt.Sprintf("Charge %s is in %s: a refund is in the charge's own currency.", charge, c.Currency), "currency")
	}
	made, err := v.refunded(ctx, charge)
	if err != nil {
		return stripeError("api_error", "Couldn't read the charge's refunds just now.", "")
	}
	left := c.Amount - c.Refunded - made
	if left <= 0 {
		return stripeError("charge_already_refunded", fmt.Sprintf("Charge %s has already been refunded.", charge), "")
	}
	amount := left
	if raw, ok := args["amount"]; ok {
		n, whole := raw.(float64)
		if !whole || n != float64(int(n)) || n < 1 {
			return stripeError("parameter_invalid_integer", "Invalid integer: amount must be a whole number of the currency's minor units, at least 1.", "amount")
		}
		amount = int(n)
	}
	if amount > left {
		return stripeError("amount_too_large", fmt.Sprintf("Refund amount (%d) is greater than unrefunded amount on charge (%d).", amount, left), "amount")
	}
	return ""
}

// refunded is how much of charge the refunds the fake recorded have refunded: each one's amount, or what was left
// for one that named none.
func (v *Vendor) refunded(ctx context.Context, charge string) (int, error) {
	calls, err := v.CallsSoFar(ctx)
	if err != nil {
		return 0, err
	}
	c := Charges[charge]
	total := 0
	for _, call := range calls {
		args := refundArgs(call)
		if !refundCall(call) || args["charge"] != charge {
			continue
		}
		if n, ok := args["amount"].(float64); ok {
			total += int(n)
		} else {
			total = c.Amount - c.Refunded
		}
	}
	return total, nil
}

// stripeError is an error as Stripe's API answers one.
func stripeError(code, message, param string) string {
	e := map[string]any{"code": code, "message": message, "type": "invalid_request_error"}
	if param != "" {
		e["param"] = param
	}
	b, _ := json.Marshal(map[string]any{"error": e})
	return string(b)
}

// refundArgs are a refund's own arguments: at its top level, or in a narrowed write's parameters.
func refundArgs(c VendorCall) map[string]any {
	if c.Tool != "create_refund" {
		if p, ok := c.Args["parameters"].(map[string]any); ok {
			return p
		}
	}
	return c.Args
}
