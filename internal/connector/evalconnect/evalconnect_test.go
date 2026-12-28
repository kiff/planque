package evalconnect

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/fakes"
)

const testKey = "connect-key-0123456789"

func keyOf(k string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return k, nil }
}

// fakeConnect is the fake vendor's connect API over TLS, and a receiver for
// its sign-in callback and its events.
func fakeConnect(t *testing.T) (*fakes.Vendor, *Client, *httptest.Server, *http.Client, func() [][]byte) {
	t.Helper()
	var mu sync.Mutex
	var events [][]byte
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Method == http.MethodPost {
			mu.Lock()
			events = append(events, raw)
			mu.Unlock()
		}
		w.WriteHeader(202)
	}))
	t.Cleanup(receiver.Close)
	v, h := fakes.NewVendorAt("")
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	v.Base = srv.URL
	v.ConnectKey = testKey
	v.Callbacks = []string{receiver.URL + "/connectors/"}
	v.EventClient = receiver.Client()
	c, err := New(srv.URL, keyOf(testKey), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return v, c, receiver, srv.Client(), func() [][]byte { mu.Lock(); defer mu.Unlock(); return append([][]byte(nil), events...) }
}

// The switch names one https origin; anything else isn't taken.
func TestTheClientTakesOnlyAnHTTPSOrigin(t *testing.T) {
	for _, base := range []string{"http://vendor.example", "https://vendor.example/connect", "https://u:p@vendor.example", "https://vendor.example?x=1", "https://vendor.example#f", "vendor.example", "", "https://"} {
		if _, err := New(base, keyOf(testKey), nil); err == nil {
			t.Fatalf("%q taken", base)
		}
	}
	if _, err := New("https://vendor.example", nil, nil); err == nil {
		t.Fatal("taken with no key")
	}
	c, err := New("https://vendor.example/", keyOf(testKey), nil)
	if err != nil || c.Platform().URL != "https://vendor.example" {
		t.Fatalf("%v %+v", err, c)
	}
}

// A redirect from the connect API is never followed: the one host named
// answers, or nothing is read.
func TestTheClientNeverFollowsARedirect(t *testing.T) {
	var elsewhere int
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere++; w.Write([]byte(`{"items":[]}`)) }))
	defer other.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	c, err := New(srv.URL, keyOf(testKey), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Catalog(context.Background(), "", ""); err == nil {
		t.Fatal("a redirect was read as the catalog")
	}
	if elsewhere != 0 {
		t.Fatalf("the redirect was followed %d times", elsewhere)
	}
}

// Without its key's secret the client sends nothing.
func TestTheClientSendsNothingWithoutItsKey(t *testing.T) {
	var calls int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer srv.Close()
	c, _ := New(srv.URL, func(context.Context) (string, error) { return "", errors.New("no secret") }, srv.Client())
	if _, err := c.App(context.Background(), Toolkit); !errors.Is(err, connector.ErrUnavailable) {
		t.Fatalf("%v", err)
	}
	if calls != 0 {
		t.Fatalf("%d calls without a key", calls)
	}
}

// The whole slow-tools path, as planque drives it: the sign-in, the account
// checked against the identity, the pinned tools, a write answered with a
// delivery's handle, the event registered on the account and the webhook,
// and the delivery's outcome sent signed with the secret the webhook gave.
func TestTheConnectorRunsAWriteWhoseOutcomeComesAsASignedEvent(t *testing.T) {
	ctx := context.Background()
	v, c, receiver, client, events := fakeConnect(t)
	id := connector.Identity{User: "planque_u1", Toolkit: Toolkit}

	app, err := c.App(ctx, Toolkit)
	if err != nil || app.Slug != Toolkit || app.Setup != connector.SetupReady {
		t.Fatalf("app: %v %+v", err, app)
	}
	if _, err := c.App(ctx, "gmail"); !errors.Is(err, connector.ErrNotSetUp) {
		t.Fatalf("another app: %v", err)
	}
	if _, err := c.Authorize(ctx, id, "grt_1", "http://plain.example/connectors/callback"); err == nil {
		t.Fatal("an http callback was taken")
	}
	auth, err := c.Authorize(ctx, id, "grt_1", receiver.URL+"/connectors/callback?state=s1")
	if err != nil || !strings.HasPrefix(auth.URL, c.Base+"/connect/link/") {
		t.Fatalf("authorize: %v %+v", err, auth)
	}
	if a, err := c.Account(ctx, auth.Account); err != nil || a.Matches(id) {
		t.Fatalf("before the sign-in the account must not match: %v %+v", err, a)
	}
	browser := *client
	browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := browser.Get(auth.URL)
	if err != nil || res.StatusCode != 302 {
		t.Fatalf("sign-in: %v %v", err, res)
	}
	res.Body.Close()
	a, err := c.Account(ctx, auth.Account)
	if err != nil || !a.Matches(id) {
		t.Fatalf("account: %v %+v", err, a)
	}
	if a.Matches(connector.Identity{User: "planque_u2", Toolkit: Toolkit}) {
		t.Fatal("the account matches another user")
	}

	page, err := c.Tools(ctx, Toolkit, "")
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("tools: %v %+v", err, page)
	}
	var reply connector.Tool
	for _, tool := range page.Items {
		if tool.Slug == fakes.ConnectReplyLate {
			reply = tool
		}
	}
	if reply.ReadOnly || reply.Version != Version {
		t.Fatalf("reply: %+v", reply)
	}
	live := func() bool { return true }

	// A permit gone meanwhile: nothing sent.
	if _, err := c.Execute(ctx, id, auth.Account, reply, json.RawMessage(`{"ticket":"T-3001","body":"Thanks"}`), func() bool { return false }); !errors.Is(err, connector.ErrPermit) {
		t.Fatalf("no permit: %v", err)
	}
	// A tool changed since its approval: nothing sent.
	changed := reply
	changed.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
	if _, err := c.Execute(ctx, id, auth.Account, changed, json.RawMessage(`{"ticket":"T-3001","body":"Thanks"}`), live); !errors.Is(err, connector.ErrChanged) {
		t.Fatalf("changed: %v", err)
	}
	// Another user's identity: nothing sent.
	if _, err := c.Execute(ctx, connector.Identity{User: "planque_u2", Toolkit: Toolkit}, auth.Account, reply, json.RawMessage(`{"ticket":"T-3001","body":"Thanks"}`), live); !errors.Is(err, connector.ErrAccount) {
		t.Fatalf("another user: %v", err)
	}
	if len(v.ConnectCalls) != 0 {
		t.Fatalf("%d writes sent before one was allowed", len(v.ConnectCalls))
	}
	out, err := c.Execute(ctx, id, auth.Account, reply, json.RawMessage(`{"ticket":"T-3001","body":"Thanks, we've got it."}`), live)
	var data struct {
		Delivery string `json:"delivery"`
	}
	if err != nil || out.Refused || out.Unknown || json.Unmarshal(out.Data, &data) != nil || !strings.HasPrefix(data.Delivery, "dlv_") {
		t.Fatalf("reply: %v %+v", err, out)
	}
	if bad, err := c.Execute(ctx, id, auth.Account, reply, json.RawMessage(`{"ticket":"T-9999","body":"Thanks"}`), live); err != nil || !bad.Refused || !bad.ByVendor {
		t.Fatalf("a ticket that doesn't exist: %v %+v", err, bad)
	}

	tt, err := c.TriggerType(ctx, Toolkit, fakes.ConnectDelivered, Version)
	if err != nil {
		t.Fatalf("event: %v", err)
	}
	if _, err := c.CreateTrigger(ctx, connector.Identity{User: "planque_u2", Toolkit: Toolkit}, auth.Account, tt, json.RawMessage(`{}`)); !errors.Is(err, connector.ErrAccount) {
		t.Fatalf("another user's trigger: %v", err)
	}
	altered := tt
	altered.Payload = json.RawMessage(`{"type":"object"}`)
	if _, err := c.CreateTrigger(ctx, id, auth.Account, altered, json.RawMessage(`{}`)); !errors.Is(err, connector.ErrDefinition) {
		t.Fatalf("an event changed since approval: %v", err)
	}
	trigger, err := c.CreateTrigger(ctx, id, auth.Account, tt, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if _, err := c.EnsureWebhook(ctx, "http://plain.example/connectors/evalconnect/webhook"); err == nil {
		t.Fatal("an http webhook was taken")
	}
	hook, err := c.EnsureWebhook(ctx, receiver.URL+"/connectors/evalconnect/webhook")
	if err != nil || hook.Secret == "" {
		t.Fatalf("webhook: %v %+v", err, hook)
	}

	fire, _ := json.Marshal(map[string]string{"delivery": data.Delivery, "outcome": "delivered"})
	req, _ := http.NewRequest("POST", c.Base+"/connect/v1/fire", strings.NewReader(string(fire)))
	req.Header.Set(KeyHeader, testKey)
	if res, err := client.Do(req); err != nil || res.StatusCode != 200 {
		t.Fatalf("fire: %v %v", err, res)
	}
	got := events()
	if len(got) != 1 {
		t.Fatalf("%d events", len(got))
	}
	e, err := connector.ParseEvent(got[0])
	if err != nil || e.Metadata.Trigger != trigger || e.Metadata.Account != auth.Account || e.Metadata.User != id.User {
		t.Fatalf("the event: %v %+v", err, e.Metadata)
	}

	if err := c.DeleteTrigger(ctx, trigger); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := c.DeleteTrigger(ctx, trigger); err != nil {
		t.Fatalf("delete again: %v", err)
	}
	if r, err := c.Revoke(ctx, id, auth.Account); err != nil || !r.Disabled {
		t.Fatalf("revoke: %v %+v", err, r)
	}
	if a, err := c.Account(ctx, auth.Account); err != nil || a.Matches(id) {
		t.Fatalf("after revoke: %v %+v", err, a)
	}
}
