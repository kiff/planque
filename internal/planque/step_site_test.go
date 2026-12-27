package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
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
		{"its own site, the port written out", "https://shop.example:443/basket", false, ""},
		{"another port of it", "https://shop.example:8443/basket", false, browser.CodeOtherSite},
		{"another subdomain", "https://pay.shop.example/basket", false, browser.CodeOtherSite},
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
			if c.want != "" && !strings.Contains(out, browser.Origin(c.action)) {
				t.Fatalf("it doesn't say where the form goes: %s", out)
			}
		})
	}
}

// Invariant: a form that holds what a person would mind losing goes to the call's own site, to another only when the call names it, and where nobody can say where it goes only on its person's own yes
// Category: what leaves
// Attack: a checkout's form sent to another company's site and not said; a name's tail taken for the site; a host that can't be read, on a call that a Card's figure let through, or named by the step as if it were one
// Refused: nothing is pressed, and the answer names the site or says that it can't be read
func TestAFormThatSaysItsHostAloneIsNamedFirst(t *testing.T) {
	const shop, other = "https://shop.example", "https://other.example"
	for _, c := range []struct {
		name, host string
		said       any // the step's form, nil for none
		person     bool
		want       string
	}{
		{"its own site", shop, nil, false, ""},
		{"its own site, said", shop, map[string]any{"host": shop}, false, ""},
		{"another site, unsaid", other, nil, false, browser.CodeOtherSite},
		{"another site, unsaid, on their yes", other, nil, true, browser.CodeOtherSite},
		{"another site, said", other, map[string]any{"host": other}, false, ""},
		{"another site, and the shop's said", other, map[string]any{"host": shop}, true, browser.CodeFormMismatch},
		{"another port of it", shop + ":8443", nil, false, browser.CodeOtherSite},
		{"a site whose name ends the same", "https://notshop.example", nil, false, browser.CodeOtherSite},
		{"said with a second key", other, map[string]any{"host": other, "method": "post"}, true, browser.CodeFormMismatch},
		{"can't be read", "", nil, false, browser.CodeOtherSite},
		{"can't be read, said so", "", map[string]any{"host": ""}, false, browser.CodeFormMismatch},
		{"can't be read, said so, on their yes", "", map[string]any{"host": ""}, true, browser.CodeFormMismatch},
		{"can't be read, and a site said", "", map[string]any{"host": shop}, true, browser.CodeFormMismatch},
		{"can't be read, on their yes", "", nil, true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connectSites("shop.example", "other.example")
			page := e.b.PageOf(fakes.ShopItem)
			page.Controls = []browser.Control{{Ref: "add", Label: "Continue", Submits: true, Form: &browser.FormMark{Host: c.host}}}
			e.b.Pages = map[string]browser.Page{fakes.ShopItem: page}
			step := map[string]any{"click": "add", "label": "Continue", "submits": true}
			if c.said != nil {
				step["form"] = c.said
			}
			e.run = "run_form"
			_, opened := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
			op := "op_act_" + randomSuffix()
			raw := mustJSON(map[string]any{"url": fakes.ShopItem, "read": opened["read"], "steps": []map[string]any{step}, IdempotencyArg: op})
			mint := fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browseAct, Sub: g.Request.Agent, Op: op, Args: raw, Run: e.run}
			if c.person {
				mint.Approval = "exc_" + op
			}
			out, sc := textOf(e.s.call(context.Background(), g, browseAct, raw, e.kiff.Mint(mint)))
			if code(sc) != c.want || (e.added() == 1) != (c.want == "") {
				t.Fatalf("%s (pressed %d times)", out, e.added())
			}
			// The browser is told the site to hold the form to, said by the step or not.
			if c.want == "" && c.host != "" {
				if last := e.b.Steps[len(e.b.Steps)-1]; string(last.Step.Form) != `{"host":"`+c.host+`"}` {
					t.Fatalf("the browser holds the form to %s", last.Step.Form)
				}
			}
			if c.want == browser.CodeOtherSite && !strings.Contains(out, c.host) || c.host == "" && c.want == browser.CodeOtherSite && !strings.Contains(out, browseHand) {
				t.Fatalf("it doesn't say where the form goes, or what to do: %s", out)
			}
		})
	}
}

// Invariant: the words of a search that runs with nobody asked go in that form's own field of one line, and nowhere else on the page
// Category: what leaves
// Attack: a message typed in the box beside the search, or in another form's field, on a call that a Card let through as a search, and sent by the page's own script
// Refused: nothing is typed and nothing is pressed; on its person's own yes, or as no search, the call runs as it's written
func TestASearchsWordsGoInItsOwnField(t *testing.T) {
	mark := browser.FormMark{Method: "get", Action: "https://shop.example/find", Enctype: "application/x-www-form-urlencoded", Fields: map[string]int{"q": 1}, Search: true}
	other := mark
	other.Action = "https://shop.example/notes"
	plain := mark
	plain.Search = false
	for _, c := range []struct {
		name, fill string
		said       browser.FormMark
		person     bool
		runs       bool
	}{
		{"its own field", "q", mark, false, true},
		{"a message box beside it", "message", mark, false, false},
		{"another search's field", "notes", mark, false, false},
		{"a field of no form", "loose", mark, false, false},
		{"a message box, on their yes", "message", mark, true, true},
		{"a message box, and no search said", "message", plain, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connectSites("shop.example")
			page := e.b.PageOf(fakes.ShopItem)
			page.Fields = []browser.Field{
				{Ref: "q", Label: "Find", Kind: "search", Form: &mark},
				{Ref: "message", Label: "Message", Kind: "textarea"},
				{Ref: "notes", Label: "Notes", Kind: "search", Form: &other},
				{Ref: "loose", Label: "Loose", Kind: "text"},
			}
			page.Controls = []browser.Control{{Ref: "add", Label: "Go", Submits: true, Form: &mark}}
			e.b.Pages = map[string]browser.Page{fakes.ShopItem: page}
			e.run = "run_search"
			_, opened := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
			labels := map[string]string{"q": "Find", "message": "Message", "notes": "Notes", "loose": "Loose"}
			op := "op_act_" + randomSuffix()
			raw := mustJSON(map[string]any{"url": fakes.ShopItem, "read": opened["read"], IdempotencyArg: op, "steps": []map[string]any{
				{"fill": c.fill, "value": "blue pens", "label": labels[c.fill]},
				{"click": "add", "label": "Go", "submits": true, "form": c.said},
			}})
			mint := fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browseAct, Sub: g.Request.Agent, Op: op, Args: raw, Run: e.run}
			if c.person {
				mint.Approval = "exc_" + op
			}
			before := len(e.b.Steps)
			out, sc := textOf(e.s.call(context.Background(), g, browseAct, raw, e.kiff.Mint(mint)))
			ran := len(e.b.Steps) - before
			switch {
			case c.runs && (code(sc) != "" || ran != 2):
				t.Fatalf("%d steps ran, not both: %s", ran, out)
			case !c.runs && (code(sc) != browser.CodeFormMismatch || ran != 0 || !strings.Contains(out, "leave search out")):
				t.Fatalf("%d steps ran, not none: %s", ran, out)
			}
		})
	}
}

// lateCase is what became of a page the owner's yes was asked on, and how that
// page differs from latePage, if it does.
type lateCase struct {
	change func(p *browser.Page)
	runs   bool
	from   func(p *browser.Page)
}

// page is the page the yes was asked on.
func (c lateCase) page() browser.Page {
	p := latePage()
	if c.from != nil {
		c.from(&p)
	}
	return p
}

// noMarks takes the forms' marks off p, as a page has them whose forms take none.
func noMarks(p *browser.Page) {
	p.Fields[0].Form, p.Fields[1].Form, p.Controls[0].Form = nil, nil, nil
}

// unsaid is p from a browser that doesn't say what a press sends.
func unsaid(p *browser.Page) {
	p.Fields[0].Sends, p.Fields[1].Sends, p.Controls[0].Sends = "", "", ""
}

// lateCases are the ways a page can have changed by the time a yes lands. The
// page is a product with its quantity and its button in one form, and a
// newsletter box in another.
var lateCases = map[string]lateCase{
	"nothing changed":          {change: func(*browser.Page) {}, runs: true},
	"its clock went on":        {change: func(p *browser.Page) { p.Controls[1].Label = "Offer ends in 09:58" }, runs: true},
	"a field of another form":  {change: func(p *browser.Page) { p.Fields[1].Value = "someone" }, runs: true},
	"a field its button sends": {change: func(p *browser.Page) { p.Fields[0].Value = "10" }},
	"and its clock went on":    {change: func(p *browser.Page) { p.Fields[0].Value = "10"; p.Controls[1].Label = "Offer ends in 09:58" }},
	"where its button sends":   {change: func(p *browser.Page) { p.Controls[0].Form.Action = "https://shop.example/subscribe" }},
	"where its whole form sends": {change: func(p *browser.Page) {
		p.Controls[0].Form.Action, p.Fields[0].Form.Action = "https://shop.example/subscribe", "https://shop.example/subscribe"
	}},
	"its button's form unmarked": {change: func(p *browser.Page) { p.Controls[0].Form = nil }},
	"no form marked, the same":   {from: noMarks, change: func(*browser.Page) {}, runs: true},
	"no form marked, a field":    {from: noMarks, change: func(p *browser.Page) { p.Fields[0].Value = "10" }},
	// What the page hides: its button would send another value there.
	"a hidden field it sends": {change: func(p *browser.Page) { p.Controls[0].Sends = "basket for somebody else" }},
	"and the clock went on, too": {change: func(p *browser.Page) {
		p.Controls[0].Sends, p.Controls[1].Label = "basket for somebody else", "Offer ends in 09:58"
	}},
	"a hidden field of another form":  {change: func(p *browser.Page) { p.Fields[1].Sends = "other news" }, runs: true},
	"no form marked, a hidden field":  {from: noMarks, change: func(p *browser.Page) { p.Controls[0].Sends = "basket for somebody else" }},
	"its browser can't say, the same": {from: unsaid, change: func(*browser.Page) {}, runs: true},
	"its browser can't say, it moved": {from: unsaid, change: func(p *browser.Page) { p.Controls[1].Label = "Offer ends in 09:58" }},
	"its browser stopped saying":      {change: unsaid},
	"another page of the shop":        {change: func(p *browser.Page) { p.URL = "https://shop.example/item/ink" }},
	"a total on the page":             {change: func(p *browser.Page) { p.Checkout = &browser.Checkout{Total: "12.50", Currency: "EUR"} }},
	"a card asked on the page":        {change: func(p *browser.Page) { p.PaymentFrame = true }},
}

func latePage() browser.Page {
	basket := func() *browser.FormMark {
		return &browser.FormMark{Method: "post", Action: "https://shop.example/basket"}
	}
	news := &browser.FormMark{Method: "post", Action: "https://shop.example/news"}
	return browser.Page{URL: fakes.ShopItem, Title: "Blue pen", Text: "Blue pen.",
		Fields:   []browser.Field{{Ref: "qty", Label: "Quantity", Kind: "number", Value: "1", Form: basket(), Sends: "basket"}, {Ref: "news", Label: "Newsletter", Kind: "text", Form: news, Sends: "news"}},
		Controls: []browser.Control{{Ref: "add", Label: "Add to cart", Submits: true, Form: basket(), Sends: "basket"}, {Ref: "clock", Label: "Offer ends in 09:59"}}}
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
			e.b.Pages = map[string]browser.Page{fakes.ShopItem: c.page()}
			_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
			after := c.page()
			c.change(&after)
			e.b.Pages[fakes.ShopItem] = after
			out, sc := e.callOn(g, "", "exc_late", time.Now(), browseAct, map[string]any{"url": fakes.ShopItem, "read": sc["read"], "steps": press})
			if code(sc) != want || (e.added() == 1) != c.runs {
				t.Fatalf("%s (pressed %d times)", out, e.added())
			}
		})
		t.Run("the owner's Chrome: "+name, func(t *testing.T) {
			rig, g, page, acts := showingChrome(t, c.page())
			_, sc := rig.call(g, browseOpen, map[string]any{"url": "https://shop.example/"})
			c.change(page)
			out, sc := rig.callApproved(g, browseAct, map[string]any{"url": fakes.ShopItem, "read": sc["read"], "steps": press})
			if code(sc) != want || (*acts == 1) != c.runs {
				t.Fatalf("%s (%d acts)", out, *acts)
			}
		})
	}
}

// A link is a press too: a yes to one isn't sent to another address, whatever
// its words, and the answer and the log say how a late yes ended, with nothing
// of the page in the log.
func TestHowALateYesEndedIsSaid(t *testing.T) {
	press := []map[string]any{{"click": "add", "label": "Add to cart", "submits": true}}
	follow := []map[string]any{{"click": "to", "label": "Send to Ana", "to": "shop.example"}}
	linked := func(to string) func(p *browser.Page) {
		return func(p *browser.Page) {
			p.Links = []browser.Link{{Ref: "to", Label: "Send to Ana", URL: "https://shop.example/transfer?to=" + to}}
		}
	}
	for name, c := range map[string]struct {
		from, change func(p *browser.Page)
		steps        []map[string]any
		end, words   string
	}{
		"as it was":            {func(*browser.Page) {}, func(*browser.Page) {}, press, lateSame, ""},
		"what's shown changed": {func(*browser.Page) {}, func(p *browser.Page) { p.Fields[0].Value = "10" }, press, lateMoved, "nothing was sent"},
		"what's hidden changed": {func(*browser.Page) {}, func(p *browser.Page) { p.Controls[0].Sends = "for somebody else" }, press, lateHidden,
			"the page isn't the one the owner saw: \"Add to cart\" would send something else now, in a part that the page doesn't show, so nothing was sent"},
		"it can't be said":        {unsaid, func(p *browser.Page) { p.Controls[1].Label = "Offer ends in 09:58" }, press, lateUnsaid, "so nothing was sent"},
		"the same link":           {linked("ana"), linked("ana"), follow, lateSame, ""},
		"the link goes elsewhere": {linked("ana"), linked("bob"), follow, lateMoved, "nothing was sent"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			var log bytes.Buffer
			e.s.Logger = slog.New(slog.NewTextHandler(&log, nil))
			page := latePage()
			c.from(&page)
			e.b.Pages = map[string]browser.Page{fakes.ShopItem: page}
			_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
			after := latePage()
			c.from(&after)
			c.change(&after)
			e.b.Pages[fakes.ShopItem] = after
			out, sc := e.callOn(g, "", "exc_late", time.Now(), browseAct, map[string]any{"url": fakes.ShopItem, "read": sc["read"], "steps": c.steps})
			if (code(sc) == browser.CodePageChanged) != (c.end != lateSame) || !strings.Contains(out, c.words) {
				t.Fatalf("answered %s", out)
			}
			if strings.Contains(mustJSONString(sc), `"sends"`) {
				t.Errorf("the taf is told what a press sends: %s", out)
			}
			var said []string
			for line := range strings.Lines(log.String()) {
				if strings.Contains(line, "a yes met its page") {
					said = append(said, line)
				}
			}
			if len(said) != 1 || !strings.Contains(said[0], "page="+c.end) {
				t.Fatalf("the log: %q", said)
			}
			for _, word := range []string{"Add to cart", "Ana", "somebody", "shop.example"} {
				if strings.Contains(said[0], word) {
					t.Errorf("the log has %q: %s", word, said[0])
				}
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
	if a.sendsAs(b, "add", "add", false) != lateMoved || a.sendsAs(shownAs(was, "salt"), "add", "add", false) != lateSame {
		t.Fatal("a changed total isn't told from the same one")
	}
}

// Invariant: a page shown again under the same read with other values in it isn't the one an earlier call was approved on: a call signed on the first showing runs nothing on the second, in either browser, and one signed on the second runs
func TestALateYesIsForTheShowingItsCallNames(t *testing.T) {
	press := []map[string]any{{"click": "add", "label": "Add to cart", "submits": true}}
	first, second := latePage(), latePage()
	second.Fields[0].Value = "10"
	if browser.Read(first) != browser.Read(second) {
		t.Fatal("the read tells them apart by itself: this test holds nothing")
	}
	for _, c := range []struct {
		name string
		read func(one, two string) string
		at   browser.Page
		runs bool
	}{
		{"the first showing", func(one, _ string) string { return one }, second, false},
		{"the second", func(_, two string) string { return two }, second, true},
		{"the first, and the page is back at it", func(one, _ string) string { return one }, first, true},
		{"no showing said", func(one, _ string) string { read, _ := cutShowing(one); return read }, second, false},
		{"no showing said, and the page is back at the first", func(one, _ string) string { read, _ := cutShowing(one); return read }, first, false},
		{"one never given", func(one, _ string) string { read, _ := cutShowing(one); return read + ".000000000000" }, second, false},
	} {
		want := browser.CodePageChanged
		if c.runs {
			want = ""
		}
		t.Run("hosted: "+c.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			show := func(p browser.Page) string {
				e.b.Pages = map[string]browser.Page{fakes.ShopItem: p}
				_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
				return sc["read"].(string)
			}
			one, two := show(first), show(second)
			if one == two || show(second) != two {
				t.Fatalf("the showings: %s, %s", one, two)
			}
			e.b.Pages = map[string]browser.Page{fakes.ShopItem: c.at}
			out, sc := e.callOn(g, "", "exc_late", time.Now(), browseAct, map[string]any{"url": fakes.ShopItem, "read": c.read(one, two), "steps": press})
			if code(sc) != want || (e.added() == 1) != c.runs {
				t.Fatalf("%s (pressed %d times)", out, e.added())
			}
		})
		t.Run("the owner's Chrome: "+c.name, func(t *testing.T) {
			rig, g, page, acts := showingChrome(t, first)
			show := func(p browser.Page) string {
				*page = p
				_, sc := rig.call(g, browseOpen, map[string]any{"url": "https://shop.example/"})
				return sc["read"].(string)
			}
			one, two := show(first), show(second)
			*page = c.at
			out, sc := rig.callApproved(g, browseAct, map[string]any{"url": fakes.ShopItem, "read": c.read(one, two), "steps": press})
			if code(sc) != want || (*acts == 1) != c.runs {
				t.Fatalf("%s (%d acts)", out, *acts)
			}
		})
	}
}

// showingChrome is a paired Chrome that shows *page, and counts its acts.
func showingChrome(t *testing.T, first browser.Page) (*chromeRig, *Grant, *browser.Page, *int) {
	rig := newChromeRig(t)
	g := rig.grant(t, browseOpen, browseAct)
	page, acts := first, 0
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
	return rig, g, &page, &acts
}

// Invariant: what's kept of a page for a late yes, and the name of its showing, hold no word of it, no value and no address, and two tafs' showings of one page can't be matched by them
func TestAShownPageIsKeptWithoutItsWords(t *testing.T) {
	c := newChromeRig(t)
	ctx := context.Background()
	page := latePage()
	page.Fields[1].Value = "someone in particular"
	var names []string
	for _, agent := range []string{"agt_one", "agt_two"} {
		g := c.grantAs(t, agent, browseOpen, browseAct)
		read, showing := cutShowing(c.s.keepShown(ctx, g, page))
		r, err := c.s.shownNamed(ctx, g, read, showing)
		if err != nil || r == nil || showing == "" {
			t.Fatalf("not kept: %q %v", showing, err)
		}
		raw, _ := json.Marshal(r)
		for _, word := range []string{"someone", "Quantity", "Add to cart", "shop.example", "basket"} {
			if strings.Contains(string(raw), word) {
				t.Errorf("%q is kept: %s", word, raw)
			}
		}
		names = append(names, showing)
	}
	if names[0] == names[1] {
		t.Fatal("two tafs' showings of one page have one name")
	}
	// A taf that can't act on a page has none kept.
	looks := c.grantAs(t, "agt_looks", browseOpen)
	if read, showing := cutShowing(c.s.keepShown(ctx, looks, page)); showing != "" || read != browser.Read(page) {
		t.Fatal("kept for a taf that only looks")
	}
}
