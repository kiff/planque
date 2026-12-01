// Package appconfig holds reviewed, credential-free definitions for
// registered vendor applications. Credential references are configured
// separately; agents cannot choose endpoints for app-secret requests.
package appconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/rest"
)

const (
	MCP  = "mcp_oauth_app"
	REST = "rest_oauth_app"
)

// Application contains public protocol facts only. For REST applications,
// Snapshot consists of reviewed operations, cited by Source. Their data
// uses the same request builder as an OpenAPI snapshot.
type Application struct {
	Name          string         `json:"name"`
	Kind          string         `json:"kind"`
	Server        string         `json:"server"`
	Source        string         `json:"source"`
	OAuth         oauth.Metadata `json:"oauth"`
	AuthMethod    string         `json:"token_endpoint_auth_method"`
	Permissions   []string       `json:"permission_words"`
	VersionHeader string         `json:"version_header,omitempty"`
	// SecretHeader names a header whose value is a credential kept with the client secret (a sandbox's
	// access token). Only its name is public and approved with the grant; the value never leaves the store.
	SecretHeader string `json:"secret_header,omitempty"`
	// TestOnly keeps the application (a sandbox's test data) from every account but the test accounts
	// (PLANQUE_MANAGED_TEST_TENANTS): its entries are not listed or found, and a request for it is refused.
	TestOnly bool `json:"test_only,omitempty"`
	// Picked makes the app reach only the files the owner picks: its sign-in
	// asks for a scope that covers nothing else (PickedScopes), the owner picks
	// the files in the vendor's own picker after it, and every call's Argument
	// must name one of them. A REST application only.
	Picked   *Picked           `json:"picked,omitempty"`
	Snapshot *openapi.Snapshot `json:"operations,omitempty"`
}

// Picked is how an app reaches only the files the owner picked.
type Picked struct {
	// Argument is the path parameter every operation names the file by.
	Argument string `json:"argument"`
	// MimeTypes are the only kinds of file the picker offers.
	MimeTypes []string `json:"mime_types"`
	// Max is how many files a grant may hold, at most MaxPicked.
	Max int `json:"max"`
	// TitleRead is the GET, on the app's server, that reads a picked file's
	// title, with the file at {Argument}; TitleField is where its answer
	// holds the title (dotted). planque reads each picked file with it, with
	// the grant's own token: a file the token can't open isn't kept, and the
	// title shown and signed is the vendor's, never the picker page's.
	TitleRead  string `json:"title_read"`
	TitleField string `json:"title_field"`
	// Before is what the app asked for before it reached only picked files:
	// a new grant is approved with it until picked files are switched on
	// (PLANQUE_PICKED_FILES), so turning them on is a switch, not a deploy.
	Before *BeforePicks `json:"before,omitempty"`
}

// BeforePicks is an app's sign-in before picked files: its scopes and the
// words its consent shows.
type BeforePicks struct {
	Scopes      []string `json:"scopes"`
	Permissions []string `json:"permission_words"`
}

// BeforePicks is a as it was before it reached only picked files: its
// earlier scopes and words, and no files picked. a is returned as it is
// when it has no earlier sign-in.
func (a Application) BeforePicks() Application {
	if a.Picked == nil || a.Picked.Before == nil {
		return a
	}
	b := a.Picked.Before
	a.OAuth.Scopes = slices.Clone(b.Scopes)
	a.Permissions = slices.Clone(b.Permissions)
	a.Picked = nil
	return a
}

var titleField = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}(\.[A-Za-z][A-Za-z0-9_]{0,63}){0,4}$`)

// MaxPicked is the most files any grant may pick.
const MaxPicked = 50

// PickedScopes are the reviewed scopes that reach only the files a user
// picks or creates through the app: Google's drive.file. An app asks for one
// only with Picked, so its calls are held to the picked ids, never to the
// scope alone; and an app with Picked asks for nothing wider.
var PickedScopes = []string{"https://www.googleapis.com/auth/drive.file"}

var mimeType = regexp.MustCompile(`^[a-z]+/[a-z0-9.+-]{1,120}$`)

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// Decode accepts only the documented configuration, with a finite size.
func Decode(raw []byte) (map[string]Application, error) {
	if len(raw) > openapi.MaxBytes {
		return nil, errors.New("registered app definitions exceed 16 MB")
	}
	apps := map[string]Application{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&apps) != nil || d.Decode(new(any)) != io.EOF || apps == nil || len(apps) > 500 {
		return nil, errors.New("registered app definitions must be a JSON object of documented fields")
	}
	for id, app := range apps {
		if !idPattern.MatchString(id) {
			return nil, errors.New("registered app ids must use lowercase letters, numbers, underscores or hyphens")
		}
		if err := app.Validate(); err != nil {
			return nil, fmt.Errorf("registered app %s: %w", id, err)
		}
	}
	return apps, nil
}

func (a Application) Validate() error {
	if strings.TrimSpace(a.Name) == "" || a.Kind != MCP && a.Kind != REST {
		return errors.New("name and a registered MCP or REST connection kind are required")
	}
	for _, raw := range []string{a.Server, a.Source, a.OAuth.Issuer, a.OAuth.Authorization, a.OAuth.Token} {
		if !https(raw) {
			return errors.New("vendor and OAuth endpoints must be fixed HTTPS URLs")
		}
	}
	if a.OAuth.Revocation != "" && !https(a.OAuth.Revocation) {
		return errors.New("revocation must use a fixed HTTPS URL")
	}
	if a.AuthMethod != "none" && a.AuthMethod != "client_secret_post" && a.AuthMethod != "client_secret_basic" {
		return errors.New("unsupported client authentication method")
	}
	if a.Kind == MCP && (a.OAuth.NoPKCE || a.OAuth.NoResourceParameter || a.OAuth.Resource != a.Server) {
		return errors.New("MCP applications require PKCE and an exact resource binding")
	}
	if a.OAuth.NoPKCE && a.AuthMethod == "none" {
		return errors.New("a public client requires PKCE")
	}
	for _, scope := range a.OAuth.Scopes {
		if scope == "" || len(scope) > 1024 || strings.ContainsAny(scope, " \r\n\t\x00") {
			return errors.New("invalid scope")
		}
	}
	if len(a.OAuth.Scopes) > 0 && len(a.Permissions) == 0 {
		return errors.New("requested access needs permission words for the approval")
	}
	for _, words := range a.Permissions {
		if strings.TrimSpace(words) == "" || len(words) > 240 || strings.ContainsAny(words, "\r\n\x00") {
			return errors.New("permission words must be short, single-line descriptions")
		}
	}
	for name, value := range a.OAuth.AuthorizationParams {
		switch name {
		case "access_type", "prompt", "include_granted_scopes", "audience":
		default:
			return errors.New("unsupported authorization parameter")
		}
		if len(value) > 1024 || strings.ContainsAny(value, "\r\n\x00") {
			return errors.New("invalid authorization parameter")
		}
	}
	if a.VersionHeader != "" {
		if a.Kind != REST {
			return errors.New("only a REST application uses a version header")
		}
		if err := (rest.VersionPin{Name: a.VersionHeader, Value: "reviewed"}).Validate(); err != nil {
			return err
		}
	}
	if a.SecretHeader != "" {
		if a.Kind != REST {
			return errors.New("only a REST application uses a secret header")
		}
		if !secretHeaderName.MatchString(a.SecretHeader) || reservedHeader(a.SecretHeader) || strings.EqualFold(a.SecretHeader, a.VersionHeader) {
			return errors.New("the secret header name is not allowed")
		}
	}
	if err := a.validatePicked(); err != nil {
		return err
	}
	if a.Kind == REST {
		if a.Snapshot == nil || len(a.Snapshot.Operations) == 0 || len(a.Snapshot.Operations) > openapi.MaxOperations {
			return errors.New("a REST application needs reviewed operations")
		}
		names := map[string]bool{}
		for _, operation := range a.Snapshot.Operations {
			if !openapi.ToolName.MatchString(operation.Name) || names[operation.Name] {
				return errors.New("reviewed operations need distinct tool names")
			}
			names[operation.Name] = true
			switch operation.Method {
			case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE":
			default:
				return errors.New("unsupported reviewed operation method")
			}
			if operation.Method == "" || !strings.HasPrefix(operation.Path, "/") || strings.ContainsAny(operation.Path, "?#\r\n") || !json.Valid(operation.InputSchema) {
				return errors.New("invalid reviewed operation")
			}
			read := operation.Method == "GET" || operation.Method == "HEAD"
			if operation.ReadOnly != read {
				return errors.New("reviewed operation read-only state must match its method")
			}
		}
	}
	return nil
}

// validatePicked: a picked scope only with Picked, and Picked only with
// picked scopes alone, on a REST app whose every operation names the file by
// the same required path parameter.
func (a Application) validatePicked() error {
	picked := 0
	for _, scope := range a.OAuth.Scopes {
		if slices.Contains(PickedScopes, scope) {
			picked++
		}
	}
	if a.Picked == nil {
		if picked > 0 {
			return errors.New("a scope that reaches only picked files needs the files picked (picked)")
		}
		return nil
	}
	if a.Kind != REST || picked == 0 || picked != len(a.OAuth.Scopes) {
		return errors.New("an app reaching only picked files is a REST app asking for picked scopes alone")
	}
	p := a.Picked
	if p.Max < 1 || p.Max > MaxPicked || len(p.MimeTypes) == 0 || len(p.MimeTypes) > 10 {
		return errors.New("picked files need one to 10 file types and a maximum of 1 to 50")
	}
	for _, m := range p.MimeTypes {
		if !mimeType.MatchString(m) {
			return errors.New("invalid picked file type")
		}
	}
	path, _, _ := strings.Cut(p.TitleRead, "?")
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.Count(path, "{"+p.Argument+"}") != 1 ||
		strings.Count(p.TitleRead, "{") != 1 || strings.ContainsAny(p.TitleRead, "#\r\n\x00 ") || strings.Contains(p.TitleRead, "://") || !titleField.MatchString(p.TitleField) {
		return errors.New("picked files need a GET on the app's server that reads a file's title, and where the title is")
	}
	if a.Snapshot == nil {
		return errors.New("an app reaching only picked files needs reviewed operations")
	}
	if b := p.Before; b != nil {
		if len(b.Scopes) == 0 || len(b.Permissions) == 0 {
			return errors.New("an app's sign-in before picked files needs its scopes and words")
		}
		if err := a.BeforePicks().Validate(); err != nil {
			return fmt.Errorf("the app before picked files: %w", err)
		}
	}
	for _, op := range a.Snapshot.Operations {
		named := slices.ContainsFunc(op.Params, func(q openapi.Param) bool { return q.Name == p.Argument && q.In == "path" && q.Required })
		if p.Argument == "" || !named || !strings.Contains(op.Path, "{"+p.Argument+"}") {
			return errors.New("every operation of an app reaching only picked files names the file by its picked argument")
		}
	}
	return nil
}

var secretHeaderName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,63}$`)

// reservedHeader: the headers a secret header may never replace or shadow.
func reservedHeader(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "host", "content-type", "content-length",
		"accept", "transfer-encoding", "connection", "user-agent", "origin", "referer":
		return true
	}
	return false
}

func https(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}
