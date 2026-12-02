package planque

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// connectBefore runs a whole Sheets connection with picked files off: the
// sign-in goes straight back to the app with its code, and the confirm signs
// no files. It returns the grant id.
func (sh *sheets) connectBefore() string {
	t := sh.t
	t.Helper()
	id, resp := sh.signIn()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("callback: %d", resp.StatusCode)
	}
	code := confirmCode(t, resp.Header.Get("Location"))
	if st, out := sh.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/confirm", map[string]any{"confirm": code}, sh.phone, ""); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	sh.kiff.Cards["k_taf"]["google_sheets_read_range"] = 0
	sh.kiff.Cards["k_taf"]["google_sheets_add_row"] = 0
	return id
}

// Until picked files are switched on, a new Sheets grant is approved as
// Sheets was before them: the spreadsheets scope and its words, no pick, and
// the sign-in back to the app at once. Neither the picker's settings nor an
// app with the pick is needed, so the apps of today connect Sheets as they did.
func TestUntilPickedFilesAreOnSheetsConnectsAsBefore(t *testing.T) {
	sh := newSheets(t)
	sh.s.PickedFiles = false
	sh.s.Picker = PickerConfig{}
	id := sh.connectBefore()
	g, _ := sh.s.loadGrant(context.Background(), tenant, id)
	d := g.Request.Application.Definition
	if want := []string{"https://www.googleapis.com/auth/spreadsheets"}; !slices.Equal(d.OAuth.Scopes, want) || d.Picked != nil {
		t.Fatalf("approved with scopes %v, picked %+v", d.OAuth.Scopes, d.Picked)
	}
	if !slices.Equal(d.Permissions, []string{"See, edit, create, and delete all your Google Sheets spreadsheets"}) {
		t.Fatalf("words %v", d.Permissions)
	}
	if g.Status != StatusConnected || g.Picked != nil || g.Picking != nil {
		t.Fatalf("connected: %s %+v %+v", g.Status, g.Picked, g.Picking)
	}
	if got := sh.read(sheetOther); strings.Contains(got, "Refused") {
		t.Fatalf("a call refused before picked files: %s", got)
	}
	// The registered entry itself is the picked one, untouched.
	if app := sh.s.Applications["googlesheets"]; app.Picked == nil || !slices.Equal(app.OAuth.Scopes, []string{"https://www.googleapis.com/auth/drive.file"}) {
		t.Fatalf("the shipped entry changed: %v %+v", app.OAuth.Scopes, app.Picked)
	}
}

// A grant keeps what it was approved with, whichever way the switch turns
// after: a picked grant stays held to its picks with the switch off, and one
// approved before picks keeps its reach with the switch on.
func TestAGrantKeepsItsReachWhenTheSwitchTurns(t *testing.T) {
	sh := newSheets(t)
	picked := sh.connect(sheetOne)
	sh.s.PickedFiles = false
	if got := sh.read(sheetOther); !strings.Contains(got, "Nothing was sent") {
		t.Fatalf("a picked grant reached an unpicked sheet with the switch off: %s", got)
	}
	if got := sh.read(sheetOne); strings.Contains(got, "Refused") {
		t.Fatalf("a picked grant lost its sheet with the switch off: %s", got)
	}
	g, _ := sh.s.loadGrant(context.Background(), tenant, picked)
	if g.Request.Application.Definition.Picked == nil {
		t.Fatal("the switch changed an approved grant's definition")
	}

	before := sh.connectBefore()
	sh.s.PickedFiles = true
	g, _ = sh.s.loadGrant(context.Background(), tenant, before)
	if g.Request.Application.Definition.Picked != nil {
		t.Fatal("the switch gave an approved grant picks")
	}
}
