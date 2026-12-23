package kiffrepin

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const commit = "58a0670d2a32ee106921f39327afbfc80d3ec147"
const before = "97b23fe0000000000000000000000000000000aa"

func dir(t *testing.T, files map[string]string) string {
	t.Helper()
	d := t.TempDir()
	for n, s := range files {
		if err := os.WriteFile(filepath.Join(d, n), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

const (
	zohoOld   = `{"app":"zoho-books","tools":[{"name":"ZOHO_BOOKS_BULK_PRINT_INVOICES","hands_out":"link","class":"irreversible"}]}`
	zohoNew   = `{"app":"zoho-books","tools":[{"name":"ZOHO_BOOKS_BULK_PRINT_INVOICES","hands_out":"link","class":"irreversible"},{"name":"ZOHO_BOOKS_GET_INVOICE","hands_out":"link","class":"irreversible"}]}`
	slackOld  = `{"app":"slack","tools":[{"name":"SLACK_DOWNLOAD_FILE","hands_out":"link","class":"irreversible"}]}`
	slackLow  = `{"app":"slack","tools":[{"name":"SLACK_DOWNLOAD_FILE","class":"read"}]}`
	wrike     = `{"app":"wrike","tools":[{"name":"WRIKE_LIST_ATTACHMENTS","hands_out":"link"}]}`
	oneDrive  = `{"app":"one-drive","tools":[],"hands_out_unless":[{"tools":["ONE_DRIVE_GET_ITEM"]}]}`
	oneDrive2 = `{"app":"one-drive","tools":[],"hands_out_unless":[{"tools":["ONE_DRIVE_GET_ITEM","ONE_DRIVE_LIST_ITEMS"]}]}`
)

func TestTablesReadsOnlyKIFFsTables(t *testing.T) {
	got, err := Tables(dir(t, map[string]string{"zoho-books.json": zohoOld, "slack.json": slackOld, "README.md": "words", "SOURCE": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || string(got["slack.json"]) != slackOld {
		t.Fatalf("tables: %v", got)
	}
}

// Nothing is copied from a source holding a file that isn't a class table:
// not JSON, two values, no app or tools, a name KIFF doesn't use, too big, a
// link, or no table at all.
func TestTablesRefusesWhatIsntAClassTable(t *testing.T) {
	big := `{"app":"x","tools":[],"pad":"` + strings.Repeat("a", MaxTable) + `"}`
	for name, files := range map[string]map[string]string{
		"not JSON":       {"slack.json": "slack: yes"},
		"two values":     {"slack.json": slackOld + slackOld},
		"no tools":       {"slack.json": `{"app":"slack"}`},
		"no app":         {"slack.json": `{"tools":[]}`},
		"an array":       {"slack.json": `[1]`},
		"capitals":       {"Slack.json": slackOld},
		"a hidden name":  {".slack.json": slackOld},
		"a space":        {"sl ack.json": slackOld},
		"over the cap":   {"slack.json": big},
		"no table":       {"README.md": "words"},
		"an empty table": {"slack.json": ""},
	} {
		if _, err := Tables(dir(t, files)); err == nil {
			t.Errorf("%s: read as tables", name)
		}
	}
	// A link named like a table, to a file that reads as one: refused as a
	// link, since reading it would follow it to any file on the runner.
	outside := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(outside, []byte(slackOld), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/etc/hostname", outside} {
		d := dir(t, map[string]string{"zoho-books.json": zohoOld})
		if err := os.Symlink(target, filepath.Join(d, "slack.json")); err != nil {
			t.Fatal(err)
		}
		if _, err := Tables(d); err == nil {
			t.Errorf("a link to %s read as a table", target)
		}
	}
}

func TestCompareSaysWhatRaisesAndWhatLowers(t *testing.T) {
	old := map[string][]byte{"zoho-books.json": []byte(zohoOld), "slack.json": []byte(slackOld), "wrike.json": []byte(wrike), "one-drive.json": []byte(oneDrive)}
	// A row gains hands_out, a row loses it, a table goes, one comes, an unless list grows.
	new := map[string][]byte{"zoho-books.json": []byte(zohoNew), "slack.json": []byte(slackLow), "one-drive.json": []byte(oneDrive2),
		"ashby.json": []byte(`{"app":"ashby","tools":[{"name":"ASHBY_GET_FILE_URL","hands_out":"link"}]}`)}
	c := Compare(old, new)
	if !slices.Equal(c.Raises, []string{"ashby/ASHBY_GET_FILE_URL", "zoho-books/ZOHO_BOOKS_GET_INVOICE"}) {
		t.Errorf("raises: %v", c.Raises)
	}
	if !slices.Equal(c.Lowers, []string{"slack/SLACK_DOWNLOAD_FILE", "wrike/WRIKE_LIST_ATTACHMENTS"}) {
		t.Errorf("lowers: %v", c.Lowers)
	}
	if !slices.Equal(c.Unless, []string{"one-drive"}) || !slices.Equal(c.Added, []string{"ashby.json"}) || !slices.Equal(c.Removed, []string{"wrike.json"}) {
		t.Errorf("unless %v, added %v, removed %v", c.Unless, c.Added, c.Removed)
	}
	body := Body(before, commit, c, []string{"58a0670 Fix: Ashby's links ask (#633)"}, "")
	if !strings.HasPrefix(body, "**⚠ lowers:** 2 tools") {
		t.Errorf("a lowering isn't said first: %s", body)
	}
	for _, want := range []string{"from cloud `97b23fe` to cloud `58a0670`", "- 58a0670 Fix: Ashby's links ask (#633)", "`slack/SLACK_DOWNLOAD_FILE`", "Graph: none (automatic re-pin)"} {
		if !strings.Contains(body, want) {
			t.Errorf("body without %q", want)
		}
	}
	// Only raises: no warning.
	if b := Body(before, commit, Compare(old, map[string][]byte{"zoho-books.json": []byte(zohoNew), "slack.json": []byte(slackOld), "wrike.json": []byte(wrike), "one-drive.json": []byte(oneDrive)}), nil, ""); strings.Contains(b, "⚠") {
		t.Errorf("a raise warned: %s", b)
	}
	// A row that hands out a link, now said to only look, is no longer held, and one that hands out a key is.
	looks := func(only string) map[string][]byte {
		return map[string][]byte{"slack.json": []byte(`{"app":"slack",` + only + `"tools":[{"name":"SLACK_GET_FILE","hands_out":"link"},{"name":"SLACK_GET_KEY","hands_out":"credential"}]}`)}
	}
	if c := Compare(looks(""), looks(`"only_looks":{"tools":["SLACK_GET_FILE","SLACK_GET_KEY"]},`)); !slices.Equal(c.Lowers, []string{"slack/SLACK_GET_FILE"}) {
		t.Errorf("a look's link: lowers %v", c.Lowers)
	}
	// A draft row's hands_out holds as a reviewed one's: taking it away lowers.
	draft := map[string][]byte{"slack.json": []byte(`{"app":"slack","tools":[{"name":"SLACK_DOWNLOAD_FILE","draft":true,"hands_out":"link"}]}`)}
	if c := Compare(draft, map[string][]byte{"slack.json": []byte(`{"app":"slack","tools":[{"name":"SLACK_DOWNLOAD_FILE","draft":true}]}`)}); len(c.Lowers) != 1 {
		t.Errorf("a draft's hold taken away isn't a lowering: %+v", c)
	}
	if b := Body(before, commit, Change{}, nil, "--- FAIL: TestPlanqueOnlyHoldsAreNamed"); !strings.Contains(b, "The connector tests fail") {
		t.Errorf("a failing test isn't said: %s", b)
	}
}

func TestCopyMakesTheCopyExactlyKIFFs(t *testing.T) {
	to := dir(t, map[string]string{"slack.json": slackOld, "wrike.json": wrike, "SOURCE": "old"})
	src := map[string][]byte{"slack.json": []byte(slackLow), "zoho-books.json": []byte(zohoNew)}
	if err := Copy(to, src, commit); err != nil {
		t.Fatal(err)
	}
	got, err := Tables(to)
	if err != nil {
		t.Fatal(err)
	}
	if same, diff := Same(got, src); !same {
		t.Errorf("the copy differs: %v", diff)
	}
	s, _ := os.ReadFile(filepath.Join(to, SourceFile))
	if at, err := PinnedAt(string(s)); err != nil || at != commit {
		t.Errorf("SOURCE %q: %v", s, err)
	}
	if err := Copy(to, src, "58a0670"); err == nil {
		t.Error("a short commit written to SOURCE")
	}
	if err := Copy(to, map[string][]byte{"../x.json": []byte(slackOld)}, commit); err == nil {
		t.Error("a table written outside the copy")
	}
}

// The SOURCE on main reads, so a re-pin can say where it moved from.
func TestTheCopyOnMainReads(t *testing.T) {
	d := filepath.Join("..", "connector", "kiffclasses")
	s, err := os.ReadFile(filepath.Join(d, SourceFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PinnedAt(string(s)); err != nil {
		t.Error(err)
	}
	if _, err := Tables(d); err != nil {
		t.Error(err)
	}
}

func TestSameNamesWhatDiffers(t *testing.T) {
	a := map[string][]byte{"a.json": []byte("1"), "b.json": []byte("2")}
	if same, _ := Same(a, map[string][]byte{"a.json": []byte("1"), "b.json": []byte("2")}); !same {
		t.Error("the same tables differ")
	}
	if same, diff := Same(a, map[string][]byte{"a.json": []byte("1 "), "c.json": []byte("3")}); same || !slices.Equal(diff, []string{"a.json", "b.json", "c.json"}) {
		t.Errorf("diff %v", diff)
	}
}

func TestAMergedRepinsChangelogLineStays(t *testing.T) {
	merged, _ := WithChangelog("# Changelog\n\n## Unreleased\n\n- **Something else.** Kept.\n\n## 1.0\n\n- Old.\n", "", Changelog(commit, Change{Raises: []string{"zoom/Z"}}))
	once, err := WithChangelog(merged, merged, Changelog("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Change{Raises: []string{"ashby/A"}}))
	if err != nil {
		t.Fatal(err)
	}
	twice, _ := WithChangelog(once, merged, Changelog("cccccccccccccccccccccccccccccccccccccccc", Change{Raises: []string{"ashby/A", "excel/E"}}))
	if strings.Count(twice, ChangelogPrefix) != 2 || !strings.Contains(twice, "cloud "+commit[:7]+".") || !strings.Contains(twice, "cloud ccccccc.") || strings.Contains(twice, "cloud bbbbbbb.") {
		t.Errorf("changelog:\n%s", twice)
	}
	if !strings.HasPrefix(twice[strings.Index(twice, "## Unreleased\n\n")+len("## Unreleased\n\n"):], ChangelogPrefix+"ccccccc.") {
		t.Errorf("this pull request's line isn't first:\n%s", twice)
	}
}

func TestTheChangelogLineIsReplacedNotAdded(t *testing.T) {
	log := "# Changelog\n\n## Unreleased\n\n- **Something else.** Kept.\n\n## 1.0\n\n- Old.\n"
	c := Change{Raises: []string{"zoho-books/A", "zoho-books/B", "ashby/C"}}
	once, err := WithChangelog(log, log, Changelog(commit, c))
	if err != nil {
		t.Fatal(err)
	}
	twice, _ := WithChangelog(once, log, Changelog(commit, Change{Lowers: []string{"slack/S"}}))
	if strings.Count(twice, ChangelogPrefix) != 1 || !strings.Contains(twice, "1 tool no longer asks first (slack).") || !strings.Contains(twice, "- **Something else.** Kept.") || !strings.HasSuffix(twice, "## 1.0\n\n- Old.\n") {
		t.Errorf("changelog:\n%s", twice)
	}
	if !strings.Contains(once, "3 tools now ask first (ashby, zoho-books).") {
		t.Errorf("changelog:\n%s", once)
	}
	if _, err := WithChangelog("# Changelog\n", "", "x"); err == nil {
		t.Error("a changelog with no Unreleased section taken")
	}
}
