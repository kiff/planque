package planque

import (
	"fmt"
	"strings"
	"testing"
)

// A list too long for an app says which of its fields weighs, in bytes alone: never what one holds, nor whose it is.
func TestAHeavyListSaysWhichFieldWeighsAndNothingItHolds(t *testing.T) {
	gs := []grantView{{ID: "grant_secret", Title: "Gmail · Demo Shop", Text: "short"}, {ID: "grant_other", Text: "short"}}
	for range 200 {
		gs[0].Events = append(gs[0].Events, Event{What: "a file was kept: private.pdf"})
	}
	said := fmt.Sprint(heavyParts(gs, 300000)...)
	for _, want := range []string{"rows=2", "bytes=300000", "most_events=200", "bytes_events="} {
		if !strings.Contains(said, want) {
			t.Errorf("%q isn't in %s", want, said)
		}
	}
	if strings.Index(said, "bytes_events=") > strings.Index(said, "bytes_text=") && strings.Contains(said, "bytes_text=") {
		t.Errorf("the heaviest comes first: %s", said)
	}
	for _, not := range []string{"private.pdf", "Demo Shop", "grant_secret"} {
		if strings.Contains(said, not) {
			t.Errorf("%q is in the log line: %s", not, said)
		}
	}
}
