package planque

import (
	"os"
	"strings"
	"testing"
)

// The function reads three reviewed files at start. CI's code-only deploy and
// deploy/aws.sh must both put every one of them in the zip: a file left out of
// one of them is a file the live function can't read after that deploy.
func TestCIAndAWSShipTheSameReviewedFiles(t *testing.T) {
	for _, path := range []string{"../../.github/workflows/ci.yml", "../../deploy/aws.sh"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var zips []string
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, "zip -q function.zip bootstrap server-apps.json") {
				zips = append(zips, line)
			}
		}
		if len(zips) == 0 {
			t.Fatalf("%s has no zip line that ships the reviewed files", path)
		}
		for _, line := range zips {
			// Whole names: "server-apps.json" contains the text "apps.json".
			shipped := map[string]bool{}
			for _, name := range strings.Fields(line) {
				shipped[strings.Trim(name, "();")] = true
			}
			for _, file := range []string{"server-apps.json", "catalog.json", "apps.json"} {
				if !shipped[file] {
					t.Fatalf("%s: the zip leaves out %s: %s", path, file, strings.TrimSpace(line))
				}
			}
		}
	}
}

// CI queues only each pull request's newest head: a push cancels the runs of the
// head it replaces. A push to main, the schedule and a run by hand are each a
// group of their own, so nothing cancels main's checks or its deploy.
func TestCICancelsOnlyAPullRequestsOlderHead(t *testing.T) {
	for _, f := range []string{"../../.github/workflows/ci.yml", "../../.github/workflows/public-text-pr.yml"} {
		ciCancelsOnlyAnOlderHead(t, f)
	}
}

func ciCancelsOnlyAnOlderHead(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	var group, cancel string
	for i, line := range lines {
		if line != "concurrency:" { // the workflow's own, at the top level; the deploy job has its own
			continue
		}
		for _, l := range lines[i+1:] {
			if !strings.HasPrefix(l, "  ") {
				break
			}
			k, v, _ := strings.Cut(strings.TrimSpace(l), ":")
			switch k {
			case "group":
				group = strings.TrimSpace(v)
			case "cancel-in-progress":
				cancel = strings.TrimSpace(v)
			}
		}
	}
	if cancel != "${{ github.event_name == 'pull_request' }}" {
		t.Fatalf("%s: cancel-in-progress must be for a pull request's runs only, got %q", path, cancel)
	}
	for _, want := range []string{"github.event_name == 'pull_request'", "github.event.pull_request.number", "github.run_id"} {
		if !strings.Contains(group, want) {
			t.Fatalf("%s: the group must key a pull request's runs on its number and every other run on its own run id: %q has no %s", path, group, want)
		}
	}
}
