package appconfig

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/openapi"
)

func validApplication() Application {
	return Application{Name: "Workspace", Kind: REST, Server: "https://api.example/v1", Source: "https://docs.example/operations",
		AuthMethod: "client_secret_post", Permissions: []string{"Read tickets"},
		OAuth: oauth.Metadata{Issuer: "https://auth.example", Authorization: "https://auth.example/authorize", Token: "https://auth.example/token",
			Scopes: []string{"tickets:read"}, NoResourceParameter: true},
		Snapshot: &openapi.Snapshot{Operations: []openapi.Operation{{Name: "listTickets", Method: "GET", Path: "/tickets", ReadOnly: true,
			InputSchema: json.RawMessage(`{"type":"object"}`)}}}}
}

func TestApplicationConfigurationIsCredentialFreeAndValidated(t *testing.T) {
	app := validApplication()
	b, _ := json.Marshal(map[string]Application{"workspace": app})
	if _, err := Decode(b); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`null`, `{"workspace":{"client_secret":"secret"}}`, `{} {}`, `{"../workspace":{}}`} {
		if _, err := Decode([]byte(raw)); err == nil {
			t.Fatalf("accepted invalid application configuration: %s", raw)
		}
	}
	for _, change := range []func(*Application){
		func(a *Application) { a.OAuth.Token = "http://auth.example/token" },
		func(a *Application) {
			a.OAuth.AuthorizationParams = map[string]string{"redirect_uri": "https://elsewhere.example"}
		},
		func(a *Application) { a.OAuth.NoPKCE = true; a.AuthMethod = "none" },
		func(a *Application) { a.Kind = MCP },
		func(a *Application) { a.Permissions = nil },
		func(a *Application) { a.Snapshot.Operations[0].ReadOnly = false },
		func(a *Application) { a.SecretHeader = "Authorization" },
		func(a *Application) { a.SecretHeader = "X Bad" },
		func(a *Application) { a.SecretHeader = "X-Gate"; a.VersionHeader = "x-gate" },
		func(a *Application) { a.SecretHeader = "X-Gate"; a.Kind = MCP },
	} {
		app := validApplication()
		change(&app)
		if err := app.Validate(); err == nil {
			t.Fatal("accepted an unsafe or inconsistent application definition")
		}
	}
}

// A scope that reaches only picked files comes with the files picked, and
// the files picked with such scopes alone: every operation names the file
// by the one picked argument, so no call can reach a file not picked.
func TestPickedFilesAreReviewedWithTheirScope(t *testing.T) {
	picked := func() Application {
		a := validApplication()
		a.OAuth.Scopes = []string{"https://www.googleapis.com/auth/drive.file"}
		a.Picked = &Picked{Argument: "sheetId", MimeTypes: []string{"application/vnd.google-apps.spreadsheet"}, Max: 20,
			TitleRead: "/sheets/{sheetId}?fields=properties.title", TitleField: "properties.title"}
		a.Snapshot.Operations[0].Path = "/sheets/{sheetId}"
		a.Snapshot.Operations[0].Params = []openapi.Param{{Name: "sheetId", In: "path", Required: true}}
		return a
	}
	if err := picked().Validate(); err != nil {
		t.Fatal(err)
	}
	// With the sign-in it had before picks: both are whole apps that pass.
	withBefore := picked()
	withBefore.Picked.Before = &BeforePicks{Scopes: []string{"tickets:read"}, Permissions: []string{"Read your tickets"}}
	if err := withBefore.Validate(); err != nil {
		t.Fatal(err)
	}
	if b := withBefore.BeforePicks(); b.Picked != nil || !slices.Equal(b.OAuth.Scopes, []string{"tickets:read"}) || !slices.Equal(b.Permissions, []string{"Read your tickets"}) || b.Validate() != nil {
		t.Fatalf("before picks: %v %v %+v", b.OAuth.Scopes, b.Permissions, b.Picked)
	}
	if withBefore.Picked == nil || withBefore.OAuth.Scopes[0] != "https://www.googleapis.com/auth/drive.file" {
		t.Fatal("BeforePicks changed the app it was taken from")
	}
	for why, change := range map[string]func(*Application){
		"the scope without the files picked": func(a *Application) { a.Picked = nil },
		"the files picked without the scope": func(a *Application) { a.OAuth.Scopes = []string{"tickets:read"} },
		"a wider scope beside it":            func(a *Application) { a.OAuth.Scopes = append(a.OAuth.Scopes, "tickets:read") },
		"an MCP app":                         func(a *Application) { a.Kind = MCP },
		"no file type":                       func(a *Application) { a.Picked.MimeTypes = nil },
		"a file type that isn't one":         func(a *Application) { a.Picked.MimeTypes = []string{"spreadsheet"} },
		"no maximum":                         func(a *Application) { a.Picked.Max = 0 },
		"more than the most":                 func(a *Application) { a.Picked.Max = MaxPicked + 1 },
		"no argument":                        func(a *Application) { a.Picked.Argument = "" },
		"an operation that names no file":    func(a *Application) { a.Snapshot.Operations[0].Params = nil },
		"a file named in the query": func(a *Application) {
			a.Snapshot.Operations[0].Params[0].In = "query"
		},
		"an optional file":               func(a *Application) { a.Snapshot.Operations[0].Params[0].Required = false },
		"no title read":                  func(a *Application) { a.Picked.TitleRead = "" },
		"a title read elsewhere":         func(a *Application) { a.Picked.TitleRead = "https://other.example/sheets/{sheetId}" },
		"a title read of another server": func(a *Application) { a.Picked.TitleRead = "//other.example/sheets/{sheetId}" },
		"a title read without the file":  func(a *Application) { a.Picked.TitleRead = "/sheets/x" },
		"a title read with two places":   func(a *Application) { a.Picked.TitleRead = "/sheets/{sheetId}/{other}" },
		"a title read with the file in the query": func(a *Application) {
			a.Picked.TitleRead = "/sheets?id={sheetId}"
		},
		"no title field":        func(a *Application) { a.Picked.TitleField = "" },
		"a title field not one": func(a *Application) { a.Picked.TitleField = "properties..title" },
		"a path that doesn't use it": func(a *Application) {
			a.Snapshot.Operations[0].Path = "/sheets"
		},
		"a sign-in before picks with a picked scope": func(a *Application) {
			a.Picked.Before = &BeforePicks{Scopes: []string{"https://www.googleapis.com/auth/drive.file"}, Permissions: []string{"words"}}
		},
		"a sign-in before picks with no scope": func(a *Application) {
			a.Picked.Before = &BeforePicks{Permissions: []string{"words"}}
		},
		"a sign-in before picks with no words": func(a *Application) {
			a.Picked.Before = &BeforePicks{Scopes: []string{"tickets:read"}}
		},
	} {
		a := picked()
		change(&a)
		if a.Validate() == nil {
			t.Errorf("accepted %s", why)
		}
	}
}
