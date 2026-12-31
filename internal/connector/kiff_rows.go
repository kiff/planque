package connector

import (
	"cmp"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"
)

// kiffClassFiles are KIFF's reviewed class tables, pinned: a copy of the
// gateway's classes/*.json at the commit kiffclasses/SOURCE names
// (design/class-by-kind.md, step 2). KIFF is where a person writes down, from
// the vendor's reference, that a tool hands out access; planque reads the same
// rows here, so one reviewed row holds a tool on both layers.
//
//go:embed kiffclasses/*.json kiffclasses/SOURCE
var kiffClassFiles embed.FS

// kiffRow is the part of a KIFF row planque reads: its tool, its class and
// what it hands out. A draft row only raises, as in KIFF: its hands_out holds.
type kiffRow struct {
	Name     string `json:"name"`
	Class    string `json:"class"`
	HandsOut string `json:"hands_out"`
	Draft    bool   `json:"draft"`
	// LinkIn and LinkSigned are where the link it hands out is in its answer, as KIFF's reviewer read it in the vendor's
	// reference: the fields that hold it, or a link signed the way a published format says (publishedPasses).
	LinkIn     []string `json:"link_in"`
	LinkSigned bool     `json:"link_signed"`
	// LinksKept are the fields of the same answer whose link is an address that asks who opens it, or a list's next page: a
	// record's own page, which holds the record's id. In any other field, a link that holds an id of the answer goes.
	LinksKept []string `json:"links_kept"`
	// WhenFixed is what the row says the tool is with these values fixed (when_fixed), as KIFF's reviewer read it in the
	// vendor's reference: less than its own class.
	WhenFixed *LessWhen `json:"when_fixed"`
	// onlyLooks: the table's only_looks names the tool.
	onlyLooks bool
	// linkGoes: the link its row says it hands out, and where, is left out of its answer here, on KIFF's list of looks or
	// not. A key it hands out holds it still.
	linkGoes bool
	// raised: a draft says it hands something out, whatever its review says.
	raised bool
}

// kiffTable is one app's table. OnlyLooks are its tools somebody at KIFF read
// one by one and found to only look.
type kiffTable struct {
	App       string    `json:"app"`
	Tools     []kiffRow `json:"tools"`
	OnlyLooks struct {
		Tools []string `json:"tools"`
	} `json:"only_looks"`
	// SameCall says which named tool an operation of the vendor's own API is the same call as, so its answer is the same: what
	// a broad tool narrowed to it answers, and what a person's own key does.
	SameCall []struct {
		Operation string `json:"operation"`
		Tool      string `json:"twin"`
	} `json:"pinned_twins"`
}

// kiffLink is a row's hands_out for a link that lets whoever holds it in.
const kiffLink = "link"

// kiffToolkit is the toolkit planque names a KIFF table's app by: KIFF keeps
// a toolkit's underscores as hyphens (google_analytics as google-analytics).
// A review's lookup (kiffHandsOut, reviewedWrite, heldByReview,
// KIFFLinkUnlessSelected) reads a toolkit through it too, so microsoft-teams
// finds microsoft_teams's holds.
func kiffToolkit(app string) string {
	return strings.ReplaceAll(strings.ToLower(app), "-", "_")
}

// kiffRows reads the pinned tables once, by toolkit and tool. A table that
// doesn't read is a build that can't start: the tables are built in.
var kiffRows = sync.OnceValue(func() map[string]map[string]kiffRow {
	rows, err := readKiffTables(kiffClassFiles)
	if err != nil {
		panic("connector: KIFF's pinned class tables: " + err.Error())
	}
	return rows
})

// readKiffTables reads every kiffclasses/*.json in files. A draft row only
// raises, as in KIFF: a draft that hands out access holds the tool here too,
// beside or in place of a reviewed row, and a draft never takes a reviewed
// row's hands_out away.
func readKiffTables(files fs.FS) (map[string]map[string]kiffRow, error) {
	entries, err := fs.ReadDir(files, "kiffclasses")
	if err != nil {
		return nil, err
	}
	rows := map[string]map[string]kiffRow{}
	for _, f := range entries {
		if path.Ext(f.Name()) != ".json" {
			continue
		}
		raw, err := fs.ReadFile(files, "kiffclasses/"+f.Name())
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name(), err)
		}
		var t kiffTable
		if err := json.Unmarshal(raw, &t); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name(), err)
		}
		byName := rows[kiffToolkit(t.App)]
		if byName == nil {
			byName = map[string]kiffRow{}
			rows[kiffToolkit(t.App)] = byName
		}
		for _, r := range t.Tools {
			had, ok := byName[r.Name]
			switch {
			case !ok:
				byName[r.Name] = r
			case r.Draft:
				if r.HandsOut != "" {
					had.HandsOut, had.raised, had.linkGoes = cmp.Or(had.HandsOut, r.HandsOut), true, false
					byName[r.Name] = had
				}
			case had.Draft:
				if had.HandsOut != "" {
					r.HandsOut, r.raised = cmp.Or(r.HandsOut, had.HandsOut), true
				}
				byName[r.Name] = r
			}
		}
		for _, name := range t.OnlyLooks.Tools {
			if r, ok := byName[name]; ok && !r.Draft {
				r.onlyLooks = true
				byName[name] = r
			}
		}
		for name, r := range byName {
			// Only where the row says where that link is: with no place said, nothing here could be sure to take it out. Whether the
			// tool is on KIFF's list of looks yet is no part of it: KIFF lists one only once its link is left out here. A place the
			// reviewed row names isn't where a link a draft says of it is.
			if !r.Draft && !r.raised && r.HandsOut == kiffLink && (len(r.LinkIn) > 0 || r.LinkSigned) {
				r.HandsOut, r.linkGoes = "", true
				byName[name] = r
			}
		}
		// The operation's answer is cut as its named tool's is. Of one whose link stays there, nothing is said here: it's held as before.
		for _, same := range t.SameCall {
			if r := byName[same.Tool]; r.linkGoes {
				byName[same.Operation] = kiffRow{Name: same.Operation, LinkIn: r.LinkIn, LinkSigned: r.LinkSigned, LinksKept: r.LinksKept, linkGoes: true}
			}
		}
	}
	return rows, nil
}

// kiffHandsOut: KIFF's reviewed row for the tool says it hands out access
// (hands_out credential or link). Only that reason holds a read here: a row
// above read for any other reason mirrors KIFF's own name rule
// (kiffRuleMirrors), not a review of what the tool answers.
func kiffHandsOut(toolkit, slug string) bool {
	for name, r := range kiffRows()[kiffToolkit(toolkit)] {
		if strings.EqualFold(name, slug) {
			return r.HandsOut != ""
		}
	}
	return false
}

// KIFFHandsOut says KIFF's pinned row for the tool hands out access: a tool
// whose job is the link (a share, a sign-in), which planque holds, never
// strips. One KIFF's table says only looks hands no link out.
func KIFFHandsOut(toolkit, slug string) bool { return kiffHandsOut(toolkit, slug) }

// KIFFLookLinks says how the answer of a tool that only looks, and whose row says it hands out a link, is cut: gone are the
// fields that hold a way in, kept those whose link stays, each a name or a name inside another (attachments.url). listed is
// false for any other tool. In a field that's in neither, a link that holds an id of the answer goes too, so an app that renames
// one hands nobody's booking out; what a person wrote there holds none, and stays. slug is a tool's name, or the vendor's own
// name for an operation that is the same call as one.
func KIFFLookLinks(toolkit, slug string) (gone, kept []string, listed bool) {
	for name, r := range kiffRows()[kiffToolkit(toolkit)] {
		if strings.EqualFold(name, slug) && r.linkGoes {
			return r.LinkIn, r.LinksKept, true
		}
	}
	return nil, nil, false
}

// KIFFLinksAt are the fields that hold a way in wherever a look of an app answers them, by the reviewed rows of that app's looks:
// what's known of a call that no row knows by its name. On a person's own key a tool has the name its description gives it, and
// a vendor's own server names its tools itself. The app is the one named toolkit, or the one host belongs to, told as it is
// everywhere here: its name is a part of the address.
//
// A name that the row of any look says stays (url) is an ordinary field's too, so it says nothing by itself: a person's own
// column can have it. A link there goes by what it looks like, as in any field.
func KIFFLinksAt(toolkit, host string) []string {
	parts := append(strings.Split(host, "."), toolkit)
	var gone, kept []string
	for app, rows := range kiffRows() {
		theirs := slices.ContainsFunc(parts, func(part string) bool { return kiffToolkit(part) == app })
		for _, r := range rows {
			if !r.linkGoes {
				continue
			}
			kept = append(kept, r.LinksKept...)
			if theirs {
				gone = append(gone, r.LinkIn...)
			}
		}
	}
	slices.Sort(gone)
	return slices.DeleteFunc(slices.Compact(gone), func(name string) bool { return slices.Contains(kept, name) })
}

// KIFFLinkUnlessSelected lists the reads a pinned table names in
// hands_out_unless: those KIFF holds unless the call's own select leaves the
// link out (OneDrive's driveItem reads). Sorted; none for a toolkit without
// such a table.
func KIFFLinkUnlessSelected(toolkit string) []string {
	return kiffUnless()[kiffToolkit(toolkit)]
}

var kiffUnless = sync.OnceValue(func() map[string][]string {
	out := map[string][]string{}
	entries, err := fs.ReadDir(kiffClassFiles, "kiffclasses")
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := fs.ReadFile(kiffClassFiles, "kiffclasses/"+e.Name())
		if err != nil {
			continue
		}
		var t struct {
			App    string `json:"app"`
			Unless []struct {
				Tools []string `json:"tools"`
			} `json:"hands_out_unless"`
		}
		if json.Unmarshal(raw, &t) != nil {
			continue
		}
		for _, u := range t.Unless {
			out[kiffToolkit(t.App)] = append(out[kiffToolkit(t.App)], u.Tools...)
		}
	}
	for k := range out {
		slices.Sort(out[k])
	}
	return out
})

// LessWhen is what KIFF's reviewed row says makes a tool less: these values fixed, the class it has then, and why, in the
// reviewer's words from the vendor's reference.
type LessWhen struct {
	Fixed map[string]json.RawMessage `json:"fixed"`
	Class string                     `json:"class"`
	Why   string                     `json:"why"`
}

// KIFFLessWhen says, of a tool asked with fixed, which values of those KIFF's row names as making it less are unmet: neither
// fixed at the row's value nor left where a call can name them (open), since KIFF sets such a one itself, and one cut from
// the tool's arguments it can't. unmet is sorted, and empty for a tool whose row names none, names one no less than its own
// class, or whose values are all met.
func KIFFLessWhen(toolkit, slug string, fixed map[string]json.RawMessage, open func(name string) bool) (w LessWhen, unmet []string) {
	for name, r := range kiffRows()[kiffToolkit(toolkit)] {
		if !strings.EqualFold(name, slug) {
			continue
		}
		if r.Draft || r.WhenFixed == nil || len(r.WhenFixed.Fixed) == 0 || !lowerClass(r.WhenFixed.Class, r.Class) {
			return LessWhen{}, nil
		}
		for k, v := range r.WhenFixed.Fixed {
			if _, isFixed := fixed[k]; isFixed && sameJSONValue(fixed[k], v) || !isFixed && open(k) {
				continue
			}
			unmet = append(unmet, k)
		}
		if len(unmet) == 0 {
			return LessWhen{}, nil
		}
		slices.Sort(unmet)
		return *r.WhenFixed, unmet
	}
	return LessWhen{}, nil
}

// classRank is the order of the classes that a tool is less or more by. Money stands beside it, and makes nothing less.
var classRank = map[string]int{"read": 0, "write": 1, "delete": 2, "irreversible": 3}

// lowerClass says less is below more in that order: a class that isn't in it is never lower, nor is one never more than.
func lowerClass(less, more string) bool {
	l, okL := classRank[less]
	m, okM := classRank[more]
	return okL && okM && l < m
}

// sameJSONValue says a and b are the same JSON value, however written; an absent one is no value.
func sameJSONValue(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}
