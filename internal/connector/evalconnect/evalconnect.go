// Package evalconnect is planque's client for the fake vendor's connect API
// (internal/fakes/connect.go): a managed connector whose one app answers a
// write now and delivers its outcome later as an event, for kiff/agents'
// slow-tools Eval. It speaks the same contracts as a connection platform:
// the sign-in, the app's pinned tools and event, and a project webhook whose
// secret signs each event, which planque seals as it seals any platform's.
//
// planque registers it only when the Eval's switch is set
// (PLANQUE_EVAL_CONNECTOR_URL with PLANQUE_EVAL_CONNECTOR_TENANTS), and only
// the tenants named reach it. It is never part of a production catalog.
package evalconnect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/connector"
)

// ProviderID is the connector's id in planque's map and in a grant.
const ProviderID = "evalconnect"

// KeyHeader is where the connect API takes its key.
const KeyHeader = "X-Connect-Key"

// The connect API's one app, and the version its tools and event are at.
const (
	Toolkit = "evaldesk"
	Version = "20261204_00"
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,255}$`)

// Client is the connect API at Base, one https origin, with the key Key
// reads from the secret store.
type Client struct {
	Base string
	Key  func(context.Context) (string, error)
	HTTP *http.Client
}

var (
	_ connector.Provider      = (*Client)(nil)
	_ connector.EventProvider = (*Client)(nil)
)

// New is the client for base, which must be an https origin with no path,
// user, query or fragment: the one host the switch names.
func New(base string, key func(context.Context) (string, error), hc *http.Client) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return nil, errors.New("the Eval connector's URL must be an https origin, with no path")
	}
	if key == nil {
		return nil, errors.New("the Eval connector needs its key's secret")
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	// Redirects are never followed: the one host named answers, or nothing.
	own := *hc
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{Base: u.Scheme + "://" + u.Host, Key: key, HTTP: &own}, nil
}

func (c *Client) Platform() connector.Platform {
	return connector.Platform{Name: "Eval connector", URL: c.Base}
}

// request calls the connect API; a status that isn't 2xx is a CallError with
// the API's own words, made safe.
func (c *Client) request(ctx context.Context, method, path string, q url.Values, body, out any, live func() bool) (int, error) {
	key, err := c.Key(ctx)
	if err != nil || key == "" {
		return 0, connector.ErrUnavailable
	}
	target := c.Base + "/connect/v1" + path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, connector.ErrDefinition
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return 0, connector.ErrUnavailable
	}
	req.Header.Set(KeyHeader, key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// The final guard is checked after every read before it, just before
	// sending: a call whose permit went meanwhile isn't sent.
	if live != nil && !live() {
		return 0, connector.ErrPermit
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return 0, connector.ErrUnavailable
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return res.StatusCode, connector.ErrUnavailable
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return res.StatusCode, &connector.CallError{Status: res.StatusCode, Message: e.Error}
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return res.StatusCode, connector.ErrDefinition
	}
	return res.StatusCode, nil
}

type wireApp struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// app is the one app as planque takes it: ready, its sign-in the connect
// API's own (no scopes to narrow).
func (w wireApp) app() connector.App {
	return connector.App{Slug: w.Slug, Name: w.Name, Description: w.Description, AuthScheme: "OAUTH2", Setup: connector.SetupReady}
}

func (c *Client) Catalog(ctx context.Context, search, cursor string) (connector.Page[connector.App], error) {
	var page struct {
		Items []wireApp `json:"items"`
	}
	if cursor != "" {
		return connector.Page[connector.App]{Items: []connector.App{}}, nil
	}
	if _, err := c.request(ctx, "GET", "/apps", nil, nil, &page, nil); err != nil {
		return connector.Page[connector.App]{}, err
	}
	out := connector.Page[connector.App]{Items: []connector.App{}}
	for _, a := range page.Items {
		if a.Slug != Toolkit || search != "" && !strings.Contains(strings.ToLower(a.Name+" "+a.Slug), strings.ToLower(search)) {
			continue
		}
		out.Items = append(out.Items, a.app())
	}
	return out, nil
}

func (c *Client) App(ctx context.Context, id string) (connector.App, error) {
	if id != Toolkit {
		return connector.App{}, connector.ErrNotSetUp
	}
	var a wireApp
	if _, err := c.request(ctx, "GET", "/apps/"+id, nil, nil, &a, nil); err != nil {
		return connector.App{}, err
	}
	if a.Slug != id {
		return connector.App{}, connector.ErrDefinition
	}
	return a.app(), nil
}

// SetUp: the one app is always ready; nothing is set up on a pick.
func (c *Client) SetUp(ctx context.Context, id string) (connector.App, error) { return c.App(ctx, id) }

// Scope: the connect API has no scopes to narrow.
func (c *Client) Scope(context.Context, connector.App, []string, connector.Allowance) (connector.Scoped, error) {
	return connector.Scoped{}, connector.ErrUnscoped
}

func (c *Client) Authorize(ctx context.Context, id connector.Identity, alias, callback string) (connector.Authorization, error) {
	if !identifier.MatchString(id.User) || id.Toolkit != Toolkit || !identifier.MatchString(alias) {
		return connector.Authorization{}, connector.ErrDefinition
	}
	u, err := url.Parse(callback)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return connector.Authorization{}, connector.ErrDefinition
	}
	var link struct {
		Account string `json:"connected_account_id"`
		URL     string `json:"redirect_url"`
	}
	if _, err := c.request(ctx, "POST", "/links", nil, map[string]string{"user_id": id.User, "toolkit": id.Toolkit, "alias": alias, "callback_url": callback}, &link, nil); err != nil {
		return connector.Authorization{}, err
	}
	// The person is sent only to the connect API's own sign-in page.
	if !identifier.MatchString(link.Account) || link.URL != c.Base+"/connect/link/"+link.Account {
		return connector.Authorization{}, connector.ErrDefinition
	}
	return connector.Authorization{Session: link.Account, Account: link.Account, URL: link.URL}, nil
}

func (c *Client) Account(ctx context.Context, id string) (connector.Account, error) {
	if !identifier.MatchString(id) {
		return connector.Account{}, connector.ErrAccount
	}
	var a struct {
		ID      string `json:"id"`
		User    string `json:"user_id"`
		Toolkit string `json:"toolkit"`
		Status  string `json:"status"`
		Name    string `json:"name"`
	}
	if status, err := c.request(ctx, "GET", "/accounts/"+id, nil, nil, &a, nil); err != nil {
		if status == http.StatusNotFound {
			return connector.Account{}, connector.ErrAccount
		}
		return connector.Account{}, err
	}
	if a.ID != id || !identifier.MatchString(a.User) || a.Toolkit != Toolkit {
		return connector.Account{}, connector.ErrAccount
	}
	return connector.Account{ID: a.ID, User: a.User, Toolkit: a.Toolkit, Status: a.Status, Name: connector.Reason(json.RawMessage(fmt.Sprintf("%q", a.Name)))}, nil
}

type wireTool struct {
	Slug        string          `json:"slug"`
	Toolkit     string          `json:"toolkit"`
	Version     string          `json:"version"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	ReadOnly    bool            `json:"read_only"`
}

func (w wireTool) tool() (connector.Tool, error) {
	t := connector.Tool{Slug: w.Slug, Toolkit: w.Toolkit, Version: w.Version, Name: w.Name, Description: w.Description, InputSchema: w.InputSchema, ReadOnly: w.ReadOnly}
	if t.Validate() != nil || t.Toolkit != Toolkit || t.Version != Version {
		return connector.Tool{}, connector.ErrDefinition
	}
	return t, nil
}

func (c *Client) Tools(ctx context.Context, toolkit, cursor string) (connector.Page[connector.Tool], error) {
	if toolkit != Toolkit || cursor != "" {
		return connector.Page[connector.Tool]{Items: []connector.Tool{}}, nil
	}
	var page struct {
		Items []wireTool `json:"items"`
	}
	if _, err := c.request(ctx, "GET", "/tools", url.Values{"toolkit": {toolkit}}, nil, &page, nil); err != nil {
		return connector.Page[connector.Tool]{}, err
	}
	out := connector.Page[connector.Tool]{Items: []connector.Tool{}}
	for _, w := range page.Items {
		t, err := w.tool()
		if err != nil {
			out.Skipped++
			continue
		}
		out.Items = append(out.Items, t)
	}
	return out, nil
}

// ToolsNamed implements connector.Provider.
func (c *Client) ToolsNamed(ctx context.Context, toolkit string, slugs []string) (connector.Page[connector.Tool], error) {
	page, err := c.Tools(ctx, toolkit, "")
	page.Items = slices.DeleteFunc(page.Items, func(t connector.Tool) bool { return !slices.Contains(slugs, t.Slug) })
	return page, err
}

func (c *Client) Tool(ctx context.Context, slug, version string) (connector.Tool, error) {
	if !identifier.MatchString(slug) || version != "" && version != Version {
		return connector.Tool{}, connector.ErrDefinition
	}
	var w wireTool
	if _, err := c.request(ctx, "GET", "/tools/"+slug, url.Values{"version": {Version}}, nil, &w, nil); err != nil {
		return connector.Tool{}, err
	}
	t, err := w.tool()
	if err != nil || t.Slug != slug {
		return connector.Tool{}, connector.ErrDefinition
	}
	return t, nil
}

func (c *Client) Search(ctx context.Context, query string, toolkits []string, cursor string) (connector.Search, error) {
	out := connector.Search{Tools: []connector.Tool{}, Apps: map[string]connector.App{}}
	if cursor != "" || len(toolkits) > 0 && !containsFold(toolkits, Toolkit) {
		return out, nil
	}
	page, err := c.Tools(ctx, Toolkit, "")
	if err != nil {
		return connector.Search{}, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	for _, t := range page.Items {
		if q == "" || strings.Contains(strings.ToLower(t.Name+" "+t.Description+" "+t.Slug), q) {
			out.Tools = append(out.Tools, t)
		}
	}
	if len(out.Tools) > 0 {
		app, err := c.App(ctx, Toolkit)
		if err != nil {
			return connector.Search{}, err
		}
		out.Apps[Toolkit] = app
	}
	return out, nil
}

// Execute runs an approved tool on account, after checking the account is
// the identity's and the tool is still as approved; live is checked last,
// just before sending, and an uncertain write is never retried.
func (c *Client) Execute(ctx context.Context, id connector.Identity, account string, approved connector.Tool, args json.RawMessage, live func() bool) (connector.Result, error) {
	if approved.Validate() != nil || approved.Toolkit != id.Toolkit {
		return connector.Result{}, connector.ErrDefinition
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(args, &object) != nil || object == nil {
		return connector.Result{}, connector.ErrDefinition
	}
	a, err := c.Account(ctx, account)
	if err != nil {
		return connector.Result{}, err
	}
	if !a.Matches(id) {
		return connector.Result{}, connector.ErrAccount
	}
	current, err := c.Tool(ctx, approved.Slug, approved.Version)
	if err != nil {
		return connector.Result{}, err
	}
	if !sameTool(current, approved) {
		return connector.Result{}, connector.ErrChanged
	}
	if live == nil || !live() {
		return connector.Result{}, connector.ErrPermit
	}
	var result struct {
		Data       json.RawMessage `json:"data"`
		Error      json.RawMessage `json:"error"`
		Successful *bool           `json:"successful"`
	}
	body := map[string]any{"user_id": id.User, "connected_account_id": account, "version": approved.Version, "arguments": json.RawMessage(args)}
	status, err := c.request(ctx, "POST", "/execute/"+approved.Slug, nil, body, &result, live)
	if errors.Is(err, connector.ErrPermit) {
		return connector.Result{}, err
	}
	if err != nil {
		why := ""
		var call *connector.CallError
		if errors.As(err, &call) {
			why = call.Message
		}
		if status < 300 || status >= 500 || status == 408 || status >= 300 && status < 400 {
			return connector.Result{Unknown: true, Reason: why, Status: status, AccountName: a.Name}, nil
		}
		return connector.Result{Refused: true, Reason: why, Status: status, AccountName: a.Name}, nil
	}
	refused := result.Successful != nil && !*result.Successful
	reason := ""
	if len(result.Error) > 0 && string(result.Error) != "null" && string(result.Error) != `""` {
		refused, reason = true, connector.Reason(result.Error)
	}
	if len(result.Data) == 0 {
		result.Data = json.RawMessage(`{}`)
	}
	if refused {
		return connector.Result{Data: result.Data, Refused: true, Reason: reason, ByVendor: true, Status: status, AccountName: a.Name}, nil
	}
	return connector.Result{Data: result.Data, AccountName: a.Name}, nil
}

func sameTool(a, b connector.Tool) bool {
	return a.Slug == b.Slug && a.Toolkit == b.Toolkit && a.Version == b.Version && a.Name == b.Name && a.ReadOnly == b.ReadOnly && bytes.Equal(compact(a.InputSchema), compact(b.InputSchema))
}

func compact(raw json.RawMessage) []byte {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return nil
	}
	return b.Bytes()
}

func (c *Client) Revoke(ctx context.Context, id connector.Identity, account string) (connector.Revocation, error) {
	a, err := c.Account(ctx, account)
	if err != nil {
		return connector.Revocation{}, err
	}
	if a.User != id.User || a.Toolkit != id.Toolkit {
		return connector.Revocation{}, connector.ErrAccount
	}
	var receipt struct {
		Revoked bool `json:"revoked"`
	}
	if _, err := c.request(ctx, "DELETE", "/accounts/"+account, nil, nil, &receipt, nil); err != nil || !receipt.Revoked {
		return connector.Revocation{}, connector.ErrUnavailable
	}
	return connector.Revocation{Disabled: true}, nil
}

type wireTriggerType struct {
	Slug        string          `json:"slug"`
	Toolkit     string          `json:"toolkit"`
	Version     string          `json:"version"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Config      json.RawMessage `json:"config"`
	Payload     json.RawMessage `json:"payload"`
}

func (w wireTriggerType) triggerType() (connector.TriggerType, error) {
	t := connector.TriggerType{Slug: w.Slug, Toolkit: w.Toolkit, Version: w.Version, Name: w.Name, Description: w.Description, Config: w.Config, Payload: w.Payload}
	if t.Validate() != nil || t.Toolkit != Toolkit || t.Version != Version {
		return connector.TriggerType{}, connector.ErrDefinition
	}
	return t, nil
}

func (c *Client) TriggerType(ctx context.Context, toolkit, slug, version string) (connector.TriggerType, error) {
	if toolkit != Toolkit || !identifier.MatchString(slug) || version != "" && version != Version {
		return connector.TriggerType{}, connector.ErrDefinition
	}
	var w wireTriggerType
	if _, err := c.request(ctx, "GET", "/trigger_types/"+slug, url.Values{"version": {Version}}, nil, &w, nil); err != nil {
		return connector.TriggerType{}, err
	}
	t, err := w.triggerType()
	if err != nil || t.Slug != slug {
		return connector.TriggerType{}, connector.ErrDefinition
	}
	return t, nil
}

func (c *Client) TriggerTypes(ctx context.Context, toolkit, cursor string) (connector.Page[connector.TriggerType], error) {
	out := connector.Page[connector.TriggerType]{Items: []connector.TriggerType{}}
	if toolkit != Toolkit || cursor != "" {
		return out, nil
	}
	var page struct {
		Items []wireTriggerType `json:"items"`
	}
	if _, err := c.request(ctx, "GET", "/trigger_types", url.Values{"toolkit": {toolkit}}, nil, &page, nil); err != nil {
		return connector.Page[connector.TriggerType]{}, err
	}
	for _, w := range page.Items {
		t, err := w.triggerType()
		if err != nil {
			out.Skipped++
			continue
		}
		out.Items = append(out.Items, t)
	}
	return out, nil
}

// CreateTrigger registers the approved event on account, after checking the
// account is the identity's and the event is still as approved.
func (c *Client) CreateTrigger(ctx context.Context, id connector.Identity, account string, approved connector.TriggerType, config json.RawMessage) (string, error) {
	if approved.Validate() != nil || approved.Toolkit != id.Toolkit {
		return "", connector.ErrDefinition
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(config, &args) != nil || args == nil {
		return "", connector.ErrDefinition
	}
	a, err := c.Account(ctx, account)
	if err != nil {
		return "", err
	}
	if !a.Matches(id) {
		return "", connector.ErrAccount
	}
	current, err := c.TriggerType(ctx, id.Toolkit, approved.Slug, approved.Version)
	if err != nil {
		return "", err
	}
	if current.Slug != approved.Slug || current.Version != approved.Version || !bytes.Equal(compact(current.Config), compact(approved.Config)) || !bytes.Equal(compact(current.Payload), compact(approved.Payload)) {
		return "", connector.ErrDefinition
	}
	var result struct {
		ID string `json:"trigger_id"`
	}
	if _, err := c.request(ctx, "POST", "/triggers", nil, map[string]any{"user_id": id.User, "connected_account_id": account, "slug": approved.Slug, "version": approved.Version, "trigger_config": config}, &result, nil); err != nil {
		return "", err
	}
	if !identifier.MatchString(result.ID) {
		return "", connector.ErrDefinition
	}
	return result.ID, nil
}

func (c *Client) DeleteTrigger(ctx context.Context, id string) error {
	if !identifier.MatchString(id) {
		return connector.ErrDefinition
	}
	status, err := c.request(ctx, "DELETE", "/triggers/"+id, nil, nil, nil, nil)
	if status == http.StatusNotFound || status == http.StatusGone {
		return nil
	}
	return err
}

// EnsureWebhook registers planque's callback as the project's one webhook
// and returns it with the secret that signs its events, for planque to seal.
func (c *Client) EnsureWebhook(ctx context.Context, callback string) (connector.Webhook, error) {
	u, err := url.Parse(callback)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return connector.Webhook{}, connector.ErrWebhook
	}
	var w struct {
		ID     string `json:"id"`
		URL    string `json:"webhook_url"`
		Secret string `json:"secret"`
	}
	if _, err := c.request(ctx, "POST", "/webhook", nil, map[string]string{"webhook_url": callback}, &w, nil); err != nil {
		return connector.Webhook{}, err
	}
	if !identifier.MatchString(w.ID) || w.URL != callback || w.Secret == "" || len(w.Secret) > 4096 {
		return connector.Webhook{}, connector.ErrWebhook
	}
	return connector.Webhook{ID: w.ID, URL: w.URL, Version: "V3", Events: []string{"composio.trigger.message"}, Secret: w.Secret}, nil
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}
