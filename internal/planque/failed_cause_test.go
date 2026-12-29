package planque

import (
	"testing"

	"github.com/kiff/planque/internal/words"
)

// A failed connection says why and what to do, by its cause, in the person's language: each of planque's causes has its words,
// "declined" keeps its own, and one with no cause, or one an older planque wrote that this one doesn't know, still reads as
// not connected.
//
// Fails when a cause planque writes has no words, or a failed connection's words come from anything but its cause.
func TestAFailedConnectionSaysWhyByItsCause(t *testing.T) {
	causes := []string{FailedNoYesInTime, FailedNoSignInInTime, FailedNotAsAsked, FailedToolsNotApprovedInTime, FailedNoToolsAsked,
		FailedAppUnreachable, FailedToolNotOffered, FailedSignInFailed, FailedNotRegistered}
	g := &Grant{Status: StatusFailed, VendorName: "Stripe", Request: Request{Server: "https://mcp.stripe.example"}}
	for _, lang := range []string{"en", "fr", "ja"} {
		for _, cause := range causes {
			g.FailedCause = cause
			want := words.FailedCauseIn(cause, lang, vendorName(g))
			if want == "" {
				t.Fatalf("%s: no words in %s", cause, lang)
			}
			if got := statusIn(lang, g); got != want {
				t.Errorf("%s in %s: %q, want %q", cause, lang, got, want)
			}
		}
		g.FailedCause = FailedDeclined
		if got := statusIn(lang, g); got != words.DeclinedIn(lang) {
			t.Errorf("declined in %s: %q", lang, got)
		}
		for _, cause := range []string{"", "a_cause_from_later"} {
			g.FailedCause = cause
			if got := statusIn(lang, g); got != words.Approve(lang).NotConnected {
				t.Errorf("%q in %s: %q, want not connected", cause, lang, got)
			}
		}
	}
	// Only while it's failed: a connection that's connected again says nothing of an old cause.
	g.Status, g.FailedCause = StatusConnected, FailedAppUnreachable
	if got := failedCauseOf(g); got != "" {
		t.Errorf("a connected connection's cause: %q", got)
	}
}
