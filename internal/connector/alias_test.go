package connector

import "testing"

// A tool's alias is the name KIFF's gateway holds a managed app's tool under, and the gateway checks a tool's name
// against it by the same bytes: "connector_" and the first 16 bytes of SHA-256 over the toolkit, a newline and the
// slug, in hex. KIFF's own test pins this same vector, so a change to the format breaks a test on both sides.
func TestAToolsAliasIsTheVectorKIFFChecksNamesAgainst(t *testing.T) {
	if got := (Tool{Toolkit: "outlook", Slug: "OUTLOOK_QUERY_EMAILS"}).Alias(); got != "connector_adf1f1a80dfed71385c386229385d7a8" {
		t.Fatalf("alias of (outlook, OUTLOOK_QUERY_EMAILS): %s", got)
	}
}
