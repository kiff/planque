package connector

import "testing"

// A Cal.com private link is a booking URL the owner limits by uses or by
// date: "Anyone with a private URL can use it while it is valid" (Cal.com's
// help on private links). The reads answer each bookingUrl beside the link's
// details, so no response shape shows it, and a tool with no schema shows
// nothing. The test fails until neither read is sent as a read.
func TestACalPrivateLinkReadIsNoRead(t *testing.T) {
	for _, slug := range []string{"CAL_GET_PRIVATE_LINKS", "CAL_GET_EVENT_TYPE_PRIVATE_LINKS"} {
		if (Tool{Toolkit: "cal", Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s is sent as a read, and its answer holds booking links that work with no sign-in", slug)
		}
	}
}
