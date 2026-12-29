package words

import (
	"strings"
	"testing"
)

// Every cause has its line in every language that has the refusal's, with the app's name in it once, and none reads English
// outside English; a cause with no line gives "".
func TestFailedCauseInEveryLanguage(t *testing.T) {
	for _, cause := range FailedCauses {
		for lang := range signInByAnother {
			line := FailedCauseIn(cause, lang, "Acme Calendar")
			if strings.Count(line, "Acme Calendar") != 1 || strings.Contains(line, "%!") {
				t.Errorf("%s, %s: %q doesn't name the app once", cause, lang, line)
			}
			if _, ok := failedCause[cause][lang]; !ok {
				t.Errorf("%s: no line in %s", cause, lang)
			}
			if lang != "en" && line == FailedCauseIn(cause, "en", "Acme Calendar") {
				t.Errorf("%s, %s: reads English", cause, lang)
			}
		}
	}
	if got := FailedCauseIn("declined", "en", "Acme Calendar"); got != "" {
		t.Errorf("declined has its own line, got %q", got)
	}
	if got := FailedCauseIn("not_registered", "xx", "Acme Calendar"); !strings.Contains(got, "on our side") {
		t.Errorf("a language with no line reads English: %q", got)
	}
}
