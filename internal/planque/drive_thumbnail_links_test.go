package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// A Drive answer as files.list gives it with fields=*: each file with its
// thumbnailLink, a short-lived link that opens a private file's thumbnail
// with no sign-in, beside the file's own webViewLink, which needs a sign-in
// and stays. One file comes renamed in snake case, as a provider may answer.
const driveFilesAnswer = `{"data":{"files":[
{"id":"f1","name":"Contract.pdf","hasThumbnail":true,"thumbnailLink":"https://lh3.googleusercontent.com/drive-storage/AJQ_1=s220","webViewLink":"https://drive.google.com/file/d/f1/view","iconLink":"https://drive-thirdparty.googleusercontent.com/16/type/application/pdf"},
{"id":"f2","name":"Plan.docx","thumbnail_link":"https://lh3.googleusercontent.com/drive-storage/AJQ_2=s220","webViewLink":"https://drive.google.com/file/d/f2/view"}]},
"successful":true}`

// A changes.list answer: the thumbnail link a level deeper, in changes[].file.
const driveChangesAnswer = `{"data":{"changes":[{"fileId":"f3","removed":false,"file":{"id":"f3","name":"Scan.png","thumbnailLink":"https://lh3.googleusercontent.com/drive-storage/AJQ_3=s220"}}],"newStartPageToken":"42"},"successful":true}`

// A file's metadata, answered as text: the vendor's body as a JSON string.
var driveMetadataAsText = func() string {
	b, _ := json.Marshal(map[string]any{"data": map[string]any{"response_data": `{"id":"f4","name":"Payslip.pdf","thumbnailLink":"https://lh3.googleusercontent.com/drive-storage/AJQ_4=s220"}`}})
	return string(b)
}()

// noThumbnailLink fails t when an answer still holds a file's thumbnail link,
// by its key or its value.
func noThumbnailLink(t *testing.T, tool string, out json.RawMessage) {
	t.Helper()
	s := string(out)
	for _, bad := range []string{"thumbnailLink", "thumbnail_link", "drive-storage"} {
		if strings.Contains(s, bad) {
			t.Errorf("%s: a thumbnail link survives (%s): %s", tool, bad, s)
		}
	}
}

func withoutThumbnails(t *testing.T, toolkit, slug, answer string) string {
	t.Helper()
	out, ok := withoutLinks(toolkit, slug, asked{look: true}, json.RawMessage(answer))
	if !ok {
		t.Fatalf("%s: a JSON answer withheld", slug)
	}
	noThumbnailLink(t, slug, out)
	return string(out)
}

// Drive's reads answer every file's thumbnail link, in files[] and in
// changes[].file: each goes, and the files, their names and their
// webViewLink (which needs a sign-in) stay. The reads stay reads.
func TestADriveFileListAnswersNoThumbnailLink(t *testing.T) {
	for _, slug := range []string{"GOOGLEDRIVE_LIST_FILES", "GOOGLEDRIVE_FIND_FILE", "GOOGLEDRIVE_GET_FILE_METADATA"} {
		out := withoutThumbnails(t, "googledrive", slug, driveFilesAnswer)
		for _, keep := range []string{`"name":"Contract.pdf"`, `"name":"Plan.docx"`, "https://drive.google.com/file/d/f1/view", `"hasThumbnail":true`, "iconLink"} {
			if !strings.Contains(out, keep) {
				t.Fatalf("%s: %s went too: %s", slug, keep, out)
			}
		}
	}
}

func TestADriveChangesListAnswersNoThumbnailLink(t *testing.T) {
	out := withoutThumbnails(t, "googledrive", "GOOGLEDRIVE_LIST_CHANGES", driveChangesAnswer)
	if !strings.Contains(out, `"name":"Scan.png"`) || !strings.Contains(out, `"newStartPageToken":"42"`) {
		t.Fatalf("the change or the page token went too: %s", out)
	}
}

func TestADriveAnswerAsTextAnswersNoThumbnailLink(t *testing.T) {
	out := withoutThumbnails(t, "googledrive", "GOOGLEDRIVE_GET_FILE_METADATA", driveMetadataAsText)
	if !strings.Contains(out, "Payslip.pdf") {
		t.Fatalf("the file went too: %s", out)
	}
}

// Google Super serves the same Drive File resource under its own names.
func TestAGoogleSuperDriveReadAnswersNoThumbnailLink(t *testing.T) {
	for _, slug := range []string{"GOOGLESUPER_LIST_FILES", "GOOGLESUPER_FIND_FILE", "GOOGLESUPER_GET_FILE_METADATA"} {
		withoutThumbnails(t, "googlesuper", slug, driveFilesAnswer)
	}
	withoutThumbnails(t, "GoogleSuper", "googlesuper_list_changes", driveChangesAnswer)
}

// A Drive answer with no thumbnail link in it, as most are, is passed on as it
// came, byte for byte: read for the link, not written again.
func TestADriveAnswerWithNoThumbnailLinkPassesAsItCame(t *testing.T) {
	plain := `{"data": {"files": [{"id": "f5", "name": "Notes.txt", "webViewLink": "https://drive.google.com/file/d/f5/view"}]}, "successful": true}`
	for _, tool := range [][2]string{{"googledrive", "GOOGLEDRIVE_LIST_FILES"}, {"googlesuper", "GOOGLESUPER_FIND_FILE"}} {
		out, ok := withoutLinks(tool[0], tool[1], asked{look: true}, json.RawMessage(plain))
		if !ok || string(out) != plain {
			t.Fatalf("%s: changed or withheld: %s", tool[1], out)
		}
	}
}

// A Docs or Slides read on Google Drive or Google Super loses both: its
// pictures' contentUrl and its files' thumbnail links. One strip doesn't take
// the other's place.
func TestASlidesReadLosesItsPicturesAndItsThumbnailLinks(t *testing.T) {
	both := `{"data":{"presentationId":"p1","slides":[{"pageElements":[{"image":{"contentUrl":"https://lh7-rt.googleusercontent.com/slidesz/AE_9"}}]}],
"file":{"id":"p1","thumbnailLink":"https://lh3.googleusercontent.com/drive-storage/AJQ_9=s220"}},"successful":true}`
	for _, tool := range [][2]string{{"googledrive", "GOOGLEDRIVE_GET_PRESENTATION"}, {"googlesuper", "GOOGLESUPER_PRESENTATIONS_GET"}, {"googlesuper", "GOOGLESUPER_GET_DOCUMENT"}} {
		out := withoutThumbnails(t, tool[0], tool[1], both)
		noImageLink(t, tool[1], json.RawMessage(out))
		if !strings.Contains(out, `"presentationId":"p1"`) {
			t.Fatalf("%s: the presentation went too: %s", tool[1], out)
		}
	}
}

// A tool whose job is the picture (a slide page's thumbnail), which KIFF's
// pinned rows mark as handing it out, is held instead: its answer, if the
// owner lets it run, is passed on whole. Another app's thumbnailLink is
// another app's field, and stays.
func TestAHeldThumbnailToolAndOtherAppsPassAsTheyCame(t *testing.T) {
	for _, tool := range [][2]string{{"googledrive", "GOOGLEDRIVE_GET_PRESENTATION_PAGE_THUMBNAIL"}, {"googlesuper", "GOOGLESUPER_GET_PAGE_THUMBNAIL2"}, {"googlesuper", "GOOGLESUPER_PRESENTATIONS_PAGES_GET_THUMBNAIL"}} {
		if !connector.KIFFHandsOut(tool[0], tool[1]) {
			t.Fatalf("%s: not marked as handing out its picture in the pinned table", tool[1])
		}
		out, ok := withoutLinks(tool[0], tool[1], asked{look: true}, json.RawMessage(driveFilesAnswer))
		if !ok || string(out) != driveFilesAnswer {
			t.Fatalf("%s: changed or withheld: %s", tool[1], out)
		}
	}
	for _, other := range [][2]string{{"dropbox", "DROPBOX_LIST_FOLDER"}, {"box", "BOX_LIST_ITEMS_IN_FOLDER"}} {
		out, ok := withoutLinks(other[0], other[1], asked{look: true}, json.RawMessage(driveFilesAnswer))
		if !ok || string(out) != driveFilesAnswer {
			t.Fatalf("%s: changed or withheld: %s", other[1], out)
		}
	}
}

// Google Sheets and Google Docs serve Drive's File resource through their own
// Drive tools: a file's metadata with any fields asked (thumbnailLink, or *),
// a search of spreadsheets or documents, the changes list, a copy. Their
// thumbnail links go as Drive's and Google Super's do; the files stay.
func TestASheetsOrDocsDriveReadAnswersNoThumbnailLink(t *testing.T) {
	for _, tool := range [][2]string{
		{"googlesheets", "GOOGLESHEETS_GET_DRIVE_FILE_METADATA"},
		{"googlesheets", "GOOGLESHEETS_SEARCH_SPREADSHEETS"},
		{"googledocs", "GOOGLEDOCS_GET_DOCS_DRIVE_FILE_METADATA"},
		{"googledocs", "GOOGLEDOCS_SEARCH_DOCUMENTS"},
		{"googledocs", "GOOGLEDOCS_COPY_DOCUMENT"},
	} {
		out := withoutThumbnails(t, tool[0], tool[1], driveFilesAnswer)
		if !strings.Contains(out, `"name":"Contract.pdf"`) || !strings.Contains(out, "https://drive.google.com/file/d/f1/view") {
			t.Fatalf("%s: the file or its webViewLink went too: %s", tool[1], out)
		}
	}
	withoutThumbnails(t, "googlesheets", "GOOGLESHEETS_LIST_DRIVE_CHANGES", driveChangesAnswer)
	withoutThumbnails(t, "GoogleDocs", "googledocs_get_docs_drive_file_metadata", driveMetadataAsText)
}
