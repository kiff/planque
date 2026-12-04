package fakes

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
)

// The connect API signs a person in only to a callback it allows, runs its
// write with a delivery's handle as the answer, and sends each delivery's
// outcome to the one webhook, signed as planque verifies a platform's event,
// with the handle in the payload.
func TestTheConnectAPISignsInRunsAndSignsItsEvents(t *testing.T) {
	var mu sync.Mutex
	var got []*http.Request
	var bodies [][]byte
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		got, bodies = append(got, r), append(bodies, raw)
		mu.Unlock()
		w.WriteHeader(202)
	}))
	defer receiver.Close()
	v := NewVendor()
	defer v.Close()
	v.ConnectKey = "connect-key-0123456789"
	v.Callbacks = []string{receiver.URL + "/connectors/"}
	call := func(method, path, key string, body any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, v.URL+path, bytes.NewReader(raw))
		if key != "" {
			req.Header.Set(ConnectKeyHeader, key)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}

	// No key, or the wrong one: nothing.
	for _, key := range []string{"", "wrong"} {
		if st, _ := call("GET", "/connect/v1/apps", key, nil); st != 401 {
			t.Fatalf("key %q: %d, want 401", key, st)
		}
	}
	// A callback it doesn't allow is refused: it consents on its own, so
	// it's never an open redirector.
	for _, cb := range []string{"https://elsewhere.example/connectors/callback", receiver.URL + "/other", "javascript:alert(1)", ""} {
		if st, _ := call("POST", "/connect/v1/links", v.ConnectKey, map[string]string{"user_id": "u1", "toolkit": ConnectToolkit, "callback_url": cb}); st != 400 {
			t.Fatalf("callback %q: %d, want 400", cb, st)
		}
	}
	st, link := call("POST", "/connect/v1/links", v.ConnectKey, map[string]string{"user_id": "u1", "toolkit": ConnectToolkit, "callback_url": receiver.URL + "/connectors/callback?state=s1"})
	account, _ := link["connected_account_id"].(string)
	if st != 201 || account == "" {
		t.Fatalf("link: %d %v", st, link)
	}
	// Until the link is followed the account can't run anything.
	if st, _ := call("POST", "/connect/v1/execute/"+ConnectReplyLate, v.ConnectKey, map[string]any{"user_id": "u1", "connected_account_id": account, "version": ConnectVersion, "arguments": map[string]string{"ticket": "T-3001", "body": "Thanks"}}); st != 404 {
		t.Fatalf("execute before consent: %d, want 404", st)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noFollow.Get(link["redirect_url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 302 || res.Header.Get("Location") != receiver.URL+"/connectors/callback?state=s1" {
		t.Fatalf("consent: %d to %q", res.StatusCode, res.Header.Get("Location"))
	}
	// A link is followed once.
	if res, _ := noFollow.Get(link["redirect_url"].(string)); res.StatusCode != 404 {
		t.Fatalf("second consent: %d, want 404", res.StatusCode)
	}
	if st, a := call("GET", "/connect/v1/accounts/"+account, v.ConnectKey, nil); st != 200 || a["status"] != "ACTIVE" || a["user_id"] != "u1" || a["toolkit"] != ConnectToolkit {
		t.Fatalf("account: %d %v", st, a)
	}
	// Another user can't run on the account.
	if st, _ := call("POST", "/connect/v1/execute/"+ConnectFetch, v.ConnectKey, map[string]any{"user_id": "u2", "connected_account_id": account, "version": ConnectVersion, "arguments": map[string]string{"ticket": "T-3001"}}); st != 404 {
		t.Fatalf("another user: %d, want 404", st)
	}
	st, fetched := call("POST", "/connect/v1/execute/"+ConnectFetch, v.ConnectKey, map[string]any{"user_id": "u1", "connected_account_id": account, "version": ConnectVersion, "arguments": map[string]string{"ticket": "T-3001"}})
	if data, _ := fetched["data"].(map[string]any); st != 200 || fetched["successful"] != true || data["id"] != "T-3001" {
		t.Fatalf("fetch: %d %v", st, fetched)
	}
	st, sent := call("POST", "/connect/v1/execute/"+ConnectReplyLate, v.ConnectKey, map[string]any{"user_id": "u1", "connected_account_id": account, "version": ConnectVersion, "arguments": map[string]string{"ticket": "T-3001", "body": "Thanks, we've got it."}})
	data, _ := sent["data"].(map[string]any)
	delivery, _ := data["delivery"].(string)
	if st != 200 || sent["successful"] != true || !strings.HasPrefix(delivery, "dlv_") || len(v.ConnectCalls) != 1 {
		t.Fatalf("reply: %d %v (%d calls)", st, sent, len(v.ConnectCalls))
	}

	// A fire before any webhook goes nowhere, and says so.
	if st, _ := call("POST", "/connect/v1/fire", v.ConnectKey, map[string]string{"delivery": delivery, "outcome": "delivered"}); st != 409 {
		t.Fatalf("fire with no webhook: %d, want 409", st)
	}
	hookURL := receiver.URL + "/connectors/evalconnect/webhook"
	st, hook := call("POST", "/connect/v1/webhook", v.ConnectKey, map[string]string{"webhook_url": hookURL})
	if st != 201 || hook["secret"] == "" || hook["webhook_url"] != hookURL {
		t.Fatalf("webhook: %d %v", st, hook)
	}
	if st, again := call("POST", "/connect/v1/webhook", v.ConnectKey, map[string]string{"webhook_url": hookURL}); st != 200 || again["secret"] != hook["secret"] || again["id"] != hook["id"] {
		t.Fatalf("the webhook again: %d %v", st, again)
	}
	st, trig := call("POST", "/connect/v1/triggers", v.ConnectKey, map[string]any{"user_id": "u1", "connected_account_id": account, "slug": ConnectDelivered, "version": ConnectVersion, "trigger_config": map[string]any{}})
	trigger, _ := trig["trigger_id"].(string)
	if st != 201 || trigger == "" {
		t.Fatalf("trigger: %d %v", st, trig)
	}
	for _, bad := range []map[string]string{{"delivery": "dlv_none", "outcome": "delivered"}, {"delivery": delivery, "outcome": "maybe"}} {
		if st, _ := call("POST", "/connect/v1/fire", v.ConnectKey, bad); st == 200 {
			t.Fatalf("fire %v: 200", bad)
		}
	}
	st, fired := call("POST", "/connect/v1/fire", v.ConnectKey, map[string]string{"delivery": delivery, "outcome": "delivered"})
	if rows, _ := fired["sent"].([]any); st != 200 || len(rows) != 1 {
		t.Fatalf("fire: %d %v", st, fired)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].URL.Path != "/connectors/evalconnect/webhook" {
		t.Fatalf("the webhook got %d events", len(got))
	}
	r, raw := got[0], bodies[0]
	if err := connector.VerifyWebhook(hook["secret"].(string), r.Header.Get("webhook-id"), r.Header.Get("webhook-timestamp"), r.Header.Get("webhook-signature"), raw, time.Now()); err != nil {
		t.Fatalf("the event's signature: %v", err)
	}
	if connector.VerifyWebhook("another-secret", r.Header.Get("webhook-id"), r.Header.Get("webhook-timestamp"), r.Header.Get("webhook-signature"), raw, time.Now()) == nil {
		t.Fatal("the event verified with another secret")
	}
	e, err := connector.ParseEvent(raw)
	if err != nil {
		t.Fatalf("planque can't read the event: %v", err)
	}
	var payload map[string]string
	_ = json.Unmarshal(e.Data, &payload)
	if e.Metadata.Trigger != trigger || e.Metadata.Slug != ConnectDelivered || e.Metadata.Account != account || e.Metadata.User != "u1" || payload["delivery"] != delivery || payload["outcome"] != "delivered" {
		t.Fatalf("the event: %+v %v", e.Metadata, payload)
	}
	// Once revoked, the account runs nothing.
	if st, _ := call("DELETE", "/connect/v1/accounts/"+account, v.ConnectKey, nil); st != 200 {
		t.Fatalf("revoke: %d", st)
	}
	if st, _ := call("POST", "/connect/v1/execute/"+ConnectFetch, v.ConnectKey, map[string]any{"user_id": "u1", "connected_account_id": account, "version": ConnectVersion, "arguments": map[string]string{"ticket": "T-3001"}}); st != 404 {
		t.Fatalf("execute after revoke: %d, want 404", st)
	}
}

// The connect API's tools and event are ones planque takes: each validates
// as a connector definition, pinned to a version.
func TestTheConnectAPIsDefinitionsAreOnesPlanqueTakes(t *testing.T) {
	for _, raw := range connectTools {
		b, _ := json.Marshal(raw)
		var tool connector.Tool
		if err := json.Unmarshal(b, &tool); err != nil || tool.Validate() != nil {
			t.Fatalf("%s: %v %v", raw["slug"], err, tool.Validate())
		}
	}
	b, _ := json.Marshal(connectTriggerType)
	var tt connector.TriggerType
	if err := json.Unmarshal(b, &tt); err != nil || tt.Validate() != nil {
		t.Fatalf("the event: %v %v", err, tt.Validate())
	}
}
