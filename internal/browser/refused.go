package browser

import (
	"net/url"
	"strings"
)

// Why a site refused the hosted browser (Page.Refused): a captcha, a bot
// check, a denied answer (401, 403 or 429 to the page itself), or a page with
// nothing on it. A refusal is the site's answer: the taf stops there, and is
// never moved to another browser to get past it.
const (
	RefusedCaptcha  = "captcha"
	RefusedBotCheck = "bot_check"
	RefusedDenied   = "denied"
	RefusedEmpty    = "empty"
)

// RefusedReason says why is one of the four.
func RefusedReason(why string) bool {
	switch why {
	case RefusedCaptcha, RefusedBotCheck, RefusedDenied, RefusedEmpty:
		return true
	}
	return false
}

// captchaHosts and botCheckHosts serve nothing but a captcha or a bot check:
// a page that loads from one (or a subdomain) is being challenged.
var (
	captchaHosts  = []string{"hcaptcha.com", "recaptcha.net", "arkoselabs.com", "funcaptcha.com", "friendlycaptcha.com", "mtcaptcha.com", "geetest.com"}
	botCheckHosts = []string{"challenges.cloudflare.com", "captcha-delivery.com", "perimeterx.net", "px-cdn.net", "px-cloud.net", "datadome.co", "kasada.io", "awswaf.com"}
	// challengePaths are a challenge served from a host that serves other
	// things too: Google's reCAPTCHA, and a site's own Cloudflare challenge.
	challengePaths = []struct{ host, path, why string }{
		{"www.google.com", "/recaptcha/", RefusedCaptcha},
		{"www.gstatic.com", "/recaptcha/", RefusedCaptcha},
		{"", "/cdn-cgi/challenge-platform/", RefusedBotCheck},
	}
	// passivePaths are under a challenge path but challenge nothing: Cloudflare
	// loads its passive detection script there on the ordinary pages it fronts,
	// with nothing shown, so a load on one is the shop's own page.
	passivePaths = []struct{ host, path string }{
		{"", "/cdn-cgi/challenge-platform/scripts/jsd/"},
	}
)

// ChallengeHosts are every host that serves only a captcha or a bot check,
// and the shared hosts that serve one on a path: never a page host.
func ChallengeHosts() []string {
	out := append(append([]string{}, captchaHosts...), botCheckHosts...)
	for _, c := range challengePaths {
		if c.host != "" {
			out = append(out, c.host)
		}
	}
	return out
}

func onOrUnder(host, base string) bool {
	return host == base || strings.HasSuffix(host, "."+base)
}

// normalHost is a host as the challenge lists compare it: lower case, without
// a trailing dot.
func normalHost(host string) string { return strings.TrimSuffix(strings.ToLower(host), ".") }

// ChallengeHost is why a request to host is a challenge ("captcha" or
// "bot_check"), or "": only hosts that serve nothing else.
func ChallengeHost(host string) string {
	host = normalHost(host)
	for _, h := range captchaHosts {
		if onOrUnder(host, h) {
			return RefusedCaptcha
		}
	}
	for _, h := range botCheckHosts {
		if onOrUnder(host, h) {
			return RefusedBotCheck
		}
	}
	return ""
}

// load is a URL's host and path as the challenge lists read them, or false
// when raw isn't an absolute URL with a host. The path is as the URL wrote
// it (escapes kept), as a browser's URL reads it.
func load(raw string) (host, path string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", "", false
	}
	return normalHost(u.Hostname()), u.EscapedPath(), true
}

// ChallengePath is why a request to raw is a challenge by its path on a host
// that serves other things too (Google's reCAPTCHA, a site's own Cloudflare
// challenge), or "": never on a passive path (passivePaths).
func ChallengePath(raw string) string {
	host, path, ok := load(raw)
	if !ok {
		return ""
	}
	for _, p := range passivePaths {
		if (p.host == "" || host == p.host) && strings.HasPrefix(path, p.path) {
			return ""
		}
	}
	for _, c := range challengePaths {
		if (c.host == "" || host == c.host) && strings.HasPrefix(path, c.path) {
			return c.why
		}
	}
	return ""
}

// ChallengeURL is why a request to raw is a challenge, by its host or, on a
// host that serves other things too, by its path; or "".
func ChallengeURL(raw string) string {
	host, _, ok := load(raw)
	if !ok {
		return ""
	}
	if why := ChallengeHost(host); why != "" {
		return why
	}
	return ChallengePath(raw)
}

// RefusedOf is why a site refused a browser on one page, the same in the
// hosted browser and the owner's Chrome (kiff/tafs vectors/page-refused.json):
// the challenge of the first load from a challenge host; else that of the
// first load on a challenge path; else denied for a 401, 403 or 429 to the
// page itself; else empty for a 2xx with nothing on it; else "". status is 0
// when it isn't known, and an unknown status is never denied or empty.
func RefusedOf(status int, loads []string, empty bool) string {
	for _, raw := range loads {
		if host, _, ok := load(raw); ok {
			if why := ChallengeHost(host); why != "" {
				return why
			}
		}
	}
	for _, raw := range loads {
		if why := ChallengePath(raw); why != "" {
			return why
		}
	}
	if DeniedStatus(status) {
		return RefusedDenied
	}
	if status >= 200 && status < 300 && empty {
		return RefusedEmpty
	}
	return ""
}

// DeniedStatus says a page's own answer refuses the browser: 401, 403 or 429.
func DeniedStatus(status int) bool { return status == 401 || status == 403 || status == 429 }

// Empty says a page has nothing to read or act on: no text, field, control,
// link, payment frame or checkout.
func (p Page) Empty() bool {
	return strings.TrimSpace(p.Text) == "" && len(p.Fields) == 0 && len(p.Controls) == 0 && len(p.Links) == 0 && !p.PaymentFrame && p.Checkout == nil
}
