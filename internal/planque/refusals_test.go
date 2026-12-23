package planque

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A refused connection request is logged with planque's words, so a taf's
// failed step can be read from planque's log; an app whose set-up fails at
// the provider has the provider's cause logged too, its key never (13 Nov
// 2026: Coach said "can't be set up right now" and no one could say why).
func TestARefusedConnectionIsLoggedWithItsReason(t *testing.T) {
	e, f := newConnectorFixture(t)
	var logs logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, nil))

	// An app that waits for an operator.
	st, _ := e.do("POST", "/v1/accounts/"+tenant+"/catalog/connector:composio:own_demo/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup")
	if st != 409 {
		t.Fatalf("an app that needs setting up: %d", st)
	}
	got := logs.String()
	if !strings.Contains(got, `"msg":"connection refused"`) || !strings.Contains(got, `"status":409`) ||
		!strings.Contains(got, `"entry":"connector:composio:own_demo"`) || !strings.Contains(got, "needs setting up first") {
		t.Fatalf("the refusal isn't logged with its reason: %s", got)
	}

	// An app set up on the owner's pick, failing at the provider.
	logs.Reset()
	f.setUpFails = true
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/catalog/connector:composio:ondemand_1/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup")
	if st != 503 || !strings.Contains(out["error"].(string), "can't be set up right now") {
		t.Fatalf("a set-up the provider refused: %d %v", st, out)
	}
	got = logs.String()
	if !strings.Contains(got, `"msg":"app set-up failed"`) || !strings.Contains(got, `"toolkit":"ondemand_1"`) || !strings.Contains(got, "no managed auth") {
		t.Fatalf("the provider's cause isn't logged: %s", got)
	}
	if strings.Contains(got, "synthetic-project-key") {
		t.Fatalf("the project key reached the log: %s", got)
	}
	if !strings.Contains(got, `"msg":"connection refused"`) || !strings.Contains(got, `"status":503`) {
		t.Fatalf("the refusal isn't logged: %s", got)
	}

	// A request that goes through logs nothing of the kind.
	logs.Reset()
	f.setUpFails = false
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/catalog/connector:composio:desk_demo/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup"); st != 201 {
		t.Fatalf("a request that goes through: %d %v", st, out)
	}
	if strings.Contains(logs.String(), "connection refused") {
		t.Fatalf("a request that went through was logged as refused: %s", logs.String())
	}
}

// A description address the owner pasted can carry a token in its query: the
// answer, and so the log, say the address without it, whether the vendor
// answered or the call never got through.
func TestARefusedDescriptionAddressKeepsItsQueryOut(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	e.enrol()
	var logs logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	for _, u := range []string{v.URL + "/missing?token=s3cret-in-query#also-s3cret", "http://127.0.0.1:1/openapi.json?token=s3cret-in-query"} {
		logs.Reset()
		api := map[string]any{"url": u, "auth": map[string]any{"in": "header", "name": "X-API-Key"}}
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": "api_key", "agent": "agt_taf", "tools": []any{}, "api": api}, nil, "k_setup")
		answer := mustJSONString(out)
		if st != 400 || !strings.Contains(answer, "Couldn't read the API description at") || strings.Contains(answer, "s3cret") {
			t.Fatalf("%s: %d %s", u, st, answer)
		}
		if strings.Contains(logs.String(), "s3cret") || !strings.Contains(logs.String(), "connection refused") {
			t.Fatalf("%s: the log: %s", u, logs.String())
		}
	}
}

// A refused tools request is logged too, with its code and the field it names,
// so one log read says what Coach was told to fix (the owner's Refunds: three
// 400s on a grant's tools, with no code in the log).
func TestARefusedToolsRequestIsLoggedWithItsCodeAndField(t *testing.T) {
	e := newEnv(t)
	var logs logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	id := e.listedGrant()
	bad := map[string]any{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true,
		"arguments": map[string]any{"parameters.id": map[string]any{"path": "limit", "type": "integer"}}}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{bad}}, nil, "k_setup"); st != 400 {
		t.Fatalf("tools: %d %v", st, out)
	}
	got := logs.String()
	if !strings.Contains(got, `"msg":"connection refused"`) || !strings.Contains(got, `"code":"argument_name"`) || !strings.Contains(got, `"field":"parameters.id"`) {
		t.Fatalf("logs: %s", got)
	}
}

// A refused approval, behind the device's signature, is logged too: after
// the signature checks, its refusal (here, a digest that isn't the request's)
// is one log read.
func TestARefusedApprovalIsLogged(t *testing.T) {
	e := newEnv(t)
	var logs logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	id := e.listedGrant()
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": "sha256:" + strings.Repeat("0", 64)}, e.phone, ""); st < 400 || st == 500 {
		t.Fatalf("approve with another digest: %d %v", st, out)
	}
	if got := logs.String(); !strings.Contains(got, `"msg":"connection refused"`) || !strings.Contains(got, "/approve") {
		t.Fatalf("logs: %s", got)
	}
}

// A refusal whose answer is long, with every fault of the request in it or a
// guide beside it, is logged with its reason, code and field like any other.
// Only the words are cut, to one log line. An answer that isn't JSON says so.
func TestALongRefusalKeepsItsReasonInTheLog(t *testing.T) {
	refuse := func(answer string) string {
		var logs logLines
		s := &Server{Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
		w := httptest.NewRecorder()
		s.refusalsLogged(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, answer[:len(answer)/2]) // an answer may come in pieces
			_, _ = io.WriteString(w, answer[len(answer)/2:])
		})(w, httptest.NewRequest(http.MethodPost, "/v1/accounts/ten_a/grants", nil))
		if w.Body.String() != answer {
			t.Fatalf("the answer was changed on its way: %d bytes of %d", w.Body.Len(), len(answer))
		}
		return logs.String()
	}
	long := strings.Repeat("g", 9000)

	got := refuse(mustJSONString(map[string]any{"code": "guide_unread", "error": "read the guide first", "field": "tools", "guide": long, "shape": "tools: a list"}))
	for _, want := range []string{`"error":"read the guide first"`, `"code":"guide_unread"`, `"field":"tools"`, `"shape":"tools: a list"`} {
		if !strings.Contains(got, want) {
			t.Errorf("a long guide beside it: no %s in the log: %s", want, got)
		}
	}
	if strings.Contains(got, "gggg") || strings.Contains(got, "answer_unread") {
		t.Errorf("the guide reached the log, or the answer counts as unread: %s", got)
	}

	got = refuse(mustJSONString(map[string]any{"code": "several", "error": "the first fault; " + long, "field": "tools"}))
	if !strings.Contains(got, "the first fault") || !strings.Contains(got, `"code":"several"`) || !strings.Contains(got, `"field":"tools"`) || len(got) > 3000 {
		t.Errorf("long words: %d bytes logged: %.300s", len(got), got)
	}

	if got = refuse("not what planque writes"); !strings.Contains(got, `"answer_unread":true`) || strings.Contains(got, "not what planque writes") {
		t.Errorf("an answer that isn't JSON: %s", got)
	}
}
