package connector

import (
	"embed"
	"encoding/json"
	"path"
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
// what it hands out. A draft row counts for nothing here, as in KIFF.
type kiffRow struct {
	Name     string `json:"name"`
	Class    string `json:"class"`
	HandsOut string `json:"hands_out"`
	Draft    bool   `json:"draft"`
}

type kiffTable struct {
	App   string    `json:"app"`
	Tools []kiffRow `json:"tools"`
}

// kiffToolkit is the toolkit planque names a KIFF table's app by: KIFF keeps
// a toolkit's underscores as hyphens (google_analytics as google-analytics).
func kiffToolkit(app string) string {
	return strings.ReplaceAll(strings.ToLower(app), "-", "_")
}

// kiffRows reads the pinned tables once, by toolkit and tool. A table that
// doesn't read is a build that can't start: the tables are built in.
var kiffRows = sync.OnceValue(func() map[string]map[string]kiffRow {
	files, err := kiffClassFiles.ReadDir("kiffclasses")
	if err != nil {
		panic("connector: KIFF's pinned class tables: " + err.Error())
	}
	rows := map[string]map[string]kiffRow{}
	for _, f := range files {
		if path.Ext(f.Name()) != ".json" {
			continue
		}
		raw, err := kiffClassFiles.ReadFile("kiffclasses/" + f.Name())
		if err != nil {
			panic("connector: " + f.Name() + ": " + err.Error())
		}
		var t kiffTable
		if err := json.Unmarshal(raw, &t); err != nil {
			panic("connector: " + f.Name() + ": " + err.Error())
		}
		byName := rows[kiffToolkit(t.App)]
		if byName == nil {
			byName = map[string]kiffRow{}
			rows[kiffToolkit(t.App)] = byName
		}
		for _, r := range t.Tools {
			if !r.Draft {
				byName[r.Name] = r
			}
		}
	}
	return rows
})

// kiffHandsOut: KIFF's reviewed row for the tool says it hands out access
// (hands_out credential or link). Only that reason holds a read here: a row
// above read for any other reason mirrors KIFF's own name rule
// (kiffRuleMirrors), not a review of what the tool answers.
func kiffHandsOut(toolkit, slug string) bool {
	for name, r := range kiffRows()[strings.ToLower(toolkit)] {
		if strings.EqualFold(name, slug) {
			return r.HandsOut != ""
		}
	}
	return false
}

// heldByReview are the tools a review holds for the toolkit, whatever they
// answer: KIFF's pinned rows that hand out access, then planque's own entries
// (reviewedHeld).
func heldByReview(toolkit string) []string {
	toolkit = strings.ToLower(toolkit)
	var held []string
	for name, r := range kiffRows()[toolkit] {
		if r.HandsOut != "" {
			held = append(held, name)
		}
	}
	slices.Sort(held)
	return append(held, reviewedHeld[toolkit]...)
}
