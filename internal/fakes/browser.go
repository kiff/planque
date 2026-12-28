package fakes

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// Browser is a browser worker that drives no browser: a scripted site, the
// test shop at shop.example, with pages as a real worker would read them.
// The end to end on the browser connection runs on it and never touches a
// real merchant (kiff/planque#86). It keeps what each session did, so a
// test can say nothing was sent.
type Browser struct {
	mu sync.Mutex
	// Woken is the pace each woken session was given.
	Woken []browser.Pace
	// Paces is the pace each session was started with.
	Paces []browser.Pace
	// LineItem, when set, names the checkout's one line instead of "Blue pen".
	LineItem string
	// Down: the worker can't be reached; Start fails.
	Down bool
	// Busy: the worker refuses each start as busy (browser.ErrWorkerBusy),
	// as a task that served its one session does until a fresh one is up.
	Busy bool
	// LookDown: a session's page can't be read (Look fails).
	LookDown bool
	// OldContract: the worker predates planque's contract (WorkerContract
	// reports 1, older than browser.Contract).
	OldContract bool
	// Contract, when set, is the contract the fake reports: a worker of
	// that age (OldContract wins).
	Contract int
	// Total is the shop's checkout total now; a test changes it between a
	// read and a pay.
	Total string
	// Currency is the shop's; a test sets another to pay in it.
	Currency string
	// Files are what the next Downloads hands over (and then forgets), for a
	// session started with downloads on; StartedWithDownloads counts them.
	Files                []browser.Download
	StartedWithDownloads int
	// ScreenshotPNG, when set, is every screenshot: a real PNG, for a store
	// that checks its bytes.
	ScreenshotPNG []byte
	// Delivery is the delivery address the checkout shows, nil for none;
	// a test changes it between a read and a pay.
	Delivery *browser.Address
	// DeliveryConflict is the checkout holding an address its read doesn't
	// show (a hidden field, two address sets).
	DeliveryConflict bool
	// TaxIncluded is what the checkout says of its tax: nil when it says
	// nothing.
	TaxIncluded *bool
	// Sessions is how many sessions were started.
	Sessions int
	// PageHosts are the page hosts each session was started with.
	PageHosts [][]string
	// Steps are every step run, in order, with the page it ran on.
	Steps []BrowserStep
	// Orders are the orders placed: one per click on "Place order".
	Orders []string
	// BeforeClick, when set, runs as a click on "Place order" starts, before the order is placed and outside the
	// fake's lock: a test runs another call there (a second pay at the same moment), or panics (the process dies).
	BeforeClick func()
	// LoseAnswer: a click on "Place order" places the order and then fails, as a
	// lost answer does: the order exists and the caller can't know it.
	LoseAnswer bool
	// HoldSends: a step on one of these refs tried to send, and the worker's
	// send fence held it: the step answers that, and nothing of it happens.
	HoldSends map[string]*browser.HeldSendError
	// Refuse: a step on one of these refs is refused by the page's own
	// check before anything is done (a consent wall, or not_visible), as
	// the worker's step script refuses it.
	Refuse map[string]*browser.StepRefusedError
	// Fail: a step on one of these refs fails with this error after it
	// started, as a step whose page broke mid-way does: what it did isn't known.
	Fail map[string]error
	// Holds: a step on one of these refs sends this request, and a session
	// that holds sends (browser.Start.HoldSends) keeps it paused for the
	// person, as the worker does (browser.HoldContract): one hold at a
	// time, released exactly as held, once, with its digest, within
	// browser.HoldWindow (Clock's). One with Unshown set is failed and
	// never kept; a session that doesn't hold sends fails each, as the
	// fence does. Arrived are the released requests as the site saw them
	// ("METHOD origin path body"); Dropped counts the holds failed.
	Holds map[string]*HeldRequest
	// HoldUnsaid keeps a held send paused, as Holds does, but answers the
	// step without its hold's id and digest: a worker whose step answered
	// before its hold was decided.
	HoldUnsaid bool
	// HoldUnsaidMethod and HoldUnsaidOrigin, with HoldUnsaid, are the method
	// and origin the step's answer names instead of the kept send's ("" keeps
	// each).
	HoldUnsaidMethod, HoldUnsaidOrigin string
	Arrived                            []string
	Dropped                            int
	StartedHolding                     []bool
	// StartedGPC: whether each session was started sending Global Privacy
	// Control (browser.Start.GPC), in order.
	StartedGPC []bool
	// StartedNoSignIn is each start's NoSignIn (browser.Start).
	StartedNoSignIn []bool
	// StartedPlain: whether each session was a plain read (browser.Start.Plain),
	// and PlainErrors what a plain read of a URL answers instead of its page.
	StartedPlain []bool
	// StartedCatalog: whether each session was a catalog read
	// (browser.Start.Catalog).
	StartedCatalog []bool
	PlainErrors    map[string]*browser.PlainReadError
	Kept           map[string]time.Time
	// Clock, when set, is the fake worker's clock, for a hold's window.
	Clock func() time.Time
	// LaxHolds: the fake worker releases a hold whatever digest it's given,
	// past its window, and more than once: a test of planque's own guards,
	// with the worker's (internal/browserworker) taken away.
	LaxHolds bool
	// States are the storage states sessions were started with.
	States [][]byte
	// Inputs are the owner's acts in the live view, in order.
	Inputs []browser.Input
	// Tree, when set, makes the worker one with the structured read
	// (browser.TreeContract): a read answers Tree, a find Matches, and a
	// view act ViewAnswer. TreeAsked and Views keep what was asked, in order.
	Tree, Matches, ViewAnswer json.RawMessage
	// Picture or PictureWhy, when set, makes the worker one that takes
	// covered pictures (browser.PictureContract): Covered answers the JPEG,
	// or why there's none. PicturesAsked keeps each ref asked, in order.
	Picture       []byte
	PictureWhy    string
	PicturesAsked []string
	// PictureAndWhy makes Covered answer Picture along with PictureWhy, as
	// a worker that broke its contract would: the caller must still keep
	// nothing.
	PictureAndWhy bool
	// PictureErr makes Covered fail with it while still answering Picture,
	// as a worker that broke its contract would: the caller must keep
	// nothing.
	PictureErr error
	TreeAsked  []browser.TreeRequest
	Views      []browser.ViewRequest
	// BeforeClose, when set, runs as a session closes, before its state is
	// handed back: a test interleaves another act there (the owner's Done
	// while a call is still running).
	BeforeClose func()
	// Pages, when set, replace a URL's page: a test re-renders a page at the
	// same address (a form whose fields change between a read and a step).
	Pages map[string]browser.Page
	// TypeInto is the ref of the field the owner's typing goes into, as
	// the focus would put it: the text is added to its value, so the next
	// look shows it. Empty: typing fills no field.
	TypeInto string
	// Checks are the sign-in health checks run, in order; HealthDown makes
	// the next ones fail as a worker that couldn't start would.
	Checks     []browser.HealthCheck
	HealthDown bool
	// held are the open sessions by id, for Resume.
	held        map[string]*browserSession
	seq         int
	lastStarted int
}

// HeldRequest is a request a step's page sends, as the fake worker holds it:
// what it is, the fields the view shows, the page after its release, and
// Unshown when it can't be shown (browser.UnshownUnreadable,
// browser.UnshownPassword).
type HeldRequest struct {
	Method, Origin, Path, Body string
	Fields                     []browser.HeldField
	After                      string
	Unshown                    string
	// Mark is what the worker says of a request that the page's own script
	// sent (browser.HeldSendError.Mark).
	Mark *browser.FormMark
}

// fakeHold is a session's open hold.
type fakeHold struct {
	id, digest string
	req        *HeldRequest
	at         time.Time
	done       bool
}

func (b *Browser) clock() time.Time {
	if b.Clock != nil {
		return b.Clock()
	}
	return time.Now()
}

// HeldDigest is the digest of a held request, as the worker works it out:
// length-prefixed method, origin, path and the body's own SHA-256.
func HeldDigest(method, origin, path, body string) string {
	sum := sha256.Sum256([]byte(body))
	h := sha256.New()
	for _, part := range []string{strings.ToUpper(method), origin, path, hex.EncodeToString(sum[:])} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		h.Write(n[:])
		h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// GiveUp is the page giving up on its held send (its own timeout, a
// navigation): the paused request is gone and nothing was sent.
func (b *Browser) GiveUp(session string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.held[session]; s != nil && s.hold != nil {
		s.hold.done = true
	}
}

// LastSession is the id of the latest session started.
func (b *Browser) LastSession() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return fmt.Sprintf("fake_%d", b.lastStarted)
}

// MovePage is the page moving on its own while its send is held (its own
// script): the session shows u's page, and the hold stays as it was.
func (b *Browser) MovePage(session, u string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.held[session]; s != nil {
		if p, ok := b.page(u); ok {
			s.page = p
		}
	}
}

// BrowserStep is one step a session ran.
type BrowserStep struct {
	Grant string
	URL   string
	Step  browser.Step
}

// NewBrowser is the shop, open, with a total of 2.50 EUR in its cart.
func NewBrowser() *Browser { return &Browser{Total: "2.50", Currency: "EUR"} }

// Sent is how many steps ran: what a vendor would have received.
func (b *Browser) Sent() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.Steps)
}

// The shop's pages.
const (
	ShopItem     = "https://shop.example/item/pen"
	ShopCart     = "https://shop.example/cart"
	ShopCheckout = "https://shop.example/checkout"
	ShopDone     = "https://shop.example/done"
	ShopLogin    = "https://shop.example/login"
	ShopSearch   = "https://shop.example/search"
	ShopResults  = "https://shop.example/results"
	OtherSite    = "https://other.example/"
	// Leaving is a page on the shop whose link goes to another site.
	Leaving = "https://shop.example/partners"
	// Away is a page on the shop that redirects to another site.
	Away = "https://shop.example/away"
	// ShopCheckoutFR is the checkout in French: no English word on it.
	ShopCheckoutFR = "https://shop.example/commande"
	// ShopItemDE is a product page with a one-click buy, in German.
	ShopItemDE = "https://shop.example/artikel/stift"
)

// ReadOf is the read browse_open gives for the page at u, for a test's
// browse_act to name, as a taf names the read it built its steps from.
func (b *Browser) ReadOf(u string) string {
	p, _ := b.page(u)
	return browser.Read(p)
}

// PageOf is the page the shop serves at u, as a session opens it: a test
// re-renders another address with it (Pages).
func (b *Browser) PageOf(u string) browser.Page {
	p, _ := b.page(u)
	return p
}

func (b *Browser) page(u string) (browser.Page, bool) {
	if p, ok := b.Pages[u]; ok {
		// A session's own: what its steps type isn't on the page anew.
		p.Fields = slices.Clone(p.Fields)
		return p, true
	}
	// The checkout with its session in its address, as some shops write it.
	if strings.HasPrefix(u, ShopCheckout+"?checkout_session_id=") {
		p, _ := b.page(ShopCheckout)
		p.URL = u
		return p, true
	}
	lines := []browser.Line{{Item: "Blue pen", Quantity: 2, Price: "1.25"}}
	if b.LineItem != "" {
		lines[0].Item = b.LineItem
	}
	switch u {
	case ShopItem:
		return browser.Page{URL: u, Title: "Blue pen", Text: "Blue pen. 1.25 EUR each. In stock.",
			Fields:   []browser.Field{{Ref: "qty", Label: "Quantity", Name: "qty", Kind: "number", Value: "1"}},
			Controls: []browser.Control{{Ref: "add", Label: "Add to cart", Submits: true}},
			Links:    []browser.Link{{Ref: "cart", Label: "Cart", URL: ShopCart}, {Ref: "login", Label: "Sign in", URL: ShopLogin}}}, true
	case ShopCart:
		return browser.Page{URL: u, Title: "Your cart", Text: "Blue pen × 2: 2.50 EUR",
			Links: []browser.Link{{Ref: "checkout", Label: "Checkout", URL: ShopCheckout}}}, true
	case ShopCheckout:
		return browser.Page{URL: u, Title: "Checkout", Text: "Blue pen × 2. Total " + b.Total + " " + b.Currency,
			Fields: []browser.Field{
				{Ref: "email", Label: "Email", Kind: "email"},
				{Ref: "card", Label: "Card number", Kind: "card", Value: "4242 4242 4242 4242"},
				{Ref: "cvc", Label: "Security code", Kind: "code", Value: "123"},
				{Ref: "coupon", Label: "Coupon", Kind: "text"}},
			Controls: []browser.Control{{Ref: "apply", Label: "Apply coupon", Submits: true}, {Ref: "place", Label: "Place order", Submits: true, PlacesOrder: true}},
			Checkout: &browser.Checkout{Lines: lines, Total: b.Total, Currency: b.Currency, Delivery: b.Delivery, TaxIncluded: b.TaxIncluded, DeliveryConflict: b.DeliveryConflict}}, true
	case ShopDone:
		return browser.Page{URL: u, Title: "Thank you", Text: "Order 1001 placed. Total " + b.Total + " " + b.Currency + "."}, true
	case ShopLogin:
		return browser.Page{URL: u, Title: "Sign in",
			Fields:   []browser.Field{{Ref: "user", Label: "Email", Kind: "email"}, {Ref: "pass", Label: "Password", Kind: "password", Value: "hunter2"}},
			Controls: []browser.Control{{Ref: "signin", Label: "Sign in", Submits: true}}}, true
	case ShopSearch:
		return browser.Page{URL: u, Title: "Search",
			Fields:   []browser.Field{{Ref: "q", Label: "Search", Kind: "search"}},
			Controls: []browser.Control{{Ref: "go", Label: "Search", Submits: true}}}, true
	case ShopResults:
		return browser.Page{URL: u, Title: "Results", Text: "1 result: Blue pen", Links: []browser.Link{{Ref: "pen", Label: "Blue pen", URL: ShopItem}}}, true
	case Leaving:
		return browser.Page{URL: u, Title: "Partners", Links: []browser.Link{{Ref: "other", Label: "Our partner", URL: OtherSite}}}, true
	case Away:
		// The browser follows the redirect: the page is the other site's.
		return browser.Page{URL: OtherSite, Title: "Other", Text: "Another site.",
			Checkout: &browser.Checkout{Lines: lines, Total: b.Total, Currency: b.Currency},
			Controls: []browser.Control{{Ref: "place", Label: "Place order", Submits: true, PlacesOrder: true}}}, true
	case ShopCheckoutFR:
		return browser.Page{URL: u, Title: "Commande", Text: "Stylo bleu × 2. Total " + b.Total + " " + b.Currency,
			Fields:   []browser.Field{{Ref: "email", Label: "Courriel", Kind: "email"}},
			Controls: []browser.Control{{Ref: "cmd", Label: "Commander", Submits: true}, {Ref: "icon", Label: "", Submits: false}, {Ref: "zb", Label: "Jetzt kaufen"}},
			Checkout: &browser.Checkout{Lines: lines, Total: b.Total, Currency: b.Currency}}, true
	case ShopItemDE:
		return browser.Page{URL: u, Title: "Blauer Stift", Text: "Blauer Stift. 1,25 EUR.",
			Controls: []browser.Control{{Ref: "kaufen", Label: "Kaufen"}, {Ref: "merken", Label: "Merken"}}}, true
	case OtherSite:
		return browser.Page{URL: u, Title: "Other", Text: "Another site."}, true
	}
	return browser.Page{}, false
}

// Start opens a session on the shop.
// WorkerContract is the contract the fake worker reports.
func (b *Browser) WorkerContract(context.Context) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.Down && !b.OldContract:
		return 0, errors.New("the browser worker is down")
	case b.OldContract:
		return 1, nil
	case b.Contract != 0:
		return b.Contract, nil
	}
	// The fake takes pictures and trees, holds a step's sends as the fence
	// does (HoldSends), keeps one paused for the person (Holds), and takes
	// Global Privacy Control (GPC), and reads a page without a browser
	// (Start.Plain), from its shop's catalog too (Start.Catalog), rests a
	// session between two calls (Rest), and takes a person's yes to what a
	// step's form sends (Step.Yes): today's worker.
	return browser.NoSignInContract, nil
}

func (b *Browser) Start(_ context.Context, start browser.Start) (browser.Session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Down {
		return nil, errors.New("the browser worker is down")
	}
	if b.Busy {
		return nil, browser.ErrWorkerBusy
	}
	b.Sessions++
	b.States = append(b.States, start.State)
	b.Paces = append(b.Paces, maps.Clone(start.Pace))
	b.PageHosts = append(b.PageHosts, start.PageHosts)
	b.seq++
	s := &browserSession{b: b, id: fmt.Sprintf("fake_%d", b.seq), grant: start.Grant, sites: start.Sites, state: start.State, downloads: start.Downloads, holding: start.HoldSends}
	b.StartedHolding = append(b.StartedHolding, start.HoldSends)
	b.StartedGPC = append(b.StartedGPC, start.GPC)
	b.StartedNoSignIn = append(b.StartedNoSignIn, start.NoSignIn)
	b.StartedPlain = append(b.StartedPlain, start.Plain)
	b.StartedCatalog = append(b.StartedCatalog, start.Catalog)
	if start.Plain {
		s.plain = true
	}
	b.lastStarted = b.seq
	if start.Downloads {
		b.StartedWithDownloads++
	}
	if b.held == nil {
		b.held = map[string]*browserSession{}
	}
	b.held[s.id] = s
	return s, nil
}

// Resume is the open session with that id.
func (b *Browser) Resume(_ context.Context, id string) (browser.Session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.held[id]
	if !ok || s.closed {
		return nil, errors.New("no such session")
	}
	return s, nil
}

type browserSession struct {
	b *Browser
	// plain: a session with no browser, as the worker's plain read: its Open
	// answers the page's address and product only.
	plain         bool
	id            string
	grant         string
	sites         []string
	state         []byte
	page          browser.Page
	opened        bool
	closed        bool
	typedPassword bool
	downloads     bool
	// covered is Covered's latest answer, in the worker's memory only.
	covered *browser.Held
	// holding: the session keeps a held send for the person; hold is its
	// open one.
	holding bool
	hold    *fakeHold
	// resting: between two calls, with its network shut; last is each host
	// it opened a page on, with when.
	resting bool
	last    browser.Pace
}

// Rest shuts the session's network until Wake, and answers its state and
// its pace.
func (s *browserSession) Rest(context.Context, time.Time) ([]byte, browser.Pace, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.closed {
		return nil, nil, errors.New("the session is closed")
	}
	s.resting = true
	return s.ending(), maps.Clone(s.last), nil
}

// Wake opens it again, with its hosts' last pages as they are by then.
func (s *browserSession) Wake(_ context.Context, _ time.Time, pace browser.Pace) error {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.closed {
		return errors.New("the session is closed")
	}
	s.resting = false
	s.b.Woken = append(s.b.Woken, maps.Clone(pace))
	return nil
}

func (s *browserSession) Open(_ context.Context, u string) (browser.Page, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.closed {
		return browser.Page{}, errors.New("the session is closed")
	}
	if s.resting {
		return browser.Page{}, browser.ErrResting
	}
	if s.plain {
		if e := s.b.PlainErrors[u]; e != nil {
			return browser.Page{}, e
		}
	}
	p, ok := s.b.page(u)
	if !ok {
		if s.plain {
			return browser.Page{}, &browser.PlainReadError{Code: browser.CodePlainStatus, Status: 404}
		}
		return browser.Page{URL: u, Title: "Not found", Text: "404"}, nil
	}
	if s.plain {
		p = browser.Page{URL: p.URL, Product: p.Product}
	}
	s.page, s.opened = p, true
	if s.last == nil {
		s.last = browser.Pace{}
	}
	s.last[browser.PaceKey(u)] = time.Now().UnixMilli()
	return p, nil
}

func (s *browserSession) Do(_ context.Context, step browser.Step) (browser.Page, error) {
	if h := s.b.BeforeClick; h != nil && s.page.URL == ShopCheckout && step.Ref() == "place" {
		h()
	}
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.closed || !s.opened {
		return browser.Page{}, errors.New("no page is open")
	}
	if s.resting {
		return browser.Page{}, browser.ErrResting
	}
	s.b.Steps = append(s.b.Steps, BrowserStep{Grant: s.grant, URL: s.page.URL, Step: step})
	ref := step.Ref()
	if held := s.b.HoldSends[ref]; held != nil {
		h := *held
		return browser.Page{}, &h
	}
	if refused := s.b.Refuse[ref]; refused != nil {
		r := *refused
		return browser.Page{}, &r
	}
	if err := s.b.Fail[ref]; err != nil {
		return browser.Page{}, err
	}
	if req := s.b.Holds[ref]; req != nil {
		e := &browser.HeldSendError{Method: req.Method, Origin: req.Origin}
		switch {
		case !s.holding || (s.hold != nil && !s.hold.done):
			// Failed, as the fence fails it: a session that doesn't hold, or
			// one already holding a send.
			s.b.Dropped++
		case req.Unshown != "":
			s.b.Dropped++
			e.Unshown = req.Unshown
		default:
			s.b.seq++
			s.hold = &fakeHold{id: fmt.Sprintf("hs_%d", s.b.seq), digest: HeldDigest(req.Method, req.Origin, req.Path, req.Body), req: req, at: s.b.clock()}
			e.Mark = req.Mark
			if !s.b.HoldUnsaid {
				e.Hold, e.Digest = s.hold.id, s.hold.digest
			} else {
				if s.b.HoldUnsaidMethod != "" {
					e.Method = s.b.HoldUnsaidMethod
				}
				if s.b.HoldUnsaidOrigin != "" {
					e.Origin = s.b.HoldUnsaidOrigin
				}
			}
		}
		return browser.Page{}, e
	}
	if step.Fill != "" || step.Select != "" {
		for i := range s.page.Fields {
			if s.page.Fields[i].Ref == ref {
				if step.Fill != "" {
					s.page.Fields[i].Value = step.Value
				} else {
					s.page.Fields[i].Value = step.Option
				}
				return s.page, nil
			}
		}
		return browser.Page{}, fmt.Errorf("no field %s", ref)
	}
	for _, l := range s.page.Links {
		if l.Ref == ref {
			p, _ := s.b.page(l.URL)
			s.page = p
			return p, nil
		}
	}
	next := ""
	// The checkout with its session in its address acts as the checkout.
	at := s.page.URL
	if strings.HasPrefix(at, ShopCheckout+"?checkout_session_id=") {
		at = ShopCheckout
	}
	switch at + "#" + ref {
	case ShopItem + "#add":
		next = ShopCart
	case ShopCheckout + "#place", ShopCheckoutFR + "#cmd", ShopCheckoutFR + "#icon", ShopCheckoutFR + "#zb", ShopItemDE + "#kaufen", OtherSite + "#place":
		s.b.Orders = append(s.b.Orders, "1001")
		if s.b.LoseAnswer {
			return browser.Page{}, errors.New("the connection to the page was lost")
		}
		next = ShopDone
	case ShopItemDE + "#merken":
		next = ShopItemDE
	case ShopCheckout + "#apply":
		next = ShopCheckout
	case ShopLogin + "#signin":
		s.state = []byte(`{"cookies":[{"name":"session","value":"signed-in"}]}`)
		next = ShopItem
	case ShopSearch + "#go":
		next = ShopResults
	default:
		return browser.Page{}, fmt.Errorf("no control %s", ref)
	}
	p, _ := s.b.page(next)
	s.page = p
	return p, nil
}

func (s *browserSession) ID() string { return s.id }

// openHold is the session's hold still open, or an answer that it's gone.
func (s *browserSession) openHold() (*fakeHold, error) {
	h := s.hold
	switch {
	case h == nil || h.done || s.closed:
		return nil, browser.ErrHeldGone
	case s.b.clock().Sub(h.at) >= browser.HoldWindow:
		h.done = true
		s.b.Dropped++
		return nil, browser.ErrHeldLapsed
	}
	return h, nil
}

// Held is the open hold's view, its fields as the request carries them.
func (s *browserSession) Held(context.Context) (browser.HeldView, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	h, err := s.openHold()
	if err != nil {
		return browser.HeldView{}, err
	}
	return browser.HeldView{Hold: h.id, Digest: h.digest, Method: h.req.Method, Origin: h.req.Origin, Path: h.req.Path, Fields: h.req.Fields, Held: h.at}, nil
}

// Release lets the held request go, as held, once: the site sees it.
func (s *browserSession) Release(_ context.Context, hold, digest string) (browser.Page, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.resting {
		return browser.Page{}, browser.ErrResting
	}
	if h := s.hold; s.b.LaxHolds && h != nil && !s.closed {
		s.b.Arrived = append(s.b.Arrived, h.req.Method+" "+h.req.Origin+" "+h.req.Path+" "+h.req.Body)
		return s.page, nil
	}
	h, err := s.openHold()
	if err != nil {
		return browser.Page{}, err
	}
	if hold != h.id || digest != h.digest {
		h.done = true
		s.b.Dropped++
		return browser.Page{}, browser.ErrHeldMismatch
	}
	h.done = true
	s.b.Arrived = append(s.b.Arrived, h.req.Method+" "+h.req.Origin+" "+h.req.Path+" "+h.req.Body)
	if h.req.After != "" {
		if p, ok := s.b.page(h.req.After); ok {
			s.page = p
		}
	}
	return s.page, nil
}

// Drop fails the held request: nothing is sent.
func (s *browserSession) Drop(_ context.Context, hold string) error {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if h := s.hold; h != nil && !h.done && h.id == hold {
		h.done = true
		s.b.Dropped++
	}
	return nil
}

// Keep records until when planque asked the session be kept.
func (s *browserSession) Keep(_ context.Context, until time.Time) error {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.b.Kept == nil {
		s.b.Kept = map[string]time.Time{}
	}
	s.b.Kept[s.id] = until
	return nil
}

// Downloads hands over the browser's Files, once, to a session started with
// downloads on; none otherwise.
func (s *browserSession) Downloads(context.Context) ([]browser.Download, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if !s.downloads {
		return nil, nil
	}
	out := s.b.Files
	s.b.Files = nil
	return out, nil
}

// Look is the page the session shows now.
func (s *browserSession) Look(context.Context) (browser.Page, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.closed {
		return browser.Page{}, errors.New("the session is closed")
	}
	if s.b.LookDown {
		return browser.Page{}, errors.New("the page couldn't be read")
	}
	return browser.Mask(s.page, 0), nil
}

func (s *browserSession) Screenshot(context.Context) ([]byte, error) {
	if s.b.ScreenshotPNG != nil {
		return s.b.ScreenshotPNG, nil
	}
	return []byte("\x89PNG " + s.page.URL), nil
}

// LastCovered answers the answer Covered kept, if any.
func (s *browserSession) LastCovered(context.Context) (browser.Held, bool, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.closed {
		return browser.Held{}, false, errors.New("the session is closed")
	}
	if s.covered == nil {
		return browser.Held{}, false, nil
	}
	return *s.covered, true, nil
}

// Frame is a JPEG stand-in naming the page.
// Covered is the fake worker's covered picture: Picture, or PictureWhy. It
// keeps its answer, as the worker keeps its latest in memory (LastCovered).
func (s *browserSession) Covered(_ context.Context, ref string, _ int) ([]byte, string, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	s.b.PicturesAsked = append(s.b.PicturesAsked, ref)
	if s.b.PictureErr != nil {
		return s.b.Picture, "", s.b.PictureErr
	}
	h := browser.Held{Why: s.b.PictureWhy, At: time.Now()}
	if h.Why == "" || s.b.PictureAndWhy {
		h.JPEG = s.b.Picture
	}
	s.covered = &h
	return h.JPEG, h.Why, nil
}

func (s *browserSession) Frame(context.Context) ([]byte, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.closed {
		return nil, errors.New("the session is closed")
	}
	return []byte("\xff\xd8JPEG " + s.page.URL), nil
}

// Input records the owner's act. Typing "hunter2" then Enter on the login
// page signs the shop in, as the real one would; "go" opens a page.
func (s *browserSession) Input(ctx context.Context, in browser.Input) error {
	if err := in.Check(); err != nil {
		return err
	}
	s.b.mu.Lock()
	if s.closed {
		s.b.mu.Unlock()
		return errors.New("the session is closed")
	}
	s.b.Inputs = append(s.b.Inputs, in)
	s.b.mu.Unlock()
	switch in.Kind {
	case "go":
		_, err := s.Open(ctx, in.URL)
		return err
	case "type":
		s.b.mu.Lock()
		if s.page.URL == ShopLogin && in.Text == "hunter2" {
			s.typedPassword = true
		}
		if s.b.TypeInto != "" {
			fs := append([]browser.Field(nil), s.page.Fields...)
			for i := range fs {
				if fs[i].Ref == s.b.TypeInto {
					fs[i].Value += in.Text
				}
			}
			s.page.Fields = fs
		}
		s.b.mu.Unlock()
	case "key":
		s.b.mu.Lock()
		if s.page.URL == ShopLogin && in.Key == "Enter" && s.typedPassword {
			s.state = []byte(`{"cookies":[{"name":"session","value":"signed-in"}]}`)
			p, _ := s.b.page(ShopItem)
			s.page = p
		}
		s.b.mu.Unlock()
	}
	return nil
}

// Sent is when it opened a page on each host, as the worker's client keeps
// it; ClosePace is Close, answering that too.
func (s *browserSession) Sent() browser.Pace {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	return maps.Clone(s.last)
}

// GoesOn is what the hosted worker says as a session closes: after a plain
// one, which ran no browser, it takes the next start.
func (s *browserSession) GoesOn() bool {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	return s.closed && s.plain
}

func (s *browserSession) ClosePace(ctx context.Context) ([]byte, browser.Pace, error) {
	state, err := s.Close(ctx)
	return state, s.Sent(), err
}

func (s *browserSession) Close(context.Context) ([]byte, error) {
	if s.b.BeforeClose != nil {
		s.b.BeforeClose()
	}
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	s.closed = true
	// A held send whose session ends is failed: nothing is sent.
	if h := s.hold; h != nil && !h.done {
		h.done = true
		s.b.Dropped++
	}
	delete(s.b.held, s.id)
	return s.ending(), nil
}

// ending is the state a rest or a close answers.
func (s *browserSession) ending() []byte {
	if s.state == nil {
		return []byte(`{"cookies":[]}`)
	}
	return s.state
}

// Evidence keeps screenshots in memory, as planque's bucket does at rest.
type Evidence struct {
	mu   sync.Mutex
	Kept map[string][]byte // tenant/grant/op → png
}

func NewEvidence() *Evidence { return &Evidence{Kept: map[string][]byte{}} }

func (e *Evidence) Put(_ context.Context, tenant, grant, op string, png []byte) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ref := tenant + "/" + grant + "/" + op
	e.Kept[ref] = png
	return ref, nil
}

func (e *Evidence) Drop(_ context.Context, tenant, grant string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for ref := range e.Kept {
		if strings.HasPrefix(ref, tenant+"/"+grant+"/") {
			delete(e.Kept, ref)
		}
	}
	return nil
}

// Refs lists what Evidence holds for a grant.
func (e *Evidence) Refs(tenant, grant string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for ref := range e.Kept {
		if strings.HasPrefix(ref, tenant+"/"+grant+"/") {
			out = append(out, ref)
		}
	}
	return out
}

// StepsJSON is the steps run, as JSON, for a test's words.
func (b *Browser) StepsJSON() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, _ := json.Marshal(b.Steps)
	return string(raw)
}

// Health is a sign-in health check on the shop: signed in when the state
// holds the shop's sign-in ("signed-in"), which comes back rotated
// ("signed-in-rotated", as a site that renews it on each visit), signed out
// otherwise. Nothing is clicked or sent.
func (b *Browser) Health(_ context.Context, check browser.HealthCheck) (browser.HealthResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.HealthDown || b.Down {
		return browser.HealthResult{}, errors.New("the browser worker is down")
	}
	b.Checks = append(b.Checks, check)
	if !strings.Contains(string(check.State), "signed-in") {
		return browser.HealthResult{Verdict: browser.HealthSignedOut}, nil
	}
	rotated := strings.Replace(string(check.State), "signed-in", "signed-in-rotated", 1)
	if strings.Contains(string(check.State), "signed-in-rotated") {
		rotated = string(check.State)
	}
	return browser.HealthResult{Verdict: browser.HealthSignedIn, State: []byte(rotated)}, nil
}

// ReadPage answers the structured read the fake was given (Browser.Tree,
// or Matches for a find), and keeps what was asked.
func (s *browserSession) ReadPage(_ context.Context, r browser.TreeRequest) (json.RawMessage, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if !s.opened {
		return nil, errors.New("no page is open")
	}
	s.b.TreeAsked = append(s.b.TreeAsked, r)
	if r.Query != "" {
		return s.b.Matches, nil
	}
	return s.b.Tree, nil
}

// View takes a view act: it keeps it and answers Browser.ViewAnswer.
func (s *browserSession) View(_ context.Context, v browser.ViewRequest) (json.RawMessage, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if !s.opened {
		return nil, errors.New("no page is open")
	}
	if s.resting {
		return nil, browser.ErrResting
	}
	s.b.Views = append(s.b.Views, v)
	return s.b.ViewAnswer, nil
}
