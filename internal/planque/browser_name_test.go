package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/profile"
)

// A browser grant is called by its sites, never its worker's host. A listing
// overwrote a browser grant's stored name with its worker server's empty name,
// and the grant then read as the worker's function address on the owner's
// approval: an address of planque's own infrastructure, meaningless to them.
func TestABrowserGrantIsCalledByItsSites(t *testing.T) {
	g := &Grant{Request: Request{Server: "https://abcdefghijk.lambda-url.eu-west-1.on.aws/mcp",
		Browser: &BrowserRequest{Sites: []string{"shop.example"}, Currency: "EUR"}}}
	for _, name := range []string{"", "worker"} {
		g.VendorName = name
		if got := vendorName(g); got != "shop.example" {
			t.Errorf("stored %q: called %q", name, got)
		}
	}
	if got := (&Server{}).serverVendorName(g, mcp.Server{Name: "planque-browser"}); got != "shop.example" {
		t.Errorf("after a listing: %q", got)
	}
	// The app's name, as the ended connections, the sign-in routes and the spent link draw it.
	g.VendorName = ""
	if got := (&Server{}).appName(g); got != "shop.example" {
		t.Errorf("its app's name: %q", got)
	}
	g.Request.Browser.Sites = nil
	if got := vendorName(g); got != browserVendor {
		t.Errorf("with no sites: %q", got)
	}
	if strings.Contains(vendorName(g), "lambda-url") {
		t.Error("a browser grant is called by its worker's host")
	}
	// Any other grant is called as before: its server's name, else its host.
	other := &Grant{Request: Request{Server: "https://mcp.vendor.example/mcp"}}
	if got := vendorName(other); got != "mcp.vendor.example" {
		t.Errorf("another grant: %q", got)
	}
}

// A browser's name fits the profile named by it, which bounds its vendor: a
// longer list of sites was refused at the request for the length of its name.
// It holds whole sites, and says when there are more.
func TestABrowsersNameFitsItsProfile(t *testing.T) {
	long := strings.Repeat("shop", 15) + ".example"
	for want, sites := range map[string][]string{
		"shop.example, docs.example.org":  {"shop.example", "docs.example.org"},
		long + ", …":                      {long, "docs.example.org", "other.example"},
		strings.Repeat("shop", 19) + "s…": {strings.Repeat("shop", 25) + ".example", "docs.example.org"},
	} {
		b := &BrowserRequest{Sites: sites, Currency: "EUR"}
		if got := browserVendorName(b); got != want || len(got) > profile.MaxVendor {
			t.Errorf("%v: %q, %d long, want %q", sites, got, len(got), want)
		}
		if _, err := browserProfile(b, nil); err != nil && strings.Contains(err.Error(), "vendor") {
			t.Errorf("%v: %v", sites, err)
		}
	}
}
