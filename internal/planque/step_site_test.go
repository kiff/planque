package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// Invariant: a step runs only where its call says: a page of one listed site that lands on another takes nothing, the answer gives the page's own address, and the call that names it runs
func TestAStepRunsOnlyOnTheSiteItsCallNames(t *testing.T) {
	street := []map[string]any{{"fill": "street", "value": "1 Example Street", "label": "Street", "submits": false}}
	t.Run("hosted", func(t *testing.T) {
		e := newBrowserEnv(t)
		g := e.connectSites("shop.example", "other.example")
		there := browser.Page{URL: fakes.OtherSite, Title: "Other", Fields: []browser.Field{{Ref: "street", Label: "Street", Kind: "text"}}}
		e.b.Pages = map[string]browser.Page{fakes.Away: there, fakes.OtherSite: there}
		out, sc := e.call(g, browseAct, map[string]any{"url": fakes.Away, "read": e.b.ReadOf(fakes.Away), "steps": street})
		if code(sc) != browser.CodeOtherSite || sc["sent"] != false || sc["site"] != "other.example" || sc["url"] != fakes.OtherSite || !strings.Contains(out, fakes.OtherSite) {
			t.Fatalf("typed on another site than the call's: %s %v", out, sc)
		}
		if out, sc := e.call(g, browseAct, map[string]any{"url": sc["url"], "read": e.b.ReadOf(fakes.OtherSite), "steps": street}); code(sc) != "" || sc["steps_run"] != float64(1) {
			t.Fatalf("the call that names it: %s", out)
		}
	})
	t.Run("the owner's Chrome", func(t *testing.T) {
		c := newChromeRig(t)
		g := c.grantOn(t, "agt_taf", []string{"shop.example", "other.example"}, browseOpen, browseAct)
		at, acts := "https://shop.example/", 0
		c.answer = func(step map[string]any) (bool, map[string]any, string) {
			if step["op"] == "act" {
				acts++
			}
			p := plainPage("rd_" + step["id"].(string))
			p["url"], p["fields"] = at, []any{map[string]any{"ref": "street", "label": "Street", "kind": "text"}}
			return true, p, ""
		}
		c.online(t)
		c.call(g, browseOpen, map[string]any{"url": "https://shop.example/"})
		at = "https://other.example/"
		_, sc := c.call(g, browseAct, map[string]any{"url": "https://shop.example/", "read": latestOf(t, c, g).Read, "steps": street})
		if code(sc) != browser.CodeOtherSite || sc["sent"] != false || sc["url"] != at || acts != 0 {
			t.Fatalf("typed on another site than the call's: %v (%d acts)", sc, acts)
		}
		if out, sc := c.call(g, browseAct, map[string]any{"url": at, "read": sc["read"], "steps": street}); code(sc) != "" || acts != 1 {
			t.Fatalf("the call that names it: %s (%d acts)", out, acts)
		}
	})
}

// Invariant: a step whose form goes to another host than the call's is sent only when the call names that form; one that stays on the call's host needs nothing more
func TestAFormThatGoesToAnotherSiteIsNamedFirst(t *testing.T) {
	for _, c := range []struct {
		name, action string
		says         bool
		want         string
	}{
		{"its own site", "https://shop.example/basket", false, ""},
		{"another site, unsaid", "https://other.example/basket", false, browser.CodeOtherSite},
		{"another site, said", "https://other.example/basket", true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connectSites("shop.example", "other.example")
			page := e.b.PageOf(fakes.ShopItem)
			page.Controls = []browser.Control{{Ref: "add", Label: "Add to cart", Submits: true, Form: &browser.FormMark{Method: "post", Action: c.action}}}
			e.b.Pages = map[string]browser.Page{fakes.ShopItem: page}
			step := map[string]any{"click": "add", "label": "Add to cart", "submits": true}
			if c.says {
				step["form"] = map[string]any{"method": "post", "action": c.action}
			}
			out, sc := e.call(g, browseAct, map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": []map[string]any{step}})
			if code(sc) != c.want || (e.added() == 1) != (c.want == "") {
				t.Fatalf("%s (pressed %d times)", out, e.added())
			}
			if c.want != "" && !strings.Contains(out, "other.example") {
				t.Fatalf("it doesn't say where the form goes: %s", out)
			}
		})
	}
}

// lateCase is a page the owner's yes was asked on, and what became of it.
type lateCase struct {
	change func(p *browser.Page)
	runs   bool
}

// lateCases are the ways a page can have changed by the time a yes lands. The
// page is a product with its quantity and its button in one form, and a
// newsletter box in another.
var lateCases = map[string]lateCase{
	"nothing changed":            {func(*browser.Page) {}, true},
	"its clock went on":          {func(p *browser.Page) { p.Controls[1].Label = "Offer ends in 09:58" }, true},
	"a field of another form":    {func(p *browser.Page) { p.Fields[1].Value = "someone" }, true},
	"a field its button sends":   {func(p *browser.Page) { p.Fields[0].Value = "10" }, false},
	"and its clock went on":      {func(p *browser.Page) { p.Fields[0].Value = "10"; p.Controls[1].Label = "Offer ends in 09:58" }, false},
	"where its button sends":     {func(p *browser.Page) { p.Controls[0].Form.Action = "https://shop.example/subscribe" }, false},
	"its button's form unmarked": {func(p *browser.Page) { p.Controls[0].Form = nil }, false},
	"a total on the page":        {func(p *browser.Page) { p.Checkout = &browser.Checkout{Total: "12.50", Currency: "EUR"} }, false},
}

func latePage() browser.Page {
	basket := func() *browser.FormMark {
		return &browser.FormMark{Method: "post", Action: "https://shop.example/basket"}
	}
	news := &browser.FormMark{Method: "post", Action: "https://shop.example/news"}
	return browser.Page{URL: fakes.ShopItem, Title: "Blue pen", Text: "Blue pen.",
		Fields:   []browser.Field{{Ref: "qty", Label: "Quantity", Kind: "number", Value: "1", Form: basket()}, {Ref: "news", Label: "Newsletter", Kind: "text", Form: news}},
		Controls: []browser.Control{{Ref: "add", Label: "Add to cart", Submits: true, Form: basket()}, {Ref: "clock", Label: "Offer ends in 09:59"}}}
}

// Invariant: a yes that comes later runs only when the step would send what it would have sent when the owner was asked, in either browser: the same form, each of its fields with its value, no new total; whatever else moved on the page doesn't stop it
func TestALateYesSendsOnlyWhatWasApproved(t *testing.T) {
	press := []map[string]any{{"click": "add", "label": "Add to cart", "submits": true}}
	for name, c := range lateCases {
		want := browser.CodePageChanged
		if c.runs {
			want = ""
		}
		t.Run("hosted: "+name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			e.b.Pages = map[string]browser.Page{fakes.ShopItem: latePage()}
			_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
			after := latePage()
			c.change(&after)
			e.b.Pages[fakes.ShopItem] = after
			out, sc := e.callOn(g, "", "exc_late", time.Now(), browseAct, map[string]any{"url": fakes.ShopItem, "read": sc["read"], "steps": press})
			if code(sc) != want || (e.added() == 1) != c.runs {
				t.Fatalf("%s (pressed %d times)", out, e.added())
			}
		})
		t.Run("the owner's Chrome: "+name, func(t *testing.T) {
			rig := newChromeRig(t)
			g := rig.grant(t, browseOpen, browseAct)
			page, acts := latePage(), 0
			rig.answer = func(step map[string]any) (bool, map[string]any, string) {
				if step["op"] == "act" {
					acts++
				}
				raw, _ := json.Marshal(page)
				p := map[string]any{}
				_ = json.Unmarshal(raw, &p)
				p["read_id"] = "rd_" + step["id"].(string)
				return true, p, ""
			}
			rig.online(t)
			rig.call(g, browseOpen, map[string]any{"url": "https://shop.example/"})
			read := latestOf(t, rig, g).Read
			c.change(&page)
			out, sc := rig.callApproved(g, browseAct, map[string]any{"url": fakes.ShopItem, "read": read, "steps": press})
			if code(sc) != want || (acts == 1) != c.runs {
				t.Fatalf("%s (%d acts)", out, acts)
			}
		})
	}
}

// A cart's button over a total that changed: refused as a page that changed.
func TestALateYesOverAnotherTotalIsRefused(t *testing.T) {
	was, is := latePage(), latePage()
	was.Checkout, is.Checkout = &browser.Checkout{Total: "12.50", Currency: "EUR"}, &browser.Checkout{Total: "99.00", Currency: "EUR"}
	if browser.Read(was) != browser.Read(is) {
		t.Skip("the read tells them apart by itself")
	}
	a, b := shownAs(was, "salt"), shownAs(is, "salt")
	if a.sendsAs(b, "add", "add") || !a.sendsAs(shownAs(was, "salt"), "add", "add") {
		t.Fatal("a changed total isn't told from the same one")
	}
}

// Invariant: what's kept of a page for a late yes holds no word of it, no value and no address, and two reads of one page can't be matched by it
func TestAShownPageIsKeptWithoutItsWords(t *testing.T) {
	c := newChromeRig(t)
	g := c.grant(t, browseOpen, browseAct)
	ctx := context.Background()
	page := latePage()
	page.Fields[1].Value = "someone in particular"
	var kept []string
	for range 2 {
		c.s.keepShown(ctx, g, page)
		r, err := c.s.shownNamed(ctx, g, browser.Read(page))
		if err != nil || r == nil {
			t.Fatalf("not kept: %v", err)
		}
		raw, _ := json.Marshal(r)
		kept = append(kept, string(raw))
		for _, word := range []string{"someone", "Quantity", "Add to cart", "shop.example", "basket"} {
			if strings.Contains(string(raw), word) {
				t.Errorf("%q is kept: %s", word, raw)
			}
		}
	}
	a, b := kept[0], kept[1]
	if a == b {
		t.Fatal("two reads of one page are kept alike")
	}
	// A taf that can't act on a page has none kept.
	looks := c.grantAs(t, "agt_looks", browseOpen)
	c.s.keepShown(ctx, looks, page)
	if r, _ := c.s.shownNamed(ctx, looks, browser.Read(page)); r != nil {
		t.Fatal("kept for a taf that only looks")
	}
}
