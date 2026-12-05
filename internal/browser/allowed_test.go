package browser

import "testing"

// Every form a browser reads as an address is refused, written out or not;
// a site's name in another script is refused, its xn-- form isn't; and a
// listed site still opens, as do its subdomains.
func TestAllowedRefusesEveryFormOfAnAddress(t *testing.T) {
	for u, want := range map[string]string{
		"https://127.1/":                 CodeAddressPrivate,
		"https://0x7f.1/":                CodeAddressPrivate,
		"https://0177.0.0.1/":            CodeAddressPrivate,
		"https://1.2.3.0x4/":             CodeAddressPrivate,
		"https://2130706433/":            CodeAddressPrivate,
		"https://127.0.0。1/":             CodeAddressPrivate,
		"https://169.254.169．254/":       CodeAddressPrivate,
		"https://10.0.0｡1/":              CodeAddressPrivate,
		"https://localhost。/":            CodeAddressPrivate,
		"https://[::ffff:127.0.0.1]/":    CodeAddressPrivate,
		"https://bücher.example/":        CodeBadURL,
		"https://ｓhop.example/":          CodeBadURL,
		"https://xn--bcher-kva.example/": "",
		"https://shop.example/":          "",
		"https://shop.example./":         "",
		"https://a.shop.example/item":    "",
		"https://shop.example:8443/":     "",
		"https://shop1.example/":         "",
		"https://123shop.example/":       "",
	} {
		if got, why := Allowed(u, nil); got != want {
			t.Errorf("%s: %q (%s), want %q", u, got, why, want)
		}
	}
	if got, _ := Allowed("https://shop。example/", []string{"shop.example"}); got != "" {
		t.Errorf("a listed site written with an ideographic full stop: %q", got)
	}
	if got, _ := Allowed("https://other。example/", []string{"shop.example"}); got != CodeSiteNotListed {
		t.Errorf("an unlisted site written with an ideographic full stop: %q", got)
	}
}

// With no site list (a connection asked before one was required, which
// planque refuses earlier at every call), the site check still leaves open
// only public sites other than ours, sign-in, account and console pages,
// personal sites and the sensitive sites, each with its subdomains. A listed site is the grant's
// own choice and isn't narrowed by them.
func TestAllowedWithNoSitesRefusesOursSignInAndSensitive(t *testing.T) {
	for u, want := range map[string]string{
		"https://cloud.tafs.kiff.dev/":             CodeSiteNotListed,
		"https://planque.kiff.dev/v1":              CodeSiteNotListed,
		"https://KIFF.dev./":                       CodeSiteNotListed,
		"https://app.composio.dev/":                CodeSiteNotListed,
		"https://accounts.google.com/signin":       CodeSiteNotListed,
		"https://login.microsoftonline.com/":       CodeSiteNotListed,
		"https://console.aws.amazon.com/":          CodeSiteNotListed,
		"https://eu-west-1.signin.aws.amazon.com/": CodeSiteNotListed,
		"https://acme.okta.com/":                   CodeSiteNotListed,
		"https://www.paypal.com/":                  CodeSiteNotListed,
		"https://1password.com/":                   CodeSiteNotListed,
		"https://mail.google.com/mail/u/0/":        CodeSiteNotListed,
		"https://outlook.office.com/mail/":         CodeSiteNotListed,
		"https://app.qonto.com/":                   CodeSiteNotListed,
		"https://web.whatsapp.com/":                CodeSiteNotListed,
		"https://admin.google.com/":                CodeSiteNotListed,
		"https://entra.microsoft.com/":             CodeSiteNotListed,
		"https://dashboard.stripe.com/":            CodeSiteNotListed,
		"https://acme.slack.com/":                  CodeSiteNotListed,
		"https://www.notion.com/":                  CodeSiteNotListed,
		"https://notkiff.dev/":                     "",
		"https://kiff.dev.example/":                "",
		"https://www.google.com/search?q=a":        "",
		"https://en.wikipedia.org/":                "",
		"https://shop.example/":                    "",
	} {
		if got, why := Allowed(u, nil); got != want {
			t.Errorf("%s: %q (%s), want %q", u, got, why, want)
		}
	}
	if got, why := Allowed("https://accounts.google.com/", []string{"accounts.google.com"}); got != "" {
		t.Errorf("a site the grant lists is narrowed by the no-list refusals: %q (%s)", got, why)
	}
	if AnySiteRefused("kiff.dev") == "" || AnySiteRefused("shop.example") != "" {
		t.Error("AnySiteRefused doesn't say the same as Allowed")
	}
}
