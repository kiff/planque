package planque

import (
	"context"
	"encoding/json"

	"github.com/kiff/planque/internal/connector"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The generator reads every app the provider can sign someone in to, and
// each one's tools: its guide part names each tool's access, inputs and
// returns, and the app list puts the first apps first, in batches.
func TestEveryConnectableAppGetsItsGeneratedGuide(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.search, f.searchScopes = true, []string{"https://www.googleapis.com/auth/drive.readonly"}
	apps, err := CollectGuideApps(context.Background(), e.s.Connectors["composio"])
	if err != nil {
		t.Fatal(err)
	}
	var desk *GuideApp
	unset := false
	for i := range apps {
		if apps[i].Slug == "desk_demo" {
			desk = &apps[i]
		}
		// unset_demo has no config yet, but the provider signs people in to
		// it by itself, so it's on the opening list and gets its guide.
		unset = unset || apps[i].Slug == "unset_demo"
		if apps[i].Slug == "own_demo" {
			t.Fatalf("an app that can't be signed in to now got a guide: %s", apps[i].Slug)
		}
	}
	if !unset {
		t.Fatalf("an app the provider signs people in to got no guide: %+v", apps)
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

// guideProvider answers the catalog and tools only: what the generator reads.
type guideProvider struct {
	connector.Provider
	apps []connector.App
}

func (g guideProvider) Catalog(context.Context, string, string) (connector.Page[connector.App], error) {
	return connector.Page[connector.App]{Items: g.apps}, nil
}

func (g guideProvider) Tools(_ context.Context, app, _ string) (connector.Page[connector.Tool], error) {
	return connector.Page[connector.Tool]{Items: []connector.Tool{{Slug: strings.ToUpper(app) + "_LIST_ITEMS", Toolkit: app, Name: "List items", InputSchema: json.RawMessage(`{"type":"object"}`)}}}, nil
}

// An app the published list refuses a managed sign-in to gets no guide, even
// when the provider offers it: Connect would refuse what its guide offers.
func TestAnAppPlanqueRefusesGetsNoGuide(t *testing.T) {
	if !ManagedAll || !ManagedExcept[provedKey("QuickBooks")] {
		t.Skip("the shipped list no longer refuses QuickBooks")
	}
	p := guideProvider{apps: []connector.App{
		{Slug: "microsoft_teams", Name: "Microsoft Teams", Setup: connector.SetupOnDemand, Managed: true},
		{Slug: "quickbooks", Name: "QuickBooks", Setup: connector.SetupOnDemand, Managed: true},
	}}
	apps, err := CollectGuideApps(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || apps[0].Slug != "microsoft_teams" {
		t.Fatalf("guides for %+v, want Teams alone", apps)
	}
	if !ManagedSeedAllows("microsoft_teams") || ManagedSeedAllows("quickbooks") || ManagedSeedAllows("QuickBooks") {
		t.Error("the published list's answer")
	}
}
