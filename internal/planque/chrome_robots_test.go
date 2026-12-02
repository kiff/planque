package planque

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

// robots.txt holds in the owner's Chrome for KIFF-User: a page it disallows
// is refused before the Chrome is asked anything; the KIFF-User group
// applies, not KIFF-agent's; a 4xx is no rules; a 5xx or no answer refuses
// for now; a host's file is read once and kept.
func TestRobotsHoldsInTheOwnersChromeForKIFFUser(t *testing.T) {
	c := newChromeRig(t)
	g := c.grant(t, browseOpen)
	var asked, reads atomic.Int32
	c.answer = func(step map[string]any) (bool, map[string]any, string) {
		asked.Add(1)
		return true, shopPage("rd_1", map[string]any{"text": "the start page"}), ""
	}
	robots := map[string]struct {
		status int
		body   string
		err    error
	}{}
	c.s.RobotsGet = func(_ context.Context, host string) (int, []byte, error) {
		reads.Add(1)
		r := robots[host]
		return r.status, []byte(r.body), r.err
	}
	c.online(t)
	open := func(u string) map[string]any {
		_, sc := c.call(g, browseOpen, map[string]any{"url": u})
		return sc
	}
	// KIFF-User's group disallows the site; KIFF-agent's allows it: refused.
	robots["shop.example"] = struct {
		status int
		body   string
		err    error
	}{200, "User-agent: KIFF-agent\nAllow: /\n\nUser-agent: KIFF-User\nDisallow: /\n", nil}
	if sc := open("https://shop.example/"); code(sc) != CodeRobotsRefused || asked.Load() != 0 {
		t.Fatalf("a disallowed page: %v, the Chrome asked %d times", sc, asked.Load())
	}
	// Read once and kept: a second call reads no robots.txt again.
	before := reads.Load()
	_ = open("https://shop.example/")
	if reads.Load() != before {
		t.Fatalf("robots.txt read again within its keeping time")
	}
	// The "*" group applies when none names KIFF-User.
	c.s.robots = robotsCache{}
	robots["shop.example"] = struct {
		status int
		body   string
		err    error
	}{200, "User-agent: *\nDisallow: /private\n", nil}
	if sc := open("https://shop.example/"); code(sc) != "" || asked.Load() != 1 {
		t.Fatalf("an allowed page: %v, asked %d", sc, asked.Load())
	}
	// A 404 is no rules; a 503 or no answer refuses for now.
	for name, r := range map[string]struct {
		status int
		err    error
		want   string
	}{
		"no robots.txt": {404, nil, ""},
		"a 503":         {503, nil, CodeRobotsRefused},
		"no answer":     {0, errors.New("timeout"), CodeRobotsRefused},
	} {
		c.s.robots = robotsCache{}
		robots["shop.example"] = struct {
			status int
			body   string
			err    error
		}{r.status, "", r.err}
		if got, _ := c.s.chromeRobotsRefusal(context.Background(), "https://shop.example/item?x=1"); got != r.want {
			t.Errorf("%s: %q, want %q", name, got, r.want)
		}
	}
}
