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
	// Orders says a press on the page may place an order, so each part says
	// what a step that presses it has to say (shownPart's Click and Enter).
	// A read kept before it was known says nothing of it, and asks as before.
	Orders bool `json:"orders,omitempty"`
}

// shownPart is one field, control or link of a shown read: its ref and its
// kind, and two digests of what a press of it sends. Seen is what the read
// shows of that: the form's mark and its fields with their values, or all the
// page's where it takes none; a link's address. Sends is all of it, what the
// page hides and its whole address included, as the browser says it
// (browser.Control.Sends), "" where that browser can't.
type shownPart struct {
	Ref   string `json:"r"`
	Kind  string `json:"k"`
	Seen  string `json:"f,omitempty"`
	Sends string `json:"s,omitempty"`
	// Click and Enter are what a step that presses the part, by a click or by
	// Enter, has to say of an order (browser.MayOrder and browser.SavedWay), as a
	// digest, "" where such a press may place none.
	Click string `json:"oc,omitempty"`
	Enter string `json:"oe,omitempty"`
}

// saltedDigest is v's digest under salt: a read's own, so it says nothing of
// what it's made from to anybody who doesn't have the value.
func saltedDigest(salt string, v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(append([]byte(salt+"\n"), b...))
	return hex.EncodeToString(sum[:12])
}

// orderSaid is what a step says of an order, as r keeps it: "" for nothing.
func (r shownRead) orderSaid(mayOrder string, saved bool) string {
	if mayOrder == "" && !saved {
		return ""
	}
	return saltedDigest(r.Salt, []any{"order", mayOrder, saved})
}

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
		r.Parts = append(r.Parts, shownPart{Ref: f.Ref, Kind: f.Kind, Seen: seen(f.Form), Sends: sends(f.Sends)})
	}
	for _, c := range page.Controls {
		r.Parts = append(r.Parts, shownPart{Ref: c.Ref, Kind: "control", Seen: seen(c.Form), Sends: sends(c.Sends)})
	}
	for _, l := range page.Links {
		at := digest(l.URL)
		r.Parts = append(r.Parts, shownPart{Ref: l.Ref, Kind: "link", Seen: at, Sends: at})
	}
	for i := range r.Parts {
		click, enter := browser.Step{Click: r.Parts[i].Ref}, browser.Step{Press: r.Parts[i].Ref, Key: "Enter"}
		if r.Parts[i].Kind != "control" && r.Parts[i].Kind != "link" {
			click = browser.Step{}
		}
		r.Parts[i].Click = r.orderSaid(browser.MayOrder(page, click), browser.SavedWay(page, click))
		r.Parts[i].Enter = r.orderSaid(browser.MayOrder(page, enter), browser.SavedWay(page, enter))
		r.Orders = r.Orders || r.Parts[i].Click != "" || r.Parts[i].Enter != ""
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
