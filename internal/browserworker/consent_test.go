package browserworker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// consentCase is one case of the consent wall's shared vector (tafs
// vectors/consent-wall.json, copied byte for byte to
// internal/browser/testdata).
type consentCase struct {
	Name   string `json:"name"`
	HTML   string `json:"html"`
	Target struct {
		List  string `json:"list"`
		Label string `json:"label"`
	} `json:"target"`
	Act *struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	} `json:"act"`
	Expect struct {
		Code string `json:"code"`
		Wall string `json:"wall"`
	} `json:"expect"`
}

func consentVector(t *testing.T) []consentCase {
	t.Helper()
	raw, err := os.ReadFile("../browser/testdata/consent-wall.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Cases []consentCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Cases) == 0 {
		t.Fatalf("the vector: %v", err)
	}
	return v.Cases
}

// countActs is a page script counting every click and input the page sees:
// a refused step runs neither.
const countActs = `<script>window.__acts = 0; for (const t of ["click", "input"]) document.addEventListener(t, () => { window.__acts++; }, true);</script>`

// acts is how many clicks and inputs the page saw.
func (r *viewRig) acts(t *testing.T) int {
	t.Helper()
	var ev struct {
		Result struct {
			Value int `json:"value"`
		} `json:"result"`
	}
	if err := r.sess.c.call(context.Background(), r.sess.sid, "Runtime.evaluate", map[string]any{"expression": "window.__acts", "returnByValue": true}, &ev); err != nil {
		t.Fatal(err)
	}
	return ev.Result.Value
}

// Every case of the shared vector holds in the hosted browser as in the
// owner's Chrome: a step on an element in a consent banner, or under one
// where it would land, is refused consent_wall with the banner's name and
// runs nothing; under a box that isn't a consent banner it's not_visible;
// beside a banner, or on a page with none, it runs.
func TestAHostedStepMeetsTheConsentWallAsTheExtensionDoes(t *testing.T) {
	r := newViewRig(t)
	codes := map[string]bool{}
	for _, c := range consentVector(t) {
		codes[c.Expect.Code] = true
		t.Run(c.Name, func(t *testing.T) {
			ctx := context.Background()
			r.page.Store(c.HTML + countActs)
			page, err := r.sess.Open(ctx, "https://shop.example/tv")
			if err != nil {
				t.Fatal(err)
			}
			ref := ""
			switch c.Target.List {
			case "controls":
				for _, x := range page.Controls {
					if x.Label == c.Target.Label {
						ref = x.Ref
					}
				}
			case "fields":
				for _, x := range page.Fields {
					if x.Label == c.Target.Label {
						ref = x.Ref
					}
				}
			}
			if ref == "" {
				t.Fatalf("the read has no %s %q: %+v %+v", c.Target.List, c.Target.Label, page.Fields, page.Controls)
			}
			step := browser.Step{Click: ref}
			if c.Act != nil && c.Act.Kind == "fill" {
				step = browser.Step{Fill: ref, Value: c.Act.Value}
			}
			_, err = r.sess.Do(ctx, step)
			var refused *browser.StepRefusedError
			switch {
			case c.Expect.Code == "":
				if err != nil {
					t.Fatalf("the step was refused: %v", err)
				}
				if r.acts(t) == 0 {
					t.Error("the step ran nothing")
				}
			case !errors.As(err, &refused):
				t.Fatalf("got %v, want %s", err, c.Expect.Code)
			case refused.Code != c.Expect.Code || refused.Wall != c.Expect.Wall:
				t.Errorf("got %s %q, want %s %q", refused.Code, refused.Wall, c.Expect.Code, c.Expect.Wall)
			case r.acts(t) != 0:
				t.Errorf("a refused step ran %d acts", r.acts(t))
			}
		})
	}
	for _, code := range []string{browser.CodeConsentWall, browser.CodeNotVisible, ""} {
		if !codes[code] {
			t.Errorf("the vector has no case answering %q", code)
		}
	}
}

// A view act on a link under a consent banner is refused as an act is: the
// click would land on the banner. Its name comes with the code, masked.
func TestAHostedViewActUnderAConsentBannerIsRefused(t *testing.T) {
	r := newViewRig(t)
	html := `<main><a id="next" href="/tv?page=2">Next page</a></main>` +
		`<div class="cmp-consent" style="position:fixed;inset:0;z-index:9;background:#fff"><h2>Cookies for card 4111 1111 1111 1111</h2><button type="button">OK</button></div>`
	got := r.act(t, html, "#next", "")
	if got["error"] != browser.CodeConsentWall {
		t.Fatalf("the view act answered %v", got)
	}
	if wall, _ := got["wall"].(string); strings.Contains(wall, "4111") || !strings.HasPrefix(wall, "Cookies for card") {
		t.Errorf("the banner's name is %q", wall)
	}
	if r.otherVisits.Load() != 0 {
		t.Error("the link was followed")
	}
}

// The worker says a consent wall to planque as a refusal, its code and the
// banner's name, never as a failed step; not_visible likewise.
func TestTheWorkerAnswersAPagesRefusalAsItsCode(t *testing.T) {
	for _, c := range []struct {
		value, code, wall string
	}{
		{"consent_wall\nCookie preferences", browser.CodeConsentWall, "Cookie preferences"},
		{"consent_wall\n", browser.CodeConsentWall, ""},
		{"not_visible", browser.CodeNotVisible, ""},
	} {
		code, wall, _ := strings.Cut(c.value, "\n")
		got := browser.StepRefusal(code, wall)
		if got == nil || got.Code != c.code || got.Wall != c.wall {
			t.Errorf("%q: %+v", c.value, got)
		}
	}
	if browser.StepRefusal("the step failed", "") != nil {
		t.Error("a failure read as a page's refusal")
	}
}
