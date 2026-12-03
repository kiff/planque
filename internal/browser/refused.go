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

// ChallengeHost is why a request to host is a challenge ("captcha" or
// "bot_check"), or "": only hosts that serve nothing else.
func ChallengeHost(host string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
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

// ChallengeURL is why a request to raw is a challenge, by its host or, on a
// host that serves other things too, by its path; or "".
func ChallengeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if why := ChallengeHost(u.Hostname()); why != "" {
		return why
	}
	host := strings.ToLower(u.Hostname())
	for _, c := range challengePaths {
		if (c.host == "" || host == c.host) && strings.HasPrefix(u.Path, c.path) {
			return c.why
		}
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
