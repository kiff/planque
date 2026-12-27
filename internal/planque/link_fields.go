package planque

import (
	"encoding/json"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kiff/planque/internal/connector"
)

// linkPlaces are the fields of one tool's answer that hold a way in, as KIFF's reviewer read them in the vendor's reference
// (connector.KIFFLinkFields). What's in them goes whatever it looks like: a pass can look like a word, and it can be the very
// id the call gave (a booking's cancel link), so neither its shape nor what the taf holds already says anything of it.
//
// Each is a path of names: ["attachments", "url"] is a url anywhere inside attachments, since a task has a url too, and that
// one is the page its person asked for.
type linkPlaces [][]string

// byRow has KIFF's row for the tool say which fields' links go, and which stay.
//
// A look at a vendor's own address that no row knows by its name is cut by that address: the fields that hold a way in wherever
// that app's looks answer them.
func (c *cutter) byRow(host, app, tool string, was asked) {
	gone, kept, listed := connector.KIFFLookLinks(app, tool)
	c.named, c.kept, c.listed, c.app, c.tool, c.gives, c.keeps = linkFields(gone), linkFields(kept), listed, app, tool, gone, kept
	if !listed && was.look && host != "" {
		c.named = linkFields(connector.KIFFLinksAt(app, host))
	}
}

// inWords are the places that a text which isn't JSON can be read for. Such a text shows a field's own name and not what it's
// inside of, so for a look with no row of its own a place inside another (attachments.url) would take the record's own page.
func (c *cutter) inWords() linkPlaces {
	if c.listed {
		return c.named
	}
	return slices.DeleteFunc(slices.Clone(c.named), func(path []string) bool { return len(path) > 1 })
}

// sayWhere says, for a listed look that answered a link, which of the fields its row names were there, with something in them, and which weren't, and
// whether a link stood alone elsewhere: left out, or let by as an ordinary one. One answer can't tell a field that moved from
// one its app leaves out when there's nothing to put in it, as a calendar does for an event with no call. A day of them can:
// a field that was in none, while links stood elsewhere, has moved or never matched. Nothing of the answer is said: the
// names are the row's own, since a field's name can be a person's words.
func (c *cutter) sayWhere() {
	if there := len(c.row()) > len(c.missing); len(c.gives) > 0 && (there || c.unnamed || c.letBy) {
		slog.Info("a listed look, and the fields of its link", slog.String("app", c.app), slog.String("tool", c.tool), slog.Any("there", without(c.row(), c.missing)),
			slog.Any("missing", c.missing), slog.Bool("left_out_elsewhere", c.unnamed), slog.Bool("let_by_elsewhere", c.letBy))
	}
}

// row is every field the tool's row names, those whose link goes and those whose link stays.
func (c *cutter) row() []string { return slices.Concat(c.gives, c.keeps) }

// without is names with none of gone's.
func without(names, gone []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(gone, n) })
}

// read has the cutter know the answer before it cuts it, for a tool whose row names fields: the links that go wherever else
// they stand, the fields that are missing, and the ids that tell on a link.
func (c *cutter) read(v any, was asked) {
	c.gone = c.named.linksIn(v)
	if !c.listed {
		return
	}
	c.missing = append(notIn(v, c.named, c.gives), notIn(v, c.kept, c.keeps)...)
	call, err := readAnswer(was.args)
	if err != nil {
		call = nil
	}
	c.tells = tellsIn(v, tellsIn(call, nil))
}

// notIn are the row's names of the places that aren't in v, or are empty in it.
func notIn(v any, places linkPlaces, names []string) []string {
	var missing []string
	for i, place := range places {
		if !(linkPlaces{place}).anywhere(v, nil) {
			missing = append(missing, names[i])
		}
	}
	return missing
}

// tellsIn are the ids in v, and those of around: what an app would build this record's own links with. Apps number their
// records as often as they draw an id, and send the number as one. So: a piece of text of 8 characters or more, a whole
// number of 5 digits or more, and from 3 in a field that says it's an id, since a year, a price or a page has 4 too. Each has
// a digit, and a date isn't one: a person's link to the agenda of the day has it as well.
func tellsIn(v any, around map[string]bool) map[string]bool {
	ids := maps.Clone(around)
	if ids == nil {
		ids = map[string]bool{}
	}
	add := func(s string, least int) {
		if id := idOf(s); len(s) >= least && len(s) <= 512 && strings.IndexFunc(id, unicode.IsDigit) >= 0 && !strings.ContainsAny(s, " \t\r\n") && !strings.Contains(s, "://") && !isDate(s) {
			ids[id] = true
		}
	}
	// deep is how far inside a field that says it's an id we are: at its own value, or at one in the record it holds,
	// "id": {"value": 4821}. What's further in is a whole record filed under its id, as in eventsById, with names of its own.
	const own, inside, no = 2, 1, 0
	var read func(v any, deep int)
	read = func(v any, deep int) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				// A record filed under its id has it as its key: eventsById.
				add(k, map[bool]int{true: 3, false: 8}[deep == own])
				if saysID(k) {
					read(e, own)
				} else {
					read(e, max(deep-1, no))
				}
			}
		case []any:
			for _, e := range x {
				read(e, deep)
			}
		case string:
			// A body sent as text gives its ids like any other part of the answer.
			if t := strings.TrimSpace(x); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
				if inner, err := readAnswer([]byte(t)); err == nil {
					read(inner, deep)
					return
				}
			}
			add(x, map[bool]int{true: 3, false: 8}[deep >= inside])
		case json.Number:
			if !strings.ContainsAny(x.String(), ".eE-") {
				add(x.String(), map[bool]int{true: 3, false: 5}[deep >= inside])
			}
		}
	}
	read(v, no)
	return ids
}

// saysID says a field's name says it holds an id, as every API writes it: id, gid, event_id, eventId, eventIDs.
func saysID(k string) bool {
	k = strings.TrimSuffix(k, "s")
	return strings.HasSuffix(k, "Id") || strings.HasSuffix(k, "ID") || strings.HasSuffix(k, "_id") || strings.HasSuffix(k, "-id") ||
		slices.Contains([]string{"id", "gid", "uid", "uuid", "guid"}, strings.ToLower(k))
}

// isDate says a text is a day, or a moment of one, as RFC 3339 writes them.
func isDate(s string) bool {
	if len(s) < len(time.DateOnly) {
		return false
	}
	_, err := time.Parse(time.DateOnly, s[:len(time.DateOnly)])
	return err == nil && (len(s) == len(time.DateOnly) || s[len(time.DateOnly)] == 'T')
}

// told says a piece of a link is one of the ids that tell on it, or holds one: cancel-482133771, 482133771.ics, cancelINV77031. A
// short one has to stand by itself between the piece's own marks, since any number has three digits somewhere.
func (p passes) told(part string) bool {
	if len(p.tells) == 0 {
		return false
	}
	whole := idOf(part)
	runs := strings.FieldsFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for id := range p.tells {
		if whole == id || (len(id) >= 5 && strings.Contains(whole, id)) || slices.Contains(runs, id) {
			return true
		}
	}
	return false
}

// anywhere says v has a field at one of the places with something in it. An app that moves its link can leave the old field
// behind, empty.
func (p linkPlaces) anywhere(v any, under []string) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if p.hold(under, k) && !holdsNothing(e) || p.anywhere(e, append(slices.Clone(under), linkFieldName(k))) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(x, func(e any) bool { return p.anywhere(e, under) })
	case string:
		if t := strings.TrimSpace(x); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			if inner, err := readAnswer([]byte(t)); err == nil {
				return p.anywhere(inner, under)
			}
		}
	}
	return false
}

// holdsNothing says a field is there in name only: null, blank, or an empty list or record.
func holdsNothing(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

func linkFields(rows []string) linkPlaces {
	var places linkPlaces
	for _, row := range rows {
		// A vendor's own name can hold a dot (@microsoft.graph.downloadUrl), and is one name.
		if strings.HasPrefix(row, "@") {
			places = append(places, []string{linkFieldName(row)})
			continue
		}
		var path []string
		for _, name := range strings.Split(row, ".") {
			path = append(path, linkFieldName(name))
		}
		places = append(places, path)
	}
	return places
}

// linkFieldName is a field's name by its letters and digits alone: a connection service may answer cancelUrl as cancel_url.
func linkFieldName(k string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, k)
}

// hold says the field k, inside the fields under, is one of the places.
func (p linkPlaces) hold(under []string, k string) bool {
	if len(p) == 0 {
		return false
	}
	name := linkFieldName(k)
	return slices.ContainsFunc(p, func(path []string) bool {
		if path[len(path)-1] != name {
			return false
		}
		in := under
		for _, outer := range path[:len(path)-1] {
			at := slices.Index(in, outer)
			if at < 0 {
				return false
			}
			in = in[at+1:]
		}
		return true
	})
}

// wayTo says a place that names the way to its field ends just here: each name inside the one before it, and nothing between.
func (p linkPlaces) wayTo(under []string, k string) bool {
	here := append(slices.Clone(under), linkFieldName(k))
	return slices.ContainsFunc(p, func(path []string) bool {
		return len(path) > 1 && len(path) <= len(here) && slices.Equal(here[len(here)-len(path):], path)
	})
}

// linkedIn are x's fields that hold a link and nothing else.
func (c *cutter) linkedIn(x map[string]any) map[string]bool {
	if len(c.kept) == 0 {
		return nil
	}
	links := map[string]bool{}
	for k, e := range x {
		if s, ok := e.(string); ok && aLinkAlone(s) {
			links[linkFieldName(k)] = true
		}
	}
	return links
}

// own says the link cut is at is the record's own address: in a field its row keeps, or inside one. A name counts once on the
// way down, at the outermost: where the thing around it has an address by that name, this one is of something inside it (a
// file's preview.url), which the row says nothing of unless it names the way there (attachments.fileUrl).
func (c *cutter) own() bool {
	for i, name := range c.under {
		// A row that names the way there means the one inside: a task's subtasks.url.
		if c.kept.wayTo(c.under[:i], name) {
			return true
		}
	}
	for i, name := range c.under {
		if c.kept.hold(c.under[:i], name) {
			return !slices.ContainsFunc(c.beside[:i], func(links map[string]bool) bool { return links[name] })
		}
	}
	return false
}

// linksIn are the links the places hold in v, the longest first: one goes wherever else the answer repeats it, since an
// event's words often hold its call's link again.
func (p linkPlaces) linksIn(v any) []string {
	if len(p) == 0 {
		return nil
	}
	var links, under []string
	var read func(v any, held bool)
	read = func(v any, held bool) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				named := held || p.hold(under, k)
				under = append(under, linkFieldName(k))
				read(e, named)
				under = under[:len(under)-1]
			}
		case []any:
			for _, e := range x {
				read(e, held)
			}
		case string:
			if held && strings.Contains(x, "://") {
				links = append(links, x)
			}
			// A body answered as text is read as the cut reads it.
			if t := strings.TrimSpace(x); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
				if inner, err := readAnswer([]byte(t)); err == nil {
					read(inner, held)
				}
			}
		}
	}
	read(v, false)
	slices.SortFunc(links, func(a, b string) int { return len(b) - len(a) })
	return links
}

// fieldInText is a field's name as JSON writes it. Inside a text each quotation mark has its backslashes.
var fieldInText = regexp.MustCompile(`"([^"\\]{1,100})(\\*)"\s*:\s*`)

// valuesIn are what the places hold in a text that can't be read as JSON: an answer cut short, or one quoted in a sentence. What
// a field is inside can't be told there, so its own name is enough: more goes, and never less.
func (p linkPlaces) valuesIn(s string) []span {
	var values []span
	for _, m := range fieldInText.FindAllStringSubmatchIndex(s, -1) {
		name := linkFieldName(s[m[2]:m[3]])
		if slices.ContainsFunc(p, func(path []string) bool { return path[len(path)-1] == name }) {
			if v := valueFrom(s, m[1], m[5]-m[4]); v.from < v.to {
				values = append(values, v)
			}
		}
	}
	return values
}

// valueFrom is the value that begins at a place of a text, to its end or the text's, where a quotation mark is written with so
// many backslashes. It's empty for one that says nothing: null, true, false.
func valueFrom(s string, at, slashes int) span {
	if at == len(s) {
		return span{at, at}
	}
	if from, ok := opensText(s, at, slashes); ok {
		return span{from, textEnd(s, from, slashes)}
	}
	if s[at] != '{' && s[at] != '[' {
		end := at
		for end < len(s) && !strings.ContainsRune(" \t\r\n,}]", rune(s[end])) {
			end++
		}
		if word := s[at:end]; word == "null" || word == "true" || word == "false" {
			return span{at, at}
		}
		return span{at, end}
	}
	depth := 0
	for i := at; i < len(s); i++ {
		if from, ok := opensText(s, i, slashes); ok {
			// On its closing mark, or past the end.
			i = textEnd(s, from, slashes) + slashes
			continue
		}
		switch s[i] {
		case '{', '[':
			depth++
		case '}', ']':
			if depth--; depth == 0 {
				return span{at, i + 1}
			}
		}
	}
	return span{at, len(s)}
}

// opensText says a quotation mark stands at a place, and where the text in it begins.
func opensText(s string, at, slashes int) (int, bool) {
	mark := strings.Repeat(`\`, slashes) + `"`
	return at + len(mark), strings.HasPrefix(s[at:], mark)
}

// textEnd is where a text that begins at from ends, or the whole does. A mark inside it is written with more backslashes than
// the one that closes it, and a backslash that ends it with twice as many as one does.
func textEnd(s string, from, slashes int) int {
	for i := from; i < len(s); i++ {
		if s[i] != '"' {
			continue
		}
		before := len(s[from:i]) - len(strings.TrimRight(s[from:i], `\`))
		if before >= slashes && (before-slashes)%(2*(slashes+1)) == 0 {
			return i - slashes
		}
	}
	return len(s)
}

// emptied is what a named field holds with planque's words in place of every text and number in it, at any depth, and
// whether there was one. Its shape stays, so the taf sees that there were three files, and that each had a link.
func emptied(v any) (any, bool) {
	switch x := v.(type) {
	case string:
		if x == "" {
			return x, false
		}
		return linkLeftOut, true
	case json.Number: // a meeting's code or pin
		return linkLeftOut, true
	case map[string]any:
		cut := false
		for k, e := range x {
			left, was := emptied(e)
			x[k], cut = left, cut || was
		}
		return x, cut
	case []any:
		cut := false
		for i, e := range x {
			left, was := emptied(e)
			x[i], cut = left, cut || was
		}
		return x, cut
	}
	return v, false
}
