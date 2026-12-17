package planque

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
)

// Kept pictures in the owner's Chrome are a choice made per Chrome by the
// person who paired it, and any manager can turn them off for every Chrome,
// which deletes those kept (the owner's split, 14 Dec). These pin who may
// choose, that a choice or an off withdrawn stops the next picture and deletes
// the kept ones, and that the off can't be undone by one person's choice.

// keptShot stores a kept picture of a step in chrome, as an upload would.
func keptShot(t *testing.T, kv store.KV, chrome, step string, hosted bool) {
	t.Helper()
	shot := chromeShot{Chrome: chrome, Hosted: hosted, Grant: "grt_x", Run: "run_x", At: time.Now()}
	if err := putDoc(context.Background(), kv, store.Item{PK: tenantPK(tenant), SK: skChromeShot(step)}, shot, store.Cond{}); err != nil {
		t.Fatal(err)
	}
}

func shotKept(t *testing.T, kv store.KV, step string) bool {
	t.Helper()
	_, ok, err := kv.Get(context.Background(), tenantPK(tenant), skChromeShot(step))
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// A pairing keeps who confirmed it, from the phone's signed approval: the
// one person who may choose whether pictures are kept in that Chrome.
// Category: privacy
// Attack: another person keeps pictures in someone's Chrome
// Refused: anyone but the pairer, and a Chrome paired before the pairer was kept
func TestOnlyItsPairerChoosesWhetherAChromeKeepsPictures(t *testing.T) {
	c := newChromeRig(t)
	ctx := context.Background()
	var ch Chrome
	if _, err := getDoc(ctx, c.s.KV, tenantPK(tenant), skChrome(c.r.chrome), &ch); err != nil || ch.PairedBy != "owner" {
		t.Fatalf("the pairing's pairer: %q %v, want owner (the phone that confirmed it)", ch.PairedBy, err)
	}
	path := "/v1/accounts/" + tenant + "/chromes/" + c.r.chrome + "/pictures"

	// Someone else on the account, with a phone of their own, is refused.
	other := c.device("dev_other")
	d := c.kiff.Devices["dev_other"]
	d.Subject = "someone_else"
	c.kiff.Devices["dev_other"] = d
	if st, _ := c.do("PUT", path, map[string]any{"keep": true}, other, ""); st != http.StatusForbidden {
		t.Fatalf("another person's choice: %d, want 403", st)
	}

	// The pairer turns it off, then on.
	if st, out := c.do("PUT", path, map[string]any{"keep": false}, c.phone, ""); st != 200 || out["keep_pictures"] != false {
		t.Fatalf("the pairer's off: %d %v", st, out)
	}
	if c.s.chromeKeepsPictures(ctx, tenant, c.r.chrome) {
		t.Fatal("off, the Chrome still keeps pictures")
	}
	if st, out := c.do("PUT", path, map[string]any{"keep": true}, c.phone, ""); st != 200 || out["keep_pictures"] != true {
		t.Fatalf("the pairer's on: %d %v", st, out)
	}
	if !c.s.chromeKeepsPictures(ctx, tenant, c.r.chrome) {
		t.Fatal("on, the Chrome keeps none")
	}
	// A body that says nothing is refused, and changes nothing.
	if st, _ := c.do("PUT", path, map[string]any{}, c.phone, ""); st != http.StatusBadRequest {
		t.Fatalf("no choice: %d, want 400", st)
	}

	// A Chrome paired before its pairer was kept: nobody can choose until it's paired again.
	_, err := getDoc(ctx, c.s.KV, tenantPK(tenant), skChrome(c.r.chrome), &ch)
	if err != nil {
		t.Fatal(err)
	}
	ch.PairedBy, ch.KeepPictures = "", true
	if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(tenant), SK: skChrome(c.r.chrome)}, ch, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if c.s.chromeKeepsPictures(ctx, tenant, c.r.chrome) {
		t.Fatal("a Chrome with no pairer kept keeps pictures")
	}
	if st, _ := c.do("PUT", path, map[string]any{"keep": true}, c.phone, ""); st != http.StatusConflict {
		t.Fatalf("a choice on a Chrome with no pairer kept: %d, want 409", st)
	}
}

// The pairer's off stops the next act's picture and deletes this Chrome's
// kept ones, and no other Chrome's or the hosted browser's.
// Category: privacy
// Attack: pictures kept after their owner withdrew them
// Refused: the next picture; the kept ones are deleted
func TestAPairersOffStopsTheNextPictureAndDeletesTheKept(t *testing.T) {
	c := newChromeRig(t)
	c.s.ChromeScreenshots = true
	c.r.connect(t, "c1")
	ctx := context.Background()
	g := c.grant(t, browseOpen, browseAct)
	step := func(id string) chromeStep {
		return chromeStep{Shots: true, ID: id, ChromeID: c.r.chrome, Run: "run_" + id, Grant: g.ID, Sites: []string{"shop.example"}, Op: "act"}
	}
	if !c.s.chromeShotWanted(ctx, tenant, step("stp_1")) {
		t.Fatal("with every gate holding, an act isn't pictured")
	}
	keptShot(t, c.s.KV, c.r.chrome, "stp_kept", false)
	keptShot(t, c.s.KV, "chr_another00000", "stp_theirs", false)
	keptShot(t, c.s.KV, "", "stp_hosted", true)
	if st, _ := c.do("PUT", "/v1/accounts/"+tenant+"/chromes/"+c.r.chrome+"/pictures", map[string]any{"keep": false}, c.phone, ""); st != 200 {
		t.Fatalf("the pairer's off: %d", st)
	}
	if c.s.chromeShotWanted(ctx, tenant, step("stp_2")) {
		t.Fatal("after the pairer's off, the next act is pictured")
	}
	if shotKept(t, c.s.KV, "stp_kept") {
		t.Fatal("this Chrome's kept picture outlived its pairer's off")
	}
	if !shotKept(t, c.s.KV, "stp_theirs") || !shotKept(t, c.s.KV, "stp_hosted") {
		t.Fatal("another Chrome's or the hosted browser's picture went with this one's off")
	}
}

// A manager turns kept pictures off for every Chrome on the account: every
// Chrome's kept picture is deleted at once, none is taken after, and no
// pairer's choice turns them back on until a manager does. Only a manager may.
// Category: privacy
// Attack: a manager's off undone by one person, or set by someone who isn't one
// Refused: a non-manager's off; a pairer's on while it's off; the next picture
func TestAManagersOffStopsAndDeletesEveryChromesPictures(t *testing.T) {
	c := newChromeRig(t)
	c.s.ChromeScreenshots = true
	c.r.connect(t, "c1")
	ctx := context.Background()
	g := c.grant(t, browseOpen, browseAct)
	act := chromeStep{Shots: true, ID: "stp_1", ChromeID: c.r.chrome, Run: "run_1", Grant: g.ID, Sites: []string{"shop.example"}, Op: "act"}
	off := "/v1/accounts/" + tenant + "/chromes/pictures"

	// The pairer may connect tools but not change the account's settings: refused.
	if st, _ := c.do("PUT", off, map[string]any{"off": true}, c.phone, ""); st != http.StatusForbidden {
		t.Fatalf("a non-manager's off: %d, want 403", st)
	}
	manager := c.device("dev_manager")
	d := c.kiff.Devices["dev_manager"]
	d.Subject = "a_manager"
	d.Capabilities = append(d.Capabilities, capAccountSettings)
	c.kiff.Devices["dev_manager"] = d

	keptShot(t, c.s.KV, c.r.chrome, "stp_a", false)
	keptShot(t, c.s.KV, "chr_another00000", "stp_b", false)
	keptShot(t, c.s.KV, "", "stp_hosted", true)
	if st, out := c.do("PUT", off, map[string]any{"off": true}, manager, ""); st != 200 || out["pictures_off"] != true {
		t.Fatalf("a manager's off: %d %v", st, out)
	}
	if shotKept(t, c.s.KV, "stp_a") || shotKept(t, c.s.KV, "stp_b") {
		t.Fatal("a Chrome's kept picture outlived the managers' off")
	}
	if !shotKept(t, c.s.KV, "stp_hosted") {
		t.Fatal("the hosted browser's picture went with the Chromes' off")
	}
	if c.s.chromeShotWanted(ctx, tenant, act) {
		t.Fatal("with the managers' off, an act is pictured")
	}
	// The pairer can't turn them back on while it's off.
	if st, _ := c.do("PUT", "/v1/accounts/"+tenant+"/chromes/"+c.r.chrome+"/pictures", map[string]any{"keep": true}, c.phone, ""); st != http.StatusConflict {
		t.Fatalf("a pairer's on under the managers' off: %d, want 409", st)
	}
	st, out := c.do("GET", "/v1/accounts/"+tenant+"/chromes", nil, c.phone, "")
	chromes, _ := out["chromes"].([]any)
	if st != 200 || out["pictures_off"] != true || len(chromes) != 1 || chromes[0].(map[string]any)["shots"] != false {
		t.Fatalf("the list under the managers' off: %d %v", st, out)
	}
	// Back on: the Chrome whose pairer kept the choice on keeps pictures again.
	if st, _ := c.do("PUT", off, map[string]any{"off": false}, manager, ""); st != 200 {
		t.Fatalf("a manager's on: %d", st)
	}
	if !c.s.chromeShotWanted(ctx, tenant, act) {
		t.Fatal("the managers' off lifted, the pairer's choice doesn't keep pictures")
	}
}

// A store that can't be read keeps no picture: the off and the choice are
// read as off on a failed read.
func TestAnUnreadChoiceOrOffKeepsNoPicture(t *testing.T) {
	e := newEnv(t)
	s := e.s
	s.KV = failingReads{s.KV}
	if !s.chromePicturesOff(context.Background(), tenant) {
		t.Fatal("an unread managers' off reads as on")
	}
	if s.chromeKeepsPictures(context.Background(), tenant, "chr_x") {
		t.Fatal("an unread Chrome keeps pictures")
	}
}

// A kept picture whose delete failed waits for the hourly sweep, while its
// Chrome and connection are still there: it can't be read once its pairer's
// switch or the managers' off withdrew it, and reads again only if it's kept.
// Category: privacy
// Attack: a picture read after its owner turned pictures off, before the sweep
// Refused: the read under the pairer's off, and under the managers' off
func TestAPictureLeftForTheSweepIsNotReadAfterAnOff(t *testing.T) {
	c := newChromeRig(t)
	c.s.ChromeScreenshots = true
	c.r.connect(t, "c1")
	ctx := context.Background()
	g := c.grant(t, browseOpen, browseAct)
	shot := chromeShot{Chrome: c.r.chrome, Grant: g.ID, Run: "run_x", At: time.Now()}
	readable := func() bool {
		t.Helper()
		ok, err := c.s.shotReadable(ctx, tenant, shot)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !readable() {
		t.Fatal("a kept picture of a kept Chrome can't be read")
	}
	// The pairer's off, as left when its delete failed: the picture is still stored.
	var ch Chrome
	if _, err := getDoc(ctx, c.s.KV, tenantPK(tenant), skChrome(c.r.chrome), &ch); err != nil {
		t.Fatal(err)
	}
	ch.KeepPictures = false
	if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(tenant), SK: skChrome(c.r.chrome)}, ch, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if readable() {
		t.Fatal("a picture its pairer's off withdrew is read before the sweep")
	}
	ch.KeepPictures = true
	if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(tenant), SK: skChrome(c.r.chrome)}, ch, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	// The managers' off, as left when its delete failed.
	d := chromePicturesOffDoc{Off: true, By: "a_manager", At: time.Now()}
	if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(tenant), SK: skChromePicturesOff}, d, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if readable() {
		t.Fatal("a picture the managers' off withdrew is read before the sweep")
	}
	// The hosted browser's pictures aren't the Chromes' switches'.
	if ok, err := c.s.shotReadable(ctx, tenant, chromeShot{Hosted: true, Grant: g.ID, At: time.Now()}); err != nil || ok != c.s.HostedScreenshots {
		t.Fatalf("a hosted picture under the Chromes' off: %v %v", ok, err)
	}
}
