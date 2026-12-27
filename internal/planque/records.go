package planque

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/rest"
	"github.com/kiff/planque/internal/store"
)

// Enrolment is a KIFF account set up to connect tools: its connector key.
// Items written before kiff/planque#12 also hold a phone's key
// (device_key); it is ignored.
type Enrolment struct {
	Tenant     string    `json:"tenant"`
	Connector  []byte    `json:"connector"` // the KIFF connector key, sealed
	EnrolledAt time.Time `json:"enrolled_at"`
}

// ToolRequest is one vendor tool an agent asks for, possibly narrowed.
//
// A vendor may offer one broad tool (Stripe's stripe_api_write writes to
// any endpoint). A grant narrows it: Fixed are vendor arguments planque
// always sends and the agent cannot set ("stripe_api_operation_id":
// "PostRefunds"), and Arguments are the only arguments the agent may
// set, each placed at a path in the vendor's arguments. Arguments sit at
// the top level, where KIFF's Card can govern them.
type ToolRequest struct {
	Tool string `json:"tool"`           // the vendor's tool name
	Name string `json:"name,omitempty"` // its name in KIFF and at the relay: the Card's action
	// Title is what the tool does, in the owner's words, as the asking agent
	// puts it ("Refund a payment"): the approval, KIFF's Card and the record
	// name the tool by it, never by its name (kiff/tafs#138, items 52, 53).
	Title string `json:"title,omitempty"`
	// SetupReads lets the asking agent itself read this tool, through
	// planque, once the owner approved it: for a vendor's tool that lists an
	// operation's fields, so Setup names them from the vendor, never by
	// guess (kiff/tafs#174). Only a read-only tool; the owner's text says
	// so, and every read is in the grant's record.
	SetupReads   bool                       `json:"setup_reads,omitempty"`
	AmountArg    string                     `json:"amount_argument,omitempty"`
	AmountPath   string                     `json:"amount_path,omitempty"`
	AmountFormat string                     `json:"amount_format,omitempty"`
	AmountUnit   string                     `json:"amount_unit,omitempty"`
	AmountScale  *int                       `json:"amount_scale,omitempty"`
	ReadOnly     bool                       `json:"read_only,omitempty"`
	Fixed        map[string]json.RawMessage `json:"fixed_arguments,omitempty"` // path → value
	Arguments    map[string]Argument        `json:"arguments,omitempty"`       // name → where it goes
	// ResourceArg is the string argument saying what a call acts on (a
	// payment): KIFF's Card can scope on it, and the owner's record names
	// it (kiff/tafs#167).
	ResourceArg  string `json:"resource_argument,omitempty"`
	ResourcePath string `json:"resource_path,omitempty"`
	// TextFields are an API-key write's arguments that carry words a person
	// reads (a subject, a body, a message), by their dotted path as a call
	// gives them, and only those a call can set (settable): planque's
	// own reading of the operation's schema (textFields), set as the request
	// is checked, never the asking agent's or the vendor's words. A read's is
	// none, a read being planque's own by the method (ReadOnly), never a
	// vendor's flag. tafs cloud
	// counts such a write as reaching people outside unless it's disclosed
	// (kiff/tafs gap 14): a write with none can't carry a message.
	TextFields []string `json:"text_fields,omitempty"`
	// DraftFixed is planque's own reading that an API-key create makes a
	// draft and leaves nothing to send it (draftFixed), set as the request is
	// checked, never the asking agent's: KIFF classes such a call a write.
	DraftFixed *kiff.DraftFixed `json:"draft_fixed,omitempty"`
	// DescriptionSHA256 is the reading of an API's description this tool is held to, where it was added later than its
	// connection's own (markDescription): planque's, never the asking agent's, and signed with the tool.
	DescriptionSHA256 string `json:"description_sha256,omitempty"`
	// UnitLookup is the read of this grant that says which currency a call
	// is in, so KIFF counts only calls in the Card's.
	UnitLookup *kiff.UnitLookup `json:"unit_lookup,omitempty"`
	// AmountLookup is the read of this grant that says a call's amount from
	// its resource (a dispute's), for a write the agent gives no amount to:
	// KIFF's Card counts the amount read.
	AmountLookup *kiff.UnitLookup `json:"amount_lookup,omitempty"`
	// RecipientLookup is the read of this grant that says whether a send's
	// one recipient wrote in (KIFF reads it at the call): a send the Card
	// opens then runs on its own only to someone who did.
	RecipientLookup *kiff.RecipientLookup `json:"recipient_lookup,omitempty"`
}

// Argument is one argument of a narrowed tool.
type Argument struct {
	Path        string `json:"path"` // dotted path in the vendor's arguments
	Type        string `json:"type"` // string, integer, number, boolean or array
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description,omitempty"`
	// Schema is an array argument's reviewed shape (an invoice's lines): its
	// items, each an object whose fields are all named. A call is refused if
	// it sends a field the schema doesn't name, so a field left out of it (a
	// line's discount) can't be set. Only an array argument has one.
	Schema json.RawMessage `json:"schema,omitempty"`
	// OneOf is a string argument whose value must be one the account's own
	// read gives (an invoice's IBAN among the business's bank accounts):
	// before each call planque makes that read, with the grant's key, and
	// refuses a value it doesn't list. API-key grants only.
	OneOf *OneOf `json:"one_of,omitempty"`
}

// OneOf names a read-only operation of the same grant, called with no
// arguments, and the dotted path of the values it allows in its answer
// (through any lists on the way: "organization.bank_accounts.iban").
type OneOf struct {
	Tool string `json:"tool"`
	Path string `json:"path"`
}

// Request is exactly what is asked, and what the owner signs.
type Request struct {
	Version  string `json:"v"`
	Grant    string `json:"grant"`
	Tenant   string `json:"tenant"`
	Server   string `json:"server"`
	SignInAt string `json:"sign_in_at"` // the vendor's authorization server
	Agent    string `json:"agent"`
	// AgentName is the taf's name for people, when the request gave one.
	// Left out when empty, so a grant without it keeps its digest.
	AgentName string        `json:"agent_name,omitempty"`
	Tools     []ToolRequest `json:"tools"`
	AskedBy   string        `json:"asked_by"` // the KIFF agent or key that asked
	CreatedAt string        `json:"created_at"`
	// Kind is "api_key" for a vendor reached by its REST API with a key the
	// owner gives (kiff/planque#64); empty for an MCP server with a sign-in.
	// Both, like API and Reuse, are left out when empty, so an MCP grant's
	// digest is what it always was.
	Kind string `json:"kind,omitempty"`
	// API is what an API-key grant calls: the description it was read from,
	// that description's SHA-256 (the snapshot every call uses), the server
	// and where the key goes. The owner signs all of it.
	API *APIRequest `json:"api,omitempty"`
	// Reuse names a connected grant whose sign-in (or key) this one uses:
	// approving it needs no second sign-in (kiff/planque#36).
	Reuse string `json:"reuse,omitempty"`
	// SetupReads names, by the vendor's tool name, the read-only tools a
	// catalog entry's first request (tools: [], connect first) lets Setup
	// read: the owner approves them with the sign-in, and they're connected
	// once the catalog read at sign-in shows each, read-only. Left out when
	// empty, so a request without them signs as before.
	SetupReads []string `json:"setup_reads,omitempty"`
	// Application is the exact registered app configuration approved for
	// this grant. It contains public facts and a client id, never a secret.
	Application *ApplicationApproval `json:"application,omitempty"`
	// Profile is the exact public profile the device approves. Keeping the
	// original JSON preserves the same canonical digest the phone checks.
	Profile      json.RawMessage   `json:"profile,omitempty"`
	CatalogEntry string            `json:"catalog_entry,omitempty"`
	Connector    *ConnectorRequest `json:"connector,omitempty"`
	// Browser is what a browser grant (kiff/planque#86) is limited to: its
	// sites and the currency it pays in. Left out for any other kind.
	Browser *BrowserRequest `json:"browser,omitempty"`
}

// APIRequest is the API an API-key grant calls.
type APIRequest struct {
	URL    string       `json:"url"`
	Digest string       `json:"digest"`
	Base   string       `json:"base"`
	Auth   openapi.Auth `json:"auth"`
	// Operations is the selected subset. Its names are signed together
	// with the full document digest, so selection cannot change silently.
	Operations []string         `json:"operations,omitempty"`
	SourceKind string           `json:"source_kind,omitempty"`
	VersionPin *rest.VersionPin `json:"version_header,omitempty"`
}

// Approval is the owner's signature on a grant, kept as evidence. The device
// is named by KIFF's id and person (kiff/planque#10). Approvals made before
// kiff/planque#12 by a phone enrolled with its key name that key, and are
// kept as they were recorded.
type Approval struct {
	DeviceKey   []byte `json:"device_key,omitempty"`
	DeviceID    string `json:"device_id,omitempty"`
	Subject     string `json:"subject,omitempty"`
	DeviceName  string `json:"device_name,omitempty"` // as KIFF names it, for the owner to read
	Fingerprint string `json:"fingerprint"`           // the key's fingerprint, or KIFF's device id
	Message     string `json:"message"`               // the exact text signed
	// Request is this request's own message when it was signed together
	// with another (kiff.requests.v1): Message names its SHA-256 beside the
	// other's, so a check of what was approved (KIFF's, for Setup's reads)
	// reads it here. Empty for a request signed alone.
	Request    string    `json:"request,omitempty"`
	Body       string    `json:"body"` // the request body its hash covers
	Signature  string    `json:"signature"`
	SignedAt   string    `json:"signed_at"`
	ApprovedAt time.Time `json:"approved_at"`
	// Key is which key signed, as KIFF says it (kiff/tafs#494): "device" or
	// "critical" (the approval key, behind the fingerprint); empty before
	// KIFF said. Window is the approval window a device-key signature was
	// made in, so an audit tells a tap from a fingerprint.
	Key    string `json:"key,omitempty"`
	Window string `json:"window,omitempty"`
	// Platform is the approving device's, as KIFF names it ("ios",
	// "android", "windows"…): a phone's or tablet's sign-in returns to its
	// app by a redirect, which its browser session catches; any other's by
	// an Open tafs link the person clicks (returnToApp). Empty before.
	Platform string `json:"platform,omitempty"`
	// Lang and Text are the words the owner signed with digest_v 2, and
	// their language: the receipt of what they read. Empty for a digest
	// that covers the request alone.
	Lang string `json:"lang,omitempty"`
	Text string `json:"text,omitempty"`
	// Draft is the taf's draft in KIFF whose approval this is (job_yes.go): Message is then KIFF's own request message,
	// over the version that names this connection. Empty for an approval given to planque.
	Draft string `json:"draft,omitempty"`
	// Tap says nobody signed: the person's own session opened a sign-in that gives nothing by itself (sign_in_tap.go). It
	// connects no tool, and is never taken for an approval of one.
	Tap bool `json:"tap,omitempty"`
}

// Who names who signed, for the grant's events: the person and their
// device KIFF knows, or the phone enrolled with its key.
//
// The words are for the owner, who reads a grant's last event in their app
// (#15): the device's name as KIFF gives it, never an id or a fingerprint.
// Those stay in the approval's own fields, as the evidence.
func (a Approval) Who() string {
	switch {
	case a.Tap:
		return "by a tap, in the person's own session"
	case a.DeviceName != "":
		return "on " + a.DeviceName
	case a.DeviceID != "":
		return "on a device signed in to KIFF"
	}
	return "on the enrolled phone"
}

// SameSigner says whether b was signed on the same device as a.
func (a Approval) SameSigner(b Approval) bool {
	if a.DeviceID != "" || b.DeviceID != "" {
		return a.DeviceID == b.DeviceID
	}
	return len(a.DeviceKey) > 0 && bytes.Equal(a.DeviceKey, b.DeviceKey)
}

// GrantedTool is a vendor tool as planque relays it.
type GrantedTool struct {
	ToolRequest
	// Title is the vendor's name for the tool, for people (its MCP title).
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	Connector   *connector.Tool `json:"connector,omitempty"`
	// VendorSchemaSHA256 is the canonical hash of the tool's input schema as
	// the vendor listed it when the owner approved it (kiff/planque#71): a
	// different one later pauses the grant.
	VendorSchemaSHA256 string `json:"vendor_schema_sha256,omitempty"`
	// VendorInputSchema is the vendor's own input schema, kept beside a
	// narrowed tool's InputSchema (planque's narrowed one), for where planque
	// checks the vendor's arguments themselves: the money floor (vendorSchema).
	VendorInputSchema json.RawMessage `json:"vendor_input_schema,omitempty"`
	// Kept names what of the definition stands outside the record (definitions.go).
	Kept *connector.Kept `json:"kept,omitempty"`
	// OwnCurrency is the argument a new payment says its currency in, fixed by the grant and held by KIFF (ownCurrency).
	OwnCurrency string `json:"own_currency,omitempty"`
	// OwnHold is the field of a held act (actHolds) that the grant fixes on an operation of a person's own key, told to KIFF as
	// it is for a broad tool (kiffFixed). Set when the tool is granted: KIFF takes a fixed argument only as a tool is made.
	OwnHold string `json:"own_hold,omitempty"`
	// Calls is where its calls go, as KIFF was told when the tool was made (vendorCallOf): what's sent is held against it. A
	// tool made before has none, and KIFF classes it as before.
	Calls *kiff.VendorCall `json:"calls,omitempty"`
	// FieldsChecked says planque read this narrowed write's operation and
	// found every field it names there: set at its first call once checked,
	// so a tool defined before the check (kiff/planque#61) is checked too.
	FieldsChecked bool `json:"fields_checked,omitempty"`
	// DestructiveHint is the vendor's destructiveHint for the tool when it
	// was granted, sent to KIFF with its registration (K4).
	DestructiveHint bool `json:"destructive_hint,omitempty"`
	// Method and Path are an API-key grant's operation, as the description
	// had it when the owner approved: what its reviewed row is found by
	// (describedRowOf).
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
}

// CatalogTool is one tool the vendor's server lists: its own words and
// arguments, never a value from the account.
type CatalogTool struct {
	Name string `json:"name"`
	// Slug is a managed app's tool as its provider names it
	// (GMAIL_FETCH_EMAILS): the name its guide, a search and a request's
	// uses give it. Setting tools takes it as well as Name.
	Slug        string          `json:"slug,omitempty"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	ReadOnly    bool            `json:"read_only,omitempty"` // the server's readOnlyHint
	// Kept names what of the definition stands outside the record (definitions.go).
	Kept *connector.Kept `json:"kept,omitempty"`
	// MoneyLookup: read-only at the vendor, money at KIFF (lookupOf). It may
	// be asked read-only, and its Card opens money; never as a setup read.
	MoneyLookup bool `json:"money_lookup,omitempty"`
	// Returns are the ids and links a call gives back, by their path in
	// its answer (data.id, data.spreadsheetUrl), when the vendor describes
	// its answer: what a taf keeps to use next time, rather than search.
	Returns []string `json:"returns,omitempty"`
	// RunsWith is KIFF's word (kiff.ToolClass.RunsWith): asked for with these
	// alone in its request's arguments, the tool runs without asking.
	RunsWith []string `json:"runs_with,omitempty"`
	// Method and Path are an API-key grant's operation: what a call sends.
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
}

// Event is one line of a grant's record.
type Event struct {
	At   time.Time `json:"at"`
	What string    `json:"what"`
	// Recorded is the line as it was stored, when the view shows it in the
	// owner's words instead (an event written before #16 named who signed
	// by ids). The stored record itself is never rewritten.
	Recorded string `json:"recorded,omitempty"`
}

// Grant statuses.
const (
	StatusPending   = "pending"   // waiting for the owner's signature
	StatusApproved  = "approved"  // signed; waiting for the vendor sign-in
	StatusSignedIn  = "signed_in" // token held, unused; waiting for the approving phone to confirm
	StatusConnected = "connected" // token held, tools registered in KIFF
	// StatusConnecting is never stored: it's how a grant saved connected reads
	// while its tools are still being registered in KIFF (Grant.Registering).
	StatusConnecting = "connecting"
	// StatusListed: a grant asked for with no tools (connect first): the
	// sign-in is confirmed and held, and the vendor's tools are listed in
	// its catalog. Nothing is in KIFF until the asking agent sets the
	// tools and the owner approves them.
	StatusListed       = "listed"
	StatusFailed       = "failed"       // see Reason
	StatusDisconnected = "disconnected" // token deleted, tools removed
	// StatusEnding is a disconnected grant whose tools KIFF kept (KIFFKept),
	// as the owner's list reads it: a view only, never stored, so every check
	// that refuses a disconnected grant refuses it.
	StatusEnding = "ending"
	// StatusNeedsReconnect: a connected grant whose sign-in the vendor
	// ended (it refused the refresh). Its tools stay in KIFF and its calls
	// are refused, saying so, until the owner signs in again (Reconnect).
	StatusNeedsReconnect = "needs_reconnect"
)

// Grant is one connection of a vendor account to one taf.
type Grant struct {
	ID     string `json:"id"`
	Tenant string `json:"tenant"`
	Status string `json:"status"`
	// Registering: saved connected, so the relay answers KIFF's probe, while its
	// tools are still being registered in KIFF. No reader outside planque sees it
	// connected meanwhile (view: StatusConnecting): an agent that read a tool now
	// would get KIFF's "Unknown tool". Cleared once the last tool and the profile
	// are in KIFF, or by a failure.
	Registering bool `json:"registering,omitempty"`
	// KIFFKept is the tools KIFF kept when the connection was removed
	// (endGrant): the grant is disconnected, so nothing calls through it, but
	// KIFF still lists them. The owner's list shows it as ending, and only the
	// owner's signed retry (disconnect) or the next unpair ends what's left.
	KIFFKept []string `json:"kiff_kept,omitempty"`
	// RegisterBy is when a registration under way (Registering) must have
	// finished: past it, planque was cut off mid-way (its run timed out or
	// stopped), and the sweep, or the grant's next read, undoes what was
	// registered and fails the grant, so it never reads as connecting for
	// ever. Zero once Registering ends.
	RegisterBy time.Time `json:"register_by,omitempty"`
	Request    Request   `json:"request"`
	// AskedIn is the chat that asked for it (a request's `session`, as the
	// agents runtime's runner names it): kept beside the request, never in
	// it, so it's in no request served and no digest signed. A chat's delete
	// reads it (sessionAgents) to end what that chat asked for. Cleared when
	// the grant is saved ended (saveGrant).
	AskedIn string `json:"asked_in,omitempty"`
	// Said is which of planque's sentences g's words are (saidAs): the words
	// themselves are made from the record when somebody reads them, in their
	// language, and what a person signed is kept in the approval. Empty on a
	// record from before, which kept them all: its Text says which (saying).
	Said string `json:"said,omitempty"`
	// SaidBefore is Said as it was before a sign-in's callback named its
	// account in the words: kept while it waits for its confirm, so a phone
	// that approves again with the digest it signed first is still answered (a
	// revoke and a new link, never a dead end), and put back when that sign-in
	// is revoked.
	SaidBefore string `json:"said_before,omitempty"`
	// before is that the record was read without Said (UnmarshalJSON).
	before bool
	// Text is the words in English as they were when Said was set: what the
	// version before this one shows in every language, if planque goes back.
	Text   string `json:"text"`
	Digest string `json:"digest"`
	// Proposer is the agent that proposed the tools of a grant an account
	// key asked (its taf, or the account's Setup); empty otherwise.
	Proposer string         `json:"proposer,omitempty"`
	Vendor   oauth.Metadata `json:"vendor"`
	ClientID string         `json:"client_id,omitempty"`
	Account  string         `json:"account,omitempty"` // the vendor account the token is bound to
	// AccountLive is the account's mode, where the vendor's own list of
	// the sign-in's accounts said it (Stripe's livemode), or the key does by
	// how it begins (keyLive); nil when unsaid.
	AccountLive *bool `json:"account_live,omitempty"`
	// SignedInBy is the person who signed in or gave the key, by their KIFF subject, kept as others approve what comes after.
	// A connection that uses another's has the same (signedInBy).
	SignedInBy string `json:"signed_in_by,omitempty"`
	// ReceivesAt is where the mail of the person whose sign-in it is arrives, by their own word: they gave the address, and approved
	// a tool fixed to it. SaidTheirs is one that was asked for so and waits for that approval.
	ReceivesAt string `json:"receives_at,omitempty"`
	SaidTheirs string `json:"said_theirs,omitempty"`
	// OnlyLooked: when this connection was asked for with a tool that does more than look, on a sign-in or key that's there,
	// nothing anybody had approved on that one did. Its words say so (onlyLooked).
	OnlyLooked bool `json:"only_looked,omitempty"`
	// AccountName is that account's name as the same list gives it, "" when
	// it gave none.
	AccountName string `json:"account_name,omitempty"`
	// GrantedScopes are the scope names the vendor's token answer granted, as
	// it named them (never the token): what the sign-in can do at the vendor.
	// Empty when the answer named none, which means what was asked.
	GrantedScopes []string `json:"granted_scopes,omitempty"`
	// VendorName is the vendor's name for people, as its MCP server names
	// itself (serverInfo: title, else name), once listed or connected.
	VendorName string `json:"vendor_name,omitempty"`
	// Lang is the language the owner's app asked in (its Accept-Language)
	// when it approved or opened a sign-in: the language of the pages planque
	// then shows in the browser.
	Lang string `json:"lang,omitempty"`
	// Entry is the catalog entry for the grant's app, which planque recorded
	// on a grant made before its request named it (entry.go). It's kept
	// outside the request on purpose: the request is what the owner signed,
	// and stays byte for byte as signed. A grant made since names its entry
	// in Request.CatalogEntry, signed with the rest.
	Entry    string        `json:"entry,omitempty"`
	Approval *Approval     `json:"approval,omitempty"`
	Tools    []GrantedTool `json:"tools,omitempty"`
	// SetupReadsAsk is Setup's reads asked again on the connected grant,
	// waiting for the owner's approve (setup_reads_ask.go); nil otherwise.
	SetupReadsAsk *SetupReadsAsk `json:"setup_reads_ask,omitempty"`
	// SignedIn: the owner's sign-in was confirmed on the phone and its
	// token is held, so approving new tools needs no second sign-in.
	SignedIn bool `json:"signed_in,omitempty"`
	// ChromeSitesSig is the owner's phone's signature over an extension
	// grant's sites (tafs-chrome/sites/v1 over {chrome_id, grant, sites}),
	// given with its approval. planque relays it on every step, and the
	// extension runs nothing without it.
	ChromeSitesSig string `json:"chrome_sites_sig,omitempty"`
	// ChromeScope is "full" for an extension grant the owner approved with
	// the full scope (chrome_full.go), whose ChromeSitesSig is then the
	// phone's tafs-chrome/sites/v2 signature; empty for a listed one.
	ChromeScope string `json:"chrome_scope,omitempty"`
	// ChromeSitesCarried is the Chrome whose pairing carried this grant's
	// sites when it replaced the Chrome they were signed for (kiff/tafs
	// docs/chrome.md, "Your Chrome" 1): that extension vouches for them from
	// the pairing the phone signed, and ChromeSitesSig is empty.
	ChromeSitesCarried string `json:"chrome_sites_carried,omitempty"`
	// OnDemand: the app's sign-in was set up at the provider on this
	// owner's pick (kiff/planque#87). Coach drafts such an app's writes and
	// money to ask the owner by default.
	OnDemand bool `json:"on_demand,omitempty"`
	// Reconnect: the owner approved a new sign-in for a grant the vendor
	// signed out. Confirmed, it is connected again with the same tools, in
	// KIFF as they were; until then its calls are refused, saying why.
	Reconnect bool `json:"reconnect,omitempty"`
	// FreshFrom: the new sign-in under way (Reconnect) was approved with
	// connect-fresh, so it isn't compared with the old account, which it
	// names: the provider's id of the account the signed-out connections
	// shared. Confirmed, the new sign-in connects this grant and every other
	// signed-out one on that old account.
	FreshFrom string `json:"fresh_from,omitempty"`
	// ReconnectName is the vendor account a managed app's signed-out
	// connection was on, as the provider named it: its new sign-in reconnects
	// the same grant only on that same account.
	ReconnectName string `json:"reconnect_name,omitempty"`
	// SignedOutAt is when the vendor last ended its sign-in: KIFF is told
	// of each sign-out once, by it.
	SignedOutAt time.Time `json:"signed_out_at,omitzero"`
	// SignedOutCause is planque's code for why the sign-in ended
	// (CauseRefreshRefused, CauseSharedSignInGone, CauseNoRefreshToken), kept so
	// every app words it from the cause. A grant signed out before this field
	// has none, and reads as an unknown cause.
	SignedOutCause string `json:"signed_out_cause,omitempty"`
	// HeldUntil is when a held sign-in that isn't connected (a listed
	// grant, or its tools waiting for approval) is revoked if nothing
	// connected it: planque keeps no live vendor token the taf doesn't use.
	HeldUntil time.Time `json:"held_until,omitzero"`
	// Catalog is what the vendor's MCP server listed, once signed in, for
	// a grant asked for with no tools: what the asking agent chooses from.
	Catalog []CatalogTool `json:"catalog,omitempty"`
	// CatalogRule is the served rule Catalog was filtered by
	// (servedRule): a catalog read that finds another lists the tools again,
	// so a tool planque serves since is in it.
	CatalogRule string `json:"catalog_rule,omitempty"`
	// Transport is the SHA-256 of the credential KIFF's gateway presents
	// to the relay. The credential itself is only at KIFF.
	Transport string `json:"transport,omitempty"`
	// Transports are the SHA-256s of the credentials of tools added to the
	// grant once connected: each addition registers its tools in KIFF with
	// a credential of its own, since KIFF keeps the first one's (kiff/tafs#138).
	Transports []string `json:"transports,omitempty"`
	// Connected are the tools a connected grant had when the asking agent
	// added more: set while the addition waits for the owner's approval,
	// during which those tools keep working. Approved, the grant is
	// connected with both; not approved within a day, with these alone.
	Connected        []ToolRequest   `json:"connected,omitempty"`
	ConnectedProfile json.RawMessage `json:"connected_profile,omitempty"`
	// ProfileRevision is KIFF's accepted revision, never the proposing key's
	// assertion that an approval applied.
	ProfileRevision *kiff.ProfileRevision `json:"profile_revision,omitempty"`
	Connector       *ConnectorState       `json:"connector,omitempty"`
	// ConfirmHash is the SHA-256 of the code the vendor sign-in handed to
	// the browser that completed it; the approving phone presents it to
	// confirm, by ConfirmBy.
	TriggerIDs  []string  `json:"trigger_ids,omitempty"`
	ConfirmHash string    `json:"confirm_hash,omitempty"`
	ConfirmBy   time.Time `json:"confirm_by,omitzero"`
	// BrowserRefused are the sites that refused this grant's hosted browser
	// (browser.Page.Refused), each once, with when and why: that route stops
	// there, and no call opens the site again in the hosted browser. A site's
	// own recorded permission is what clears one (not yet: none clears now).
	BrowserRefused []RefusedSite `json:"browser_refused,omitempty"`
	// Picked are the files an app that reaches only picked files may act on
	// (appconfig.Picked): those the owner picked in the vendor's picker and
	// the approving device signed. Every call names one, or it isn't sent.
	Picked []PickedFile `json:"picked,omitempty"`
	// Picking is a pick under way: the files the picker page sent, waiting
	// for the approving device to sign them, and the one-time key the page
	// sends them with (its SHA-256, by PickBy).
	Picking *Picking `json:"picking,omitempty"`
	// SitesChange is a new site list the owner asked for on their phone for a
	// connected browser grant, waiting for their signature (sites_change.go).
	// The grant's own sites stay in force until it's signed, and it lapses
	// unsigned at By.
	SitesChange *SitesChange `json:"sites_change,omitempty"`
	// SitesApproval is the owner's signature on the grant's last site change
	// (approveSites), with the words they read: its receipt. Approval stays
	// the grant's own, whose body holds the KIFF profile digests a later
	// apply of the profile, and Setup's reads, are checked against.
	SitesApproval *Approval `json:"sites_approval,omitempty"`
	// SignInsAfter is when the owner last cancelled a sign-in (cancelSignIn):
	// a sign-in link issued before it is refused when the vendor sends the
	// owner back, so a page finished after Cancel connects nothing.
	SignInsAfter time.Time `json:"sign_ins_after,omitzero"`
	Audience     string    `json:"audience"`
	Reason       string    `json:"reason,omitempty"`
	// Paused: a tool the owner approved changed at the vendor; nothing is
	// sent on the grant until the owner approves the tools again.
	Paused *Pause `json:"paused,omitempty"`
	// DefinitionsReadAt is when a direct MCP server's tools were last read
	// to notice a change (checkDefinitions).
	DefinitionsReadAt time.Time `json:"definitions_read_at,omitzero"`
	Events            []Event   `json:"events"`
	// TokenOf is the grant whose sign-in (or key) this one uses, for a grant
	// asked for with reuse: its token is that grant's, never a copy, so a
	// refresh happens once for both. Cleared when that sign-in is gone.
	TokenOf string `json:"token_of,omitempty"`
	// Telegram is the bot a Telegram grant's token is, and its webhook.
	Telegram *TelegramBot `json:"telegram,omitempty"`
	// Declared: its tools are in KIFF before its key or its approval, so a
	// Card can be drafted over them and signed with that, but nothing
	// is usable: the relay refuses every call until the grant is connected.
	// Its Tools and Transport are what was registered.
	Declared bool `json:"declared,omitempty"`
	// JobYeses are the drafts whose approval connected this grant, or tools of it: each does so once.
	JobYeses []string `json:"job_yeses,omitempty"`
	// Pending are a connected grant's added tools, declared in KIFF while the
	// addition waits for the owner's approval, so the taf's Card can be
	// drafted over them and signed with that approval (tools_and_cards). The
	// relay lists them and refuses every call of them until approved; with
	// the approval they join Tools, their registration and PendingTransport
	// unchanged. The addition ending unapproved takes them out of KIFF.
	Pending          []GrantedTool `json:"pending,omitempty"`
	PendingTransport string        `json:"pending_transport,omitempty"`
	// Renewal is a new sign-in the owner approved for a connected grant
	// (gap 13 of kiff/tafs#476): its tools keep working with the sign-in in
	// use until the approving device confirms the new one, which then
	// replaces it. Not finished by its By, it's dropped.
	Renewal *Renewal `json:"renewal,omitempty"`
	ver     int64
	// dueAt is the deadline g's index entry was written for, when g was
	// loaded or last saved; zero when unknown or none.
	dueAt time.Time
	// stage is what g's last load or save wrote (stageOf), so a save that
	// moves it logs one "grant step" line; not stored.
	stage string
	// closed are the sites g listed that planque's browser never opens (closedSites), as loaded or last saved; not stored.
	closed []string
	// keptFor is how many other live grants kept this one's sign-in when it
	// was disconnected; not stored.
	keptFor int
	// revokedShared: this grant was the last on a sign-in it reused, and
	// its disconnect or expiry revoked that sign-in; not stored.
	revokedShared bool
	// inside: the record this was read from holds a definition itself, as those from before each was kept once do. beside are
	// the names of those that were found beside it, which a save needn't write again.
	inside bool
	beside map[string]bool
}

// Renewal is a connected grant's new sign-in under way: who approved it, the
// client it signs in with, the account it came back in, and by when it must
// come back, then be confirmed (By). Its token, once the vendor gave it, is
// held apart from the one in use (skRenewal) until it's confirmed.
type Renewal struct {
	Approval Approval `json:"approval"`
	ClientID string   `json:"client_id,omitempty"`
	Account  string   `json:"account,omitempty"`
	// ConfirmHash is the SHA-256 of the code the vendor's sign-in handed to
	// the browser that finished it: set once it came back.
	ConfirmHash string    `json:"confirm_hash,omitempty"`
	By          time.Time `json:"by"`
}

// pendingSignIn is one vendor sign-in in progress, keyed by its state.
// usedSignIn is the grant a used sign-in link was for (pkSignInUsed).
type usedSignIn struct {
	Tenant string `json:"tenant"`
	Grant  string `json:"grant"`
}

type pendingSignIn struct {
	Tenant   string    `json:"tenant"`
	Grant    string    `json:"grant"`
	Verifier []byte    `json:"verifier"` // sealed
	Expires  time.Time `json:"expires"`
}

// tokenRecord is a vendor token, sealed. Expiry is kept in the clear so
// a call knows when to refresh without opening it.
type tokenRecord struct {
	Sealed []byte    `json:"sealed"`
	Expiry time.Time `json:"expiry,omitzero"`
}

// Operation states: each permit's operation runs at most once.
const (
	OpStarted = "started" // claimed; the lease holder may send
	OpDone    = "done"    // the vendor answered; its answer is kept 24 hours
	OpNotSent = "not_sent"
	OpUnknown = "unknown" // sent, the answer was lost: never resent
)

// operation is one permit's execution, keyed by its op.
type operation struct {
	Tool      string          `json:"tool"`
	ArgsHash  string          `json:"args_sha256"`
	State     string          `json:"state"`
	StartedAt time.Time       `json:"started_at"`
	Decision  string          `json:"decision,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	// ResultUntil is when a vendor's answer in Result expires (answerTTL):
	// past it, Result keeps only the outcome.
	ResultUntil time.Time `json:"result_until,omitzero"`
	// SealedResult is a vendor's kept answer, sealed under the account and
	// this operation (sealAnswer): with full scopes it can carry IBANs,
	// balances and client records, so it's never kept readable. Result is
	// then empty, and ResultIsError says whether the answer was an error,
	// for the outcome said in its place once it's gone. Opened only on a
	// replay (recorded).
	SealedResult  []byte `json:"sealed_result,omitempty"`
	ResultIsError bool   `json:"result_is_error,omitempty"`
	// AnswerDropped says Result is the outcome alone: the answer is gone.
	AnswerDropped   bool                  `json:"answer_dropped,omitempty"`
	Profile         json.RawMessage       `json:"profile,omitempty"`
	ProfileRevision *kiff.ProfileRevision `json:"profile_revision,omitempty"`
	// Hand is what became of a step handed to the person in the owner's
	// Chrome (browse_hand), written onto that call's record when the person
	// answers, or when the taf reads it after its half hour (an expired
	// hand-over nobody reads again has no line): its outcome, the page's site, the
	// checkout's total when the hand-over was made and at Done, and what the
	// page said of the order (the page's claim, never a purchase).
	Hand *handOutcome `json:"hand,omitempty"`
}

// handOutcome is a hand-over's line in its call's record. No field value,
// no page text: only the outcome and the checkout's facts, each total with
// its own currency.
type handOutcome struct {
	Outcome        string    `json:"outcome"`
	Site           string    `json:"site,omitempty"`
	TotalAtHand    string    `json:"total_at_hand,omitempty"`
	CurrencyAtHand string    `json:"currency_at_hand,omitempty"`
	TotalAtDone    string    `json:"total_at_done,omitempty"`
	CurrencyAtDone string    `json:"currency_at_done,omitempty"`
	PageSays       string    `json:"page_says,omitempty"`
	At             time.Time `json:"at"`
}

func tenantPK(t string) string { return "TENANT#" + t }

const skEnrolment = "ENROLMENT"

func skGrant(id string) string { return "GRANT#" + id }

// skLive is a live grant's second row, a copy of its record kept for the
// reads that only want live ones (the catalog, a held sign-in): a read of
// the account's grants costs every grant it has ever held, finished ones
// included, and an account that connects and disconnects a lot holds
// hundreds (the Eval's held 960). skLiveIndexed marks an account whose
// live rows are all written.
func skLive(id string) string { return "LIVE#" + id }

const skLiveIndexed = "LIVEIDX"

// live says the grant still counts: every status but the finished ones.
func (g *Grant) live() bool    { return g.Status != StatusDisconnected && g.Status != StatusFailed }
func skToken(id string) string { return "TOKEN#" + id }

// skRenewal holds the token of a connected grant's new sign-in until it's
// confirmed (Renewal).
func skRenewal(id string) string { return "RENEWAL#" + id }
func skSnapshot(id string, n int) string {
	return fmt.Sprintf("SNAPSHOT#%s#%03d", id, n)
}
func skOp(id, op string) string    { return "OP#" + id + "#" + op }
func pkSignIn(state string) string { return "SIGNIN#" + state }

// pkSignInUsed marks a sign-in link that came back once, until the link's
// own deadline: a second visit says the sign-in already went through, or
// that the link was used, never that it's unknown (spentLink). It keys on
// the state's hash: the state itself is never kept once used.
func pkSignInUsed(state string) string {
	sum := sha256.Sum256([]byte(state))
	return "SIGNINUSED#" + hex.EncodeToString(sum[:])
}
func pkClient(issuer, redirect, name string) string {
	return "CLIENT#" + issuer + "#" + redirect + "#" + name
}
func pkSigned(hash string) string { return "SIGNED#" + hash }

var errNotFound = errors.New("not found")

func getDoc(ctx context.Context, kv store.KV, pk, sk string, v any) (store.Item, error) {
	it, ok, err := kv.Get(ctx, pk, sk)
	if err != nil {
		return it, err
	}
	if !ok {
		return it, errNotFound
	}
	return it, json.Unmarshal(it.Doc, v)
}

func putDoc(ctx context.Context, kv store.KV, it store.Item, v any, c store.Cond) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	it.Doc = b
	return kv.Put(ctx, it, c)
}

// loadGrant is a connection whole: its record, and what each of its tools is (definitions.go).
func (s *Server) loadGrant(ctx context.Context, tenant, id string) (*Grant, error) {
	g, err := s.loadRecord(ctx, tenant, id)
	if err != nil {
		return nil, err
	}
	if err := s.putBack(ctx, tenantPK(tenant), g); err != nil {
		return nil, err
	}
	return g, nil
}

// loadRecord is a connection as its record says, in one read: what its tools are is named in it, and not there. For whoever asks
// whether it lives, whose it is or which sign-in it's on. A tool of it can't be listed or called, and a save loses nothing.
func (s *Server) loadRecord(ctx context.Context, tenant, id string) (*Grant, error) {
	var g Grant
	it, err := getDoc(ctx, s.KV, tenantPK(tenant), skGrant(id), &g)
	if err != nil {
		return nil, err
	}
	g.ver = it.Ver
	g.dueAt = g.deadline()
	g.stage, g.closed = stageOf(&g), closedSites(&g)
	return &g, nil
}

// stageOf is a grant's step for its log line: its status, and a new sign-in
// under way beside a connected one (approved, then back from the vendor).
func stageOf(g *Grant) string {
	switch {
	case g.Renewal == nil:
		return g.Status
	case g.Renewal.ConfirmHash != "":
		return g.Status + "+renewal_signed_in"
	default:
		return g.Status + "+renewal_approved"
	}
}

// getsNearer says whether a grant that moves from one step to another gets nearer to being used, or signs in again: every way to
// connect one ends in such a save.
func getsNearer(from, to string) bool {
	was, renewed, _ := strings.Cut(from, "+")
	now, renewing, _ := strings.Cut(to, "+")
	return now != was && slices.Contains([]string{StatusApproved, StatusSignedIn, StatusListed, StatusConnected}, now) || renewing != "" && renewing != renewed
}

// closedSites are the sites that a connection of planque's own browser lists, or that a change of them would, and that it never
// opens (browser.HostedClosed).
func closedSites(g *Grant) (out []string) {
	if g.Request.Browser == nil || chromeGrant(g) {
		return nil
	}
	sites := g.Request.Browser.Sites
	if g.SitesChange != nil {
		sites = append(slices.Clone(sites), g.SitesChange.Sites...)
	}
	for _, site := range sites {
		if browser.HostedClosed(site) != "" {
			out = append(out, site)
		}
	}
	return out
}

// logStage writes one line when a save moved g's step: approved (a sign-in
// link made), signed_in (a vendor's sign-in came back and its token is
// held), connected (the phone confirmed), and every other move, whichever
// path made it. Ids and status names only: never a token, code or account.
func (s *Server) logStage(ctx context.Context, g *Grant) {
	now := stageOf(g)
	if now == g.stage {
		return
	}
	s.log().InfoContext(ctx, "grant step", slog.String("grant", g.ID), slog.String("from", g.stage), slog.String("to", now),
		slog.String("server", hostOf(g.Request.Server)))
	g.stage = now
}

// saveGrant writes g if nobody changed it since it was loaded. A deadline g
// had when loaded and no longer has loses its index entry once g is saved
// (a request's 7 days, once it's signed): an entry left behind would be
// harmless, since the sweep checks the grant itself, but it would wait there
// for days.
func (s *Server) saveGrant(ctx context.Context, g *Grant) error {
	if moneyAccountOf(g) != "" && getsNearer(g.stage, stageOf(g)) {
		return errMoneyAccount
	}
	// planque's own browser opens no closed site, and no connection comes to list one: neither a new one, nor by a change of its
	// sites, nor is one from before signed in or approved again with it. It can still be ended.
	closed := closedSites(g)
	for _, site := range closed {
		if !slices.Contains(g.closed, site) || getsNearer(g.stage, stageOf(g)) {
			return apiCoded{apiError{http.StatusForbidden, browser.HostedClosed(site)}, browser.CodeSiteBlocked, ""}
		}
	}
	// Nobody signs for, or comes to use, a tool that planque can't say what it is.
	if !g.whole() && getsNearer(g.stage, stageOf(g)) {
		return errNotWhole
	}
	// An ended grant keeps no chat (AskedIn), whichever door ended it (the
	// owner's Disconnect, a taf's end, a chat's delete or a superseding grant),
	// and neither does one that failed.
	if g.Status == StatusDisconnected || g.Status == StatusFailed {
		g.AskedIn = ""
	}
	c := store.Cond{Ver: &g.ver}
	if g.ver == 0 {
		c = store.Cond{NotExists: true}
	}
	if err := s.markDue(ctx, g); err != nil {
		return err
	}
	record, beside, err := s.keptOutside(ctx, g)
	if err != nil {
		return err
	}
	if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skGrant(g.ID), Ver: g.ver + 1, Live: liveKey(g)}, record, c); err != nil {
		return err
	}
	g.ver++
	g.inside, g.beside = false, beside
	g.closed = closed
	s.logStage(ctx, g)
	if err := s.keepLive(ctx, g, record); err != nil {
		return err
	}
	now := g.deadline()
	if was := g.dueAt; !was.IsZero() && (now.IsZero() || dueSK(was, g.Tenant, g.ID) != dueSK(now, g.Tenant, g.ID)) {
		_, _, _ = s.KV.Delete(ctx, pkDue, dueSK(was, g.Tenant, g.ID))
	}
	g.dueAt = now
	return nil
}

func (g *Grant) event(now time.Time, what string) {
	g.Events = append(g.Events, Event{At: now.UTC(), What: what})
}

// keepLive writes g's live row when it counts and deletes it when it's
// finished: the one place a grant is written (saveGrant) keeps the two in step.
func (s *Server) keepLive(ctx context.Context, g *Grant, record json.RawMessage) error {
	if !g.live() {
		_, _, err := s.KV.Delete(ctx, tenantPK(g.Tenant), skLive(g.ID))
		return err
	}
	return putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skLive(g.ID), Ver: g.ver}, record, store.Cond{})
}

// ensureLive writes the live rows of an account's grants made before they
// existed, once: a row already there is never overwritten (a save in between
// wrote a newer one), a finished grant gets none, and a second call finds the
// account marked and writes nothing.
func (s *Server) ensureLive(ctx context.Context, tenant string) error {
	if _, ok, err := s.KV.Get(ctx, tenantPK(tenant), skLiveIndexed); err != nil || ok {
		return err
	}
	items, err := s.KV.Query(ctx, tenantPK(tenant), "GRANT#")
	if err != nil {
		return err
	}
	for _, it := range items {
		var g Grant
		if json.Unmarshal(it.Doc, &g) != nil || !g.live() || g.ID == "" || skGrant(g.ID) != it.SK {
			continue
		}
		row := store.Item{PK: it.PK, SK: skLive(g.ID), Doc: it.Doc, Ver: it.Ver}
		if err := s.KV.Put(ctx, row, store.Cond{NotExists: true}); err != nil && !errors.Is(err, store.ErrCondition) {
			return err
		}
	}
	err = s.KV.Put(ctx, store.Item{PK: tenantPK(tenant), SK: skLiveIndexed, Doc: []byte("{}"), Ver: 1}, store.Cond{NotExists: true})
	if err != nil && !errors.Is(err, store.ErrCondition) {
		return err
	}
	return nil
}

// inList says the owner's list has g: every grant that isn't ended, one that
// failed (its card says why), and an ending one (its tools still in KIFF).
func (g *Grant) inList() bool { return g.Status != StatusDisconnected || len(g.KIFFKept) > 0 }

// liveKey is a grant record's key in the live index: its tenant while it
// counts, a key of its own (doneKey) when it's finished and still in the
// owner's list, and none once it's out of it.
func liveKey(g *Grant) string {
	switch {
	case g.live():
		return g.Tenant
	case g.inList():
		return doneKey(g.Tenant)
	}
	return ""
}

// doneKey is apart from the live grants' key, so what reads those alone
// (liveGrants) never reads a failed one.
func doneKey(tenant string) string { return "DONE#" + tenant }

// skLiveIndexedGSI marks an account whose live grant records all carry
// their live index key.
const skLiveIndexedGSI = "LIVEGSI"

// liveFromIndex are the account's live grants as the live index has them:
// one query, of live grants only, kept by DynamoDB in the same write as
// each record, so no second record is kept in step by hand. The index is
// eventually consistent: a grant saved a moment ago may be read as it was.
// An account's records from before the index are given their key once
// (indexLive), and that first read answers from the records themselves.
func (s *Server) liveFromIndex(ctx context.Context, tenant string) ([]store.Item, error) {
	if _, ok, err := s.KV.Get(ctx, tenantPK(tenant), skLiveIndexedGSI); err != nil {
		return nil, err
	} else if !ok {
		items, err := s.indexGrants(ctx, tenant)
		return slices.DeleteFunc(items, func(it store.Item) bool { return it.Live != tenant }), err
	}
	items, err := s.KV.QueryLive(ctx, tenant)
	if err != nil {
		return nil, err
	}
	out := make([]store.Item, 0, len(items))
	for _, it := range items {
		var g Grant
		if it.PK != tenantPK(tenant) || !strings.HasPrefix(it.SK, "GRANT#") || json.Unmarshal(it.Doc, &g) != nil || !g.live() {
			continue
		}
		out = append(out, it)
	}
	return out, nil
}

// skListIndexed marks an account whose grant records all carry their index
// key, the finished ones still in the owner's list included.
const skListIndexed = "LISTGSI"

// indexGrants gives each of the account's grant records its live index key,
// once: written under the version read, so a save in between (which writes
// the key itself) is never overwritten; then the account is marked. It
// answers the records of the owner's list, each with its key.
func (s *Server) indexGrants(ctx context.Context, tenant string) ([]store.Item, error) {
	items, err := s.KV.Query(ctx, tenantPK(tenant), "GRANT#")
	if err != nil {
		return nil, err
	}
	var out, unkeyed []store.Item
	for _, it := range items {
		var g Grant
		if json.Unmarshal(it.Doc, &g) != nil || !g.inList() || g.ID == "" || skGrant(g.ID) != it.SK {
			continue
		}
		g.Tenant = tenant
		was := it.Live
		if it.Live = liveKey(&g); it.Live != was {
			unkeyed = append(unkeyed, it)
		}
		out = append(out, it)
	}
	if err := store.SideBySide(len(unkeyed), func(i int) error {
		it := unkeyed[i]
		if err := s.KV.Put(ctx, it, store.Cond{Ver: &it.Ver}); err != nil && !errors.Is(err, store.ErrCondition) {
			return err
		}
		return nil
	}); err != nil {
		return nil, err
	}
	for _, sk := range []string{skLiveIndexedGSI, skListIndexed} {
		err := s.KV.Put(ctx, store.Item{PK: tenantPK(tenant), SK: sk, Doc: []byte("{}"), Ver: 1}, store.Cond{NotExists: true})
		if err != nil && !errors.Is(err, store.ErrCondition) {
			return nil, err
		}
	}
	return out, nil
}

// listRecords are the records of the owner's list (inList), in key order: a
// read of what the list shows, that stays flat as ended grants grow. The
// index says which they are, and they're read from the table itself, in one
// request, so a grant just signed never reads as it was. One asked for a
// moment ago may not be in the index yet: the next read has it. Without the
// index, the account's records are all read, the ended ones too, and it's the
// caller that leaves those out.
func (s *Server) listRecords(ctx context.Context, tenant string) ([]store.Item, error) {
	if !s.LiveIndex {
		return s.KV.Query(ctx, tenantPK(tenant), "GRANT#")
	}
	if _, ok, err := s.KV.Get(ctx, tenantPK(tenant), skListIndexed); err != nil {
		return nil, err
	} else if !ok {
		return s.indexGrants(ctx, tenant)
	}
	which := []string{tenant, doneKey(tenant)}
	found := make([][]store.Item, len(which))
	if err := store.SideBySide(len(which), func(i int) (err error) {
		found[i], err = s.KV.QueryLiveKeys(ctx, which[i])
		return err
	}); err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for _, it := range slices.Concat(found...) {
		if it.PK == tenantPK(tenant) && strings.HasPrefix(it.SK, "GRANT#") {
			keys[it.SK] = true // a grant that just failed may be under both keys
		}
	}
	return s.KV.GetAll(ctx, tenantPK(tenant), slices.Sorted(maps.Keys(keys)))
}

// liveGrants are the account's grants that still count, as their records: it
// reads only the live rows, after the account's older grants are indexed, and
// confirms each against the grant's own record. A live row can outlive its
// grant (a refresh saved after a revoke, a write that failed halfway, the
// backfill racing a save), and a disconnected grant must never read as held:
// a row whose grant is gone is deleted, one whose version disagrees is
// rewritten from the grant if it still counts and deleted if not. The live
// set is small, so this is a handful of reads, flat as finished grants grow.
func (s *Server) liveGrants(ctx context.Context, tenant string) ([]store.Item, error) {
	if s.LiveIndex {
		return s.liveFromIndex(ctx, tenant)
	}
	if err := s.ensureLive(ctx, tenant); err != nil {
		return nil, err
	}
	rows, err := s.KV.Query(ctx, tenantPK(tenant), "LIVE#")
	if err != nil {
		return nil, err
	}
	out := make([]store.Item, 0, len(rows))
	for _, row := range rows {
		id := strings.TrimPrefix(row.SK, "LIVE#")
		it, ok, err := s.KV.Get(ctx, tenantPK(tenant), skGrant(id))
		if err != nil {
			return nil, err
		}
		var g Grant
		switch {
		case !ok || json.Unmarshal(it.Doc, &g) != nil || !g.live():
			_, _, err = s.KV.Delete(ctx, row.PK, row.SK)
		case it.Ver != row.Ver:
			heal := store.Item{PK: row.PK, SK: row.SK, Doc: it.Doc, Ver: it.Ver}
			if err = s.KV.Put(ctx, heal, store.Cond{}); err == nil {
				out = append(out, heal)
			}
		default:
			out = append(out, row)
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// RefusedSite is a site that refused the hosted browser: when, and why
// (captcha, bot_check, denied or empty).
type RefusedSite struct {
	Site string    `json:"site"`
	At   time.Time `json:"at"`
	Why  string    `json:"why"`
}

// PickedFile is one file the owner picked: its id at the vendor, and its
// title as the vendor reads it to planque, never as the page said it.
type PickedFile struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Picking is a pick of files under way, for a new sign-in or a change.
type Picking struct {
	KeyHash string       `json:"key_hash,omitempty"`
	By      time.Time    `json:"by"`
	Files   []PickedFile `json:"files,omitempty"`
	// Change: the grant is already connected and the pick replaces its
	// files once signed; else it is the sign-in's own pick, signed with the
	// confirm.
	Change bool `json:"change,omitempty"`
}
