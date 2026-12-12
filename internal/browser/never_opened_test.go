package browser

import "testing"

// The account pages that hold a person's saved passwords and payment
// methods, and the browser's own store of extensions, are never opened,
// with a site list or without one, as the paired Chrome never opens them.
// Their subdomains neither; a neighbour that only shares the parent stays
// open.
func TestTheNeverOpenedAccountPagesAreSignInPages(t *testing.T) {
	for _, host := range []string{"passwords.google.com", "pay.google.com", "chromewebstore.google.com", "chrome.google.com", "www.chrome.google.com"} {
		if AnySiteRefused(host) == "" {
			t.Errorf("%s opens", host)
		}
	}
	for _, host := range []string{"www.google.com", "maps.google.com"} {
		if why := AnySiteRefused(host); why != "" {
			t.Errorf("%s is refused: %s", host, why)
		}
	}
}
