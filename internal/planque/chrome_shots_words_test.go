package planque

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/words"
)

// The owner's Chrome's pictures are planque's to say, in the request the
// owner signs and in the words they read: the look by the account's AI
// consent, then the record, always. A step is pictured only on a grant
// approved in those words, and only while ChromeScreenshots and the Chrome's
// step pictures are on. A grant approved under the words before has neither.
func TestChromePicturesAreSaidAndSignedBeforeAnyIsKept(t *testing.T) {
	c := newChromeRig(t)
	c.r.connect(t, "c1")
	ctx := context.Background()
	en := words.Approve("en")

	// An ask can't say either.
	for _, k := range []string{"shots", "record"} {
		st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": KindBrowser, "agent": "agt_taf", "agent_name": "Shop runs",
			"tools": []any{map[string]any{"tool": browseAct}}, "browser": map[string]any{"driver": DriverExtension, "chrome": c.r.chrome, "sites": []string{"shop.example"}, k: true}}, nil, "k_setup")
		if st != 400 || !strings.Contains(out["error"].(string), "browser."+k) {
			t.Fatalf("an ask carrying %s: %d %v", k, st, out)
		}
	}

	// Off: no look, and the record sentence all the same.
	off := c.grant(t, browseOpen, browseAct)
	if off.Request.Browser.Shots || !off.Request.Browser.Record || !strings.Contains(off.Text, en.ChromeNoLook) || strings.Contains(off.Text, en.ChromeLook) ||
		!strings.Contains(off.Text, en.ChromeRecord) || signedLook(off) || !signedRecord(off) {
		t.Fatalf("with pictures off: shots %v, record %v, text %q", off.Request.Browser.Shots, off.Request.Browser.Record, off.Text)
	}

	// On: the look, in the request and the words, and the record.
	c.s.ChromeScreenshots = true
	g := c.grantOn(t, "agt_taf", []string{"shop2.example"}, browseOpen, browseAct)
	if !g.Request.Browser.Shots || !g.Request.Browser.Record || !strings.Contains(g.Text, en.ChromeLook) || strings.Contains(g.Text, en.ChromeNoLook) ||
		!strings.Contains(g.Text, en.ChromeRecord) || !signedLook(g) || !signedRecord(g) {
		t.Fatalf("with pictures on: shots %v, record %v, text %q", g.Request.Browser.Shots, g.Request.Browser.Record, g.Text)
	}

	// A grant approved under the words before (no record mark in what its
	// owner signed) has neither, whatever its request said of pictures.
	before := *g
	bb := *g.Request.Browser
	bb.Record = false
	before.Request.Browser = &bb
	if signedLook(&before) || signedRecord(&before) {
		t.Error("a grant approved under the words before has a look or a record")
	}

	// Words signed under digest_v 2 must hold each sentence.
	v2 := *g
	a := *g.Approval
	v2.Approval = &a
	a.Lang, a.Text = "en", g.Text
	if !signedLook(&v2) || !signedRecord(&v2) {
		t.Error("words that say both aren't taken")
	}
	a.Text = strings.Replace(g.Text, en.ChromeLook, en.ChromeNoLook, 1)
	if signedLook(&v2) || !signedRecord(&v2) {
		t.Error("words that said the AI sees no screenshot are taken as a look")
	}
	a.Text = strings.Replace(g.Text, en.ChromeRecord, "", 1)
	if signedRecord(&v2) {
		t.Error("words without the record sentence are taken as a record")
	}
	a.Text = "the words before, which said both in one sentence"
	before.Approval = &a
	if signedLook(&before) || signedRecord(&before) {
		t.Error("words signed before the split are taken")
	}

	// The allowance is planque's own, never sent, and needs the grant's
	// record, the switch and the Chrome's step pictures when the step goes out.
	send := func(id string, shots bool) bool {
		t.Helper()
		if err := c.s.sendChromeStep(ctx, tenant, chromeStep{Shots: shots, ID: id, ChromeID: c.r.chrome, Run: "run_" + id, Grant: g.ID, Sites: []string{"shop2.example"}, Op: "act"}); err != nil {
			t.Fatal(err)
		}
		_, err := getDoc(ctx, c.s.KV, pkChromeShotAllowed(c.r.chrome, id), "-", &chromeShotAllowed{})
		return err == nil
	}
	if !send("stp_yes", true) {
		t.Error("a step of a grant approved with the record has no allowance")
	}
	if send("stp_no", false) {
		t.Error("a step of a grant without the record has an allowance")
	}
	c.stepPictures = false
	if send("stp_chrome_off", true) {
		t.Error("with the Chrome's step pictures off, a step has an allowance")
	}
	c.stepPictures = true
	c.s.StepPictures = nil
	if send("stp_unread", true) {
		t.Error("with nothing to read the Chrome's step pictures from, a step has an allowance")
	}
	c.s.StepPictures = &StepPictures{read: func(context.Context, string, string) bool { return c.stepPictures }}
	c.s.ChromeScreenshots = false
	if send("stp_off", true) {
		t.Error("with the switch off, a step has an allowance")
	}
	// The session takes it from the grant.
	c.s.ChromeScreenshots = true
	if sess, _, _ := c.s.startChrome(ctx, g, "op_x", "taf", ""); sess == nil || !sess.shots {
		t.Error("the session of a grant approved with the record")
	}
	if sess, _, _ := c.s.startChrome(ctx, &before, "op_y", "taf", ""); sess == nil || sess.shots {
		t.Error("the session of a grant approved under the words before")
	}
}

// The record follows only the person's own opt-in: a Chrome whose pairing
// person turned step pictures on, in an account whose AI consent doesn't
// cover pictures, keeps a picture of each step that acts, and the AI is
// given no look: the grant says ChromeNoLook, carries no browse_look, and a
// look asked for is refused.
func TestAChromesStepPicturesAreKeptWithoutTheAccountsAIConsentAndNoLookIsGiven(t *testing.T) {
	c := newChromeRig(t)
	c.r.connect(t, "c1")
	ctx := context.Background()
	en := words.Approve("en")
	c.s.ChromeScreenshots, c.s.Look = true, true
	b := c.s.ChromeBuilds[releasedManifest]
	b.Screenshots, b.Look = true, true
	c.s.ChromeBuilds[releasedManifest] = b
	c.pics.yes.Store(false)
	c.pics.later(picturesFresh)
	c.stepPictures = true

	g := c.grantWith(t, "agt_taf", []string{"shop.example"}, map[string]any{"look": true}, browseOpen, browseAct, browseLook)
	if g.Request.Browser.Shots || g.Request.Browser.Look || hasTool(g, browseLook) || !strings.Contains(g.Text, en.ChromeNoLook) ||
		strings.Contains(g.Text, en.ChromeLook) || !strings.Contains(g.Text, en.ChromeRecord) {
		t.Fatalf("no AI consent: shots %v, look %v, tools %v, text %q", g.Request.Browser.Shots, g.Request.Browser.Look, toolsOf(g), g.Text)
	}
	if signedLook(g) || !signedRecord(g) {
		t.Fatalf("no AI consent: look %v, record %v", signedLook(g), signedRecord(g))
	}
	if code, _ := c.s.chromeLookRefusal(ctx, g); code != CodeLookNotConsented {
		t.Errorf("a look without the AI consent: %q", code)
	}
	sess, _, _ := c.s.startChrome(ctx, g, "op_rec", "taf", "")
	if sess == nil || !sess.shots {
		t.Fatal("the session of a grant approved with the record, without AI consent")
	}
	if err := c.s.sendChromeStep(ctx, tenant, chromeStep{Shots: sess.shots, ID: "stp_rec", ChromeID: c.r.chrome, Run: "run_rec", Grant: g.ID, Sites: []string{"shop.example"}, Op: "act"}); err != nil {
		t.Fatal(err)
	}
	if _, err := getDoc(ctx, c.s.KV, pkChromeShotAllowed(c.r.chrome, "stp_rec"), "-", &chromeShotAllowed{}); err != nil {
		t.Errorf("a step in a Chrome with step pictures on, without AI consent, isn't pictured: %v", err)
	}
}
