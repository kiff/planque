package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/mcp"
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
