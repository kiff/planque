package planque

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
)

// putShot keeps an image for step on account t, of grant g in this rig's
// Chrome, taken at at, as an upload keeps it.
func (c *chromeRig) putShot(t *testing.T, account, step string, g *Grant, at time.Time, img []byte) {
	t.Helper()
	ctx := context.Background()
	sealed, err := c.s.Sealer.Seal(ctx, img, chromeShotBinding(account, step))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(img)
	shot := chromeShot{Step: step, Chrome: c.r.chrome, Grant: g.ID, Run: "run_" + step, SHA256: hex.EncodeToString(sum[:]), Bytes: len(img), At: at, Sealed: sealed}
	if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(account), SK: skChromeShot(step)}, shot, store.Cond{}); err != nil {
		t.Fatal(err)
	}
}

// headerRec keeps the headers of the last answer its client got.
type headerRec struct {
	base http.RoundTripper
	last http.Header
}

func (h *headerRec) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := h.base.RoundTrip(r)
	if err == nil {
		h.last = resp.Header
	}
	return resp, err
}

// picture reads one exported picture with token (none when "").
func (c *chromeRig) picture(account, step, token string) (int, map[string]any) {
	c.t.Helper()
	req, _ := http.NewRequest("GET", c.url+"/v1/accounts/"+account+"/export/pictures/"+step, nil)
	if token != "" {
		req.Header.Set(PictureTokenHeader, token)
	}
	client := c.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	raw, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

// The account's export, for whoever may export the account, carries what
// planque did for each connection (when, which tool, how it ended, never
// the arguments or the vendor's answer) and lists the kept pictures, with a
// token that reads exactly those, on this account, for 15 minutes.
func TestExportCarriesOperationsAndPictures(t *testing.T) {
	c := newChromeRig(t)
	c.s.ChromeScreenshots = true
	c.r.connect(t, "c1")
	g := c.grant(t, browseOpen, browseAct)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	c.s.Now = func() time.Time { return now }
	tick := 0
	c.phone.Now = func() time.Time { tick++; return now.Add(time.Duration(tick) * time.Second) }
	rec := &headerRec{base: http.DefaultTransport}
	if c.client != nil && c.client.Transport != nil {
		rec.base = c.client.Transport
	}
	c.client = &http.Client{Transport: rec}

	// Two operations: the newer one held an IBAN in its answer, and a hand-over.
	for _, op := range []struct {
		id string
		o  operation
	}{
		{"op_old", operation{Tool: browseOpen, ArgsHash: "a1", State: OpDone, StartedAt: now.Add(-2 * time.Hour), Result: json.RawMessage(`{"page":"old"}`)}},
		{"op_new", operation{Tool: browseAct, ArgsHash: "a2", State: OpDone, Decision: "allow", StartedAt: now.Add(-time.Hour),
			Result: json.RawMessage(`{"iban":"DE00SECRETANSWER"}`), Hand: &handOutcome{Outcome: "done", Site: "shop.example", At: now.Add(-50 * time.Minute)}}},
	} {
		if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(tenant), SK: skOp(g.ID, op.id)}, op.o, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	first, second := webp(1280, 4<<10), webp(640, 3<<10)
	c.putShot(t, tenant, "stp_one", g, now.Add(-3*time.Hour), first)
	c.putShot(t, tenant, "stp_two", g, now.Add(-time.Hour), second)
	c.putShot(t, tenant, "stp_stale", g, now.Add(-chromeShotKept-time.Hour), first)
	c.putShot(t, "acct_other", "stp_theirs", g, now.Add(-time.Hour), first)
	// One from a Chrome since unpaired: the owner's own read no longer shows it.
	c.putShot(t, tenant, "stp_unpaired", g, now.Add(-time.Hour), first)
	var gone chromeShot
	if _, err := getDoc(ctx, c.s.KV, tenantPK(tenant), skChromeShot("stp_unpaired"), &gone); err != nil {
		t.Fatal(err)
	}
	gone.Chrome = "chr_unpaired"
	if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(tenant), SK: skChromeShot("stp_unpaired")}, gone, store.Cond{}); err != nil {
		t.Fatal(err)
	}

	st, out := c.do("GET", "/v1/accounts/"+tenant+"/export", nil, c.phone, "")
	if st != 200 {
		t.Fatalf("the export: %d %v", st, out)
	}
	// It carries a live token: no cache keeps it.
	if cc := rec.last.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("the export's Cache-Control: %q", cc)
	}
	raw, _ := json.Marshal(out["operations"])
	if strings.Contains(string(raw), "SECRETANSWER") || strings.Contains(string(raw), "args") || strings.Contains(string(raw), "result") {
		t.Fatalf("an operation record carries the call or its answer: %s", raw)
	}
	var ops []exportOp
	_ = json.Unmarshal(raw, &ops)
	if len(ops) != 2 || ops[0].Op != "op_new" || ops[0].Grant != g.ID || ops[0].Tool != browseAct || ops[0].Decision != "allow" ||
		ops[0].Hand == nil || ops[0].Hand.Site != "shop.example" || ops[1].Op != "op_old" || out["operations_truncated"] != false {
		t.Fatalf("the operations, newest first: %s %v", raw, out["operations_truncated"])
	}
	raw, _ = json.Marshal(out["pictures"])
	var pics []exportPicture
	_ = json.Unmarshal(raw, &pics)
	if len(pics) != 2 || pics[0].Step != "stp_one" || pics[1].Step != "stp_two" || pics[1].Bytes != len(second) {
		t.Fatalf("the pictures, oldest first, none past 30 days, unpaired or another account's: %s", raw)
	}
	token, _ := out["picture_token"].(string)
	if token == "" || out["pictures_how_to_read"] != picturesHowToRead {
		t.Fatalf("no picture token: %v", out)
	}
	if until, _ := time.Parse(time.RFC3339, out["picture_token_until"].(string)); !until.Equal(now.Add(pictureTokenFor)) {
		t.Fatalf("the token's end: %v", out["picture_token_until"])
	}
	// Kept hashed: the token itself is in no record.
	items, _ := c.s.KV.Query(ctx, tenantPK(tenant), "EXPORTPICS#")
	if len(items) != 1 || strings.Contains(items[0].SK, token) || strings.Contains(string(items[0].Doc), token) {
		t.Fatalf("the kept token: %+v", items)
	}
	// Its record goes on its own a minute after the token's end.
	if items[0].TTL != now.Add(pictureTokenFor+time.Minute).Unix() {
		t.Fatalf("the token record's TTL: %d, want %d", items[0].TTL, now.Add(pictureTokenFor+time.Minute).Unix())
	}

	// With the token, each listed picture, as the owner's own read gives it.
	st, got := c.picture(tenant, "stp_two", token)
	if st != 200 || got["image"] != base64.RawURLEncoding.EncodeToString(second) || got["sha256"] != pics[1].SHA256 {
		t.Fatalf("a listed picture: %d %v", st, got)
	}
	if cc := rec.last.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("a picture's Cache-Control: %q", cc)
	}
	// Everything else is the same 404.
	c.putShot(t, tenant, "stp_later", g, now, first) // kept after the export: not in its list
	for name, try := range map[string][3]string{
		"no token":               {tenant, "stp_one", ""},
		"another token":          {tenant, "stp_one", base64.RawURLEncoding.EncodeToString(make([]byte, 32))},
		"a step it doesn't list": {tenant, "stp_later", token},
		"a stale step":           {tenant, "stp_stale", token},
		"another account's path": {"acct_other", "stp_theirs", token},
		"a token far too long":   {tenant, "stp_one", strings.Repeat("a", 200)},
	} {
		if st, _ := c.picture(try[0], try[1], try[2]); st != 404 {
			t.Errorf("%s: %d, want 404", name, st)
		}
	}
	// A person's own part mints none.
	if st, mine := c.do("GET", "/v1/accounts/"+tenant+"/export/mine", nil, c.phone, ""); st != 200 || mine["picture_token"] != nil || mine["pictures"] != nil || mine["operations"] != nil {
		t.Fatalf("export/mine: %d %v", st, mine)
	}
	// Screenshots switched off, a token minted before reads nothing.
	c.s.ChromeScreenshots = false
	if st, _ := c.picture(tenant, "stp_one", token); st != 404 {
		t.Errorf("screenshots off: %d, want 404", st)
	}
	c.s.ChromeScreenshots = true
	// Its 15 minutes over, the token reads nothing.
	now = now.Add(pictureTokenFor)
	if st, _ := c.picture(tenant, "stp_one", token); st != 404 {
		t.Errorf("at its end: %d, want 404", st)
	}
	// With screenshots off, the export lists none and mints no token.
	c.s.ChromeScreenshots = false
	if st, out := c.do("GET", "/v1/accounts/"+tenant+"/export", nil, c.phone, ""); st != 200 || out["picture_token"] != nil || len(out["pictures"].([]any)) != 0 {
		t.Fatalf("screenshots off: %d %v", st, out)
	}
}

// A picture token ends with the account: its erasure deletes the token with
// the rest of the account's records.
func TestPictureTokenEndsWithTheAccount(t *testing.T) {
	c := newChromeRig(t)
	c.s.ChromeScreenshots = true
	c.r.connect(t, "c1")
	g := c.grant(t, browseOpen, browseAct)
	c.putShot(t, tenant, "stp_one", g, time.Now().UTC(), webp(640, 2<<10))
	st, out := c.do("GET", "/v1/accounts/"+tenant+"/export", nil, c.phone, "")
	token, _ := out["picture_token"].(string)
	if st != 200 || token == "" {
		t.Fatalf("the export: %d %v", st, out)
	}
	if _, _, err := c.s.eraseAll(context.Background(), tenant, Enrolment{}, "test"); err != nil {
		t.Fatal(err)
	}
	if items, _ := c.s.KV.Query(context.Background(), tenantPK(tenant), "EXPORTPICS#"); len(items) != 0 {
		t.Fatalf("the token outlived the account: %+v", items)
	}
}

// Past its caps, the export carries the newest operations and pictures and
// says it was cut; the token reads only the pictures it lists.
func TestExportSaysWhenItWasCut(t *testing.T) {
	ops, pics := exportOpsMax, exportPicturesMax
	exportOpsMax, exportPicturesMax = 1, 1
	t.Cleanup(func() { exportOpsMax, exportPicturesMax = ops, pics })
	c := newChromeRig(t)
	c.s.ChromeScreenshots = true
	c.r.connect(t, "c1")
	g := c.grant(t, browseOpen, browseAct)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	for i, id := range []string{"op_old", "op_new"} {
		o := operation{Tool: browseOpen, State: OpDone, StartedAt: now.Add(time.Duration(i-2) * time.Hour)}
		if err := putDoc(ctx, c.s.KV, store.Item{PK: tenantPK(tenant), SK: skOp(g.ID, id)}, o, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	c.putShot(t, tenant, "stp_old", g, now.Add(-2*time.Hour), webp(640, 2<<10))
	c.putShot(t, tenant, "stp_new", g, now.Add(-time.Hour), webp(640, 2<<10))
	st, out := c.do("GET", "/v1/accounts/"+tenant+"/export", nil, c.phone, "")
	if st != 200 || out["operations_truncated"] != true || out["pictures_truncated"] != true {
		t.Fatalf("the export past its caps: %d %v %v", st, out["operations_truncated"], out["pictures_truncated"])
	}
	raw, _ := json.Marshal(out["operations"])
	var gotOps []exportOp
	_ = json.Unmarshal(raw, &gotOps)
	raw, _ = json.Marshal(out["pictures"])
	var gotPics []exportPicture
	_ = json.Unmarshal(raw, &gotPics)
	if len(gotOps) != 1 || gotOps[0].Op != "op_new" || len(gotPics) != 1 || gotPics[0].Step != "stp_new" {
		t.Fatalf("not the newest: %+v %+v", gotOps, gotPics)
	}
	token, _ := out["picture_token"].(string)
	if st, _ := c.picture(tenant, "stp_new", token); st != 200 {
		t.Fatalf("the listed picture: %d", st)
	}
	if st, _ := c.picture(tenant, "stp_old", token); st != 404 {
		t.Fatalf("a picture cut from the list: %d, want 404", st)
	}
}
