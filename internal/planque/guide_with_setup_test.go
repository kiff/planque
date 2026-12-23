package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/deploy/guides"
)

// withStripesGuide is the stand-in for Stripe's API having Stripe's own guide, as api.stripe.com does.
func withStripesGuide(t *testing.T) (*env, *restVendor) {
	e, v := stripeShop(t)
	was := guideFor
	t.Cleanup(func() { guideFor = was })
	guideFor = func(host string) string {
		if host == "127.0.0.1" {
			host = "api.stripe.com"
		}
		return guides.For(host)
	}
	return e, v
}

func apiWith(v *restVendor, mark string) map[string]any {
	a := map[string]any{"url": v.URL + "/openapi.json", "base": v.URL + "/v1", "auth": map[string]any{"in": "header", "name": "X-API-Key"}}
	if mark != "" {
		a["guide"] = mark
	}
	return map[string]any{"api": a}
}

// A payment set up by somebody who opened no guide was refused by the app at its first call, after its person signed.
// The answer to the request is the guide now, whole, with what else is wrong with it, and nothing is made; asked again
// with the guide's mark, it's made.
func TestASetupMadeWithoutTheGuideIsAnsweredWithIt(t *testing.T) {
	e, v := withStripesGuide(t)
	st, out := e.askAPIGrant(v, deposit(nil), nil)
	said, _ := out["error"].(string)
	mark, _ := out["want"].(string)
	if st != 400 || out["code"] != CodeCoachRequest || out["field"] != "api.guide" || len(mark) != 8 ||
		!strings.Contains(said, "automatic_payment_methods.allow_redirects") || !strings.Contains(said, `api.guide "`+mark+`"`) {
		t.Fatalf("no guide with the answer: %d %.400v", st, out)
	}
	if len(said) > 24<<10 {
		t.Fatalf("%d bytes: an answer the agent's engine would cut", len(said))
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants", nil, nil, "k_setup"); strings.Contains(mustJSONString(out), "take_deposit") {
		t.Fatalf("a connection was made: %d %v", st, out)
	}
	if st, out := e.askAPIGrant(v, deposit(nil), apiWith(v, mark)); st != 201 {
		t.Fatalf("asked again with the guide's mark: %d %.400v", st, out)
	}
	// An older guide's mark isn't this one's.
	if st, out := e.askAPIGrant(v, deposit(nil), apiWith(v, "0a1b2c3d")); st != 400 || out["want"] != mark {
		t.Fatalf("another mark: %d %.200v", st, out)
	}
}

// What else is wrong with the request comes in the same answer, so it's put right once and not one fault at a time.
func TestTheGuidesAnswerNamesTheRequestsFaultToo(t *testing.T) {
	e, v := withStripesGuide(t)
	st, out := e.askAPIGrant(v, deposit(func(m map[string]any) {
		m["arguments"].(map[string]any)["note"] = map[string]any{"path": "nothing_there", "type": "string"}
	}), nil)
	if said, _ := out["error"].(string); st != 400 || !strings.Contains(said, "Also put right: ") || !strings.Contains(said, "nothing_there") {
		t.Fatalf("%d %.500v", st, out)
	}
}

// Asked what an app's operations take, planque answers with its guide and the mark, so a setup that begins there is
// asked for once.
func TestTheGuideComesWithTheAppsOperations(t *testing.T) {
	e, v := withStripesGuide(t)
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/api/operations", map[string]any{"api": apiWith(v, "")["api"], "operations": []string{"PostPaymentIntents"}}, nil, "k_setup")
	g, _ := out["guide"].(map[string]any)
	mark, _ := g["mark"].(string)
	if text, _ := g["guide"].(string); st != 200 || g["app"] != "stripe" || !strings.Contains(text, "allow_redirects") {
		t.Fatalf("%d %.300v", st, out)
	}
	if st, out := e.askAPIGrant(v, deposit(nil), apiWith(v, mark)); st != 201 {
		t.Fatalf("with the mark it came with: %d %.300v", st, out)
	}
}

// An app with no guide is set up as before, and its operations come with none.
func TestAnAppWithNoGuideIsSetUpAsBefore(t *testing.T) {
	e, v := stripeShop(t)
	if st, out := e.askAPIGrant(v, deposit(nil), nil); st != 201 {
		t.Fatalf("%d %.300v", st, out)
	}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/api/operations", map[string]any{"api": apiWith(v, "")["api"]}, nil, "k_setup")
	if _, has := out["guide"]; st != 200 || has {
		t.Fatalf("%d %.300v", st, out)
	}
}

// A guide is found by its app's own host and no other, and a host has one guide.
func TestAGuideIsFoundByItsAppsHost(t *testing.T) {
	for host, want := range map[string]string{"api.stripe.com": "stripe", "API.Stripe.com": "stripe", "stripe.com": "", "api.stripe.com.example.com": "", "": ""} {
		if got := guides.For(host); got != want {
			t.Errorf("%q: %q, want %q", host, got, want)
		}
	}
	for base, want := range map[string]bool{"https://api.stripe.com/v1": true, "https://api.stripe.com.:443/": true, "https://example.com/api.stripe.com": false, "": false} {
		if g, ok := guideAt(base); ok != want || ok && g.Mark == "" {
			t.Errorf("%q: %v %q", base, ok, g.Mark)
		}
	}
}
