package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// settingsKinds is deploy/settings.tsv: each setting, and whether planque's two servers have it alike.
func settingsKinds(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile("../../deploy/settings.tsv")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := append(strings.Split(line, "\t"), "")
		if kinds[f[0]] != "" || f[1] != "same" && (f[1] != "each" && f[1] != "own" || f[2] == "") {
			t.Errorf("%q: once, as same, or as each or own with why", line)
		}
		kinds[f[0]] = f[1]
	}
	return kinds
}

// Whoever adds a setting says, once, whether both servers have it alike; one that's gone leaves the file too.
func TestEverySettingSaysWhetherBothServersHaveIt(t *testing.T) {
	kinds := settingsKinds(t)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	read := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`[Gg]etenv\("((?:PLANQUE|KIFF)_[A-Z0-9_]+)"\)`).FindAllStringSubmatch(string(src), -1) {
			read[m[1]] = true
		}
	}
	// A planque on somebody's own computer has these, and no server.
	for _, local := range []string{"PLANQUE_ADDR", "PLANQUE_LOCAL_KEY", "PLANQUE_APP_SECRETS"} {
		delete(read, local)
	}
	for n := range read {
		if kinds[n] == "" {
			t.Errorf("deploy/settings.tsv doesn't say whether both servers have %s", n)
		}
	}
	for n := range kinds {
		if !read[n] {
			t.Errorf("deploy/settings.tsv has %s, which planque doesn't read", n)
		}
	}
}

// Each server's deploy says what isn't alike beside the other's last one, by name, and shows and keeps no value.
func TestADeploySaysWhichSettingsArentAlike(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is unavailable")
	}
	kept := filepath.Join(t.TempDir(), "kept")
	deploy := func(server, settings string) string {
		t.Helper()
		cmd := exec.Command("python3", "../../deploy/settings_alike.py", "../../deploy/settings.tsv", kept, server)
		cmd.Stdin = strings.NewReader(settings)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	const one = `{"PLANQUE_DIGEST":"v2","PLANQUE_LOOK":"on","PLANQUE_EVENT_URL":"https://one.example/e","PLANQUE_SECRET":"one-secret-name"}`
	if out := deploy("one", one); !strings.Contains(out, "next deploy") {
		t.Errorf("the first: %s", out)
	}
	out := deploy("two", `{"PLANQUE_LOOK":"off","PLANQUE_EVENT_URL":"https://two.example/e","PLANQUE_NEW":"x"}`)
	for _, want := range []string{"PLANQUE_DIGEST: missing here, beside one", "PLANQUE_LOOK: another value, beside one", "PLANQUE_NEW is set here"} {
		if !strings.Contains(out, want) {
			t.Errorf("not said: %s\n%s", want, out)
		}
	}
	if strings.Contains(out, "PLANQUE_EVENT_URL") || strings.Contains(out, "PLANQUE_SECRET") {
		t.Errorf("each server's own is said: %s", out)
	}
	if out = deploy("one", one); !strings.Contains(out, "PLANQUE_DIGEST: missing there, beside two") {
		t.Errorf("the other way round: %s", out)
	}
	if out = deploy("two", one); !strings.Contains(out, "alike beside one") {
		t.Errorf("alike: %s", out)
	}
	files, err := filepath.Glob(filepath.Join(kept, "*"))
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		var has map[string]string
		if err := json.Unmarshal(b, &has); err != nil || has["PLANQUE_LOOK"] == "" || has["PLANQUE_EVENT_URL"] != "set" || len(has) != 3 {
			t.Errorf("%s keeps %v, %v: want what both have the same, and that each has its own", f, has, err)
		}
		if i, err := os.Stat(f); err != nil || i.Mode().Perm() != 0o600 || strings.Contains(string(b), "example") || strings.Contains(string(b), "one-secret-name") {
			t.Errorf("%s: %v %s", f, i.Mode(), b)
		}
	}
}
