package browserworker

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// treeJSForTest is the structured read as the worker runs it, the consent
// wall's rule in it.
var treeJSForTest = treeJS

// readVector is the shared vector's part a reader runs (internal/browser,
// testdata/browser-read.json).
type readVector struct {
	PageURL string   `json:"page_url"`
	Sites   []string `json:"sites"`
	Reads   []struct {
		About  string              `json:"about"`
		HTML   string              `json:"html"`
		URL    string              `json:"page_url"`
		Has    []map[string]string `json:"has"`
		Never  []string            `json:"never"`
		Max    int                 `json:"max_elements"`
		More   bool                `json:"more"`
		Shadow *struct {
			Host string `json:"host"`
			HTML string `json:"html"`
		} `json:"shadow"`
	} `json:"reads"`
	Finds []struct {
		About   string   `json:"about"`
		HTML    string   `json:"html"`
		Query   string   `json:"query"`
		Matches []string `json:"matches"`
	} `json:"finds"`
}

func loadTreeVector(t *testing.T) readVector {
	t.Helper()
	raw, err := os.ReadFile("../browser/testdata/browser-read.json")
	if err != nil {
		t.Fatal(err)
	}
	var v readVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// treeTab is a real Chromium tab whose every https request is answered
// with the case's page (nothing reaches a network), and tree.js loaded.
type treeTab struct {
	c   *chrome
	sid string
}

func newTreeTab(t *testing.T) *treeTab {
	t.Helper()
	path, err := chromePath("")
	if err != nil {
		t.Skip(err)
	}
	ctx := context.Background()
	c, err := launch(ctx, path, "127.0.0.1:9", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.stop)
	var target struct {
		TargetID string `json:"targetId"`
	}
	if err := c.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &target); err != nil {
		t.Fatal(err)
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &att); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"Page.enable", "Runtime.enable"} {
		if err := c.call(ctx, att.SessionID, m, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	return &treeTab{c: c, sid: att.SessionID}
}

// load serves html at url (every other request a blank page), waits for
// it, and loads tree.js.
func (tt *treeTab) load(t *testing.T, url, html string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// From a blank page: a case that left the page at its own address with a fragment (a menu item that set
	// location.hash) would otherwise make this navigation race the one it left behind.
	if err := tt.c.call(ctx, tt.sid, "Page.navigate", map[string]any{"url": "about:blank"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := tt.c.call(ctx, tt.sid, "Fetch.enable", map[string]any{"patterns": []map[string]any{{"urlPattern": "*"}}}, nil); err != nil {
		t.Fatal(err)
	}
	from := tt.c.eventsSeen()
	done := make(chan error, 1)
	go func() {
		var nav struct {
			ErrorText string `json:"errorText"`
		}
		done <- tt.c.call(ctx, tt.sid, "Page.navigate", map[string]any{"url": url}, &nav)
	}()
	raw, _, err := tt.c.waitEvent(ctx, tt.sid, "Fetch.requestPaused", from)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &p)
	body := "<!doctype html><html lang=en><head><meta charset=utf-8><title>Case</title></head><body>" + html + "</body></html>"
	if err := tt.c.call(ctx, tt.sid, "Fetch.fulfillRequest", map[string]any{"requestId": p.RequestID, "responseCode": 200,
		"responseHeaders": []map[string]string{{"name": "Content-Type", "value": "text/html; charset=utf-8"}}, "body": base64.StdEncoding.EncodeToString([]byte(body))}, nil); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_ = tt.c.call(ctx, tt.sid, "Fetch.disable", nil, nil)
	if _, _, err := tt.c.waitEvent(ctx, tt.sid, "Page.loadEventFired", from); err != nil {
		t.Fatal(err)
	}
	tt.eval(t, treeJSForTest)
}

// eval runs expr in the page and returns its value as JSON.
func (tt *treeTab) eval(t *testing.T, expr string) json.RawMessage {
	t.Helper()
	var ev struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := tt.c.call(context.Background(), tt.sid, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": true}, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.ExceptionDetails != nil {
		t.Fatalf("the page threw: %s %s", ev.ExceptionDetails.Text, ev.ExceptionDetails.Exception.Description)
	}
	return ev.Result.Value
}

type treeNode struct {
	Ref      string     `json:"ref"`
	Role     string     `json:"role"`
	Name     string     `json:"name"`
	URL      string     `json:"url"`
	Act      string     `json:"act"`
	Children []treeNode `json:"children"`
}

func flat(nodes []treeNode, out []treeNode) []treeNode {
	for _, n := range nodes {
		out = append(out, n)
		out = flat(n.Children, out)
	}
	return out
}

// The hosted browser's read holds every read case of the shared vector:
// the nodes it must have, and nothing it must never give.
func TestTheHostedReadHoldsTheSharedVector(t *testing.T) {
	v := loadTreeVector(t)
	tt := newTreeTab(t)
	sites, _ := json.Marshal(v.Sites)
	for _, c := range v.Reads {
		t.Run(c.About, func(t *testing.T) {
			at := v.PageURL
			if c.URL != "" {
				at = c.URL
			}
			tt.load(t, at, c.HTML)
			if c.Shadow != nil {
				h, _ := json.Marshal(c.Shadow.Host)
				body, _ := json.Marshal(c.Shadow.HTML)
				tt.eval(t, `document.querySelector(`+string(h)+`).attachShadow({mode:"open"}).innerHTML = `+string(body)+`; true`)
			}
			opts := map[string]any{"sites": json.RawMessage(sites)}
			if c.Max > 0 {
				opts["max"] = c.Max
			}
			o, _ := json.Marshal(opts)
			raw := tt.eval(t, `JSON.stringify(globalThis.__planqueTree.readPage(`+string(o)+`))`)
			var s string
			_ = json.Unmarshal(raw, &s)
			var page struct {
				Error string     `json:"error"`
				Tree  []treeNode `json:"tree"`
				More  bool       `json:"more"`
			}
			if err := json.Unmarshal([]byte(s), &page); err != nil || page.Error != "" {
				t.Fatalf("the read: %v %s", err, s)
			}
			nodes := flat(page.Tree, nil)
			for _, want := range c.Has {
				found := false
				for _, n := range nodes {
					if (want["role"] == "" || n.Role == want["role"]) && strings.Contains(n.Name, want["name"]) && (want["act"] == "" || n.Act == want["act"]) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("no node %v in %s", want, s)
				}
			}
			for _, never := range c.Never {
				if strings.Contains(s, never) {
					t.Errorf("the read gives %q: %s", never, s)
				}
			}
			if c.More && !page.More {
				t.Errorf("the read doesn't say there's more: %s", s)
			}
		})
	}
}

// find matches the vector's queries, in its order.
func TestTheHostedFindHoldsTheSharedVector(t *testing.T) {
	v := loadTreeVector(t)
	tt := newTreeTab(t)
	sites, _ := json.Marshal(v.Sites)
	for _, c := range v.Finds {
		t.Run(c.About, func(t *testing.T) {
			tt.load(t, v.PageURL, c.HTML)
			q, _ := json.Marshal(c.Query)
			raw := tt.eval(t, `JSON.stringify(globalThis.__planqueTree.find(`+string(q)+`, {sites: `+string(sites)+`}))`)
			var s string
			_ = json.Unmarshal(raw, &s)
			var a struct {
				Matches []treeNode `json:"matches"`
			}
			_ = json.Unmarshal([]byte(s), &a)
			var got []string
			for _, m := range a.Matches {
				got = append(got, m.Name)
			}
			if strings.Join(got, "|") != strings.Join(c.Matches, "|") {
				t.Errorf("find %s: %v, want %v (%s)", c.Query, got, c.Matches, s)
			}
		})
	}
}

// viewCase is a view act case of the shared vector.
type viewCase struct {
	About    string `json:"about"`
	HTML     string `json:"html"`
	Target   string `json:"target"`
	Choose   string `json:"choose"`
	Runs     bool   `json:"runs"`
	Reason   string `json:"reason"`
	Fence    bool   `json:"fence"`
	FinalURL string `json:"final_url"`
	Worker   string `json:"worker"`
}

// The page's own check on a view act holds every case of the shared vector
// that doesn't need the fence: the ones that run, and each refusal with its
// reason. (The fence's cases are the session's: TestTheViewFence...)
func TestTheHostedViewActCheckHoldsTheSharedVector(t *testing.T) {
	raw, err := os.ReadFile("../browser/testdata/browser-read.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		PageURL  string     `json:"page_url"`
		Sites    []string   `json:"sites"`
		ViewActs []viewCase `json:"view_acts"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	tt := newTreeTab(t)
	sites, _ := json.Marshal(v.Sites)
	for _, c := range v.ViewActs {
		if c.Fence {
			continue
		}
		t.Run(c.About, func(t *testing.T) {
			tt.load(t, v.PageURL, c.HTML)
			target, _ := json.Marshal(c.Target)
			choose, _ := json.Marshal(c.Choose)
			// Read, then act on the target's ref; a link's navigation is
			// stopped before it leaves (the act's answer is what's checked).
			raw := tt.eval(t, `(() => {
				const T = globalThis.__planqueTree;
				const read = T.readPage({sites: `+string(sites)+`});
				if (read.error) return JSON.stringify({error: "read " + read.error});
				const el = document.querySelector(`+string(target)+`);
				const ref = T.refOf(el);
				// As the extension's test: with no option named, the target's last.
				const find = (ns) => { for (const n of ns || []) { if (n.ref === ref) return n; const f = find(n.children); if (f) return f; } return null; };
				const node = find(read.tree);
				const choose = `+string(choose)+` || (node && node.children ? node.children[node.children.length - 1].name : undefined);
				const out = T.viewAct(ref, read.read_id, {sites: `+string(sites)+`, choose});
				return JSON.stringify(out);
			})()`)
			var s string
			_ = json.Unmarshal(raw, &s)
			var out struct {
				OK    bool   `json:"ok"`
				Error string `json:"error"`
			}
			_ = json.Unmarshal([]byte(s), &out)
			if c.Runs && (!out.OK || out.Error != "") {
				t.Fatalf("it should run: %s", s)
			}
			if !c.Runs && (out.OK || out.Error != c.Reason) {
				t.Fatalf("refused %q, want %q: %s", out.Error, c.Reason, s)
			}
		})
	}
}

// The fence's lists are the shared vector's: the payment hosts a blocked
// send fails a view act for, and the cart words an address after one is
// refused for.
func TestTheViewFenceListsAreTheVectors(t *testing.T) {
	raw, err := os.ReadFile("../browser/testdata/browser-read.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		PaymentHosts []string `json:"payment_hosts"`
		CartPaths    []string `json:"cart_paths"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if strings.Join(v.PaymentHosts, ",") != strings.Join(paymentHosts, ",") || strings.Join(v.CartPaths, ",") != strings.Join(cartPaths, ",") {
		t.Fatalf("the fence's lists aren't the vector's: %v %v", paymentHosts, cartPaths)
	}
}

// The currency symbols the price check knows are the shared vector's, which
// kiff/tafs generates from CLDR (scripts/currency_symbols.mjs): tree.js
// carries the same list on one line, never one typed here.
func TestTheCurrencySymbolsAreTheVectors(t *testing.T) {
	raw, err := os.ReadFile("../browser/testdata/browser-read.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		CurrencySymbols []string `json:"currency_symbols"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("tree.js")
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "  const CURRENCY_SYMBOLS = "
	var line string
	for _, l := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(l, prefix) {
			line = strings.TrimSuffix(strings.TrimPrefix(l, prefix), ";")
		}
	}
	var got []string
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		t.Fatalf("tree.js has no CURRENCY_SYMBOLS list on one line: %v", err)
	}
	if len(v.CurrencySymbols) < 100 || strings.Join(got, "\x00") != strings.Join(v.CurrencySymbols, "\x00") {
		t.Fatalf("tree.js's currency symbols (%d) aren't the vector's (%d)", len(got), len(v.CurrencySymbols))
	}
}

// While a view act runs, every send is failed, and one to the sites or a
// payment host marks the act as having sent data; a GET or HEAD goes on,
// and nothing is fenced between acts.
func TestTheViewFenceStopsSends(t *testing.T) {
	s := &session{sites: []string{"shop.example"}}
	if s.viewBlocks("POST", "https://shop.example/track", "Fetch", true) || s.viewBlocks("GET", "https://other.example/", "Document", true) {
		t.Fatal("a request was fenced with no view act running")
	}
	s.tree.viewing.Store(true)
	if !s.viewBlocks("GET", "https://other.example/deals", "Document", true) || !s.tree.offSite.Load() || s.tree.sent.Load() {
		t.Fatal("a page off the sites during a view act wasn't refused as off_site")
	}
	s.tree.offSite.Store(false)
	if s.viewBlocks("GET", "https://www.shop.example/tv2", "Document", true) || s.tree.offSite.Load() {
		t.Fatal("a page on the sites was refused")
	}
	s.tree.viewing.Store(true)
	for _, c := range []struct {
		method, url  string
		block, sends bool
	}{
		{"GET", "https://shop.example/tv?sort=price", false, false},
		{"HEAD", "https://shop.example/", false, false},
		{"POST", "https://tracker.example/beacon", true, false},
		{"POST", "https://www.shop.example/cart/add", true, true},
		{"PUT", "https://api.stripe.com/v1/x", true, true},
		{"POST", "https://apple-pay-gateway.apple.com/x", true, true},
	} {
		s.tree.sent.Store(false)
		if got := s.viewBlocks(c.method, c.url, "Fetch", true); got != c.block || s.tree.sent.Load() != c.sends {
			t.Errorf("%s %s: blocked %v sent %v", c.method, c.url, got, s.tree.sent.Load())
		}
	}
}

// While a view act other than a link runs, the tab's own page is held to
// the host and path it started on: a GET of that https host and path, any
// query, goes on; another host (a subdomain of the sites included) is
// off_site, another path of the same host not_a_view. A frame on the same
// host is held to it as the page is; a frame on another host of the sites
// isn't. A send to the same address is the send fence's, and a link isn't held.
func TestAViewActIsHeldToItsHostAndPath(t *testing.T) {
	s := &session{sites: []string{"shop.example"}}
	s.tree.viewing.Store(true)
	s.tree.stay.Store(&stayAt{host: "shop.example", path: "/tv"})
	for _, c := range []struct {
		method, url       string
		main              bool
		block, site, path bool
	}{
		{"GET", "https://shop.example/tv?sort=price", true, false, false, false},
		{"GET", "https://shop.example/tv", true, false, false, false},
		{"GET", "https://SHOP.example./tv?view=grid", true, false, false, false},
		{"GET", "https://pay.shop.example/tv", true, true, true, false},
		{"GET", "http://shop.example/tv", true, true, true, false},
		{"GET", "https://shop.example/konto/abmelden", true, true, false, true},
		{"GET", "https://shop.example/tv/", true, true, false, true},
		{"GET", "https://shop.example/TV", true, true, false, true},
		{"GET", "https://shop.example/inner", false, true, false, true},
		{"GET", "https://shop.example/tv?frame=1", false, false, false, false},
		{"GET", "https://pay.shop.example/frame", false, false, false, false},
	} {
		s.tree.offSite.Store(false)
		s.tree.offPath.Store(false)
		if got := s.viewBlocks(c.method, c.url, "Document", c.main); got != c.block || s.tree.offSite.Load() != c.site || s.tree.offPath.Load() != c.path {
			t.Errorf("%s %s (main %v): blocked %v off_site %v not_a_view %v", c.method, c.url, c.main, got, s.tree.offSite.Load(), s.tree.offPath.Load())
		}
	}
	// A POST to the same address isn't a move: the send fence fails it as a send.
	s.tree.offSite.Store(false)
	s.tree.offPath.Store(false)
	if !s.viewBlocks("POST", "https://shop.example/tv", "Document", true) || !s.tree.sent.Load() || s.tree.offSite.Load() || s.tree.offPath.Load() {
		t.Error("a POST to the act's own address wasn't failed as a send")
	}
	// A link isn't held: another path of the sites goes on.
	s.tree.stay.Store(nil)
	s.tree.sent.Store(false)
	if s.viewBlocks("GET", "https://shop.example/p/2", "Document", true) || s.tree.offPath.Load() {
		t.Error("a link's page on the sites was held")
	}
}

// An address after a select or page act holds a cart word as a whole word
// in Latin script, anywhere in another.
func TestACartAddressIsTold(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://shop.example/cart?added=1":      true,
		"https://shop.example/de/warenkorb":      true,
		"https://shop.example/checkout/step-1":   true,
		"https://shop.example/jp/カート":            true,
		"https://shop.example/tv?sort=price":     false,
		"https://shop.example/cartography":       false,
		"https://shop.example/p/basketball-hoop": false,
	} {
		u, _ := url.Parse(raw)
		if got := cartPath(u); got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}
}
