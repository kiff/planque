package planque

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/profile"
)

// connectLook asks for a grant on shop.example with browser.look, as tafs
// cloud asks for an account whose AI consent covers pictures, and approves
// it on the phone.
func (e *browserEnv) connectLook() *Grant {
	e.t.Helper()
	st, out := e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}, "currency": "EUR", "look": true}})
	if st != 201 || out["status"] != StatusPending {
		e.t.Fatalf("ask: %d %v", st, out)
	}
	id := out["id"].(string)
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		e.t.Fatal(err)
	}
	hash, _ := profile.Digest(g.Request.Profile)
	approved := ProfileDigests{ProfileSHA256: hash, WordsSHA256: strings.Repeat("a", 64)}
	st, out = e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]any{"digest": g.Digest, "kiff_profile": approved}, e.phone, "")
	if st != 200 || out["status"] != StatusConnected {
		e.t.Fatalf("approve: %d %v", st, out)
	}
	if g, err = e.s.loadGrant(context.Background(), tenant, id); err != nil {
		e.t.Fatal(err)
	}
	return g
}

func mustString(v any) string { return string(mustJSON(v)) }

func toolsOf(g *Grant) []string {
	var out []string
	for _, t := range g.Tools {
		out = append(out, t.Tool)
	}
	return out
}

// browse_look is offered only while PLANQUE_LOOK is on, and only on a grant
// whose ask carries browser.look; asked for without it, it's refused.
func TestBrowseLookIsOfferedOnlyWithTheOwnersLook(t *testing.T) {
	e := newBrowserEnv(t)
	if hasTool(e.connect(), browseLook) {
		t.Fatal("browse_look offered on a grant without browser.look")
	}
	if st, out := e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}, "currency": "EUR", "look": true}}); st != 400 || !strings.Contains(mustString(out), "aren't offered yet") {
		t.Fatalf("look asked while PLANQUE_LOOK is off: %d %v", st, out)
	}
	e.s.Look = true
	if hasTool(e.connect(), browseLook) {
		t.Fatal("browse_look offered on a grant without browser.look, with PLANQUE_LOOK on")
	}
	if st, out := e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}, "currency": "EUR"}, "tools": []any{map[string]any{"tool": browseLook}}}); st != 400 || !strings.Contains(mustString(out), "browser.look") {
		t.Fatalf("browse_look asked for without browser.look: %d %v", st, out)
	}
	g := e.connectLook()
	if !hasTool(g, browseLook) || !g.Request.Browser.Look {
		t.Fatalf("a grant asked with browser.look: %v, look %v", toolsOf(g), g.Request.Browser.Look)
	}
	// The owner's words name it, and say what it sends.
	w := g.Text
	if !strings.Contains(w, "See a page as shown") || !strings.Contains(w, "picture of a page") {
		t.Fatalf("the owner's words: %s", w)
	}
}

// A picture is relayed as an image beside the text; a refusal says why, and
// nothing else is relayed.
func TestBrowseLookRelaysThePictureOrWhyNot(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Look = true
	g := e.connectLook()
	jpg := []byte("\xff\xd8\xff a covered picture")
	e.b.Picture = jpg
	raw := mustJSON(map[string]any{"url": "https://shop.example/", "ref": "c3", IdempotencyArg: "op_look_1"})
	res := e.s.call(context.Background(), g, browseLook, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browseLook, Sub: g.Request.Agent, Op: "op_look_1", Args: raw}))
	var m struct {
		Content []struct {
			Type, Text, Data, MimeType string
		} `json:"content"`
		IsError    bool           `json:"isError"`
		Structured map[string]any `json:"structuredContent"`
	}
	if err := json.Unmarshal(mustJSON(res), &m); err != nil {
		t.Fatal(err)
	}
	if m.IsError || len(m.Content) != 2 || m.Content[0].Type != "text" || m.Content[1].Type != "image" || m.Content[1].MimeType != "image/jpeg" {
		t.Fatalf("the answer: %s", mustJSON(res))
	}
	if got, _ := base64.StdEncoding.DecodeString(m.Content[1].Data); !bytes.Equal(got, jpg) {
		t.Fatalf("the picture relayed: %q", got)
	}
	if m.Structured["site"] != "shop.example" || len(e.b.PicturesAsked) != 1 || e.b.PicturesAsked[0] != "c3" {
		t.Fatalf("structured %v, asked %v", m.Structured, e.b.PicturesAsked)
	}
	// The picture is only the image block: KIFF keeps a copy of the result
	// without its image blocks, and keeps structuredContent and the text whole.
	pic := base64.StdEncoding.EncodeToString(jpg)
	for name, part := range map[string]string{"structuredContent": string(mustJSON(m.Structured)), "the text": m.Content[0].Text} {
		if strings.Contains(part, pic) || strings.Contains(part, pic[:12]) || strings.Contains(part, "\xff\xd8") || strings.Contains(part, `"data"`) {
			t.Fatalf("%s carries the picture: %s", name, part)
		}
	}

	for _, why := range []string{browser.LookPayment, browser.LookCode, browser.LookSecretText, browser.LookUncovered} {
		e.b.Picture, e.b.PictureWhy = nil, why
		_, out := e.call(g, browseLook, map[string]any{"url": "https://shop.example/"})
		if out["code"] != why || out["sent"] != false {
			t.Fatalf("%s: %v", why, out)
		}
	}
}

// A grant without look, or a planque with pictures off, refuses before any
// browser opens.
func TestBrowseLookIsRefusedWithoutTheOwnersLook(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Look = true
	g := e.connectLook()
	e.b.Picture = []byte("\xff\xd8\xff")
	// The owner's look taken off the grant (an older grant, or a withdrawal
	// tafs cloud re-signed): refused, nothing opened.
	g.Request.Browser.Look = false
	before := e.b.Sessions
	if _, out := e.call(g, browseLook, map[string]any{"url": "https://shop.example/"}); out["code"] != CodeLookNotConsented {
		t.Fatalf("without look: %v", out)
	}
	g.Request.Browser.Look = true
	e.s.Look = false
	if _, out := e.call(g, browseLook, map[string]any{"url": "https://shop.example/"}); out["code"] != CodeLookOff {
		t.Fatalf("PLANQUE_LOOK off: %v", out)
	}
	if e.b.Sessions != before || len(e.b.PicturesAsked) != 0 {
		t.Fatalf("a browser opened: %d sessions, pictures %v", e.b.Sessions-before, e.b.PicturesAsked)
	}
	// A worker that doesn't take pictures yet: the browser is down for it.
	e.s.Look = true
	e.b.Picture, e.b.Contract = nil, browser.TreeContract
	if _, out := e.call(g, browseLook, map[string]any{"url": "https://shop.example/"}); out["code"] != browser.CodeBrowserDown {
		t.Fatalf("an older worker: %v", out)
	}
	if _, out := e.call(g, browseLook, map[string]any{"url": "https://shop.example/", "ref": "../x"}); out["code"] != CodeBadArguments {
		t.Fatalf("a ref that isn't one: %v", out)
	}
}
