package planque

import (
	"testing"

	"github.com/kiff/planque/internal/words"
)

// A Chrome step picture is kept only under planque's record mark
// (BrowserRequest.Record), which the phone signed with the request, and only
// when the words it signed hold the kept record (ChromeKept). The look's
// mark (Shots) alone keeps nothing, and neither does a mark the words never
// said (d-2026-12-14-pm-record-optin).
func TestAKeptPictureNeedsTheSignedRecordMarkAndItsWords(t *testing.T) {
	en := words.Approve("en")
	grant := func(record, shots bool, driver, text string) *Grant {
		return &Grant{
			Request:  Request{Browser: &BrowserRequest{Driver: driver, Record: record, Shots: shots}},
			Approval: &Approval{Lang: "en", Text: text},
		}
	}
	for _, tc := range []struct {
		name string
		g    *Grant
		want bool
	}{
		{"the mark, with the kept record and no look", grant(true, false, DriverExtension, "… "+chromeKeptWords(en)+" …"), true},
		{"the mark, with the kept record and the look", grant(true, true, DriverExtension, "… "+chromeShotsWords(en)+" …"), true},
		{"the look's mark alone", grant(false, true, DriverExtension, "… "+chromeShotsWords(en)+" …"), false},
		{"the mark, its words never saying it", grant(true, false, DriverExtension, "… "+en.ChromeNoShots+" …"), false},
		{"the mark, under a v1 approval with no words", grant(true, false, DriverExtension, ""), false},
		{"the hosted browser", grant(true, true, "", "… "+chromeKeptWords(en)+" …"), false},
		{"no approval", &Grant{Request: Request{Browser: &BrowserRequest{Driver: DriverExtension, Record: true}}}, false},
		{"no browser", &Grant{Approval: &Approval{Lang: "en", Text: chromeKeptWords(en)}}, false},
	} {
		if got := signedKept(tc.g); got != tc.want {
			t.Errorf("%s: signedKept %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Every language has the kept record and that the AI sees no screenshot, so
// a Chrome grant worded without the account's AI consent says what is kept
// and never the look; and neither sentence holds the other.
func TestEveryLanguageSaysTheKeptRecordWithoutTheLook(t *testing.T) {
	for _, lang := range words.Languages {
		w := words.Approve(lang)
		kept := chromeKeptWords(w)
		switch {
		case w.ChromeNoLook == "":
			t.Errorf("%s: no ChromeNoLook", lang)
		case w.ChromeNoLook == w.ChromeLook:
			t.Errorf("%s: ChromeNoLook is the look", lang)
		case !hasPrefixAndSuffix(kept, w.ChromeKept, w.ChromeNoLook):
			t.Errorf("%s: %q isn't the kept record, then no look", lang, kept)
		case containsText(kept, w.ChromeLook):
			t.Errorf("%s: the kept words without the look hold the look", lang)
		}
	}
}

func hasPrefixAndSuffix(s, pre, suf string) bool {
	return len(s) >= len(pre)+len(suf) && s[:len(pre)] == pre && s[len(s)-len(suf):] == suf
}

func containsText(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
