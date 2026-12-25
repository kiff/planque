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
	// Forms are the fields and values of each form that takes a mark, by the
	// mark's digest. Fields are all the page's: what a submit whose form
	// takes no mark is compared by.
	Forms  map[string]string `json:"forms,omitempty"`
	Fields string            `json:"fields"`
	// Checkout is the checkout as read: its lines, its total, where it goes.
	Checkout string `json:"checkout"`
}

// shownPart is one field, control or link of a shown read: its ref, its kind,
// and the form it sends, "" when that takes no mark.
type shownPart struct {
	Ref  string `json:"r"`
	Kind string `json:"k"`
	Form string `json:"f,omitempty"`
}

// skShownRead is where a read shown to g's taf is kept, its showings under it:
// beside its latest.
func skShownRead(g *Grant, read string) string { return skChromeRead(g) + "#SHOWN#" + read }

// shownAs is page as shown, with its digests under salt.
func shownAs(page browser.Page, salt string) shownRead {
	digest := func(v any) string {
		b, _ := json.Marshal(v)
		sum := sha256.Sum256(append([]byte(salt+"\n"), b...))
		return hex.EncodeToString(sum[:12])
	}
	form := func(m *browser.FormMark) string {
		if m == nil {
			return ""
		}
		return digest(m)
	}
	r := shownRead{Salt: salt, Where: digest(pageWhere(page.URL)), Pays: pagePays(page), Forms: map[string]string{}}
	// A field as a submit sends it: what it is, and what's in it. A secret
	// one says only whether it's filled, since its value is never read.
	type held struct {
		Label, Kind, Value string
		Filled             bool
	}
	var all []held
	byForm := map[string][]held{}
	for _, f := range page.Fields {
		h := held{f.Label, f.Kind, f.Value, f.Filled}
		all = append(all, h)
		k := form(f.Form)
		if k != "" {
			byForm[k] = append(byForm[k], h)
		}
		r.Parts = append(r.Parts, shownPart{Ref: f.Ref, Kind: f.Kind, Form: k})
	}
	for _, c := range page.Controls {
		r.Parts = append(r.Parts, shownPart{Ref: c.Ref, Kind: "control", Form: form(c.Form)})
	}
	for _, l := range page.Links {
		r.Parts = append(r.Parts, shownPart{Ref: l.Ref, Kind: "link"})
	}
	for _, p := range r.Parts {
		if p.Form != "" {
			r.Forms[p.Form] = digest(byForm[p.Form])
		}
	}
	r.Fields, r.Checkout = digest(all), digest(page.Checkout)
	return r
}

// part is what ref named on r, or a part with no kind.
func (r shownRead) part(ref string) shownPart {
	if i := slices.IndexFunc(r.Parts, func(p shownPart) bool { return p.Ref == ref }); i >= 0 {
		return r.Parts[i]
	}
	return shownPart{}
}

// sendsAs says a submit by ref now, on the page as now has it, sends what one
// by was sent on r: the same form, the same fields with the same values, and
// the same checkout. now is made with r's own salt.
func (r shownRead) sendsAs(now shownRead, was, ref string) bool {
	a, b := r.part(was), now.part(ref)
	switch {
	case a.Kind == "" || a.Form != b.Form || r.Checkout != now.Checkout:
		return false
	case a.Form == "":
		return r.Fields == now.Fields
	}
	return r.Forms[a.Form] == now.Forms[b.Form]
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
