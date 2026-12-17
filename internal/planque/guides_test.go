package planque

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/kiff"
)

// The generator reads every app Connect apps opens on (set up, or managed and
// set up on the owner's pick), and each one's tools: its guide part names each tool's access, inputs and
// returns, and the app list puts the first apps first, in batches.
func TestEveryConnectableAppGetsItsGeneratedGuide(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.search, f.searchScopes = true, []string{"https://www.googleapis.com/auth/drive.readonly"}
	// KIFF's word for each tool: the search's query says nothing of what it
	// takes, so KIFF (MayChange's rule) doesn't class it a read.
	e.kiff.Classes = map[string]kiff.ToolClass{"DESK_DEMO_SEARCH": {Class: "irreversible", Floor: "irreversible"}}
	apps, err := CollectGuideApps(context.Background(), e.s.Connectors["composio"], func(ctx context.Context, tools []connector.Tool) error {
		e.s.markReads(ctx, tenant, tools)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var desk, unset *GuideApp
	for i := range apps {
		switch apps[i].Slug {
		case "desk_demo":
			desk = &apps[i]
		case "unset_demo":
			unset = &apps[i]
		case "own_demo":
			t.Fatalf("an app that needs our own developer credentials got a guide: %s", apps[i].Slug)
		}
	}
	if unset == nil {
		t.Fatalf("a managed app not set up yet got no guide: %+v", apps)
	}
	if desk == nil || len(desk.Tools) != 2 {
		t.Fatalf("the desk app: %+v", apps)
	}
	md := GeneratedGuide(*desk, "2026-11-13")
	for _, want := range []string{"Checked: 2026-11-13", "`DESK_DEMO_REPLY`", "`ticket_id`, `url`", "| `DESK_DEMO_SEARCH` | Search tickets | write | *q* |", "`drive.readonly`", "2 tools: 0 read, 2 write"} {
		if !strings.Contains(md, want) {
			t.Fatalf("the guide lacks %q:\n%s", want, md)
		}
	}
	list := GuideBatches(append(apps, GuideApp{Slug: "zz_first", Name: "Zed"}), []string{"zz_first"}, 1, "2026-11-13")
	if !strings.Contains(list, "## Batch 1\n\n| App | Slug | Connects | Tools |\n|---|---|---|---|\n| Zed | `zz_first`") {
		t.Fatalf("the first app isn't first:\n%s", list)
	}
}

// A reviewed entry's guide part lists the tools installed, with the
// arguments planque maps for them.
func TestAReviewedEntryGetsItsGeneratedGuide(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := DecodeCatalog(raw, shippedApps(t))
	if err != nil {
		t.Fatal(err)
	}
	md := GeneratedGuide(EntryGuideApp("qonto-key@2", entries["qonto-key@2"]), "2026-11-13")
	if !strings.Contains(md, "By the owner's API key") || !strings.Contains(md, "| `qonto_draft_client_invoice` | Draft an invoice from an accepted quote | write | `client_id`") {
		t.Fatalf("the reviewed entry's guide:\n%s", md)
	}
}

// Every adapted guide is dated and short, as deploy/guides/README.md says.
func TestEveryAdaptedGuideIsDatedAndShort(t *testing.T) {
	files, err := filepath.Glob("../../deploy/guides/*.md")
	if err != nil || len(files) == 0 {
		t.Fatalf("no guides: %v", err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "README.md") || strings.HasSuffix(f, "apps.md") || strings.HasSuffix(f, "_refusals.md") {
			continue
		}
		raw, _ := os.ReadFile(f)
		lines := strings.SplitN(string(raw), "\n", 4)
		if len(lines) < 3 || !strings.HasPrefix(lines[2], "Checked: ") {
			t.Errorf("%s: the line under the title isn't its Checked date", f)
		}
		if n := len(strings.Fields(string(raw))); n >= 1200 {
			t.Errorf("%s: %d words, more than 1,200", f, n)
		}
	}
}

// A field named after the connection service is its plumbing, not the
// vendor's: a guide never lists it.
func TestAGuideNamesNoServiceField(t *testing.T) {
	required, optional := schemaInputs([]byte(`{"properties":{"q":{},"composio_execution_message":{},"limit":{}},"required":["q"]}`))
	if strings.Join(required, ",") != "q" || strings.Join(optional, ",") != "limit" {
		t.Fatalf("inputs: %v %v", required, optional)
	}
	files, _ := filepath.Glob("../../deploy/guides/generated/*.md")
	for _, f := range files {
		raw, _ := os.ReadFile(f)
		if serviceNamed(string(raw)) {
			t.Errorf("%s names the connection service", f)
		}
	}
}

// Every app in apps.md has its adapted guide and a row in the README's
// table, so Coach finds a guide for every app the catalog offers.
func TestEveryAppHasAnAdaptedGuideAndRow(t *testing.T) {
	apps, err := os.ReadFile("../../deploy/guides/apps.md")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile("../../deploy/guides/README.md")
	if err != nil {
		t.Fatal(err)
	}
	slugs := regexp.MustCompile("(?m)^\\| [^|]+ \\| `([^`]+)` \\|").FindAllSubmatch(apps, -1)
	if len(slugs) == 0 {
		t.Fatal("apps.md lists no apps")
	}
	for _, m := range slugs {
		name := strings.ReplaceAll(string(m[1]), "@", "-")
		if strings.HasPrefix(name, "qonto-key-") {
			name = "qonto"
		}
		if _, err := os.Stat("../../deploy/guides/" + name + ".md"); err != nil {
			t.Errorf("%s has no adapted guide", m[1])
		}
		if !strings.Contains(string(readme), "]("+name+".md)") {
			t.Errorf("%s has no row in the README", m[1])
		}
	}
}
