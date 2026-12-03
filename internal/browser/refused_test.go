package browser

import "testing"

// A challenge is a host that serves nothing else (or its subdomain), or a
// path on a host that serves other things too; a look-alike host isn't one.
// A page's refusal is kept only as one of the four reasons.
func TestAChallengeIsKnownByItsHostOrPath(t *testing.T) {
	for raw, want := range map[string]string{
		"https://hcaptcha.com/1/api.js":                         RefusedCaptcha,
		"https://newassets.hcaptcha.com/x":                      RefusedCaptcha,
		"https://challenges.cloudflare.com/turnstile/v0/api.js": RefusedBotCheck,
		"https://geo.captcha-delivery.com/captcha/":             RefusedBotCheck,
		"https://www.google.com/recaptcha/api.js":               RefusedCaptcha,
		"https://shop.example/cdn-cgi/challenge-platform/h/b":   RefusedBotCheck,
		"https://www.google.com/maps":                           "",
		"https://nothcaptcha.com/":                              "",
		"https://hcaptcha.com.example/":                         "",
		"https://shop.example/cdn-cgi/image/x.png":              "",
		"not a url \x00":                                        "",
	} {
		if got := ChallengeURL(raw); got != want {
			t.Errorf("ChallengeURL(%q) = %q, want %q", raw, got, want)
		}
	}
	for why, keep := range map[string]bool{RefusedCaptcha: true, RefusedBotCheck: true, RefusedDenied: true, RefusedEmpty: true, "": false, "maybe": false} {
		if got := Mask(Page{Refused: why}, 0).Refused; (got != "") != keep {
			t.Errorf("Mask kept refused %q as %q", why, got)
		}
	}
	if !(Page{}).Empty() || (Page{Text: "x"}).Empty() || (Page{Links: []Link{{Ref: "a"}}}).Empty() {
		t.Error("Empty")
	}
}
