package planque

import (
	"context"
	"strconv"
	"sync/atomic"
	"testing"
)

// One ask opens at most 20 distinct pages on one site: the 21st is refused
// before anything is opened; a page read again isn't counted twice (nor its
// address with another fragment); another site, and another ask, count apart.
func TestAnAskOpensAtMostTwentyPagesOnASite(t *testing.T) {
	e := newEnv(t)
	g := &Grant{ID: "grt_budget"}
	ctx := context.Background()
	for i := range pageBudget {
		if code, why := e.s.pageBudgetRefusal(ctx, g, "run_1", "https://shop.example/p/"+strconv.Itoa(i)); code != "" {
			t.Fatalf("page %d: %s %s", i, code, why)
		}
	}
	if code, _ := e.s.pageBudgetRefusal(ctx, g, "run_1", "https://shop.example/p/20"); code != CodePageBudget {
		t.Fatalf("the 21st page: %q", code)
	}
	for name, u := range map[string]string{
		"a page read again":         "https://shop.example/p/3",
		"the same page, a fragment": "https://shop.example/p/3#reviews",
		"another site":              "https://other.example/p/20",
		"the same site, www":        "", // checked below
	} {
		if u == "" {
			continue
		}
		if code, why := e.s.pageBudgetRefusal(ctx, g, "run_1", u); code != "" {
			t.Errorf("%s: %s %s", name, code, why)
		}
	}
	if code, _ := e.s.pageBudgetRefusal(ctx, g, "run_1", "https://www.shop.example/p/21"); code != CodePageBudget {
		t.Errorf("the same site under www: %q, want the budget", code)
	}
	if code, why := e.s.pageBudgetRefusal(ctx, g, "run_2", "https://shop.example/p/20"); code != "" {
		t.Errorf("another ask: %s %s", code, why)
	}
	if code, why := e.s.pageBudgetRefusal(ctx, &Grant{ID: "grt_other"}, "run_1", "https://shop.example/p/20"); code != "" {
		t.Errorf("another connection: %s %s", code, why)
	}
}

// Past the budget, the owner's Chrome is asked nothing.
func TestPastTheBudgetTheChromeIsAskedNothing(t *testing.T) {
	c := newChromeRig(t)
	g := c.grant(t, browseOpen)
	var asked atomic.Int32
	c.answer = func(step map[string]any) (bool, map[string]any, string) {
		asked.Add(1)
		return true, shopPage("rd_1", map[string]any{"text": "a page"}), ""
	}
	c.online(t)
	for i := range pageBudget {
		if code, _ := c.s.pageBudgetRefusal(context.Background(), g, "", "https://shop.example/p/"+strconv.Itoa(i)); code != "" {
			t.Fatalf("filling the budget: %s", code)
		}
	}
	_, sc := c.call(g, browseOpen, map[string]any{"url": "https://shop.example/"})
	if code(sc) != CodePageBudget || asked.Load() != 0 {
		t.Fatalf("past the budget: %v, the Chrome asked %d times", sc, asked.Load())
	}
}
