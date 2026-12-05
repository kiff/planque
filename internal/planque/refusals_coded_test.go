package planque

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every refusal planque makes before anything is sent carries a code, so a
// caller reads what to do from the code, never from the words: no "Refused
// by planque" or "Not sent: …" result, whatever follows, is made with
// toolResult, which carries none.
func TestEveryRefusalBeforeSendingCarriesACode(t *testing.T) {
	uncoded := regexp.MustCompile(`toolResult\("(?:Refused by planque|Not sent: )`)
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
	if !uncoded.MatchString(`return OpNotSent, toolResult("Not sent: planque couldn't read it.", true)`) ||
		!uncoded.MatchString(`return OpNotSent, toolResult("Not sent: "+err.Error(), true)`) {
		t.Fatal("the guard finds nothing")
	}
}

// A sign-in that couldn't give a token is told by its code: one the vendor
// ended, or none held, is the owner's to sign in again; anything else is the
// connection that couldn't be used.
func TestATokenThatCouldntBeHadCarriesItsCode(t *testing.T) {
	g := &Grant{}
	for _, c := range []struct {
		name string
		err  error
		code string
	}{
		{"signed out", signedOutErr(g), CodeSignedOut},
		{"signed out, wrapped", fmt.Errorf("refresh: %w", signedOutErr(g)), CodeSignedOut},
		{"no token held", errNoToken, CodeSignedOut},
		{"anything else", errors.New("the store couldn't be read"), CodeConnectionDown},
	} {
		if got := tokenCode(c.err); got != c.code {
			t.Errorf("%s: %q, want %q", c.name, got, c.code)
		}
	}
}
