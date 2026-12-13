package planque

import (
	"encoding/json"
	"strings"
	"testing"
)

// noLinkSurvives fails when an app's read passes on a link that opens a file
// with no sign-in: the answer must come out without it (as Docs', Slides' and
// OneDrive's do), while the rest of the answer stays.
func noLinkSurvives(t *testing.T, toolkit, answer, keep string, bad []string, slugs ...string) {
	t.Helper()
	for _, slug := range slugs {
		out, ok := withoutImageLinks(toolkit, slug, json.RawMessage(answer))
		if !ok {
			t.Errorf("%s: a JSON answer withheld", slug)
			continue
		}
		for _, b := range bad {
			if strings.Contains(string(out), b) {
				t.Errorf("%s: a link that opens the file with no sign-in survives (%s)", slug, b)
			}
		}
		if !strings.Contains(string(out), keep) {
			t.Errorf("%s: the rest of the answer went too: %s", slug, out)
		}
	}
}

// Notion answers a Notion-hosted file (an image block, a page cover, a files
// property) with "a temporary public url valid for 1 hour" (Notion's file
// object reference).
func TestANotionReadPassesOnNoHostedFileLink(t *testing.T) {
	const answer = `{"data":{"results":[{"type":"image","image":{"type":"file","file":{"url":"https://prod-files-secure.s3.us-west-2.amazonaws.com/a/b/plan.png?X-Amz-Signature=AAA","expiry_time":"2026-12-13T22:00:00.000Z"}}},{"type":"paragraph","paragraph":{"rich_text":[{"plain_text":"Plan for Q1"}]}}],"cover":{"type":"file","file":{"url":"https://prod-files-secure.s3.us-west-2.amazonaws.com/c/cover.jpg?X-Amz-Signature=BBB","expiry_time":"2026-12-13T22:00:00.000Z"}}},"successful":true}`
	noLinkSurvives(t, "notion", answer, "Plan for Q1", []string{"X-Amz-Signature"},
		"NOTION_FETCH_BLOCK_CONTENTS", "NOTION_FETCH_ALL_BLOCK_CONTENTS", "NOTION_FETCH_BLOCK_METADATA",
		"NOTION_RETRIEVE_PAGE", "NOTION_FETCH_DATABASE", "NOTION_QUERY_DATABASE",
		"NOTION_QUERY_DATABASE_WITH_FILTER", "NOTION_QUERY_DATA_SOURCE", "NOTION_GET_PAGE_PROPERTY_ACTION",
		"NOTION_GET_VIEW_QUERY_RESULTS", "NOTION_SEARCH_NOTION_PAGE")
}

// Airtable answers an attachment cell with its file's url and its thumbnails'
// urls, which "expire 2 hours after being returned from the API" (Airtable's
// field model) and open the file with no sign-in while they last.
func TestAnAirtableRecordReadPassesOnNoAttachmentLink(t *testing.T) {
	const answer = `{"data":{"records":[{"id":"rec1","fields":{"Name":"Plan for Q1","Files":[{"id":"att1","filename":"plan.pdf","url":"https://v5.airtableusercontent.com/v3/u/1/AAA/plan.pdf","thumbnails":{"large":{"url":"https://v5.airtableusercontent.com/v3/u/1/BBB/thumb.png"}}}]}}]},"successful":true}`
	noLinkSurvives(t, "airtable", answer, "Plan for Q1", []string{"airtableusercontent.com"},
		"AIRTABLE_GET_RECORD", "AIRTABLE_LIST_RECORDS")
}

// Zoho's single-document reads answer the document as a PDF file when asked
// with accept pdf or print ("Print the exported pdf"), which the connection
// service hands out as a presigned link. KIFF can hold only those calls, by
// their arguments, which planque can't see, so without KIFF's mark planque
// holds the tools (as Wrike's attachment lists).
func TestAZohoDocumentReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "zoho_books", "ZOHO_BOOKS_GET_INVOICE", "ZOHO_BOOKS_GET_SALES_ORDER", "ZOHO_BOOKS_GET_CREDIT_NOTE")
	heldOnlyWhereKIFFAsks(t, "zoho_invoice", "ZOHO_INVOICE_GET_INVOICE", "ZOHO_INVOICE_GET_CREDIT_NOTE")
}
