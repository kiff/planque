package guides

import (
	"slices"
	"strings"
	"testing"
)

// A guide's reads are the rows its tools table marks "read", each slug in the
// cell (two on one row too); never a write, a write outside, or an app with no guide.
func TestReadsAreTheRowsTheGuideMarksRead(t *testing.T) {
	reads := Reads("gmail")
	for _, want := range []string{"GMAIL_FETCH_EMAILS", "GMAIL_FETCH_MESSAGE_BY_THREAD_ID", "GMAIL_LIST_LABELS", "GMAIL_LIST_DRAFTS", "GMAIL_GET_DRAFT"} {
		if !slices.Contains(reads, want) {
			t.Errorf("%s isn't among gmail's reads %v", want, reads)
		}
	}
	for _, not := range []string{"GMAIL_CREATE_EMAIL_DRAFT", "GMAIL_SEND_EMAIL", "GMAIL_REPLY_TO_THREAD", "GMAIL_DELETE_MESSAGE"} {
		if slices.Contains(reads, not) {
			t.Errorf("%s is a read: %v", not, reads)
		}
	}
	if got := Reads("no-such-app"); got != nil {
		t.Errorf("an app with no guide has reads: %v", got)
	}
	if got := Reads("readme"); got != nil {
		t.Errorf("the README is no guide: %v", got)
	}
}

// A guide's writes are the rows its tools table marks "write", and those
// marked "write, outside" too (a write that reaches past the app is still a
// write): never a read, or an app with no guide.
func TestWritesAreTheRowsTheGuideMarksWriteOutsideIncluded(t *testing.T) {
	writes := Writes("dropbox")
	for _, want := range []string{"DROPBOX_GET_TEMPORARY_LINK", "DROPBOX_CREATE_SHARED_LINK", "DROPBOX_CREATE_FILE_REQUEST"} {
		if !slices.Contains(writes, want) {
			t.Errorf("%s isn't among dropbox's writes %v", want, writes)
		}
	}
	if slices.Contains(writes, "DROPBOX_GET_METADATA") {
		t.Errorf("DROPBOX_GET_METADATA, a read, is a write: %v", writes)
	}
	for _, want := range []string{"MAILCHIMP_SEND_TEST_EMAIL", "MAILCHIMP_SCHEDULE_CAMPAIGN"} {
		if !slices.Contains(Writes("mailchimp"), want) {
			t.Errorf("%s, a write outside, isn't among mailchimp's writes", want)
		}
	}
	if got := Writes("no-such-app"); got != nil {
		t.Errorf("an app with no guide has writes: %v", got)
	}
}

// Every guide ends with what a failed call returns, whatever the app, with
// the app's own name in it; the shared part is never a guide of its own.
func TestEveryGuideEndsWithWhatAFailedCallReturns(t *testing.T) {
	text, checked, ok := Adapted("airtable")
	if !ok || checked == "" {
		t.Fatalf("airtable: ok %v, checked %q", ok, checked)
	}
	part := text[strings.Index(text, "## What the taf gets back"):]
	if !strings.Contains(part, "`not_granted`") || !strings.Contains(part, "Airtable refused it (it answered 403)") {
		t.Errorf("airtable's guide doesn't end with the shared part, with its name:\n%s", part)
	}
	if strings.Contains(text, "{app}") {
		t.Error("a {app} is left in the served guide")
	}
	if strings.Count(text, "## What the taf gets back") != 1 {
		t.Error("the shared part isn't there exactly once")
	}
	if _, _, ok := Adapted("_refusals"); ok {
		t.Error("the shared part is served as a guide")
	}
	if got := Reads("airtable"); slices.Contains(got, "not_granted") {
		t.Errorf("the shared table's codes count as reads: %v", got)
	}
}

// Stripe's guide says where a cancel is seen while the subscription can still be kept: an agent that lists the cancelled
// alone finds only the ended, and makes an offer that nobody can take.
func TestStripesGuideTellsACancelFromAnEnd(t *testing.T) {
	text, _, ok := Adapted("stripe")
	_, part, found := strings.Cut(text, "## Cancelled subscriptions")
	if !ok || !found {
		t.Fatal("Stripe's guide says nothing of a cancelled subscription")
	}
	part, _, _ = strings.Cut(part, "\n## ")
	for _, want := range []string{"`cancel_at_period_end`", "`canceled_at`", "lists only the ended", "`GetEvents`", "`customer.subscription.updated`", "`customer.subscription.deleted`"} {
		if !strings.Contains(part, want) {
			t.Errorf("the part on a cancelled subscription doesn't name %s:\n%s", want, part)
		}
	}
}
