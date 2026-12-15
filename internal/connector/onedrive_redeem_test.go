package connector

import "testing"

// OneDrive's get-by-sharing-URL with prefer_redeem is Microsoft Graph's
// Prefer: redeemSharingLink, which gives the caller's account durable access
// to the shared item. The redeem is in an argument planque can't see at
// approval, so planque holds the tool by name, under either spelling of the
// toolkit, and never answers it as a read.
func TestAOneDriveSharingLinkRedeemIsHeld(t *testing.T) {
	const slug = "ONE_DRIVE_GET_DRIVE_ITEM_BY_SHARING_URL"
	for _, toolkit := range []string{"one_drive", "one-drive"} {
		if !reviewedWrite(toolkit, slug) {
			t.Errorf("reviewedWrite(%q, %s) = false: the redeem lets the caller in", toolkit, slug)
		}
		if (Tool{Toolkit: toolkit, Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s/%s: answered as a read", toolkit, slug)
		}
	}
}
