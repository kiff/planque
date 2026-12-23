// Package kiffrepin keeps planque's copy of KIFF's class tables
// (internal/connector/kiffclasses) the same as KIFF's own
// (gateway/internal/gateway/classes/*.json on kiff/cloud's main): it copies
// them byte for byte, says what the copy changes for planque, and checks how
// far behind a copy is.
//
// Nothing from the source is run: each file is read as JSON, under a size cap,
// with a plain name, and copied as it is.
package kiffrepin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// MaxTable is the largest table copied. KIFF's largest is far under it; a
// larger file is something other than a class table.
const MaxTable = 1 << 20

// MaxTables bounds how many tables one copy takes.
const MaxTables = 1000

// tableName is a table's file name: an app's slug, as KIFF names them.
var tableName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.json$`)

// SourceFile names where the copy came from.
const SourceFile = "SOURCE"

// SourcePath is the path on kiff/cloud the tables are copied from.
const SourcePath = "gateway/internal/gateway/classes/*.json"

var sha = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Source is the SOURCE line for a copy of cloud at commit.
func Source(commit string) (string, error) {
	if !sha.MatchString(commit) {
		return "", fmt.Errorf("not a 40-character commit: %q", commit)
	}
	return "kiff/cloud " + SourcePath + " at " + commit + "\n", nil
}

// Tables reads the tables in dir: every *.json, by name. Any other file is
// left out. A table with a name KIFF doesn't use, too big, or not a JSON
// object with its app and tools, is an error: nothing is copied from a source
// that holds one.
func Tables(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if !tableName.MatchString(e.Name()) {
			return nil, fmt.Errorf("%s: not a table's name", e.Name())
		}
		if !e.Type().IsRegular() {
			return nil, fmt.Errorf("%s: not a plain file", e.Name())
		}
		if len(out) == MaxTables {
			return nil, fmt.Errorf("more than %d tables", MaxTables)
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		if info.Size() > MaxTable {
			return nil, fmt.Errorf("%s: %d bytes, over %d", e.Name(), info.Size(), MaxTable)
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		if len(raw) > MaxTable {
			return nil, fmt.Errorf("%s: over %d bytes", e.Name(), MaxTable)
		}
		if _, err := read(raw); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		out[e.Name()] = raw
	}
	if len(out) == 0 {
		return nil, errors.New("no tables")
	}
	return out, nil
}

type table struct {
	App   *string `json:"app"`
	Tools *[]struct {
		Name     string `json:"name"`
		HandsOut string `json:"hands_out"`
	} `json:"tools"`
	Unless []struct {
		Tools []string `json:"tools"`
	} `json:"hands_out_unless"`
	OnlyLooks struct {
		Tools []string `json:"tools"`
	} `json:"only_looks"`
}

func read(raw []byte) (table, error) {
	var t table
	d := json.NewDecoder(bytes.NewReader(raw))
	if err := d.Decode(&t); err != nil {
		return t, err
	}
	if d.More() {
		return t, errors.New("more than one JSON value")
	}
	if t.App == nil || *t.App == "" || t.Tools == nil {
		return t, errors.New("no app or no tools")
	}
	return t, nil
}

// Same says whether two sets of tables are the same bytes, and which names
// differ (added, removed or changed), sorted.
func Same(a, b map[string][]byte) (bool, []string) {
	var diff []string
	for n, x := range a {
		if y, ok := b[n]; !ok || !bytes.Equal(x, y) {
			diff = append(diff, n)
		}
	}
	for n := range b {
		if _, ok := a[n]; !ok {
			diff = append(diff, n)
		}
	}
	slices.Sort(diff)
	return len(diff) == 0, diff
}

// Change is what moving planque's copy from one set of tables to another does
// for planque, which holds a tool when any of its rows hands out access.
type Change struct {
	// Raises are tools held now that weren't, as app/TOOL.
	Raises []string
	// Lowers are tools no longer held: a row's hands_out taken away, one that
	// hands out a link now said to only look (its link is left out), a row or
	// a table gone. Each needs a full security read.
	Lowers []string
	// Unless are apps whose hands_out_unless list changed.
	Unless []string
	// Added and Removed are tables, by file name.
	Added, Removed []string
}

// Compare says what moving from old to new changes. Both must read (Tables).
func Compare(old, new map[string][]byte) Change {
	held := func(ts map[string][]byte) (map[string]bool, map[string]string) {
		h, unless := map[string]bool{}, map[string]string{}
		for _, raw := range ts {
			t, err := read(raw)
			if err != nil {
				continue
			}
			for _, r := range *t.Tools {
				if r.HandsOut != "" && (r.HandsOut != "link" || !slices.Contains(t.OnlyLooks.Tools, r.Name)) {
					h[*t.App+"/"+r.Name] = true
				}
			}
			var u []string
			for _, x := range t.Unless {
				u = append(u, x.Tools...)
			}
			slices.Sort(u)
			unless[*t.App] = strings.Join(u, ",")
		}
		return h, unless
	}
	oh, ou := held(old)
	nh, nu := held(new)
	var c Change
	for k := range nh {
		if !oh[k] {
			c.Raises = append(c.Raises, k)
		}
	}
	for k := range oh {
		if !nh[k] {
			c.Lowers = append(c.Lowers, k)
		}
	}
	for app, u := range nu {
		if ou[app] != u {
			c.Unless = append(c.Unless, app)
		}
	}
	for app, u := range ou {
		if _, ok := nu[app]; !ok && u != "" {
			c.Unless = append(c.Unless, app)
		}
	}
	for n := range new {
		if _, ok := old[n]; !ok {
			c.Added = append(c.Added, n)
		}
	}
	for n := range old {
		if _, ok := new[n]; !ok {
			c.Removed = append(c.Removed, n)
		}
	}
	for _, s := range []*[]string{&c.Raises, &c.Lowers, &c.Unless, &c.Added, &c.Removed} {
		slices.Sort(*s)
		*s = slices.Compact(*s)
	}
	return c
}

// Copy makes dir hold exactly tables and a SOURCE line for commit: each table
// written as it came, and every other *.json in dir removed. Other files are
// left alone.
func Copy(dir string, tables map[string][]byte, commit string) error {
	src, err := Source(commit)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			if _, keep := tables[e.Name()]; !keep {
				if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
					return err
				}
			}
		}
	}
	for n, raw := range tables {
		if !tableName.MatchString(n) {
			return fmt.Errorf("%s: not a table's name", n)
		}
		if err := os.WriteFile(filepath.Join(dir, n), raw, 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, SourceFile), []byte(src), 0o644)
}

// ChangelogPrefix starts the CHANGELOG line a re-pin writes, so a later
// re-pin on the same pull request replaces it (WithChangelog).
const ChangelogPrefix = "- **planque's copy of KIFF's class tables moves to cloud "

// Changelog is the CHANGELOG line for a copy at commit.
func Changelog(commit string, c Change) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s.** It is copied byte for byte from KIFF's reviewed class tables, which planque reads to hold a tool that hands out access.", ChangelogPrefix, commit[:7])
	if n := len(c.Raises); n > 0 {
		fmt.Fprintf(&b, " %d %s now %s first (%s).", n, plural(n, "tool", "tools"), plural(n, "asks", "ask"), strings.Join(apps(c.Raises), ", "))
	}
	if n := len(c.Lowers); n > 0 {
		fmt.Fprintf(&b, " %d %s no longer %s first (%s).", n, plural(n, "tool", "tools"), plural(n, "asks", "ask"), strings.Join(apps(c.Lowers), ", "))
	}
	if len(c.Raises) == 0 && len(c.Lowers) == 0 {
		b.WriteString(" No tool's hold changes.")
	}
	return b.String()
}

// WithChangelog puts line first under the changelog's "## Unreleased"
// heading, in place of an earlier line of this pull request's: a re-pin line
// main's changelog (merged) doesn't have. A line main has is a re-pin that
// merged and isn't in a release yet, and it stays.
func WithChangelog(log, merged, line string) (string, error) {
	const head = "## Unreleased\n\n"
	i := strings.Index(log, head)
	if i < 0 {
		return "", errors.New("no ## Unreleased section")
	}
	start := i + len(head)
	end := len(log)
	if j := strings.Index(log[start:], "\n## "); j >= 0 {
		end = start + j
	}
	onMain := map[string]bool{}
	for _, l := range strings.Split(merged, "\n") {
		onMain[l] = true
	}
	var kept []string
	for _, l := range strings.SplitAfter(log[start:end], "\n") {
		ours := strings.HasPrefix(l, ChangelogPrefix) && !onMain[strings.TrimSuffix(l, "\n")]
		if !ours && l != "" {
			kept = append(kept, l)
		}
	}
	return log[:start] + line + "\n" + strings.Join(kept, "") + log[end:], nil
}

// Body is the pull request's description for a copy at commit, from
// previous, with what the tests in internal/connector said (tests empty when
// they passed).
func Body(previous, commit string, c Change, commits []string, tests string) string {
	var b strings.Builder
	if len(c.Lowers) > 0 {
		fmt.Fprintf(&b, "**⚠ lowers:** %d %s planque held no longer %s first. This needs a full security read, not the short one.\n\n",
			len(c.Lowers), plural(len(c.Lowers), "tool", "tools"), plural(len(c.Lowers), "asks", "ask"))
	}
	if tests != "" {
		b.WriteString("**The connector tests fail on this copy.** A fix goes on this branch before it's read:\n\n```\n" + tests + "\n```\n\n")
	}
	fmt.Fprintf(&b, "planque's copy of KIFF's class tables (`internal/connector/kiffclasses/`) moves from cloud `%s` to cloud `%s`, byte for byte, and `SOURCE` names the new commit. Made by the kiff-classes workflow; it never merges by itself.\n\n", short(previous), short(commit))
	if len(commits) > 0 {
		b.WriteString("**KIFF's changes to the tables since:**\n")
		for _, l := range commits {
			b.WriteString("- " + l + "\n")
		}
		b.WriteString("\n")
	}
	list := func(title string, xs []string) {
		if len(xs) == 0 {
			return
		}
		fmt.Fprintf(&b, "**%s (%d):**\n", title, len(xs))
		for _, x := range xs {
			b.WriteString("- `" + x + "`\n")
		}
		b.WriteString("\n")
	}
	list("Now held (raises)", c.Raises)
	list("No longer held (lowers)", c.Lowers)
	list("Apps whose hands_out_unless changed", c.Unless)
	list("Tables added", c.Added)
	list("Tables removed", c.Removed)
	if len(c.Raises)+len(c.Lowers)+len(c.Unless)+len(c.Added)+len(c.Removed) == 0 {
		b.WriteString("No tool's hold changes: only rows' words or classes planque doesn't read.\n\n")
	}
	b.WriteString("Graph: none (automatic re-pin)\nDocs: CHANGELOG.md (Unreleased)\n")
	return b.String()
}

func apps(xs []string) []string {
	var out []string
	for _, x := range xs {
		app, _, _ := strings.Cut(x, "/")
		out = append(out, app)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func short(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

// PinnedAt reads the commit a SOURCE line names.
func PinnedAt(source string) (string, error) {
	f := strings.Fields(strings.TrimSpace(source))
	if len(f) != 4 || f[0] != "kiff/cloud" || f[1] != SourcePath || f[2] != "at" || !sha.MatchString(f[3]) {
		return "", fmt.Errorf("SOURCE should be `kiff/cloud %s at <40-character sha>`, got %q", SourcePath, source)
	}
	return f[3], nil
}
