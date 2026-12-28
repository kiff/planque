// Package connector is the shared boundary to an existing connection
// platform. Providers supply authentication and concrete tools; planque
// retains the owner's approval, exact-call permit and execution record.
package connector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

var ErrPermit = errors.New("the permit expired before the call could be sent")

var ErrUnavailable = errors.New("connector service is unavailable")

// CallError is ErrUnavailable with what the log needs to say which call the
// provider refused: the call (method and path, no query) and the status it
// answered, 0 for no answer. It never carries the body, the key or a query.
type CallError struct {
	Provider string
	Call     string
	Status   int
	// Message is the provider's own reason for a refusal, as Reason makes it
	// safe to show: one line, bounded, secrets redacted. Never in Error().
	Message string
}

func (e *CallError) Error() string {
	status := "no answer"
	if e.Status != 0 {
		status = strconv.Itoa(e.Status)
	}
	return ErrUnavailable.Error() + ": " + e.Provider + ": " + e.Call + ": " + status
}

func (e *CallError) Unwrap() error { return ErrUnavailable }

var ErrAccount = errors.New("the selected connection is not active for this account and app")

// ErrAccountGone is an ErrAccount whose provider says, of that very account, that it no longer has it: nothing is left there to
// disable.
var ErrAccountGone = fmt.Errorf("%w: its provider no longer has it", ErrAccount)

// ErrNotSetUp: the provider can't sign anyone in to this app here (it has no
// enabled sign-in set up for it), so it isn't offered.
var ErrNotSetUp = errors.New("this app can't be connected here yet")
var ErrDefinition = errors.New("the connector tool definition changed; approve its current definition")

// ErrChanged is ErrDefinition when the provider's current definition of an
// approved tool was read and differs from what the owner approved. Only
// this one means the tool changed: a definition that can't be read or
// checked is ErrDefinition alone, and says nothing about a change.
var ErrChanged = fmt.Errorf("%w", ErrDefinition)

// Identity is allocated by planque, never selected in a tool call.
type Identity struct {
	User    string
	Toolkit string
	// AuthConfig pins the sign-in setup whose words the owner approved.
	// Empty for grants made before this binding was recorded.
	AuthConfig string
}

type App struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	// Provider metadata for a new grant, not catalog display fields.
	AuthConfig string `json:"-"`
	AuthScheme string `json:"-"`
	// Setup says whether the provider can sign someone in to the app now
	// (SetupReady), can once the sign-in is set up on the owner's pick
	// (SetupOnDemand), or needs an operator's own developer credentials first
	// (SetupNeedsSetup).
	Setup string `json:"-"`
	// Managed says the pinned sign-in is the provider's own OAuth app, not
	// an operator's: its scopes are the provider's to narrow (Scope).
	Managed bool `json:"-"`
}

// Scoped is a sign-in that asks only for what some tools need (gap 5 of
// kiff/tafs#476): pinned instead of the app's usual one.
type Scoped struct {
	AuthConfig string
	// Scopes are what it asks for, sorted: the tools' least-privilege scopes
	// and the ones the provider always asks (a refresh, who you are).
	Scopes []string
	// Wide: it couldn't be narrowed to the tools, so it asks for the app's
	// usual access less the personal data no tool of the app needs (a date
	// of birth, addresses, phone numbers, contacts): more than the tools
	// use, said so to the owner, never the usual sign-in's personal data.
	// Also a narrowed one the provider recommended with scopes the reviewed
	// order ranks (Google's): it couldn't be checked tool by tool, and may
	// ask more than the tools need.
	Wide bool
}

// ErrUnscoped: the provider can't narrow the app's sign-in to the tools (its
// own sign-in has no scope ceiling, a tool needs a scope outside it, or the
// provider couldn't say). The caller keeps the app's usual sign-in, and says so.
var ErrUnscoped = errors.New("this app's sign-in can't be narrowed to these tools")

// ErrPersonal: the app's usual sign-in asks for personal data no tool asked
// needs, and no sign-in without it could be set up now (the account's
// set-ups for the day used, or the provider failing). Nothing is asked: the
// caller never falls back to the usual sign-in then. It wraps the cause.
var ErrPersonal = errors.New("this app's sign-in can't be set up without personal data the taf doesn't use")

// Allowance is what making a new provider sign-in costs the account: Take
// before making one (an error: none is made), GiveBack when making it failed.
type Allowance struct {
	Take     func(context.Context) error
	GiveBack func(context.Context)
}

// How an app's sign-in stands at the provider (kiff/planque#87).
const (
	// SetupReady: the project has an enabled sign-in for the app.
	SetupReady = "ready"
	// SetupOnDemand: the provider signs people in with its own credentials,
	// so the sign-in is set up the moment an owner picks the app (SetUp).
	SetupOnDemand = "on_demand"
	// SetupNeedsSetup: the app needs an operator's own developer app or
	// credentials before anyone can sign in; it's listed, and not started.
	SetupNeedsSetup = "needs_setup"
)

type Page[T any] struct {
	Items   []T    `json:"items"`
	Next    string `json:"next_cursor,omitempty"`
	Skipped int    `json:"skipped,omitempty"`
	// Partial: the read stopped at its bound with pages left, so an app
	// that wasn't seen isn't absent.
	Partial bool `json:"partial,omitempty"`
}

// Tool is one concrete, versioned upstream action. Platform meta-executors
// cannot become granted business tools.
type Tool struct {
	Slug        string          `json:"slug"`
	Toolkit     string          `json:"toolkit"`
	Version     string          `json:"version"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
	// ReadOnly is KIFF's class in every definition kept or shown (planque's markReads), and the provider's tag before that.
	ReadOnly bool `json:"read_only"`
	// Tagged is the provider's own read-only tag as it sent it, whatever KIFF classes the tool. Absent from a definition kept
	// before it stood by itself.
	Tagged bool     `json:"tagged_read_only,omitempty"`
	Scopes []string `json:"scopes,omitempty"`
	// Output is what a call returns, as the provider describes it, read
	// for the catalog only: never kept with a grant's signed definitions.
	Output json.RawMessage `json:"-"`
	// Kept names what of the definition stands outside the record that holds the tool; nil when it's whole.
	Kept *Kept `json:"kept,omitempty"`
}

// Kept is, for each part of a tool's definition that an account keeps once beside its records, the SHA-256 of its bytes, in
// hex. The part itself is then empty. The names stand on their own tool, so none can come to stand for another's.
type Kept struct {
	Description       string `json:"description,omitempty"`
	InputSchema       string `json:"input_schema,omitempty"`
	VendorInputSchema string `json:"vendor_input_schema,omitempty"`
}

// UnreadOutput stands for a response schema the provider sent that couldn't
// be kept (too big, or not JSON): KIFF holds a tool that lists it, and it
// names no fields a call returns.
var UnreadOutput = json.RawMessage(`"unread"`)

var slug = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,255}$`)
var version = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// Covered says whether granted, the scopes a sign-in was granted, lets t
// run: t lists the scopes any one of which lets it run, as the vendor's API
// does for each method, and a scope covers its read-only form (Google's
// ".readonly", Shopify's "read_" for the same name after "write_": Shopify
// reports only the write scope it implies a read for, and Pipedrive's
// ":read" for the same name before ":full"). Unknown
// either way (no scopes granted known, none listed for t), or the two
// written in different forms (a URL against a short name), is covered:
// the vendor then decides at the call, as before.
func (t Tool) Covered(granted []string) bool {
	if len(granted) == 0 || len(t.Scopes) == 0 || urlForm(granted[0]) != urlForm(t.Scopes[0]) {
		return true
	}
	if all, ok := fullAccessScope[strings.ToLower(t.Toolkit)]; ok && slices.Contains(granted, all) {
		return true
	}
	for _, need := range t.Scopes {
		if slices.Contains(granted, need) || strings.HasSuffix(need, ".readonly") && slices.Contains(granted, strings.TrimSuffix(need, ".readonly")) {
			return true
		}
		if name, ok := strings.CutPrefix(need, "read_"); ok && writeImpliesRead[strings.ToLower(t.Toolkit)] && slices.Contains(granted, "write_"+name) {
			return true
		}
		if name, ok := strings.CutSuffix(need, ":read"); ok && fullImpliesRead[strings.ToLower(t.Toolkit)] && slices.Contains(granted, name+":full") {
			return true
		}
		if name, ok := strings.CutSuffix(need, ":add"); ok && fullImpliesAdd[strings.ToLower(t.Toolkit)] && slices.Contains(granted, name+":full") {
			return true
		}
	}
	return false
}

// writeImpliesRead lists the toolkits whose vendor reports only the write
// scope when it grants the read one too (Shopify's write_orders covers
// read_orders). A vendor is added here once its own docs say so, never by
// guess: elsewhere a write scope grants no read.
var writeImpliesRead = map[string]bool{"shopify": true}

// fullImpliesRead lists the toolkits whose vendor names a scope "<name>:read"
// for what a tool needs and "<name>:full" for a sign-in that may also change
// it, a full scope including the read (Pipedrive's "deals:full" lets
// "deals:read" tools run). The provider lists a tool like "get all deals" with
// "deals:read" alone, so without this a full sign-in left it out as "only
// partly signed in". A vendor is added here once its own docs say so, never by
// guess: elsewhere a full scope covers no read it isn't listed for.
var fullImpliesRead = map[string]bool{"pipedrive": true}

// fullImpliesAdd lists the toolkits whose provider names "<name>:add" for the
// scope a tool that only creates needs ("Add a deal" lists "deals:add"), while
// the vendor's own sign-in grants "<name>:full", whose description includes
// creating (Pipedrive: "deals:full ... Create, read, update and delete deals").
// Pipedrive's own scope list has no "deals:add", so without this a sign-in
// granted "Deals: Full access" left "Add a deal" out as "only partly signed in".
// A vendor is added here once its own docs say so, never by guess.
var fullImpliesAdd = map[string]bool{"pipedrive": true}

// fullAccessScope lists the toolkits whose vendor grants a sign-in every
// endpoint under one scope name, and that name. Calendly's sign-ins made
// before its scoped permissions report "default" and "retain full access to
// available endpoints" (developer.calendly.com, Authorization Scopes, Backward
// Compatibility; its scope catalog has no scope named default). The provider
// lists each Calendly tool with its new scope (List scheduled events:
// scheduled_events:read), so without this a default sign-in left booked
// meetings out as "only partly signed in" (a phone test on 21 Nov 2026). A
// vendor is added here once its own docs say so, never by guess.
var fullAccessScope = map[string]string{"calendly": "default"}

// urlForm says a scope is written as a URL (https://…/auth/drive) rather
// than a short name (drive.readonly).
func urlForm(scope string) bool { return strings.Contains(scope, "://") }

func (t Tool) Validate() error {
	if !slug.MatchString(t.Slug) || !slug.MatchString(t.Toolkit) || !version.MatchString(t.Version) || strings.EqualFold(t.Version, "latest") || len(t.Name) == 0 || !json.Valid(t.InputSchema) {
		return ErrDefinition
	}
	if strings.HasPrefix(strings.ToUpper(t.Slug), "COMPOSIO_") || strings.EqualFold(t.Toolkit, "composio") {
		return ErrDefinition
	}
	var schema struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(t.InputSchema, &schema) != nil || schema.Type != "object" {
		return ErrDefinition
	}
	return nil
}

// Alias fits a gateway tool name regardless of a provider's naming limits.
func (t Tool) Alias() string {
	sum := sha256.Sum256([]byte(t.Toolkit + "\n" + t.Slug))
	return "connector_" + hex.EncodeToString(sum[:16])
}

// Search is what a search by words found: the tools, and each tool's app as
// it stands, so the caller can say which app is set up, on demand or needs
// setting up before anything is connected.
type Search struct {
	Tools   []Tool         `json:"tools"`
	Apps    map[string]App `json:"apps"`
	Next    string         `json:"next_cursor,omitempty"`
	Skipped int            `json:"skipped,omitempty"`
	// More is how many tools matched and aren't in Tools: naming apps finds them.
	More int `json:"more,omitempty"`
}

type Account struct {
	ID      string `json:"id"`
	User    string `json:"user_id"`
	Toolkit string `json:"toolkit"`
	Status  string `json:"status"`
	// Name is the vendor account's name as the provider shows it (a
	// business's name), one safe line; empty when it shows none.
	Name string `json:"name,omitempty"`
	// Scopes are the scopes the vendor granted the sign-in, when the
	// provider reports them: a person may grant fewer than were asked.
	// Empty is unknown.
	Scopes []string `json:"scopes,omitempty"`
}

func (a Account) Matches(id Identity) bool {
	return a.ID != "" && a.User == id.User && a.Toolkit == id.Toolkit && a.Status == "ACTIVE"
}

type Authorization struct {
	Session string
	Account string
	URL     string
}

// Revocation distinguishes disabling access from completing upstream
// revocation, which connection platforms may finish asynchronously.
type Revocation struct {
	Disabled bool   `json:"disabled"`
	Pending  bool   `json:"pending"`
	Job      string `json:"job,omitempty"`
	// Gone: the provider no longer had the account, so this call disabled nothing.
	Gone bool `json:"gone,omitempty"`
}

// File is a file a tool answered: its own name, its type read from its bytes, and the bytes. It goes to the agent that
// asked, and planque keeps none of it.
type File struct {
	Name  string
	Type  string
	Bytes []byte
}

type Result struct {
	Data json.RawMessage
	// File is the one file the call answered, fetched by planque: its link is in Data no more.
	File *File
	// Withheld is an answer whose file's link couldn't be taken out of it, so it isn't passed on.
	Withheld bool
	// Refused is a provider error. It never establishes that no effect occurred.
	Refused bool
	Unknown bool
	// Why a call was refused or left unknown, as Reason makes it safe to show,
	// and who said it: the vendor's own answer passed on by the provider
	// (ByVendor), or the provider, with its HTTP status when it gave one.
	Reason   string
	ByVendor bool
	Status   int
	// SaidStatus and Code are the vendor's own status and error code, where its refusal gives them (SaysNo): they're told, and
	// nothing is decided by them.
	SaidStatus int
	Code       string
	// AccountName is the account's name as the provider read it before the
	// call (Account.Name).
	AccountName string
}

// maxReason bounds a reason: one line the owner reads, never a payload.
const maxReason = 300

// secretShapes are what a reason must never carry, whatever the vendor
// echoed: vendor keys, bearer tokens, webhook secrets and JWTs, and the
// shapes of the usual key and token formats with a fixed prefix (chat
// workspace tokens, code-host tokens, cloud access key ids, mail-service
// keys, store admin tokens).
var secretShapes = regexp.MustCompile(`(?i)\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]+|\bwhsec_[A-Za-z0-9]+|\bbearer\s+[A-Za-z0-9._~+/=-]+|\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+` +
	`|\bxox[abposr]-[A-Za-z0-9-]{10,}|\bgh[pousr]_[A-Za-z0-9]{20,}|\bgithub_pat_[A-Za-z0-9_]{20,}|\bglpat-[A-Za-z0-9_-]{20,}` +
	`|\b(?:AKIA|ASIA)[0-9A-Z]{16}\b|\bSG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,}|\bkey-[a-f0-9]{32}\b|\bshp(?:at|ca|pa|ss)_[A-Fa-f0-9]{32}\b`)

// labelledSecret is a key a vendor quoted after naming it ("api_key=…",
// "Invalid token 'abc…'"), in any format: planque never holds a person's
// own key for an app, so it can't name that key to Reason, and a vendor that
// echoes it would otherwise pass it to the taf and the owner. The label stays;
// a value shorter than 16 characters is left (words, not keys).
var labelledSecret = regexp.MustCompile(`(?i)(\b(?:api[_ -]?key|apikey|access[_ -]?token|refresh[_ -]?token|token|client[_ -]?secret|secret|password|passwd|key)\b(?:\s+(?:provided|given|is|was|used))?\s*[:=]?\s*['"]?)[A-Za-z0-9._~+/=-]{16,}`)

// Reason is a provider's or vendor's error made safe to show the owner and
// the taf: its message when the error is JSON ({"message"}, {"error":
// {"message"}}, {"error": "…"} or a string), one line, control characters
// gone, secrets in secretShapes and any of secrets redacted, at most
// maxReason characters. Empty when there's nothing to say.
func Reason(raw []byte, secrets ...string) string {
	text := strings.TrimSpace(string(raw))
	var v any
	if json.Unmarshal(raw, &v) == nil {
		text = messageOf(v)
	}
	for _, s := range secrets {
		if s = strings.TrimSpace(s); s != "" {
			text = strings.ReplaceAll(text, s, "[redacted]")
		}
	}
	text = secretShapes.ReplaceAllString(text, "[redacted]")
	text = labelledSecret.ReplaceAllString(text, "${1}[redacted]")
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(text); len(r) > maxReason {
		text = string(r[:maxReason-1]) + "…"
	}
	return text
}

// errorCode is the shape of an app's own error code ("FAILED_PRECONDITION", "ErrorAccessDenied", "resource_missing"): one
// word, never a sentence, which could quote what the call was about.
var errorCode = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{1,63}$`)

// SaysNo is the HTTP status and the error code that an app's refusal gives of itself, in JSON, or 0 and "" where it gives
// none that reads as one: {"error":{"code":"ErrorAccessDenied"}}, {"error":{"code":400,"status":"FAILED_PRECONDITION"}},
// {"error":"channel_not_found"}, {"status_code":403}. What stands in no such place is never guessed from the words, and a
// code that holds one of secrets, or has a secret's shape, is none.
func SaysNo(raw []byte, secrets ...string) (status int, code string) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return 0, ""
	}
	status, code = saysNo(v, 0)
	if secretShapes.MatchString(code) || slices.ContainsFunc(secrets, func(s string) bool {
		s = strings.TrimSpace(s)
		return s != "" && strings.Contains(code, s)
	}) {
		code = ""
	}
	return status, code
}

// saysNo reads v, an error or what holds one, the inner one first: an app's code stands in it, and what a service that
// passes it on adds of its own stands around it.
func saysNo(v any, depth int) (status int, code string) {
	if depth > 4 {
		return 0, ""
	}
	switch x := v.(type) {
	case string:
		var in map[string]any
		if json.Unmarshal([]byte(x), &in) == nil {
			return saysNo(in, depth+1) // an error passed on as text
		}
		if errorCode.MatchString(x) {
			return 0, x
		}
	case []any:
		if len(x) > 0 {
			return saysNo(x[0], depth+1)
		}
	case map[string]any:
		for _, k := range []string{"error", "errors"} {
			if in, ok := x[k]; ok {
				status, code = saysNo(in, depth+1)
				break
			}
		}
		// A record's status or type is no error's, so only an error's own are read: in an object that isn't the answer itself.
		for _, k := range []string{"code", "status", "status_code", "type"} {
			if depth == 0 && (k == "status" || k == "type") {
				continue
			}
			switch y := x[k].(type) {
			case float64:
				if n := int(y); status == 0 && y == float64(n) && n >= 400 && n <= 599 {
					status = n
				}
			case string:
				if code == "" && errorCode.MatchString(y) {
					code = y
				}
			}
		}
	}
	return status, code
}

func messageOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		for _, k := range []string{"message", "error", "detail", "error_description"} {
			if m := messageOf(x[k]); m != "" {
				return m
			}
		}
	}
	return ""
}

// Platform describes the operator-configured service, never a caller URL.
type Platform struct {
	Name string
	URL  string
}

// Ahead is a provider whose lists behind every page of apps can be read before anybody asks, on planque's own schedule.
// newApps are the ones the provider lists for the first time.
type Ahead interface {
	ReadAhead(ctx context.Context) (newApps []string, err error)
}

// Provider exposes concrete actions. Execute must check its final guard after
// preflight, immediately before sending, and never retry an uncertain write.
type Provider interface {
	Platform() Platform
	// Catalog with no search lists the apps with a sign-in set up; with one,
	// every app matching it, each saying how it can be set up (App.Setup).
	Catalog(context.Context, string, string) (Page[App], error)
	App(context.Context, string) (App, error)
	// SetUp sets up the sign-in for an app the provider can sign people in
	// to with its own credentials (SetupOnDemand), once, and returns the app
	// ready, with the sign-in to pin. It never takes a credential.
	SetUp(context.Context, string) (App, error)
	Authorize(context.Context, Identity, string, string) (Authorization, error)
	Account(context.Context, string) (Account, error)
	Tools(context.Context, string, string) (Page[Tool], error)
	// ToolsNamed are the app's tools with these slugs, at most a page of
	// them, read in one request: an app can list many hundred.
	ToolsNamed(context.Context, string, []string) (Page[Tool], error)
	// Search finds tools across apps by words (kiff/planque#87): the
	// provider's own text search over names and descriptions, narrowed to
	// the apps named when any are, with each tool's app as it stands.
	Search(context.Context, string, []string, string) (Search, error)
	Tool(context.Context, string, string) (Tool, error)
	Execute(context.Context, Identity, string, Tool, json.RawMessage, func() bool) (Result, error)
	Revoke(context.Context, Identity, string) (Revocation, error)
	// Scope finds the narrowest sign-in to app's provider-managed sign-in
	// that covers tools (the provider's tool slugs), made once per app and
	// scope set, a new one paid from the allowance. ErrUnscoped when it can't.
	Scope(context.Context, App, []string, Allowance) (Scoped, error)
}
