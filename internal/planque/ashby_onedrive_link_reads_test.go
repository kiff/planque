package planque

import "testing"

// Ashby's AI Notetaker transcript read answers a pre-signed URL to the
// transcript (no sign-in, 5 minutes), and its synchronous report read answers
// a presigned S3 URL to the report's data for the url result style and for
// any completed report over the inline cap.
func TestAnAshbyTranscriptOrReportLinkGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "ashby", "ASHBY_INFO_NOTETAKER_TRANSCRIPT", "ASHBY_SYNCHRONOUS_REPORT")
}

// OneDrive's item reads, finds, lists, searches and change feeds answer
// driveItems, and Microsoft Graph documents a download URL on a driveItem
// that opens the file with no sign-in for about an hour, without saying a
// read leaves it out when no select is sent. These are the reads KIFF's
// reviewed OneDrive table asks on every call unless the call's own select
// leaves the link out; without KIFF's mark, planque holds them.
func TestAOneDriveItemReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "one_drive",
		"ONE_DRIVE_GET_ITEM", "ONE_DRIVE_GET_ITEM_BY_PATH", "ONE_DRIVE_GET_DRIVE_ITEM_BY_SHARING_URL",
		"ONE_DRIVE_GET_SHARE", "ONE_DRIVE_GET_ROOT", "ONE_DRIVE_GET_SPECIAL_FOLDER", "ONE_DRIVE_GET_FOLLOWED_ITEM",
		"ONE_DRIVE_LIST_ALL_DRIVE_ITEMS", "ONE_DRIVE_LIST_FOLDER_CHILDREN", "ONE_DRIVE_LIST_SHARED_DRIVE_ITEM_CHILDREN",
		"ONE_DRIVE_LIST_ROOT_DRIVE_CHANGES", "ONE_DRIVE_LIST_SITE_ITEMS_DELTA", "ONE_DRIVE_TRACK_FOLDER_CHANGES",
		"ONE_DRIVE_SEARCH_ITEMS", "ONE_DRIVE_SEARCH_DRIVE_ITEMS", "ONE_DRIVE_LIST_ONEDRIVE_SHARED_ITEMS",
		"ONE_DRIVE_ONEDRIVE_FIND_FILE", "ONE_DRIVE_ONEDRIVE_FIND_FOLDER", "ONE_DRIVE_ONEDRIVE_LIST_ITEMS")
}
