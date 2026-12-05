package planque

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every refusal planque makes before anything is sent carries a code, so a
// caller reads what to do from the code, never from the words: no "Refused
// by planque" or "Not sent: …" is made with toolResult, which carries none.
func TestEveryRefusalBeforeSendingCarriesACode(t *testing.T) {
	uncoded := regexp.MustCompile(`toolResult\("(?:Refused by planque|Not sent: (?:planque|the permit|the API description|the Telegram))`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, l := range strings.Split(string(b), "\n") {
			if uncoded.MatchString(l) {
				t.Errorf("%s:%d makes a refusal with no code: %s", f, i+1, strings.TrimSpace(l))
			}
		}
	}
	// Negative: the pattern finds one when there is one.
	if !uncoded.MatchString(`return OpNotSent, toolResult("Not sent: planque couldn't read it.", true)`) {
		t.Fatal("the guard finds nothing")
	}
}
