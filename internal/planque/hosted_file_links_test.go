package planque

import (
	"encoding/json"
	"strings"
	"testing"
)

// noLinkSurvives fails when an app's read passes on a link that opens a file
// with no sign-in: the answer must come out without it (as Docs', Slides' and
// OneDrive's do), while the rest of the answer stays.
func noLinkSurvives(t *testing.T, toolkit, answer string, keep, bad []string, slugs ...string) {
	t.Helper()
	for _, slug := range slugs {
		out, ok := withoutLinks(toolkit, slug, json.RawMessage(answer))
		if !ok {
			t.Errorf("%s: a JSON answer withheld", slug)
			continue
		}
		for _, b := range bad {
			if strings.Contains(string(out), b) {
				t.Errorf("%s: a link that opens the file with no sign-in survives (%s)", slug, b)
			}
		}
		for _, k := range keep {
			if !strings.Contains(string(out), k) {
				t.Errorf("%s: %s went too: %s", slug, k, out)
			}
		}
	}
}

// Notion answers a Notion-hosted file (an image block, a page cover, a files
// property) with "a temporary public url valid for 1 hour" (Notion's file
// object reference). An external file (a link the person pasted) has no
// expiry and stays, as does a page's own url property.
const notionAnswer = `{"data":{"results":[` +
	`{"type":"image","image":{"type":"file","file":{"url":"https://prod-files-secure.s3.us-west-2.amazonaws.com/a/b/plan.png?X-Amz-Signature=AAA","expiry_time":"2026-12-13T22:00:00.000Z"}}},` +
	`{"type":"image","image":{"type":"external","external":{"url":"https://example.com/pasted.png"}}},` +
	`{"type":"paragraph","paragraph":{"rich_text":[{"plain_text":"Plan for Q1"}]}}],` +
	`"cover":{"type":"file","file":{"url":"https://prod-files-secure.s3.us-west-2.amazonaws.com/c/cover.jpg?X-Amz-Signature=BBB","expiry_time":"2026-12-13T22:00:00.000Z"}},` +
	`"properties":{"Attachments":{"type":"files","files":[{"name":"plan.pdf","type":"file","file":{"url":"https://prod-files-secure.s3.us-west-2.amazonaws.com/d/plan.pdf?X-Amz-Signature=CCC","expiry_time":"2026-12-13T22:00:00.000Z"}}]},` +
	`"Site":{"type":"url","url":"https://example.com/site"}}},"successful":true}`

func TestANotionReadPassesOnNoHostedFileLink(t *testing.T) {
	noLinkSurvives(t, "notion", notionAnswer,
		[]string{"Plan for Q1", "https://example.com/pasted.png", "https://example.com/site", `"name":"plan.pdf"`},
		[]string{"X-Amz-Signature", "prod-files-secure"},
		"NOTION_FETCH_BLOCK_CONTENTS", "NOTION_FETCH_ALL_BLOCK_CONTENTS", "NOTION_FETCH_BLOCK_METADATA",
		"NOTION_RETRIEVE_PAGE", "NOTION_FETCH_DATABASE", "NOTION_QUERY_DATABASE",
		"NOTION_QUERY_DATABASE_WITH_FILTER", "NOTION_QUERY_DATA_SOURCE", "NOTION_GET_PAGE_PROPERTY_ACTION",
		"NOTION_GET_VIEW_QUERY_RESULTS", "NOTION_SEARCH_NOTION_PAGE")
	// A write answers the page it made, covers and files included.
	noLinkSurvives(t, "Notion", notionAnswer, []string{"Plan for Q1"}, []string{"X-Amz-Signature"}, "NOTION_CREATE_NOTION_PAGE")
}

// Airtable answers an attachment cell with its file's url and its thumbnails'
// urls, which "expire 2 hours after being returned from the API" (Airtable's
// field model) and open the file with no sign-in while they last. A record's
// own URL field, named url by the person, stays.
const airtableAnswer = `{"data":{"records":[{"id":"rec1","fields":{"Name":"Plan for Q1","url":"https://example.com/site",` +
	`"Files":[{"id":"att1","filename":"plan.pdf","url":"https://v5.airtableusercontent.com/v3/u/1/AAA/plan.pdf",` +
	`"thumbnails":{"large":{"url":"https://v5.airtableusercontent.com/v3/u/1/BBB/thumb.png","width":512}}}],` +
	`"Links":["https://dl.airtableusercontent.com/x/CCC","https://example.com/kept"]}}]},"successful":true}`

func TestAnAirtableRecordReadPassesOnNoAttachmentLink(t *testing.T) {
	noLinkSurvives(t, "airtable", airtableAnswer,
		[]string{"Plan for Q1", "https://example.com/site", `"filename":"plan.pdf"`, `"width":512`, "https://example.com/kept"},
		[]string{"airtableusercontent.com"},
		"AIRTABLE_GET_RECORD", "AIRTABLE_LIST_RECORDS")
}

// The same links in a body answered as text come out too.
func TestAHostedFileLinkInATextBodyGoes(t *testing.T) {
	for toolkit, answer := range map[string]string{"notion": notionAnswer, "airtable": airtableAnswer} {
		var v any
		if err := json.Unmarshal([]byte(answer), &v); err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(v.(map[string]any)["data"])
		text, _ := json.Marshal(map[string]any{"data": map[string]any{"response": string(body)}})
		out, ok := withoutLinks(toolkit, "X", text)
		if !ok || strings.Contains(string(out), "X-Amz-Signature") || strings.Contains(string(out), "airtableusercontent.com") ||
			!strings.Contains(string(out), "Plan for Q1") {
			t.Errorf("%s: a text body kept a hosted file's link, or lost the rest: %s", toolkit, out)
		}
	}
}

// Airtable's attachment info is the link itself: KIFF's row hands it out, so
// it is held, never sent with the link taken out. Another app's answer, even
// one shaped like these, is passed on as it came.
func TestAHostedFileLinkIsTakenOutOnlyInNotionAndAirtable(t *testing.T) {
	if stripsHostedFileLinks("airtable", "AIRTABLE_GET_ATTACHMENT_INFO") {
		t.Error("AIRTABLE_GET_ATTACHMENT_INFO: stripped, when KIFF's row holds it")
	}
	for _, toolkit := range []string{"github", "googledrive", "slack", "dropbox"} {
		for _, answer := range []string{notionAnswer, airtableAnswer} {
			out, ok := withoutLinks(toolkit, "X_GET", json.RawMessage(answer))
			if !ok || string(out) != answer {
				t.Errorf("%s: an answer changed: %s", toolkit, out)
			}
		}
	}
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
