package planque

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/jcs"
)

// A computer's ask for a fresh sign-in, as the shared file has it (testdata/fresh-moves.json, asks): its body is its own JCS
// bytes, a connect-fresh's carries the list's hash and an approve's none, and a phone draws it only where the list it reads
// hashes, by planque's rule, to the hash the ask carries. The phones and KIFF read the same cases.
//
// Fails when a case's body, askable or drawn says other than the rules do: the file and planque would then disagree.
func TestAComputersFreshAskIsTheSharedFiles(t *testing.T) {
	raw, err := os.ReadFile("testdata/fresh-moves.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name  string
			Moves []freshMove
		}
		Asks []struct {
			Name, Method, Path, Body string
			Lists                    *string
			Askable, Drawn           bool
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Asks) < 6 {
		t.Fatalf("%d asks, %v", len(file.Asks), err)
	}
	lists := map[string][]freshMove{}
	for _, c := range file.Cases {
		lists[c.Name] = c.Moves
	}
	drawn, refused := 0, 0
	for _, a := range file.Asks {
		var body struct {
			With *string `json:"with_sha256"`
		}
		canonical, cerr := jcs.Canonical([]byte(a.Body))
		fresh := strings.HasSuffix(a.Path, "/connect-fresh")
		askable := a.Method == "POST" && cerr == nil && bytes.Equal(canonical, []byte(a.Body)) &&
			json.Unmarshal([]byte(a.Body), &body) == nil && fresh == (body.With != nil) && (body.With == nil || lowerHex64(*body.With))
		if askable != a.Askable {
			t.Errorf("%s: askable %v, the file says %v", a.Name, askable, a.Askable)
		}
		got := false
		if askable && a.Lists != nil {
			moves, ok := lists[*a.Lists]
			if !ok {
				t.Fatalf("%s: no list %q", a.Name, *a.Lists)
			}
			got = freshMovesSHA256(moves) == *body.With
		}
		if got != a.Drawn {
			t.Errorf("%s: drawn %v, the file says %v", a.Name, got, a.Drawn)
		}
		if a.Drawn {
			drawn++
		} else if !a.Askable {
			refused++
		}
	}
	if drawn < 2 || refused < 3 {
		t.Errorf("%d drawn and %d never asked: the file wants both kinds", drawn, refused)
	}
}

// lowerHex64 is a SHA-256 as KIFF takes one: 64 lower-case hex characters.
func lowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}
