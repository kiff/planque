package connector

import "testing"

// A Cal.com booking's uid is its cancel and reschedule link: the attendee's
// email links are /booking/{uid}?cancel=true and /reschedule/{uid}, with no
// token beside the uid, and the cancel route takes a caller with no session.
// Booking reads answer each uid beside the booking's details, so neither the
// shape nor the name shows it. The test fails until no booking read is sent
// as a read.
func TestACalBookingReadIsNoRead(t *testing.T) {
	for _, slug := range []string{"CAL_FETCH_ALL_BOOKINGS", "CAL_RETRIEVE_BOOKING_DETAILS_BY_UID", "CAL_GET_TEAM_BOOKINGS"} {
		if (Tool{Toolkit: "cal", Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s is sent as a read, and its answer holds booking uids that cancel or move a booking with no sign-in", slug)
		}
	}
}
