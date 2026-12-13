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

// Cal.com's first API's booking references (by id, or all of them) answered
// the stored record with its meetingUrl and meetingPassword: a join link and
// its password. v2 reaches references only by the booking's uid, and its
// answer carries neither, so that read stays a read.
func TestACalStoredReferenceReadIsNoRead(t *testing.T) {
	for _, slug := range []string{"CAL_GET_BOOKING_REFERENCE_BY_ID", "CAL_LIST_BOOKING_REFERENCES"} {
		if (Tool{Toolkit: "cal", Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s is sent as a read, and its answer can hold a meeting's join link and password", slug)
		}
	}
	if !(Tool{Toolkit: "cal", Slug: "CAL_GET_BOOKING_REFERENCES", ReadOnly: true}).Reads() {
		t.Error("CAL_GET_BOOKING_REFERENCES, v2's references by uid with no link or password, is no longer a read")
	}
}
