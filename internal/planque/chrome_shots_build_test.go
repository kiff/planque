package planque

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

const plainManifest = "bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22"

// A build's line says whether it takes pictures; a line without the field
// is a build that takes none, and no other third field is taken.
func TestAChromeBuildSaysWhetherItTakesPictures(t *testing.T) {
	got, err := ChromeBuildsFrom(strings.NewReader(releasedManifest + " 1.0.0 screenshots\n" + plainManifest + " 1.0.1\n"))
	if err != nil || !got[releasedManifest].Screenshots || got[plainManifest].Screenshots || got[plainManifest].Version != "1.0.1" {
		t.Fatalf("%+v %v", got, err)
	}
	for _, bad := range []string{releasedManifest + " 1.0.0 pictures\n", releasedManifest + " 1.0.0 screenshots extra\n"} {
		if _, err := ChromeBuildsFrom(strings.NewReader(bad)); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// A grant in the owner's Chrome is worded as keeping pictures only when the
// build that Chrome runs takes them, and the phone's list says the same for
// each Chrome. The build is the one its last hello proved: an update to a
// build without pictures turns them off for the next grant, and the list.
func TestPicturesAreWordedOnlyForABuildThatTakesThem(t *testing.T) {
	ctx := context.Background()
	c := newChromeRig(t)
	c.s.ChromeScreenshots = true
	c.s.ChromeBuilds[plainManifest] = ChromeBuild{ManifestSHA256: plainManifest, Version: "1.0.1"}
	en := words.Approve("en")
	reads := 0
	listed := func() bool {
		t.Helper()
		// Each read is a new signed request: the same one twice is refused.
		reads++
		st, out := c.do("GET", "/v1/accounts/"+tenant+"/chromes?read="+strconv.Itoa(reads), nil, c.phone, "")
		if st != 200 || len(out["chromes"].([]any)) != 1 {
			t.Fatalf("the Chromes: %d %v", st, out)
		}
		return out["chromes"].([]any)[0].(map[string]any)["shots"] == true
	}

	// The released build that takes pictures: said, signed and listed.
	c.r.connect(t, "c1")
	g := c.grantOn(t, "agt_taf", []string{"shop.example"}, browseOpen, browseAct)
	if !g.Request.Browser.Shots || !strings.Contains(g.Text, chromeShotsWords(en)) || !listed() {
		t.Fatalf("a build with pictures: shots %v, text %q", g.Request.Browser.Shots, g.Text)
	}

	// The extension updated to a build that takes none: its hello says so,
	// and the next grant is worded with no screenshots.
	if st := c.r.event("$connect", "c2", c.r.chrome); st != 200 {
		t.Fatalf("$connect: %d", st)
	}
	c.r.event("$default", "c2", map[string]any{"type": "open"})
	ch := c.r.poster.last("c2")
	c.r.event("$default", "c2", c.r.hello(t, c.r.ext, ch["nonce_p"].(string), plainManifest, func(b map[string]any) { b["version"] = "1.0.1" }))
	if w := c.r.poster.last("c2"); w["type"] != "welcome" {
		t.Fatalf("the newer build's hello: %v", w)
	}
	var ch2 Chrome
	if _, err := getDoc(ctx, c.s.KV, tenantPK(tenant), skChrome(c.r.chrome), &ch2); err != nil || ch2.Running == nil || ch2.Running.Version != "1.0.1" {
		t.Fatalf("the build it runs isn't kept: %+v %v", ch2.Running, err)
	}
	g = c.grantOn(t, "agt_taf", []string{"shop2.example"}, browseOpen, browseAct)
	if g.Request.Browser.Shots || !strings.Contains(g.Text, en.ChromeNoShots) || strings.Contains(g.Text, chromeShotsWords(en)) || listed() {
		t.Fatalf("a build without pictures: shots %v, text %q", g.Request.Browser.Shots, g.Text)
	}

	// Planque's switch off, or no picture yes, still says no for a build
	// that takes them.
	ch2.Running = nil
	if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(tenant), SK: skChrome(c.r.chrome)}, ch2, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	ch2.Version, ch2.ManifestHash = c.r.version, releasedManifest
	if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(tenant), SK: skChrome(c.r.chrome)}, ch2, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if !listed() {
		t.Fatal("back on the build with pictures, the list says none")
	}
	c.s.ChromeScreenshots = false
	if listed() {
		t.Error("with planque's switch off, the list says pictures")
	}
	c.s.ChromeScreenshots = true
	c.pics.yes.Store(false)
	c.pics.later(picturesFresh)
	if !listed() {
		t.Error("with no picture yes, the list says none: the kept record is the pairer's choice alone")
	}
}

// failingReads is a store whose reads fail: a Chrome's pairing that can't be read.
type failingReads struct{ store.KV }

func (failingReads) Get(context.Context, string, string) (store.Item, bool, error) {
	return store.Item{}, false, errors.New("the store is unreachable")
}

func (failingReads) Query(context.Context, string, string) ([]store.Item, error) {
	return nil, errors.New("the store is unreachable")
}

// A grant is worded as keeping pictures only when every Chrome it may run
// in takes them: with none named, every Chrome paired to the account must,
// and there must be one; a Chrome whose pairing can't be read says no.
func TestPicturesNeedEveryChromeAGrantMayRunInToTakeThem(t *testing.T) {
	ctx := context.Background()
	s := &Server{KV: &store.Memory{}, ChromeBuilds: map[string]ChromeBuild{
		releasedManifest: {ManifestSHA256: releasedManifest, Version: "1.0.0", Screenshots: true},
		plainManifest:    {ManifestSHA256: plainManifest, Version: "1.0.1"},
	}}
	pair := func(id, hash, version string) {
		t.Helper()
		c := Chrome{ID: id, Tenant: tenant, Name: id, Version: version, ManifestHash: hash}
		if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(tenant), SK: skChrome(id)}, c, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}

	if s.chromeTakesShots(ctx, tenant, "") {
		t.Error("no Chrome is paired, and a grant is worded as keeping pictures")
	}
	pair("chr_shots", releasedManifest, "1.0.0")
	if !s.chromeTakesShots(ctx, tenant, "") || !s.chromeTakesShots(ctx, tenant, "chr_shots") {
		t.Fatal("the one Chrome paired takes pictures, and the grant isn't worded so")
	}
	pair("chr_plain", plainManifest, "1.0.1")
	if s.chromeTakesShots(ctx, tenant, "") {
		t.Error("with no Chrome named, a grant may run in the one that takes none, and is worded as keeping pictures")
	}
	if !s.chromeTakesShots(ctx, tenant, "chr_shots") || s.chromeTakesShots(ctx, tenant, "chr_plain") {
		t.Error("a named Chrome is judged by another's build")
	}
	if s.chromeTakesShots(ctx, tenant, "chr_gone") {
		t.Error("a Chrome that isn't paired is worded as keeping pictures")
	}

	s.KV = failingReads{s.KV}
	if s.chromeTakesShots(ctx, tenant, "chr_shots") || s.chromeTakesShots(ctx, tenant, "") {
		t.Error("a pairing that can't be read is worded as keeping pictures")
	}
}

// The structured read is asked of a Chrome by the build it runs: one paired
// before the tree read and updated since reads pages as a tree without
// pairing again, and one that never updated is still told to update.
func TestATreeReadFollowsTheBuildTheChromeRuns(t *testing.T) {
	ctx := context.Background()
	c := newChromeRig(t)
	c.r.connect(t, "c1")
	g := c.grantOn(t, "agt_taf", []string{"shop.example"}, browseOpen, browseAct)
	var ch Chrome
	if _, err := getDoc(ctx, c.s.KV, tenantPK(tenant), skChrome(c.r.chrome), &ch); err != nil {
		t.Fatal(err)
	}
	reads := func(running *ChromeRunning) bool {
		t.Helper()
		ch.Version, ch.Running = "0.2.27", running
		if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(tenant), SK: skChrome(c.r.chrome)}, ch, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		sess, code, why := c.s.startChrome(ctx, g, "op_tree", "taf", "")
		if sess == nil {
			t.Fatalf("no session: %s %s", code, why)
		}
		return sess.readsTrees()
	}
	if !reads(&ChromeRunning{Version: "1.0.0", ManifestHash: releasedManifest}) {
		t.Error("a Chrome paired at 0.2.27 that runs 1.0.0 is refused the tree read")
	}
	if reads(nil) {
		t.Error("a Chrome still on 0.2.27 is asked for a tree read")
	}
}
