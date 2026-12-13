package planque

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// A Docs answer as documents.get gives it: an inline picture's properties in
// inlineObjects, and a positioned one's, each with the 30-minute contentUri
// beside the picture's own sourceUri.
const docsAnswer = `{"data":{"documentId":"d1","title":"Plan","body":{"content":[{"paragraph":{"elements":[{"textRun":{"content":"Hello"}}]}}]},
"inlineObjects":{"kix.1":{"inlineObjectProperties":{"embeddedObject":{"imageProperties":{"contentUri":"https://lh7-rt.googleusercontent.com/docsz/AD_4","sourceUri":"https://example.com/a.png"}}}}},
"positionedObjects":{"kix.2":{"positionedObjectProperties":{"embeddedObject":{"imageProperties":{"contentUri":"https://lh7-rt.googleusercontent.com/docsz/AD_5"}}}}},
"tabs":[{"documentTab":{"inlineObjects":{"kix.3":{"inlineObjectProperties":{"embeddedObject":{"imageProperties":{"contentUri":"https://lh7-rt.googleusercontent.com/docsz/AD_6"}}}}}}}]},"successful":true}`

// A Slides answer as presentations.get gives it: a picture's contentUrl, a
// page's picture fill's, and a layout's, at three depths.
const slidesAnswer = `{"data":{"presentationId":"p1","title":"Deck","slides":[{"objectId":"s1",
"pageElements":[{"objectId":"i1","image":{"contentUrl":"https://lh7-rt.googleusercontent.com/slidesz/AE_1","sourceUrl":"https://example.com/b.png"}}],
"pageProperties":{"pageBackgroundFill":{"stretchedPictureFill":{"contentUrl":"https://lh7-rt.googleusercontent.com/slidesz/AE_2"}}}}],
"layouts":[{"pageElements":[{"shape":{"shapeProperties":{"shapeBackgroundFill":{"stretchedPictureFill":{"contentUrl":"https://lh7-rt.googleusercontent.com/slidesz/AE_3"}}}}}]}]},"successful":true}`

// A page as presentations.pages.get gives it: the page alone.
const slidesPageAnswer = `{"data":{"objectId":"s1","pageElements":[{"image":{"contentUrl":"https://lh7-rt.googleusercontent.com/slidesz/AE_4"}}],
"pageProperties":{"pageBackgroundFill":{"stretchedPictureFill":{"contentUrl":"https://lh7-rt.googleusercontent.com/slidesz/AE_5"}}}},"successful":true}`

// noImageLink fails t when an answer still holds a picture's link, by its key
// or its value.
func noImageLink(t *testing.T, tool string, out json.RawMessage) {
	t.Helper()
	s := string(out)
	for _, bad := range []string{"contentUri", "contentUrl", "content_uri", "content_url", "googleusercontent.com/docsz", "googleusercontent.com/slidesz"} {
		if strings.Contains(s, bad) {
			t.Errorf("%s: a picture's link survives (%s): %s", tool, bad, s)
		}
	}
}

func stripped(t *testing.T, toolkit, slug, answer string) string {
	t.Helper()
	out, ok := withoutImageLinks(toolkit, slug, json.RawMessage(answer))
	if !ok {
		t.Fatalf("%s: a JSON answer withheld", slug)
	}
	noImageLink(t, slug, out)
	return string(out)
}

// Each Docs read: every contentUri goes, the text and the picture's own
// sourceUri stay.
func TestGoogleDocsGetDocumentByIDAnswersNoPictureLink(t *testing.T) {
	out := stripped(t, "googledocs", "GOOGLEDOCS_GET_DOCUMENT_BY_ID", docsAnswer)
	if !strings.Contains(out, `"content":"Hello"`) || !strings.Contains(out, "https://example.com/a.png") {
		t.Fatalf("the document's text or source went too: %s", out)
	}
}

func TestGoogleDriveGetDocumentAnswersNoPictureLink(t *testing.T) {
	stripped(t, "googledrive", "GOOGLEDRIVE_GET_DOCUMENT", docsAnswer)
}

func TestGoogleSuperGetDocumentAnswersNoPictureLink(t *testing.T) {
	stripped(t, "googlesuper", "GOOGLESUPER_GET_DOCUMENT", docsAnswer)
}

func TestGoogleSuperGetDocumentByIDAnswersNoPictureLink(t *testing.T) {
	stripped(t, "googlesuper", "GOOGLESUPER_GET_DOCUMENT_BY_ID", docsAnswer)
}

// Each Slides read: every contentUrl goes, the deck and its own sourceUrl stay.
func TestGoogleDriveGetPresentationAnswersNoPictureLink(t *testing.T) {
	out := stripped(t, "googledrive", "GOOGLEDRIVE_GET_PRESENTATION", slidesAnswer)
	if !strings.Contains(out, `"title":"Deck"`) || !strings.Contains(out, "https://example.com/b.png") {
		t.Fatalf("the deck or its source went too: %s", out)
	}
}

func TestGoogleSuperGetPresentationAnswersNoPictureLink(t *testing.T) {
	stripped(t, "googlesuper", "GOOGLESUPER_GET_PRESENTATION", slidesAnswer)
}

func TestGoogleSuperPresentationsGetAnswersNoPictureLink(t *testing.T) {
	stripped(t, "googlesuper", "GOOGLESUPER_PRESENTATIONS_GET", slidesAnswer)
}

func TestGoogleSuperPresentationsPagesGetAnswersNoPictureLink(t *testing.T) {
	stripped(t, "googlesuper", "GOOGLESUPER_PRESENTATIONS_PAGES_GET", slidesPageAnswer)
}

// However the answer comes: the vendor's body as a JSON string, the keys in
// snake case or another case, the app's or tool's name in another case.
func TestAPictureLinkGoesHoweverTheAnswerComes(t *testing.T) {
	asText, _ := json.Marshal(map[string]any{"data": map[string]any{"response_data": slidesAnswer}, "successful": true})
	stripped(t, "googlesuper", "GOOGLESUPER_PRESENTATIONS_GET", string(asText))
	stripped(t, "GoogleSuper", "googlesuper_get_presentation",
		`{"data":{"slides":[{"pageElements":[{"image":{"content_url":"https://lh7-rt.googleusercontent.com/slidesz/AE_6","ContentURL":"x"}}]}]}}`)
	stripped(t, "googledocs", "GOOGLEDOCS_GET_DOCUMENT_BY_ID", `[{"imageProperties":{"content_uri":"https://lh7-rt.googleusercontent.com/docsz/AD_7"}}]`)
	// A body answered as text that is a JSON array, not an object.
	arrayAsText, _ := json.Marshal(map[string]any{"data": map[string]any{"response_data": `[{"imageProperties":{"contentUri":"https://lh7-rt.googleusercontent.com/docsz/AD_9"}}]`}})
	stripped(t, "googledocs", "GOOGLEDOCS_GET_DOCUMENT_BY_ID", string(arrayAsText))
}

// An answer that isn't JSON isn't passed on: a link in it couldn't be taken
// out. Another tool's answer, links and all, is passed on as it came.
func TestAnUnreadableAnswerIsWithheldAndOtherToolsPassAsTheyCame(t *testing.T) {
	if _, ok := withoutImageLinks("googledocs", "GOOGLEDOCS_GET_DOCUMENT_BY_ID", json.RawMessage(`contentUri: https://lh7-rt.googleusercontent.com/docsz/AD_8`)); ok {
		t.Fatal("an answer that isn't JSON was passed on")
	}
	for _, other := range [][2]string{{"googledocs", "GOOGLEDOCS_GET_DOCUMENT_PLAINTEXT"}, {"googledrive", "GOOGLEDRIVE_GET_FILE_METADATA"}, {"gmail", "GMAIL_FETCH_EMAILS"}} {
		out, ok := withoutImageLinks(other[0], other[1], json.RawMessage(docsAnswer))
		if !ok || string(out) != docsAnswer {
			t.Fatalf("%s: changed or withheld: %s", other[1], out)
		}
	}
}

// The connector call takes the links out before the answer is the taf's, or
// kept: the only toolResult of a vendor's data is the stripped one.
func TestTheCallPassesOnlyTheStrippedAnswer(t *testing.T) {
	src, err := os.ReadFile("connectors.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Contains(s, "toolResult(string(result.Data)") {
		t.Fatal("a vendor's answer is passed on as it came")
	}
	if !strings.Contains(s, "data, ok := withoutImageLinks(t.Connector.Toolkit, t.Connector.Slug, result.Data)") ||
		!strings.Contains(s, "return OpDone, toolResult(string(data), false)") {
		t.Fatal("the call doesn't pass its answer through withoutImageLinks")
	}
}
