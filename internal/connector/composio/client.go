// Package composio reuses Composio's catalog, authentication and tools via
// its versioned HTTP API. It does not embed another agent runtime or SDK.
package composio

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kiff/planque/deploy/guides"
	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/store"
)

const API = "https://backend.composio.dev/api/v3.1"
const maxResponse = 16 << 20

// Secret resolves only the operator-configured project credential.
type Secret func(context.Context) (string, error)
type Client struct {
	HTTP   *http.Client
	Secret Secret
	// Now is the clock for the sign-in cache; nil is time.Now.
	Now func() time.Time
	// Pages, when set, keeps the unsearched first catalog page for every
	// instance, under the sign-ins it was filtered with: an open of Connect
	// apps reads one item instead of walking the provider's catalog. nil
	// keeps it in this instance only.
	Pages store.KV

	mu         sync.Mutex
	configured map[string]authConfig // enabled sign-in selected for each toolkit
	scoped     map[string]authConfig // the scoped sign-ins planque made (Scope), by name
	readAt     time.Time
	firstPage  connector.Page[connector.App] // the unsearched first page, for firstKey's sign-ins
	firstKey   string                        // the sign-ins firstPage was filtered with (signInsKey)
	firstAt    time.Time                     // when firstPage was read from the provider
}

// configuredFor is how long the project's auth configs are trusted before
// they're read again.
const configuredFor = 5 * time.Minute

type authConfig struct {
	ID     string
	Scheme string
	// Managed: the provider's own OAuth app, not an operator's.
	Managed bool
}

// scopedPrefix names the sign-ins Scope makes. One is never an app's usual
// sign-in: it asks only for some tools' scopes.
const scopedPrefix = "planque-scoped-"

// signInSetUp reads which toolkits the project can sign someone in to: those
// with an enabled auth config. An app without one can't be connected, so it
// is neither listed nor started. The answer is cached briefly; a failed read
// offers nothing.
func (c *Client) signInSetUp(ctx context.Context) (map[string]authConfig, error) {
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	c.mu.Lock()
	if c.configured != nil && now.Sub(c.readAt) < configuredFor {
		m := c.configured
		c.mu.Unlock()
		return m, nil
	}
	c.mu.Unlock()
	m := map[string]authConfig{}
	scoped := map[string]authConfig{}
	cursor := ""
	for range 50 {
		q := url.Values{"limit": {"100"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page struct {
			Items []struct {
				ID      string `json:"id"`
				Name    string `json:"name"`
				Scheme  string `json:"auth_scheme"`
				Status  string `json:"status"`
				Managed bool   `json:"is_composio_managed"`
				Toolkit struct {
					Slug string `json:"slug"`
				} `json:"toolkit"`
			} `json:"items"`
			Next string `json:"next_cursor"`
		}
		if _, err := c.request(ctx, "GET", "/auth_configs", q, nil, &page); err != nil {
			return nil, err
		}
		for _, a := range page.Items {
			if strings.EqualFold(a.Status, "ENABLED") && identifier.MatchString(a.Toolkit.Slug) && identifier.MatchString(a.ID) && identifier.MatchString(a.Scheme) {
				slug := strings.ToLower(a.Toolkit.Slug)
				config := authConfig{ID: a.ID, Scheme: strings.ToUpper(a.Scheme), Managed: a.Managed}
				// A scoped sign-in is some tools' only, never the app's usual one.
				if strings.HasPrefix(a.Name, scopedPrefix) {
					if a.Managed {
						scoped[a.Name] = config
					}
					continue
				}
				// Stable across upstream page ordering when an app has several
				// enabled configs. The grant and hosted session pin this one.
				if old, ok := m[slug]; !ok || a.ID < old.ID {
					m[slug] = config
				}
			}
		}
		if page.Next == "" || page.Next == cursor {
			c.mu.Lock()
			c.configured, c.scoped, c.readAt = m, scoped, now
			c.mu.Unlock()
			return m, nil
		}
		cursor = page.Next
	}
	return nil, connector.ErrDefinition
}

func (c *Client) Platform() connector.Platform { return connector.Platform{Name: "Composio", URL: API} }

var _ connector.Provider = (*Client)(nil)

var identifier = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,255}$`)

func (c *Client) request(ctx context.Context, method, path string, q url.Values, body, out any) (int, error) {
	return c.requestGuard(ctx, method, path, q, body, out, nil)
}
func (c *Client) requestGuard(ctx context.Context, method, path string, q url.Values, body, out any, live func() bool) (int, error) {
	if c.Secret == nil {
		return 0, connector.ErrUnavailable
	}
	key, err := c.Secret(ctx)
	if err != nil || strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n\x00") {
		return 0, connector.ErrUnavailable
	}
	var raw []byte
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			return 0, connector.ErrUnavailable
		}
	}
	target := API + path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(raw))
	if err != nil {
		return 0, connector.ErrUnavailable
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	client := *hc
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// No application retries: a POST with a lost answer must not be sent again.
	if live != nil && !live() {
		return 0, connector.ErrPermit
	}
	call := &connector.CallError{Provider: "composio", Call: method + " " + path}
	res, err := client.Do(req)
	if err != nil {
		return 0, call
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(b) > maxResponse {
		return res.StatusCode, connector.ErrUnavailable
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		call.Status = res.StatusCode
		call.Message = connector.Reason(b, key)
		return res.StatusCode, call
	}
	encodedKey, _ := json.Marshal(key)
	b = bytes.ReplaceAll(b, encodedKey[1:len(encodedKey)-1], []byte("[redacted]"))
	if out != nil && json.Unmarshal(b, out) != nil {
		return res.StatusCode, connector.ErrUnavailable
	}
	return res.StatusCode, nil
}

type wireApp struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	Meta struct {
		Description string `json:"description"`
		Logo        string `json:"logo"`
	} `json:"meta"`
	// How the provider signs people in to it: the schemes it manages with
	// its own credentials, every scheme it takes, and whether none is needed.
	ManagedSchemes []string `json:"composio_managed_auth_schemes"`
	AuthSchemes    []string `json:"auth_schemes"`
	NoAuth         bool     `json:"no_auth"`
}

func (a wireApp) app() (connector.App, error) {
	if !identifier.MatchString(a.Slug) || strings.TrimSpace(a.Name) == "" || len(a.Name) > 100 {
		return connector.App{}, connector.ErrDefinition
	}
	icon := a.Meta.Logo
	if u, err := url.Parse(icon); err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		icon = ""
	}
	return connector.App{Slug: a.Slug, Name: a.Name, Description: a.Meta.Description, Icon: icon}, nil
}

// keySchemes are sign-ins the provider's hosted page collects from the owner
// (a key or token), with no developer credentials of anyone's behind them.
var keySchemes = map[string]bool{"API_KEY": true, "BEARER_TOKEN": true, "BASIC": true}

// setUp says how the app's sign-in stands (kiff/planque#87): ready when the
// project has an enabled sign-in for it; on demand when the provider signs
// people in with its own credentials, takes only a key or token, or needs
// no sign-in; needs setup otherwise. The scheme is the one a sign-in set up
// on demand will have, for the words the owner reads before it exists.
func (a wireApp) setUp(app *connector.App, config authConfig, ok bool) {
	if ok {
		app.AuthConfig, app.AuthScheme, app.Setup, app.Managed = config.ID, config.Scheme, connector.SetupReady, config.Managed
		return
	}
	schemes := func(list []string) []string {
		out := []string{}
		for _, s := range list {
			if s = strings.ToUpper(strings.TrimSpace(s)); identifier.MatchString(s) {
				out = append(out, s)
			}
		}
		return out
	}
	// Managed here: the sign-in set up on demand will be the provider's own.
	if managed := schemes(a.ManagedSchemes); len(managed) > 0 {
		app.AuthScheme, app.Setup, app.Managed = managed[0], connector.SetupOnDemand, true
		for _, s := range managed {
			if s == "OAUTH2" {
				app.AuthScheme = s
			}
		}
		return
	}
	if a.NoAuth {
		app.AuthScheme, app.Setup = "NO_AUTH", connector.SetupOnDemand
		return
	}
	all := schemes(a.AuthSchemes)
	for _, s := range all {
		if keySchemes[s] {
			app.AuthScheme, app.Setup = s, connector.SetupOnDemand
			return
		}
	}
	app.Setup = connector.SetupNeedsSetup
	if len(all) > 0 {
		app.AuthScheme = all[0]
	}
}

// opensOn is whether an app is on the list Connect apps opens on, with no
// search: its sign-in is set up, or the provider manages the sign-in and sets
// it up on the owner's pick. An app that signs in by a key the owner hasn't
// given, one with no sign-in, and one that needs an operator's own developer
// credentials are found by a search, each saying how it is set up.
func opensOn(app connector.App) bool {
	return app.Setup == connector.SetupReady || app.Setup == connector.SetupOnDemand && app.Managed
}

// catalogPages bounds the upstream pages one catalog read walks, at
// catalogLimit apps each (the provider's maximum): the whole catalog is
// usually one page. A read that stops at the bound with pages left says so
// (Page.Partial), so an app that wasn't seen isn't taken as absent.
const catalogPages, catalogLimit = 10, 1000

func (c *Client) Catalog(ctx context.Context, search, cursor string) (connector.Page[connector.App], error) {
	if len(search) > 200 || len(cursor) > 4096 {
		return connector.Page[connector.App]{}, connector.ErrDefinition
	}
	setUp, err := c.signInSetUp(ctx)
	if err != nil {
		return connector.Page[connector.App]{}, err
	}
	// The first page with no search is what every Connect apps opens on:
	// kept for firstKept under the sign-ins it was filtered with, here and,
	// with Pages, for every instance. A sign-in set up or removed changes the
	// key, so it shows at once; an app the provider newly lists shows within
	// firstKept.
	first := search == "" && cursor == ""
	key := ""
	if first {
		key = signInsKey(setUp)
		now := c.now()
		c.mu.Lock()
		cached, ok := c.firstPage, c.firstKey == key && !c.firstAt.IsZero() && fresh(c.firstAt, now)
		c.mu.Unlock()
		if ok {
			return cached, nil
		}
		if kept, at, ok := c.keptFirstPage(ctx, key, now); ok {
			c.mu.Lock()
			c.firstPage, c.firstKey, c.firstAt = kept, key, at
			c.mu.Unlock()
			return kept, nil
		}
	}
	// With no search, the list Connect apps opens on: every app with a
	// sign-in set up, and every app the provider signs people in to with its
	// own credentials, set up on the owner's pick (opensOn). A search finds
	// every app, each saying how it can be set up (kiff/planque#87).
	every := search != ""
	result := connector.Page[connector.App]{Items: []connector.App{}}
	for range catalogPages {
		q := url.Values{"limit": {strconv.Itoa(catalogLimit)}, "sort_by": {"alphabetically"}, "include_deprecated": {"false"}}
		if search != "" {
			q.Set("search", search)
		}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page struct {
			Items []json.RawMessage `json:"items"`
			Next  string            `json:"next_cursor"`
		}
		if _, err := c.request(ctx, "GET", "/toolkits", q, nil, &page); err != nil {
			return connector.Page[connector.App]{}, err
		}
		if len(page.Items) > catalogLimit || len(page.Next) > 4096 || page.Next != "" && page.Next == cursor {
			return result, connector.ErrDefinition
		}
		for _, raw := range page.Items {
			var a wireApp
			if json.Unmarshal(raw, &a) != nil {
				result.Skipped++
				continue
			}
			app, err := a.app()
			if err != nil {
				result.Skipped++
				continue
			}
			config, ok := setUp[strings.ToLower(app.Slug)]
			a.setUp(&app, config, ok)
			if !every && !opensOn(app) {
				continue
			}
			result.Items = append(result.Items, app)
		}
		result.Next, cursor = page.Next, page.Next
		if page.Next == "" {
			break
		}
	}
	result.Partial = result.Next != ""
	// An empty first page is never kept, here or for every instance: the
	// next open reads the catalog again rather than show no apps for an hour.
	if first && len(result.Items) > 0 {
		at := c.now()
		c.mu.Lock()
		c.firstPage, c.firstKey, c.firstAt = result, key, at
		c.mu.Unlock()
		c.keepFirstPage(ctx, key, result, at)
	}
	return result, nil
}

// firstKept is how long the unsearched first catalog page is answered from
// what was read before: the sign-ins it's filtered with are still read every
// configuredFor, and a change to them is a new key, so only an app the
// provider newly lists waits for it.
const firstKept = time.Hour

// firstKeptMax bounds the kept page's stored size (gzip), under the store's
// item limit: a larger page is kept in this instance only.
const firstKeptMax = 300 << 10

// pkCatalog is the store's partition for the provider's kept catalog pages:
// the project's, never an account's, since the page depends only on the
// project's sign-ins.
const pkCatalog = "composio-catalog"

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// fresh says whether a page read at at may still be answered at now: under
// firstKept old, and not read in the future.
func fresh(at, now time.Time) bool {
	return !at.After(now.Add(time.Minute)) && now.Sub(at) < firstKept
}

// signInsKey is what the first page was filtered with: each toolkit's chosen
// sign-in (its id, scheme and whether it's the provider's own), in order.
func signInsKey(setUp map[string]authConfig) string {
	slugs := make([]string, 0, len(setUp))
	for slug := range setUp {
		slugs = append(slugs, slug)
	}
	slices.Sort(slugs)
	h := sha256.New()
	for _, slug := range slugs {
		a := setUp[slug]
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%t\n", slug, a.ID, a.Scheme, a.Managed)
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// keptApp is an App as kept: with the sign-in fields the page's JSON leaves
// out, so a kept page is the page that was read.
type keptApp struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	AuthConfig  string `json:"auth_config,omitempty"`
	AuthScheme  string `json:"auth_scheme,omitempty"`
	Setup       string `json:"setup,omitempty"`
	Managed     bool   `json:"managed,omitempty"`
}

type keptPage struct {
	Key     string    `json:"key"`
	At      int64     `json:"at"`
	Items   []keptApp `json:"items"`
	Next    string    `json:"next,omitempty"`
	Skipped int       `json:"skipped,omitempty"`
	Partial bool      `json:"partial,omitempty"`
}

// keptFirstPage reads the first page an instance kept for key. Anything
// short of a whole, fresh page for this key, a read error included, is a
// miss, and the provider is read as before.
func (c *Client) keptFirstPage(ctx context.Context, key string, now time.Time) (connector.Page[connector.App], time.Time, bool) {
	miss := func() (connector.Page[connector.App], time.Time, bool) {
		return connector.Page[connector.App]{}, time.Time{}, false
	}
	if c.Pages == nil {
		return miss()
	}
	it, ok, err := c.Pages.Get(ctx, pkCatalog, "first#"+key)
	if err != nil || !ok {
		return miss()
	}
	zr, err := gzip.NewReader(bytes.NewReader(it.Doc))
	if err != nil {
		return miss()
	}
	var kept keptPage
	if err := json.NewDecoder(io.LimitReader(zr, maxResponse)).Decode(&kept); err != nil || kept.Key != key || len(kept.Items) == 0 {
		return miss()
	}
	at := time.Unix(kept.At, 0)
	if !fresh(at, now) {
		return miss()
	}
	page := connector.Page[connector.App]{Items: make([]connector.App, 0, len(kept.Items)), Next: kept.Next, Skipped: kept.Skipped, Partial: kept.Partial}
	for _, a := range kept.Items {
		page.Items = append(page.Items, connector.App{Slug: a.Slug, Name: a.Name, Description: a.Description, Icon: a.Icon,
			AuthConfig: a.AuthConfig, AuthScheme: a.AuthScheme, Setup: a.Setup, Managed: a.Managed})
	}
	return page, at, true
}

// keepFirstPage keeps the page read for key for every instance. A failed or
// too large write leaves it in this instance only.
func (c *Client) keepFirstPage(ctx context.Context, key string, page connector.Page[connector.App], at time.Time) {
	if c.Pages == nil {
		return
	}
	kept := keptPage{Key: key, At: at.Unix(), Items: make([]keptApp, 0, len(page.Items)), Next: page.Next, Skipped: page.Skipped, Partial: page.Partial}
	for _, a := range page.Items {
		kept.Items = append(kept.Items, keptApp{Slug: a.Slug, Name: a.Name, Description: a.Description, Icon: a.Icon,
			AuthConfig: a.AuthConfig, AuthScheme: a.AuthScheme, Setup: a.Setup, Managed: a.Managed})
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if json.NewEncoder(zw).Encode(kept) != nil || zw.Close() != nil || buf.Len() > firstKeptMax {
		return
	}
	_ = c.Pages.Put(ctx, store.Item{PK: pkCatalog, SK: "first#" + key, Doc: buf.Bytes(), TTL: at.Add(2 * firstKept).Unix()}, store.Cond{})
}
func (c *Client) App(ctx context.Context, id string) (connector.App, error) {
	if !identifier.MatchString(id) {
		return connector.App{}, connector.ErrDefinition
	}
	setUp, err := c.signInSetUp(ctx)
	if err != nil {
		return connector.App{}, err
	}
	var a wireApp
	if status, err := c.request(ctx, "GET", "/toolkits/"+id, nil, nil, &a); err != nil {
		// An app the provider doesn't have can't be set up or connected here.
		if status == http.StatusNotFound {
			return connector.App{}, connector.ErrNotSetUp
		}
		return connector.App{}, err
	}
	if a.Slug != id {
		return connector.App{}, connector.ErrDefinition
	}
	app, err := a.app()
	config, ok := setUp[strings.ToLower(id)]
	a.setUp(&app, config, ok)
	return app, err
}

// SetUp sets up an app's sign-in on the owner's pick (kiff/planque#87): one
// auth config with nothing of ours in it. For an app the provider signs
// people in to with its own credentials, the managed kind, taken only when
// the provider says it manages it. For one that takes a key or token, or
// needs no sign-in, one of that scheme with no credentials, taken only as
// that scheme and not managed: the owner gives their key on the provider's
// page. The sign-in is then pinned by every grant as a pre-set app's is. The cached sign-ins take it at once, and the
// first catalog page is read again, so the app is offered from now on.
func (c *Client) SetUp(ctx context.Context, id string) (connector.App, error) {
	if !identifier.MatchString(id) {
		return connector.App{}, connector.ErrDefinition
	}
	// The sign-ins are read afresh first: one another instance set up a
	// moment ago is taken as it is, not made twice.
	c.mu.Lock()
	c.readAt = time.Time{}
	c.mu.Unlock()
	app, err := c.App(ctx, id)
	if err != nil {
		return connector.App{}, err
	}
	if app.Setup == connector.SetupReady {
		return app, nil
	}
	if app.Setup != connector.SetupOnDemand {
		return connector.App{}, connector.ErrNotSetUp
	}
	var made struct {
		Toolkit struct {
			Slug string `json:"slug"`
		} `json:"toolkit"`
		Config struct {
			ID      string `json:"id"`
			Scheme  string `json:"auth_scheme"`
			Managed bool   `json:"is_composio_managed"`
		} `json:"auth_config"`
	}
	// The provider's own sign-in when it has one; else, for an app that takes
	// a key or token or needs no sign-in, one of its scheme with no
	// credentials of ours: the owner gives their key on the provider's page.
	config := map[string]any{"type": "use_composio_managed_auth"}
	if !app.Managed {
		config = map[string]any{"type": "use_custom_auth", "authScheme": app.AuthScheme, "credentials": map[string]any{}}
	}
	body := map[string]any{"toolkit": map[string]string{"slug": id}, "auth_config": config}
	if _, err := c.request(ctx, "POST", "/auth_configs", nil, body, &made); err != nil {
		return connector.App{}, err
	}
	scheme := strings.ToUpper(made.Config.Scheme)
	if !strings.EqualFold(made.Toolkit.Slug, id) || made.Config.Managed != app.Managed || !identifier.MatchString(made.Config.ID) || !identifier.MatchString(scheme) ||
		!app.Managed && scheme != app.AuthScheme {
		return connector.App{}, connector.ErrDefinition
	}
	pinned := authConfig{ID: made.Config.ID, Scheme: scheme, Managed: app.Managed}
	// The sign-ins handed out by signInSetUp are read without the lock, so
	// the map they hold is never written: a new map takes its place.
	c.mu.Lock()
	next := make(map[string]authConfig, len(c.configured)+1)
	for k, v := range c.configured {
		next[k] = v
	}
	if old, ok := next[strings.ToLower(id)]; !ok || pinned.ID < old.ID {
		next[strings.ToLower(id)] = pinned
	}
	pinned = next[strings.ToLower(id)]
	c.configured = next
	c.firstAt = time.Time{}
	c.mu.Unlock()
	app.AuthConfig, app.AuthScheme, app.Setup, app.Managed = pinned.ID, pinned.Scheme, connector.SetupReady, pinned.Managed
	return app, nil
}

// Scope finds the narrowest sign-in to app's provider-managed sign-in that
// covers tools (gap 5 of kiff/tafs#476), for an app whose sign-in asks for
// Google's scopes only: any other keeps its usual one (ErrUnscoped). It reads the app's managed scope
// ceiling and the scopes always asked, asks the provider which of the
// ceiling's scopes the tools need at least, and pins a managed sign-in that
// asks only for those: made once per app and scope set, and found again by
// its name. A new one is paid from the allowance first. ErrUnscoped for
// anything it can't do, so the caller keeps the app's usual sign-in.
func (c *Client) Scope(ctx context.Context, app connector.App, tools []string, budget connector.Allowance) (connector.Scoped, error) {
	if !app.Managed || app.AuthScheme != "OAUTH2" || !identifier.MatchString(app.Slug) {
		return connector.Scoped{}, connector.ErrUnscoped
	}
	for _, t := range tools {
		if !identifier.MatchString(t) {
			return connector.Scoped{}, connector.ErrDefinition
		}
	}
	ceiling, always, err := c.ceiling(ctx, app)
	if err != nil {
		return connector.Scoped{}, connector.ErrUnscoped
	}
	if len(ceiling) == 0 {
		return connector.Scoped{}, connector.ErrUnscoped
	}
	// Narrowed only where the provider's rules require it: Google's scopes,
	// whose consent screen and review weigh each one. Any other app keeps its
	// usual sign-in, with its full access, and the taf's Card decides what it
	// may do with it (the owner's rule: "flexible but responsible").
	if !slices.ContainsFunc(ceiling, googleScope) {
		return connector.Scoped{}, connector.ErrUnscoped
	}
	// No tools named: nothing to narrow to, but never the usual sign-in's personal data.
	if len(tools) == 0 {
		return c.wide(ctx, app, tools, ceiling, always, budget)
	}
	// Each tool's narrowest scope, from its own list, when every one is known:
	// the provider's recommendation can be wider (14 Nov: full mail access for
	// two Gmail reads that run on gmail.readonly).
	if least, wider := c.narrowest(ctx, app, tools, ceiling); len(least) > 0 {
		id, err := c.pin(ctx, app, least, budget)
		if err != nil {
			return connector.Scoped{}, unpinned(ceiling, err)
		}
		return connector.Scoped{AuthConfig: id, Scopes: cleanScopes(append(slices.Clone(least), always...)), Wide: wider}, nil
	}
	var rec struct {
		Scopes struct {
			Least []string `json:"least_privilege"`
		} `json:"scopes"`
	}
	body := map[string]any{"tools": tools, "auth_scheme": "OAUTH2", "available_scopes": ceiling}
	// A tool its ceiling can't cover (scope_not_available), or the beta
	// failing: wide, the app's usual access less the personal data its
	// usual sign-in asks for (14 Nov: a drafts-only Gmail taf's sign-in
	// asked for a date of birth, addresses, phone numbers and contacts).
	if _, err := c.request(ctx, "POST", "/toolkits/"+app.Slug+"/scopes/recommended", nil, body, &rec); err != nil {
		return c.wide(ctx, app, tools, ceiling, always, budget)
	}
	least := cleanScopes(rec.Scopes.Least)
	if len(least) == 0 || slices.ContainsFunc(least, func(s string) bool { return !slices.Contains(ceiling, s) }) {
		return c.wide(ctx, app, tools, ceiling, always, budget)
	}
	id, err := c.pin(ctx, app, least, budget)
	if err != nil {
		return connector.Scoped{}, unpinned(ceiling, err)
	}
	// A recommendation with a scope breadth ranks is one narrowest couldn't
	// check tool by tool, and the provider's can be wider than the tools
	// need, so it is never said to be only what they need (14 Nov: two Gmail
	// reads were asked full mail access under "only what this taf's actions
	// need"). Scopes breadth doesn't rank are the provider's to say.
	wide := slices.ContainsFunc(least, func(s string) bool { return slices.Contains(breadth, s) })
	return connector.Scoped{AuthConfig: id, Scopes: cleanScopes(append(slices.Clone(least), always...)), Wide: wide}, nil
}

// unpinned is why no narrower sign-in could be set up (err): ErrPersonal
// when the usual one, the only one left, would ask for personal data.
func unpinned(ceiling []string, err error) error {
	if slices.ContainsFunc(ceiling, personalScope) {
		return fmt.Errorf("%w: %w", connector.ErrPersonal, err)
	}
	return connector.ErrUnscoped
}

// wide is app's sign-in when it can't be narrowed to the tools: its managed
// ceiling less the personal scopes (personalScope), pinned as a sign-in of
// its own, and said to be wide. A personal scope stays when a tool asked
// can run on nothing else (finding people, reading contacts): one of those
// it accepts, read-only when it can be. ErrUnscoped when a tool asked can't
// be read, when that leaves out nothing (the usual sign-in is then as
// narrow), or when nothing is left.
func (c *Client) wide(ctx context.Context, app connector.App, tools, ceiling, always []string, budget connector.Allowance) (connector.Scoped, error) {
	if !slices.ContainsFunc(ceiling, personalScope) {
		return connector.Scoped{}, connector.ErrUnscoped
	}
	// The tools asked, as the provider lists them: only their scopes count
	// here (each definition is checked when it's bound).
	var items []wireTool
	keep := []string{}
	if len(tools) > 0 {
		var err error
		if items, err = c.listed(ctx, app, tools); err != nil {
			return connector.Scoped{}, unpinned(ceiling, err)
		}
	}
	for _, slug := range tools {
		i := slices.IndexFunc(items, func(w wireTool) bool { return strings.EqualFold(w.Slug, slug) })
		if i < 0 {
			return connector.Scoped{}, unpinned(ceiling, errors.New("the provider didn't list "+slug))
		}
		if s := personalOnly(cleanScopes(items[i].Scopes), ceiling); s != "" && !slices.Contains(keep, s) {
			keep = append(keep, s)
		}
	}
	plain := slices.DeleteFunc(slices.Clone(ceiling), func(s string) bool { return personalScope(s) && !slices.Contains(keep, s) })
	if len(plain) == len(ceiling) {
		return connector.Scoped{}, connector.ErrUnscoped
	}
	if len(plain) == 0 {
		return connector.Scoped{}, unpinned(ceiling, errors.New("only personal scopes are offered"))
	}
	id, err := c.pin(ctx, app, plain, budget)
	if err != nil {
		return connector.Scoped{}, unpinned(ceiling, err)
	}
	return connector.Scoped{AuthConfig: id, Scopes: cleanScopes(append(slices.Clone(plain), slices.DeleteFunc(slices.Clone(always), personalScope)...)), Wide: true}, nil
}

// ceiling is app's managed sign-in's scopes: those it may ask for (ceiling)
// and those always asked (always), as the provider lists them.
func (c *Client) ceiling(ctx context.Context, app connector.App) (ceiling, always []string, err error) {
	if !app.Managed || app.AuthScheme != "OAUTH2" || !identifier.MatchString(app.Slug) {
		return nil, nil, connector.ErrUnscoped
	}
	var kit struct {
		Managed []struct {
			Mode   string `json:"mode"`
			Scopes struct {
				Available []string `json:"available"`
			} `json:"scopes"`
		} `json:"composio_managed_auth"`
		Details []struct {
			Mode     string   `json:"mode"`
			Required []string `json:"required_scopes"`
		} `json:"auth_config_details"`
	}
	if _, err := c.request(ctx, "GET", "/toolkits/"+app.Slug, nil, nil, &kit); err != nil {
		return nil, nil, err
	}
	for _, m := range kit.Managed {
		if strings.EqualFold(m.Mode, "OAUTH2") {
			ceiling = cleanScopes(m.Scopes.Available)
		}
	}
	for _, d := range kit.Details {
		if strings.EqualFold(d.Mode, "OAUTH2") {
			always = cleanScopes(d.Required)
		}
	}
	return ceiling, always, nil
}

// readOnlyScopes are the scopes a direct Connect, with no taf, signs in with:
// Google's read-only ones, and Drive's files the person picks (drive.file),
// never drive.readonly, which reads every file.
var readOnlyScopes = []string{
	"https://www.googleapis.com/auth/gmail.readonly",
	"https://www.googleapis.com/auth/spreadsheets.readonly",
	"https://www.googleapis.com/auth/documents.readonly",
	"https://www.googleapis.com/auth/calendar.events.readonly",
	"https://www.googleapis.com/auth/calendar.readonly",
	"https://www.googleapis.com/auth/drive.file",
}

// ScopeReadOnly is app's sign-in for a direct Connect, with no taf (the
// owner, 18 Dec: Connected apps connects directly; Google's own apps sign in
// read-only that way, and a taf that needs more signs in again): the read-only
// scopes of its managed ceiling (readOnlyScopes), pinned as a sign-in of its
// own. ErrNoReadOnly when the ceiling has none; ErrUnscoped for an app that
// isn't Google's, which keeps its usual sign-in.
func (c *Client) ScopeReadOnly(ctx context.Context, app connector.App, budget connector.Allowance) (connector.Scoped, error) {
	ceiling, always, err := c.ceiling(ctx, app)
	if err != nil || !slices.ContainsFunc(ceiling, googleScope) {
		return connector.Scoped{}, connector.ErrUnscoped
	}
	read := slices.DeleteFunc(slices.Clone(ceiling), func(s string) bool { return !slices.Contains(readOnlyScopes, s) })
	if len(read) == 0 {
		return connector.Scoped{}, connector.ErrNoReadOnly
	}
	id, err := c.pin(ctx, app, read, budget)
	if err != nil {
		return connector.Scoped{}, fmt.Errorf("%w: %w", connector.ErrNoReadOnly, err)
	}
	return connector.Scoped{AuthConfig: id, Scopes: cleanScopes(append(read, slices.DeleteFunc(slices.Clone(always), personalScope)...))}, nil
}

// breadth is the reviewed order of the scopes narrowest picks from, narrowest
// first: Google's, by what each lets an app do. A scope not here is never
// picked; drive.file and gmail.metadata aren't here, since a tool listing them
// may still need more than they give.
var breadth = []string{
	"https://www.googleapis.com/auth/gmail.readonly",
	"https://www.googleapis.com/auth/gmail.compose",
	"https://www.googleapis.com/auth/gmail.modify",
	"https://mail.google.com/",
	"https://www.googleapis.com/auth/spreadsheets.readonly",
	"https://www.googleapis.com/auth/spreadsheets",
	"https://www.googleapis.com/auth/documents.readonly",
	"https://www.googleapis.com/auth/documents",
	"https://www.googleapis.com/auth/calendar.events.readonly",
	"https://www.googleapis.com/auth/calendar.readonly",
	"https://www.googleapis.com/auth/calendar.events",
	"https://www.googleapis.com/auth/calendar",
	"https://www.googleapis.com/auth/drive.readonly",
	"https://www.googleapis.com/auth/drive",
}

// beyond maps a scope a write's list names for a resource its write scope
// can't reach to the scope that reaches both. The provider's Calendar create
// lists the calendar's own scopes beside the events' because it reads the
// calendar first: pinned to calendar.events alone, every create got Google's
// 403 "insufficient authentication scopes" (20 Nov). The managed sign-in
// offers no narrower scope that covers both, so such a write takes calendar.
// A read-only scope a write lists stays ignored (a draft lists gmail.readonly
// and runs on gmail.compose): only the resources named here widen it.
var beyond = map[string]string{
	"https://www.googleapis.com/auth/calendar.calendars":          "https://www.googleapis.com/auth/calendar",
	"https://www.googleapis.com/auth/calendar.calendars.readonly": "https://www.googleapis.com/auth/calendar",
}

// narrowest is the scopes tools need, each tool's narrowest one by breadth
// among those it accepts in the ceiling: a read (the provider's tag, or the
// app's reviewed guide's "read") takes a read-only scope when it accepts one; a write never does, whatever its list says (the provider
// lists gmail.readonly for creating a draft, which it can't). Nil when a
// tool can't be read, accepts no scope breadth orders, or accepts only
// personal ones: the recommendation decides then. wider: a tool took a
// wider scope than its narrowest, the ceiling lacking that one (14 Nov: the
// provider's managed Gmail sign-in offers full mail alone, not
// gmail.readonly), so it is never said to be only what the tools need.
func (c *Client) narrowest(ctx context.Context, app connector.App, tools, ceiling []string) (least []string, wider bool) {
	listed, err := c.listed(ctx, app, tools)
	if err != nil {
		return nil, false
	}
	reviewed := guides.Reads(strings.ToLower(app.Slug))
	var out []string
	for _, slug := range tools {
		i := slices.IndexFunc(listed, func(w wireTool) bool { return strings.EqualFold(w.Slug, slug) })
		if i < 0 {
			return nil, false
		}
		t, err := listed[i].tool()
		if err != nil {
			return nil, false
		}
		// A read as the provider tags it, or as the app's reviewed guide marks
		// it when the provider doesn't (14 Nov: two Gmail reads untagged, so
		// full mail): unknown is still a write.
		read := t.ReadOnly || slices.ContainsFunc(reviewed, func(r string) bool { return strings.EqualFold(r, slug) })
		// A write that also lists a resource its write scope can't reach reads
		// that resource too, so it needs the scope that reaches both (beyond).
		floor := -1
		if !read {
			for _, s := range t.Scopes {
				if whole, ok := beyond[s]; ok && slices.Contains(t.Scopes, whole) {
					floor = max(floor, slices.Index(breadth, whole))
				}
			}
		}
		// pick is its narrowest in the ceiling; best, its narrowest at all.
		pick, best := "", ""
		for n, s := range breadth {
			if !slices.Contains(t.Scopes, s) || !read && strings.HasSuffix(s, ".readonly") {
				continue
			}
			if best == "" {
				best = s
			}
			// A scope below the floor isn't one the tool can run on, but a
			// pick above best is still wider than the tool's own narrowest
			// (21 Nov: a Calendar create took calendar and the card said
			// "only what this taf's actions need").
			if n < floor {
				continue
			}
			if slices.Contains(ceiling, s) {
				pick = s
				break
			}
		}
		if pick == "" {
			return nil, false
		}
		if pick != best {
			wider = true
		}
		if !slices.Contains(out, pick) {
			out = append(out, pick)
		}
	}
	return cleanScopes(out), wider
}

// listed is tools as the provider lists them, for their scopes.
func (c *Client) listed(ctx context.Context, app connector.App, tools []string) ([]wireTool, error) {
	var page struct {
		Items []wireTool `json:"items"`
	}
	q := url.Values{"toolkit_slug": {app.Slug}, "tool_slugs": {strings.Join(tools, ",")}, "limit": {"100"}, "include_deprecated": {"false"}}
	if _, err := c.request(ctx, "GET", "/tools", q, nil, &page); err != nil {
		return nil, err
	}
	return page.Items, nil
}

// personal are the scopes that read a person's own data and no app's tool
// needs to sign in: Google's People scopes for a date of birth, addresses,
// phone numbers, other email addresses, gender, organisation, age range,
// language, contacts and the directory. The account's own address
// (userinfo.email, openid) is never among them.
var personal = []string{"user.birthday.read", "user.addresses.read", "user.phonenumbers.read", "user.emails.read",
	"user.gender.read", "user.organization.read", "profile.agerange.read", "profile.language.read",
	"contacts", "contacts.readonly", "contacts.other.readonly", "directory.readonly"}

// personalOnly is the scope to keep for a tool that runs on personal
// scopes alone (each of accepted is personal): one of them in the ceiling,
// read-only when it can be, the narrowest such (contacts.readonly before
// contacts.other.readonly); "" for a tool that runs without one.
func personalOnly(accepted, ceiling []string) string {
	if len(accepted) == 0 || slices.ContainsFunc(accepted, func(s string) bool { return !personalScope(s) }) {
		return ""
	}
	in := slices.DeleteFunc(slices.Clone(accepted), func(s string) bool { return !slices.Contains(ceiling, s) })
	slices.SortFunc(in, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) })
	for _, s := range in {
		if strings.HasSuffix(s, ".readonly") || strings.HasSuffix(s, ".read") {
			return s
		}
	}
	if len(in) > 0 {
		return in[0]
	}
	return ""
}

// googleScope says s is one of Google's OAuth scopes, the only ones Scope
// narrows to.
func googleScope(s string) bool {
	return strings.HasPrefix(s, "https://www.googleapis.com/auth/") || s == "https://mail.google.com/"
}

// personalScope says s reads a person's own data (personal), in Google's URL form.
func personalScope(s string) bool {
	name, ok := strings.CutPrefix(s, "https://www.googleapis.com/auth/")
	return ok && slices.Contains(personal, name)
}

// pin is the managed sign-in to app asking for scopes, made once per app
// and scope set and found again by its name. A new one is paid from the
// allowance first.
func (c *Client) pin(ctx context.Context, app connector.App, scopes []string, budget connector.Allowance) (string, error) {
	sum := sha256.Sum256([]byte(strings.Join(scopes, " ")))
	name := scopedPrefix + strings.ToLower(app.Slug) + "-" + hex.EncodeToString(sum[:8])
	if _, err := c.signInSetUp(ctx); err != nil {
		return "", err
	}
	c.mu.Lock()
	made, ok := c.scoped[name]
	c.mu.Unlock()
	if ok {
		return made.ID, nil
	}
	var out struct {
		Toolkit struct {
			Slug string `json:"slug"`
		} `json:"toolkit"`
		Config struct {
			ID      string `json:"id"`
			Scheme  string `json:"auth_scheme"`
			Managed bool   `json:"is_composio_managed"`
		} `json:"auth_config"`
	}
	// A new sign-in at the provider costs the account as an on-demand set-up does.
	if budget.Take != nil {
		if err := budget.Take(ctx); err != nil {
			return "", err
		}
	}
	giveBack := func() {
		if budget.GiveBack != nil {
			budget.GiveBack(ctx)
		}
	}
	config := map[string]any{"type": "use_composio_managed_auth", "name": name, "credentials": map[string]any{"scopes": scopes}}
	if _, err := c.request(ctx, "POST", "/auth_configs", nil, map[string]any{"toolkit": map[string]string{"slug": app.Slug}, "auth_config": config}, &out); err != nil {
		giveBack()
		return "", err
	}
	if !strings.EqualFold(out.Toolkit.Slug, app.Slug) || !out.Config.Managed || !identifier.MatchString(out.Config.ID) || !strings.EqualFold(out.Config.Scheme, "OAUTH2") {
		giveBack()
		return "", connector.ErrUnscoped
	}
	c.mu.Lock()
	next := make(map[string]authConfig, len(c.scoped)+1)
	for k, v := range c.scoped {
		next[k] = v
	}
	next[name] = authConfig{ID: out.Config.ID, Scheme: "OAUTH2", Managed: true}
	c.scoped = next
	c.mu.Unlock()
	return out.Config.ID, nil
}

// cleanScopes is scopes trimmed, without empty or repeated ones, sorted.
func cleanScopes(scopes []string) []string {
	out := []string{}
	for _, s := range scopes {
		if s = strings.TrimSpace(s); s != "" && len(s) <= 512 && !strings.ContainsAny(s, " \t\r\n") && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

// linkHosts serve the provider's hosted sign-in page; it moved from app. to
// connect. and both are accepted.
var linkHosts = map[string]bool{"app.composio.dev": true, "connect.composio.dev": true}

func (c *Client) Authorize(ctx context.Context, id connector.Identity, alias, callback string) (connector.Authorization, error) {
	if !identifier.MatchString(id.User) || !identifier.MatchString(id.Toolkit) || !identifier.MatchString(alias) || id.AuthConfig != "" && !identifier.MatchString(id.AuthConfig) {
		return connector.Authorization{}, connector.ErrDefinition
	}
	u, err := url.Parse(callback)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return connector.Authorization{}, connector.ErrDefinition
	}
	var s struct {
		ID     string `json:"session_id"`
		Config struct {
			User        string            `json:"user_id"`
			AuthConfigs map[string]string `json:"auth_configs"`
		} `json:"config"`
	}
	body := map[string]any{"user_id": id.User, "toolkits": map[string]any{"enable": []string{id.Toolkit}},
		"manage_connections": map[string]any{"enable": true, "enable_wait_for_connections": false, "enable_connection_removal": false},
		"multi_account":      map[string]any{"enable": true, "require_explicit_selection": true},
		"execute":            map[string]any{"enable_multi_execute": false}, "workbench": map[string]any{"enable": false}}
	if id.AuthConfig != "" {
		body["auth_configs"] = map[string]string{id.Toolkit: id.AuthConfig}
	}
	if _, err := c.request(ctx, "POST", "/tool_router/session", nil, body, &s); err != nil {
		return connector.Authorization{}, err
	}
	if !identifier.MatchString(s.ID) || s.Config.User != id.User {
		return connector.Authorization{}, connector.ErrAccount
	}
	if id.AuthConfig != "" && s.Config.AuthConfigs[id.Toolkit] != id.AuthConfig {
		return connector.Authorization{}, connector.ErrDefinition
	}
	var link struct {
		Account string `json:"connected_account_id"`
		URL     string `json:"redirect_url"`
	}
	if _, err := c.request(ctx, "POST", "/tool_router/session/"+s.ID+"/link", nil, map[string]string{"toolkit": id.Toolkit, "alias": alias, "callback_url": callback}, &link); err != nil {
		return connector.Authorization{}, err
	}
	target, err := url.Parse(link.URL)
	if err != nil || target.Scheme != "https" || target.User != nil || !linkHosts[target.Host] || !strings.HasPrefix(target.Path, "/link/") || !identifier.MatchString(link.Account) {
		return connector.Authorization{}, connector.ErrDefinition
	}
	return connector.Authorization{Session: s.ID, Account: link.Account, URL: link.URL}, nil
}

// accountNotFound: the provider's answer names a connected account and says it isn't found, as its own words for
// that account; a route's or an edge's "Not Found" names none.
func accountNotFound(err error) bool {
	var call *connector.CallError
	if !errors.As(err, &call) {
		return false
	}
	m := strings.ToLower(call.Message)
	named := strings.Contains(m, "connected account") || strings.Contains(m, "connected_account") || strings.Contains(m, "connectedaccount")
	return named && (strings.Contains(m, "not found") || strings.Contains(m, "notfound") || strings.Contains(m, "not_found"))
}

func (c *Client) Account(ctx context.Context, id string) (connector.Account, error) {
	if !identifier.MatchString(id) || id == "instant_account" {
		return connector.Account{}, connector.ErrAccount
	}
	var a struct {
		ID      string `json:"id"`
		User    string `json:"user_id"`
		Status  string `json:"status"`
		Toolkit struct {
			Slug string `json:"slug"`
		} `json:"toolkit"`
		// The vendor account's name, where the provider keeps it readable;
		// its id and mode it redacts.
		Data  map[string]json.RawMessage `json:"data"`
		State struct {
			Val map[string]json.RawMessage `json:"val"`
		} `json:"state"`
	}
	if status, err := c.request(ctx, "GET", "/connected_accounts/"+id, nil, nil, &a); err != nil {
		// The provider says it no longer has the account (deleted on its side, or expired there): its sign-in can't
		// be used again, so it's ErrAccount, and every connection on it asks to sign in again, never "unavailable"
		// until its taf's schedule gives up (an Outlook taf's checks, 17 Nov). Only when its answer says so: a 404
		// from a moved route or an edge ("Not Found", a page, nothing) ends no one's sign-in.
		if status == http.StatusNotFound && accountNotFound(err) {
			return connector.Account{}, connector.ErrAccount
		}
		return connector.Account{}, err
	}
	if a.ID != id || !identifier.MatchString(a.User) || !identifier.MatchString(a.Toolkit.Slug) {
		return connector.Account{}, connector.ErrAccount
	}
	name := ""
	for _, m := range []map[string]json.RawMessage{a.Data, a.State.Val} {
		for _, k := range []string{"displayName", "display_name"} {
			if v, ok := m[k]; ok && name == "" {
				if n := connector.Reason(v); n != "REDACTED" {
					name = n
				}
			}
		}
	}
	return connector.Account{ID: a.ID, User: a.User, Toolkit: a.Toolkit.Slug, Status: a.Status, Name: name, Scopes: grantedScopes(a.Data, a.State.Val)}, nil
}

// grantedScopes are the scopes the vendor's token answer granted, where the
// provider keeps them readable on the connected account ("scope", as OAuth
// gives it, space-separated; or a list under "scopes"); nil when it doesn't.
func grantedScopes(fields ...map[string]json.RawMessage) []string {
	for _, m := range fields {
		for _, k := range []string{"scope", "scopes"} {
			v, ok := m[k]
			if !ok {
				continue
			}
			var one string
			var list []string
			switch {
			case json.Unmarshal(v, &one) == nil && one != "REDACTED":
				list = strings.FieldsFunc(one, func(r rune) bool { return r == ' ' || r == ',' })
			case json.Unmarshal(v, &list) == nil:
			}
			if scopes := cleanScopes(list); len(scopes) > 0 && len(scopes) <= 100 {
				return scopes
			}
		}
	}
	return nil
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
		Success bool   `json:"success"`
		Job     string `json:"revoke_job_id"`
	}
	_, err = c.request(ctx, "DELETE", "/connected_accounts/"+account, url.Values{"revoke_on_delete": {"true"}}, nil, &receipt)
	if err != nil || !receipt.Success {
		return connector.Revocation{}, connector.ErrUnavailable
	}
	// A successful delete disables this exact connection immediately. The
	// upstream revocation is a separate background job, never claimed done.
	return connector.Revocation{Disabled: true, Pending: true, Job: receipt.Job}, nil
}
