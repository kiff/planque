package planque

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/words"
)

// Whether the owner's Chrome keeps pictures of its acts is planque's to say,
// in the request the owner signs and in the words they read. Only a grant
// whose signed request says so is ever pictured, and only while
// ChromeScreenshots is on.
func TestChromePicturesAreSaidAndSignedBeforeAnyIsKept(t *testing.T) {
	c := newChromeRig(t)
	c.r.connect(t, "c1")
	ctx := context.Background()
	en, fr := words.Approve("en"), words.Approve("fr")

	// An ask can't say it.
	st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": KindBrowser, "agent": "agt_taf", "agent_name": "Shop runs",
		"tools": []any{map[string]any{"tool": browseAct}}, "browser": map[string]any{"driver": DriverExtension, "chrome": c.r.chrome, "sites": []string{"shop.example"}, "shots": true}}, nil, "k_setup")
	if st != 400 || !strings.Contains(out["error"].(string), "browser.shots") {
		t.Fatalf("an ask carrying shots: %d %v", st, out)
	}

	// Off: the request doesn't say it, and the words are today's.
	old := c.grant(t, browseOpen, browseAct)
	if old.Request.Browser.Shots || !strings.Contains(old.Text, en.ChromeNoShots) || strings.Contains(old.Text, chromeShotsWords(en)) || signedShots(old) {
		t.Fatalf("with pictures off: shots %v, text %q", old.Request.Browser.Shots, old.Text)
	}

	// On: planque says it, in the request and in every language's words. The
	// phone signs the words it showed (digest v2), so the receipt holds them.
	c.s.ChromeScreenshots = true
	c.s.DigestV2 = true
	g := c.grantOn(t, "agt_taf", []string{"shop2.example"}, browseOpen, browseAct)
	if !g.Request.Browser.Shots || !strings.Contains(g.Text, chromeShotsWords(en)) || strings.Contains(g.Text, en.ChromeNoShots) {
		t.Fatalf("with pictures on: shots %v, text %q", g.Request.Browser.Shots, g.Text)
	}
	if !strings.Contains(wordsIn(g, "fr"), chromeShotsWords(fr)) {
		t.Errorf("the French words: %q", wordsIn(g, "fr"))
	}
	if !signedShots(g) {
		t.Error("a grant approved with the pictures sentence isn't pictured")
	}

	// A grant approved while the words said "no screenshots" stays that way:
	// its signed request is unchanged, and it's never pictured.
	old, _ = c.s.loadGrant(ctx, tenant, old.ID)
	if d, _ := digest(old.Request); d != old.Digest || old.Request.Browser.Shots || signedShots(old) {
		t.Errorf("the old grant with pictures on: shots %v, digest kept %v", old.Request.Browser.Shots, d == old.Digest)
	}

	// Words signed under digest_v 2 must hold the sentence, in their language.
	v2 := *g
	a := *g.Approval
	v2.Approval = &a
	a.Lang, a.Text = "fr", wordsIn(g, "fr")
	if !signedShots(&v2) {
		t.Error("French words that say it aren't taken")
	}
	a.Text = strings.Replace(wordsIn(g, "fr"), chromeShotsWords(fr), fr.ChromeNoShots, 1)
	if signedShots(&v2) {
		t.Error("words that said no screenshots are taken")
	}

	// The allowance is planque's own, never sent, and needs both the grant's
	// yes and the switch on when the step goes out.
	send := func(id string, shots bool) bool {
		t.Helper()
		if err := c.s.sendChromeStep(ctx, tenant, chromeStep{Shots: shots, ID: id, ChromeID: c.r.chrome, Run: "run_" + id, Grant: g.ID, Sites: []string{"shop2.example"}, Op: "act"}); err != nil {
			t.Fatal(err)
		}
		_, err := getDoc(ctx, c.s.KV, pkChromeShotAllowed(c.r.chrome, id), "-", &chromeShotAllowed{})
		return err == nil
	}
	if !send("stp_yes", true) {
		t.Error("a step of a grant that said yes has no allowance")
	}
	if send("stp_no", false) {
		t.Error("a step of a grant that didn't say it has an allowance")
	}
	c.s.ChromeScreenshots = false
	if send("stp_off", true) {
		t.Error("with the switch off, a step has an allowance")
	}
	// The session takes it from the grant.
	c.s.ChromeScreenshots = true
	if sess, _, _ := c.s.startChrome(ctx, g, "op_x", "taf", ""); sess == nil || !sess.shots {
		t.Error("the session of a grant that said yes")
	}
	if sess, _, _ := c.s.startChrome(ctx, old, "op_y", "taf", ""); sess == nil || sess.shots {
		t.Error("the session of a grant approved under no screenshots")
	}
}

// The kept record goes only with the words that say it's kept by the
// pairer's choice and until an admin's off (ChromeKept). An approval under
// the old pictures sentence, or under digest v1, which showed no words, keeps
// nothing and is asked again; the look still goes under either, as its words
// are the same.
// Category: privacy
// Attack: a picture kept under words that never said who may stop it
// Refused: the kept record under the old sentence or no words
func TestThePicturesKeptGoOnlyWithTheWordsThatSayWhoStopsThem(t *testing.T) {
	c := newChromeRig(t)
	c.r.connect(t, "c1")
	c.s.ChromeScreenshots = true
	c.s.DigestV2 = true // the receipt holds the words the phone showed
	g := c.grantOn(t, "agt_taf", []string{"shop2.example"}, browseOpen, browseAct)
	if !signedKept(g) || !signedShots(g) {
		t.Fatalf("approved with the new words: kept %v, look %v", signedKept(g), signedShots(g))
	}
	for _, lang := range []string{"en", "fr", "ja", "zh"} {
		w := words.Approve(lang)
		at := *g
		a := *g.Approval
		at.Approval = &a
		a.Lang = lang

		a.Text = "the card's words, then " + chromeShotsWords(w)
		if !signedKept(&at) || !signedShots(&at) {
			t.Errorf("%s, the new sentence: kept %v, look %v", lang, signedKept(&at), signedShots(&at))
		}
		if !strings.HasSuffix(chromeShotsWords(w), w.ChromeLook) || !strings.HasPrefix(chromeShotsWords(w), w.ChromeKept) {
			t.Errorf("%s: the sentence isn't the kept record then the look: %q", lang, chromeShotsWords(w))
		}
		a.Text = "the card's words, then " + w.ChromeShots
		if signedKept(&at) {
			t.Errorf("%s: the old sentence keeps pictures", lang)
		}
		if !signedShots(&at) {
			t.Errorf("%s: the old sentence loses the look", lang)
		}
		a.Text = ""
		if signedKept(&at) {
			t.Errorf("%s: an approval that showed no words keeps pictures", lang)
		}
	}
	// A step of a grant under the old words takes no picture.
	old := *g
	oa := *g.Approval
	old.Approval = &oa
	oa.Lang, oa.Text = "en", "the card's words, then "+words.Approve("en").ChromeShots
	for name, at := range map[string]*Grant{"the new words": g, "the old words": &old} {
		sess, code, why := c.s.startChrome(context.Background(), at, "op_1", "taf_1", "")
		if sess == nil {
			t.Fatalf("%s: no session: %s %s", name, code, why)
		}
		if sess.shots != (at == g) {
			t.Errorf("%s: the session takes pictures: %v", name, sess.shots)
		}
	}
}
