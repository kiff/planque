package connector

import "testing"

// A Calendly invitee carries cancel_url and reschedule_url, "Link to
// cancelling the event for the invitee" and "Link to rescheduling the event
// for the invitee" (Calendly's API reference), and the invitee uses them from
// the confirmation without signing in. A read that answers them hands out
// links that let whoever holds them cancel or move someone else's booking.
// The fields sit beside the invitee's own details with no expiry, and the
// names say "get" and "list", so neither the shape nor the name shows it.
// The test fails until neither read is sent as a read.
func TestACalendlyInviteeReadIsNoRead(t *testing.T) {
	for _, slug := range []string{"CALENDLY_GET_EVENT_INVITEE", "CALENDLY_LIST_EVENT_INVITEES"} {
		tool := Tool{Toolkit: "calendly", Slug: slug, ReadOnly: true}
		if tool.Reads() {
			t.Errorf("%s is sent as a read, and its answer holds links that cancel or move an invitee's booking", slug)
		}
	}
}
