package kiff

import (
	"encoding/json"
	"os"
	"testing"
)

// The version over a draft's connections is the one KIFF gives the person to sign: the files are both services'. A
// browser's suggested sites are signed where there are any, and a connection with none signs what it did before.
func TestTheVersionOverConnectionsIsBothServices(t *testing.T) {
	for _, file := range []string{"testdata/connects-v1.json", "testdata/connects-suggested.json"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var v struct {
			Inner       string          `json:"inner_version"`
			Connections []JobConnection `json:"connections"`
			Version     string          `json:"version"`
			Without     string          `json:"version_without_suggested"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		if got := VersionConnecting(v.Inner, v.Connections); got != v.Version {
			t.Fatalf("%s: version %s, want %s", file, got, v.Version)
		}
		if v.Without == "" {
			continue
		}
		for i := range v.Connections {
			v.Connections[i].Suggested = nil
		}
		if got := VersionConnecting(v.Inner, v.Connections); got != v.Without || got == v.Version {
			t.Fatalf("%s: without its suggested sites, version %s, want %s and not the signed one", file, got, v.Without)
		}
	}
}
