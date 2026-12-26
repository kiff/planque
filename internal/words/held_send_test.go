package words

import (
	"regexp"
	"strings"
	"testing"
)

// A held send's masked value shows its length always, and its last 4 only
// above 8 characters, in every language; the lines carry no figure of their
// own, so every number the owner reads comes from the held request.
func TestHeldSendLinesInEveryLanguage(t *testing.T) {
	digit := regexp.MustCompile(`[0-9]`)
	for _, lang := range Languages {
		l := For(lang)
		if got := l.SendMasked(43, "x9Qe"); !strings.Contains(got, "43") || !strings.Contains(got, "x9Qe") {
			t.Errorf("%s: a 43-character value reads %q", lang, got)
		}
		for _, n := range []int{1, 8} {
			if got := l.SendMasked(n, "zz9Q"); strings.Contains(got, "zz9Q") || !strings.Contains(got, string(rune('0'+n))) {
				t.Errorf("%s: a %d-character value reads %q (its last 4 must not show)", lang, n, got)
			}
		}
		if got := l.SendMasked(9, "k7Wp"); !strings.Contains(got, "k7Wp") {
			t.Errorf("%s: a 9-character value reads %q", lang, got)
		}
		if got := l.NotSentLapsed("14:05"); !strings.Contains(got, "14:05") {
			t.Errorf("%s: the lapse line reads %q", lang, got)
		}
		for name, s := range map[string]string{
			"SendTitleF": l.SendTitleF, "SendNote": l.SendNote, "SendFields": l.SendFields,
			"SendMaskedF": l.SendMaskedF, "SendMaskedShortF": l.SendMaskedShortF, "DontSend": l.DontSend,
			"SendIt": l.SendIt, "SentTitleF": l.SentTitleF, "SentNote": l.SentNote, "SendWaits": l.SendWaits, "NotSent": l.NotSent,
			"NotSentDeclined": l.NotSentDeclined, "NotSentNotNow": l.NotSentNotNow,
			"NotSentLapsedF": l.NotSentLapsedF, "NotSentGaveUp": l.NotSentGaveUp, "NotSentMoved": l.NotSentMoved,
		} {
			if digit.MatchString(s) {
				t.Errorf("%s %s: a figure in the words: %q", lang, name, s)
			}
		}
		if !strings.Contains(l.NotSentNotNow, "taf") {
			t.Errorf("%s: the Not now line doesn't say the taf may try again: %q", lang, l.NotSentNotNow)
		}
	}
}
