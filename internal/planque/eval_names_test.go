package planque

import (
	"strings"
	"testing"
)

// Invariant: no connection takes the name of a class table that was our own tests'
// Category: authority
// Attack: a managed app whose toolkit spells one: KIFF would class its tools by that table, a charge read a read, uncut
// Refused: it's no app
func TestNoAppTakesTheNameOfATestsTable(t *testing.T) {
	s := &Server{}
	for _, name := range []string{EvalDeskApp, EvalConnectDeskApp, evalPaymentsName} {
		for _, toolkit := range []string{name, strings.ToUpper(name), strings.ReplaceAll(name, "-", "_"), strings.ReplaceAll(name, "-", " ")} {
			g := &Grant{Tenant: tenant, Request: Request{Kind: "connector", Connector: &ConnectorRequest{Provider: "fake", Toolkit: toolkit}}}
			if got := s.appSlug(g); got != "" {
				t.Errorf("a toolkit called %q is the app %q", toolkit, got)
			}
		}
	}
	if got := s.appSlug(&Grant{Tenant: tenant, Request: Request{Kind: "connector", Connector: &ConnectorRequest{Provider: "fake", Toolkit: "slack"}}}); got != "slack" {
		t.Errorf("slack is %q", got)
	}
}
