// Package guides holds the adapted app guides beside it, built into
// planque so the server serves the ones in this tree (GET
// /v1/accounts/{tenant}/catalog/{entry}/guide).
package guides

import (
	"embed"
	"regexp"
	"slices"
	"strings"
	"sync"
)

//go:embed *.md
var files embed.FS

//go:embed _refusals.md
var refusals string

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Adapted is an app's adapted guide, by its slug (gmail, googlesheets,
// stripe), and the day it was checked; ok is false when the app has none
// yet. This directory's own notes (README, apps) are never a guide. Every
// guide ends with _refusals.md, what a failed call returns whatever the
// app, with the app's name in place of {app}.
func Adapted(slug string) (text, checked string, ok bool) {
	if !slugPattern.MatchString(slug) || slug == "readme" || slug == "apps" {
		return "", "", false
	}
	b, err := files.ReadFile(slug + ".md")
	if err != nil {
		return "", "", false
	}
	text = string(b)
	title, _, _ := strings.Cut(strings.TrimPrefix(text, "# "), "\n")
	text = strings.TrimRight(text, "\n") + "\n\n" + strings.ReplaceAll(refusals, "{app}", strings.TrimSpace(title))
	for _, line := range strings.SplitN(text, "\n", 8) {
		if rest, found := strings.CutPrefix(strings.TrimSpace(line), "Checked: "); found {
			checked, _, _ = strings.Cut(rest, " ")
			break
		}
	}
	return text, checked, true
}

// For is the slug of the adapted guide for the API at host, or "": the one
// whose "Checked:" line says "API: <host>", the app's own API as a person's key
// reaches it.
func For(host string) string { return hosts()[strings.ToLower(host)] }

var apiHost = regexp.MustCompile(`\bAPI: ([a-z0-9.-]+)`)

// hosts are the guides by their API's host.
var hosts = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	entries, _ := files.ReadDir(".")
	for _, e := range entries {
		slug := strings.TrimSuffix(e.Name(), ".md")
		text, _, ok := Adapted(slug)
		if !ok {
			continue
		}
		for _, line := range strings.SplitN(text, "\n", 8) {
			if strings.HasPrefix(line, "Checked: ") {
				for _, m := range apiHost.FindAllStringSubmatch(line, -1) {
					out[strings.TrimRight(m[1], ".")] = slug
				}
				break
			}
		}
	}
	return out
})

// Reads are the tools an app's adapted guide marks "read" in its tools
// table's "Read or write" column, by their slugs as the guide writes them:
// a person checked each one against the vendor's own reference. A tool the
// guide doesn't list, or marks otherwise ("write", "write, outside"), is not
// one: unknown stays a write.
func Reads(slug string) []string {
	return marked(slug, func(cell string) bool { return cell == "read" })
}

// Writes are the tools an app's adapted guide marks a write ("write", "write,
// outside"), by their slugs as the guide writes them: a person checked each
// one against the vendor's own reference and found it changes something, or
// lets someone in. A reviewed write is never a read, whatever the provider's
// read-only mark (connector.Tool.Reads).
func Writes(slug string) []string {
	if v, ok := writes.Load(slug); ok {
		return v.([]string)
	}
	w := marked(slug, func(cell string) bool { return cell == "write" || strings.HasPrefix(cell, "write,") })
	writes.Store(slug, w)
	return w
}

// writes is Writes by app: the guides are built in, so each is read once.
var writes sync.Map

// marked are the tools an app's adapted guide's tools table marks as is says,
// in its "Read or write" column.
func marked(slug string, is func(cell string) bool) []string {
	text, _, ok := Adapted(slug)
	if !ok {
		return nil
	}
	var out []string
	col := -1
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			col = -1
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if col < 0 {
			if len(cells) > 0 && cells[0] == "Tool" {
				col = slices.Index(cells, "Read or write")
			}
			continue
		}
		if col >= len(cells) || !is(cells[col]) {
			continue
		}
		for _, m := range toolSlug.FindAllStringSubmatch(cells[0], -1) {
			out = append(out, m[1])
		}
	}
	return out
}

var toolSlug = regexp.MustCompile("`([A-Z][A-Z0-9_]+)`")
