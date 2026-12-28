// Package kiff is the part of KIFF planque calls: who a key speaks for
// (KIFF's /v1/me), whether a person's device signed an approval
// (/v1/devices/verify), and the gateway's connections, where planque
// registers a vendor's tools in relay mode.
package kiff

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kiff/cloud/contract"

	"github.com/kiff/planque/internal/trace"
)

// Client calls KIFF with the caller's own key.
type Client struct {
	API     string // https://api.kiff.dev
	Gateway string // https://mcp.kiff.dev
	// ClassifySecret is the secret planque's KIFF events are signed with,
	// which also signs a classing (Classify); nil, nothing is classed.
	ClassifySecret func(context.Context) (string, error)
	// EventSecret is the secret planque's KIFF events are signed with, and its asking for an account's first key
	// (FirstConnector). A planque with a classing key alone has none.
	EventSecret func(context.Context) (string, error)
	HTTP        *http.Client
	// Test says that this planque is a test server: each of its calls to KIFF then has StackHeader. A test server asks the KIFF that
	// people use, and its refusals stand in the same log.
	Test bool
}

// StackHeader is where a test server says so to KIFF. It's a label for KIFF's log: nothing is allowed by it, and the server that
// people use sends nothing.
const StackHeader = "KIFF-Caller-Stack"

// ours says on a request to KIFF whose it is.
func (c *Client) ours(r *http.Request) {
	r.Header.Set("User-Agent", "planque")
	if c.Test {
		r.Header.Set(StackHeader, "test")
	}
}

// Me is who a key speaks for, as KIFF's API answers it.
type Me struct {
	// Subject is who the key or session is, as KIFF names them: for a
	// person's session, their user; for a key, its owner.
	Subject       string   `json:"subject,omitempty"`
	APIKey        bool     `json:"api_key"`
	TenantID      string   `json:"tenant_id"`
	AgentID       string   `json:"agent_id"`
	Roles         []string `json:"roles"`
	Capabilities  []string `json:"capabilities"`
	DeviceSession bool     `json:"device_session"`
	// DeviceID and DevicePlatform are the device a session signed in from,
	// from KIFF's own session record: "chrome" for the tafs extension's
	// view-only device. Empty for a key.
	DeviceID       string `json:"device_id,omitempty"`
	DevicePlatform string `json:"device_platform,omitempty"`
}

// ErrUnauthorized: KIFF refused the key.
var ErrUnauthorized = errors.New("KIFF did not accept the key")

// connectorAllowed are the only capabilities a connector key may hold:
// planque keeps it, so it reads, connects tools and writes the gateway's
// domain, nothing more. A capability KIFF adds later is refused until it
// is added here.
var connectorAllowed = []string{"read", "personal", "tools.connect", "domains.manage"}

// ConnectorProblem says why a key is not a connector key for tenant, or "".
func (m Me) ConnectorProblem(tenant string) string {
	switch {
	case !m.APIKey || m.DeviceSession:
		return "the connector credential must be a KIFF API key"
	case m.TenantID != tenant:
		return "the connector key is for another KIFF account"
	case m.AgentID != "":
		return "the connector key must not be an agent's key"
	case !slices.Contains(m.Capabilities, "tools.connect"):
		return "the connector key cannot connect tools"
	}
	for _, c := range m.Capabilities {
		if !slices.Contains(connectorAllowed, c) {
			return "the connector key can do more than connect tools (" + c + "); planque keeps only a connector key"
		}
	}
	return ""
}

// Me asks KIFF's API who key speaks for. email=no: planque has no use for the person's address, and KIFF would fetch it from
// its sign-in provider for each call. A KIFF that doesn't know the word answers in full.
func (c *Client) Me(ctx context.Context, key string) (Me, error) {
	var me Me
	status, err := c.do(ctx, http.MethodGet, c.API+"/v1/me?email=no", key, nil, &me)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return Me{}, ErrUnauthorized
	}
	if err != nil {
		return Me{}, err
	}
	return me, nil
}

// Verified is KIFF's answer on a device's signature.
type Verified struct {
	Valid bool `json:"valid"`
	// Why not: unknown_device, signature_invalid, not_a_member or not_allowed.
	Reason   string `json:"reason"`
	DeviceID string `json:"device_id"`
	Subject  string `json:"subject"` // the person whose device it is
	Platform string `json:"platform"`
	// Name is what the device is called, as it signed in ("tafs on iPad"):
	// what the owner reads.
	Name     string `json:"name"`
	Attested bool   `json:"attested"`
	// Key is which of the device's keys signed (kiff/tafs#494): "device",
	// the device key, or "critical", the approval key behind the person's
	// fingerprint. An older KIFF says neither, which reads as "device".
	Key string `json:"key"`
	// Ask is KIFF's answer for an ask the request named (VerifyDeviceAsk):
	// "done" when this request closed it. Anything else, with valid true, is
	// no close, and planque acts on none.
	Ask string `json:"ask,omitempty"`
	// Window is the approval window the signature named, when planque asked
	// about one: whether it is open for the device, and until when.
	Window *VerifiedWindow `json:"window,omitempty"`
}

// VerifiedWindow is KIFF's answer on an approval window (kiff/tafs#494).
type VerifiedWindow struct {
	ID      string `json:"id"`
	Open    bool   `json:"open"`
	Expires string `json:"expires,omitempty"`
}

// The keys KIFF names in Verified.Key.
const (
	KeyDevice   = "device"
	KeyCritical = "critical"
)

// VerifyDevice asks KIFF, with the account's connector key, whether its
// device deviceID signed msg (sig: base64 DER ECDSA over its SHA-256), and
// whether that device's person may do what capability names. KIFF keeps
// the devices a person approves with, so planque keeps none
// (kiff/planque#10).
//
// With window, the approval window the phone signed in (kiff/tafs#494),
// KIFF checks the id is a line of msg and says whether it is open for the
// device, restarting it when it is.
func (c *Client) VerifyDevice(ctx context.Context, connectorKey, deviceID string, msg []byte, sig, capability, window string) (Verified, error) {
	var v Verified
	body := map[string]string{"device_id": deviceID, "message": base64.StdEncoding.EncodeToString(msg), "signature": sig, "capability": capability}
	if window != "" {
		body["window"] = window
	}
	status, err := c.do(ctx, http.MethodPost, c.API+"/v1/devices/verify", connectorKey, body, &v)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return Verified{}, ErrUnauthorized
	}
	if err != nil {
		return Verified{}, err
	}
	if v.Key == "" {
		v.Key = KeyDevice
	}
	return v, nil
}

// AskSigned is a signed request that answers an ask KIFF holds (the
// phone's Kiff-Ask): the fields of planque's request message (device.Message,
// planque.request.v1), from which KIFF rebuilds it with planque's base from
// its own configuration and the tenant from the connector key, never from
// the request. Body is the body's bytes exactly as planque received them, an
// empty body's included: KIFF hashes them itself, and reads the fields the
// ask is matched on (a grant's digest, its profile's hash) from them.
type AskSigned struct {
	Method   string
	URI      string
	Body     []byte
	SignedAt string
	Ask      string
}

// VerifyDeviceAsk is VerifyDevice for a request that answers an ask: KIFF is
// sent a's fields in place of the message, so it can match the ask and
// close it, and checks the signature over the message it rebuilds.
func (c *Client) VerifyDeviceAsk(ctx context.Context, connectorKey, deviceID, sig, capability string, a AskSigned) (Verified, error) {
	var v Verified
	body := map[string]string{"device_id": deviceID, "signature": sig, "capability": capability,
		"method": a.Method, "uri": a.URI, "body": base64.StdEncoding.EncodeToString(a.Body), "signed_at": a.SignedAt, "ask": a.Ask}
	status, err := c.do(ctx, http.MethodPost, c.API+"/v1/devices/verify", connectorKey, body, &v)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return Verified{}, ErrUnauthorized
	}
	if err != nil {
		return Verified{}, err
	}
	if v.Key == "" {
		v.Key = KeyDevice
	}
	return v, nil
}

// ChromeDevice asks KIFF which of the account's devices is the tafs
// extension's view-only device holding pub, the key that extension offered
// in its pairing (POST /v1/devices/by-key). "" when none is: KIFF answers
// a device of another account, a removed one and none alike.
func (c *Client) ChromeDevice(ctx context.Context, connectorKey, pub string) (string, error) {
	var out struct {
		DeviceID string `json:"device_id"`
	}
	status, err := c.do(ctx, http.MethodPost, c.API+"/v1/devices/by-key", connectorKey, map[string]string{"pub": pub}, &out)
	switch {
	case status == http.StatusNotFound:
		return "", nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "", ErrUnauthorized
	case err != nil:
		return "", err
	}
	return out.DeviceID, nil
}

// DeletionAccepted asks KIFF whether it accepted the account's deletion by
// exactly this signed intent (POST /v1/account-deletions/status): KIFF
// checked the phone's approval key when it accepted, so planque relies on
// its answer and checks no key itself. No session goes with it: the signed
// intent is the route's credential.
func (c *Client) DeletionAccepted(ctx context.Context, intent, signature string) (bool, error) {
	var out struct {
		Error string `json:"error"`
	}
	status, err := c.do(ctx, http.MethodPost, c.API+"/v1/account-deletions/status", "", map[string]string{"intent": intent, "signature": signature}, &out)
	switch {
	case status == http.StatusOK:
		return true, nil
	case status == http.StatusForbidden || status == http.StatusUnauthorized:
		return false, nil
	case err != nil:
		return false, err
	}
	return false, fmt.Errorf("kiff: deletion status answered %d", status)
}

// SetupReads asks KIFF for the Card Setup reads a grant's setup_reads tools
// on (kiff/tafs#138), with the account's connector key and the owner's
// signed approval of the grant, which KIFF checks itself. Each read is then
// a call KIFF decides, and planque's relay sends it only with KIFF's permit.
type SetupReads struct {
	Agent string   `json:"agent"`
	Grant string   `json:"grant"`
	Tools []string `json:"tools"`
	// Reask is planque's id of Setup's reads asked again on a connected
	// grant, whose digest the approve names; empty for a first request.
	Reask    string `json:"reask,omitempty"`
	Approval struct {
		DeviceID  string `json:"device_id"`
		Message   string `json:"message"`   // the exact text the device signed
		Body      string `json:"body"`      // the approve request's body, whose SHA-256 the message names
		Signature string `json:"signature"` // base64 DER ECDSA over its SHA-256
		// Request is the approve request's own message when Message is a
		// kiff.requests.v1 one over it and another request: Message names its
		// SHA-256, and Body's is in Request.
		Request string `json:"request,omitempty"`
	} `json:"approval"`
}

// IssueSetupReads asks KIFF for Setup's read Card for req's grant.
func (c *Client) IssueSetupReads(ctx context.Context, connectorKey string, req SetupReads) error {
	_, err := c.do(ctx, http.MethodPost, c.API+"/v1/me/setup-reads", connectorKey, req, nil)
	return err
}

// SignedOut is what planque tells KIFF when a vendor ends the sign-in it
// holds for a taf's connection: the grant, the taf's agent, the vendor by
// its name for people, why (for KIFF's records; people never read it), and
// when. KIFF alerts the account's app backend, which tells the people who
// see the taf.
type SignedOut struct {
	Grant       string `json:"grant"`
	Agent       string `json:"agent"`
	Vendor      string `json:"vendor"`
	Reason      string `json:"reason"` // refresh_refused | no_refresh_token
	SignedOutAt string `json:"signed_out_at"`
}

// ConnectionSignedOut tells KIFF a vendor signed a connection out
// (POST /v1/me/connections/signed-out), with the account's connector key.
func (c *Client) ConnectionSignedOut(ctx context.Context, connectorKey string, s SignedOut) error {
	_, err := c.do(ctx, http.MethodPost, c.API+"/v1/me/connections/signed-out", connectorKey, s, nil)
	return err
}

// PictureHosts is a product page planque's browser read, as KIFF takes it
// (POST /v1/commerce/picture-hosts): the page's host and the hosts it
// loaded an image from, 1 to 10. KIFF fetches a product's picture for the
// account only from a host a live registration names, and takes the
// account from the connector key, never from the body.
type PictureHosts struct {
	PageHost   string   `json:"page_host"`
	ImageHosts []string `json:"image_hosts"`
}

// RegisterPictureHosts tells KIFF the image hosts of a product page the
// account's run has open.
func (c *Client) RegisterPictureHosts(ctx context.Context, connectorKey string, h PictureHosts) error {
	_, err := c.do(ctx, http.MethodPost, c.API+"/v1/commerce/picture-hosts", connectorKey, h, nil)
	return err
}

// Connection is a tool registered in KIFF's gateway, as planque sends it.
type Connection struct {
	Name           string `json:"name"`
	Title          string `json:"title,omitempty"` // the vendor's name for it, for people
	URL            string `json:"url"`
	Tool           string `json:"tool"`
	Description    string `json:"description,omitempty"`
	AmountArg      string `json:"amount_argument,omitempty"`
	AmountPath     string `json:"amount_path,omitempty"`
	AmountFormat   string `json:"amount_format,omitempty"`
	AmountUnit     string `json:"amount_unit,omitempty"`
	AmountScale    *int   `json:"amount_scale,omitempty"`
	IdempotencyArg string `json:"idempotency_argument"`
	// OutcomeContract says the tool's answers can carry trusted evidence that
	// a call had no effect (kiff_outcome), so KIFF releases what it counted.
	// Taken only when the tool is created.
	OutcomeContract string `json:"outcome_contract,omitempty"`
	ReadOnly        bool   `json:"read_only"`
	Mode            string `json:"mode"`
	Audience        string `json:"audience"`
	Credential      string `json:"credential"` // the relay's transport credential
	// ResourceArg names the string argument a call acts on, and UnitLookup
	// the read that says a call's currency.
	ResourceArg  string      `json:"resource_argument,omitempty"`
	ResourcePath string      `json:"resource_path,omitempty"`
	UnitLookup   *UnitLookup `json:"unit_lookup,omitempty"`
	// AmountLookup is the read that says a call's amount from its resource
	// (a dispute's): the call carries no amount, and KIFF's Card counts the
	// one read.
	AmountLookup *UnitLookup `json:"amount_lookup,omitempty"`
	// RecipientLookup is the read that says whether a send's one recipient
	// wrote in: KIFF makes it at the call, and a Card's opening answers the
	// send only to someone who did.
	RecipientLookup *RecipientLookup `json:"recipient_lookup,omitempty"`
	// FixedArgs are the arguments KIFF sends on every call and the agent
	// can't set (kiffFixed: the operation a broad tool is narrowed to). KIFF
	// classes the call by them and signs them into the permit. Left out when
	// there are none.
	FixedArgs json.RawMessage `json:"fixed_arguments,omitempty"`
	// VendorTool is the tool's own name at its vendor ("create_refund"),
	// which KIFF's held-call words name it by.
	VendorTool string `json:"vendor_tool,omitempty"`
	// App is the app the tool belongs to, as a lowercase slug ("stripe"):
	// KIFF classes its calls by that app's reviewed table (K4). Empty when
	// planque can't name it, and then it isn't sent.
	App string `json:"app,omitempty"`
	// AppName is App as its people know it ("Google Calendar"): the lines
	// somebody approves in KIFF name the app by it.
	AppName string `json:"app_name,omitempty"`
	// DestructiveHint is the vendor's own destructiveHint for the tool, as
	// its server listed it. KIFF only ever raises a tool's class on it.
	DestructiveHint bool `json:"destructive_hint,omitempty"`
	// DraftFixed is planque's reading that the tool creates a draft and
	// leaves nothing to send it, from the vendor's own description: KIFF
	// classes it a write rather than irreversible, on its own terms.
	DraftFixed *DraftFixed `json:"draft_fixed,omitempty"`
	// VendorPins are what planque sets in the vendor's own body after the
	// permit (Stripe's account, a profile's marker), so
	// KIFF signs them into the permit. Left out when there are none.
	VendorPins []Pin `json:"vendor_pins,omitempty"`
	// VendorArgs says the arguments the agent sends are the vendor's own, under
	// the vendor's names, and all that's sent beside FixedArgs: KIFF then holds a
	// call for what it sends (a guest, a folder), not for what the tool could.
	VendorArgs bool `json:"vendor_args,omitempty"`
	// Calls is where the tool's calls go at its vendor, on a person's own key or by the vendor's own server: KIFF finds the
	// reviewed row of a call by it, where the tool's name alone says too little. Taken only when the tool is created. nil where
	// planque can't say one address, and KIFF then knows nothing of the call.
	Calls *VendorCall `json:"calls,omitempty"`
	// ReachesOnly are the addresses that every message of the tool goes to, as the request's profile says it (resource.only) and its
	// person signs it: KIFF draws the Card by it, and lets a mail go within its count only where the signed profile says the same.
	// Said when the tool is registered and never after, so one registered before goes on asking.
	ReachesOnly []string `json:"reaches_only,omitempty"`
}

// VendorCall is where a tool's calls go at its vendor (contract.VendorCall).
type VendorCall = contract.VendorCall

// Update is what a relay may change on a tool it registered (PATCH): only
// the fields it owns, always all three, so the update says the whole of
// them and nothing is left unchanged by omission.
type Update struct {
	App             string `json:"app"`
	DestructiveHint bool   `json:"destructive_hint"`
	VendorPins      []Pin  `json:"vendor_pins"`
	// FixedArgs is the operation the tool is narrowed to, for a tool
	// registered before planque sent it (kiffFixed). KIFF keeps it only on a
	// tool with none, and never changes it after. Left out when there's none.
	FixedArgs json.RawMessage `json:"fixed_arguments,omitempty"`
	// AppName is Connection.AppName, for a tool registered before planque
	// said it. Left out, KIFF keeps the one it has.
	AppName string `json:"app_name,omitempty"`
	// VendorArgs is Connection.VendorArgs, for a tool registered before planque
	// said it. Left out, KIFF takes it as false.
	VendorArgs bool `json:"vendor_args,omitempty"`
}

// UpdateConnection updates a registered tool's relay-owned fields in place,
// so a grant made before KIFF read them picks them up without registering
// again (which KIFF refuses for a name already connected).
func (c *Client) UpdateConnection(ctx context.Context, key, name string, u Update) error {
	if u.VendorPins == nil {
		u.VendorPins = []Pin{}
	}
	_, err := c.do(ctx, http.MethodPatch, c.Gateway+"/v1/connections/"+url.PathEscape(name), key, u, nil)
	return err
}

// Pin is one value planque sets in the vendor's body: a dotted path to a
// string or a boolean, or a marker (the permit's op) with no value.
type Pin struct {
	Path   string `json:"path"`
	Value  any    `json:"value,omitempty"`
	Marker bool   `json:"marker,omitempty"`
}

// RecipientLookup is the read KIFF's gateway makes for a send: Tool (its
// name in KIFF), with the call's RecipientArg as Argument and Fixed's values,
// listing the mailbox's messages at Items, each one's sender at From, when
// the mailbox received it at Received, and its provider's verdict on the
// sender at Authenticated. Others are the send's other arguments that reach
// someone (cc, bcc): a call that sets any is never bound.
type RecipientLookup struct {
	RecipientArg  string            `json:"recipient_argument"`
	Others        []string          `json:"others,omitempty"`
	Tool          string            `json:"tool"`
	Argument      string            `json:"argument"`
	Fixed         map[string]string `json:"fixed,omitempty"`
	Items         string            `json:"items"`
	From          string            `json:"from"`
	Received      string            `json:"received"`
	Authenticated string            `json:"authenticated"`
}

// UnitLookup is the read KIFF's gateway makes before deciding a call: Tool
// (its name in KIFF), with the call's resource as Argument, and the unit at
// Path in its answer.
type UnitLookup struct {
	Tool     string `json:"tool"`
	Argument string `json:"argument"`
	Path     string `json:"path"`
}

// Connect registers a tool. KIFF lists planque's relay before it accepts.
func (c *Client) Connect(ctx context.Context, key string, conn Connection) error {
	_, err := c.do(ctx, http.MethodPost, c.Gateway+"/v1/connections", key, conn, nil)
	return err
}

// Connections are the names of every tool connected in KIFF's gateway for
// the key's account, by planque or not.
func (c *Client) Connections(ctx context.Context, key string) ([]string, error) {
	var out struct {
		Connections []struct {
			Name string `json:"name"`
		} `json:"connections"`
	}
	if _, err := c.do(ctx, http.MethodGet, c.Gateway+"/v1/connections", key, nil, &out); err != nil {
		return nil, err
	}
	names := make([]string, len(out.Connections))
	for i, conn := range out.Connections {
		names[i] = conn.Name
	}
	return names, nil
}

// Disconnect removes a tool. A tool already gone is not an error.
func (c *Client) Disconnect(ctx context.Context, key, name string) error {
	status, err := c.do(ctx, http.MethodDelete, c.Gateway+"/v1/connections/"+url.PathEscape(name), key, nil, nil)
	if status == http.StatusNotFound {
		return nil
	}
	return err
}

// maxAnswer is the longest answer of KIFF's that is read. An account's connected tools come whole, their schemas and all,
// and one with a dozen apps is past a megabyte.
const maxAnswer = 8 << 20

// ErrAnswerTooLong is an answer of KIFF's past maxAnswer: said as that, and never read in part.
var ErrAnswerTooLong = errors.New("kiff: an answer longer than is read")

func (c *Client) do(ctx context.Context, method, u, key string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return 0, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Accept", "application/json")
	c.ours(req)
	// The request's trace onward, a span of this call's own: ids only.
	if tp := trace.Header(ctx); tp != "" {
		req.Header.Set(trace.HeaderName, tp)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	// Where nobody reads the answer, KIFF took the call whatever became of its reply: said as failed, it would be made twice.
	if resp.StatusCode < 300 && out != nil {
		if err != nil {
			return resp.StatusCode, err
		}
		if len(b) > maxAnswer {
			return resp.StatusCode, ErrAnswerTooLong
		}
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error  string `json:"error"`
			Reason string `json:"reason"`
			Why    string `json:"why"`
		}
		_ = json.Unmarshal(b, &e)
		msg := strings.TrimSpace(e.Error)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		// A refusal says why in a short code (approval_refused: profile_not_approved);
		// without it the log can't tell an expired approval from a changed profile.
		if why := strings.TrimSpace(e.Reason); why != "" && len(why) <= 64 && !strings.ContainsAny(why, " \n\t") {
			msg += " (" + why + ")"
		}
		return resp.StatusCode, &Answered{Status: resp.StatusCode, Msg: msg, Code: strings.TrimSpace(e.Error), Why: strings.TrimSpace(e.Why)}
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

// Halt is where an agent, or the whole account, stands in KIFF: halted by
// its owner or running. HaltedAt is the latest halt's
// start, kept after a resume: a permit issued at or before it was asked
// before the halt.
type Halt struct {
	State    string     `json:"state"`
	Halted   bool       `json:"halted"`
	HaltedAt *time.Time `json:"halted_at"`
}

// HaltOf asks KIFF, with the account's connector key, where agent stands
// ("" for the account): its own halt and its account's, as one.
func (c *Client) HaltOf(ctx context.Context, key, agent string) (Halt, error) {
	u := c.API + "/v1/halt"
	if agent != "" {
		u = c.API + "/v1/agents/" + url.PathEscape(agent) + "/halt"
	}
	var h Halt
	status, err := c.do(ctx, http.MethodGet, u, key, nil, &h)
	if err != nil {
		return Halt{}, err
	}
	if status != http.StatusOK || (h.State != "running" && h.State != "halting" && h.State != "halted") {
		return Halt{}, fmt.Errorf("KIFF answered %d about the halt", status)
	}
	return h, nil
}

// DeletionState is how KIFF has an account deleted from its dashboard: its
// state (active, deleted_pending or erasing), how it was deleted ("app" for
// the phone's own deletion, never this path's), and when its grace window
// ends.
type DeletionState struct {
	State      string     `json:"state"`
	DeletedVia string     `json:"deleted_via,omitempty"`
	WindowEnds *time.Time `json:"window_ends,omitempty"`
}

// DeletionStateOf reads tenant's deletion state back from KIFF, with KIFF's
// own signed step as the bearer (GET /v1/deletion-steps/{tenant}): KIFF
// answers only for the step's own account, while the step is live.
func (c *Client) DeletionStateOf(ctx context.Context, tenant, step string) (DeletionState, error) {
	var d DeletionState
	status, err := c.do(ctx, http.MethodGet, c.API+"/v1/deletion-steps/"+url.PathEscape(tenant), step, nil, &d)
	if err != nil {
		return DeletionState{}, err
	}
	if status != http.StatusOK || d.State == "" {
		return DeletionState{}, fmt.Errorf("KIFF answered %d about the account's deletion", status)
	}
	return d, nil
}

// Answered is KIFF's answer to a call it didn't take: its status and its words.
type Answered struct {
	Status int
	Msg    string
	// Code is KIFF's error code as sent, and Why its short reason when it
	// sends one (a browser hold's credits: no_plan, credits_used_up,
	// limit_reached).
	Code string
	Why  string
}

func (e *Answered) Error() string { return fmt.Sprintf("KIFF answered %d: %s", e.Status, e.Msg) }

// Refused says KIFF turned the call down for what it asked, a 4xx that asking
// again the same way won't change: not a timeout or a rate limit.
func (e *Answered) Refused() bool {
	return e.Status >= 400 && e.Status < 500 && e.Status != 408 && e.Status != 429
}

// Switches asks KIFF, with any signed-in key, which of its operator switches
// are on (GET /v1/switches): a switch KIFF names off, or one it doesn't
// name, is off. An error means none could be read.
func (c *Client) Switches(ctx context.Context, key string) (map[string]bool, error) {
	var out struct {
		Switches map[string]bool `json:"switches"`
	}
	status, err := c.do(ctx, http.MethodGet, c.API+"/v1/switches", key, nil, &out)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK || out.Switches == nil {
		return nil, fmt.Errorf("KIFF answered %d about its switches", status)
	}
	return out.Switches, nil
}

// BrowserHold is a hosted browser session's hold on its account's credits
// (KIFF's POST /v1/browser/holds): its id, the key that alone settles it
// (answered once), and what KIFF held.
type BrowserHold struct {
	ID           string `json:"id"`
	Key          string `json:"key"`
	BoundSeconds int64  `json:"bound_seconds"`
	HeldCredits  int64  `json:"held_credits"`
}

// CreditsRefused is KIFF refusing a browser hold for the account's credits
// (402 browser_credits), with its reason: no_plan, credits_used_up or
// limit_reached.
type CreditsRefused struct{ Why string }

func (e *CreditsRefused) Error() string {
	return "the account's credits don't cover this browser session (" + e.Why + ")"
}

// HoldBrowser holds a hosted browser session's whole bound against the
// account's credits, with the account's connector key, before the session
// starts. run is the kiff/agents run the session's call was made in, as KIFF
// signed it on the call's permit, or "" for a session in no run: KIFF counts
// a run's browser seconds together and rounds them once, with its AI credits
// (the owner's rate: rounded up once per run). A refusal for credits is a
// *CreditsRefused; any other error is KIFF not answering, which the caller
// takes as no hold.
func (c *Client) HoldBrowser(ctx context.Context, connectorKey, session string, boundSeconds int64, run string) (BrowserHold, error) {
	var h BrowserHold
	body := map[string]any{"session": session, "bound_seconds": boundSeconds}
	if run != "" {
		body["run"] = run
	}
	_, err := c.do(ctx, http.MethodPost, c.API+"/v1/browser/holds", connectorKey, body, &h)
	var a *Answered
	if errors.As(err, &a) && a.Status == http.StatusPaymentRequired && a.Code == "browser_credits" {
		return BrowserHold{}, &CreditsRefused{Why: a.Why}
	}
	if err == nil && (h.ID == "" || h.Key == "") {
		return BrowserHold{}, errors.New("KIFF's browser hold came back without its id or key")
	}
	return h, err
}

// CheckBrowserHolds asks KIFF whether the account's credits cover bounds
// (this session's, then each of its sessions already waiting), net of what
// its open holds keep, before a session joins the line. Nothing is held. A
// 402 browser_credits is a *CreditsRefused with KIFF's why.
func (c *Client) CheckBrowserHolds(ctx context.Context, connectorKey string, bounds []int64) error {
	var out struct {
		OK bool `json:"ok"`
	}
	_, err := c.do(ctx, http.MethodPost, c.API+"/v1/browser/holds/check", connectorKey, map[string]any{"bounds": bounds}, &out)
	var a *Answered
	if errors.As(err, &a) && a.Status == http.StatusPaymentRequired && a.Code == "browser_credits" {
		return &CreditsRefused{Why: a.Why}
	}
	if err == nil && !out.OK {
		return errors.New("KIFF's browser check came back without ok")
	}
	return err
}

// SettleBrowserHold settles a hold at the seconds its session ran, from
// lease to close, with the hold's own key. KIFF settles a hold once: a
// second settle answers the first one's count.
func (c *Client) SettleBrowserHold(ctx context.Context, h BrowserHold, seconds int64) error {
	_, err := c.do(ctx, http.MethodPost, c.API+"/v1/browser/holds/"+url.PathEscape(h.ID)+"/settle", h.Key, map[string]any{"seconds": seconds}, nil)
	return err
}

// DraftFixed is the evidence that an API-key create makes a draft and leaves
// nothing to send it, all read from the vendor's own description (planque's
// draftFixed): its body's one switch is Field, an enum the grant fixes to
// Value ("draft"); no other boolean or enum, at any depth; no open object.
// DescriptionSHA256 is the description it was read from: a changed one
// drops it.
type DraftFixed struct {
	Field             string `json:"field"`
	Value             string `json:"value"`
	DescriptionSHA256 string `json:"description_sha256"`
}
