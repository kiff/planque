package planque

import (
	"testing"
	"time"
)

// The periods tafs Privacy states for what planque keeps, each pinned to the constant that keeps it. Changing one of
// these changes what the page promises: change the page in the same release, in every language, then this test.
func TestThePrivacyPeriodsPlanqueKeeps(t *testing.T) {
	const day = 24 * time.Hour
	for _, c := range []struct {
		what      string
		got, want time.Duration
	}{
		{"what a tool returned, in the record of each call", answerTTL, 24 * time.Hour},
		{"a hosted browser's pictures and downloaded files", browserFileKept, 30 * day},
		{"a screenshot of a step in the owner's Chrome", chromeShotKept, 30 * day},
	} {
		if c.got != c.want {
			t.Errorf("%s: kept %v, the page says %v", c.what, c.got, c.want)
		}
	}
}
