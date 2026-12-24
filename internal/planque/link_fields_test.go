package planque

import (
	"encoding/json"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// passesThatLookPlain are ways in that nothing in how they look gives away: one that is the very id the call gave, one like a
// word, and a token in one case with few digits, as GitHub draws them.
func passesThatLookPlain(id string) []string {
	const drawn = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	token := make([]byte, 29)
	for i := range token {
		token[i] = drawn[rand.IntN(len(drawn))]
	}
	return []string{"https://files.example.com/cancellations/" + id, "https://files.example.com/f/welcome", "https://files.example.com/raw/a.txt?token=" + string(token), "https://files.example.com/raw/a.txt?token=ABCDEFGHIJKLMNOPQRSTUVWXYZABC"}
}

func leftIn(t *testing.T, where string, out any, link string) {
	t.Helper()
	if s := mustJSONString(out); strings.Contains(s, strings.ReplaceAll(link, "&", `\\u0026`)) || strings.Contains(s, link) {
		t.Errorf("%s: the way in is still there: %s", where, s)
	}
}

// Invariant: a tool KIFF lets look without asking hands its person's taf no way in
// Category: authority
// Attack: the link's pass is the id the call gave, or reads like a word, so nothing in how it looks says what it opens
// Refused: the field KIFF's row names is emptied whatever it holds, and a signed link goes by its signature; each tool on
// KIFF's lists is tried here through this cut, so the list rests on what planque does with the answer
func TestEachListedLookKeepsNoWayIn(t *testing.T) {
	files, err := filepath.Glob("../connector/kiffclasses/*.json")
	if err != nil || len(files) == 0 {
		t.Fatal(err, "no tables")
	}
	const id = "3f2a9c1e-7b4d-4e8a-9c10-5d6e7f8a9b0c"
	const signed = "https://staged.s3.example.com/a/b?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Expires=3600&X-Amz-Signature=aaaaaaaaaaaaaaaa"
	tried, names := 0, map[string]bool{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var table struct {
			App   string `json:"app"`
			Tools []struct {
				Name       string   `json:"name"`
				HandsOut   string   `json:"hands_out"`
				LinkIn     []string `json:"link_in"`
				LinkSigned bool     `json:"link_signed"`
			} `json:"tools"`
			OnlyLooks struct {
				Tools []string `json:"tools"`
			} `json:"only_looks"`
		}
		if err := json.Unmarshal(raw, &table); err != nil {
			t.Fatal(err)
		}
		for _, r := range table.Tools {
			// One that isn't on its list yet is tried too: KIFF puts it there only once this holds here.
			if r.HandsOut != "link" || !slices.Contains(table.OnlyLooks.Tools, r.Name) && len(r.LinkIn) == 0 && !r.LinkSigned {
				continue
			}
			tried++
			names[r.Name] = true
			app := strings.ReplaceAll(table.App, "-", "_")
			if connector.KIFFHandsOut(app, r.Name) {
				t.Errorf("%s is on the list, and its answer is passed on whole", r.Name)
				continue
			}
			links := map[string][]string{}
			if r.LinkSigned {
				links["file.anything"] = []string{signed}
			}
			for _, field := range r.LinkIn {
				for range 50 {
					links[field] = append(links[field], passesThatLookPlain(id)...)
				}
			}
			const theirs = "https://venue.example.org/how-to-get-there?lang=es"
			if out, ok := withoutLinks(app, r.Name, asked{look: true, args: json.RawMessage(`{"id":"` + id + `"}`)}, json.RawMessage(mustJSONString(map[string]any{"id": id, "data": []any{map[string]any{"what_a_person_wrote": theirs}}}))); !ok || !strings.Contains(string(out), "how-to-get-there") {
				t.Errorf("%s: an ordinary link a person wrote alone in a field was taken from them: %s", r.Name, out)
			}
			for field, ways := range links {
				for _, link := range ways {
					was := asked{look: true, args: json.RawMessage(`{"id":"` + id + `"}`)}
					answer := json.RawMessage(mustJSONString(map[string]any{"id": id, "data": []any{answerWith(field, link)}, "note": "see " + link + " again",
						// And a field nobody read: an app that renames the one above, or adds another. A pass that is a plain word
						// there looks like any address a person writes, and theirs stays (below).
						"renamed": []any{map[string]any{"brand_new_url": strings.Replace(link, "/f/welcome", "/f/"+id, 1)}}}))
					if !r.LinkSigned || field != "file.anything" {
						out, ok := withoutLinks(app, r.Name, was, answer)
						if !ok {
							t.Fatalf("%s: unread", r.Name)
						}
						leftIn(t, r.Name+" "+field, out, link)
						leftIn(t, r.Name+" "+field+", the vendor's own server", withoutLinksIn(app, app, r.Name, was, toolResult(string(answer), false)), link)
						continue
					}
					// A file staged some other way tomorrow, with nothing of that format in its link, goes too.
					other := passesThatLookPlain(id)[0]
					plain, _ := withoutLinks(app, r.Name, was, json.RawMessage(mustJSONString(map[string]any{"id": id, "file": map[string]any{"s3url": other}})))
					leftIn(t, r.Name+" staged another way", plain, other)
					out, _ := withoutLinks(app, r.Name, was, answer)
					leftIn(t, r.Name+" signed", out, "X-Amz-Signature")
					// And while KIFF still asks for it, its person's yes is to the file.
					out, _ = withoutLinks(app, r.Name, asked{args: was.args}, answer)
					leftIn(t, r.Name+" signed, asked for each time", out, "X-Amz-Signature")
				}
			}
		}
	}
	for _, name := range []string{"BEXIO_DOWNLOAD_FILE", "BEXIO_PREVIEW_FILE", "LEXOFFICE_DOWNLOAD_FILE", "SEVDESK_DOWNLOAD_DOCUMENT", "SEVDESK_RENDER_INVOICE"} {
		if !names[name] {
			t.Errorf("%s: its row says no place for its link, so its file's would be passed on whole", name)
		}
	}
	t.Logf("%d looks tried", tried)
}

// answerWith puts link in the field a row names: in a list, inside the field it's in, under the first name's own spelling.
func answerWith(field, link string) any {
	if strings.HasPrefix(field, "@") {
		return map[string]any{field: link}
	}
	names := strings.Split(field, ".")
	var v any = map[string]any{names[len(names)-1]: []any{link}}
	for _, name := range slices.Backward(names[:len(names)-1]) {
		v = map[string]any{name: map[string]any{"data": []any{v}}}
	}
	return v
}

// What's in a named field goes whatever it looks like, in any spelling of its name, and nothing beside it does.
func TestALinkGoesByItsField(t *testing.T) {
	cut := func(fields []string, v any) string {
		read, err := readAnswer([]byte(mustJSONString(v)))
		if err != nil {
			t.Fatal(err)
		}
		c := cutter{named: linkFields(fields), kept: linkFields([]string{"url", "_links", "subtasks.url"}), keeps: []string{"url", "_links", "subtasks.url"}, gives: fields, listed: fields != nil, text: true, alone: passes{drawn: true}}
		c.read(read, asked{look: true, args: json.RawMessage(`{"ticket_id":4821}`)})
		return mustJSONString(c.cut(read))
	}
	const page, link = "https://app.example.com/t/4821", "https://files.example.com/cancel/4821"
	const theirs, twoParts = "https://venue.example.org/how-to-get-there?lang=es", "https://files.example.com/cancel?of=4821&by=mail"
	for name, c := range map[string]struct {
		fields    []string
		v, wanted any
	}{
		"by name":           {[]string{"cancel_url"}, map[string]any{"cancel_url": link, "url": page}, map[string]any{"cancel_url": linkLeftOut, "url": page}},
		"another spelling":  {[]string{"cancel_url"}, map[string]any{"cancelUrl": link, "Cancel-URL": link}, map[string]any{"cancelUrl": linkLeftOut, "Cancel-URL": linkLeftOut}},
		"one inside only":   {[]string{"attachments.url"}, map[string]any{"url": page, "attachments": []any{map[string]any{"url": link, "title": "Plan"}}}, map[string]any{"url": page, "attachments": []any{map[string]any{"url": linkLeftOut, "title": "Plan"}}}},
		"a dot in its name": {[]string{"@microsoft.graph.downloadUrl"}, map[string]any{"@microsoft.graph.downloadUrl": link, "url": page}, map[string]any{"@microsoft.graph.downloadUrl": linkLeftOut, "url": page}},
		"a map of them":     {[]string{"images"}, map[string]any{"images": map[string]any{"1:2": link, "1:3": nil}}, map[string]any{"images": map[string]any{"1:2": linkLeftOut, "1:3": nil}}},
		"a code and a pin":  {[]string{"entryPoints"}, map[string]any{"entryPoints": []any{map[string]any{"pin": 123456, "uri": link}}}, map[string]any{"entryPoints": []any{map[string]any{"pin": linkLeftOut, "uri": linkLeftOut}}}},
		"said again":        {[]string{"hangoutLink"}, map[string]any{"hangoutLink": link, "description": "Join at " + link + ", or see " + page}, map[string]any{"hangoutLink": linkLeftOut, "description": "Join at " + linkLeftOut + ", or see " + page}},
		"a body as text":    {[]string{"cancel_url"}, map[string]any{"body": mustJSONString(map[string]any{"cancel_url": link})}, map[string]any{"body": mustJSONString(map[string]any{"cancel_url": linkLeftOut})}},
		"nobody read it":    {[]string{"cancel_url"}, map[string]any{"call_off": link, "text": "Off at " + page}, map[string]any{"call_off": linkLeftOut, "text": "Off at " + page}},
		// What a person wrote alone in a field is theirs, in any field and any app.
		"a person's own": {[]string{"cancel_url"}, map[string]any{"url": page, "location": theirs, "fields": map[string]any{"Our site": theirs}}, map[string]any{"url": page, "location": theirs, "fields": map[string]any{"Our site": theirs}}},
		// An id as apps write it: a number, a short one, one inside a longer piece. A day isn't one, nor a number that's no id.
		"by a number":       {[]string{"cancel_url"}, map[string]any{"id": json.Number("482133771"), "call_off": "https://files.example.com/cancel/482133771"}, map[string]any{"id": json.Number("482133771"), "call_off": linkLeftOut}},
		"by a short one":    {[]string{"cancel_url"}, map[string]any{"eventId": json.Number("935"), "call_off": "https://files.example.com/cancel?of=935"}, map[string]any{"eventId": json.Number("935"), "call_off": linkLeftOut}},
		"inside its field":  {[]string{"cancel_url"}, map[string]any{"id": map[string]any{"value": "935"}, "call_off": "https://files.example.com/cancel/935"}, map[string]any{"id": map[string]any{"value": "935"}, "call_off": linkLeftOut}},
		"filed under one":   {[]string{"cancel_url"}, map[string]any{"eventsById": map[string]any{"evt": map[string]any{"price": json.Number("120"), "venue_page": "https://venue.example.org/rooms/120"}}}, map[string]any{"eventsById": map[string]any{"evt": map[string]any{"price": json.Number("120"), "venue_page": "https://venue.example.org/rooms/120"}}}},
		"its own, filed so": {[]string{"cancel_url"}, map[string]any{"eventsById": map[string]any{"evt": map[string]any{"id": json.Number("935"), "call_off": "https://files.example.com/cancel/935"}}}, map[string]any{"eventsById": map[string]any{"evt": map[string]any{"id": json.Number("935"), "call_off": linkLeftOut}}}},
		"its key, its id":   {[]string{"cancel_url"}, map[string]any{"eventsById": map[string]any{"935": map[string]any{"call_off": "https://files.example.com/cancel/935", "site": theirs}}}, map[string]any{"eventsById": map[string]any{"935": map[string]any{"call_off": linkLeftOut, "site": theirs}}}},
		"a list of them":    {[]string{"cancel_url"}, map[string]any{"ids": []any{map[string]any{"value": "935"}}, "call_off": "https://files.example.com/cancel/935"}, map[string]any{"ids": []any{map[string]any{"value": "935"}}, "call_off": linkLeftOut}},
		"in a text beside":  {[]string{"cancel_url"}, map[string]any{"body": `{"id":935}`, "call_off": "https://files.example.com/cancel/935"}, map[string]any{"body": `{"id":935}`, "call_off": linkLeftOut}},
		"by the call's":     {[]string{"cancel_url"}, map[string]any{"call_off": "https://files.example.com/cancel-4821"}, map[string]any{"call_off": linkLeftOut}},
		"in a longer piece": {[]string{"cancel_url"}, map[string]any{"no": "INV-77031", "id": "INV-77031", "a": "https://files.example.com/INV-77031.ics", "b": "https://files.example.com/cancelINV77031"}, map[string]any{"no": "INV-77031", "id": "INV-77031", "a": linkLeftOut, "b": linkLeftOut}},
		"a day, a price":    {[]string{"cancel_url"}, map[string]any{"start": "2026-12-23T09:00:00Z", "day": "2026-12-23", "price": json.Number("1200"), "agenda": "https://venue.example.org/agenda-2026-12-23", "site": "https://venue.example.org/rooms/1200"}, map[string]any{"start": "2026-12-23T09:00:00Z", "day": "2026-12-23", "price": json.Number("1200"), "agenda": "https://venue.example.org/agenda-2026-12-23", "site": "https://venue.example.org/rooms/1200"}},
		"the way named":     {[]string{"cancel_url"}, map[string]any{"url": page, "subtasks": []any{map[string]any{"url": page, "preview": map[string]any{"url": link}}}}, map[string]any{"url": page, "subtasks": []any{map[string]any{"url": page, "preview": map[string]any{"url": linkLeftOut}}}}},
		// A kept name is the record's own address, and says nothing of one inside it.
		"one level down":   {[]string{"cancel_url"}, map[string]any{"items": []any{map[string]any{"url": page, "preview": map[string]any{"url": link}}, map[string]any{"url": page}}}, map[string]any{"items": []any{map[string]any{"url": page, "preview": map[string]any{"url": linkLeftOut}}, map[string]any{"url": page}}}},
		"down, in a text":  {[]string{"cancel_url"}, map[string]any{"url": page, "body": mustJSONString(map[string]any{"url": link})}, map[string]any{"url": page, "body": mustJSONString(map[string]any{"url": linkLeftOut})}},
		"again, beside it": {[]string{"cancel_url"}, map[string]any{"body": mustJSONString(map[string]any{"cancel_url": link}), "note": "Off at " + link + "."}, map[string]any{"body": mustJSONString(map[string]any{"cancel_url": linkLeftOut}), "note": "Off at " + linkLeftOut + "."}},
		"again, in a page": {[]string{"cancel_url"}, map[string]any{"cancel_url": twoParts, "html": "<a href='" + strings.ReplaceAll(twoParts, "&", "&amp;") + "'>Off</a>"}, map[string]any{"cancel_url": linkLeftOut, "html": "<a href='" + linkLeftOut + "'>Off</a>"}},
		"kept, whole":      {[]string{"cancel_url"}, map[string]any{"_links": map[string]any{"self": map[string]any{"href": page}}, "url": page}, map[string]any{"_links": map[string]any{"self": map[string]any{"href": page}}, "url": page}},
		"nothing named":    {nil, map[string]any{"cancel_url": link}, map[string]any{"cancel_url": link}},
	} {
		var got, want any
		if json.Unmarshal([]byte(cut(c.fields, c.v)), &got) != nil || json.Unmarshal([]byte(mustJSONString(c.wanted)), &want) != nil || mustJSONString(got) != mustJSONString(want) {
			t.Errorf("%s:\n got %s\nwant %s", name, mustJSONString(got), mustJSONString(want))
		}
	}
}

// Invariant: an app that moves a link to a field its row doesn't name is told from one that has no link to give
// Category: audit
// Attack: the app renames its cancel link, or the pass in it is a plain word that nothing tells from an address
// Refused: a silence, and a false alarm: the log says each of the row's fields as there or missing, and whether a link stood
// elsewhere, so an ordinary answer with an optional field left out counts for its app, and never against it. No word of the answer
func TestAnAppThatMovesItsLinkIsToldFromOneWithNone(t *testing.T) {
	const id, theirs, page = "3f2a9c1e-7b4d-4e8a-9c10-5d6e7f8a9b0c", "https://files.example.com/f/welcome", "https://files.example.com/bookings"
	said := func(answer map[string]any) string {
		var log strings.Builder
		was := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
		defer slog.SetDefault(was)
		c := cutter{listed: true, app: "bookings", tool: "BOOKINGS_GET", gives: []string{"cancel_url", "files.url"}, named: linkFields([]string{"cancel_url", "files.url"}), keeps: []string{"uri"}, kept: linkFields([]string{"uri"}), text: true, alone: passes{drawn: true}}
		c.read(answer, asked{look: true, args: json.RawMessage(`{"id":"` + id + `"}`)})
		c.cut(answer)
		c.sayWhere()
		return log.String()
	}
	for name, c := range map[string]struct {
		answer map[string]any
		wanted []string
	}{
		"renamed, by its id":        {map[string]any{"uri": page, "Ana's link": "https://files.example.com/c/" + id}, []string{"app=bookings", "tool=BOOKINGS_GET", "there=[uri]", `missing="[cancel_url files.url]"`, "left_out_elsewhere=true"}},
		"renamed, and a plain word": {map[string]any{"Ana's link": theirs}, []string{"app=bookings", "tool=BOOKINGS_GET", "there=[]", `missing="[cancel_url files.url uri]"`, "left_out_elsewhere=false let_by_elsewhere=true"}},
		"the old field left empty":  {map[string]any{"uri": page, "cancel_url": nil, "files": []any{map[string]any{"url": " "}}, "Ana's link": "https://files.example.com/c/" + id}, []string{"there=[uri]", `missing="[cancel_url files.url]"`, "left_out_elsewhere=true"}},
		"an ordinary day":           {map[string]any{"uri": page, "cancel_url": "https://files.example.com/c/" + id, "Ana's link": theirs}, []string{`there="[cancel_url uri]"`, "missing=[files.url]", "left_out_elsewhere=false let_by_elsewhere=true"}},
		"where it should be":        {map[string]any{"uri": page, "cancel_url": "https://files.example.com/c/" + id, "files": []any{map[string]any{"url": theirs}}}, []string{`there="[cancel_url files.url uri]"`, "missing=[]", "left_out_elsewhere=false let_by_elsewhere=false"}},
		"no link at all":            {map[string]any{"title": "Lunch"}, nil},
	} {
		got := said(c.answer)
		if len(c.wanted) == 0 && got != "" {
			t.Errorf("%s: said %q", name, got)
		}
		for _, w := range c.wanted {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q isn't in %q", name, w, got)
			}
		}
		for _, private := range []string{"Ana", "example.com", id, "welcome"} {
			if strings.Contains(got, private) {
				t.Errorf("%s: the log holds %q of the answer: %q", name, private, got)
			}
		}
	}
}
