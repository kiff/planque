package planque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kiff/planque/internal/appconfig"
	"github.com/kiff/planque/internal/appcredentials"
	"github.com/kiff/planque/internal/jcs"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/rest"
	"github.com/kiff/planque/internal/words"
)

// ApplicationApproval freezes the public app configuration and client id
// in the signed request. Later configuration changes cannot reinterpret an
// existing grant. REST operations are stored separately by their digest.
type ApplicationApproval struct {
	ID         string                `json:"id"`
	ClientID   string                `json:"client_id"`
	Definition appconfig.Application `json:"definition"`
}

func (s *Server) applicationRequest(ctx context.Context, tenant, grant, id string, tools []ToolRequest) (*ApplicationApproval, *APIRequest, error) {
	app, ok := s.Applications[id]
	if !ok || app.Validate() != nil || s.ApplicationCredentials == nil || app.TestOnly && !s.ManagedTestTenants[tenant] {
		return nil, nil, apiError{http.StatusBadRequest, "that registered vendor app is not configured"}
	}
	credentials, err := s.ApplicationCredentials.Read(ctx, id)
	if err != nil || credentials.ClientID == "" || app.AuthMethod != "none" && credentials.Secret == "" || app.SecretHeader != "" && credentials.HeaderValue == "" {
		return nil, nil, appcredentials.ErrUnavailable
	}
	// Definitions include maps and schemas: freeze a copy, not the server's
	// live configuration object, before it becomes approval evidence.
	raw, _ := json.Marshal(app)
	var frozen appconfig.Application
	if json.Unmarshal(raw, &frozen) != nil {
		return nil, nil, errors.New("registered app configuration could not be copied")
	}
	app = frozen
	// Until picked files are switched on, an app that reaches only picked
	// files is approved as it was before them: its earlier sign-in, no pick.
	// The approval freezes whichever it was, so the switch changes new grants
	// only, never one already approved.
	if !s.PickedFiles {
		app = app.BeforePicks()
	}
	var api *APIRequest
	if app.Kind == appconfig.REST {
		snapshot := app.Snapshot
		snapshot.Digest = ""
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return nil, nil, err
		}
		snapshot.Digest, err = jcs.SHA256(raw)
		if err != nil {
			return nil, nil, err
		}
		if r := apiToolsCheck(snapshot, tools); r != nil {
			return nil, nil, r
		}
		if r := markTextFields(snapshot, tools); r != nil {
			return nil, nil, r
		}
		if err := s.saveSnapshot(ctx, tenant, grant, snapshot); err != nil {
			return nil, nil, err
		}
		var names []string
		for _, operation := range snapshot.Operations {
			names = append(names, operation.Name)
		}
		api = &APIRequest{URL: app.Source, Digest: snapshot.Digest, Base: app.Server, SourceKind: "reviewed",
			Auth: openapi.Auth{In: "header", Name: "Authorization", Prefix: "Bearer "}, Operations: names}
		app.Snapshot = nil
	}
	return &ApplicationApproval{ID: id, ClientID: credentials.ClientID, Definition: app}, api, nil
}

// registration supplies the current secret for the approved client id,
// pinned to the approved endpoints. Secret rotation works without changing
// the grant; replacing the client id requires a newly approved request.
func (s *Server) registration(ctx context.Context, g *Grant) ([]oauth.Registration, error) {
	approved := g.Request.Application
	if approved == nil {
		return nil, nil
	}
	if s.ApplicationCredentials == nil || approved.Definition.Kind != g.Request.Kind || approved.Definition.Server != g.Request.Server {
		return nil, appcredentials.ErrUnavailable
	}
	meta, _ := json.Marshal(g.Vendor)
	pinned, _ := json.Marshal(approved.Definition.OAuth)
	if string(meta) != string(pinned) {
		return nil, errors.New("the grant's OAuth configuration does not match its approval")
	}
	credentials, err := s.ApplicationCredentials.Read(ctx, approved.ID)
	if err != nil || credentials.ClientID != approved.ClientID || g.ClientID != "" && credentials.ClientID != g.ClientID {
		return nil, appcredentials.ErrUnavailable
	}
	if approved.Definition.SecretHeader != "" && credentials.HeaderValue == "" {
		return nil, appcredentials.ErrUnavailable
	}
	return []oauth.Registration{{ClientID: credentials.ClientID, Secret: credentials.Secret, AuthMethod: approved.Definition.AuthMethod,
		TokenURL: g.Vendor.Token, RevocationURL: g.Vendor.Revocation,
		Header: approved.Definition.SecretHeader, HeaderValue: credentials.HeaderValue}}, nil
}

func (s *Server) exchangeToken(ctx context.Context, g *Grant, code, verifier string) (oauth.Token, error) {
	if moneyAccountOf(g) != "" {
		return oauth.Token{}, errMoneyAccount
	}
	registration, err := s.registration(ctx, g)
	if err != nil {
		return oauth.Token{}, err
	}
	return s.OAuth.Exchange(ctx, g.Vendor, g.ClientID, s.redirect(), code, verifier, registration...)
}

func (s *Server) refreshToken(ctx context.Context, g *Grant, refresh string) (oauth.Token, error) {
	if moneyAccountOf(g) != "" {
		return oauth.Token{}, errMoneyAccount
	}
	registration, err := s.registration(ctx, g)
	if err != nil {
		return oauth.Token{}, err
	}
	return s.OAuth.Refresh(ctx, g.Vendor, g.ClientID, refresh, registration...)
}

func (s *Server) revokeToken(ctx context.Context, g *Grant, token, hint string) error {
	registration, err := s.registration(ctx, g)
	if err != nil {
		return err
	}
	err = s.OAuth.Revoke(ctx, g.Vendor, g.ClientID, token, hint, registration...)
	// A token the vendor says no longer works is revoked: asking again
	// every sweep would never succeed.
	if errors.Is(err, oauth.ErrAlreadyRevoked) {
		return nil
	}
	return err
}

// withSecretHeader puts an application's secret header on ctx for one REST call: the name the approval froze,
// the value read from the store now (so a rotation needs no new approval), for the app's server host alone.
func (s *Server) withSecretHeader(ctx context.Context, g *Grant) (context.Context, error) {
	approved := g.Request.Application
	if approved == nil || approved.Definition.SecretHeader == "" {
		return ctx, nil
	}
	if s.ApplicationCredentials == nil {
		return ctx, appcredentials.ErrUnavailable
	}
	credentials, err := s.ApplicationCredentials.Read(ctx, approved.ID)
	if err != nil || credentials.ClientID != approved.ClientID || credentials.HeaderValue == "" {
		return ctx, appcredentials.ErrUnavailable
	}
	return rest.WithSecretHeader(ctx, rest.SecretHeader{Name: approved.Definition.SecretHeader, Value: credentials.HeaderValue, Host: hostOf(approved.Definition.Server)}), nil
}

func appWords(w words.Approval, request Request) string {
	if request.Application == nil {
		return ""
	}
	app := request.Application.Definition
	var b strings.Builder
	fmt.Fprintf(&b, w.AccessAtF, app.Name)
	for _, permission := range app.Permissions {
		b.WriteString("\n• " + permission)
	}
	if request.API != nil {
		fmt.Fprintf(&b, w.ReviewedFromF, app.Source)
	}
	return b.String()
}
