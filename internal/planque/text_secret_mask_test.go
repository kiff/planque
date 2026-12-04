package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// The secrets a page shows, each of a shape MaskSecrets masks wherever it is, or near a credential word.
var pageSecrets = []string{
	"sk_live_51Habcdefghijklmnop",
	"ghp_16C7e42F292c6912E7710c838347Ae178B4a",
	"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
	"dXNlcjpwYXNzd29yZA==",
	"MIIEowIBAAKCAQEAu1SU1LfVLPHCozMxH2Mo4lgOEePzNm0tRgeLezV6ffAt0gun",
	"3000 6000 0112 3456 7890",
	"abc123def456",
	"hunter2",
	"AbCdEf0123456789AbCdEf0123456789xy",
	"ZyXw9876543210ZyXw9876543210abcdQR",
}

// What stays as written: an order number, a UUID, a git commit.
var pageKept = []string{"112-4567890-1234567", "550e8400-e29b-41d4-a716-446655440000", "9fceb02d0ae598e95dc970b74767f19372d61af8"}

const secretPageText = "Developer settings\n" +
	"Live key sk_live_51Habcdefghijklmnop\n" +
	"Deploy token ghp_16C7e42F292c6912E7710c838347Ae178B4a\n" +
	"Session eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U\n" +
	"Authorization: Basic dXNlcjpwYXNzd29yZA==\n" +
	"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAu1SU1LfVLPHCozMxH2Mo4lgOEePzNm0tRgeLezV6ffAt0gun\n-----END RSA PRIVATE KEY-----\n" +
	"Payouts to FR76 3000 6000 0112 3456 7890 189\n" +
	"Webhook https://hooks.example/in?token=abc123def456 and mirror https://deploy:hunter2@git.example.com/r.git\n" +
	"Votre clé API\nAbCdEf0123456789AbCdEf0123456789xy\n" +
	"Order 112-4567890-1234567, request 550e8400-e29b-41d4-a716-446655440000, commit 9fceb02d0ae598e95dc970b74767f19372d61af8"

func checkSecretsMasked(t *testing.T, op, out string) {
	t.Helper()
	for _, s := range pageSecrets {
		if strings.Contains(out, s) {
			t.Errorf("%s shows %q: %s", op, s, out)
		}
	}
	for _, s := range pageKept {
		if !strings.Contains(out, s) {
			t.Errorf("%s lost %q, which isn't a secret: %s", op, s, out)
		}
	}
	if !strings.Contains(out, "0189") || !strings.Contains(out, "[masked]") {
		t.Errorf("%s: no masked secret or IBAN's last four: %s", op, out)
	}
}

// Invariant: a page read in the owner's Chrome reaches the taf with its keys, tokens, IBANs and credential addresses
// masked by planque, on an open and on a read, whatever the extension sent
// Category: privacy
// Attack: an extension that masks only card numbers sends a page showing an API key, a token, a private key, an IBAN
// and a webhook address with its token, in the text, the title and a field's value
// Refused: each is masked in the answer; an order number, a UUID and a commit stay as written
func TestAChromePagesSecretsAreMaskedByPlanqueOnAnOpenAndARead(t *testing.T) {
	for _, op := range []string{browseOpen, browseRead} {
		t.Run(op, func(t *testing.T) {
			c := newChromeRig(t)
			g := c.grant(t)
			c.answer = func(step map[string]any) (bool, map[string]any, string) {
				return true, shopPage("rd_1", map[string]any{
					"title": "API keys · ghp_16C7e42F292c6912E7710c838347Ae178B4a",
					"text":  secretPageText,
					"fields": []any{
						map[string]any{"ref": "f1", "label": "Secret key", "kind": "text", "value": "ZyXw9876543210ZyXw9876543210abcdQR"},
						map[string]any{"ref": "f2", "label": "Password", "kind": "password", "value": "hunter2"},
					},
				}), ""
			}
			c.online(t)
			out, sc := c.call(g, op, map[string]any{"url": "https://shop.example/"})
			if sc["site"] != "shop.example" {
				t.Fatalf("%s: %s", op, out)
			}
			checkSecretsMasked(t, op, out)
		})
	}
}

// Invariant: a page read in the hosted browser reaches the taf with its keys, tokens, IBANs and credential addresses
// masked, on an open and on a read
// Category: privacy
// Attack: a page shows an API key, a token, a private key, an IBAN and a webhook address with its token
// Refused: each is masked in the answer; an order number, a UUID and a commit stay as written
func TestAHostedPagesSecretsAreMaskedOnAnOpenAndARead(t *testing.T) {
	const keys = "https://shop.example/account/keys"
	for _, op := range []string{browseOpen, browseRead} {
		t.Run(op, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			e.b.Pages = map[string]browser.Page{keys: {URL: keys, Title: "API keys · ghp_16C7e42F292c6912E7710c838347Ae178B4a", Text: secretPageText,
				Fields: []browser.Field{{Ref: "f1", Label: "Secret key", Kind: "text", Value: "ZyXw9876543210ZyXw9876543210abcdQR"}}}}
			out, sc := e.call(g, op, map[string]any{"url": keys})
			if code(sc) != "" {
				t.Fatalf("%s: %s", op, out)
			}
			checkSecretsMasked(t, op, out)
		})
	}
}

// Invariant: a checkout's answer shows its lines, merchant and delivery address as page text is shown, secrets masked
// Category: privacy
// Attack: a line's name on a checkout page carries a token a taf could copy out
// Refused: the answer shows it masked; the pay is compared with the lines as read
func TestACheckoutsLinesShowNoSecret(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	e.b.LineItem = "Gift card ghp_16C7e42F292c6912E7710c838347Ae178B4a"
	out, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout})
	if code(sc) != "" {
		t.Fatalf("checkout: %s", out)
	}
	if strings.Contains(out, "ghp_16C7e42F292c6912E7710c838347Ae178B4a") || !strings.Contains(out, "Gift card [masked]") {
		t.Fatalf("the checkout's answer shows what planque masks: %s", out)
	}
}
