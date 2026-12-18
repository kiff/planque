package planque

import (
	"context"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/kiff/planque/internal/words"
)

// A refused approval carries planque's code and the words the person reads,
// in the language their app asks in; planque's English stays in error, for
// the agent and the logs. Nothing is approved.
func TestARefusedApprovalIsWordedInThePersonsLanguage(t *testing.T) {
	for _, tc := range []struct{ asks, lang string }{{"fr-FR,fr;q=0.9", "fr"}, {"ja", "ja"}, {"xx", "en"}, {"", "en"}} {
		e := newEnv(t)
		e.lang = tc.asks
		id := e.listedGrant()
		before, _ := e.s.loadGrant(context.Background(), tenant, id)
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": "sha256:not-this-one"}, e.phone, "")
		if st != 409 || out["code"] != CodeApprovalNotThis || out["words"] != words.ApproveRefused(tc.lang).NotThis ||
			out["error"] != "the signed digest is not this grant's: nothing was granted" {
			t.Fatalf("%q: %d %v", tc.asks, st, out)
		}
		if g, _ := e.s.loadGrant(context.Background(), tenant, id); g.Status != StatusListed || !reflect.DeepEqual(g.Approval, before.Approval) {
			t.Fatalf("%q: something was approved: %s %v", tc.asks, g.Status, g.Approval)
		}
	}
}

// A grant's status is never shown to the person: each one that can't be
// approved has its own code and words, and any other reads as not now.
func TestAStatusThatCantBeApprovedIsWordedNotNamed(t *testing.T) {
	said := words.ApproveRefused("de")
	for status, want := range map[string][2]string{
		StatusConnected:    {CodeApprovalConnected, said.Connected},
		StatusDisconnected: {CodeApprovalRemoved, said.Removed},
		StatusEnding:       {CodeApprovalRemoved, said.Removed},
		StatusFailed:       {CodeApprovalFailed, said.Failed},
		StatusConnecting:   {CodeApprovalNotNow, said.NotNow},
		"a_new_status":     {CodeApprovalNotNow, said.NotNow},
	} {
		if code, w := statusRefused(status, said); code != want[0] || w != want[1] {
			t.Errorf("%s: %s %q", status, code, w)
		}
	}
}

// The words are in the language of the app asking, else the one the grant's
// app asked in, else English.
func TestARefusalSpeaksTheAskingAppsLanguage(t *testing.T) {
	for _, tc := range []struct{ header, stored, want string }{
		{"de-CH", "fr", "de"}, {"", "fr", "fr"}, {"", "", "en"}, {"pt-PT,en;q=0.5", "", "pt"},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		if tc.header != "" {
			r.Header.Set("Accept-Language", tc.header)
		}
		if got := askedLang(r, &Grant{Lang: tc.stored}); got != tc.want {
			t.Errorf("%q over %q: %s, want %s", tc.header, tc.stored, got, tc.want)
		}
	}
}
