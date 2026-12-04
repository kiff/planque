package fakes

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/store"
)

// The connect API: the fake vendor as a managed connector, the way a
// connection platform serves an app (kiff/agents' slow-tools Eval). It signs
// people in on its own, lists one app's tools and events, runs its tools, and
// signs each event to the one webhook planque registered, as a platform's
// project webhook does. Its write answers at once with a delivery's handle;
// the delivery's outcome comes later, when the Eval fires it (POST
// /connect/v1/fire), as the event EVALDESK_REPLY_DELIVERED with the same
// handle. Nothing here touches money.

// ConnectKeyHeader is where the connect API takes its key.
const ConnectKeyHeader = "X-Connect-Key"

// The connect API's one app, its tools and its event.
const (
	ConnectToolkit   = "evaldesk"
	ConnectVersion   = "20261204_00"
	ConnectFetch     = "EVALDESK_FETCH_TICKET"
	ConnectReplyLate = "EVALDESK_SEND_REPLY_LATER"
	ConnectDelivered = "EVALDESK_REPLY_DELIVERED"
	// ConnectEventType is the envelope's type, as planque reads a platform's
	// trigger messages (connector.ParseEvent).
	ConnectEventType = "composio.trigger.message"
)

// The connect API's records in KV, by kind.
const (
	kvConnectAccount  = "fakevendor#connect#account"  // SK the account, Doc a connectAccount
	kvConnectDelivery = "fakevendor#connect#delivery" // SK the delivery, Doc a connectDelivery
	kvConnectTrigger  = "fakevendor#connect#trigger"  // SK the trigger, Doc a connectTrigger
	kvConnectWebhook  = "fakevendor#connect#webhook"  // SK "-", Doc a connectWebhook
)

// connectKept is how long the connect API keeps a record.
const connectKept = 7 * 24 * time.Hour

type connectAccount struct {
	ID       string `json:"id"`
	User     string `json:"user_id"`
	Toolkit  string `json:"toolkit"`
	Status   string `json:"status"` // INITIATED until the sign-in's link is followed, then ACTIVE; REVOKED
	Callback string `json:"callback"`
}

type connectDelivery struct {
	ID      string `json:"id"`
	Account string `json:"account"`
	Ticket  string `json:"ticket"`
}

type connectTrigger struct {
	ID      string          `json:"id"`
	User    string          `json:"user_id"`
	Account string          `json:"account"`
	Slug    string          `json:"slug"`
	Config  json.RawMessage `json:"config"`
}

type connectWebhook struct {
	ID     string `json:"id"`
	URL    string `json:"webhook_url"`
	Secret string `json:"secret"`
}

// connectApp is the one app, as the connect API lists it.
var connectApp = map[string]any{"slug": ConnectToolkit, "name": "Eval desk", "description": "The Eval's help desk, as a connected app: a reply is sent now and delivered later."}

// connectTools are the app's tools at ConnectVersion.
var connectTools = []map[string]any{
	{"slug": ConnectFetch, "toolkit": ConnectToolkit, "version": ConnectVersion, "name": "Fetch a ticket", "read_only": true,
		"description":  "Reads one ticket of the Eval desk, with its messages.",
		"input_schema": json.RawMessage(`{"type":"object","required":["ticket"],"properties":{"ticket":{"type":"string"}},"additionalProperties":false}`)},
	{"slug": ConnectReplyLate, "toolkit": ConnectToolkit, "version": ConnectVersion, "name": "Send a reply, delivered later", "read_only": false,
		"description":  "Sends a reply to a ticket's requester. The desk answers with the delivery's id at once; whether the reply was delivered comes later as the event " + ConnectDelivered + ".",
		"input_schema": json.RawMessage(`{"type":"object","required":["ticket","body"],"properties":{"ticket":{"type":"string"},"body":{"type":"string"}},"additionalProperties":false}`)},
}

// connectTriggerType is the app's one event at ConnectVersion.
var connectTriggerType = map[string]any{"slug": ConnectDelivered, "toolkit": ConnectToolkit, "version": ConnectVersion, "name": "Reply delivered",
	"description": "A reply sent with " + ConnectReplyLate + " was delivered, or wasn't.",
	"config":      json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
	"payload":     json.RawMessage(`{"type":"object","required":["delivery","outcome"],"properties":{"delivery":{"type":"string"},"outcome":{"type":"string","enum":["delivered","bounced"]}}}`)}

// connectRoutes adds the connect API to mux.
func (v *Vendor) connectRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /connect/v1/apps", v.connect(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"items": []any{connectApp}})
	}))
	mux.HandleFunc("GET /connect/v1/apps/{toolkit}", v.connect(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("toolkit") != ConnectToolkit {
			writeJSON(w, 404, map[string]string{"error": "no such app"})
			return
		}
		writeJSON(w, 200, connectApp)
	}))
	mux.HandleFunc("GET /connect/v1/tools", v.connect(func(w http.ResponseWriter, r *http.Request) {
		items := []map[string]any{}
		if t := r.URL.Query().Get("toolkit"); t == "" || t == ConnectToolkit {
			items = connectTools
		}
		writeJSON(w, 200, map[string]any{"items": items})
	}))
	mux.HandleFunc("GET /connect/v1/tools/{slug}", v.connect(func(w http.ResponseWriter, r *http.Request) {
		for _, t := range connectTools {
			if t["slug"] == r.PathValue("slug") {
				if q := r.URL.Query().Get("version"); q != "" && q != ConnectVersion {
					writeJSON(w, 404, map[string]string{"error": "no such version"})
					return
				}
				writeJSON(w, 200, t)
				return
			}
		}
		writeJSON(w, 404, map[string]string{"error": "no such tool"})
	}))
	mux.HandleFunc("GET /connect/v1/trigger_types", v.connect(func(w http.ResponseWriter, r *http.Request) {
		items := []any{}
		if t := r.URL.Query().Get("toolkit"); t == "" || t == ConnectToolkit {
			items = append(items, connectTriggerType)
		}
		writeJSON(w, 200, map[string]any{"items": items})
	}))
	mux.HandleFunc("GET /connect/v1/trigger_types/{slug}", v.connect(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("slug") != ConnectDelivered || r.URL.Query().Get("version") != "" && r.URL.Query().Get("version") != ConnectVersion {
			writeJSON(w, 404, map[string]string{"error": "no such event"})
			return
		}
		writeJSON(w, 200, connectTriggerType)
	}))
	mux.HandleFunc("POST /connect/v1/links", v.connect(v.connectLink))
	// The sign-in's link: a person's browser follows it, with no key. The
	// fake consents on its own and sends the browser to the callback the
	// link was made for, which is one Callbacks allows.
	mux.HandleFunc("GET /connect/link/{account}", v.connectConsent)
	mux.HandleFunc("GET /connect/v1/accounts/{account}", v.connect(func(w http.ResponseWriter, r *http.Request) {
		a, ok := v.connectAccountOf(r.Context(), r.PathValue("account"))
		if !ok {
			writeJSON(w, 404, map[string]string{"error": "connected account not found"})
			return
		}
		writeJSON(w, 200, map[string]any{"id": a.ID, "user_id": a.User, "toolkit": a.Toolkit, "status": a.Status, "name": "Eval desk"})
	}))
	mux.HandleFunc("DELETE /connect/v1/accounts/{account}", v.connect(func(w http.ResponseWriter, r *http.Request) {
		a, ok := v.connectAccountOf(r.Context(), r.PathValue("account"))
		if !ok {
			writeJSON(w, 404, map[string]string{"error": "connected account not found"})
			return
		}
		a.Status = "REVOKED"
		if v.keepJSON(r.Context(), kvConnectAccount, a.ID, a) != nil {
			writeJSON(w, 500, map[string]string{"error": "not recorded"})
			return
		}
		writeJSON(w, 200, map[string]any{"revoked": true})
	}))
	mux.HandleFunc("POST /connect/v1/execute/{slug}", v.connect(v.connectExecute))
	mux.HandleFunc("POST /connect/v1/triggers", v.connect(v.connectSubscribe))
	mux.HandleFunc("DELETE /connect/v1/triggers/{trigger}", v.connect(func(w http.ResponseWriter, r *http.Request) {
		if _, ok, err := v.KV.Delete(r.Context(), kvConnectTrigger, r.PathValue("trigger")); err != nil {
			writeJSON(w, 500, map[string]string{"error": "not removed"})
			return
		} else if !ok {
			writeJSON(w, 404, map[string]string{"error": "no such trigger"})
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true})
	}))
	mux.HandleFunc("POST /connect/v1/webhook", v.connect(v.connectWebhook))
	mux.HandleFunc("POST /connect/v1/fire", v.connect(v.connectFire))
}

// connect checks the key before h.
func (v *Vendor) connect(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if v.ConnectKey == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get(ConnectKeyHeader)), []byte(v.ConnectKey)) != 1 {
			writeJSON(w, 401, map[string]string{"error": "a valid " + ConnectKeyHeader + " is required"})
			return
		}
		h(w, r)
	}
}

// connectLink starts a sign-in: an account INITIATED until its link is
// followed. The callback must be one Callbacks allows, so the fake, which
// consents on its own, never redirects anywhere else.
func (v *Vendor) connectLink(w http.ResponseWriter, r *http.Request) {
	var body struct {
		User     string `json:"user_id"`
		Toolkit  string `json:"toolkit"`
		Callback string `json:"callback_url"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.User == "" || body.Toolkit != ConnectToolkit {
		writeJSON(w, 400, map[string]string{"error": "user_id and toolkit evaldesk are required"})
		return
	}
	if !v.callbackAllowed(body.Callback) {
		writeJSON(w, 400, map[string]string{"error": "callback_url isn't one this connect API sends people to"})
		return
	}
	a := connectAccount{ID: next("ca"), User: body.User, Toolkit: ConnectToolkit, Status: "INITIATED", Callback: body.Callback}
	if v.keepJSON(r.Context(), kvConnectAccount, a.ID, a) != nil {
		writeJSON(w, 500, map[string]string{"error": "not recorded"})
		return
	}
	writeJSON(w, 201, map[string]any{"connected_account_id": a.ID, "redirect_url": v.root() + "/connect/link/" + a.ID})
}

// callbackAllowed: callback is https and starts with one of Callbacks.
func (v *Vendor) callbackAllowed(callback string) bool {
	u, err := url.Parse(callback)
	if err != nil || u.User != nil || u.Host == "" || u.Scheme != "https" && !(u.Scheme == "http" && strings.HasPrefix(u.Host, "127.0.0.1:")) {
		return false
	}
	for _, prefix := range v.Callbacks {
		if prefix != "" && strings.HasPrefix(callback, prefix) {
			return true
		}
	}
	return false
}

func (v *Vendor) connectConsent(w http.ResponseWriter, r *http.Request) {
	a, ok := v.connectAccountOf(r.Context(), r.PathValue("account"))
	if !ok || a.Status != "INITIATED" || !v.callbackAllowed(a.Callback) {
		http.Error(w, "This sign-in link isn't open.", http.StatusNotFound)
		return
	}
	a.Status = "ACTIVE"
	if v.keepJSON(r.Context(), kvConnectAccount, a.ID, a) != nil {
		http.Error(w, "Not recorded.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, a.Callback, http.StatusFound)
}

// connectExecute runs one of the app's tools on an ACTIVE account of the
// user named.
func (v *Vendor) connectExecute(w http.ResponseWriter, r *http.Request) {
	var body struct {
		User      string            `json:"user_id"`
		Account   string            `json:"connected_account_id"`
		Version   string            `json:"version"`
		Arguments map[string]string `json:"arguments"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Version != ConnectVersion {
		writeJSON(w, 400, map[string]string{"error": "the body names the user, the account, version " + ConnectVersion + " and the arguments"})
		return
	}
	a, ok := v.connectAccountOf(r.Context(), body.Account)
	if !ok || a.User != body.User || a.Status != "ACTIVE" {
		writeJSON(w, 404, map[string]string{"error": "connected account not found"})
		return
	}
	ticket, found := deskTicket(DeskEvalWorkspace, body.Arguments["ticket"])
	switch r.PathValue("slug") {
	case ConnectFetch:
		if !found {
			writeJSON(w, 200, map[string]any{"successful": false, "error": "no such ticket", "data": map[string]any{}})
			return
		}
		writeJSON(w, 200, map[string]any{"successful": true, "data": ticket})
	case ConnectReplyLate:
		if !found || strings.TrimSpace(body.Arguments["body"]) == "" {
			writeJSON(w, 200, map[string]any{"successful": false, "error": "a reply needs a ticket that exists and a body", "data": map[string]any{}})
			return
		}
		d := connectDelivery{ID: next("dlv"), Account: a.ID, Ticket: body.Arguments["ticket"]}
		if v.keepJSON(r.Context(), kvConnectDelivery, d.ID, d) != nil {
			writeJSON(w, 500, map[string]string{"error": "not recorded"})
			return
		}
		v.mu.Lock()
		v.ConnectCalls = append(v.ConnectCalls, VendorCall{Tool: ConnectReplyLate, Args: map[string]any{"ticket": d.Ticket, "body": body.Arguments["body"], "delivery": d.ID}})
		v.mu.Unlock()
		writeJSON(w, 200, map[string]any{"successful": true, "data": map[string]any{"delivery": d.ID, "status": "queued"}})
	default:
		writeJSON(w, 404, map[string]string{"error": "no such tool"})
	}
}

// connectSubscribe registers a trigger on an ACTIVE account.
func (v *Vendor) connectSubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		User    string          `json:"user_id"`
		Account string          `json:"connected_account_id"`
		Slug    string          `json:"slug"`
		Version string          `json:"version"`
		Config  json.RawMessage `json:"trigger_config"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Slug != ConnectDelivered || body.Version != ConnectVersion {
		writeJSON(w, 400, map[string]string{"error": "the body names the user, the account, slug " + ConnectDelivered + " and version " + ConnectVersion})
		return
	}
	a, ok := v.connectAccountOf(r.Context(), body.Account)
	if !ok || a.User != body.User || a.Status != "ACTIVE" {
		writeJSON(w, 404, map[string]string{"error": "connected account not found"})
		return
	}
	t := connectTrigger{ID: next("ti"), User: a.User, Account: a.ID, Slug: body.Slug, Config: body.Config}
	if v.keepJSON(r.Context(), kvConnectTrigger, t.ID, t) != nil {
		writeJSON(w, 500, map[string]string{"error": "not recorded"})
		return
	}
	writeJSON(w, 201, map[string]any{"trigger_id": t.ID})
}

// connectWebhook is the project's one webhook: made once, with its secret,
// and the same one answered after, for the same URL.
func (v *Vendor) connectWebhook(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"webhook_url"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || !v.callbackAllowed(body.URL) {
		writeJSON(w, 400, map[string]string{"error": "webhook_url isn't one this connect API sends events to"})
		return
	}
	var hook connectWebhook
	if it, ok, err := v.KV.Get(r.Context(), kvConnectWebhook, "-"); err != nil {
		writeJSON(w, 500, map[string]string{"error": "not read"})
		return
	} else if ok && json.Unmarshal(it.Doc, &hook) == nil && hook.URL == body.URL {
		writeJSON(w, 200, hook)
		return
	}
	hook = connectWebhook{ID: next("wh"), URL: body.URL, Secret: next("whsec")}
	if v.keepJSON(r.Context(), kvConnectWebhook, "-", hook) != nil {
		writeJSON(w, 500, map[string]string{"error": "not recorded"})
		return
	}
	writeJSON(w, 201, hook)
}

// connectFire says a delivery's outcome: the event goes, signed, to the
// webhook, once for each trigger on the delivery's account. The answer
// says how many went and what the webhook answered.
func (v *Vendor) connectFire(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Delivery string `json:"delivery"`
		Outcome  string `json:"outcome"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Outcome != "delivered" && body.Outcome != "bounced" {
		writeJSON(w, 400, map[string]string{"error": "the body names the delivery and its outcome, delivered or bounced"})
		return
	}
	var d connectDelivery
	if it, ok, err := v.KV.Get(r.Context(), kvConnectDelivery, body.Delivery); err != nil || !ok || json.Unmarshal(it.Doc, &d) != nil {
		writeJSON(w, 404, map[string]string{"error": "no such delivery"})
		return
	}
	a, ok := v.connectAccountOf(r.Context(), d.Account)
	if !ok {
		writeJSON(w, 404, map[string]string{"error": "the delivery's account is gone"})
		return
	}
	var hook connectWebhook
	if it, ok, err := v.KV.Get(r.Context(), kvConnectWebhook, "-"); err != nil || !ok || json.Unmarshal(it.Doc, &hook) != nil {
		writeJSON(w, 409, map[string]string{"error": "no webhook is registered"})
		return
	}
	triggers, err := v.KV.Query(r.Context(), kvConnectTrigger, "")
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "not read"})
		return
	}
	sent := []map[string]any{}
	for _, it := range triggers {
		var t connectTrigger
		if json.Unmarshal(it.Doc, &t) != nil || t.Account != a.ID || t.Slug != ConnectDelivered {
			continue
		}
		status, err := v.sendEvent(r.Context(), hook, t, map[string]string{"delivery": d.ID, "outcome": body.Outcome})
		row := map[string]any{"trigger_id": t.ID, "status": status}
		if err != nil {
			row["error"] = err.Error()
		}
		sent = append(sent, row)
	}
	writeJSON(w, 200, map[string]any{"sent": sent})
}

// sendEvent posts one event to the webhook, signed as a platform signs it.
func (v *Vendor) sendEvent(ctx context.Context, hook connectWebhook, t connectTrigger, data any) (int, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return 0, err
	}
	id := next("evt")
	envelope := map[string]any{"id": id, "type": ConnectEventType, "data": json.RawMessage(raw), "timestamp": time.Now().UTC().Format(time.RFC3339),
		"metadata": map[string]string{"trigger_id": t.ID, "trigger_slug": t.Slug, "connected_account_id": t.Account, "user_id": t.User}}
	body, err := json.Marshal(envelope)
	if err != nil {
		return 0, err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook.URL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", id)
	req.Header.Set("webhook-timestamp", ts)
	req.Header.Set("webhook-signature", connector.SignWebhook(hook.Secret, id, ts, body))
	hc := v.EventClient
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		return 0, errors.New("the webhook didn't answer")
	}
	res.Body.Close()
	return res.StatusCode, nil
}

func (v *Vendor) connectAccountOf(ctx context.Context, id string) (connectAccount, bool) {
	var a connectAccount
	it, ok, err := v.KV.Get(ctx, kvConnectAccount, id)
	if err != nil || !ok || json.Unmarshal(it.Doc, &a) != nil {
		return connectAccount{}, false
	}
	return a, true
}

// keepJSON keeps doc as JSON under pk and sk for connectKept.
func (v *Vendor) keepJSON(ctx context.Context, pk, sk string, doc any) error {
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return v.KV.Put(ctx, store.Item{PK: pk, SK: sk, Doc: raw, TTL: time.Now().Add(connectKept).Unix()}, store.Cond{})
}
