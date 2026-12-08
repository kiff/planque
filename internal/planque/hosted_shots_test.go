package planque

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/words"
)

// hostedShots is every hosted picture kept under the account, by step.
func (e *browserEnv) hostedShots() map[string]chromeShot {
	e.t.Helper()
	items, err := e.s.KV.Query(context.Background(), tenantPK(tenant), "CHROMESHOT#")
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]chromeShot{}
	for _, it := range items {
		var shot chromeShot
		if err := json.Unmarshal(it.Doc, &shot); err != nil {
			e.t.Fatal(err)
		}
		out[shot.Step] = shot
	}
	return out
}

// hostedPicsEnv is a hosted browser whose worker takes covered pictures,
// with planque keeping them.
func hostedPicsEnv(t *testing.T) *browserEnv {
	e := newBrowserEnv(t)
	e.b.Picture = []byte("\xff\xd8COVERED shop.example")
	e.s.HostedScreenshots = true
	return e
}

// Each step that acts in the hosted browser keeps the
// worker's covered picture of the page it left, sealed for 30 days, read by
// the owner's device through Chrome's routes, marked hosted. The model's
// answer carries neither the picture nor a reference to it.
func TestAHostedStepsCoveredPictureIsKeptAndReadMarkedHosted(t *testing.T) {
	e := hostedPicsEnv(t)
	g := e.connect()
	if !g.Request.Browser.Shots || !signedShots(g) {
		t.Fatal("a hosted grant asked while pictures are kept isn't worded with them")
	}
	text, sc := e.act(g)
	shots := e.hostedShots()
	if len(shots) != 2 {
		t.Fatalf("two acting steps kept %d pictures: %v", len(shots), shots)
	}
	var op string
	for step, shot := range shots {
		if !shot.Hosted || shot.Chrome != "" || shot.Type != "image/jpeg" || shot.Grant != g.ID || shot.Bytes != len(e.b.Picture) {
			t.Fatalf("%s: %+v", step, shot)
		}
		if strings.Contains(string(shot.Sealed), "COVERED") {
			t.Fatal("the picture is kept unsealed")
		}
		op = shot.Run
	}
	if _, ok := shots[op+".1"]; !ok {
		t.Fatalf("the steps aren't named by the operation: %v", shots)
	}
	answer := text + string(mustJSON(sc))
	for _, leak := range []string{"COVERED", base64.RawURLEncoding.EncodeToString(e.b.Picture), op + ".1", "CHROMESHOT"} {
		if strings.Contains(answer, leak) {
			t.Fatalf("the model's answer names the kept picture (%q): %s", leak, answer)
		}
	}

	// The Activity row's list, then one picture, with the owner's device.
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/chromes/screenshots?op="+op, nil, e.phone, "")
	list, _ := out["shots"].([]any)
	if st != 200 || len(list) != 2 || list[0].(map[string]any)["hosted"] != true {
		t.Fatalf("list: %d %v", st, out)
	}
	st, out = e.do("GET", "/v1/accounts/"+tenant+"/chromes/screenshots/"+op+".1", nil, e.phone, "")
	img, _ := base64.RawURLEncoding.DecodeString(out["image"].(string))
	if st != 200 || string(img) != string(e.b.Picture) || out["hosted"] != true || out["type"] != "image/jpeg" || out["grant"] != g.ID {
		t.Fatalf("read: %d %v", st, out)
	}
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/chromes/screenshots/"+op+".1", nil, nil, "k_setup"); st != 401 {
		t.Fatalf("read without the owner's device: %d", st)
	}

	// The account's export lists them, marked hosted, and its token reads
	// each, as the owner's own read gives it.
	st, out = e.do("GET", "/v1/accounts/"+tenant+"/export", nil, e.phone, "")
	pics, _ := out["pictures"].([]any)
	token, _ := out["picture_token"].(string)
	if st != 200 || len(pics) != 2 || token == "" || pics[0].(map[string]any)["hosted"] != true {
		t.Fatalf("export: %d %v", st, out)
	}
	st, out = (&chromeRig{browserEnv: e}).picture(tenant, op+".1", token)
	img, _ = base64.RawURLEncoding.DecodeString(out["image"].(string))
	if st != 200 || string(img) != string(e.b.Picture) || out["hosted"] != true || out["type"] != "image/jpeg" {
		t.Fatalf("export's picture: %d %v", st, out)
	}

	// planque's switch off: none is read, nor kept.
	e.s.HostedScreenshots = false
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/chromes/screenshots/"+op+".2", nil, e.phone, ""); st != 404 {
		t.Fatalf("read with the switch off: %d", st)
	}
	e.act(g)
	if n := len(e.hostedShots()); n != 2 {
		t.Fatalf("with the switch off, %d pictures", n)
	}
	// Chrome's switch on doesn't open the hosted pictures.
	e.s.ChromeScreenshots = true
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/chromes/screenshots/"+op+".1?under=chrome", nil, e.phone, ""); st != 404 {
		t.Fatalf("a hosted picture read under Chrome's switch: %d", st)
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/chromes/screenshots?op="+op+"&under=chrome", nil, e.phone, ""); st != 200 || len(out["shots"].([]any)) != 0 {
		t.Fatalf("hosted pictures listed under Chrome's switch: %d %v", st, out)
	}
	e.s.ChromeScreenshots = false
	e.s.HostedScreenshots = true

	// Disconnected: none can be read, and they're deleted.
	if st, _ := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 {
		t.Fatalf("disconnect: %d", st)
	}
	if n := len(e.hostedShots()); n != 0 {
		t.Fatalf("a disconnect left %d pictures", n)
	}
}

// No picture is kept on a grant not worded with them, while the account's
// AI consent doesn't cover pictures, or of a page the worker won't picture.
func TestAHostedPictureIsKeptOnlyWhileEveryGateHolds(t *testing.T) {
	t.Run("a worker before covered pictures", func(t *testing.T) {
		e := hostedPicsEnv(t)
		g := e.connect()
		e.b.Contract = browser.PictureContract - 1
		// Read the worker again: the grant was worded while it took pictures.
		e.s.worker.mu.Lock()
		e.s.worker.state = ""
		e.s.worker.mu.Unlock()
		e.act(g)
		if n := len(e.hostedShots()); n != 0 {
			t.Fatalf("%d pictures from a worker before contract %d", n, browser.PictureContract)
		}
		if len(e.b.PicturesAsked) != 0 {
			t.Fatalf("a worker before covered pictures was asked for %v", e.b.PicturesAsked)
		}
	})
	t.Run("asked while off", func(t *testing.T) {
		e := hostedPicsEnv(t)
		e.s.HostedScreenshots = false
		g := e.connect()
		e.s.HostedScreenshots = true
		if g.Request.Browser.Shots {
			t.Fatal("worded with pictures while none were kept")
		}
		e.act(g)
		if n := len(e.hostedShots()); n != 0 {
			t.Fatalf("%d pictures on a grant worded without them", n)
		}
	})
	t.Run("a worker without covered pictures", func(t *testing.T) {
		e := hostedPicsEnv(t)
		e.b.Picture, e.b.Contract = nil, browser.PictureContract-1
		if g := e.connect(); g.Request.Browser.Shots {
			t.Fatal("worded with pictures on a worker that takes none")
		}
	})
	t.Run("no picture yes when asked", func(t *testing.T) {
		e := hostedPicsEnv(t)
		e.pics.yes.Store(false)
		if g := e.connect(); g.Request.Browser.Shots {
			t.Fatal("worded with pictures without the account's yes")
		}
	})
	t.Run("the yes withdrawn", func(t *testing.T) {
		e := hostedPicsEnv(t)
		g := e.connect()
		e.pics.yes.Store(false)
		e.pics.later(picturesFresh)
		e.act(g)
		if n := len(e.hostedShots()); n != 0 {
			t.Fatalf("%d pictures after the yes was withdrawn", n)
		}
	})
	for _, why := range []string{browser.LookPayment, browser.LookCode, browser.LookSecretText, browser.LookSensitive, browser.LookUncovered} {
		t.Run("the worker's stop "+why, func(t *testing.T) {
			e := hostedPicsEnv(t)
			g := e.connect()
			e.b.Picture, e.b.PictureWhy = nil, why
			e.act(g)
			if n := len(e.hostedShots()); n != 0 {
				t.Fatalf("%d pictures on %s", n, why)
			}
		})
	}
	t.Run("a stop that comes with a picture", func(t *testing.T) {
		e := hostedPicsEnv(t)
		g := e.connect()
		e.b.PictureWhy, e.b.PictureAndWhy = browser.LookPayment, true
		e.act(g)
		if n := len(e.hostedShots()); n != 0 {
			t.Fatalf("%d pictures kept with the worker's stop", n)
		}
	})
	t.Run("too large", func(t *testing.T) {
		e := hostedPicsEnv(t)
		g := e.connect()
		e.b.Picture = append([]byte("\xff\xd8"), make([]byte, chromeShotMax)...)
		e.act(g)
		if n := len(e.hostedShots()); n != 0 {
			t.Fatalf("%d pictures over the size", n)
		}
	})
}

// The hosted grant's card says it, in the owner's words, only when worded
// with pictures; Chrome's sentence never stands for it.
func TestAHostedGrantIsWordedWithItsOwnPicturesSentence(t *testing.T) {
	e := hostedPicsEnv(t)
	g := e.connect()
	en := words.Approve("en")
	g.Approval.Lang = "en"
	g.Approval.Text = "the card's words, then " + en.HostedShots
	if !signedShots(g) {
		t.Fatal("a hosted grant approved with its pictures sentence isn't pictured")
	}
	g.Approval.Text = "the card's words, then " + en.ChromeShots
	if signedShots(g) {
		t.Fatal("a hosted grant approved with Chrome's sentence is pictured")
	}
	g.Approval.Text = "the card's words, without the hosted sentence"
	if signedShots(g) {
		t.Fatal("a hosted grant approved without its pictures sentence is pictured")
	}
	// The card it's asked with says it, after the hosted browser's tail.
	if !strings.Contains(g.Text, en.BrowserTail+" "+en.HostedShots) {
		t.Fatalf("the card's words: %q", g.Text)
	}
}
