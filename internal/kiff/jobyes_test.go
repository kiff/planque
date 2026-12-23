package kiff

import (
	"encoding/json"
	"os"
	"testing"
)

// The version over a draft's connections is the one KIFF gives the person to sign: the file is both services'.
func TestTheVersionOverConnectionsIsBothServices(t *testing.T) {
	raw, err := os.ReadFile("testdata/connects-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Inner       string          `json:"inner_version"`
		Connections []JobConnection `json:"connections"`
		Version     string          `json:"version"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if got := VersionConnecting(v.Inner, v.Connections); got != v.Version {
		t.Fatalf("version %s, want %s", got, v.Version)
	}
}
