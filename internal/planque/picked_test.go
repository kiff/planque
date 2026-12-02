package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/appcredentials"
	"github.com/kiff/planque/internal/profile"
	"github.com/kiff/planque/internal/store"
)

// Synthetic spreadsheet ids, shaped as Google's are.
const (
	sheetOne   = "1sheetONEaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sheetTwo   = "1sheetTWObbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	sheetOther = "1sheetOTHERccccccccccccccccccccccccccccccccc"
)

// sheets is the shipped Google Sheets app in an in-process planque, with a
// fake Google: its token endpoint, its revocation, and the Sheets API, which
// reads a spreadsheet's title for the ids in titles and answers 404 for
// any other (a file the token can't open). sent is every Sheets request.
type sheets struct {
	*env
	mu      sync.Mutex
	titles  map[string]string
	sent    []string
	revoked int
	// titleReads is how many of sent the last connect's pick made.
	titleReads int
}

func newSheets(t *testing.T) *sheets {
	t.Helper()
	e := newInProcessEnv(t)
	e.enrol()
	ctx := context.Background()
	e.s.Applications = shippedApps(t)
	e.s.Picker = PickerConfig{APIKey: "picker-key", AppID: "123456789012"}
	e.s.PickedFiles = true
	credentials := &appcredentials.Sealed{KV: e.kv, Sealer: e.s.Sealer}
	if err := credentials.Put(ctx, "googlesheets", appcredentials.Credentials{ClientID: "demo-client", Secret: "demo-secret"}); err != nil {
		t.Fatal(err)
	}
	e.s.ApplicationCredentials = credentials
	raw, _ := os.ReadFile("../../deploy/catalog.json")
	var err error
	if e.s.CatalogEntries, err = DecodeCatalog(raw, e.s.Applications); err != nil {
		t.Fatal(err)
	}
	sh := &sheets{env: e, titles: map[string]string{sheetOne: "Orders 2026", sheetTwo: "Stock\u202e gnirts", sheetOther: "Payroll"}}
	transport := applicationTransport(func(r *http.Request) (*http.Response, error) {
		sh.mu.Lock()
		defer sh.mu.Unlock()
		status, body := 200, `{}`
		switch {
		case r.URL.Host == "oauth2.googleapis.com" && r.URL.Path == "/revoke":
			sh.revoked++
		case r.URL.Host == "oauth2.googleapis.com":
			body = `{"access_token":"a","refresh_token":"r","token_type":"Bearer","expires_in":3600,"scope":"https://www.googleapis.com/auth/drive.file"}`
		case r.URL.Host == "sheets.googleapis.com":
			var b []byte
			if r.Body != nil {
				b, _ = io.ReadAll(r.Body)
			}
			sh.sent = append(sh.sent, r.Method+" "+r.URL.String()+" "+string(b))
			id, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v4/spreadsheets/"), "/")
			title, ok := sh.titles[id]
			switch {
			case !ok:
				status, body = 404, `{"error":{"code":404,"status":"NOT_FOUND"}}`
			case rest == "" && r.URL.Query().Get("fields") == "properties.title":
				t, _ := json.Marshal(title)
				body = `{"properties":{"title":` + string(t) + `}}`
			default:
				body = `{"updates":{}}`
			}
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	base := e.client.Transport
	e.client.Transport = applicationTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "kiff.example" || r.URL.Path != "/v1/profiles" {
			return base.RoundTrip(r)
		}
		var in struct {
			Profile json.RawMessage `json:"profile"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		hash, _ := profile.Digest(in.Profile)
		return profileResponse(200, `{"revision":1,"profile_sha256":"`+hash+`","words_sha256":"`+strings.Repeat("a", 64)+`"}`), nil
	})
	e.s.OAuth.HTTP = &http.Client{Transport: transport}
	e.s.REST.HTTP = &http.Client{Transport: transport}
	return sh
}

// signIn asks for a Sheets grant, approves it on the phone and signs in at
// Google: it returns the grant's id and the redirect's answer, which for an
// app that reaches only picked files is the picker page with its key.
func (sh *sheets) signIn() (id string, resp *http.Response) {
	t := sh.t
	t.Helper()
	st, out := sh.do("POST", "/v1/accounts/"+tenant+"/catalog/googlesheets@1/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("grant: %d %v", st, out)
	}
	id = out["grant"].(map[string]any)["id"].(string)
	gr, _ := sh.s.loadGrant(context.Background(), tenant, id)
	hash, _ := profile.Digest(gr.Request.Profile)
	st, approved := sh.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]any{"digest": gr.Digest, "kiff_profile": ProfileDigests{ProfileSHA256: hash, WordsSHA256: strings.Repeat("a", 64)}}, sh.phone, "")
	if st != 200 {
		t.Fatalf("approve: %d %v", st, approved)
	}
	authURL, _ := url.Parse(approved["sign_in_url"].(string))
	resp = sh.noFollow(sh.url + "/oauth/callback?state=" + url.QueryEscape(authURL.Query().Get("state")) + "&code=demo-code")
	return id, resp
}

// noFollow is a GET whose redirect is answered, never followed.
func (sh *sheets) noFollow(link string) *http.Response {
	c := *sh.client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Get(link)
	if err != nil {
		sh.t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

// pickKey is the key in a picker page link's fragment.
func pickKey(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil || u.Path != "/oauth/pick" || u.RawQuery != "" {
		t.Fatalf("not the picker page: %q", link)
	}
	f, _ := url.ParseQuery(u.Fragment)
	if f.Get("k") == "" {
		t.Fatalf("no key in the fragment: %q", link)
	}
	return f.Get("k")
}

// page posts to one of the picker page's routes, as the page does: no
// signature, no cookie, the key in the body.
func (sh *sheets) page(path string, body any) (int, pickAnswer) {
	sh.t.Helper()
	b, _ := json.Marshal(body)
	resp, err := sh.client.Post(sh.url+path, "application/json", bytes.NewReader(b))
	if err != nil {
		sh.t.Fatal(err)
	}
	defer resp.Body.Close()
	var a pickAnswer
	_ = json.NewDecoder(resp.Body).Decode(&a)
	return resp.StatusCode, a
}

// confirmCode is the confirm code in the page's link back to the app.
func confirmCode(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil || u.Host != "app.example" || u.Query().Get("confirm") == "" {
		t.Fatalf("not the app's link with a code: %q", link)
	}
	return u.Query().Get("confirm")
}

// connect runs a whole Sheets connection with ids picked, and returns the grant id.
func (sh *sheets) connect(ids ...string) string {
	t := sh.t
	t.Helper()
	id, resp := sh.signIn()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("callback: %d", resp.StatusCode)
	}
	key := pickKey(t, resp.Header.Get("Location"))
	st, a := sh.page("/oauth/pick", pickAsk{Key: key, IDs: ids})
	if st != 200 || a.Link == "" {
		t.Fatalf("pick: %d %+v", st, a)
	}
	if st, out := sh.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/confirm", map[string]any{"confirm": confirmCode(t, a.Link), "picked": ids}, sh.phone, ""); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	sh.titleReads = sh.sentCount()
	sh.kiff.Cards["k_taf"]["google_sheets_read_range"] = 0
	sh.kiff.Cards["k_taf"]["google_sheets_add_row"] = 0
	return id
}

// read calls the read tool on a spreadsheet, as the taf does through KIFF.
func (sh *sheets) read(sheet string) string {
	sh.t.Helper()
	res, err := sh.kiff.Call(context.Background(), "k_taf", "google_sheets_read_range", map[string]any{"spreadsheetId": sheet, "range": "Sheet1!A1:B2"})
	if err != nil {
		sh.t.Fatal(err)
	}
	return mustJSONString(res)
}

func (sh *sheets) sentCount() int {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return len(sh.sent)
}

// A Sheets sign-in reaches only what the owner picked. Google's callback
// sends the owner to the picker page, never back to the app: nothing can be
// confirmed until files are picked. The page sends the ids; planque opens
// each with the grant's own token and keeps Google's title for it, never
// the page's. The phone's confirm signs exactly those ids, and from then on
// a call on a picked sheet is sent, and one on any other sheet isn't, before
// anything reaches Google.
func TestASheetsSignInReachesOnlyThePickedSheets(t *testing.T) {
	sh := newSheets(t)
	id, resp := sh.signIn()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("callback: %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); strings.Contains(loc, "app.example") || strings.Contains(loc, "confirm") {
		t.Fatalf("the callback went back to the app before a pick: %q", loc)
	}
	key := pickKey(t, resp.Header.Get("Location"))
	g, _ := sh.s.loadGrant(context.Background(), tenant, id)
	if g.Status != StatusSignedIn || g.ConfirmHash != "" || g.Picking == nil || g.Picking.KeyHash != tokenHash(key) {
		t.Fatalf("waiting for a pick: status %s, confirm %q, picking %+v", g.Status, g.ConfirmHash, g.Picking)
	}
	if strings.Contains(string(mustJSON(g)), key) {
		t.Fatal("the grant keeps the pick's key, not its hash")
	}

	// The page reads its picker's settings with the key.
	st, c := sh.page("/oauth/pick/config", pickAsk{Key: key})
	if st != 200 || c.ClientID != "demo-client" || c.Scope != "https://www.googleapis.com/auth/drive.file" ||
		len(c.MimeTypes) != 1 || c.MimeTypes[0] != "application/vnd.google-apps.spreadsheet" || c.Max != 20 || c.Link != "" {
		t.Fatalf("config: %d %+v", st, c)
	}

	st, a := sh.page("/oauth/pick", pickAsk{Key: key, IDs: []string{sheetOne, sheetTwo}})
	if st != 200 {
		t.Fatalf("pick: %d %+v", st, a)
	}
	code := confirmCode(t, a.Link)
	// The titles are Google's, made safe to show: the direction mark is gone.
	_, v := sh.do("GET", "/v1/accounts/"+tenant+"/grants/"+id, nil, nil, "k_setup")
	files := v["picking"].(map[string]any)["files"].([]any)
	if len(files) != 2 || files[0].(map[string]any)["title"] != "Orders 2026" || files[1].(map[string]any)["title"] != "Stock gnirts" {
		t.Fatalf("picking: %v", v["picking"])
	}
	// The key is spent: its way to the grant is gone, and the grant no longer names it.
	if st, _ := sh.page("/oauth/pick", pickAsk{Key: key, IDs: []string{sheetOther}}); st != 404 {
		t.Fatalf("a spent key picked again: %d", st)
	}
	if _, ok, _ := sh.kv.Get(context.Background(), pkPick(tokenHash(key)), "-"); ok {
		t.Fatal("the spent key's way to the grant is kept")
	}

	path := "/v1/accounts/" + tenant + "/grants/" + id + "/confirm"
	for why, ids := range map[string][]string{
		"no files signed":       nil,
		"one of the two":        {sheetOne},
		"another file":          {sheetOne, sheetOther},
		"a file signed twice":   {sheetOne, sheetOne},
		"a file more than both": {sheetOne, sheetTwo, sheetOther},
	} {
		if st, out := sh.do("POST", path, map[string]any{"confirm": code, "picked": ids}, sh.phone, ""); st != http.StatusConflict {
			t.Fatalf("%s: confirmed: %d %v", why, st, out)
		}
	}
	if st, out := sh.do("POST", path, map[string]any{"confirm": code, "picked": []string{sheetTwo, sheetOne}}, sh.phone, ""); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	g, _ = sh.s.loadGrant(context.Background(), tenant, id)
	if g.Status != StatusConnected || len(g.Picked) != 2 || g.Picking != nil {
		t.Fatalf("connected with the picks: %s %+v %+v", g.Status, g.Picked, g.Picking)
	}
	sh.kiff.Cards["k_taf"]["google_sheets_read_range"] = 0

	before := sh.sentCount()
	if got := sh.read(sheetOne); strings.Contains(got, "Refused") {
		t.Fatalf("a picked sheet refused: %s", got)
	}
	if sh.sentCount() != before+1 {
		t.Fatal("the picked sheet's read didn't reach Google")
	}
	for _, other := range []string{sheetOther, "../" + sheetOne, sheetOne + "/values/x", ""} {
		if got := sh.read(other); !strings.Contains(got, "Nothing was sent") {
			t.Fatalf("%q not refused: %s", other, got)
		}
	}
	if sh.sentCount() != before+1 {
		t.Fatal("a refused call reached Google")
	}
}

// What the page sends is checked, and nothing of a bad pick is kept: no
// file, too many, an id that isn't one, a file twice, or a file Google
// won't open for this connection's token. The key still works after a
// refusal, so the owner picks again; a key planque never gave, lapsed, or
// another grant's opens nothing.
func TestAPickIsCheckedAndKeptOnlyWhole(t *testing.T) {
	sh := newSheets(t)
	id, resp := sh.signIn()
	key := pickKey(t, resp.Header.Get("Location"))
	many := make([]string, 21)
	for i := range many {
		many[i] = strings.Repeat("x", 20) + string(rune('a'+i))
	}
	for why, c := range map[string]struct {
		ids  []string
		want int
	}{
		"no file":          {nil, 400},
		"too many":         {many, 400},
		"not an id":        {[]string{"../../drive/v3/files"}, 400},
		"too short":        {[]string{"abc"}, 400},
		"twice":            {[]string{sheetOne, sheetOne}, 400},
		"one Google won't": {[]string{sheetOne, "1sheetNOTPICKEDdddddddddddddddddddddddddd"}, 502},
	} {
		st, a := sh.page("/oauth/pick", pickAsk{Key: key, IDs: c.ids})
		if st != c.want || !a.Again || a.Link != "" {
			t.Fatalf("%s: %d %+v", why, st, a)
		}
		g, _ := sh.s.loadGrant(context.Background(), tenant, id)
		if len(g.Picking.Files) != 0 || g.ConfirmHash != "" || len(g.Picked) != 0 {
			t.Fatalf("%s: something was kept: %+v", why, g.Picking)
		}
	}
	for why, k := range map[string]string{"unknown": "nope", "empty": "", "long": strings.Repeat("k", 300)} {
		if st, a := sh.page("/oauth/pick", pickAsk{Key: k, IDs: []string{sheetOne}}); st != 404 || a.Link != "" {
			t.Fatalf("%s key: %d %+v", why, st, a)
		}
		if st, c := sh.page("/oauth/pick/config", pickAsk{Key: k}); st != 404 || c.ClientID != "" {
			t.Fatalf("%s key opened the config: %d %+v", why, st, c)
		}
	}
	// After a refusal the same key picks.
	if st, a := sh.page("/oauth/pick", pickAsk{Key: key, IDs: []string{sheetOne}}); st != 200 || a.Link == "" {
		t.Fatalf("pick after refusals: %d %+v", st, a)
	}

	// A lapsed pick opens nothing.
	_, resp = sh.signIn()
	lapsed := pickKey(t, resp.Header.Get("Location"))
	sh.s.Now = func() time.Time { return time.Now().Add(signInTTL + time.Minute) }
	if st, _ := sh.page("/oauth/pick", pickAsk{Key: lapsed, IDs: []string{sheetOne}}); st != 404 {
		t.Fatalf("a lapsed pick: %d", st)
	}
}

// With no picker set up, a Sheets sign-in can't be narrowed to picked files:
// it's refused, the token Google gave is revoked, and nothing is kept.
func TestWithoutAPickerASheetsSignInIsRefusedAndItsTokenRevoked(t *testing.T) {
	sh := newSheets(t)
	sh.s.Picker = PickerConfig{}
	id, resp := sh.signIn()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Location") != "" {
		t.Fatalf("callback: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	g, _ := sh.s.loadGrant(context.Background(), tenant, id)
	if g.Status != StatusFailed || g.Picking != nil {
		t.Fatalf("grant: %s %+v", g.Status, g.Picking)
	}
	if _, _, err := sh.s.openToken(context.Background(), g); !errors.Is(err, errNotFound) {
		t.Fatalf("the token was kept: %v", err)
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.revoked == 0 {
		t.Fatal("Google's token wasn't revoked")
	}
}

// Changing a connected grant's picked sheets takes the owner's device twice:
// to open the picker, and to sign the files it sent. Until the second, the
// grant's sheets are the old ones.
func TestChangingThePickedSheetsTakesTheOwnersSignature(t *testing.T) {
	sh := newSheets(t)
	id := sh.connect(sheetOne)
	path := "/v1/accounts/" + tenant + "/grants/" + id
	if st, _ := sh.do("POST", path+"/picking", map[string]any{}, nil, "k_taf"); st == 200 {
		t.Fatal("a taf's key opened the picker")
	}
	st, out := sh.do("POST", path+"/picking", map[string]any{}, sh.phone, "")
	if st != 200 {
		t.Fatalf("picking: %d %v", st, out)
	}
	key := pickKey(t, out["pick_url"].(string))
	if st, a := sh.page("/oauth/pick", pickAsk{Key: key, IDs: []string{sheetTwo}}); st != 200 || a.Link != "" {
		t.Fatalf("pick: %d %+v", st, a)
	}
	// Picked, not signed: the old sheet still, the new one not yet.
	if got := sh.read(sheetTwo); !strings.Contains(got, "Nothing was sent") {
		t.Fatalf("the new sheet worked before it was signed: %s", got)
	}
	if got := sh.read(sheetOne); strings.Contains(got, "Refused") {
		t.Fatalf("the old sheet stopped before the change was signed: %s", got)
	}
	if st, _ := sh.do("POST", path+"/picked", map[string]any{"picked": []string{sheetOther}}, sh.phone, ""); st != http.StatusConflict {
		t.Fatalf("signed files that weren't picked: %d", st)
	}
	if st, out := sh.do("POST", path+"/picked", map[string]any{"picked": []string{sheetTwo}}, sh.phone, ""); st != 200 {
		t.Fatalf("picked: %d %v", st, out)
	}
	if got := sh.read(sheetTwo); strings.Contains(got, "Refused") {
		t.Fatalf("the new sheet refused: %s", got)
	}
	if got := sh.read(sheetOne); !strings.Contains(got, "Nothing was sent") {
		t.Fatalf("the old sheet still worked: %s", got)
	}
	// Signed once: nothing waits.
	if st, _ := sh.do("POST", path+"/picked", map[string]any{"picked": []string{sheetTwo}}, sh.phone, ""); st != http.StatusConflict {
		t.Fatalf("signed twice: %d", st)
	}
}

// Titles are one short line, with no control or direction characters.
func TestAPickedTitleIsMadeSafeToShow(t *testing.T) {
	for in, want := range map[string]string{
		"Orders 2026":             "Orders 2026",
		"a\nb\tc":                 "a b c",
		"\u202eevil\u2066x\u200b": "evilx",
		"  spaced   out  ":        "spaced out",
		"\x00\x07":                "",
		strings.Repeat("é", 250):  strings.Repeat("é", 200),
	} {
		if got := pickedTitle(in); got != want {
			t.Errorf("pickedTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

// A grant approved before its app reached only picked files reads the
// definition frozen in its approval: it has no pick to hold its calls to,
// and works as it did, until the owner connects anew.
func TestAGrantApprovedBeforePickedFilesWorksAsItDid(t *testing.T) {
	sh := newSheets(t)
	id := sh.connect(sheetOne)
	ctx := context.Background()
	g, _ := sh.s.loadGrant(ctx, tenant, id)
	g.Request.Application.Definition.Picked, g.Picked = nil, nil
	if err := sh.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	if got := sh.read(sheetOther); strings.Contains(got, "Refused") {
		t.Fatalf("a grant from before picked files refused: %s", got)
	}
}

// A change's files are signed only while the change is open: once its time
// is up, signing them is refused and the grant's files stay as they were.
func TestAChangeSignedAfterItsTimeIsRefused(t *testing.T) {
	sh := newSheets(t)
	id := sh.connect(sheetOne)
	ctx := context.Background()
	path := "/v1/accounts/" + tenant + "/grants/" + id
	st, out := sh.do("POST", path+"/picking", map[string]any{}, sh.phone, "")
	if st != 200 {
		t.Fatalf("picking: %d %v", st, out)
	}
	if st, a := sh.page("/oauth/pick", pickAsk{Key: pickKey(t, out["pick_url"].(string)), IDs: []string{sheetTwo}}); st != 200 {
		t.Fatalf("pick: %d %+v", st, a)
	}
	// The change's time runs out after the page sent its files, before the
	// device signs them.
	g, _ := sh.s.loadGrant(ctx, tenant, id)
	if g.Picking == nil || len(g.Picking.Files) != 1 || g.Picking.By.After(time.Now().Add(pickChangeTTL)) {
		t.Fatalf("waiting: %+v", g.Picking)
	}
	g.Picking.By = time.Now().Add(-time.Minute)
	if err := sh.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	if st, out := sh.do("POST", path+"/picked", map[string]any{"picked": []string{sheetTwo}}, sh.phone, ""); st != http.StatusConflict {
		t.Fatalf("a lapsed change was signed: %d %v", st, out)
	}
	g, _ = sh.s.loadGrant(ctx, tenant, id)
	if len(g.Picked) != 1 || g.Picked[0].ID != sheetOne {
		t.Fatalf("the grant's files changed: %+v", g.Picked)
	}
	if got := sh.read(sheetTwo); !strings.Contains(got, "Nothing was sent") {
		t.Fatalf("the lapsed change's sheet worked: %s", got)
	}
}

// Approving again while a Sheets sign-in waits for its pick resumes
// nothing, even when the words signed name the account: no confirm code
// reaches the device before files are picked. The sign-in is revoked and a
// new link given, and the old pick's key opens nothing.
func TestApprovingAgainBeforeThePickHandsNoCode(t *testing.T) {
	sh := newSheets(t)
	id, resp := sh.signIn()
	key := pickKey(t, resp.Header.Get("Location"))
	ctx := context.Background()
	g, _ := sh.s.loadGrant(ctx, tenant, id)
	if g.Status != StatusSignedIn || g.Picking == nil || len(g.Picking.Files) != 0 {
		t.Fatalf("waiting for a pick: %s %+v", g.Status, g.Picking)
	}
	// The words name the account the sign-in is in, as for a sign-in whose
	// way back to the app was lost: the one case approving again resumes.
	if g.Account == "" {
		g.Account = "owner@example.com"
	}
	named := namesAccount(g, "en")
	if named == "" {
		t.Fatal("no words name the account")
	}
	if g.Text != named {
		g.AskedText, g.AskedTexts = g.Text, g.Texts
		g.Text, g.Texts = named, map[string]string{"en": named}
	}
	if err := sh.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	digest, _ := g.digestIn("en")
	hash, _ := profile.Digest(g.Request.Profile)
	revoked := func() int { sh.mu.Lock(); defer sh.mu.Unlock(); return sh.revoked }
	before := revoked()
	st, out := sh.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]any{"digest": digest, "kiff_profile": ProfileDigests{ProfileSHA256: hash, WordsSHA256: strings.Repeat("a", 64)}}, sh.phone, "")
	if st != 200 || out["confirm"] != nil || out["sign_in_url"] == nil {
		t.Fatalf("approved again before the pick: %d %v", st, out)
	}
	g, _ = sh.s.loadGrant(ctx, tenant, id)
	if g.ConfirmHash != "" || g.Picking != nil || g.Status == StatusSignedIn {
		t.Fatalf("the sign-in was kept: %s, confirm %q, picking %+v", g.Status, g.ConfirmHash, g.Picking)
	}
	if revoked() <= before {
		t.Fatal("the unconfirmed sign-in's token wasn't revoked")
	}
	if st, a := sh.page("/oauth/pick", pickAsk{Key: key, IDs: []string{sheetOne}}); st != 404 || a.Link != "" {
		t.Fatalf("the old pick's key still picked: %d %+v", st, a)
	}
}

// A pick's key opens one pick: sent again, it's refused and the grant stays
// as the first left it. Sent twice at once, only the send that spent it keeps
// its files.
func TestAPickKeyIsSpentOnce(t *testing.T) {
	sh := newSheets(t)
	id, resp := sh.signIn()
	key := pickKey(t, resp.Header.Get("Location"))
	ctx := context.Background()
	if st, a := sh.page("/oauth/pick", pickAsk{Key: key, IDs: []string{sheetOne}}); st != 200 || a.Link == "" {
		t.Fatalf("pick: %d %+v", st, a)
	}
	first, _ := sh.s.loadGrant(ctx, tenant, id)
	if st, a := sh.page("/oauth/pick", pickAsk{Key: key, IDs: []string{sheetTwo}}); st != 404 || a.Link != "" {
		t.Fatalf("the key picked twice: %d %+v", st, a)
	}
	again, _ := sh.s.loadGrant(ctx, tenant, id)
	if again.ConfirmHash != first.ConfirmHash || len(again.Picking.Files) != 1 || again.Picking.Files[0].ID != sheetOne {
		t.Fatalf("the second send changed the grant: %+v", again.Picking)
	}

	// Twice at once: both pass the first checks, and the other send spends
	// the key between them and this one's own spend. This one keeps nothing.
	id, resp = sh.signIn()
	key = pickKey(t, resp.Header.Get("Location"))
	sh.s.KV = spentFirst{KV: sh.s.KV}
	if st, a := sh.page("/oauth/pick", pickAsk{Key: key, IDs: []string{sheetOne}}); st != 404 || a.Link != "" {
		t.Fatalf("a key spent by another send picked: %d %+v", st, a)
	}
	g, _ := sh.s.loadGrant(ctx, tenant, id)
	if g.ConfirmHash != "" || g.Picking == nil || len(g.Picking.Files) != 0 {
		t.Fatalf("a key spent by another send changed the grant: confirm %q, %+v", g.ConfirmHash, g.Picking)
	}
}

// spentFirst is a store where another request spends a pick's key just
// before this one does: its delete finds the key already gone.
type spentFirst struct{ store.KV }

func (k spentFirst) Delete(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	it, ok, err := k.KV.Delete(ctx, pk, sk)
	if strings.HasPrefix(pk, "PICK#") {
		return it, false, err
	}
	return it, ok, err
}

// A new pick replaces the one under way: the earlier key opens nothing, even
// if its way to the grant were somehow still kept.
func TestAnEarlierPickKeyOpensNothing(t *testing.T) {
	sh := newSheets(t)
	id := sh.connect(sheetOne)
	ctx := context.Background()
	path := "/v1/accounts/" + tenant + "/grants/" + id
	keys := []string{}
	for i := 0; i < 2; i++ {
		st, out := sh.do("POST", path+"/picking", map[string]any{}, sh.phone, "")
		if st != 200 {
			t.Fatalf("picking %d: %d %v", i, st, out)
		}
		keys = append(keys, pickKey(t, out["pick_url"].(string)))
		time.Sleep(1100 * time.Millisecond) // past the replay window for the same body
	}
	if st, a := sh.page("/oauth/pick", pickAsk{Key: keys[0], IDs: []string{sheetTwo}}); st != 404 {
		t.Fatalf("the earlier key picked: %d %+v", st, a)
	}
	if st, c := sh.page("/oauth/pick/config", pickAsk{Key: keys[0]}); st != 404 || c.ClientID != "" {
		t.Fatalf("the earlier key opened the config: %d %+v", st, c)
	}
	// Its way to the grant kept after all (a lost delete): the grant names
	// only the newer key, so the earlier one still opens nothing.
	if err := putDoc(ctx, sh.s.KV, store.Item{PK: pkPick(tokenHash(keys[0])), SK: "-", TTL: time.Now().Add(time.Hour).Unix()},
		pendingPick{Tenant: tenant, Grant: id, Expires: time.Now().Add(time.Hour)}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if st, a := sh.page("/oauth/pick", pickAsk{Key: keys[0], IDs: []string{sheetTwo}}); st != 404 {
		t.Fatalf("a kept earlier key picked: %d %+v", st, a)
	}
	g, _ := sh.s.loadGrant(ctx, tenant, id)
	if g.Picking == nil || len(g.Picking.Files) != 0 || g.Picking.KeyHash != tokenHash(keys[1]) {
		t.Fatalf("the pick under way changed: %+v", g.Picking)
	}
	if st, a := sh.page("/oauth/pick", pickAsk{Key: keys[1], IDs: []string{sheetTwo}}); st != 200 {
		t.Fatalf("the newer key: %d %+v", st, a)
	}
}
