package composio

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/jcs"
)

var pinnedVersion = regexp.MustCompile(`^[0-9]{8}_[0-9]{2,6}$`)

type wireTool struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Toolkit     struct {
		Slug string `json:"slug"`
	} `json:"toolkit"`
	Version    string          `json:"version"`
	Input      json.RawMessage `json:"input_parameters"`
	Tags       []string        `json:"tags"`
	Scopes     []string        `json:"scopes"`
	Deprecated bool            `json:"is_deprecated"`
	Output     json.RawMessage `json:"output_parameters"`
}

func (w wireTool) tool() (connector.Tool, error) {
	schema, err := inputSchema(w.Input)
	if err != nil {
		return connector.Tool{}, err
	}
	t := connector.Tool{Slug: w.Slug, Toolkit: w.Toolkit.Slug, Version: w.Version, Name: w.Name, Description: w.Description, InputSchema: schema, Scopes: w.Scopes}
	// A response schema sent but too big to keep, or not JSON, is kept as
	// unread, never dropped: dropped, it would read as no schema at all, and
	// a read whose answer hands out access would go as a read.
	if len(w.Output) > 0 {
		if len(w.Output) <= 256<<10 && json.Valid(w.Output) {
			t.Output = relayed(w.Output)
		} else {
			t.Output = connector.UnreadOutput
		}
	}
	// The provider's read-only tag, as it sent it: only a hint, which KIFF's
	// classing reads beside the tool's name, words and schemas. planque marks
	// the tool read-only only where KIFF classes it a read (planque's
	// markReads), never on the tag alone.
	t.ReadOnly = slices.Contains(w.Tags, "readOnlyHint")
	if !pinnedVersion.MatchString(w.Version) || w.Deprecated || len(w.Description) > 20000 {
		return connector.Tool{}, connector.ErrDefinition
	}
	return t, t.Validate()
}

// Both the JSON Schema representation and the documented flat parameter
// representation retain their constraints. Property names are never treated
// as schema keywords while converting the latter.
func inputSchema(raw json.RawMessage) (json.RawMessage, error) {
	var root map[string]json.RawMessage
	if len(raw) > 64<<10 || json.Unmarshal(raw, &root) != nil || root == nil {
		return nil, connector.ErrDefinition
	}
	var typ string
	if json.Unmarshal(root["type"], &typ) == nil && typ == "object" {
		return raw, nil
	}
	props := map[string]json.RawMessage{}
	required := []string{}
	for name, property := range root {
		var p map[string]json.RawMessage
		if json.Unmarshal(property, &p) != nil || p == nil {
			return nil, connector.ErrDefinition
		}
		if flag, ok := p["required"]; ok {
			var yes bool
			if json.Unmarshal(flag, &yes) != nil {
				return nil, connector.ErrDefinition
			}
			if yes {
				required = append(required, name)
			}
			delete(p, "required")
		}
		b, err := json.Marshal(p)
		if err != nil {
			return nil, connector.ErrDefinition
		}
		props[name] = b
	}
	sort.Strings(required)
	return json.Marshal(map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false})
}

func (c *Client) Tools(ctx context.Context, toolkit, cursor string) (connector.Page[connector.Tool], error) {
	if !identifier.MatchString(toolkit) || len(cursor) > 4096 {
		return connector.Page[connector.Tool]{}, connector.ErrDefinition
	}
	q := url.Values{"toolkit_slug": {toolkit}, "limit": {"100"}, "include_deprecated": {"false"}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	return c.toolPage(ctx, toolkit, cursor, q)
}

// ToolsNamed implements connector.Provider.
func (c *Client) ToolsNamed(ctx context.Context, toolkit string, slugs []string) (connector.Page[connector.Tool], error) {
	if !identifier.MatchString(toolkit) || len(slugs) == 0 || len(slugs) > 100 ||
		slices.ContainsFunc(slugs, func(s string) bool { return !identifier.MatchString(s) }) {
		return connector.Page[connector.Tool]{}, connector.ErrDefinition
	}
	return c.toolPage(ctx, toolkit, "", url.Values{"toolkit_slug": {toolkit}, "tool_slugs": {strings.Join(slugs, ",")}, "limit": {"100"}, "include_deprecated": {"false"}})
}

// toolPage is one page of an app's tools, as q asks for them.
func (c *Client) toolPage(ctx context.Context, toolkit, cursor string, q url.Values) (connector.Page[connector.Tool], error) {
	var page struct {
		Items []json.RawMessage `json:"items"`
		Next  string            `json:"next_cursor"`
	}
	if _, err := c.request(ctx, "GET", "/tools", q, nil, &page); err != nil {
		return connector.Page[connector.Tool]{}, err
	}
	result := connector.Page[connector.Tool]{Items: []connector.Tool{}, Next: page.Next}
	if len(page.Items) > 100 || len(page.Next) > 4096 || page.Next != "" && page.Next == cursor {
		return result, connector.ErrDefinition
	}
	for _, raw := range page.Items {
		var wire wireTool
		if json.Unmarshal(raw, &wire) != nil {
			result.Skipped++
			continue
		}
		t, err := wire.tool()
		if err != nil || t.Toolkit != toolkit {
			result.Skipped++
			continue
		}
		result.Items = append(result.Items, t)
	}
	return result, nil
}
func (c *Client) Tool(ctx context.Context, slug, version string) (connector.Tool, error) {
	if !identifier.MatchString(slug) || strings.HasPrefix(slug, "COMPOSIO_") {
		return connector.Tool{}, connector.ErrDefinition
	}
	var wire wireTool
	if _, err := c.request(ctx, "GET", "/tools/"+slug, url.Values{"version": {version}}, nil, &wire); err != nil {
		return connector.Tool{}, err
	}
	t, err := wire.tool()
	if err != nil || t.Slug != slug || t.Version != version {
		return connector.Tool{}, connector.ErrDefinition
	}
	return t, nil
}

func toolDigest(t connector.Tool) (string, error) {
	scopes := append([]string(nil), t.Scopes...)
	sort.Strings(scopes)
	b, err := json.Marshal(struct {
		Slug, Toolkit, Version string
		Schema                 json.RawMessage
		ReadOnly               bool
		Scopes                 []string
	}{t.Slug, t.Toolkit, t.Version, t.InputSchema, t.ReadOnly, scopes})
	if err != nil {
		return "", err
	}
	return jcs.SHA256(b)
}

// Execute is called only after planque verifies the permit and claims its
// once-only operation. It independently checks ownership and the exact
// pinned tool schema before making the single execution request.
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
	want, e1 := toolDigest(approved)
	got, e2 := toolDigest(current)
	if e1 != nil || e2 != nil {
		return connector.Result{}, connector.ErrDefinition
	}
	if want != got {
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
	// Only these four documented fields are sent. Callers cannot select
	// another account, use instant credentials, provide custom auth or ask
	// the platform to turn natural language into a different action.
	body := map[string]any{"user_id": id.User, "connected_account_id": account, "version": approved.Version, "arguments": json.RawMessage(args)}
	status, err := c.requestGuard(ctx, "POST", "/tools/execute/"+approved.Slug, nil, body, &result, live)
	if errors.Is(err, connector.ErrPermit) {
		return connector.Result{}, err
	}
	if err != nil {
		// The provider itself answered with an error: its reason, if it gave one.
		var call *connector.CallError
		why := ""
		if errors.As(err, &call) {
			why = c.Files.said(call.Message)
		}
		if status < 300 || status >= 500 || status == 408 || status >= 300 && status < 400 {
			return connector.Result{Unknown: true, Reason: why, Status: status, AccountName: a.Name}, nil
		}
		return connector.Result{Refused: true, Reason: why, Status: status, AccountName: a.Name}, nil
	}
	refused := result.Successful != nil && !*result.Successful
	if len(result.Error) > 0 && string(result.Error) != "null" && string(result.Error) != `""` {
		refused = true
	}
	if len(result.Data) == 0 {
		result.Data = json.RawMessage(`{}`)
	}
	if !refused {
		data, file, ok := c.Files.takeFile(ctx, current.Output, result.Data)
		return connector.Result{Data: data, File: file, Withheld: !ok, AccountName: a.Name}, nil
	}
	result.Error, result.Data = c.Files.refused(result.Error), c.Files.refused(result.Data)
	// The provider ran the action and the vendor said no: the vendor's own words,
	// and its HTTP status when the provider passes it on (a refused key's 403).
	why := connector.Reason(result.Error)
	if why == "" {
		why = connector.Reason(result.Data)
	}
	status = vendorStatus(result.Data)
	said, code := connector.SaysNo(result.Error)
	inData, codeInData := connector.SaysNo(result.Data)
	return connector.Result{Data: result.Data, Refused: true, Reason: why, ByVendor: true, Status: status, AccountName: a.Name,
		SaidStatus: cmp.Or(status, said, inData), Code: cmp.Or(code, codeInData)}, nil
}

// vendorStatus is the vendor's HTTP status in what the provider returned with
// its refusal ({"status_code": 403, "http_error": …}), or 0 when it gives
// none that reads as one.
func vendorStatus(data json.RawMessage) int {
	var d struct {
		StatusCode json.Number `json:"status_code"`
	}
	if json.Unmarshal(data, &d) != nil {
		return 0
	}
	n, err := d.StatusCode.Int64()
	if err != nil || n < 100 || n > 599 {
		return 0
	}
	return int(n)
}

// searchLimit is how many tools one search answers at most, and searchPerApp
// how many of one app when no app is named: a job is offered several apps.
const searchLimit, searchPerApp = 50, 10

// byUse is each app's place in the provider's own order of use, the most used
// first, kept for firstKept. nil when it can't be read: a search then keeps
// the provider's order, and never fails for it.
func (c *Client) byUse(ctx context.Context) map[string]int {
	now := c.now()
	c.mu.Lock()
	order, at := c.useOrder, c.useAt
	c.mu.Unlock()
	if order != nil && fresh(at, now) {
		return order
	}
	var page struct {
		Items []struct {
			Slug string `json:"slug"`
		} `json:"items"`
	}
	q := url.Values{"limit": {strconv.Itoa(catalogLimit)}, "sort_by": {"usage"}, "include_deprecated": {"false"}}
	if _, err := c.request(ctx, "GET", "/toolkits", q, nil, &page); err != nil || len(page.Items) == 0 {
		return order // an older order is still the provider's
	}
	order = make(map[string]int, len(page.Items))
	for i, a := range page.Items {
		order[strings.ToLower(a.Slug)] = i
	}
	c.mu.Lock()
	c.useOrder, c.useAt = order, now
	c.mu.Unlock()
	return order
}

// Search is the provider's text search over tools' names, slugs and
// descriptions (kiff/planque#87), narrowed to one app when exactly one is
// named and to the named apps here otherwise. The provider answers by the
// alphabet, so every match is read at once and the apps people use most come
// first (byUse): "read email" matched 740 tools, and none of the first 60 was
// of a mail app anyone would name. Platform meta tools never come back
// (Validate), and each tool's app comes with it as it stands, read once per
// app kept, so a caller can say which apps are set up before connecting.
func (c *Client) Search(ctx context.Context, query string, toolkits []string, cursor string) (connector.Search, error) {
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 200 || len(cursor) > 4096 || len(toolkits) > 20 {
		return connector.Search{}, connector.ErrDefinition
	}
	want := map[string]bool{}
	for _, t := range toolkits {
		if !identifier.MatchString(t) {
			return connector.Search{}, connector.ErrDefinition
		}
		want[strings.ToLower(t)] = true
	}
	limit := catalogLimit
	q := url.Values{"query": {query}, "include_deprecated": {"false"}}
	if len(toolkits) == 1 {
		// One app's own tools, in its order, a page at a time.
		limit = searchLimit
		q.Set("toolkit_slug", toolkits[0])
	}
	q.Set("limit", strconv.Itoa(limit))
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var page struct {
		Items []json.RawMessage `json:"items"`
		Next  string            `json:"next_cursor"`
	}
	if _, err := c.request(ctx, "GET", "/tools", q, nil, &page); err != nil {
		return connector.Search{}, err
	}
	result := connector.Search{Tools: []connector.Tool{}, Apps: map[string]connector.App{}, Next: page.Next}
	if len(page.Items) > limit || len(page.Next) > 4096 || page.Next != "" && page.Next == cursor {
		return connector.Search{}, connector.ErrDefinition
	}
	var wires []wireTool
	for _, raw := range page.Items {
		var wire wireTool
		if json.Unmarshal(raw, &wire) != nil {
			result.Skipped++
			continue
		}
		if len(want) == 0 || want[strings.ToLower(wire.Toolkit.Slug)] {
			wires = append(wires, wire)
		}
	}
	if len(toolkits) != 1 {
		if order := c.byUse(ctx); order != nil {
			place := func(w wireTool) int {
				if i, ok := order[strings.ToLower(w.Toolkit.Slug)]; ok {
					return i
				}
				return len(order)
			}
			slices.SortStableFunc(wires, func(a, b wireTool) int { return cmp.Compare(place(a), place(b)) })
		}
	}
	perApp, unread := map[string]int{}, map[string]bool{}
	for _, wire := range wires {
		if len(result.Tools) == searchLimit || len(want) == 0 && perApp[wire.Toolkit.Slug] == searchPerApp {
			result.More++
			continue
		}
		t, err := wire.tool()
		if err != nil || unread[t.Toolkit] {
			result.Skipped++
			continue
		}
		if _, seen := result.Apps[t.Toolkit]; !seen {
			app, err := c.App(ctx, t.Toolkit)
			if err != nil {
				unread[t.Toolkit] = true // asked once, whatever number of its tools matched
				result.Skipped++
				continue
			}
			result.Apps[t.Toolkit] = app
		}
		perApp[t.Toolkit]++
		result.Tools = append(result.Tools, t)
	}
	return result, nil
}

// relayed is the part of a tool's output schema that a call's answer
// carries. The provider describes its whole answer, {data, error,
// successful}, but Execute relays only data: a schema with exactly those
// three properties is described by data's, with the schema's definitions
// kept so its references still resolve. Any other schema is as given.
// Without this, a tool's returns named paths under data. that no relayed
// answer has, and a check drafted from them read nothing (14 Nov: Gmail's
// "data.messages").
func relayed(schema json.RawMessage) json.RawMessage {
	var root map[string]any
	if json.Unmarshal(schema, &root) != nil {
		return schema
	}
	props, _ := root["properties"].(map[string]any)
	if len(props) != 3 {
		return schema
	}
	for _, k := range []string{"data", "error", "successful"} {
		if _, ok := props[k]; !ok {
			return schema
		}
	}
	data, ok := props["data"].(map[string]any)
	if !ok {
		return schema
	}
	for _, key := range []string{"$defs", "definitions"} {
		if defs, ok := root[key]; ok {
			if _, own := data[key]; !own {
				data[key] = defs
			}
		}
	}
	out, err := json.Marshal(data)
	if err != nil {
		return schema
	}
	return out
}
