package planque

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/stepkey"
	"github.com/kiff/planque/internal/store"
)

// callSealed is call for a sealed fill: op chosen by the test, and the
// gateway's headers as the relay reads them.
func (c *chromeRig) callSealed(g *Grant, tool, op string, args map[string]any, h http.Header) (string, map[string]any) {
	c.t.Helper()
	for _, gt := range g.Tools {
		if gt.Tool == tool {
			tool = gt.Name
		}
	}
	args[IdempotencyArg] = op
	raw := mustJSON(args)
	ctx := withSealedHeaders(context.Background(), h)
	return textOf(c.s.call(ctx, g, tool, raw, c.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: tool, Sub: g.Request.Agent, Op: op, Args: raw})))
}

// twoFields are the fields the tests fill: the email field with the
// username, then the password field with the password.
var twoFields = []browser.SavedField{{Ref: "f3", Part: "username"}, {Ref: "f1", Part: "password"}}

func describeHeader(op, read string, fields ...browser.SavedField) http.Header {
	if fields == nil {
		fields = twoFields
	}
	raw, _ := json.Marshal(sealedDescribe{Op: op, Read: read, Fields: fields})
	h := http.Header{}
	h.Set(SealedDescribeHeader, base64.RawURLEncoding.EncodeToString(raw))
	return h
}

func releaseHeader(rel map[string]any) http.Header {
	raw, _ := json.Marshal(rel)
	h := http.Header{}
	h.Set(SealedReleaseHeader, base64.RawURLEncoding.EncodeToString(raw))
	return h
}

// sealedRig is a Chrome rig with sealed fills on, whose taf has read the
// shop's sign-in page: its read, for the steps to name.
func sealedRig(t *testing.T) (*chromeRig, *Grant, string) {
	t.Helper()
	c := newChromeRig(t)
	c.s.SealedFill = true
	g := c.grant(t)
	n := 0
	c.answer = func(step map[string]any) (bool, map[string]any, string) {
		n++
		// Every read gets a new id, as the extension's do. The shop's page
		// with a sign-in's email field beside its password.
		return true, shopPage("rd_"+string(rune('a'+n)), map[string]any{"fields": []any{
			map[string]any{"ref": "f1", "label": "Password", "kind": "password", "value": "hunter2"},
			map[string]any{"ref": "f2", "label": "Search", "kind": "search"},
			map[string]any{"ref": "f3", "label": "Email", "kind": "email"},
		}}), ""
	}
	c.online(t)
	_, sc := c.call(g, browseOpen, map[string]any{"url": "https://shop.example/"})
	read, _ := sc["read"].(string)
	if read == "" {
		t.Fatalf("the taf's read: %v", sc)
	}
	// The grant's run stays open for its next call: counted before a test
	// counts its own.
	waitFor(t, func() bool { return strings.Join(c.ops(), ",") == "open" })
	return c, g, read
}

// describe describes op's sealed fill of the two fields, as the gateway
// does, and returns the block and its signature.
func (c *chromeRig) describe(t *testing.T, g *Grant, op, read string) (map[string]any, string) {
	t.Helper()
	_, sc := c.callSealed(g, browseOpen, op+":open", map[string]any{"url": "https://shop.example/"}, describeHeader(op, read))
	bb, _ := sc["browser_block"].(map[string]any)
	block, _ := bb["block"].(map[string]any)
	sig, _ := bb["sig"].(string)
	if block == nil || sig == "" {
		t.Fatalf("describe: %v", sc)
	}
	return block, sig
}

// testSeal is a seal's shape (65 + 256 + 16 bytes, base64url): bytes the
// test makes, never opened, so planque's only part is to carry it.
func testSeal(n byte) string {
	b := make([]byte, 65+256+16)
	b[0] = 0x04
	for i := 1; i < len(b); i++ {
		b[i] = byte(i)*7 + n
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// sealDigest is a seal's seal_sha256: SHA-256 of its bytes, base64url.
func sealDigest(seal string) string {
	raw, _ := base64.RawURLEncoding.DecodeString(seal)
	sum := sha256.Sum256(raw)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// signedField is a release's field as the phone signs it, over seal n.
func signedField(ref, part string, n byte) map[string]any {
	return map[string]any{"field_ref": ref, "part": part, "seal_sha256": sealDigest(testSeal(n))}
}

// release is the phone's release v2 for op's described fill on readID.
func (c *chromeRig) release(op, readID string, edit func(map[string]any)) map[string]any {
	r := map[string]any{"v": 2, "chrome_id": c.r.chrome, "op": op + ".2", "origin": "https://shop.example", "read_id": readID,
		"fields": []any{signedField("f3", "username", 1), signedField("f1", "password", 2)},
		"nonce":  "c2l4dGVlbi1ieXRlLW5vbmNl", "exp": time.Now().Add(time.Minute).UnixMilli(), "sig": "SIGNED-BY-THE-PHONE",
		"seals": []any{testSeal(1), testSeal(2)}}
	if edit != nil {
		edit(r)
	}
	return r
}

func sealedAct(read string) map[string]any {
	return map[string]any{"url": "https://shop.example/", "read": read, "steps": []any{map[string]any{"saved": []any{
		map[string]any{"ref": "f3", "part": "username"}, map[string]any{"ref": "f1", "part": "password"}}}}}
}

// keptReadID is the read the kept run is on, as the block names it.
func keptReadID(block map[string]any) string {
	return block["release_fields"].(map[string]any)["read_id"].(string)
}

// Off unless turned on, and only a browse_act in the owner's Chrome whose one
// step is the fill: anything else is refused before the Chrome is asked.
func TestASealedFillIsRefusedUnlessOnAndItsCallsOnlyStep(t *testing.T) {
	c, g, read := sealedRig(t)
	before := len(c.sent())
	c.s.SealedFill = false
	if _, sc := c.callSealed(g, browseAct, "op_off", sealedAct(read), nil); code(sc) != CodeSealedOff {
		t.Fatalf("off: %v", sc)
	}
	if _, sc := c.callSealed(g, browseOpen, "op_off:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_off", read)); code(sc) != CodeSealedOff {
		t.Fatalf("a describe while off: %v", sc)
	}
	c.s.SealedFill = true
	two := sealedAct(read)
	two["steps"] = []any{map[string]any{"fill": "f2", "value": "lamp", "label": "Search"}, sealedAct(read)["steps"].([]any)[0]}
	if _, sc := c.callSealed(g, browseAct, "op_two", two, nil); code(sc) != CodeBadArguments {
		t.Fatalf("two steps: %v", sc)
	}
	// Plants, one per rule of a saved step (browser.Step.checkSaved).
	f := func(ref, part string) map[string]any { return map[string]any{"ref": ref, "part": part} }
	for _, step := range []map[string]any{
		{"saved": []any{f("f1", "password")}, "value": "hunter2"},
		{"saved": []any{f("f1", "password")}, "label": "Password"},
		{"saved": []any{f("f1", "password")}, "fill": "f1"},
		{"saved": []any{}},
		{"saved": []any{f("f1", "password"), f("f3", "username"), f("f2", "username")}},
		{"saved": []any{f("f1", "pin")}},
		{"saved": []any{f("f1", "password"), f("f1", "username")}},
		{"saved": []any{f("f1", "password"), f("f3", "password")}},
		{"saved": []any{f("", "password")}},
		{"saved": []any{f(strings.Repeat("r", 65), "password")}},
		// v1's handle is gone: a leftover is a step no kind takes.
		{"fill": "f1", "sealed": "sec_a1:password", "label": "Password"},
		{"fill": "f1", "sealed": "sec_a1:password"},
	} {
		args := sealedAct(read)
		args["steps"] = []any{step}
		if _, sc := c.callSealed(g, browseAct, "op_bad_"+randomSuffix(), args, nil); code(sc) != CodeBadArguments {
			t.Errorf("%v: %v", step, sc)
		}
	}
	if len(c.sent()) != before {
		t.Fatalf("a refused sealed call reached the Chrome: %v", c.ops()[before:])
	}
}

// Invariant: the owner's card shows planque's signed block for the exact field the owner's phone then releases, and the run that read stays open for that one fill
// Category: authority
// Attack: the gateway (or anyone with the connection) describes one page and lets another be filled, or the block's fields don't name the read the extension will check
// Refused: the block is signed with planque's step key and names step 2 of the call's own run, the read the describe made, the field, the handle, the origin and the Chrome; the run isn't closed; the open is the call's step 1
func TestADescribeOpensTheCallsRunKeepsItAndSignsTheBlock(t *testing.T) {
	c, g, read := sealedRig(t)
	before := len(c.sent())
	block, sig := c.describe(t, g, "op_fill", read)
	if !stepkey.Verify(c.r.planque.PublicKey(), labelDescribe, block, sig) {
		t.Fatal("the block isn't signed with planque's step key")
	}
	steps := c.sent()[before:]
	if len(steps) != 1 || steps[0]["op"] != "open" || steps[0]["run"] != "op_fill" || steps[0]["id"] != "op_fill.1" {
		t.Fatalf("the describe's steps: %v", steps)
	}
	rf, _ := block["release_fields"].(map[string]any)
	want := map[string]any{"chrome_id": c.r.chrome, "op": "op_fill.2", "origin": "https://shop.example"}
	for k, v := range want {
		if rf[k] != v {
			t.Errorf("release_fields.%s = %v, want %v", k, rf[k], v)
		}
	}
	if rf["read_id"] == "" || rf["read_id"] == nil {
		t.Errorf("no read_id: %v", rf)
	}
	// Release v2's body without nonce and exp: the fields in the step's
	// order, each its field_ref and part, and nothing else.
	if got := mustJSONString(rf["fields"]); got != `[{"field_ref":"f3","part":"username"},{"field_ref":"f1","part":"password"}]` {
		t.Errorf("release_fields.fields = %s", got)
	}
	if len(rf) != 5 {
		t.Errorf("release_fields has keys beyond release v2's body: %v", rf)
	}
	if block["v"] != labelDescribe || labelDescribe != "planque/describe/v2" || block["tenant"] != tenant || block["op"] != "op_fill.2" || block["site"] != "shop.example" ||
		block["action_words"] != "Fill your saved username or email into “Email” and your saved password into “Password”" {
		t.Fatalf("block: %v", block)
	}
	// Nothing of the page's secrets is in it.
	if raw, _ := json.Marshal(block); strings.Contains(string(raw), "hunter2") {
		t.Fatalf("a field's value is in the block: %s", raw)
	}
	time.Sleep(50 * time.Millisecond)
	if ops := c.ops()[before:]; len(ops) != 1 {
		t.Fatalf("the kept run was closed: %v", ops)
	}
	// One describe per hold.
	if _, sc := c.callSealed(g, browseOpen, "op_fill:open2", map[string]any{"url": "https://shop.example/"}, describeHeader("op_fill", read)); code(sc) == "" {
		t.Fatalf("a second describe of the same fill: %v", sc)
	}
}

// A describe's open is only its own: KIFF's permit for "<operation>:open",
// on the read the taf named, of a field the handle's part fits.
func TestADescribeIsRefusedForAnotherOpReadOrField(t *testing.T) {
	c, g, read := sealedRig(t)
	if _, sc := c.callSealed(g, browseOpen, "op_x:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_y", read)); code(sc) != CodePermitInvalid {
		t.Errorf("another op: %v", sc)
	}
	if _, sc := c.callSealed(g, browseOpen, "op_r:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_r", "rd-other")); code(sc) != "page_changed" {
		t.Errorf("another read: %v", sc)
	}
	if _, sc := c.callSealed(g, browseOpen, "op_k:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_k", read, browser.SavedField{Ref: "f2", Part: "password"})); code(sc) != "secret_field" {
		t.Errorf("a password into a search field: %v", sc)
	}
	if _, sc := c.callSealed(g, browseOpen, "op_n:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_n", read, browser.SavedField{Ref: "f1", Part: "username"})); code(sc) != "secret_field" {
		t.Errorf("a username into a password field: %v", sc)
	}
	if _, sc := c.callSealed(g, browseOpen, "op_t:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_t", read, browser.SavedField{Ref: "f3", Part: "username"}, browser.SavedField{Ref: "f1", Part: "username"})); code(sc) != CodeBadArguments {
		t.Errorf("a describe naming one part twice: %v", sc)
	}
	if _, sc := c.callSealed(g, browseAct, "op_a:open", sealedAct(read), describeHeader("op_a", read)); code(sc) != CodeBadArguments {
		t.Errorf("a describe on browse_act: %v", sc)
	}
	// The open follows the plain rules: only a start page or a read link.
	if _, sc := c.callSealed(g, browseOpen, "op_u:open", map[string]any{"url": "https://shop.example/account?next=x"}, describeHeader("op_u", read)); code(sc) != CodeURLNotRead {
		t.Errorf("an address the taf wrote: %v", sc)
	}
	if n, _ := c.s.KV.Query(context.Background(), tenantPK(tenant), skSealedPrefix(c.r.chrome)); len(n) != 0 {
		t.Fatalf("a refused describe kept a run: %d", len(n))
	}
}

// Invariant: an allowed sealed fill sends step 2 of the kept run, on the read the owner saw, with the phone's release as it came, once; then the run closes
// Category: authority
// Attack: the taf re-sends its allowed sealed call to fill the sign-in a second time, or names another field, handle or read on the allowed call
// Refused: a second call finds no kept run and sends nothing; a call or release that doesn't fit the kept run is release_stale, sends nothing, and ends the run
func TestTheAllowedFillActsOnceOnTheKeptRead(t *testing.T) {
	c, g, read := sealedRig(t)
	block, _ := c.describe(t, g, "op_fill", read)
	rf := block["release_fields"].(map[string]any)
	before := len(c.sent())
	rel := c.release("op_fill", keptReadID(block), nil)
	out, sc := c.callSealed(g, browseAct, "op_fill", sealedAct(read), releaseHeader(rel))
	if code(sc) != "" || sc["steps_run"] != float64(1) {
		t.Fatalf("the fill: %s %v", out, sc)
	}
	waitFor(t, func() bool { return len(c.sent()) >= before+2 })
	act, closed := c.sent()[before], c.sent()[before+1]
	if act["id"] != "op_fill.2" || act["run"] != "op_fill" || act["op"] != "act" || act["read_id"] != rf["read_id"] {
		t.Fatalf("the act: %v", act)
	}
	a := act["act"].(map[string]any)
	if a["kind"] != "fill" || mustJSONString(a["fields"]) != `[{"part":"username","ref":"f3"},{"part":"password","ref":"f1"}]` || len(a) != 2 {
		t.Fatalf("the act's fill: %v", a)
	}
	if mustJSONString(act["release"]) != mustJSONString(rel) {
		t.Fatalf("the release wasn't relayed as the phone made it: %v", act["release"])
	}
	if closed["op"] != "close" || closed["id"] != "op_fill.3" {
		t.Fatalf("the run wasn't closed after: %v", closed)
	}
	after := len(c.sent())
	if _, sc := c.callSealed(g, browseAct, "op_fill_again", sealedAct(read), releaseHeader(c.release("op_fill_again", keptReadID(block), nil))); code(sc) != CodeReleaseMissing {
		t.Fatalf("a second fill: %v", sc)
	}
	if len(c.sent()) != after {
		t.Fatalf("a second fill reached the Chrome: %v", c.ops()[after:])
	}
}

// Every way the allowed call or its release doesn't fit the kept run fails
// closed: nothing is filled, and the run ends.
func TestASealedFillThatDoesntFitFailsClosed(t *testing.T) {
	type mk func(c *chromeRig, op, read, readID string) (map[string]any, http.Header)
	edit := func(f func(r map[string]any)) mk {
		return func(c *chromeRig, op, read, readID string) (map[string]any, http.Header) {
			return sealedAct(read), releaseHeader(c.release(op, readID, f))
		}
	}
	step := func(fields ...any) mk {
		return func(c *chromeRig, op, read, readID string) (map[string]any, http.Header) {
			a := sealedAct(read)
			a["steps"] = []any{map[string]any{"saved": fields}}
			return a, releaseHeader(c.release(op, readID, nil))
		}
	}
	fld := signedField
	cases := map[string]mk{
		"no release":      func(c *chromeRig, op, read, readID string) (map[string]any, http.Header) { return sealedAct(read), nil },
		"another Chrome":  edit(func(r map[string]any) { r["chrome_id"] = "chr_other" }),
		"another step":    edit(func(r map[string]any) { r["op"] = r["op"].(string)[:len(r["op"].(string))-1] + "1" }),
		"another origin":  edit(func(r map[string]any) { r["origin"] = "https://evil.example" }),
		"another read":    edit(func(r map[string]any) { r["read_id"] = "rd_other" }),
		"expired":         edit(func(r map[string]any) { r["exp"] = time.Now().Add(-time.Second).UnixMilli() }),
		"a v1 release":    edit(func(r map[string]any) { r["v"] = 1 }),
		"no v":            edit(func(r map[string]any) { delete(r, "v") }),
		"a key v2 hasn't": edit(func(r map[string]any) { r["sealed"] = "sec_a1:password" }),
		"fields reordered": edit(func(r map[string]any) {
			r["fields"], r["seals"] = []any{fld("f1", "password", 2), fld("f3", "username", 1)}, []any{testSeal(2), testSeal(1)}
		}),
		"a field dropped": edit(func(r map[string]any) { r["fields"], r["seals"] = []any{fld("f1", "password", 2)}, []any{testSeal(2)} }),
		"a part swapped":  edit(func(r map[string]any) { r["fields"] = []any{fld("f3", "password", 1), fld("f1", "username", 2)} }),
		// A seal made by whoever carried the release, from the Chrome's
		// public key alone, under the phone's signature and digests.
		"a seal not the phone's": edit(func(r map[string]any) { r["seals"] = []any{testSeal(1), testSeal(9)} }),
		"seals swapped":          edit(func(r map[string]any) { r["seals"] = []any{testSeal(2), testSeal(1)} }),
		"a field's digest gone":  edit(func(r map[string]any) { delete(r["fields"].([]any)[0].(map[string]any), "seal_sha256") }),
		"a digest padded": edit(func(r map[string]any) {
			f := r["fields"].([]any)[0].(map[string]any)
			f["seal_sha256"] = f["seal_sha256"].(string) + "="
		}),
		"one seal":                    edit(func(r map[string]any) { r["seals"] = []any{testSeal(1)} }),
		"three seals":                 edit(func(r map[string]any) { r["seals"] = []any{testSeal(1), testSeal(2), testSeal(3)} }),
		"a padded seal":               edit(func(r map[string]any) { r["seals"] = []any{testSeal(1) + "==", testSeal(2)} }),
		"a seal too long":             edit(func(r map[string]any) { r["seals"] = []any{testSeal(1) + "AAAA", testSeal(2)} }),
		"an empty seal":               edit(func(r map[string]any) { r["seals"] = []any{"", testSeal(2)} }),
		"another field":               step(map[string]any{"ref": "f3", "part": "username"}, map[string]any{"ref": "f2", "part": "password"}),
		"one field less":              step(map[string]any{"ref": "f1", "part": "password"}),
		"the step's fields reordered": step(map[string]any{"ref": "f1", "part": "password"}, map[string]any{"ref": "f3", "part": "username"}),
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			c, g, read := sealedRig(t)
			block, _ := c.describe(t, g, "op_fill", read)
			before := len(c.sent())
			args, h := mk(c, "op_fill", read, keptReadID(block))
			if _, sc := c.callSealed(g, browseAct, "op_fill", args, h); code(sc) != CodeReleaseStale && code(sc) != CodeReleaseMissing {
				t.Fatalf("%v", sc)
			}
			waitFor(t, func() bool { return len(c.sent()) > before })
			if ops := c.ops()[before:]; len(ops) != 1 || ops[0] != "close" {
				t.Fatalf("not filled and closed: %v", ops)
			}
			if items, _ := c.s.KV.Query(context.Background(), tenantPK(tenant), skSealedPrefix(c.r.chrome)); len(items) != 0 {
				t.Fatal("the kept run outlived a refused fill")
			}
		})
	}
}

// Another connection naming the same operation finds nothing: the kept run is
// the describing connection's.
func TestAKeptRunIsOnlyItsConnections(t *testing.T) {
	c, g, read := sealedRig(t)
	other := c.grantAs(t, "agt_other")
	block, _ := c.describe(t, g, "op_fill", read)
	before := len(c.sent())
	if _, sc := c.callSealed(other, browseAct, "op_fill", sealedAct(read), releaseHeader(c.release("op_fill", keptReadID(block), nil))); code(sc) != CodeReleaseMissing {
		t.Fatalf("another connection: %v", sc)
	}
	if len(c.sent()) != before {
		t.Fatalf("another connection's call reached the Chrome: %v", c.ops()[before:])
	}
}

// At most two sealed fills wait on one Chrome; one past its time is closed
// by the next sealed call, and its allowed call finds nothing.
func TestKeptRunsAreCappedAndEndWithTheirTime(t *testing.T) {
	c, g, read := sealedRig(t)
	block, _ := c.describe(t, g, "op_1", read)
	c.describe(t, g, "op_2", read)
	if _, sc := c.callSealed(g, browseOpen, "op_3:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_3", read)); code(sc) != CodeSealedBusy {
		t.Fatalf("a third: %v", sc)
	}
	// Both past their time, as their holds are.
	ctx := context.Background()
	items, _ := c.s.KV.Query(ctx, tenantPK(tenant), skSealedPrefix(c.r.chrome))
	for _, it := range items {
		var r sealedRun
		_ = json.Unmarshal(it.Doc, &r)
		r.Opened = r.Opened.Add(-sealedKept - time.Second)
		it.Doc, _ = json.Marshal(r)
		if err := c.s.KV.Put(ctx, it, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	before := len(c.sent())
	if _, sc := c.callSealed(g, browseAct, "op_1", sealedAct(read), releaseHeader(c.release("op_1", keptReadID(block), nil))); code(sc) != CodeReleaseMissing {
		t.Fatalf("a fill past its time: %v", sc)
	}
	waitFor(t, func() bool { return len(c.sent()) >= before+2 })
	for _, s := range c.sent()[before:] {
		if s["op"] != "close" {
			t.Fatalf("only closes: %v", c.ops()[before:])
		}
	}
	// The Chrome has room again.
	c.describe(t, g, "op_4", read)
}

// A describe is claimed before anything reaches the Chrome: one racing it for
// the same fill is refused there, and an allowed fill that finds only that
// unfinished claim fills nothing.
func TestARacingDescribeIsRefusedBeforeTheChromeIsAsked(t *testing.T) {
	c, g, read := sealedRig(t)
	ctx := context.Background()
	// Another describe of op_fill has claimed it, and hasn't opened the page yet.
	claim := sealedRun{Tenant: tenant, Grant: g.ID, Agent: g.Request.Agent, Op: "op_fill", Chrome: c.r.chrome, Opened: time.Now().UTC()}
	it := store.Item{PK: tenantPK(tenant), SK: skSealedRun(c.r.chrome, g.ID, "op_fill"), Ver: 1, TTL: time.Now().Add(time.Hour).Unix()}
	if err := putDoc(ctx, c.s.KV, it, claim, store.Cond{NotExists: true}); err != nil {
		t.Fatal(err)
	}
	before := len(c.sent())
	if _, sc := c.callSealed(g, browseOpen, "op_fill:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_fill", read)); code(sc) != CodeSealedBusy {
		t.Fatalf("a racing describe: %v", sc)
	}
	if _, sc := c.callSealed(g, browseAct, "op_fill", sealedAct(read), releaseHeader(c.release("op_fill", "rd_unfinished", nil))); code(sc) != CodeReleaseMissing {
		t.Fatalf("a fill on an unfinished claim: %v", sc)
	}
	time.Sleep(50 * time.Millisecond)
	for _, s := range c.sent()[before:] {
		if s["op"] != "close" {
			t.Fatalf("a step other than close reached the Chrome: %v", c.ops()[before:])
		}
	}
}

// A refused describe gives its claim back: the Chrome's room isn't held by a
// fill that was never described.
func TestARefusedDescribeKeepsNothing(t *testing.T) {
	c, g, read := sealedRig(t)
	if _, sc := c.callSealed(g, browseOpen, "op_k:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_k", read, browser.SavedField{Ref: "f2", Part: "password"})); code(sc) != "secret_field" {
		t.Fatalf("%v", sc)
	}
	if items, _ := c.s.KV.Query(context.Background(), tenantPK(tenant), skSealedPrefix(c.r.chrome)); len(items) != 0 {
		t.Fatalf("a refused describe kept its claim: %d", len(items))
	}
	// Its room is free for the next (an operation is answered once, so a new one).
	c.describe(t, g, "op_k2", read)
}

// claimRaceKV puts a competing claim for the same fill just before the first
// claim of a kept run: two describes that both found the fill unclaimed.
type claimRaceKV struct {
	store.KV
	raced bool
}

func (k *claimRaceKV) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if !k.raced && strings.HasPrefix(it.SK, "SEALEDRUN#") && c.NotExists {
		k.raced = true
		if err := k.KV.Put(ctx, it, store.Cond{NotExists: true}); err != nil {
			return err
		}
	}
	return k.KV.Put(ctx, it, c)
}

// Two describes of one fill, both past the "described already" read: only the
// first claim holds, and the second never asks the Chrome.
func TestTwoDescribesRacingForOneFillClaimItOnce(t *testing.T) {
	c, g, read := sealedRig(t)
	c.s.KV = &claimRaceKV{KV: c.s.KV}
	before := len(c.sent())
	if _, sc := c.callSealed(g, browseOpen, "op_fill:open", map[string]any{"url": "https://shop.example/"}, describeHeader("op_fill", read)); code(sc) != CodeSealedBusy {
		t.Fatalf("the describe that lost the race: %v", sc)
	}
	time.Sleep(50 * time.Millisecond)
	if len(c.sent()) != before {
		t.Fatalf("the losing describe reached the Chrome: %v", c.ops()[before:])
	}
}

// Invariant: a saved step runs only as the one step of a browse_act in the owner's Chrome
// Category: authority
// Attack: a taf sends a saved step through the hosted browser, or in another tool, where no phone release guards it
// Refused: sealed_off before any browser is asked: the hosted worker sees no step, and the Chrome no step
func TestASavedStepOffTheOwnersChromeIsRefusedBeforeAnyBrowser(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.SealedFill = true
	g := e.connect()
	sent := e.b.Sent()
	saved := []map[string]any{{"saved": []any{map[string]any{"ref": "pass", "part": "password"}}}}
	for _, tool := range []string{"browse_act", "browse_open"} {
		out, sc := e.call(g, tool, map[string]any{"url": fakes.ShopLogin, "read": e.b.ReadOf(fakes.ShopLogin), "steps": saved})
		if code(sc) != CodeSealedOff {
			t.Errorf("%s on the hosted browser: %s", tool, out)
		}
	}
	if e.b.Sent() != sent {
		t.Fatalf("a saved step reached the hosted worker: %d steps (was %d)", e.b.Sent(), sent)
	}
	c, cg, read := sealedRig(t)
	before := len(c.sent())
	open := map[string]any{"url": "https://shop.example/", "read": read, "steps": sealedAct(read)["steps"]}
	if _, sc := c.callSealed(cg, browseOpen, "op_open", open, nil); code(sc) != CodeSealedOff {
		t.Fatalf("a saved step in browse_open: %v", sc)
	}
	if len(c.sent()) != before {
		t.Fatalf("a saved step in browse_open reached the Chrome: %v", c.ops()[before:])
	}
}

// A release header past its bound is refused before it's parsed, by the
// bound itself; one just under it reads, and the fill goes on.
func TestAnOverlongReleaseHeaderIsRefusedUnread(t *testing.T) {
	// sized is the release with its sig padded to the longest header at or
	// under n characters (over: the shortest above n). base64url grows in
	// steps, so a header can't be every length.
	sized := func(c *chromeRig, readID string, n int, over bool) (http.Header, int) {
		var last http.Header
		lastLen := 0
		for pad := 0; pad < 2*n; pad++ {
			h := releaseHeader(c.release("op_fill", readID, func(r map[string]any) { r["sig"] = strings.Repeat("s", pad) }))
			l := len(h.Get(SealedReleaseHeader))
			if l > n {
				if over {
					return h, l
				}
				return last, lastLen
			}
			last, lastLen = h, l
		}
		t.Fatal("no release header near the bound")
		return nil, 0
	}
	for _, c := range []struct {
		name string
		n    int
		over bool
	}{{"just over the bound", maxSealedRelease, true}, {"at or just under the bound", maxSealedRelease, false}} {
		t.Run(c.name, func(t *testing.T) {
			rig, g, read := sealedRig(t)
			block, _ := rig.describe(t, g, "op_fill", read)
			h, l := sized(rig, keptReadID(block), c.n, c.over)
			if c.over != (l > maxSealedRelease) || l < maxSealedRelease-4 {
				t.Fatalf("the header is %d characters, not next to the bound %d", l, maxSealedRelease)
			}
			before := len(rig.sent())
			out, sc := rig.callSealed(g, browseAct, "op_fill", sealedAct(read), h)
			if c.over {
				if code(sc) != CodeBadArguments || !strings.Contains(out, "the release header is too long") {
					t.Fatalf("an overlong release wasn't refused by its bound: %s", out)
				}
				if len(rig.sent()) != before {
					t.Fatalf("an overlong release reached the Chrome: %v", rig.ops()[before:])
				}
				return
			}
			if code(sc) != "" {
				t.Fatalf("a release just under the bound didn't read: %s", out)
			}
		})
	}
}

// Invariant: planque carries a release's seals to the owner's Chrome and nowhere else: never in a log line, an error or a record it keeps
// Category: data
// Attack: a seal written into planque's logs, an answer or its store outlives the fill, for anyone who can read those
// Refused: the seals appear only in the step sent to the Chrome; the logs, every answer and every stored item have neither a seal's base64url nor its first 16 bytes in hex, on a fill that works and on one refused
func TestSealsAreCarriedOnlyToTheChrome(t *testing.T) {
	c, g, read := sealedRig(t)
	var logs logLines
	c.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	block, _ := c.describe(t, g, "op_fill", read)
	traces := func(seal string) []string {
		raw, _ := base64.RawURLEncoding.DecodeString(seal)
		return []string{seal, hex.EncodeToString(raw[:16]), base64.StdEncoding.EncodeToString(raw)[:40]}
	}
	var answers []string
	// A refused fill first (its release names another read), on a fill of its own.
	c.describe(t, g, "op_stale", read)
	out, _ := c.callSealed(g, browseAct, "op_stale", sealedAct(read), releaseHeader(c.release("op_stale", "rd_other", func(r map[string]any) {
		r["seals"] = []any{testSeal(7), testSeal(8)}
	})))
	answers = append(answers, out)
	rel := c.release("op_fill", keptReadID(block), nil)
	out, sc := c.callSealed(g, browseAct, "op_fill", sealedAct(read), releaseHeader(rel))
	if code(sc) != "" {
		t.Fatalf("the fill: %s", out)
	}
	answers = append(answers, out)
	waitFor(t, func() bool {
		return slices.ContainsFunc(c.sent(), func(s map[string]any) bool { return s["op"] == "act" })
	})
	sentTo := mustJSONString(c.sent())
	items, _ := c.s.KV.Query(context.Background(), tenantPK(tenant), "")
	var stored strings.Builder
	for _, it := range items {
		stored.Write(it.Doc)
	}
	for _, seal := range []string{testSeal(1), testSeal(2), testSeal(7), testSeal(8)} {
		for _, tr := range traces(seal) {
			if strings.Contains(logs.String(), tr) {
				t.Errorf("a seal is in planque's logs: %.24s…", tr)
			}
			if slices.ContainsFunc(answers, func(a string) bool { return strings.Contains(a, tr) }) {
				t.Errorf("a seal is in an answer: %.24s…", tr)
			}
			if strings.Contains(stored.String(), tr) {
				t.Errorf("a seal is in planque's store: %.24s…", tr)
			}
		}
	}
	// The fill's seals did reach the Chrome, in the step and nowhere else.
	if !strings.Contains(sentTo, testSeal(1)) || !strings.Contains(sentTo, testSeal(2)) {
		t.Fatal("the seals didn't reach the owner's Chrome")
	}
	if strings.Contains(sentTo, testSeal(7)) {
		t.Fatal("a refused release's seal reached the Chrome")
	}
}

// Every refusal the extension makes before typing anything comes back as
// not sent, with its code: never as an outcome nobody knows. A refusal after
// typing (sent_data) stays unknown, and so does a step whose form went and
// whose next page was stopped (sent_page_stopped), which says its form went.
func TestTheChromesRefusalsBeforeFillingAreNotSent(t *testing.T) {
	for _, c := range []struct {
		code    string
		unknown bool
	}{{"seal_invalid", false}, {"seal_origin", false}, {"sealed_field", false}, {"read_only", false}, {"release_missing", false}, {"sent_data", true}, {"sent_page_stopped", true}} {
		t.Run(c.code, func(t *testing.T) {
			rig, g, read := sealedRig(t)
			block, _ := rig.describe(t, g, "op_fill", read)
			answer := rig.answer
			rig.answer = func(step map[string]any) (bool, map[string]any, string) {
				if step["op"] == "act" {
					return false, nil, c.code
				}
				return answer(step)
			}
			out, sc := rig.callSealed(g, browseAct, "op_fill", sealedAct(read), releaseHeader(rig.release("op_fill", keptReadID(block), nil)))
			if c.unknown {
				if code(sc) != "" || !strings.Contains(out, "isn't known") {
					t.Fatalf("a refusal after typing: %s", out)
				}
				// A form that went, and only the page after it was stopped: said so.
				if went := strings.Contains(out, "the step's form went"); went != (c.code == "sent_page_stopped") {
					t.Fatalf("whether its form went: %s", out)
				}
				return
			}
			if code(sc) != c.code || sc["sent"] != false {
				t.Fatalf("a refusal before filling: %s %v", out, sc)
			}
		})
	}
}
