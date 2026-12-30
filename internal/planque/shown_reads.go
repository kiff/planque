package planque

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// shownKept is how long a page as shown to a taf stays the one a late yes is
// compared with: the longest a held call may wait for its owner.
const shownKept = 7 * 24 * time.Hour

// shownRead is a page as a taf was shown it, as far as a step built on it
// needs: what each ref named, and what each submit would have sent. A call
// held for its owner is signed on this page, and approvedRebind compares it
// with the page the yes lands on. It holds no words of the page and nothing
// typed on it: the address, the fields' values and the checkout are digests,
// salted for this read alone.
type shownRead struct {
	Salt string `json:"salt"`
	// Where is the page's scheme, host and path.
	Where string `json:"where"`
	// Pays: the page took a payment as read (pagePays).
	Pays  bool        `json:"pays,omitempty"`
	Parts []shownPart `json:"parts,omitempty"`
	// Checkout is the checkout as read: its lines, its total, where it goes.
	Checkout string `json:"checkout"`
	// Page is the read's structure as the taf was shown it (shownStructure),
	// for KIFF's question before a call waits for its person (ready_call.go):
	// no page text and no value, and a person's own detail as a digest. Kept
	// for the hosted browser alone; a read kept before it has none, and a call
	// on it is asked to read again.
	Page *browser.Page `json:"page,omitempty"`
}

// shownPart is one field, control or link of a shown read: its ref and its
// kind, and two digests of what a press of it sends. Seen is what the read
// shows of that: the form's mark and its fields with their values, or all the
// page's where it takes none; a link's address. Sends is all of it, what the
// page hides and its whole address included, as the browser says it
// (browser.Control.Sends), "" where that browser can't. Held: a field that
// would send a value as read (one filled in or chosen, with a name, never a
// secret, a box or a radio: a field with no name is never sent), so a press of
// its form sends it whoever wrote it; the value itself is never kept.
type shownPart struct {
	Ref   string `json:"r"`
	Kind  string `json:"k"`
	Seen  string `json:"f,omitempty"`
	Sends string `json:"s,omitempty"`
	Held  bool   `json:"h,omitempty"`
}

// saltedDigest is v's digest under salt: a read's own, so it says nothing of
// what it's made from to anybody who doesn't have the value.
func saltedDigest(salt string, v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(append([]byte(salt+"\n"), b...))
	return hex.EncodeToString(sum[:12])
}

// labelDigest is a label kept as a digest under salt: its words as
// browser.Matches compares them (spaces folded), so a step's label digested
// the same way is the same label.
func labelDigest(salt, label string) string {
	return "#" + saltedDigest(salt, []any{"label", strings.Join(strings.Fields(label), " ")})
}

// personalLabel says a field's label may be a person's own detail, so it's
// kept as a digest: the field is personal, or it's a choice among saved ones
// (a checkout's saved address, card or name as a radio's or an option's
// label), or a card's.
func personalLabel(f browser.Field) bool {
	return f.Personal || f.Kind == "radio" || f.Kind == "option" || f.Kind == "card" || f.Kind == "select"
}

// shownStructure is page as far as browser.Matches and orderAsk read it, to be
// kept with its read: each field's, control's and link's ref, kind, label and
// form mark, whether a field is personal or a control submits or places an
// order, a link's host, and the checkout's total. No page text, no value, no
// option, and a label that may be a person's own detail only as a digest.
// SavedMethodShown reads the page's text for a saved card's last digits, so
// that one fact is kept as a mark of its own in place of the text.
func shownStructure(page browser.Page, salt string) *browser.Page {
	out := &browser.Page{}
	if browser.SavedMethodShown(page) {
		out.Text = savedWayMark
	}
	for _, f := range page.Fields {
		k := browser.Field{Ref: f.Ref, Kind: f.Kind, Label: f.Label, Personal: f.Personal, Form: f.Form}
		if personalLabel(f) && strings.TrimSpace(f.Label) != "" {
			k.Label = labelDigest(salt, f.Label)
		}
		out.Fields = append(out.Fields, k)
	}
	for _, c := range page.Controls {
		out.Controls = append(out.Controls, browser.Control{Ref: c.Ref, Label: c.Label, Submits: c.Submits, PlacesOrder: c.PlacesOrder, OrderWords: c.OrderWords, Form: c.Form})
	}
	for _, l := range page.Links {
		host := ""
		if u, err := url.Parse(l.URL); err == nil {
			host = u.Hostname()
		}
		out.Links = append(out.Links, browser.Link{Ref: l.Ref, Label: l.Label, URL: "https://" + host + "/"})
	}
	if page.Checkout != nil {
		out.Checkout = &browser.Checkout{Total: page.Checkout.Total, Currency: page.Checkout.Currency}
	}
	return out
}

// savedWayMark stands in a kept structure's text for a saved way to pay that
// the page showed (browser.SavedMethodShown reads it as such).
const savedWayMark = "•••• 0000"

// skShownRead is where a read shown to g's taf is kept, its showings under it:
// beside its latest.
func skShownRead(g *Grant, read string) string { return skChromeRead(g) + "#SHOWN#" + read }

// shownAs is page as shown, with its digests under salt.
func shownAs(page browser.Page, salt string) shownRead {
	digest := func(v any) string { return saltedDigest(salt, v) }
	sends := func(said string) string {
		if said == "" {
			return ""
		}
		return digest(said)
	}
	r := shownRead{Salt: salt, Where: digest(pageWhere(page.URL)), Pays: pagePays(page), Checkout: digest(page.Checkout)}
	// A field as a submit sends it: what it is, and what's in it. A secret
	// one says only whether it's filled, since its value is never read.
	type held struct {
		Label, Kind, Value string
		Filled             bool
	}
	byForm := map[string][]held{}
	for _, f := range page.Fields {
		h := held{f.Label, f.Kind, f.Value, f.Filled}
		byForm[""] = append(byForm[""], h)
		if f.Form != nil {
			byForm[digest(f.Form)] = append(byForm[digest(f.Form)], h)
		}
	}
	seen := func(m *browser.FormMark) string {
		if m == nil {
			return digest([]any{nil, byForm[""]})
		}
		return digest([]any{m, byForm[digest(m)]})
	}
	for _, f := range page.Fields {
		held := f.Value != "" && f.Name != "" && !browser.Secret(f) && f.Kind != "checkbox" && f.Kind != "radio"
		r.Parts = append(r.Parts, shownPart{Ref: f.Ref, Kind: f.Kind, Seen: seen(f.Form), Sends: sends(f.Sends), Held: held})
	}
	for _, c := range page.Controls {
		r.Parts = append(r.Parts, shownPart{Ref: c.Ref, Kind: "control", Seen: seen(c.Form), Sends: sends(c.Sends)})
	}
	for _, l := range page.Links {
		at := digest(l.URL)
		r.Parts = append(r.Parts, shownPart{Ref: l.Ref, Kind: "link", Seen: at, Sends: at})
	}
	return r
}

// part is what ref named on r, or a part with no kind.
func (r shownRead) part(ref string) shownPart {
	if i := slices.IndexFunc(r.Parts, func(p shownPart) bool { return p.Ref == ref }); i >= 0 {
		return r.Parts[i]
	}
	return shownPart{}
}

// How a late yes's page stands to the one it was given on, for the log.
const (
	lateSame   = "same"          // it runs: all that the press sends is as it was
	lateMoved  = "changed"       // what the read shows isn't as it was
	lateHidden = "hidden_change" // only what the page doesn't show has changed
	lateUnsaid = "unsaid"        // the page moved, and its browser doesn't say what it hides
)

// sendsAs is whether a press of ref now, on the page as now has it, sends all
// that one of was sent on r, and over the same checkout. now is made with r's
// own salt. moved says that the page reads otherwise now: a browser that can't
// say what the page hides is taken at the read's word only where it doesn't.
func (r shownRead) sendsAs(now shownRead, was, ref string, moved bool) string {
	a, b := r.part(was), now.part(ref)
	switch {
	case a.Kind == "" || a.Seen != b.Seen || r.Checkout != now.Checkout:
		return lateMoved
	case a.Sends == "" && b.Sends == "" && !moved:
		return lateSame
	case a.Sends == "" || b.Sends == "":
		return lateUnsaid
	case a.Sends != b.Sends:
		return lateHidden
	}
	return lateSame
}

// shownHead is what's kept of a read beside its showings: the salt they all
// digest by, and whether it was shown more than one way. A read leaves values
// out, so one read can be shown with other values in it, or another total.
type shownHead struct {
	Salt string `json:"salt"`
	Only string `json:"only"`
	More bool   `json:"more,omitempty"`
}

// namedRead is a read as a taf is given it and names it in a call:
// browser.Read's, then the showing it was built on. What the owner signs
// names both, so a page shown again with other values isn't the one a yes is
// for, whatever was shown since.
var namedRead = regexp.MustCompile(`^([0-9a-f]{16})\.([0-9a-f]{12})$`)

// cutShowing is a call's read as browser.Read makes it, and the showing it
// names, "" for none.
func cutShowing(read string) (string, string) {
	if m := namedRead.FindStringSubmatch(read); m != nil {
		return m[1], m[2]
	}
	return read, ""
}

// keepShown keeps page as g's taf is shown it with its refs, for a late yes,
// and is the read the taf is given of it. A page shown again as it was has the
// same one. Only a grant that may act on a page has a showing; one that
// couldn't be kept is given with none, and a late yes on it runs nothing.
func (s *Server) keepShown(ctx context.Context, g *Grant, page browser.Page) string {
	read := browser.Read(page)
	if !slices.ContainsFunc(g.Tools, func(t GrantedTool) bool { return t.Tool == browseAct }) {
		return read
	}
	showing, err := s.putShown(ctx, g, read, page)
	if err != nil {
		s.log().WarnContext(ctx, "shown read not kept", slog.String("grant", g.ID), logerr.Err(err))
		return read
	}
	return read + "." + showing
}

func (s *Server) putShown(ctx context.Context, g *Grant, read string, page browser.Page) (string, error) {
	ttl := s.now().Add(shownKept).Unix()
	var h shownHead
	head, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skShownRead(g, read), &h)
	cond := store.Cond{Ver: &head.Ver}
	if errors.Is(err, errNotFound) {
		salt := make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return "", err
		}
		h.Salt, cond = hex.EncodeToString(salt), store.Cond{NotExists: true}
	} else if err != nil {
		return "", err
	}
	r := shownAs(page, h.Salt)
	// The structure is for KIFF's question before a hosted call waits for its
	// person (ready_call.go); a read in the owner's Chrome keeps no word.
	if !chromeGrant(g) {
		r.Page = shownStructure(page, h.Salt)
	}
	showing := r.name()
	if h.Only == "" {
		h.Only = showing
	}
	h.More = h.More || h.Only != showing
	// The showing first: a head never says of one that it's the only one kept
	// when another is.
	if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skShownRead(g, read) + "#" + showing, TTL: ttl}, r, store.Cond{}); err != nil {
		return "", err
	}
	return showing, putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skShownRead(g, read), Ver: head.Ver + 1, TTL: ttl}, h, cond)
}

// name is the showing's own name: a digest under its salt, so it says nothing
// of what's in the page's fields.
func (r shownRead) name() string {
	b, _ := json.Marshal(r)
	sum := sha256.Sum256(append([]byte(r.Salt+"\nshowing\n"), b...))
	return hex.EncodeToString(sum[:6])
}

// shownNamed is the page g's taf was shown as read, at the showing its call
// names, or nil when it isn't kept. A call that names none has the read's only
// showing, and none when there were several: which one its owner read isn't
// known.
func (s *Server) shownNamed(ctx context.Context, g *Grant, read, showing string) (*shownRead, error) {
	if read == "" {
		return nil, nil
	}
	if showing == "" {
		var h shownHead
		if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skShownRead(g, read), &h); errors.Is(err, errNotFound) || err == nil && h.More {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
		showing = h.Only
	}
	var r shownRead
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skShownRead(g, read)+"#"+showing, &r); errors.Is(err, errNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return &r, nil
}

// pageWhere is an address's scheme, host and path: a page that moved within
// it (its query, its fragment) is the same one.
func pageWhere(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}
