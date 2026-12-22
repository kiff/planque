package planque

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kiff/planque/internal/connector"
)

// imageLinkKeys are the fields Google's Docs and Slides answers put a
// picture's 30-minute link in: Docs' ImageProperties.contentUri and Slides'
// Image.contentUrl (and a picture fill's). Google's references say of both:
// "This URI is tagged with the account of the requester. Anyone with the URI
// effectively accesses the image as the original requester." Matched by name
// without case, and in the snake case a connection provider may answer with.
var imageLinkKeys = map[string]bool{"contenturi": true, "contenturl": true, "content_uri": true, "content_url": true}

// imageLinkReads are the structured Docs and Slides reads whose answers carry
// those links, by app and tool. Their job is the document's text and
// structure, so they stay reads: the links are taken out of the answer before
// it reaches the taf, or is kept, for every Card.
var imageLinkReads = map[string]map[string]bool{
	"googledocs": {"GOOGLEDOCS_GET_DOCUMENT_BY_ID": true},
	"googledrive": {
		"GOOGLEDRIVE_GET_DOCUMENT":     true,
		"GOOGLEDRIVE_GET_PRESENTATION": true,
	},
	"googlesuper": {
		"GOOGLESUPER_GET_DOCUMENT":            true,
		"GOOGLESUPER_GET_DOCUMENT_BY_ID":      true,
		"GOOGLESUPER_GET_PRESENTATION":        true,
		"GOOGLESUPER_PRESENTATIONS_GET":       true,
		"GOOGLESUPER_PRESENTATIONS_PAGES_GET": true,
	},
}

// stripsImageLinks says a tool's answer has its pictures' links taken out.
func stripsImageLinks(toolkit, slug string) bool {
	return imageLinkReads[strings.ToLower(toolkit)][strings.ToUpper(slug)]
}

// downloadLink is a key that holds a Graph driveItem's download link:
// @microsoft.graph.downloadUrl, the older @content.downloadUrl, a flattened
// content.downloadUrl, or the same renamed with _ or - (download_url).
// Microsoft Graph's driveItem reference says it downloads the file's content
// with no sign-in, for about an hour.
func downloadLink(key string) bool {
	k := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(key))
	return strings.Contains(k, "downloadurl")
}

// stripsDownloadLinks says a tool's answer has its driveItems' download links
// taken out: every tool of an app that serves Microsoft Graph's driveItem
// (graphDriveApps) but those whose job is the link (a download, a share, a
// version list), which KIFF's pinned rows mark as handing it out, and which
// are held instead.
func stripsDownloadLinks(toolkit, slug string) bool {
	return graphDriveApps[strings.ToLower(toolkit)] && !connector.KIFFHandsOut(toolkit, slug)
}

// graphDriveApps serve Microsoft Graph's driveItem reads under their own
// names: OneDrive, and Teams, Excel and Outlook (a channel's or a group's
// files, a workbook's, an attachment's). Each driveItem carries the same
// @microsoft.graph.downloadUrl, so each answer has it taken out.
var graphDriveApps = map[string]bool{"one_drive": true, "microsoft_teams": true, "excel": true, "outlook": true}

// hostedFileLink is a link Notion, Airtable or Canva answers that opens a file with
// no sign-in, by what it is rather than by the key it's under (a page's own
// properties and a record's fields are named by the person):
//   - Notion: a Notion-hosted file object, the url beside its expiry_time
//     ("Each time you fetch a Notion-hosted file, it includes a temporary
//     public url valid for 1 hour", Notion's file object reference). It goes
//     whole; an external file (a link the person pasted) has no expiry_time
//     and stays.
//   - Airtable: an attachment's url or a thumbnail's, on Airtable's user
//     content host ("Each attachment includes a URL that expires 2 hours after
//     being returned from the API", Airtable's field model).
//   - Canva: a design's, a page's, an asset's or a brand template's
//     thumbnail url ("expires after 15 minutes. This URL includes a query
//     string that's required for retrieving the thumbnail", Canva's Connect
//     reference), on its export hosts or any Canva host with a signature in
//     its query. A design's edit_url and view_url stay: in Canva's words they
//     are "only accessible to the user that made the API request".
func hostedFileLink(toolkit string) func(string, any) bool {
	switch strings.ToLower(toolkit) {
	case "notion":
		return func(_ string, v any) bool {
			m, ok := v.(map[string]any)
			if !ok {
				return false
			}
			_, hasURL := m["url"]
			_, hasExpiry := m["expiry_time"]
			return hasURL && hasExpiry
		}
	case "airtable":
		return func(_ string, v any) bool {
			s, ok := v.(string)
			if !ok {
				return false
			}
			u, err := url.Parse(strings.TrimSpace(s))
			if err != nil || u.Host == "" {
				return false
			}
			h := strings.ToLower(u.Hostname())
			return h == "airtableusercontent.com" || strings.HasSuffix(h, ".airtableusercontent.com")
		}
	case "canva":
		return func(_ string, v any) bool {
			s, ok := v.(string)
			if !ok {
				return false
			}
			u, err := url.Parse(strings.TrimSpace(s))
			if err != nil || u.Host == "" {
				return false
			}
			h := strings.ToLower(u.Hostname())
			if h == "document-export.canva.com" || h == "export-download.canva.com" {
				return true
			}
			// Any other link of Canva's that carries a signature in its query:
			// the signature is what lets it open with no sign-in.
			if h != "canva.com" && !strings.HasSuffix(h, ".canva.com") {
				return false
			}
			for k := range u.Query() {
				if strings.Contains(strings.ToLower(k), "signature") {
					return true
				}
			}
			return false
		}
	}
	return nil
}

// stripsHostedFileLinks says a tool's answer has its hosted files' links
// taken out: every Notion, Airtable and Canva tool but those whose job is the link
// (Airtable's attachment info), which KIFF's pinned rows mark as handing it
// out, and which are held instead.
func stripsHostedFileLinks(toolkit, slug string) bool {
	return hostedFileLink(toolkit) != nil && !connector.KIFFHandsOut(toolkit, slug)
}

// thumbnailLinkKeys are the fields a Drive File resource puts its thumbnail's
// link in: thumbnailLink, or thumbnail_link as a connection provider may
// answer it. Drive's reference calls it "A short-lived link to the file's
// thumbnail", lasting hours: a picture of the file's first page. It says a
// file not shared publicly needs a credentialed request to open it; a shared
// file's opens for whoever holds the link. It's taken out either way.
var thumbnailLinkKeys = map[string]bool{"thumbnaillink": true, "thumbnail_link": true}

// driveFileApps answer Drive's File resource: Google Drive, Google Super's
// Drive tools, and Google Sheets' and Google Docs' own (a file's metadata, a
// search of spreadsheets or documents, the changes list, a copy, a create, an
// upload). thumbnailLink comes back from any of their tools whose fields ask
// for it, or for *: a file's metadata, a list or a search of files, a list of
// changes (changes[].file), a copy, a create or a trash.
var driveFileApps = map[string]bool{"googledrive": true, "googlesuper": true, "googlesheets": true, "googledocs": true}

// stripsThumbnailLinks says a tool's answer has its files' thumbnail links
// taken out: every Google Drive and Google Super tool but those whose job is
// the picture (a slide page's thumbnail), which KIFF's pinned rows mark as
// handing it out, and which are held instead. The reads stay reads: only the
// link goes.
func stripsThumbnailLinks(toolkit, slug string) bool {
	return driveFileApps[strings.ToLower(toolkit)] && !connector.KIFFHandsOut(toolkit, slug)
}

// linkKey is what a tool's answer has taken out, by key and value, or nil for
// an answer passed on as it came. A tool may have more than one kind taken
// out: a Docs or Slides read on Google Drive or Google Super loses its
// pictures' links and its files' thumbnail links both.
func linkKey(toolkit, slug string) func(string, any) bool {
	var drops []func(string, any) bool
	if stripsImageLinks(toolkit, slug) {
		drops = append(drops, func(k string, _ any) bool { return imageLinkKeys[strings.ToLower(k)] })
	}
	if stripsDownloadLinks(toolkit, slug) {
		drops = append(drops, func(k string, _ any) bool { return downloadLink(k) })
	}
	if stripsHostedFileLinks(toolkit, slug) {
		drops = append(drops, hostedFileLink(toolkit))
	}
	if stripsThumbnailLinks(toolkit, slug) {
		drops = append(drops, func(k string, _ any) bool { return thumbnailLinkKeys[strings.ToLower(k)] })
	}
	switch len(drops) {
	case 0:
		return nil
	case 1:
		return drops[0]
	}
	return func(k string, v any) bool {
		for _, drop := range drops {
			if drop(k, v) {
				return true
			}
		}
		return false
	}
}

// withoutLinks is a tool's answer with every link that lets its holder in taken out, for every app: a field an app
// is known to put one in (linkKey) goes whole, and one inside any text is left out in words (cutEntryLinks). At any
// depth: in objects, in arrays, and in a string that itself holds JSON (a provider may answer the vendor's body as
// text). An answer with none is passed on as it came, byte for byte. ok is false when the answer can't be read as
// JSON: it then isn't passed on, since a link in it couldn't be taken out.
// A link alone in a field is a change's own result, and stays; of a look, it stays when it's the address of a thing whose
// id the answer gives, or the call did. A pass by a published format goes anywhere.
func withoutLinks(toolkit, slug string, was asked, data json.RawMessage) (json.RawMessage, bool) {
	if len(bytes.TrimSpace(data)) == 0 {
		return data, true
	}
	v, err := readAnswer(data)
	if err != nil {
		return nil, false
	}
	// A tool whose job is the link (a download, a share) hands it over: KIFF holds it, and the person said yes to it.
	c := cutter{drop: linkKey(toolkit, slug), text: !connector.KIFFHandsOut(toolkit, slug)}
	if was.look {
		c.held = was.ids()
		c.alone = passes{drawn: true, given: c.holds(v)}
	}
	v = c.cut(v)
	if !c.changed {
		return data, true
	}
	out, err := writeAnswer(v)
	if err != nil {
		return nil, false
	}
	return out, true
}

// cutter takes the links out of one answer, and knows whether it took any.
type cutter struct {
	drop func(string, any) bool
	text bool
	// alone is what counts as a pass in a link that is a field by itself.
	alone passes
	// held are the ids the call itself gave: a base's, a table's.
	held    map[string]bool
	changed bool
}

func (c *cutter) drops(k string, v any) bool {
	if c.drop == nil || !c.drop(k, v) {
		return false
	}
	c.changed = true
	return true
}

func (c *cutter) cut(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			e := x[k]
			if c.drops(k, e) {
				delete(x, k)
				continue
			}
			kept := c.cut(e)
			x[k] = kept
			// A field's own name can be a link (a page's links, each with its count).
			if name, cut := cutEntryLinks(k); c.text && cut {
				c.changed = true
				delete(x, k)
				for n := 2; ; n++ {
					if _, taken := x[name]; !taken {
						break
					}
					name = linkLeftOut + " " + strconv.Itoa(n)
				}
				x[name] = kept
			}
		}
		return x
	case []any:
		out := x[:0]
		for _, e := range x {
			// A link that is itself an item (a list of file links) goes too.
			if c.drops("", e) {
				continue
			}
			out = append(out, c.cut(e))
		}
		return out
	case string:
		// A body answered as text: read it as JSON, and write it back without the links.
		if t := strings.TrimSpace(x); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			if inner, err := readAnswer([]byte(t)); err == nil {
				in := cutter{drop: c.drop, text: c.text, alone: c.alone, held: c.held}
				if in.alone.drawn {
					in.alone.given = in.holds(inner)
				}
				inner = in.cut(inner)
				if !in.changed {
					return x
				}
				b, err := writeAnswer(inner)
				if err != nil {
					return linkLeftOut
				}
				c.changed = true
				return string(b)
			}
		}
		if !c.text {
			return x
		}
		if aLinkAlone(x) {
			out, cut := cutAlone(x, c.alone)
			c.changed = c.changed || cut
			return out
		}
		out, cut := cutLinks(x)
		if !cut {
			out, cut = cutEncoded(x)
		}
		c.changed = c.changed || cut
		return out
	}
	return v
}

// asked is the call an answer is to.
type asked struct {
	// look is KIFF's word that the call only read.
	look bool
	args json.RawMessage
}

func (a asked) ids() map[string]bool {
	v, err := readAnswer(a.args)
	if err != nil {
		return nil
	}
	return idsIn(v)
}

// holds are the ids the taf has once it reads v: v's, and those it asked with.
func (c *cutter) holds(v any) map[string]bool {
	ids := idsIn(v)
	maps.Copy(ids, c.held)
	return ids
}

// withoutLinksIn is withoutLinks for an answer already in a tool result's form: a vendor's own server's, or an API's.
// One that can't be read is said, and not passed on.
//
// What a change's vendor says in a sentence ("Payment link created: https://…") is its own words about what it made, as
// a field is: only a pass by a published format goes from it. JSON in that text is read field by field, as ever.
func withoutLinksIn(vendor string, was asked, res any) any {
	raw, err := json.Marshal(res)
	if err != nil {
		return unreadAnswer(vendor)
	}
	v, err := readAnswer(raw)
	if err != nil {
		return unreadAnswer(vendor)
	}
	changed, restore := false, func() {}
	if !was.look {
		changed, restore = readSentences(v)
	}
	c := cutter{text: true}
	if was.look {
		c.held = was.ids()
		c.alone = passes{drawn: true, given: c.holds(v)}
	}
	v = c.cut(v)
	restore()
	if !c.changed && !changed {
		return res
	}
	out, err := writeAnswer(v)
	if err != nil {
		return unreadAnswer(vendor)
	}
	return out
}

// readSentences takes the published passes out of the sentences a tool result says, and sets them aside until restore.
// A part says it in its own text, or in the text resource it holds (MCP's EmbeddedResource).
func readSentences(v any) (changed bool, restore func()) {
	type aside struct {
		in   map[string]any
		said string
	}
	var kept []aside
	result, _ := v.(map[string]any)
	content, _ := result["content"].([]any)
	for _, e := range content {
		part, _ := e.(map[string]any)
		resource, _ := part["resource"].(map[string]any)
		for _, in := range []map[string]any{part, resource} {
			text, ok := in["text"].(string)
			if _, err := readAnswer([]byte(text)); !ok || err == nil {
				continue
			}
			said, cut := cutLinksAt(text, 0, publishedPass)
			changed = changed || cut
			kept, in["text"] = append(kept, aside{in, said}), ""
		}
	}
	return changed, func() {
		for _, k := range kept {
			k.in["text"] = k.said
		}
	}
}

func unreadAnswer(vendor string) map[string]any {
	return toolResult(vendor+" answered, but planque couldn't read the answer to take out the links it holds, so it isn't passed on. It isn't sent again: check "+vendor+" before you make a new call.", true)
}
