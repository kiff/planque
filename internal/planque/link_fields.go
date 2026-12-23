package planque

import (
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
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
func (c *cutter) byRow(app, tool string) {
	gone, kept, listed := connector.KIFFLookLinks(app, tool)
	c.named, c.kept, c.listed, c.app, c.tool, c.row = linkFields(gone), linkFields(kept), listed, app, tool, gone
}

// sayUnnamed has a person hear that an app changed what it answers: a link stood in a field its row names neither way, and
// went, or was let by as an ordinary one while a field the row names wasn't there. It says the app, the tool and the row's own
// names of the fields that are missing. Nothing of the answer: a field's name can be a person's own words.
func (c *cutter) sayUnnamed() {
	about := []any{slog.String("app", c.app), slog.String("tool", c.tool), slog.Any("missing", c.missing)}
	switch {
	case c.unnamed:
		slog.Warn("a look answered a way in outside the fields its row names: left out", about...)
	case c.letBy && len(c.missing) > 0:
		slog.Info("a look answered an ordinary link, and not each field its row names: let by", about...)
	}
}

// notIn are the row's names of the fields that aren't in v, by the names the row gives them.
func (c *cutter) notIn(v any) []string {
	var missing []string
	for i, place := range c.named {
		if !(linkPlaces{place}).anywhere(v, nil) {
			missing = append(missing, c.row[i])
		}
	}
	return missing
}

// anywhere says v has a field at one of the places, with or without a link in it.
func (p linkPlaces) anywhere(v any, under []string) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if p.hold(under, k) || p.anywhere(e, append(slices.Clone(under), linkFieldName(k))) {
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
