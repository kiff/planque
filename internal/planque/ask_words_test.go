package planque

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/words"
)

// Invariant: a phone asked to approve a grant is given the words the ask's digest is of, and no others
// Category: authority
// Attack: a computer in one language asks a phone in another, or names a digest of other words, of another grant, of the
// request alone, or of a grant that takes no approval
// Refused: every digest but one of this grant's own words, in one way, with nothing shown in its place
func TestAnAsksGrantIsReadInTheWordsOfItsDigest(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.DigestV2 = true
	e.lang = "fr-FR"
	g, _ := browserGrant(t, e)
	st, out := e.ask(map[string]any{"agent": "agt_other", "agent_name": "Shop", "browser": map[string]any{"sites": []string{"shop.example"}, "currency": "EUR"}})
	if st != 201 {
		t.Fatalf("a second ask: %d %v", st, out)
	}
	other, err := e.s.loadGrant(context.Background(), tenant, out["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	french, _ := g.digestIn("fr")
	german, _ := g.digestIn("de")
	others, _ := other.digestIn("fr")
	request, _ := json.Marshal(g.Request)
	relabeled, _ := asAPhoneDigests(request, "de", wordsIn(g, "fr"))

	read := func(grant, digest string) (int, map[string]any) {
		return e.do("GET", "/v1/accounts/"+tenant+"/grants?grant="+grant+"&digest="+digest, nil, e.phone, "")
	}
	e.lang = "de-DE"
	for name, want := range map[string]struct{ digest, lang string }{"the computer's language": {french, "fr"}, "the phone's own": {german, "de"}} {
		st, out := read(g.ID, want.digest)
		if st != 200 || len(out["grants"].([]any)) != 1 {
			t.Fatalf("%s: %d %v", name, st, out)
		}
		v := out["grants"].([]any)[0].(map[string]any)
		if v["id"] != g.ID || v["lang"] != want.lang || v["text"] != wordsIn(g, want.lang) || v["digest"] != want.digest || v["digest_v"] != float64(2) {
			t.Errorf("%s: lang %v, digest %v, text %q", name, v["lang"], v["digest"], v["text"])
		}
		// The phone works it out again over what came, and draws its own frame.
		sent, _ := json.Marshal(v["request"])
		if sum, _ := asAPhoneDigests(sent, v["lang"].(string), v["text"].(string)); sum != want.digest {
			t.Errorf("%s: what was sent gives %s, not the ask's %s", name, sum, want.digest)
		}
		if v["status_words"] != words.Approve("de").WaitingForYou {
			t.Errorf("%s: the frame says %q", name, v["status_words"])
		}
	}

	refused := func(name, grant, digest string) {
		t.Helper()
		if st, out := read(grant, digest); st != 404 || out["code"] != CodeDigestNotThis || out["grants"] != nil {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	refused("the request alone", g.ID, g.Digest)
	refused("words under another language", g.ID, relabeled)
	refused("another grant's words", g.ID, others)
	refused("its words, for another grant", other.ID, french)
	refused("no digest", g.ID, "")
	refused("no grant", "", french)
	refused("a grant that isn't there", "g_nobody", french)

	// Signed as shown, it's approved, and planque keeps the words and their language.
	if st, out := approveWith(e, g, french); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	g, _ = e.s.loadGrant(context.Background(), tenant, g.ID)
	if a := g.Approval; a == nil || a.Lang != "fr" || a.Text != wordsIn(g, "fr") {
		t.Fatalf("the receipt: %+v", g.Approval)
	}
	// Each in a language of its own: the same signed read is taken once.
	for lang, status := range map[string]string{"en": StatusDisconnected, "es": StatusFailed, "it": StatusListed} {
		other, _ = e.s.loadGrant(context.Background(), tenant, other.ID)
		other.Status = status
		if err := e.s.saveGrant(context.Background(), other); err != nil {
			t.Fatal(err)
		}
		its, _ := other.digestIn(lang)
		refused("a grant that's "+status, other.ID, its)
	}
}

// Without the switch every view is over the request alone, and so is the ask: the row comes as the list gives it.
func TestAnAsksGrantIsReadOverTheRequestAloneUntilTheSwitch(t *testing.T) {
	e := newBrowserEnv(t)
	g, _ := browserGrant(t, e)
	e.lang = "de-DE"
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants?grant="+g.ID+"&digest="+g.Digest, nil, e.phone, "")
	if st != 200 {
		t.Fatalf("%d %v", st, out)
	}
	if v := out["grants"].([]any)[0].(map[string]any); v["lang"] != "de" || v["digest"] != g.Digest || v["digest_v"] != nil {
		t.Fatalf("lang %v digest %v digest_v %v", v["lang"], v["digest"], v["digest_v"])
	}
}

// Words a grant had before its sign-in named the account are taken by /approve alone, for a new link. A phone asked with
// their digest is shown nothing: they don't say whose account it is.
func TestAnAsksGrantIsNeverReadInWordsItHadBefore(t *testing.T) {
	g := &Grant{Status: StatusSignedIn, Account: "ana@example.com", Request: Request{Agent: "agt_taf", Server: "https://mcp.example.com/mcp", Tools: []ToolRequest{{Tool: "read_mail", Title: "Read mail", ReadOnly: true}}}, SaidBefore: saidAsked}
	g.says(saidNamed)
	_, before := g.sayingIn(saidAsked, "fr")
	request, _ := json.Marshal(g.Request)
	old, _ := asAPhoneDigests(request, "fr", before)
	if _, text, ok := g.signed(old); !ok || text != before {
		t.Fatalf("the words as asked aren't known: %q %v", text, ok)
	}
	if lang, ok := g.wordsOf(old); ok {
		t.Fatalf("read in the words it had before, in %q", lang)
	}
	stands, _ := g.digestIn("fr")
	if lang, ok := g.wordsOf(stands); !ok || lang != "fr" {
		t.Fatalf("its words as they stand: %q %v", lang, ok)
	}
}
