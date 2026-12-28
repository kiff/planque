package planque

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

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

// heldField is a field that lets whoever holds it act, by its app's own reference. alone says that the name tells by itself:
// it goes from every app's answers, since a shop's own server can pass on a payment of its Stripe. follows says that the
// field lets nobody in and tells one card at every payment: words of its own stand in its place, and in a text
// its name counts only as a field's, in quotation marks, since a shop may sell what the word means.
type heldField struct {
	app, name string
	alone     bool
	follows   bool
}

// neverHandedOver are those fields, wherever in an answer they stand. They go by whatever door the answer came: a managed
// connection, a vendor's own server, an API key, an app's event, a refusal's words (way_out.go). Only a tool whose job is
// the field keeps it, which KIFF's pinned rows hold instead.
//   - Stripe's client_secret, on a payment, a setup or an invoice's own: with the account's publishable key it completes the
//     payment, and "should not be stored, logged, or exposed to anyone other than the customer". Any read that takes expand
//     can bring one, and so does a refused card.
//   - GitHub's temp_clone_token, on a repository: "a temporary credential for read-only Git access".
//   - ClickUp's token, in a task's sharing: the end of its public link, which opens the task with no sign-in once shared.
//   - Sentry's shareId, on an issue: the end of its public link, the same.
//   - Stripe's fingerprint, on a card or a bank account: "Uniquely identifies this particular card number", so it's the same
//     at each payment of one card, whoever pays with it. No job needs it: the brand and the last four digits stay.
var neverHandedOver = []heldField{
	{app: "stripe", name: "client_secret", alone: true},
	{app: "github", name: "temp_clone_token", alone: true},
	{app: "clickup", name: "token"},
	{app: "sentry", name: "share_id"},
	{app: "stripe", name: "fingerprint", follows: true},
}

// heldFields are those of one app, or of one planque doesn't know. The app is told by KIFF's name for it or by the vendor's own address, so a
// connection somebody made by hand to an app's address is that app's too.
func heldFields(app, host string) []heldField {
	app, labels := linkFieldName(app), strings.Split(strings.ToLower(host), ".")
	return slices.DeleteFunc(slices.Clone(neverHandedOver), func(f heldField) bool {
		return f.app != app && !slices.Contains(labels, f.app) && !(f.alone && app == "")
	})
}

// heldKeys are the fields that tell by themselves, whichever app answers. They go from what the app says, and not from a
// text inside it: a file or a mail somebody keeps with such a word in it is their own.
var heldKeys = slices.DeleteFunc(slices.Clone(neverHandedOver), func(f heldField) bool { return !f.alone })

// is says that k is the field. One that tells by itself is the same after a prefix: Stripe sends a buyer back with
// payment_intent_client_secret and setup_intent_client_secret.
func (f heldField) is(k string) bool {
	k, name := linkFieldName(k), linkFieldName(f.name)
	return k == name || f.alone && strings.HasSuffix(k, name)
}

// inText is the field with its value in words that aren't JSON: an answer cut short, a body quoted in a sentence, a JSON
// held in a text with its quotes escaped. The value goes, and what names it stays.
func (f heldField) inText() *regexp.Regexp { return heldInText()[f.name] }

// leftOut is what stands in the field's place in a text.
func (f heldField) leftOut() string {
	if f.follows {
		return holeOpens + " left out: it tells one card at every payment" + holeCloses
	}
	return linkLeftOut
}

var heldInText = sync.OnceValue(func() map[string]*regexp.Regexp {
	out := map[string]*regexp.Regexp{}
	for _, f := range neverHandedOver {
		name := strings.ReplaceAll(regexp.QuoteMeta(f.name), "_", "[_-]?")
		if f.alone {
			name = "[a-z0-9_-]*" + name
		}
		if f.follows {
			out[f.name] = regexp.MustCompile(`(?i)(["']` + name + `\\*["']\s*:\s*\\*["']?)[^\s"'\\,;&}\]]+`)
			continue
		}
		out[f.name] = regexp.MustCompile(`(?i)((?:^|[^a-z0-9_-])` + name + `\\*["']?\s*[:=]\s*\\*["']?)[^\s"'\\,;&}\]]+`)
	}
	return out
})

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
// is known to put one in (linkKey) goes whole, a field KIFF's row names for the tool holds words in its place whatever its
// value looks like (linkPlaces), and one inside any text is left out in words (cutEntryLinks). At any
// depth: in objects, in arrays, and in a string that itself holds JSON (a provider may answer the vendor's body as
// text). An answer with none is passed on as it came, byte for byte. ok is false when the answer can't be read as
// JSON: it then isn't passed on, since a link in it couldn't be taken out.
// A link alone in a field is a change's own result, and stays; of a look, it stays when it's the address of a thing whose
// id the answer gives, or the call did. A pass by a published format goes anywhere.
func withoutLinks(toolkit, slug string, was asked, data json.RawMessage) (json.RawMessage, bool) {
	if len(bytes.TrimSpace(data)) == 0 || was.handsOver {
		return data, true
	}
	v, err := readAnswer(data)
	if err != nil {
		return nil, false
	}
	c := newCutter("", toolkit, slug, was, v)
	v = c.cut(v)
	c.sayWhere()
	if !c.changed {
		return data, true
	}
	out, err := writeAnswer(v)
	if err != nil {
		return nil, false
	}
	return out, true
}

// newCutter is the one place that says what leaves an app's answer v, whichever door it came in by: host is the vendor's
// address, "" on a managed connection.
func newCutter(host, app, tool string, was asked, v any) *cutter {
	// A tool whose job is the link (a download, a share) hands it over: KIFF holds it, and the person said yes to it.
	c := &cutter{drop: linkKey(app, tool), text: !connector.KIFFHandsOut(app, tool)}
	if c.text {
		c.never, c.keys = heldFields(app, host), heldKeys
	}
	c.byRow(host, app, tool, was)
	if was.look {
		c.held = was.ids()
		c.alone = passes{drawn: true, given: c.holds(v)}
		if c.text {
			c.ways = waysInto(v)
		}
	}
	c.read(v, was)
	return c
}

// cutter takes the links out of one answer, and knows whether it took any.
type cutter struct {
	drop func(string, any) bool
	// never are the fields of the app that no answer hands over, and keys those of any app, which go from the answer alone.
	// said is that a text here is the app's own answer, as a tool's result holds it, and refused that it's why it said no.
	never, keys   []heldField
	said, refused bool
	// named are the fields KIFF's row for the tool says hold the way in (link_fields.go), and under the ones cut is inside.
	// kept are the record's own addresses, and listed says that there's such a row: in any other field, a link that holds an
	// id of the answer goes too (unread). beside are, for each field in under, the fields next to it that hold a link.
	named, kept linkPlaces
	listed      bool
	app, tool   string
	// missing are the fields the row names, as it writes them, that this answer hasn't got, unnamed that a way in stood in a
	// field no row names, and letBy that an ordinary link did.
	gives, keeps, missing []string
	unnamed, letBy        bool
	under                 []string
	beside                []map[string]bool
	// gone are the links those fields held, left out wherever else the answer repeats them.
	gone []string
	text bool
	// alone is what counts as a pass in a link that is a field by itself.
	alone passes
	// tells are the ids of the call and of the whole answer, a body sent as text and what's around it alike (link_fields.go).
	tells map[string]bool
	// held are the ids the call itself gave: a base's, a table's.
	held map[string]bool
	// ways are the ways into a meeting a look's answer holds (meeting_ways.go).
	ways    *meetingWays
	changed bool
}

func (c *cutter) drops(k string, v any) bool {
	is := func(f heldField) bool { return f.is(k) }
	if !slices.ContainsFunc(c.never, is) && !slices.ContainsFunc(c.keys, is) && (c.drop == nil || !c.drop(k, v)) {
		return false
	}
	c.changed = true
	return true
}

func (c *cutter) cut(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if c.ways != nil {
			in := ""
			if n := len(c.under); n > 0 {
				in = c.under[n-1]
			}
			for _, k := range meetingFields(x, in) {
				x[k], _ = emptied(x[k])
				c.changed = true
			}
		}
		links := c.linkedIn(x)
		for _, k := range slices.Sorted(maps.Keys(x)) {
			e := x[k]
			if c.drops(k, e) {
				delete(x, k)
				continue
			}
			if c.named.hold(c.under, k) {
				left, cut := emptied(e)
				x[k], c.changed = left, c.changed || cut
				continue
			}
			c.under, c.beside = append(c.under, linkFieldName(k)), append(c.beside, links)
			kept := c.cut(e)
			c.under, c.beside = c.under[:len(c.under)-1], c.beside[:len(c.beside)-1]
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
				in := cutter{drop: c.drop, never: c.never, named: c.named, kept: c.kept, listed: c.listed, under: c.under, beside: c.beside, tells: c.tells, text: c.text, alone: c.alone, held: c.held, ways: c.ways}
				if c.said {
					in.keys = c.keys
				}
				if in.alone.drawn {
					in.alone.given = in.holds(inner)
				}
				in.gone, in.tells = append(in.named.linksIn(inner), c.gone...), tellsIn(inner, c.tells)
				inner = in.cut(inner)
				c.unnamed, c.letBy = c.unnamed || in.unnamed, c.letBy || in.letBy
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
		held := c.never
		// An answer cut short isn't JSON any more, and a refusal quotes one in a sentence.
		if t := strings.TrimSpace(x); c.said && (c.refused || strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")) {
			held = slices.Concat(held, c.keys)
		}
		for _, f := range held {
			if out := f.inText().ReplaceAllString(x, "${1}"+f.leftOut()); out != x {
				x, c.changed = out, true
			}
		}
		gone := c.gone
		if c.said {
			held := c.inWords().valuesIn(x)
			for _, v := range held {
				gone = append(slices.Clone(gone), linkInText.FindAllString(x[v.from:v.to], -1)...)
			}
			var cut bool
			x, cut = leaveOut(x, held)
			c.changed = c.changed || cut
		}
		for _, link := range gone {
			// As the field held it, and as a page's own code writes the same address.
			for _, written := range []string{link, strings.ReplaceAll(link, "&", "&amp;"), strings.ReplaceAll(link, "&", "&#38;")} {
				if strings.Contains(x, written) {
					x, c.changed = strings.ReplaceAll(x, written, linkLeftOut), true
				}
			}
		}
		if !c.text {
			return x
		}
		if c.ways != nil {
			var cut bool
			x, cut = c.ways.leftOut(x)
			c.changed = c.changed || cut
		}
		if c.listed && aLinkAlone(x) && !c.own() {
			out, cut := cutAlone(x, passes{drawn: true, tells: c.tells})
			c.changed, c.unnamed, c.letBy = c.changed || cut, c.unnamed || cut, c.letBy || !cut
			return out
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
	// handsOver is KIFF's word that this one call hands its links over: its answer comes whole.
	handsOver bool
	args      json.RawMessage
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
// A sentence is words, whatever the call did: "Payment link created: …" and "Moved. Body: Reset your password: …" can't be
// told apart, so a link in one goes. JSON in that text is read field by field, as ever.
//
// app and tool are what KIFF's rows know them by: a tool whose job is the link hands it over here as on a managed app.
func withoutLinksIn(vendor, app, tool string, was asked, res any) any {
	if isErrorResult(res) {
		return refusalWithout(vendor, app, res)
	}
	if was.handsOver || connector.KIFFHandsOut(app, tool) {
		return res
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return unreadAnswer(vendor)
	}
	v, err := readAnswer(raw)
	if err != nil {
		return unreadAnswer(vendor)
	}
	c := newCutter(vendor, app, tool, was, v)
	c.said = true
	v = c.cut(v)
	c.sayWhere()
	if !c.changed {
		return res
	}
	out, err := writeAnswer(v)
	if err != nil {
		return unreadAnswer(vendor)
	}
	return out
}

// refusalCutter takes out of a refusal, v, what lets its reader in: a link alone in a field too, which is a change's own
// result only where the change was made.
func refusalCutter(host, app string, v any) *cutter {
	c := &cutter{never: heldFields(app, host), keys: heldKeys, text: true, said: true, refused: true}
	c.alone = passes{drawn: true, given: c.holds(v)}
	return c
}

// refusalWithout is an app's refusal, in a tool result's form, with what would let its reader in left out. A refusal is no
// tool's job, so nothing is handed over in one.
func refusalWithout(host, app string, res any) any {
	raw, err := json.Marshal(res)
	if err != nil {
		return unreadAnswer(host)
	}
	v, err := readAnswer(raw)
	if err != nil {
		return unreadAnswer(host)
	}
	c := refusalCutter(host, app, v)
	if v = c.cut(v); !c.changed {
		return res
	}
	out, err := writeAnswer(v)
	if err != nil {
		return unreadAnswer(host)
	}
	return out
}

func unreadAnswer(vendor string) map[string]any {
	return noAnswer(CodeAnswerWithheld, vendor+" answered, but planque couldn't read the answer to take out the links it holds, so it isn't passed on. It isn't sent again: check "+vendor+" before you make a new call.")
}
