package planque

import (
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// fullGrantNamingShop is a full-scope grant whose Card names one site for
// submits, and nothing else.
func fullGrantNamingShop() *Grant {
	return &Grant{ID: "grt_x", ChromeScope: chromeScopeFull, Request: Request{Browser: &BrowserRequest{Driver: DriverExtension,
		Chrome: "chr_0123456789abcdef", Sites: []string{"shop.example"}, Acts: map[string][]string{"shop.example": {actSubmit}}}}}
}

func unnamedFormPage(u string) browser.Page {
	return browser.Page{URL: u, Fields: []browser.Field{
		{Ref: "f1", Kind: "text"}, {Ref: "f2", Kind: "search"}, {Ref: "f3", Kind: "textarea"},
		{Ref: "f4", Kind: "select", Options: []string{"Restricted", "Anyone with the link"}},
		{Ref: "f5", Kind: "checkbox"},
	}}
}

// A page's own script reads a field as it's typed into, with no submit: so
// on a host the Card doesn't name for writes, a fill asks once, by the
// phone's one-tap add, whatever the field's kind. What the taf types may be
// what it read elsewhere.
func TestAFillOnASiteTheCardDoesntNameAsksOnce(t *testing.T) {
	g := fullGrantNamingShop()
	for _, st := range []browser.Step{
		{Fill: "f1", Value: "the balance read from the person's bank mail"},
		{Fill: "f2", Value: "lamps"},
		{Fill: "f3", Value: "line one\nline two"},
	} {
		code, _, host, _ := fullStepRefusal(g, unnamedFormPage("https://news.example/"), st)
		if code != browser.CodeSiteNotNamed || host != "news.example" {
			t.Errorf("fill %s on a site the Card doesn't name ran free (%q %q)", st.Fill, code, host)
		}
		if code, _, _, _ := fullStepRefusal(g, unnamedFormPage("https://shop.example/"), st); code != "" {
			t.Errorf("fill %s on the Card's named site was held: %s", st.Fill, code)
		}
	}
}

// Which option the taf picks, or which box it ticks, is itself what it
// knows, and the page reads it on change; a control can save on change too
// (a share setting's "Anyone with the link"). So on a host the Card doesn't
// name for writes, select and check ask once as a fill does.
func TestASelectOrCheckOnASiteTheCardDoesntNameAsksOnce(t *testing.T) {
	g := fullGrantNamingShop()
	for _, st := range []browser.Step{
		{Select: "f4", Option: "Anyone with the link"},
		{Tick: "f5"},
	} {
		code, _, host, _ := fullStepRefusal(g, unnamedFormPage("https://docs.example/"), st)
		if code != browser.CodeSiteNotNamed || host != "docs.example" {
			t.Errorf("%+v on a site the Card doesn't name ran free (%q %q)", st, code, host)
		}
		if code, _, _, _ := fullStepRefusal(g, unnamedFormPage("https://shop.example/"), st); code != "" {
			t.Errorf("%+v on the Card's named site was held: %s", st, code)
		}
	}
}
