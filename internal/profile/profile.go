// Package profile validates KIFF's versioned connection profile contract.
// It carries vendor facts and operation measurements; KIFF renders the words
// and verifies the owner's signed approval before applying a revision.
package profile

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kiff/planque/internal/jcs"
)

// Version names this shape. A profile carries it in "v".
const Version = "kiff.profile.v1"

// MaxBytes bounds a profile's JSON.
const MaxBytes = 256 << 10

// MaxOperations bounds how many operations one profile names.
const MaxOperations = 200

// Profile is one vendor connection's profile.
type Profile struct {
	V string `json:"v"`
	// Vendor is the name people read ("Stripe", "Holded").
	Vendor string `json:"vendor" says:"the app's name, 1 to 80 characters"`
	// Transport is how the vendor is reached: "mcp" (its MCP server) or
	// "rest" (its HTTP API, by key or OAuth).
	Transport string `json:"transport" says:"rest where the connection is to an HTTP API, mcp where it's to an MCP server"`
	// Pin is the vendor version the profile was read from. An MCP server
	// can't be pinned: its pin is {"kind": "none"}.
	Pin Pin `json:"pin"`
	// Source is "catalog" (an entry merged by review) or "drafted" (Coach
	// drafted it; the owner approves it). Only a catalog profile may carry
	// no_effect (reviewed catalog only).
	Source string `json:"source"`
	// CatalogEntry names the reviewed entry and its revision
	// ("stripe@3"); required for a catalog profile.
	CatalogEntry string `json:"catalog_entry,omitempty"`
	// TestProven: planque ran one test call per write with a credential
	// proven to be test-mode (test credentials only). Without it, the first three
	// outcomes of each money write are the owner's to confirm (probation).
	TestProven bool        `json:"test_proven"`
	Operations []Operation `json:"operations"`
}

// RecordPlaceholder is what a record_url carries where the resource's id goes.
const RecordPlaceholder = "{resource}"

// Pin is how the profile is pinned to a vendor version.
type Pin struct {
	// Kind is "header" (a version header, such as Stripe-Version),
	// "base_path" ("/api/v2") or "none".
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"`
}

// Operation is one tool or endpoint the connection offers.
type Operation struct {
	// Tool is the operation's name at the gateway, as the agent calls it.
	Tool string `json:"tool" says:"the tool's name, as it stands in this request's tools"`
	// Title says what it does, in a few words ("Refund a payment").
	Title string `json:"title" says:"what it does, in a few words, 1 to 80 characters"`
	// Kind is "read" or "write".
	Kind string `json:"kind" says:"read, or write"`
	// Effect is what a write does; empty for a read.
	Effect string `json:"effect,omitempty" says:"a write's alone, and left out of a read: sends (a message or an email leaves), writes (it changes a record), none_until_approved (a draft), records_money or moves_money"`
	// Shape is "single" or "batch": descriptive, never evidence.
	Shape    string    `json:"shape,omitempty" says:"single, or batch"`
	Resource *Resource `json:"resource,omitempty" when:"what it acts on, and for a send, or a draft that's for somebody, who gets it"`
	Amount   *Amount   `json:"amount,omitempty" when:"with records_money or moves_money, and with nothing else, its amount"`
	// VerifyRead is the echo: a read after a 2xx write that gives the
	// amount the vendor used, or shows the write took effect.
	VerifyRead *VerifyRead `json:"verify_read,omitempty" when:"a read that shows the write took effect"`
	// Marker is the vendor field planque writes the operation id into.
	Marker *Marker `json:"marker,omitempty" when:"the vendor's free field that keeps the operation's id"`
	// StatusRead finds this operation without sending it again.
	StatusRead *StatusRead `json:"status_read,omitempty" when:"a read that finds the operation without sending it again"`
	NoEffect   *NoEffect   `json:"no_effect,omitempty"`
	// RequiredArguments are arguments planque requires before sending.
	RequiredArguments []string `json:"required_arguments,omitempty" when:"arguments that a call always needs" says:"an argument's name"`
	// RecordURL is where the owner looks at the vendor's record of this
	// operation's resource ("https://dashboard.stripe.com/payments/{resource}"):
	// an https address at the vendor, with the resource's id path-escaped
	// into {resource}. Reviewed catalog only: a drafted profile carries none,
	// so no link reaches the owner that no reviewer saw. KIFF shows it
	// when it asks "Did this happen?".
	RecordURL string `json:"record_url,omitempty"`
	// LabelRead is a read of the same profile that gives the resource's own
	// name (a customer's name, an invoice's number), for the words KIFF
	// asks with; it needs a resource.
	LabelRead *Read `json:"label_read,omitempty" when:"a read that gives the resource's own name"`
	// Claim marks a write as a kind of action (dispute_answer, reminder)
	// that one agent at a time makes on one object, its resource: KIFF's
	// gateway refuses a second agent's call of that kind on that object
	// while the first's is being decided, held or sent. It needs a resource.
	Claim string `json:"claim,omitempty" when:"a write that one agent at a time makes on one resource" says:"its kind of action, lowercase letters and _"`
	// AskEachCall holds every call of a write for the Card's owner, however
	// much room the Card has (KIFF's gateway asks the owner on each), and a
	// permit minted from that approval names it. For a website's checkout.
	AskEachCall bool `json:"ask_each_call,omitempty" when:"a write that its owner is asked about at every call" says:"true"`
	// CardMayBuy says of a browser's pay held so that a Card its owner signed may still let one by, up to its figure: the
	// line they approve says it (KIFF writes it), and nothing else changes.
	CardMayBuy bool `json:"card_may_buy,omitempty"`
	// ClaimRelated names a related charge the agent is shown the refunds
	// already made on: {kind: "refund", path}, its path in the read the
	// operation's amount lookup makes (a dispute's charge). It never blocks.
	ClaimRelated *ClaimRelated `json:"claim_related,omitempty" when:"a write on something whose charge may have refunds"`
	// Completes says the write's outcome comes later, as one of the app's
	// events: the run that made the call waits for it (kiff/planque#86's
	// slow tools). Only a write.
	Completes *Completes `json:"completes,omitempty" when:"a write whose outcome comes later, as one of the app's events"`
	// Case makes a refund go through KIFF's governed path: the reads that
	// give its facts, where the call names its charge, and the app event
	// that brings a refund's later state. KIFF decides on it; planque
	// carries it, renames its reads to KIFF's tool names, and brings the
	// refund events to KIFF.
	Case *Case `json:"case,omitempty"`
}

// Case is a money operation's case block: what it is, where the call names
// its charge, and the reads of the same profile that give the facts KIFF
// decides a refund on.
type Case struct {
	// Kind is "refund".
	Kind string `json:"kind"`
	// ChargeArg is the dotted path of the call's argument naming the
	// charge; the reads reference it as $args.<charge_arg>.
	ChargeArg string `json:"charge_arg"`
	// AccountRead gives the processor account the connection is on.
	AccountRead Read `json:"account_read"`
	// ChargeRead gives the charge's currency, captured amount and dispute
	// state.
	ChargeRead CaseChargeRead `json:"charge_read"`
	// RefundsRead lists the charge's refunds, everyone's.
	RefundsRead CaseRefundsRead `json:"refunds_read"`
	// RefundEvent, when set, is the app event that carries one refund's
	// state: planque brings it to KIFF as well as to the taf.
	RefundEvent *CaseRefundEvent `json:"refund_event,omitempty"`
}

// CaseChargeRead reads a charge: its currency, its captured amount, and
// either a boolean that is true while a dispute is open, or a dispute
// status with its open values.
type CaseChargeRead struct {
	Tool          string            `json:"tool"`
	Args          map[string]string `json:"args,omitempty"`
	Currency      string            `json:"currency"`
	Captured      string            `json:"captured"`
	Disputed      string            `json:"disputed,omitempty"`
	DisputeStatus string            `json:"dispute_status,omitempty"`
	DisputeOpen   []string          `json:"dispute_open,omitempty"`
}

// CaseRefundsRead lists a charge's refunds: the list, and each refund's id,
// amount, status and the marker KIFF's calls write.
type CaseRefundsRead struct {
	Tool   string            `json:"tool"`
	Args   map[string]string `json:"args,omitempty"`
	List   string            `json:"list"`
	ID     string            `json:"id"`
	Amount string            `json:"amount"`
	Status string            `json:"status"`
	Marker string            `json:"marker"`
}

// CaseRefundEvent is the app event that carries a refund: its slug, where
// the refund is in the payload, and where the refund names its charge. The
// refund's id, amount, status and marker are read from it at the refunds
// read's paths.
type CaseRefundEvent struct {
	Event  string `json:"event"`
	Object string `json:"object"`
	Charge string `json:"charge"`
}

// CaseKindRefund is the one case kind there is.
const CaseKindRefund = "refund"

// Completes is how a write that answers later is matched to the event
// that completes it: the event's slug, where the call's answer carries
// the handle (Key, a path in the result), where the event's payload
// carries the same handle (EventKey), how long a run waits (TimeoutS, 60
// seconds to 3 days), and the words the owner reads for the wait.
type Completes struct {
	Event    string `json:"event" says:"the event's slug"`
	Key      string `json:"key" says:"where the call's answer has the id to match"`
	EventKey string `json:"event_key" says:"where the event has the same id"`
	TimeoutS int    `json:"timeout_s" says:"how long to wait, 60 to 259200 seconds"`
	Words    string `json:"words" says:"what's waited for, in the owner's words, one line"`
}

// Timeout bounds a wait: at least a minute, at most three days (a bank
// settlement can take two business days), within a paused run's week.
const (
	MinTimeout = 60
	MaxTimeout = 3 * 24 * 3600
)

// Resource is what a call acts on, bound by the vendor's id.
type Resource struct {
	// Arg or Path is where the call carries the vendor's id.
	Arg  string `json:"arg,omitempty" says:"the argument that carries its id or address; or give path"`
	Path string `json:"path,omitempty" says:"its dotted path in the arguments; or give arg"`
	// Noun is what it is, singular ("channel", "payment", "page").
	Noun string `json:"noun" says:"what it is, one word: thread, invoice"`
	// Outside: for a sends operation, the recipient may be outside the
	// account's domain, a class of its own in the words. For a draft
	// (none_until_approved), what it drafts reaches people outside once the
	// owner sends it, such as a draft email or reply.
	// A pointer, so false is kept as said: a draft that stays inside says
	// outside: false and opts out of the disclosure, which a draft carries by
	// default; not said (nil) is not the same as false.
	Outside *bool `json:"outside,omitempty" says:"on a send or a draft alone: true where it can reach people outside the owner's company, else false"`
	// Only are the addresses that every message goes to, where the request
	// fixes them and leaves the agent nothing that names somebody. planque
	// alone fills it, from the request, whatever was sent (sayWhoReached),
	// so what an address is and how many there are is KIFF's contract's to say.
	Only []string `json:"only,omitempty"`
}

// Amount is where a money operation's amount is and what it means.
type Amount struct {
	// From is "argument", "path", "read" or "checkout_block" (a reviewed
	// browser's pay: the connection server's signed checkout block).
	From string `json:"from" says:"argument, path or read"`
	Arg  string `json:"arg,omitempty" says:"with argument: the argument's name"`
	Path string `json:"path,omitempty" says:"with path: its dotted path in the arguments"`
	// Read is the read that says the amount, for From "read".
	Read *Read `json:"read,omitempty" says:"with read"`
	// Format is "integer_minor" (8000 is 80.00 at scale 2) or
	// "decimal_string" ("80.00"), which KIFF converts exactly and refuses
	// with more decimals than Scale.
	Format string `json:"format" says:"integer_minor (8000 is 80.00) or decimal_string (80.00)"`
	Scale  int    `json:"scale" says:"the currency's decimals: 2 for EUR, 0 for JPY"`
	// Unit is the ISO 4217 currency, or UnitRead says where to read it.
	Unit     string `json:"unit,omitempty" says:"its ISO 4217 code: EUR"`
	UnitRead *Read  `json:"unit_read,omitempty"`
}

// Read is one read operation of the same profile and the result path it
// takes a value from.
type Read struct {
	Tool string `json:"tool" says:"a read of this profile"`
	// Args maps the read's arguments to the call's: "$args.<name>" or
	// "$result.<path>"; anything else is sent as written.
	Args map[string]string `json:"args,omitempty" says:"that read's argument: $args. and an argument of the call"`
	Path string            `json:"path" says:"the value's dotted path in the answer"`
}

// VerifyRead is the echo after a 2xx write.
type VerifyRead struct {
	Tool       string            `json:"tool" says:"a read of this profile"`
	Args       map[string]string `json:"args,omitempty" says:"that read's argument: $args. and an argument of the call"`
	AmountPath string            `json:"amount_path,omitempty" says:"where the answer has the amount; or give done_when"`
	DoneWhen   *Equals           `json:"done_when,omitempty" says:"or"`
}

// Equals is a result path and the value that shows the write took effect.
type Equals struct {
	Path   string `json:"path" says:"a dotted path in the answer"`
	Equals string `json:"equals" says:"what stands there once it's done"`
}

// Marker is the vendor's free field that keeps the operation id.
type Marker struct {
	Field string `json:"field" says:"its dotted path in the arguments"`
}

// StatusRead finds the operation by its marker, a list filter or a
// reference the vendor returns; or None, quoting the vendor's docs that
// say there is no way to check.
type StatusRead struct {
	Tool string            `json:"tool,omitempty" says:"a read of this profile"`
	Args map[string]string `json:"args,omitempty" says:"that read's argument: $args. and an argument of the call"`
	// Match is the result path compared with the operation id.
	Match string `json:"match,omitempty" says:"where the answer has the operation's id"`
	None  string `json:"none,omitempty" says:"in place of the three: the vendor's own words that there's no way to check"`
}

// ClaimRelated is an operation's claim_related.
type ClaimRelated struct {
	Kind string `json:"kind" says:"refund"`
	Path string `json:"path" says:"the charge's dotted path in what the amount's read answers"`
}

// NoEffect lists the vendor statuses that mean nothing happened, with the
// vendor's docs saying so.
type NoEffect struct {
	Statuses []int  `json:"statuses"`
	Docs     string `json:"docs"`
}

// Effects a write may have.
const (
	EffectDraft        = "none_until_approved"
	EffectSends        = "sends"
	EffectWrites       = "writes"
	EffectRecordsMoney = "records_money"
	EffectMovesMoney   = "moves_money"
	// EffectOpensPages opens pages on websites: a browser's open, read and
	// checkout read a page but can act on a site through the address they open
	// (a link that unsubscribes, confirms or adds to a cart). A write, never
	// "changes nothing"; only a reviewed catalog entry names it, as KIFF's
	// kiff.profile.v1 says (kiff/cloud's EffectOpensPages).
	EffectOpensPages    = "opens_pages"
	maxScale            = 8
	maxNoEffectStatuses = 20
)

// Money reports whether the operation records or moves money.
func (o Operation) Money() bool {
	return o.Effect == EffectRecordsMoney || o.Effect == EffectMovesMoney
}

var (
	toolName  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	eventSlug = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	unitCode  = regexp.MustCompile(`^[A-Z]{3}$`)
	// pathExpr is a path in a vendor's answer, with [n] for an array
	// index; argPath is one in the call's own arguments, which the
	// gateway follows by name only.
	claimKind = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)
	pathExpr  = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+|\[[0-9]+\])*$`)
	argPath   = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+){0,7}$`)
	argRef    = regexp.MustCompile(`^\$(args|result)\.[A-Za-z0-9_]+(\.[A-Za-z0-9_]+|\[[0-9]+\])*$`)
)

// Parse decodes a profile strictly and checks it against the floor.
func Parse(raw []byte) (Profile, error) {
	if len(raw) > MaxBytes {
		return Profile{}, fmt.Errorf("profile: larger than %d bytes", MaxBytes)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var p Profile
	if err := dec.Decode(&p); err != nil {
		// A value of the wrong kind says which field and what it takes, not Go's struct names.
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field != "" {
			return Profile{}, fmt.Errorf("profile: %s is %s, not %s", te.Field, kindOf(te.Type), te.Value)
		}
		return Profile{}, fmt.Errorf("profile: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return Profile{}, errors.New("profile: trailing data after the profile")
	}
	return p, p.Validate()
}

// MaxVendor bounds a profile's vendor, as KIFF does.
const MaxVendor = 80

// Validate checks the profile's shape and the floor rules a profile
// itself can break. Every message names the operation and field.
func (p Profile) Validate() error {
	if all := p.faults(); len(all) > 0 {
		return all[0].err
	}
	return nil
}

// faults is everything wrong with what p holds, each fault at its own field.
func (p Profile) faults() []fault {
	var all []fault
	wrong := func(at string, err error) { all = append(all, fault{at: at, err: err}) }
	if p.V != Version {
		wrong("v", fmt.Errorf("profile: v must be %q", Version))
	}
	if strings.TrimSpace(p.Vendor) == "" || len(p.Vendor) > MaxVendor {
		wrong("vendor", errors.New("profile: vendor is the vendor's name, 1 to 80 characters"))
	}
	switch p.Transport {
	case "mcp", "rest":
	default:
		wrong("transport", errors.New(`profile: transport is "mcp" or "rest"`))
	}
	switch p.Pin.Kind {
	case "none":
		if p.Pin.Value != "" {
			wrong("pin", errors.New("profile: pin none takes no value"))
		}
	case "header", "base_path":
		if p.Transport == "mcp" {
			wrong("pin", errors.New("profile: an MCP server can't be pinned to a version; its pin is none"))
		} else if strings.TrimSpace(p.Pin.Value) == "" {
			wrong("pin", errors.New("profile: pin "+p.Pin.Kind+" needs its value"))
		}
	default:
		wrong("pin", errors.New(`profile: pin.kind is "header", "base_path" or "none"`))
	}
	switch p.Source {
	case "catalog":
		if p.CatalogEntry == "" {
			wrong("source", errors.New("profile: a catalog profile names its catalog_entry"))
		}
	case "drafted":
		if p.CatalogEntry != "" {
			wrong("source", errors.New("profile: a drafted profile has no catalog_entry"))
		}
	default:
		wrong("source", errors.New(`profile: source is "catalog" or "drafted"`))
	}
	if len(p.Operations) == 0 || len(p.Operations) > MaxOperations {
		wrong("operations", fmt.Errorf("profile: 1 to %d operations", MaxOperations))
		return all
	}
	byTool := map[string]Operation{}
	for i, o := range p.Operations {
		at := listed("operations", i, o.Tool) + ".tool"
		if !toolName.MatchString(o.Tool) {
			wrong(at, fmt.Errorf("profile: operation tool %q: letters, digits, _ . - only", o.Tool))
		} else if _, dup := byTool[o.Tool]; dup {
			wrong(at, fmt.Errorf("profile: operation %s is named twice", o.Tool))
		}
		byTool[o.Tool] = o
	}
	for i, o := range p.Operations {
		at := listed("operations", i, o.Tool)
		for _, f := range p.opFaults(o, byTool) {
			wrong(at+"."+f.at, fmt.Errorf("profile: operation %s: %w", cmp.Or(o.Tool, strconv.Itoa(i+1)), f.err))
		}
	}
	return all
}

// opFaults is what's wrong with o, each fault at its own field: nobody puts one right to be told of the next.
func (p Profile) opFaults(o Operation, byTool map[string]Operation) []fault {
	var all []fault
	wrong := func(at string, err error) { all = append(all, fault{at: at, err: err}) }
	if strings.TrimSpace(o.Title) == "" || len(o.Title) > 80 {
		wrong("title", errors.New("title says what it does, 1 to 80 characters"))
	}
	if o.Claim != "" && (!claimKind.MatchString(o.Claim) || o.Resource == nil) {
		wrong("claim", errors.New("claim is a lowercase kind of action (letters and _, up to 32) on an operation with a resource"))
	}
	if r := o.ClaimRelated; r != nil && (o.Kind != "write" || r.Kind != "refund" || !pathExpr.MatchString(r.Path)) {
		wrong("claim_related", errors.New(`claim_related is {kind: "refund", path} on a write: the dotted path of the related charge in its amount lookup's read`))
	}
	if o.CardMayBuy && !checkoutBlockPay(p, o) {
		wrong("card_may_buy", errors.New("card_may_buy is only on the reviewed browser entry's pay, held for its owner by ask_each_call"))
	}
	switch o.Kind {
	case "read":
		if o.Effect != "" || o.Amount != nil || o.VerifyRead != nil || o.Marker != nil || o.StatusRead != nil || o.NoEffect != nil || o.Completes != nil || o.Claim != "" || o.AskEachCall {
			wrong("effect", errors.New("a read has no effect, amount, verify_read, marker, status_read, no_effect, completes, claim or ask_each_call"))
		}
	case "write":
		switch o.Effect {
		case EffectDraft, EffectSends, EffectWrites, EffectRecordsMoney, EffectMovesMoney, EffectOpensPages:
		default:
			wrong("effect", errors.New("effect is none_until_approved, sends, writes, records_money, moves_money or opens_pages"))
		}
		if o.Effect == EffectOpensPages && p.Source != "catalog" {
			wrong("effect", errors.New("opens_pages comes only from a catalog entry merged by review (a browser's open)"))
		}
	default:
		wrong("kind", errors.New(`kind is "read" or "write"`))
	}
	switch o.Shape {
	case "", "single", "batch":
	default:
		wrong("shape", errors.New(`shape is "single" or "batch"`))
	}
	if r := o.Resource; r != nil {
		if (r.Arg == "") == (r.Path == "") {
			wrong("resource", errors.New("resource names its arg or its path, one of them"))
		}
		if r.Path != "" && !argPath.MatchString(r.Path) {
			wrong("resource.path", errors.New("resource.path is a dotted path in the call's arguments, names only"))
		}
		if strings.TrimSpace(r.Noun) == "" || len(r.Noun) > 40 {
			wrong("resource.noun", errors.New("resource.noun says what it is, 1 to 40 characters"))
		}
		if r.Outside != nil && o.Effect != EffectSends && o.Effect != EffectDraft {
			wrong("resource.outside", errors.New("resource.outside is only for a sends operation, or a draft (none_until_approved), true or false"))
		}
		if r.Only != nil && (o.Effect != EffectSends || r.Outside == nil || !*r.Outside || len(r.Only) == 0) {
			wrong("resource.only", errors.New("resource.only is who a message can reach, on a sends operation that says outside: true"))
		}
	}
	if o.Kind == "write" && o.Money() && o.Amount == nil {
		wrong("amount", errors.New("a money operation says where its amount is (amount)"))
	}
	if o.Kind == "write" && !o.Money() && o.Amount != nil {
		wrong("amount", errors.New("only records_money or moves_money has an amount"))
	}
	if a := o.Amount; a != nil {
		all = append(all, amountFaults(*a, byTool, checkoutBlockPay(p, o))...)
	}
	if v := o.VerifyRead; v != nil {
		if err := readOf(v.Tool, v.Args, byTool); err != nil {
			wrong("verify_read", fmt.Errorf("verify_read: %w", err))
		}
		if (v.AmountPath == "") == (v.DoneWhen == nil) {
			wrong("verify_read", errors.New("verify_read gives amount_path or done_when, one of them"))
		}
		if v.AmountPath != "" && !o.Money() {
			wrong("verify_read.amount_path", errors.New("verify_read.amount_path is for a money operation"))
		}
		if v.AmountPath != "" && !pathExpr.MatchString(v.AmountPath) {
			wrong("verify_read.amount_path", errors.New("verify_read.amount_path is a dotted path"))
		}
		if d := v.DoneWhen; d != nil && (!pathExpr.MatchString(d.Path) || d.Equals == "") {
			wrong("verify_read.done_when", errors.New("verify_read.done_when is a dotted path and the value it equals"))
		}
	}
	if m := o.Marker; m != nil && !pathExpr.MatchString(m.Field) {
		wrong("marker", errors.New("marker.field is a dotted path"))
	}
	if s := o.StatusRead; s != nil {
		if s.None != "" {
			if s.Tool != "" || s.Match != "" || len(s.Args) > 0 {
				wrong("status_read", errors.New("status_read none quotes the vendor's docs, and names no read"))
			}
		} else {
			if err := readOf(s.Tool, s.Args, byTool); err != nil {
				wrong("status_read", fmt.Errorf("status_read: %w", err))
			}
			if !pathExpr.MatchString(s.Match) {
				wrong("status_read.match", errors.New("status_read.match is the result path compared with the operation id"))
			}
		}
	}
	if n := o.NoEffect; n != nil {
		// Only reviewed catalog entries with supporting vendor documentation
		// may establish no effect. Timeouts, redirects and server errors
		// cannot establish it.
		if p.Source != "catalog" {
			wrong("no_effect", errors.New("no_effect comes only from a catalog entry merged by review (reviewed catalog only)"))
		} else if len(n.Statuses) == 0 || len(n.Statuses) > maxNoEffectStatuses || !strings.HasPrefix(n.Docs, "https://") {
			wrong("no_effect", errors.New("no_effect lists its statuses and the vendor's docs (an https link)"))
		}
		for _, s := range n.Statuses {
			if s < 400 || s > 499 || s == 408 {
				wrong("no_effect", fmt.Errorf("no_effect: %d can't mean nothing happened (unknown outcome)", s))
			}
		}
	}
	for _, a := range o.RequiredArguments {
		if !toolName.MatchString(a) {
			wrong("required_arguments", fmt.Errorf("required_arguments: %q isn't an argument name", a))
		}
	}
	if u := o.RecordURL; u != "" {
		if p.Source != "catalog" {
			wrong("record_url", errors.New("record_url comes only from a catalog entry merged by review (reviewed catalog only)"))
		} else if err := checkRecordURL(u); err != nil {
			wrong("record_url", fmt.Errorf("record_url: %w", err))
		}
	}
	if l := o.LabelRead; l != nil {
		if o.Resource == nil {
			wrong("label_read", errors.New("label_read names the resource's own name, so the operation needs a resource"))
		}
		if err := readOf(l.Tool, l.Args, byTool); err != nil {
			wrong("label_read", fmt.Errorf("label_read: %w", err))
		}
		if !pathExpr.MatchString(l.Path) {
			wrong("label_read.path", errors.New("label_read.path is a dotted path"))
		}
	}
	if c := o.Case; c != nil {
		if err := validateCase(o, *c, byTool); err != nil {
			wrong("case", fmt.Errorf("case: %w", err))
		}
	}
	if c := o.Completes; c != nil {
		if !eventSlug.MatchString(c.Event) {
			wrong("completes.event", errors.New("completes.event is the app's event slug"))
		}
		if !pathExpr.MatchString(c.Key) {
			wrong("completes.key", errors.New("completes.key is a dotted path in the call's result"))
		}
		if !pathExpr.MatchString(c.EventKey) {
			wrong("completes.event_key", errors.New("completes.event_key is a dotted path in the event's payload"))
		}
		if c.TimeoutS < MinTimeout || c.TimeoutS > MaxTimeout {
			wrong("completes.timeout_s", fmt.Errorf("completes.timeout_s is %d to %d seconds", MinTimeout, MaxTimeout))
		}
		if strings.TrimSpace(c.Words) == "" || len(c.Words) > 160 || strings.ContainsAny(c.Words, "\n\r") {
			wrong("completes.words", errors.New("completes.words say what the wait is, on one line, at most 160 characters"))
		}
	}
	return all
}

// checkRecordURL accepts an https address at a host, with no credentials in
// it and at most one {resource} placeholder, which is the only brace in it
// and sits in the path: never in the query or the fragment, where an id's
// "&" or "=" would add a parameter the vendor's page may act on.
func checkRecordURL(u string) error {
	if len(u) > 512 || !strings.HasPrefix(u, "https://") {
		return errors.New("an https address at the vendor, at most 512 characters")
	}
	if strings.Count(u, RecordPlaceholder) > 1 || strings.Count(u, "{") != strings.Count(u, RecordPlaceholder) || strings.Count(u, "}") != strings.Count(u, RecordPlaceholder) {
		return errors.New("{resource} is the only placeholder, at most once")
	}
	parsed, err := url.Parse(strings.ReplaceAll(u, RecordPlaceholder, "x"))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return errors.New("an https address at a host, with no credentials in it")
	}
	// Where the placeholder sits, by position: after the host, before any "?" or "#".
	if at := strings.Index(u, RecordPlaceholder); at >= 0 {
		host := len("https://") + len(parsed.Host)
		stop := strings.IndexAny(u, "?#")
		if at < host || (stop >= 0 && at > stop) {
			return errors.New("{resource} goes in the address's path, never its host, query or fragment")
		}
	}
	return nil
}

// RecordURL fills template with the resource's id, path-escaped, so an id
// holding "/", "?", "#" or "@" stays inside the vendor's host and path. An
// empty id, or "." or "..", which a browser reads as a step up the path,
// gives no link: KIFF then shows the vendor's name alone.
func RecordURL(template, resource string) string {
	if !strings.Contains(template, RecordPlaceholder) {
		return template
	}
	if resource == "" || resource == "." || resource == ".." {
		return ""
	}
	return strings.ReplaceAll(template, RecordPlaceholder, url.PathEscape(resource))
}

// The reviewed catalog entry of a browser's tools, and a browser's pay as the
// connection server names it for a grant: its own name, alone or with the
// grant's four-letter mark (KIFF's browserEntry and browserMark).
var (
	browserEntry = regexp.MustCompile(`^browser@[0-9]+$`)
	browserPayOp = regexp.MustCompile(`^browse_pay(_[a-z0-9]{4})?$`)
)

// checkoutBlockPay says o may take its amount from a checkout block: the
// reviewed browser entry's pay, moving money, held for its owner on every
// call. KIFF reads that amount from the connection server's signed block for
// the pay (planque/checkout/v2, total_minor), never from a call or a read.
func checkoutBlockPay(p Profile, o Operation) bool {
	return p.Source == "catalog" && browserEntry.MatchString(p.CatalogEntry) && browserPayOp.MatchString(o.Tool) &&
		o.Kind == "write" && o.Effect == EffectMovesMoney && o.AskEachCall
}

// WholeAmount ends the three refusals a drafted amount most often gets
// (its from, its format, its unit): one whole amount that passes, so the
// drafter sends a whole object again rather than the same one (Setup Eval
// run 23: three refusals of create_refund's amount, each answered with the
// same tools). It's the shape of a Stripe refund's amount: an integer in
// minor units at EUR's scale.
const WholeAmount = `, such as {"from":"argument","arg":"amount","format":"integer_minor","scale":2,"unit":"EUR"}`

func amountFaults(a Amount, byTool map[string]Operation, browserPay bool) []fault {
	var all []fault
	wrong := func(at string, err error) { all = append(all, fault{at: at, err: err}) }
	switch a.From {
	case "argument":
		if a.Arg == "" || a.Path != "" || a.Read != nil {
			wrong("amount", errors.New("an amount from an argument names only its arg"))
		}
	case "path":
		if a.Path == "" || a.Arg != "" || a.Read != nil || !argPath.MatchString(a.Path) {
			wrong("amount", errors.New("an amount from a path names only its dotted path in the call's arguments, names only"))
		}
	case "read":
		if a.Read == nil || a.Arg != "" || a.Path != "" {
			wrong("amount", errors.New("an amount from a read names only its read"))
			break
		}
		if err := readOf(a.Read.Tool, a.Read.Args, byTool); err != nil {
			wrong("amount.read", fmt.Errorf("amount.read: %w", err))
		}
		if !pathExpr.MatchString(a.Read.Path) {
			wrong("amount.read", errors.New("amount.read.path is a dotted path"))
		}
	case "checkout_block":
		// The connection server's signed block for the pay says the amount,
		// in minor units at the currency's ISO 4217 exponent: nothing else.
		e, iso := ISOExponent(a.Unit)
		switch {
		case !browserPay:
			wrong("amount", errors.New("an amount from a checkout block is only a reviewed browser's pay's (browse_pay, moves_money, ask_each_call)"))
		case a.Arg != "" || a.Path != "" || a.Read != nil || a.UnitRead != nil:
			wrong("amount", errors.New("an amount from a checkout block names no arg, path, read or unit_read"))
		case a.Format != "integer_minor" || !iso || a.Scale != e:
			wrong("amount", errors.New("an amount from a checkout block is integer_minor at its unit's ISO 4217 exponent"))
		}
	default:
		wrong("amount.from", errors.New(`amount.from is "argument", "path", "read" or "checkout_block"`+WholeAmount))
	}
	switch a.Format {
	case "integer_minor", "decimal_string":
	default:
		wrong("amount.format", errors.New(`amount.format is "integer_minor" or "decimal_string"`+WholeAmount))
	}
	if a.Scale < 0 || a.Scale > maxScale {
		wrong("amount.scale", fmt.Errorf("amount.scale is 0 to %d", maxScale))
	}
	if (a.Unit == "") == (a.UnitRead == nil) {
		wrong("amount.unit", errors.New("amount gives its unit or its unit_read, one of them"+WholeAmount))
	}
	if exp, iso := ISOExponent(a.Unit); a.Unit != "" {
		// The scale is the currency's own minor unit: JPY at 2 would count 800
		// yen as 8, and the owner's limits would hold 100 times what they read.
		switch {
		case !unitCode.MatchString(a.Unit):
			wrong("amount.unit", errors.New("amount.unit is an ISO 4217 code, such as EUR"))
		case !iso:
			wrong("amount.unit", fmt.Errorf("amount.unit %s isn't an ISO 4217 currency code, such as EUR", a.Unit))
		case a.Scale != exp:
			wrong("amount.scale", fmt.Errorf("amount.scale for %s is %d, its minor unit", a.Unit, exp))
		}
	}
	if r := a.UnitRead; r != nil {
		if err := readOf(r.Tool, r.Args, byTool); err != nil {
			wrong("amount.unit_read", fmt.Errorf("amount.unit_read: %w", err))
		}
		if !pathExpr.MatchString(r.Path) {
			wrong("amount.unit_read", errors.New("amount.unit_read.path is a dotted path"))
		}
	}
	return all
}

// NarrowedParams is where a broad tool narrowed to one operation takes the
// operation's fields (Stripe's stripe_api_write: parameters). The marker of
// such a tool is written inside them, so the record the operation makes
// carries it without this prefix: a case's refunds read may name the
// marker so, and nothing looser. planque allows that form only for a
// narrowed write.
const NarrowedParams = "parameters"

// validateCase checks a case block: a refund that moves money, whose
// marker the case's refunds read finds, with reads of the same profile whose
// only reference is the call's charge, a dispute signal, and a well-formed
// refund event when it names one.
func validateCase(o Operation, c Case, byTool map[string]Operation) error {
	if c.Kind != CaseKindRefund {
		return errors.New(`kind is "refund"`)
	}
	if o.Effect != EffectMovesMoney {
		return errors.New("a case is for an operation that moves money")
	}
	if o.Marker == nil {
		return errors.New("a case needs the operation's marker, to find KIFF's own refunds")
	}
	// KIFF compares the refund's currency with the charge's only when the
	// tool has a fixed unit: a case without one would be counted unchecked.
	if o.Amount == nil || o.Amount.Unit == "" {
		return errors.New("a case needs the operation's fixed amount.unit, so a refund is never counted in another currency")
	}
	if !argPath.MatchString(c.ChargeArg) {
		return errors.New("charge_arg is a dotted path in the call's arguments, names only")
	}
	charge := "$args." + c.ChargeArg
	reads := []struct {
		name string
		tool string
		args map[string]string
	}{
		{"account_read", c.AccountRead.Tool, c.AccountRead.Args},
		{"charge_read", c.ChargeRead.Tool, c.ChargeRead.Args},
		{"refunds_read", c.RefundsRead.Tool, c.RefundsRead.Args},
	}
	for _, r := range reads {
		if err := readOf(r.tool, r.args, byTool); err != nil {
			return fmt.Errorf("%s: %w", r.name, err)
		}
		for k, v := range r.args {
			// KIFF reads a charge with no call in hand: the charge is the
			// only thing a case read may take from one.
			if strings.HasPrefix(v, "$") && v != charge {
				return fmt.Errorf("%s: argument %s may reference only %s", r.name, k, charge)
			}
		}
	}
	paths := [][2]string{
		{"account_read.path", c.AccountRead.Path},
		{"charge_read.captured", c.ChargeRead.Captured},
		{"charge_read.currency", c.ChargeRead.Currency},
		{"refunds_read.amount", c.RefundsRead.Amount},
		{"refunds_read.id", c.RefundsRead.ID},
		{"refunds_read.list", c.RefundsRead.List},
		{"refunds_read.marker", c.RefundsRead.Marker},
		{"refunds_read.status", c.RefundsRead.Status},
	}
	if e := c.RefundEvent; e != nil {
		if !eventSlug.MatchString(e.Event) {
			return errors.New("refund_event.event is the app's event slug")
		}
		paths = append(paths, [2]string{"refund_event.charge", e.Charge}, [2]string{"refund_event.object", e.Object})
	}
	for _, p := range paths {
		if !pathExpr.MatchString(p[1]) {
			return fmt.Errorf("%s is a dotted path", p[0])
		}
	}
	if c.RefundsRead.Marker != o.Marker.Field && o.Marker.Field != NarrowedParams+"."+c.RefundsRead.Marker {
		return fmt.Errorf("refunds_read.marker is the operation's marker, %s, or, for a tool narrowed to one operation, the marker inside its %s", o.Marker.Field, NarrowedParams)
	}
	switch {
	case c.ChargeRead.Disputed != "" && c.ChargeRead.DisputeStatus != "":
		return errors.New("charge_read gives disputed or dispute_status, not both")
	case c.ChargeRead.Disputed != "":
		if !pathExpr.MatchString(c.ChargeRead.Disputed) || len(c.ChargeRead.DisputeOpen) > 0 {
			return errors.New("charge_read.disputed is a dotted path to a boolean")
		}
	case c.ChargeRead.DisputeStatus != "":
		if !pathExpr.MatchString(c.ChargeRead.DisputeStatus) || len(c.ChargeRead.DisputeOpen) == 0 {
			return errors.New("charge_read.dispute_status is a dotted path, with the dispute_open values")
		}
	default:
		// A refund on a disputed charge can pay twice: KIFF must see it.
		return errors.New("charge_read says where a dispute shows: disputed or dispute_status")
	}
	return nil
}

// readOf checks that tool is a read of the same profile, and that its
// argument references are well formed.
func readOf(tool string, args map[string]string, byTool map[string]Operation) error {
	o, ok := byTool[tool]
	if !ok {
		return fmt.Errorf("%q isn't an operation of this profile", tool)
	}
	if o.Kind != "read" {
		return fmt.Errorf("%s is a write; only a read can check", tool)
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if strings.HasPrefix(args[k], "$") && !argRef.MatchString(args[k]) {
			return fmt.Errorf("argument %s: a reference is $args.<name> or $result.<path>", k)
		}
	}
	return nil
}

// Digest is the hex SHA-256 of the profile's RFC 8785 (JCS) form: the
// profile_sha256 the owner's approval carries.
func Digest(raw []byte) (string, error) {
	return jcs.SHA256(raw)
}

// kindOf is a Go type as a profile's JSON writes it: an object, a list, a
// string, a number or a boolean.
func kindOf(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct, reflect.Map:
		return "an object"
	case reflect.Slice, reflect.Array:
		return "a list"
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "true or false"
	default:
		return "a whole number"
	}
}
