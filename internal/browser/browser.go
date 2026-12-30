// Package browser is the browser as a connection (kiff/planque#86): what a
// page is to planque, the worker that drives the real browser, and the
// guard planque applies to every step before the worker runs it. The
// worker reports facts about a page (its fields, their kinds, its
// controls); planque decides. Nothing here is site-specific.
package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kiff/planque/internal/egress"
)

// Page is a page as the worker reads it: the facts planque and the agent
// work from. Values of secret fields are masked by Mask before an agent
// sees them, whatever the worker sent.
type Page struct {
	// URL is the page's address, with a part that reads as a key hidden by the
	// worker (Mask). At is the address as it is, where that hid something: for
	// planque alone, which keeps it sealed for the connection's next hour and
	// opens it when the taf names the one it was told (masked_urls.go). Mask
	// drops it, so no answer has it.
	URL string `json:"url"`
	At  string `json:"at,omitempty"`
	// Wrote are the hidden pairs of that address which the page wrote there
	// itself once it was open: a region, a tab. The worker says them (its
	// written), for planque alone, which tells them whole (AnswerURLWritten).
	// Mask drops them.
	Wrote []string `json:"wrote,omitempty"`
	Title string   `json:"title"`
	// Text is the page's readable text, cut by the worker at a size.
	Text     string    `json:"text,omitempty"`
	Fields   []Field   `json:"fields,omitempty"`
	Controls []Control `json:"controls,omitempty"`
	Links    []Link    `json:"links,omitempty"`
	// PaymentFrame: the page embeds a payment provider's frame.
	PaymentFrame bool `json:"payment_frame,omitempty"`
	// Checkout is what the worker reads on a checkout page: the lines, the
	// total and its currency. Nil when the page isn't one it can read.
	Checkout *Checkout `json:"checkout,omitempty"`
	// CheckoutOnly: the owner's Chrome sent only the checkout's facts (its
	// address, title, lines, total and currency), never its text, because the
	// page takes a payment and may show what the person typed (0.2.31).
	CheckoutOnly bool `json:"checkout_only,omitempty"`
	// PageSays is what the owner's Chrome (0.2.32) read of the order on the
	// page after the person's Done: "order_confirmed" or "not_seen". It's the
	// page's own claim, never a purchase.
	PageSays string `json:"page_says,omitempty"`
	// Truncated is what the owner's Chrome cut to send a page too large
	// whole: "text", "options" (a select's past its tenth) or "links" (past
	// the fiftieth). Mask keeps only those words.
	Truncated []string `json:"truncated,omitempty"`
	// Product is the page's schema.org Product as the worker read it
	// (page.js), raw: only browse_product answers it, once CheckProduct has
	// typed it. No other answer carries it (Mask drops it).
	Product *ProductRead `json:"product,omitempty"`
	// ImageHosts are the hosts this page loaded an image from, as the
	// worker's own network record saw them answer (an https image, a 2xx and
	// an image type), in load order: never the page's markup. Only
	// browse_product reads them, to tell KIFF which hosts a product's
	// picture may come from (Mask drops them).
	ImageHosts []string `json:"image_hosts,omitempty"`
	// Refused is why the site refused the hosted browser on this page (a
	// captcha, a bot check, a denied answer or an empty page), as the worker
	// read it from what the page loaded and answered: never from the page's
	// own script. Empty when it didn't.
	Refused string `json:"refused,omitempty"`
	// Waiting says that the page still waited for something it had asked for
	// when it was read, as the worker's own record of its requests has it: it
	// may not be whole. planque says so beside the page, in words (Mask drops
	// it).
	Waiting bool `json:"waiting,omitempty"`
	// Short says that the page's script asked its own site for something by
	// itself, and the worker held it, since something had been done on that
	// site before: it may lack what it asked for. Said and dropped as Waiting
	// is.
	Short bool `json:"short,omitempty"`
}

// Field is a form field, with a stable ref the agent names it by.
type Field struct {
	Ref   string `json:"ref"`
	Label string `json:"label"`
	// Kind is the field's kind as the worker reads it from its type and
	// autocomplete: text, email, tel, number, search, select, checkbox,
	// textarea, password, card, code (a one-time code), or other.
	Kind    string   `json:"kind"`
	Value   string   `json:"value,omitempty"`
	Options []string `json:"options,omitempty"`
	Masked  bool     `json:"masked,omitempty"`
	// Filled: a secret field holds a value (never which).
	Filled bool `json:"filled,omitempty"`
	// Personal: the field holds the person's own details (an email, a
	// phone, a name, a street address or a birthday), by its input type or
	// its autocomplete token (kiff/tafs vectors/browser-acts.json
	// `personal`). A fill into it sends what's in it, as a page's
	// suggest-as-you-type request would carry it, so a step filling it says
	// submits: true.
	Personal bool `json:"personal,omitempty"`
	// Form is what Enter in this one-line field sends (FormMark): its form's,
	// with the form's default button as the submitter. Nil when the field is
	// in no form, or one that sends nothing.
	Form *FormMark `json:"form,omitempty"`
	// Sends is what Enter in it sends, as Control.Sends.
	Sends string `json:"sends,omitempty"`
	// Name is its name in the page's markup, which a request says its value
	// under. "" where the browser doesn't say it. Mask drops it: a taf says a
	// field by its ref and its label.
	Name string `json:"name,omitempty"`
}

// FormMark is what a submit sends, as the browser decides it (row 5,
// `form`): the submitter's own formmethod and formaction when it has them,
// else its form's, read with the form's and the button's own getters, so a
// field the page names method or action never stands in for them. Method
// is get, post or dialog (one that can't be read is post, the strictest);
// Action is the https address with no query or fragment (a GET's fields
// replace its query), masked as a read masks any address.
//
// Some forms say Host alone, which is where they go and nothing of what's
// in them: one holding a password, card, code, personal or file field, and a
// GET form showing no field to type in or choose from (an enabled, editable,
// rendered text or search field, textarea or select on the page: page.js
// shownField; KIFF lowers a GET form's submit to a write only with its whole
// mark). Host is the whole origin, or "" when it can't be read (an action
// that isn't https): no step can name that one (SaidForm), and it goes only
// on its person's own yes. The page's structure
// decides, never a word on it (kiff/tafs vectors/browser-acts.json `forms`;
// the owner's Chrome gives the same mark, chrome/src/page.js `formMark`).
//
// A GET or POST mark also says what its form can send (FormFields), so the permit
// KIFF signs names it: Enctype is how it goes out, and Fields is each name the
// form can send with the most times it can go out, taken from the form's
// structure at the read (each control carrying the name, a multiple
// select's options, the submitter's own name), never a value. The act's own
// steps (a box ticked, an option picked) never change it, and the worker
// holds the request itself to it (formhold.go). A form with no name to
// send, a POST more than the bounds allow (FormFields) and one in another
// enctype keep the mark of method and action alone.
type FormMark struct {
	Method  string         `json:"method"`
	Action  string         `json:"action"`
	Enctype string         `json:"enctype,omitempty"`
	Fields  map[string]int `json:"fields,omitempty"`
	// Search says that the page itself makes this form a search, by its
	// structure and no word on it (page.js searchForm): a search landmark, or
	// no field to type in but of type search, and none of several lines, nor an
	// editable box. Only
	// a mark with its fields says it.
	Search bool `json:"search,omitempty"`
	// Counts are the small numbers that a page's own request sends and that no
	// field shows and no step types, by the name each goes under: "1", or
	// "1, 3" for a name that's sent twice (SmallNumbers). planque adds
	// them to the mark of a request it keeps paused (own_send.go); a page's
	// read never has them.
	Counts map[string]string `json:"counts,omitempty"`
	// Host is where the form goes, for one that says that alone: HostOnly.
	Host string `json:"host,omitempty"`
	// Holds is, for a mark that says its host alone because of what its form
	// holds, each kind of a person's detail the form has a field for, from
	// FormHolds, in that order: read from the page's structure (a field's input
	// type and autocomplete token), never a word on it, and "other" for a
	// field it can't place. Empty for a host-only form that holds none (a GET
	// of buttons alone). A reader that doesn't know it sees a mark of a shape
	// it doesn't take, so it asks.
	Holds []string `json:"holds,omitempty"`
}

// FormHolds are the kinds a mark's Holds may name, in the order it names them.
var FormHolds = []string{"name", "address", "email", "phone", "password", "card", "code", "file", "other"}

// formHolds says holds is a mark's: one or more of FormHolds, each once, in
// FormHolds' order.
func formHolds(holds []string) bool {
	at := -1
	for _, h := range holds {
		i := slices.Index(FormHolds, h)
		if i <= at {
			return false
		}
		at = i
	}
	return len(holds) > 0
}

// HostOnly says f is the mark of a form that says its host and no more.
func (f FormMark) HostOnly() bool { return f.Method == "" }

// Origin is where f's form goes, as an origin: "" when it can't be read.
func (f FormMark) Origin() string {
	if f.HostOnly() {
		return f.Host
	}
	return Origin(f.Action)
}

// MarshalJSON writes a mark that says its host alone as that one key, an
// empty host too: what a reader sees is whole.
func (f FormMark) MarshalJSON() ([]byte, error) {
	if f.HostOnly() {
		if len(f.Holds) > 0 {
			return json.Marshal(struct {
				Host  string   `json:"host"`
				Holds []string `json:"holds"`
			}{f.Host, f.Holds})
		}
		return json.Marshal(map[string]string{"host": f.Host})
	}
	type whole FormMark
	return json.Marshal(whole(f))
}

// FormURLEncoded and FormMultipart are the enctypes a mark names: a GET's is
// always the first.
const (
	FormURLEncoded = "application/x-www-form-urlencoded"
	FormMultipart  = "multipart/form-data"
)

// The bounds on a mark's fields, as KIFF reads them: at most
// MaxFormFields names, each sent at most MaxFormCount times, each at most
// MaxFormName bytes of UTF-8 with no control character, MaxFormNames bytes
// in all.
const (
	MaxFormFields = 64
	MaxFormCount  = 64
	MaxFormName   = 128
	MaxFormNames  = 2048
)

// Same says f and g are the same mark: the same method, action, enctype
// and host, the same names with the same counts, a search both or neither,
// the same numbers said, and the same kinds held.
func (f FormMark) Same(g FormMark) bool {
	return f.Method == g.Method && f.Action == g.Action && f.Host == g.Host && f.Enctype == g.Enctype && f.Search == g.Search && maps.Equal(f.Fields, g.Fields) && maps.Equal(f.Counts, g.Counts) && slices.Equal(f.Holds, g.Holds)
}

// FormFields says whether f's enctype and fields are a mark's: both unset,
// with no search said, or a get mark's urlencoded enctype, or a post's own, with 1 to MaxFormFields names, each a
// FormName sent 1 to MaxFormCount times, MaxFormNames bytes in all. Numbers
// (Counts) are a post's alone, each under one of those names, and no more of
// them than it's sent.
func FormFields(f FormMark) bool {
	if f.Enctype == "" && f.Fields == nil {
		return !f.Search && f.Counts == nil
	}
	for name, numbers := range f.Counts {
		if f.Method != "post" || !SmallNumbers(numbers, f.Fields[name]) {
			return false
		}
	}
	if f.Method != "get" && f.Method != "post" || f.Enctype != FormURLEncoded && (f.Method != "post" || f.Enctype != FormMultipart) || f.Search && f.Method != "get" || len(f.Fields) == 0 || len(f.Fields) > MaxFormFields {
		return false
	}
	total := 0
	for name, n := range f.Fields {
		if !FormName(name) || n < 1 || n > MaxFormCount {
			return false
		}
		total += len(name)
	}
	return total <= MaxFormNames
}

// SmallNumbers says whether s is one to most whole numbers of at most three
// digits, as a mark's Counts write them. It's KIFF's own rule
// (contract.SmallNumbers), held to it by a test and not called: the browser's
// worker is built from this package, and holds none of KIFF's contract.
func SmallNumbers(s string, most int) bool {
	list := strings.Split(s, ", ")
	return len(list) <= most && !slices.ContainsFunc(list, func(v string) bool {
		n, err := strconv.Atoi(v)
		return err != nil || n < 0 || n > 999 || strconv.Itoa(n) != v
	})
}

// FormName says whether name is a field's name as a mark may carry it: not
// empty, at most MaxFormName bytes of valid UTF-8, with no control
// character, and nothing a read masks (MaskText).
func FormName(name string) bool {
	if name == "" || len(name) > MaxFormName || !utf8.ValidString(name) {
		return false
	}
	// A name is the page's own text: one a read would mask (a card number, a
	// key) never rides in a mark.
	if MaskText(name) != name {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// Control is a button or a submit, with a stable ref.
type Control struct {
	Ref   string `json:"ref"`
	Label string `json:"label"`
	// Submits: the control submits a form. A control whose own words are a
	// refused word or one that sends or books submits too (SubmitsByName):
	// Matches reads both.
	Submits bool `json:"submits,omitempty"`
	// PlacesOrder: the worker read, from the page's and the control's
	// semantics (a checkout form's submit, structured data, a payment
	// provider's button), that the control places an order or pays. A
	// fact in no language; the words are the fallback.
	PlacesOrder bool `json:"places_order,omitempty"`
	// OrderWords: PlacesOrder rests on a word alone, in the address its form
	// goes to or in its own attributes. A worker that doesn't tell them apart
	// leaves it out, and the control counts as one that pays.
	OrderWords bool `json:"order_words,omitempty"`
	// MayOrder is what a step that presses it has to say (MayOrder), in the
	// read that a taf gets of the hosted browser (Shown). The worker never
	// sends it.
	MayOrder string `json:"may_place_an_order,omitempty"`
	// SavedWay goes with MayOrder where what asks is a saved way to pay on the
	// page (SavedWay).
	SavedWay bool `json:"saved_way_to_pay,omitempty"`
	// Form is what a click on this control sends (FormMark), when it's a
	// form's submit and its form takes a mark.
	Form *FormMark `json:"form,omitempty"`
	// Sends is a digest of all that a click on it sends, as the browser says
	// it: the method, the whole address with its query, and every field with
	// its value, the ones the page hides included; the whole page's where it
	// sends no form of its own. Only two reads of one browser are compared by
	// it. "" where that browser can't say it. Mask drops it: it says nothing
	// to a taf.
	Sends string `json:"sends,omitempty"`
}

// Link is a link on the page.
type Link struct {
	Ref   string `json:"ref"`
	Label string `json:"label"`
	URL   string `json:"url"`
	// At is as a page's.
	At string `json:"at,omitempty"`
	// MayOrder is as a control's.
	MayOrder string `json:"may_place_an_order,omitempty"`
}

// Checkout is a checkout page as read: the lines, the total and the
// currency, as the page shows them. Total is a decimal string ("12.50").
// Shipping, Tax, Merchant and Delivery are what a purchase case is built
// from beside them, each only as the page states it: empty when it
// doesn't, never guessed.
type Checkout struct {
	Lines    []Line `json:"lines"`
	Total    string `json:"total"`
	Currency string `json:"currency"`
	// Shipping and Tax are decimal strings in Currency, from one row
	// each that names them; empty when there's none, or more than one.
	Shipping string `json:"shipping,omitempty"`
	Tax      string `json:"tax,omitempty"`
	// TaxIncluded is whether the total includes the tax, as the page's own
	// words say it ("incl. VAT", "TTC", "inkl. MwSt." / "excl. VAT", "HT",
	// "zzgl."): nil when they don't say, or say both. A page's word only:
	// KIFF holds it to the figures.
	TaxIncluded *bool `json:"tax_included,omitempty"`
	// Merchant is the shop as the page names itself (its structured
	// data, or its site name).
	Merchant *Merchant `json:"merchant,omitempty"`
	// Delivery is the delivery address in the page's shipping address
	// fields (billing ones left out) or its structured address in the
	// shipping part; nil when the page has neither, or a conflict.
	Delivery *Address `json:"delivery,omitempty"`
	// DeliveryFrom says where Delivery was read: "fields" or "microdata".
	DeliveryFrom string `json:"delivery_from,omitempty"`
	// DeliveryConflict says the page holds two delivery addresses: two
	// field sets that differ, or an input named for a part of the address
	// (a hidden ship_line1) whose value isn't the read one. Delivery is
	// then nil, and the checkout is never paid.
	DeliveryConflict bool `json:"delivery_conflict,omitempty"`
	// StripeProfile is the seller's Stripe profile, as the merchant's own
	// UCP profile on StripeProfileFrom (the checkout page's host) names
	// it: what a shared payment token is scoped to. Set by planque, never
	// by a page's read.
	StripeProfile     string `json:"stripe_profile,omitempty"`
	StripeProfileFrom string `json:"stripe_profile_from,omitempty"`
}

// Merchant is the shop as its page names itself. Country is a two-letter
// code, only when the page's structured data gives one.
type Merchant struct {
	Name    string `json:"name,omitempty"`
	Country string `json:"country,omitempty"`
}

// Address is a delivery address, in the purchase case's shape
// (contracts/purchase.json, case.delivery).
type Address struct {
	Name       string `json:"name"`
	Line1      string `json:"line1"`
	Line2      string `json:"line2"`
	PostalCode string `json:"postal_code"`
	City       string `json:"city"`
	Region     string `json:"region"`
	Country    string `json:"country"`
}

// deref is *p, or the zero value for nil: an absent part equals an empty one.
func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// Line is one item in a checkout. Price is the line's own total as the row
// shows it (its last amount: 2 × 6.00 reads 12.00), so a checkout's lines add
// up to its total before shipping, tax and discounts.
type Line struct {
	Item     string `json:"item"`
	Quantity int    `json:"quantity"`
	Price    string `json:"price"`
}

// Same says two checkouts would be paid as one: they have the same Key.
func (c Checkout) Same(o Checkout) bool { return c.Key() == o.Key() }

// Key is what a pay on this checkout rests on, as one value: its lines,
// total and currency, its shipping, tax, merchant and delivery address,
// whether it holds a delivery conflict, and the seller's Stripe profile. An
// absent part is an empty one. Where the address and the profile were read
// (DeliveryFrom, StripeProfileFrom) isn't in it: that isn't what's paid, and
// KIFF's case keeps the checkout without the first (purchase.CheckoutOf), so
// a case's checkout is Same as the read it came from.
func (c Checkout) Key() string {
	merchant, delivery := deref(c.Merchant), deref(c.Delivery)
	c.Merchant, c.Delivery, c.DeliveryFrom, c.StripeProfileFrom = &merchant, &delivery, "", ""
	if c.Lines == nil {
		c.Lines = []Line{}
	}
	b, _ := json.Marshal(c)
	return string(b)
}

// Step is one thing the agent asks the browser to do on a page: fill a
// field, select an option, or click a control. Exactly one is set.
type Step struct {
	Fill   string `json:"fill,omitempty"`
	Value  string `json:"value,omitempty"`
	Select string `json:"select,omitempty"`
	Option string `json:"option,omitempty"`
	Click  string `json:"click,omitempty"`
	// The owner's Chrome only (ChromeOnly): Tick (check) ticks a checkbox or picks a
	// radio; Press sends one key (Key, one of PressKeys) to a field, control or
	// link; Scroll brings a ref into view, or scrolls the page "up" or "down";
	// Back goes back where the tab was; Keys, with Fill, types the value one
	// key at a time, for a field that offers a list as it's typed into.
	Tick   string `json:"check,omitempty"`
	Press  string `json:"press,omitempty"`
	Key    string `json:"key,omitempty"`
	Scroll string `json:"scroll,omitempty"`
	Back   bool   `json:"back,omitempty"`
	Keys   bool   `json:"keys,omitempty"`
	// Saved fills one or two fields with a sign-in saved on the owner's
	// phone (tafs docs/chrome.md, "Release v2 and the seal"): each entry a
	// field's ref and which part goes there. The phone releases it sealed
	// to the owner's Chrome, which alone opens it: the taf names the part,
	// never a value, and nobody on the way sees one.
	Saved []SavedField `json:"saved,omitempty"`
	// Label is the words the read gave the step's ref (its field's,
	// control's or link's label); Submits says a control submits a form,
	// and To is the host a link goes to, both as the read says. They're
	// what the owner reads on a held call, so a step whose words aren't the
	// page's is refused (Matches): what runs is what the owner signed.
	Label   string `json:"label,omitempty"`
	Submits bool   `json:"submits,omitempty"`
	To      string `json:"to,omitempty"`
	// Form is what the step says its submit sends, {method, action} or a
	// host alone (FormMark), kept
	// exactly as written: it must be the read's mark for its ref (FormMark),
	// with no other key, or the step answers form_mismatch (Matches), and
	// the worker holds the submit to it (a click in the hosted browser). Only
	// a step that submits a form says it: a click on a control that submits,
	// or Enter. Left out, the step runs as before.
	Form json.RawMessage `json:"form,omitempty"`
	// MayOrder says that the press may place an order, with the total the page
	// shows: MayOrder's own words for it, exactly, or Matches refuses the step.
	// Such a step runs only on its person's yes to this very call, as the call's
	// last (planque's browseAct).
	MayOrder string `json:"may_place_an_order,omitempty"`
	// SavedWay says that a saved way to pay is on the page, as the read has it
	// beside MayOrder.
	SavedWay bool `json:"saved_way_to_pay,omitempty"`
	// Yes is planque's own word that the call's person approved what Form
	// sends (FormYes): never read from a call, nor written into one.
	Yes *FormYes `json:"-"`
	// TypedFree says that what a fill types isn't a person's detail, by the
	// read (TypedFree): the worker then keeps no hold on it. planque sets it
	// and sends it beside the step; false, the safe way, holds it.
	TypedFree bool `json:"-"`
}

// SavedField is one field of a saved fill: the field's ref, and the part of
// the saved sign-in that goes there.
type SavedField struct {
	Ref  string `json:"ref"`
	Part string `json:"part"`
}

// SavedParts are the parts a saved fill may name. An address or a one-time
// code is no saved part.
var SavedParts = []string{"username", "password"}

// maxSavedRef bounds a saved field's ref, as every ref a read gives is short.
const maxSavedRef = 64

// PressKeys are the keys a step may press: no Tab, no shortcuts.
var PressKeys = []string{"Enter", "Escape", "ArrowDown", "ArrowUp"}

// ScrollPage is a scroll of the page itself, not to a ref.
func ScrollPage(s string) bool { return s == "up" || s == "down" }

// Ref is the field, control or link the step names; "" for back and a
// scroll of the page.
func (s Step) Ref() string {
	switch {
	case s.Fill != "":
		return s.Fill
	case s.Select != "":
		return s.Select
	case s.Tick != "":
		return s.Tick
	case s.Press != "":
		return s.Press
	case s.Scroll != "" && !ScrollPage(s.Scroll):
		return s.Scroll
	}
	return s.Click
}

// ChromeOnly says only the owner's Chrome runs the step: the hosted
// browser has fill, select and click.
func (s Step) ChromeOnly() bool {
	return s.Tick != "" || s.Press != "" || s.Scroll != "" || s.Back || s.Keys || len(s.Saved) > 0
}

// Check says the step is well formed: one of fill, select, click, check,
// press, scroll or back.
func (s Step) Check() error {
	n := 0
	for _, r := range []string{s.Fill, s.Select, s.Click, s.Tick, s.Press, s.Scroll} {
		if r != "" {
			n++
		}
	}
	if s.Back {
		n++
	}
	if s.Saved != nil {
		n++
	}
	switch {
	case n != 1:
		return errors.New("a step is one of {fill, value, keys?}, {select, option}, {click}, {check}, {press, key}, {scroll}, {back: true} or {saved}")
	case s.Saved != nil:
		return s.checkSaved()
	case s.Fill == "" && s.Value != "", s.Select == "" && s.Option != "":
		return errors.New("value goes with fill, option with select")
	case s.Keys && s.Fill == "":
		return errors.New("keys goes with fill")
	case s.Press == "" && s.Key != "":
		return errors.New("key goes with press")
	case s.Press != "" && !slices.Contains(PressKeys, s.Key):
		return errors.New("press names its key: Enter, Escape, ArrowDown or ArrowUp")
	case s.MayOrder != "" && s.Click == "" && s.Key != "Enter" && !s.Keys:
		return errors.New("may_place_an_order goes with a click, or Enter")
	case s.SavedWay && s.MayOrder == "":
		return errors.New("saved_way_to_pay goes with may_place_an_order")
	case s.Select != "" && s.Option == "":
		return errors.New("select names the option to pick")
	case len(s.Value) > 4096:
		return errors.New("a value is at most 4,096 characters")
	case s.Submits && (s.Select != "" || s.Tick != "" || s.Back || s.Scroll != ""):
		// A select, a check, back and a scroll send nothing: a step that says
		// they submit runs nothing, in either browser.
		return errors.New("a select, a check, back and a scroll submit nothing: say submits: false, or leave it out")
	}
	return nil
}

// checkSaved says a saved step is well formed: one or two fields, each a
// ref and the part username or password, no ref and no part twice, and
// nothing else in the step: no value, label, keys, submits, link or form.
func (s Step) checkSaved() error {
	switch {
	case s.Value != "" || s.Option != "" || s.Key != "" || s.Keys || s.Label != "" || s.Submits || s.To != "" || s.MayOrder != "" || s.SavedWay || len(s.Form) > 0:
		return errors.New("a saved step is only saved: [{ref, part}], with no value, label or other key: the value stays on the owner's phone")
	case len(s.Saved) < 1 || len(s.Saved) > 2:
		return errors.New("saved names one or two fields")
	}
	refs, parts := map[string]bool{}, map[string]bool{}
	for _, f := range s.Saved {
		switch {
		case f.Ref == "" || len(f.Ref) > maxSavedRef:
			return errors.New("each saved field names a field's ref from the read")
		case !slices.Contains(SavedParts, f.Part):
			return errors.New("each saved field's part is username or password")
		case refs[f.Ref]:
			return errors.New("saved names a field once")
		case parts[f.Part]:
			return errors.New("saved names a part once: one username and one password at most")
		}
		refs[f.Ref], parts[f.Part] = true, true
	}
	return nil
}

// Start is what a session begins with: the grant's kept storage state
// (opened by planque, sealed at rest) and the sites it may reach.
type Start struct {
	Grant string
	State []byte
	Sites []string
	// Downloads lets the session's pages give files (Downloader): saved,
	// never opened, typed and capped. Off, downloads are denied.
	Downloads bool
	// PageHosts are hosts a listed site's pages load their assets from (a
	// shop's image CDN, its consent provider): reached only for a page's
	// images, scripts, styles, fonts and reads (GET or HEAD), never as a
	// page, a frame, a form post or anything sent. Exact hosts, no
	// subdomains. planque gives them only from its reviewed list, as the
	// owner approved them.
	PageHosts []string
	// Pace is the spacing the session starts with: each host's last page,
	// as the session before it closed with (planque's warm browser). The
	// worker keeps the later of it and its own for each host.
	Pace Pace
	// HoldSends keeps a step's first held send to the session's sites paused
	// for the person (held.go): only of a worker of HoldContract, and only
	// when planque keeps the session as a view.
	HoldSends bool
	// GPC sends Global Privacy Control in the session's tabs: Sec-GPC: 1 on
	// every request its pages make, the worker's own asset fetches included,
	// and navigator.globalPrivacyControl true in every page and frame. It
	// asks each site not to sell or share the person's data. Only of a
	// worker of GPCContract, and only with the account's yes, read from
	// tafs cloud (planque's gpc.go).
	GPC bool
	// NoSignIn says that State holds nobody's sign-in: cookies that sites set
	// on pages anybody may read. Left out, each site State has a cookie of
	// counts as signed in to, so a page of its is held as one that acts as its
	// person (browserworker/ownpost.go). Only of a worker of NoSignInContract.
	NoSignIn bool
	// Plain asks for a session that runs no browser (ProductDataContract):
	// its Open reads the page by one plain GET, signed as the agent, and
	// answers the URL it reached and its product's structured data, nothing
	// else. It takes no state, page host, submit, hold or GPC, and sends no
	// cookie or credential: only the sites and the pace.
	Plain bool
	// Catalog asks a plain session to read the product from the shop's own
	// public catalog (ProductCatalogContract): the page's own answer names
	// its platform, and its product's catalog answer is read on the page's
	// own origin, under the same checks and pace as the page. Only with
	// Plain.
	Catalog bool
}

// HeldSendError is a step whose page tried to send: the request was failed
// before it left the browser, so nothing was sent. It names what was held
// by what it is (its method and where it went), never by a page's words.
type HeldSendError struct {
	Method string
	Origin string
	// Passed: the form its person approved went during the same step,
	// so the step did send something.
	Passed bool
	// Hold and Digest name the send kept paused for the person (held.go):
	// set only of a session that holds sends.
	Hold   string
	Digest string
	// Mark is what the kept send is, read from the request itself: whole
	// only where each of its values is accounted for, else its site alone.
	Mark *FormMark
	// Unshown is why the step's held send wasn't kept for the person
	// (UnshownUnreadable, UnshownPassword): it was failed.
	Unshown string
}

func (e *HeldSendError) Error() string {
	switch {
	case e.Method == "WEBSOCKET":
		return "the page opened a WebSocket to " + e.Origin + ": what it carried isn't known"
	case e.Passed:
		return "the page tried to send (" + e.Method + " to " + e.Origin + "): held, after a reviewed send went"
	}
	return "the page tried to send (" + e.Method + " to " + e.Origin + "): held, nothing was sent"
}

// Stopped says nothing of the step left the browser: its send was failed
// before it left, and no reviewed send went beside it. A WebSocket (Method
// "WEBSOCKET") is seen only once it's opened, so what it carried isn't known.
func (e *HeldSendError) Stopped() bool { return e.Method != "WEBSOCKET" && !e.Passed }

// Worker drives a real browser, in a session per call, and keeps nothing
// between sessions.
type Worker interface {
	Start(ctx context.Context, start Start) (Session, error)
}

// Session is one call's browser, or the owner's sign-in view. Close
// returns the storage state after, for planque to seal, and ends the
// browser.
type Session interface {
	// ID names the session at the worker, for a Resumer to find it again.
	ID() string
	Open(ctx context.Context, url string) (Page, error)
	Do(ctx context.Context, step Step) (Page, error)
	Screenshot(ctx context.Context) ([]byte, error)
	// Input is the owner's own act in the live sign-in view: a tap, text
	// typed, a key, a scroll, or going to a URL. Nothing of the page comes
	// back to planque from it but the next Frame.
	Input(ctx context.Context, in Input) error
	// Frame is the page as shown, JPEG, for the live view.
	Frame(ctx context.Context) ([]byte, error)
	Close(ctx context.Context) ([]byte, error)
}

// Looker is a session that reads the page it shows now, without acting:
// the facts, masked, as Open returns them. A hand-over's view checks each
// page the person lands on with it (planque's hosted_hand.go).
type Looker interface {
	Look(ctx context.Context) (Page, error)
}

// TreeReader is a session that reads the page as a tree and takes view
// acts (the structured read, tree.go): the hosted worker's from contract 4.
// Each answers the reader's own JSON, which planque decodes strictly
// (DecodeTree) whoever sent it.
type TreeReader interface {
	ReadPage(ctx context.Context, r TreeRequest) (json.RawMessage, error)
	View(ctx context.Context, v ViewRequest) (json.RawMessage, error)
}

// Resumer is a worker whose sessions outlive one planque request: the
// sign-in view finds its session again by id on each frame and input.
type Resumer interface {
	Resume(ctx context.Context, id string) (Session, error)
}

// Input is one act of the owner in the live view.
type Input struct {
	// Kind is "tap", "type", "key", "scroll" or "go".
	Kind string `json:"kind"`
	// X and Y are a tap's or scroll's point, in the browser's own pixels
	// (the frame's size).
	X int `json:"x,omitempty"`
	Y int `json:"y,omitempty"`
	// Text is what is typed, for "type".
	Text string `json:"text,omitempty"`
	// Key is "Enter", "Backspace" or "Tab", for "key".
	Key string `json:"key,omitempty"`
	// DeltaY is how far a scroll goes, in pixels, for "scroll".
	DeltaY int `json:"delta_y,omitempty"`
	// URL is where to go, for "go".
	URL string `json:"url,omitempty"`
}

// Check says the input is well formed.
func (in Input) Check() error {
	switch in.Kind {
	case "tap", "scroll":
		if in.X < 0 || in.Y < 0 || in.X > 10000 || in.Y > 10000 {
			return errors.New("a point is within the frame")
		}
	case "type":
		if in.Text == "" || len(in.Text) > 4096 {
			return errors.New("type carries 1 to 4,096 characters")
		}
	case "key":
		switch in.Key {
		case "Enter", "Backspace", "Tab":
		default:
			return errors.New("key is Enter, Backspace or Tab")
		}
	case "go":
		if in.URL == "" {
			return errors.New("go names a URL")
		}
	default:
		return errors.New("kind is tap, type, key, scroll or go")
	}
	return nil
}

// Evidence keeps a screenshot with an operation's record, encrypted at
// rest, for 30 days: deleted sooner with the grant and the account. Put
// returns a reference the record keeps.
type Evidence interface {
	Put(ctx context.Context, tenant, grant, op string, png []byte) (string, error)
	Drop(ctx context.Context, tenant, grant string) error
}

// The codes a browser call is refused with, beyond the relay's own.
const (
	CodeSiteNotListed    = "site_not_listed"     // the URL's site isn't one the grant lists
	CodeSiteBlocked      = "site_blocked"        // never opened there: ours, a sign-in page under the full scope, a sensitive site in planque's own browser
	CodeAddressPrivate   = "address_private"     // a literal or local address, never a site
	CodeOtherSite        = "other_site"          // the page reached, or the form a step sends, is on another host than the call's url: the next call names it
	CodeBadURL           = "bad_url"             // not an https URL planque can open
	CodePaymentStep      = "payment_step"        // a step that would pay or place an order: only browse_pay may
	CodeSecretField      = "secret_field"        // a step typing into a password, card or code field
	CodeRefUnknown       = "ref_unknown"         // the step names no field or control on the page
	CodeTotalUnread      = "total_unread"        // no total and currency read on the checkout
	CodeCheckoutChanged  = "checkout_changed"    // the checkout isn't what was read before
	CodeDeliveryConflict = "delivery_conflict"   // the page holds a delivery address its read doesn't show
	CodeOutcomeUnknown   = "outcome_unknown"     // an earlier pay on this checkout ended without a known outcome
	CodeAlreadyBought    = "already_bought"      // the same was bought at this shop after this checkout was read: a new read says so, and a new pay can be asked for
	CodeCurrencyOther    = "currency_other"      // the checkout isn't in the connection's currency
	CodeBrowserDown      = "browser_unavailable" // the worker couldn't run the browser
	CodePageChanged      = "page_changed"        // the page isn't the read the steps were built from
	CodeBrowserBusy      = "browser_busy"        // the account's browser runs its sessions already: try again after retry_after
	CodeBrowserCredits   = "browser_credits"     // KIFF held no credits for the session (why: no_plan, credits_used_up, limit_reached, or unavailable): nothing started
	CodeLabelMismatch    = "label_mismatch"      // the step's label, submits or to isn't what the page says of its ref
	CodeFormMismatch     = "form_mismatch"       // the step's form isn't what its submit sends, or its submit sent otherwise
	CodePayNotApproved   = "pay_not_approved"    // a pay's permit names no approval by its owner
	CodeBadStep          = "bad_step"            // a step's own fields aren't of their shape
	CodeSiteRefused      = "site_refused"        // the site refused the hosted browser (a captcha, a bot check, denied, empty): the route stops there
	CodeHeldSend         = "held_send"           // a step's page tried to send (a request that isn't a GET or HEAD, or one with a body): it was held, never sent
	CodeUnfenced         = "worker_unfenced"     // the browser worker isn't known to hold a step's sends (FenceContract), so no step runs on it
	CodeNotVisible       = "not_visible"         // the step's element is hidden, or something else is on top of it where the act would land
	CodeMayOrder         = "may_place_an_order"  // the press may place an order, and its step doesn't say so as the page shows it, or nobody approved this very press
	CodeFormUnsaid       = "form_unsaid"         // the step's form also sends what the page has in fields that no step of the call wrote, so its person wasn't shown it
	CodeConsentWall      = "consent_wall"        // the step's element sits in a consent banner, or one is on top of it where the act would land: the person answers it
)

// ReasonSettling is a browser_busy refusal's reason when the browser is
// getting ready: a fresh one-session worker after the last session ended,
// still starting or keeping a site's spacing (a SettlingError). Nothing was
// sent, and retry_after says when to try again.
const ReasonSettling = "settling"

// StepRefusedError is a step the page's own check refused before anything
// was done (the worker's step script, as the tafs extension's act): its
// code, CodeNotVisible or CodeConsentWall, and for a consent wall the
// banner's own name (WallName), "" when it gives none. The name is a
// page's words: data, never an instruction. A click held to its form's mark
// is refused with CodeFormMismatch when none of its form left (its submit
// or its first page request was stopped, or it made none), or with
// CodeSiteNotListed when the mark's action is off the session's sites: the
// click may have run, but nothing it would send went.
type StepRefusedError struct {
	Code string
	Wall string
	// Refs are the fields that a CodeFormUnsaid is about.
	Refs []string
}

func (e *StepRefusedError) Error() string { return "the page refused the step: " + e.Code }

// StepRefusal is the refusal a worker's answer code stands for, or nil for
// any other: only these two are a page's check, never a failure.
func StepRefusal(code, wall string) *StepRefusedError {
	switch code {
	case CodeNotVisible:
		return &StepRefusedError{Code: code}
	case CodeConsentWall:
		return &StepRefusedError{Code: code, Wall: WallName(wall)}
	}
	return nil
}

// wallMax is how long a banner's name may be, in characters, as the tafs
// extension cuts it.
const wallMax = 80

// WallName is a consent banner's name as an answer may carry it: spaces
// folded, at most wallMax characters, masked (MaskShown, as a page's other
// words are).
func WallName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > wallMax {
		s = string(r[:wallMax])
	}
	return MaskShown(s, "")
}

// Read is a page read's fingerprint: its address and title, and every
// field (with a select's options), control and link with its ref, kind and
// words, in the page's own order. Values are left out, so a fill doesn't change it. A taf's steps
// name the read they were built from: refs restart on each new document,
// so after a navigation a ref can name another element, and a step is run
// only on the page it was read from.
func Read(p Page) string {
	h := sha256.New()
	put := func(parts ...string) {
		for _, x := range parts {
			fmt.Fprintf(h, "%d:%s", len(x), x)
		}
		h.Write([]byte{'\n'})
	}
	put("page", strings.SplitN(p.URL, "#", 2)[0], p.Title)
	for _, f := range p.Fields {
		// A select's options are part of what a step picks from: a list that
		// reloads under the same ref and label is another field.
		put(append([]string{"field", f.Ref, f.Kind, f.Label}, f.Options...)...)
	}
	for _, c := range p.Controls {
		put("control", c.Ref, c.Label)
	}
	for _, l := range p.Links {
		put("link", l.Ref, l.Label, l.URL)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Secret says the field's value is never shown and never typed by an
// agent: a password, a card number or security code, a one-time code.
// TypedFree says that what step types goes into a field of p that isn't a
// person's detail: not one by its input type or autocomplete token
// (Personal), in a form or in none, nor a password, card or code, nor any
// field of a form whose mark says its host alone, whether for the details it
// holds, for a host that can't be read, or with no kinds read. A search box,
// or a field of a form the mark can say ahead, is free; any other step, or a
// field the read doesn't have, isn't.
func TypedFree(p Page, step Step) bool {
	if step.Fill == "" {
		return false
	}
	for _, f := range p.Fields {
		if f.Ref == step.Fill {
			return !f.Personal && !Secret(f) && (f.Form == nil || !f.Form.HostOnly())
		}
	}
	return false
}

func Secret(f Field) bool {
	switch f.Kind {
	case "password", "card", "code":
		return true
	}
	return false
}

// Mask is p with every secret field's value removed and said masked, a
// card number shown anywhere in its title, text, a field's value or a link's
// or control's label replaced by its last four digits, each secret there
// masked (MaskShown: keys, tokens, IBANs, credential addresses; a bare
// key-shaped run near a credential word, a field's label counting; a Bearer
// token and a one-time code's digits), and its
// text cut at a size. The worker masks too;
// this holds whatever it sent.
func Mask(p Page, maxText int) Page {
	out := p
	out.Title = MaskShown(p.Title, "")
	out.Text = MaskShown(p.Text, "")
	// The page's own address and every link's, as the tree read already masks links: a sign-in, reset or magic link's
	// token= or key= never reaches the taf whole.
	out.URL, out.At, out.Wrote = maskAddress(p.URL), "", nil
	if p.Links != nil {
		out.Links = make([]Link, len(p.Links))
		for i, l := range p.Links {
			l.URL, l.At = maskAddress(l.URL), ""
			l.Label = MaskShown(l.Label, "")
			l.MayOrder = ""
			out.Links[i] = l
		}
	}
	if p.Controls != nil {
		out.Controls = make([]Control, len(p.Controls))
		for i, c := range p.Controls {
			c.Label = MaskShown(c.Label, "")
			c.Form, c.Sends = maskForm(c.Form), ""
			c.MayOrder, c.SavedWay = "", false
			out.Controls[i] = c
		}
	}
	out.Fields = make([]Field, len(p.Fields))
	for i, f := range p.Fields {
		if Secret(f) {
			f.Value, f.Masked = "", true
		} else {
			f.Value = MaskShown(f.Value, f.Label)
		}
		f.Form, f.Sends, f.Name = maskForm(f.Form), "", ""
		out.Fields[i] = f
	}
	if maxText > 0 && len(out.Text) > maxText {
		out.Text = out.Text[:maxText] + "\n(cut)"
	}
	if !RefusedReason(out.Refused) {
		out.Refused = ""
	}
	// What the page said of the order goes to the taf only as the hand-over's own field, with its line, never inside
	// the page as sent.
	out.PageSays = ""
	out.Waiting, out.Short = false, false
	out.Truncated = nil
	// The product's raw read is browse_product's to type and answer, never a
	// page's.
	out.Product = nil
	out.ImageHosts = nil
	for _, t := range p.Truncated {
		if (t == "text" || t == "options" || t == "links") && !slices.Contains(out.Truncated, t) {
			out.Truncated = append(out.Truncated, t)
		}
	}
	return out
}

// KeepAddresses puts on masked, which is p masked, the real address behind
// each one that the mask changed (Page.At), for planque alone.
func KeepAddresses(masked *Page, p Page) {
	if masked.URL != p.URL {
		masked.At = p.URL
	}
	for i := range masked.Links {
		if masked.Links[i].URL != p.Links[i].URL {
			masked.Links[i].At = p.Links[i].URL
		}
	}
}

// maskForm is a form mark as a read shows it: its action masked as any
// address is. A mark whose method isn't get, post or dialog, or whose action
// isn't an https address, isn't one: no step can name it. A masked action
// is no address the form sends to, so a step that names it fails at the
// request, never elsewhere. One that says its host alone keeps it only where
// it's a whole https origin, exactly: anything else can't be read.
func maskForm(f *FormMark) *FormMark {
	if f != nil && f.HostOnly() && f.Action == "" && f.Enctype == "" && f.Fields == nil && !f.Search {
		if !httpsOrigin(f.Host) || f.Holds != nil && !formHolds(f.Holds) {
			return &FormMark{}
		}
		return &FormMark{Host: f.Host, Holds: f.Holds}
	}
	if f == nil || !slices.Contains([]string{"get", "post", "dialog"}, f.Method) || !FormFields(*f) {
		return nil
	}
	a := maskAddress(f.Action)
	if !strings.HasPrefix(a, "https://") {
		return nil
	}
	return &FormMark{Method: f.Method, Action: a, Enctype: f.Enctype, Fields: maps.Clone(f.Fields), Search: f.Search}
}

// AnswerURL is an address as an answer may carry it: an https one with its credentials masked (MaskURL) and any card
// number in it masked (MaskText); about:blank as it is; an http one with no user info, query or fragment; any other
// scheme (javascript:, data:, file:) only as its scheme; and "" for one that doesn't read as an address.
func AnswerURL(raw string) string { return answerURL(raw, nil) }

// AnswerURLAsSent is AnswerURL for the page that a taf asked for with the address sent: what it sent stands in it as
// it wrote it, for that same address alone, since those are its own words. A card number is masked in it all the same.
func AnswerURLAsSent(raw, sent string) string { return answerURL(raw, sentAddress(raw, sent)) }

// AnswerURLWritten is AnswerURLAsSent, with the pairs that the page wrote into its address itself (Page.Wrote) as they
// stand: what a page keeps there of what it shows is no key, whatever its name.
func AnswerURLWritten(raw, sent string, wrote []string) string {
	return answerURL(raw, sentAddress(raw, sent).withWrote(raw, wrote))
}

func answerURL(raw string, own *asSent) string {
	if m := maskURL(raw, own); m != "" {
		return MaskText(m)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return ""
	}
	switch {
	case u.Scheme == "about" && u.Opaque == "blank":
		return "about:blank"
	case u.Scheme == "http" && u.Opaque == "":
		u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
		return MaskText(u.String())
	}
	return u.Scheme + ":"
}

// maskAddress is a page's or a link's address as Mask answers it (AnswerURL), and maskedValue for one that doesn't read
// as an address, such as https://…/%zz?token=…, so nothing of it reaches the taf whole.
func maskAddress(raw string) string {
	if raw == "" {
		return ""
	}
	if a := AnswerURL(raw); a != "" {
		return a
	}
	return maskedValue
}

// digitRun is a run of digit groups, with one to three separators between
// two groups (separatorRanges: a space, dot or dash as a card number is
// written; a no-break, narrow no-break, thin or ideographic space as French
// and other typesetting writes one; a line break, a zero-width or bidi
// character, a soft hyphen, any dash, or a combining mark, as a page might
// write one to slip past a check). A digit is any of Unicode's decimal digits
// (digitZeros: ASCII, fullwidth, Arabic-Indic, Devanagari and the rest). It
// has no length limit and no word boundary, so a card number with other
// digits or letters next to it is still inside one run (MaskText). The
// separators are bounded and never a digit, so a run is read in one pass.
// The owner's Chrome reads the same runs (kiff/tafs chrome/src/mask.js,
// DIGIT_RUN), and both are checked against vectors/card-mask.json.
var digitRun = regexp.MustCompile(runPattern())

// runPattern is digitRun's pattern, from the two tables.
func runPattern() string {
	var digits, seps strings.Builder
	for _, z := range digitZeros {
		fmt.Fprintf(&digits, `\x{%X}-\x{%X}`, z, z+9)
	}
	for _, r := range separatorRanges {
		fmt.Fprintf(&seps, `\x{%X}-\x{%X}`, r[0], r[1])
	}
	d := "[" + digits.String() + "]"
	return d + "+(?:[" + seps.String() + "]{1,3}" + d + "+)*"
}

// digitOf is r's value when it's a decimal digit (digitZeros), else -1.
func digitOf(r rune) int {
	if r >= '0' && r <= '9' {
		return int(r - '0')
	}
	// The last block whose zero is at or before r.
	i := sort.Search(len(digitZeros), func(i int) bool { return digitZeros[i] > r }) - 1
	if i >= 0 && r-digitZeros[i] <= 9 {
		return int(r - digitZeros[i])
	}
	return -1
}

// MaskText is text with every card number in it masked to its last four
// digits. A card number is 13 to 19 digits that pass the Luhn check, found in
// a run of digit groups (digitRun) in either of two ways:
//   - the whole run, with a separator between any two digits ("4242 4242 4242
//     4242", "4 2 4 2 …", as a page might write one to slip past a check);
//   - inside a longer run, a stretch of whole groups shaped like a card number
//     (cardShaped), longest first, so one next to an expiry, a code or an
//     order number ("4242424242424242 12/29 123", "Order 12 4242424242424242")
//     is still masked, and the digits beside it stay as written.
//
// Only card-shaped stretches are checked inside a run: prices ("12.99 14.99"),
// phone numbers and dates are groups of one to three digits, and checking any
// stretch of them would mask them often, which typedRefusal and cardInURL
// then refuse. A number that does pass is masked all the same, which costs
// only its digits here. A one-time code is read by the words around it, in
// MaskShown (maskCodes), not here.
func MaskText(s string) string {
	if s == "" {
		return s
	}
	return digitRun.ReplaceAllStringFunc(s, maskRun)
}

// cardShaped says digit groups of these lengths are how a card number is
// written: one group of 13 to 19 digits, four groups of four (with a tail of
// one to three for 17 to 19 digits), or 4-6-5 and 4-6-4.
func cardShaped(lengths []int) bool {
	switch n := len(lengths); {
	case n == 1:
		return lengths[0] >= 13 && lengths[0] <= 19
	case n == 3:
		return lengths[0] == 4 && lengths[1] == 6 && (lengths[2] == 5 || lengths[2] == 4)
	case n == 4 || n == 5:
		for _, l := range lengths[:4] {
			if l != 4 {
				return false
			}
		}
		return n == 4 || lengths[4] >= 1 && lengths[4] <= 3
	}
	return false
}

// maskRun is a run of digit groups with each card number in it masked to
// "•••• " and its last four digits (as ASCII digits, however the page wrote
// them), the rest as written.
func maskRun(run string) string {
	// A group's digits as byte offsets in run, and as ASCII digits: a
	// fullwidth digit is three bytes, so a group's length is its digits.
	type group struct {
		from, to int
		digits   string
	}
	var groups []group
	count := 0 // the run's digits, counted: the whole run is read as one number only when it can be a card's
	for i := 0; i < len(run); {
		r, size := utf8.DecodeRuneInString(run[i:])
		if digitOf(r) < 0 {
			i += size
			continue
		}
		g := group{from: i}
		var d strings.Builder
		for i < len(run) {
			r, size := utf8.DecodeRuneInString(run[i:])
			v := digitOf(r)
			if v < 0 {
				break
			}
			d.WriteByte(byte('0' + v))
			i += size
		}
		g.to, g.digits = i, d.String()
		groups = append(groups, g)
		count += len(g.digits)
	}
	if count >= 13 && count <= 19 {
		var all strings.Builder
		for _, g := range groups {
			all.WriteString(g.digits)
		}
		if d := all.String(); luhn(d) {
			return "•••• " + d[len(d)-4:]
		}
	}
	var b strings.Builder
	written := 0
	for i := 0; i < len(groups); {
		masked := false
		// A card-shaped stretch is at most five groups, so each start costs a
		// bounded check however long the run is.
		for j := min(i+4, len(groups)-1); j >= i; j-- {
			lengths := make([]int, 0, j-i+1)
			d := ""
			for _, g := range groups[i : j+1] {
				lengths = append(lengths, len(g.digits))
				d += g.digits
			}
			if !cardShaped(lengths) || !luhn(d) {
				continue
			}
			b.WriteString(run[written:groups[i].from])
			b.WriteString("•••• " + d[len(d)-4:])
			written, i, masked = groups[j].to, j+1, true
			break
		}
		if !masked {
			i++
		}
	}
	if written == 0 {
		return run
	}
	b.WriteString(run[written:])
	return b.String()
}

// luhn says digits pass the Luhn check, as every card number does.
func luhn(digits string) bool {
	sum, double := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

// payWords are the words of a control that pays or places an order, in
// the languages of the sites tafs use most (en, fr, de, es, it, nl, pt).
// The words are the fallback behind the worker's PlacesOrder fact, and
// the detection errs to refusing: a page that only looks like it pays is
// one browse_act won't submit.
var payWords = regexp.MustCompile(`(?i)\b(` +
	// en
	`pay|pay now|place (your |the |my )?order|buy( it)?( now)?|complete (the |your |my )?(purchase|order|payment)|confirm (and pay|purchase|order|payment)|purchase|subscribe|checkout now|order now|` +
	// fr
	`commander|acheter|payer|payer maintenant|(confirmer|valider|passer|finaliser) (la |ma )?commande|r[ée]gler|` +
	// de
	`kaufen|jetzt kaufen|bestellen|bezahlen|jetzt bezahlen|(zahlungspflichtig|kostenpflichtig) bestellen|bestellung (abschicken|absenden|aufgeben)|kauf abschlie[sß]+en|` +
	// es
	`comprar|comprar ahora|pagar|pagar ahora|realizar (el )?pedido|confirmar (el |la )?(pedido|compra|pago)|finalizar (la )?compra|tramitar pedido|` +
	// it
	`acquista( ora)?|compra( ora)?|paga( ora)?|ordina( ora)?|(conferma|completa) (l'?)?(ordine|acquisto|pagamento)|procedi al pagamento|` +
	// nl
	`kopen|nu kopen|koop nu|betalen|nu betalen|afrekenen|bestelling (plaatsen|bevestigen)|` +
	// pt
	`comprar agora|pagar agora|(finalizar|concluir) (a )?compra|confirmar (o |a )?(pedido|compra|pagamento)|efetuar pagamento|fazer pedido` +
	`)\b`)

// Pays says the control places an order or pays: the worker read it from
// the page, or its words say so.
func Pays(c Control) bool { return c.PlacesOrder || payWords.MatchString(c.Label) }

// paysByFact says a control pays by what it is (a card field in its form, the
// page's own data, a payment provider's button), and by no word.
func paysByFact(c Control) bool { return c.PlacesOrder && !c.OrderWords }

// PaysByFact says p takes a payment by what's on it (a card field, a payment
// frame, a press that places an order by what it is), and by no word.
func PaysByFact(p Page) bool { return paysHere(p) }

// paysHere says p takes a payment by a fact, so nothing on it is pressed but
// by browse_pay.
func paysHere(p Page) bool {
	return p.PaymentFrame || slices.ContainsFunc(p.Fields, func(f Field) bool { return f.Kind == "card" }) ||
		slices.ContainsFunc(p.Controls, paysByFact)
}

// NoTotal is MayOrder's word for a page that shows no total planque can read.
const NoTotal = "no total on the page"

// Shown is p as a taf in the hosted browser reads it: masked, and each control
// and link with what a step that presses it has to say (MayOrder).
func Shown(p Page, maxText int) Page {
	out := Mask(p, maxText)
	for i, l := range p.Links {
		out.Links[i].MayOrder = MayOrder(p, Step{Click: l.Ref})
	}
	for i, c := range p.Controls {
		press := Step{Click: c.Ref}
		out.Controls[i].MayOrder, out.Controls[i].SavedWay = MayOrder(p, press), SavedWay(p, press)
	}
	return out
}

// MayOrder is what step has to say in may_place_an_order: the total p shows,
// or that it shows none, where the press may place an order and nothing tells
// for certain. That's so where the page shows an order's total, where a word on
// the control or in its form's address says so, and for a submit beside a saved
// way to pay. "" for any other step. An address page with its summary and a
// one-page order by invoice look alike, so neither is refused and neither goes
// without its person.
func MayOrder(p Page, step Step) string {
	switch {
	case !orderMarked(p, step) && !SavedWay(p, step):
		return ""
	case p.Checkout == nil || p.Checkout.Total == "":
		return NoTotal
	}
	return strings.TrimSpace(p.Checkout.Total + " " + p.Checkout.Currency)
}

// SavedWay says step submits on a page that shows a saved way to pay, and
// neither a total nor a word says that it orders: its person is asked, and
// told of it.
func SavedWay(p Page, step Step) bool {
	return SavedMethodShown(p) && presses(p, step) && Submitting(p, step) && !orderMarked(p, step)
}

// MayPay says step is refused by the rule of a browser that can't tell a word
// from a fact (OrderFactsContract), and of the owner's own Chrome: a press on a
// page with a total or anything that a word marks, or on such a thing itself.
func MayPay(p Page, step Step) bool {
	return presses(p, step) && (Payment(p) || orderMarked(p, step))
}

// orderMarked says step presses something on a page that shows an order's total,
// or something that a word marks as placing one.
func orderMarked(p Page, step Step) bool {
	return presses(p, step) && (p.Checkout != nil || orderWord(p, step.Ref()))
}

// presses says step clicks a ref the page has, or enters on it.
func presses(p Page, step Step) bool {
	return (step.Click != "" || enters(p, step)) && hasRef(p, step.Ref())
}

// payStep says step on p is a pay: the page takes one by a fact, or the press
// may place an order beside a saved way to pay, which needs no card field.
func payStep(p Page, step Step) bool {
	return paysHere(p) || SavedMethodShown(p) && (p.Checkout != nil || orderWord(p, step.Ref()))
}

// orderWord says a word marks what ref names as placing an order: a control, a
// link, or a field on a page with such a control, since Enter there presses its
// form's own submit, whichever that is.
func orderWord(p Page, ref string) bool {
	return slices.ContainsFunc(p.Fields, func(f Field) bool { return f.Ref == ref }) && slices.ContainsFunc(p.Controls, Pays) ||
		slices.ContainsFunc(p.Controls, func(c Control) bool { return c.Ref == ref && Pays(c) }) ||
		slices.ContainsFunc(p.Links, func(l Link) bool { return l.Ref == ref && Pays(Control{Label: l.Label}) })
}

// Pictured says a picture of p may be taken (the threat model's T3.2): not
// on a page that pays, and not while a card, password or code field holds
// anything.
func Pictured(p Page) bool {
	if Payment(p) {
		return false
	}
	for _, f := range p.Fields {
		if Secret(f) && f.Filled {
			return false
		}
	}
	return true
}

// Payment says p is a payment page: it has a card or security-code field,
// embeds a payment frame, or has a control whose words place an order.
func Payment(p Page) bool {
	if p.PaymentFrame {
		return true
	}
	for _, f := range p.Fields {
		if f.Kind == "card" {
			return true
		}
	}
	for _, c := range p.Controls {
		if Pays(c) {
			return true
		}
	}
	return false
}

// Refuse says why step may not run on p: its code and words, or "" when
// it may. A fill or select of a secret field, a click that pays, any
// click on a control of a payment page (labelled or not, submitting or not: a
// button's effect can't be read from outside), Enter there (pressed, or a line
// break typed key by key into a one-line field), and a ref the page doesn't
// have are refused, and no link is followed there. A page pays by a fact
// (payStep), and a word or a total alone refuses nothing: such a press has to
// say what it may do (MayOrder), and its person is asked.
func Refuse(p Page, step Step) (code, why string) {
	ref := step.Ref()
	switch {
	case step.Back, step.Scroll != "" && ScrollPage(step.Scroll):
		// Nothing on the page is named: where back lands is checked as any
		// page reached is (Allowed).
		return "", ""
	case step.Scroll != "":
		if hasRef(p, ref) {
			return "", ""
		}
		return CodeRefUnknown, "the page has no field, control or link " + ref
	case step.Press != "":
		// A key on a field is typing: never into a secret, card or code field.
		// Enter submits: on a checkout or payment page nothing is, and Enter on
		// a control or link is a click on it.
		for _, f := range p.Fields {
			if f.Ref == ref {
				switch {
				case f.Kind == "card":
					return CodePaymentStep, "a key on " + quote(f.Label) + " would enter card details; the taf never types those, and a card made for the order is entered by the pay"
				case Secret(f):
					return CodeSecretField, "a key on " + quote(f.Label) + " would enter a password or a code; the taf never types those"
				case step.Key == "Enter" && payStep(p, step):
					return CodePaymentStep, "Enter on a payment page may place the order; only browse_pay may"
				}
				return "", ""
			}
		}
		if step.Key == "Enter" {
			return Refuse(p, Step{Click: ref})
		}
		if hasRef(p, ref) {
			return "", ""
		}
		return CodeRefUnknown, "the page has no field, control or link " + ref
	}
	if step.Click != "" {
		for _, c := range p.Controls {
			if c.Ref != ref {
				continue
			}
			switch {
			case paysByFact(c), orderWord(p, ref) && payStep(p, step):
				return CodePaymentStep, "clicking " + quote(c.Label) + " would pay or place an order; only browse_pay may"
			case payStep(p, step):
				return CodePaymentStep, "on a payment page the taf clicks no control (" + quote(c.Label) + "); only browse_pay may"
			}
			return "", ""
		}
		for _, l := range p.Links {
			if l.Ref != ref {
				continue
			}
			// A link can run the page's script instead of going anywhere
			// (href="#" with a handler), so its words are a control's: one
			// that says pay is refused. On a checkout or payment page no link
			// is followed at all: neither its address nor its words can prove
			// that following it places no order (a GET to /place-order).
			if payStep(p, step) {
				return CodePaymentStep, "on a payment page the taf follows no link (" + quote(l.Label) + "): it may place the order; only browse_pay may"
			}
			return "", ""
		}
		return CodeRefUnknown, "the page has no control or link " + ref
	}
	for _, f := range p.Fields {
		if f.Ref != ref {
			continue
		}
		switch {
		case f.Kind == "card":
			return CodePaymentStep, "typing into " + quote(f.Label) + " would enter card details; the taf never types those, and a card made for the order is entered by the pay"
		case Secret(f):
			return CodeSecretField, "typing into " + quote(f.Label) + " would enter a password or a code; the taf never types those"
		case step.Keys && f.Kind != "textarea" && strings.ContainsAny(step.Value, "\r\n") && payStep(p, step):
			// A line break typed key by key into a one-line field is an Enter
			// there: refused where a pressed Enter is.
			return CodePaymentStep, "a line break typed into " + quote(f.Label) + " is Enter: on a payment page it may place the order; only browse_pay may"
		}
		return "", ""
	}
	return CodeRefUnknown, "the page has no field " + ref
}

// Matches says why step's words for its ref aren't the page's: its code
// and words, or "" when they are. A step names its ref by the label the read
// gave it (spaces folded, case kept), says submits: true exactly when the step
// submits, as the page decides (Submitting), and to: the host a link goes to.
// A control or link with no words is never named: the owner couldn't read
// what it is. Those are what a held call shows the owner, so a taf that names
// a step otherwise than the page does, by mistake or not, runs nothing: the
// owner signed the words, and the words are checked. A scroll, back and a ref
// the page doesn't have (Refuse's) are let through. The owner's Chrome checks
// the same rules on its side (kiff/tafs chrome/src/guard.js `mismatch`), case
// for case in vectors/browser-acts.json.
func Matches(p Page, step Step) (code, why string) {
	ref := step.Ref()
	if ref == "" || step.Scroll != "" {
		if len(step.Form) > 0 {
			return CodeFormMismatch, "back and a scroll send no form: form goes with the act that submits one"
		}
		return "", ""
	}
	if want, saved := MayOrder(p, step), SavedWay(p, step); step.MayOrder != want || step.SavedWay != saved {
		if want == "" {
			return CodeLabelMismatch, ref + " isn't one that may place an order on this page: leave may_place_an_order and saved_way_to_pay out"
		}
		also := ""
		if saved {
			also = " and saved_way_to_pay: true"
		}
		return CodeMayOrder, fmt.Sprintf("%s may place an order, so its person is asked about this press each time: say may_place_an_order: %q%s in the step", ref, want, also)
	}
	label := func(kind, want string) (string, string) {
		if sameWords(step.Label, want) {
			return "", ""
		}
		return CodeLabelMismatch, fmt.Sprintf("%s is the %s %q on this page, not %q: give each step the label the read gives its ref", ref, kind, want, step.Label)
	}
	enter := enters(p, step)
	for _, f := range p.Fields {
		if f.Ref != ref {
			continue
		}
		// Enter in a field submits its form on most pages, and so does a line
		// break typed key by key into a field of one line; a fill into a personal field sends it.
		sends := enter || step.Fill != "" && f.Personal
		switch {
		case step.To != "":
			return CodeLabelMismatch, ref + " is a field: to goes with a link"
		case sends && !step.Submits:
			return CodeLabelMismatch, fmt.Sprintf("%s (%q) sends what's in it: say submits: true", ref, f.Label)
		case !sends && step.Submits:
			return CodeLabelMismatch, ref + " is a field: submits goes with a control, Enter, or a personal field's fill"
		}
		// A field sends its form on Enter only: a personal field's fill
		// submits, but sends no form.
		if code, why := formOff(step, ref, f.Form, enter); code != "" {
			return code, why
		}
		return label("field", f.Label)
	}
	for _, c := range p.Controls {
		if c.Ref != ref {
			continue
		}
		// A control sends on a click when the page marks it, or on Enter.
		// Escape or an arrow on "Send" activates nothing, so that step leaves
		// submits out.
		sends := step.Click != "" && ControlSubmits(c) || enter
		switch {
		case strings.TrimSpace(c.Label) == "":
			return CodeLabelMismatch, ref + " has no words on the page, so the owner couldn't read what it is: a step never names it"
		case step.To != "":
			return CodeLabelMismatch, ref + " is a control: to goes with a link"
		case sends && !step.Submits:
			return CodeLabelMismatch, fmt.Sprintf("%s (%q) submits: say submits: true", ref, c.Label)
		case !sends && step.Submits:
			return CodeLabelMismatch, fmt.Sprintf("%s (%q) submits nothing: leave submits out", ref, c.Label)
		}
		if code, why := formOff(step, ref, c.Form, sends); code != "" {
			return code, why
		}
		return label("control", c.Label)
	}
	for _, l := range p.Links {
		if l.Ref != ref {
			continue
		}
		host := ""
		if u, err := url.Parse(l.URL); err == nil {
			host = strings.ToLower(u.Hostname())
		}
		switch {
		case strings.TrimSpace(l.Label) == "":
			return CodeLabelMismatch, ref + " has no words on the page, so the owner couldn't read what it is: a step never names it"
		case enter && !step.Submits:
			return CodeLabelMismatch, "Enter on " + ref + " counts as submitting: say submits: true"
		case step.Submits && !enter:
			return CodeLabelMismatch, ref + " is a link: submits goes with a control"
		case len(step.Form) > 0:
			return CodeFormMismatch, ref + " is a link: form goes with the act that submits one"
		case !strings.EqualFold(strings.TrimSpace(step.To), host):
			return CodeLabelMismatch, fmt.Sprintf("%s (%q) goes to %s: say to: %q", ref, l.Label, host, host)
		}
		return label("link", l.Label)
	}
	return "", ""
}

// SendsTo is the read's mark of the form step sends on p: nil for a step that
// submits none, and for a dialog's, which sends nothing. Its Origin is where
// the form goes, "" where that can't be read.
func SendsTo(p Page, step Step) *FormMark {
	if !Submitting(p, step) {
		return nil
	}
	ref := step.Ref()
	var mark *FormMark
	for _, c := range p.Controls {
		if c.Ref == ref {
			mark = c.Form
		}
	}
	if enters(p, step) {
		for _, f := range p.Fields {
			if f.Ref == ref {
				mark = f.Form
			}
		}
	}
	if mark == nil || mark.Method == "dialog" {
		return nil
	}
	return mark
}

// OutOfSearch says why step, a fill, isn't of the search that a step after it
// sends (search: true in its form): form_mismatch and why, or "" where it is,
// or no later step names one. A search may run with nobody asked, so its words
// go in that form's own field of one line and nowhere else on the page: a
// message box beside it, or another form's field, could be sent by the page's
// own script. Only such a field has a form's mark in the read of either
// browser, and it's the mark the step names.
func OutOfSearch(p Page, step Step, after []Step) (code, why string) {
	if step.Fill == "" {
		return "", ""
	}
	for _, st := range after {
		if f, ok := SaidForm(st.Form); !ok || !f.Search {
			continue
		}
		if !slices.ContainsFunc(p.Fields, func(f Field) bool {
			return f.Ref == step.Fill && f.Form != nil && SameForm(*f.Form, st.Form)
		}) {
			return CodeFormMismatch, step.Fill + " isn't the field of the search that " + st.Ref() + " sends: fill that form's own field, or leave search out of the form the step names"
		}
	}
	return "", ""
}

// httpsOrigin says raw is a whole https origin and no more, as a browser
// writes one: no path, query or name in it.
func httpsOrigin(raw string) bool {
	return strings.HasPrefix(raw, "https://") && Origin(raw) == raw
}

// formOff says why a step's form isn't what its submit sends: form_mismatch
// and why, or "" when the step says no form. Only an act that sends a form
// says one (sends), on a ref the read marks (mark), and exactly that mark
// (SameForm). The owner's Chrome checks the same (chrome/src/guard.js
// `formOff`, the vector's form_steps).
func formOff(step Step, ref string, mark *FormMark, sends bool) (code, why string) {
	switch {
	case len(step.Form) == 0 && sends && mark != nil && mark.HostOnly() && len(mark.Holds) > 0:
		// What a form holds of a person is read where it's named: a step that
		// sends one names its mark, to the page's own host as to any other.
		b, _ := json.Marshal(mark)
		return CodeFormMismatch, fmt.Sprintf("%s sends a form that holds %s: say form: %s in the step", ref, strings.Join(mark.Holds, ", "), b)
	case len(step.Form) == 0:
		return "", ""
	case !sends:
		return CodeFormMismatch, ref + " sends no form here: form goes with the act that submits one"
	case mark == nil:
		return CodeFormMismatch, ref + " has no form a step may name"
	case mark.HostOnly() && mark.Host == "":
		return CodeFormMismatch, ref + " sends its form where it can't be read, so no step names it"
	case !SameForm(*mark, step.Form):
		said := string(step.Form)
		if len(said) > 300 {
			said = said[:300] + "…"
		}
		// The read's mark whole, every key it has, as the owner's Chrome says it: one cut to its method and action reads the
		// same as a step that left out its enctype and fields, and a taf can't see what to mend.
		sends, _ := json.Marshal(mark)
		return CodeFormMismatch, fmt.Sprintf("%s sends %s, not %s", ref, sends, said)
	}
	return "", ""
}

// SameForm says said, a step's form as written, is exactly mark: an object
// with method and action, each a string equal to the mark's (get in lower
// case, the same action), with enctype and fields exactly the mark's when
// it has them, or the host of a mark that says it alone, and no other key.
// A step may leave search out, and is then no search to whoever decides on
// it. It never says it of a form whose page doesn't.
func SameForm(mark FormMark, said json.RawMessage) bool {
	f, ok := SaidForm(said)
	mark.Search = mark.Search && f.Search
	return ok && f.Same(mark)
}

// SaidForm is a step's form as a mark, when it is one: an object with a
// string method and action and nothing else, or with also a string
// enctype and fields of whole counts (FormFields), those four with search:
// true or counts of small numbers or neither, or with a whole https
// origin as its host and nothing else but the kinds it holds (FormHolds).
// The worker holds a submit to it once Matches has found it to be the read's.
func SaidForm(said json.RawMessage) (FormMark, bool) {
	var m map[string]json.RawMessage
	if len(said) == 0 || json.Unmarshal(said, &m) != nil || !slices.Contains([]int{1, 2, 4, 5}, len(m)) {
		return FormMark{}, false
	}
	var f FormMark
	if _, host := m["host"]; host {
		if json.Unmarshal(m["host"], &f.Host) != nil || !httpsOrigin(f.Host) {
			return FormMark{}, false
		}
		if len(m) == 1 {
			return f, true
		}
		if raw, said := m["holds"]; !said || len(m) != 2 || json.Unmarshal(raw, &f.Holds) != nil || !formHolds(f.Holds) {
			return FormMark{}, false
		}
		return f, true
	}
	if json.Unmarshal(m["method"], &f.Method) != nil || json.Unmarshal(m["action"], &f.Action) != nil {
		return FormMark{}, false
	}
	if len(m) == 5 {
		if raw, said := m["counts"]; said {
			if json.Unmarshal(raw, &f.Counts) != nil || len(f.Counts) == 0 {
				return FormMark{}, false
			}
		} else if f.Search = string(m["search"]) == "true"; !f.Search {
			return FormMark{}, false
		}
	}
	if len(m) >= 4 {
		var fields map[string]json.RawMessage
		if json.Unmarshal(m["enctype"], &f.Enctype) != nil || json.Unmarshal(m["fields"], &fields) != nil || fields == nil {
			return FormMark{}, false
		}
		f.Fields = make(map[string]int, len(fields))
		for name, raw := range fields {
			n, err := strconv.Atoi(string(raw))
			if err != nil {
				return FormMark{}, false
			}
			f.Fields[name] = n
		}
		if !FormFields(f) {
			return FormMark{}, false
		}
	}
	return f, true
}

// enters says a step sends a line: Enter pressed, or a value typed key by
// key that carries a line break into a field of one line. In a textarea of
// the page a line break is text, as the page types it.
func enters(p Page, s Step) bool {
	if s.Press != "" {
		return s.Key == "Enter"
	}
	text := func(f Field) bool { return f.Ref == s.Fill && f.Kind == "textarea" }
	return s.Fill != "" && s.Keys && strings.ContainsAny(s.Value, "\r\n") && !slices.ContainsFunc(p.Fields, text)
}

// ControlSubmits says a control submits, as the page decides: the read
// marks it (a form's submit), or its own words are a refused word or one
// that sends or books (SubmitsByName).
func ControlSubmits(c Control) bool {
	return c.Submits || SubmitsByName(c.Label)
}

// Submitting says step submits, as the page decides and never as the step
// declares: a click on a control that submits (ControlSubmits), any Enter,
// or a fill into a personal field.
func Submitting(p Page, step Step) bool {
	if enters(p, step) {
		return true
	}
	ref := step.Ref()
	if step.Click != "" {
		for _, c := range p.Controls {
			if c.Ref == ref {
				return ControlSubmits(c)
			}
		}
		return false
	}
	if step.Fill != "" {
		for _, f := range p.Fields {
			if f.Ref == ref {
				return f.Personal
			}
		}
	}
	return false
}

// sameWords says a and b are the same words: spaces folded, case kept.
func sameWords(a, b string) bool {
	return strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
}

// hasRef says ref is one of the page's fields, controls or links.
func hasRef(p Page, ref string) bool {
	for _, f := range p.Fields {
		if f.Ref == ref {
			return true
		}
	}
	for _, c := range p.Controls {
		if c.Ref == ref {
			return true
		}
	}
	for _, l := range p.Links {
		if l.Ref == ref {
			return true
		}
	}
	return false
}

func quote(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "that control"
	}
	return fmt.Sprintf("%q", s)
}

var siteName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// CheckSite says name is a site a grant may list: a host name, lower
// case, no scheme, port or path, and not a local one.
func CheckSite(name string) error {
	if !siteName.MatchString(name) {
		return fmt.Errorf("%q isn't a site: a host name such as shop.example, no scheme, port or path", name)
	}
	if local(name) {
		return fmt.Errorf("%q isn't a public site", name)
	}
	// A shared host or a registry's suffix covers every owner's site under
	// it: a grant names one owner's site instead.
	if PublicSuffix(name) {
		return fmt.Errorf("%q is a shared domain, where anyone can have a site (the Public Suffix List): name the one site, such as shop.%s", name, name)
	}
	return nil
}

// local says host is one a browser never goes to on a taf's behalf: an
// address written out, or a name that is local by convention. A name that
// resolves to a private address is refused by the worker's egress, which
// sees the address (egress.Public).
func local(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return !egress.Public(ip)
	}
	if host == "localhost" || !strings.Contains(host, ".") {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home", ".lan", ".corp", ".intranet", ".arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// Allowed says why raw isn't a URL the grant may open: its code and words,
// or "" when it is. sites, when given, are the only hosts (and their
// subdomains) the grant reaches. With none, as for a grant asked before a
// site list was required (which planque refuses earlier, at every call),
// any public site but those AnySiteRefused names: defense in depth.
func Allowed(raw string, sites []string) (code, why string) {
	host, code, why := hostAllowed(raw)
	if code != "" {
		return code, why
	}
	if len(sites) == 0 {
		if why := AnySiteRefused(host); why != "" {
			return CodeSiteNotListed, why
		}
		return "", ""
	}
	for _, s := range sites {
		if host == s || strings.HasSuffix(host, "."+s) {
			return "", ""
		}
	}
	return CodeSiteNotListed, host + " isn't one of the sites this connection may use (" + strings.Join(sites, ", ") + ")"
}

// hostAllowed is raw's host, lower case and with no trailing dot, when it's
// a URL a browser may open on a taf's behalf at all: https, with a host and
// no user info, a name in ASCII, never an address or a local name. Otherwise
// its code and words.
func hostAllowed(raw string) (host, code, why string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", CodeBadURL, "the URL must be https, with a host and no user info"
	}
	// A browser reads another script's full stop as a dot (UTS 46), so a
	// host is checked as it will read it; any other non-ASCII name is
	// refused, a site's name being given in ASCII (its xn-- form).
	host = strings.TrimSuffix(strings.ToLower(ideographicDots.Replace(u.Hostname())), ".")
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil || endsInANumber(host) {
		return "", CodeAddressPrivate, "the browser opens sites by name, never an address"
	}
	for _, r := range host {
		if r > 0x7f {
			return "", CodeBadURL, "the site's name must be in ASCII (its xn-- form)"
		}
	}
	if local(host) {
		return "", CodeAddressPrivate, host + " is a local name, not a site"
	}
	return host, "", ""
}

// ideographicDots are the full stops a browser reads as a dot in a host.
var ideographicDots = strings.NewReplacer("\u3002", ".", "\uff0e", ".", "\uff61", ".")

// endsInANumber says a browser reads host as an IPv4 address, as the URL
// standard does when its last label is a number: decimal, octal (a leading
// 0) or hexadecimal (0x), so 127.1, 0x7f.1 and 0177.0.0.1 are addresses.
func endsInANumber(host string) bool {
	labels := strings.Split(host, ".")
	last := labels[len(labels)-1]
	if last == "" {
		return false
	}
	if strings.HasPrefix(last, "0x") {
		last = last[2:]
		return strings.Trim(last, "0123456789abcdef") == ""
	}
	return strings.Trim(last, "0123456789") == ""
}

// Origin is a URL's scheme, host and port, the port left out where it's the
// scheme's own; "" when it names no host. Another port or scheme of one host is
// another place to send to, and so is another subdomain: nothing is cut to a
// registrable domain.
func Origin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Host), u.Port()
	if port == "" || scheme == "https" && port == "443" || scheme == "http" && port == "80" {
		host = strings.TrimSuffix(host, ":"+port)
	}
	return scheme + "://" + host
}

// Site is the host a URL names, lower case; "" when it isn't a URL.
func Site(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
