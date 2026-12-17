package connector

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// responsesSHA256 pins testdata/access-responses.json. KIFF's gateway keeps
// the same file under the same hash, so the two read one contract.
const responsesSHA256 = "589c35d598782d1d50952726231083c9eea4a1422b6f7d938687f6727f2ebd58"

type accessCase struct {
	Case     string          `json:"case"`
	Tool     string          `json:"tool"`
	Response json.RawMessage `json:"response"`
	Access   bool            `json:"access"`
}

func accessContract(t *testing.T) []accessCase {
	t.Helper()
	b, err := os.ReadFile("testdata/access-responses.json")
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != responsesSHA256 {
		t.Fatalf("access-responses.json isn't the pinned contract: change it in both repositories, and both hashes")
	}
	var f struct {
		Cases []accessCase `json:"cases"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) == 0 {
		t.Fatal("no cases")
	}
	return f.Cases
}
