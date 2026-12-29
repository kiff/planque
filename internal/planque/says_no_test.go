package planque

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/fakes"
)

// noOf is what an answer says of who said no.
type noOf struct {
	IsError    bool `json:"isError"`
	Structured struct {
		RefusedBy string `json:"refused_by"`
		Status    int    `json:"status"`
		Code      string `json:"code"`
		Whole     bool   `json:"whole"`
		One       bool   `json:"one"`
		Sent      any    `json:"sent"`
	} `json:"structuredContent"`
}

func readNo(t *testing.T, res any) (n noOf) {
	t.Helper()
	b, err := json.Marshal(res)
	if err != nil || json.Unmarshal(b, &n) != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return n
}

// A call that got no answer of the app's says who said no, in one form: the app, with its status and its own code; or the
// service between, or planque, with planque's code. On an app joined by a sign-in it was told in words alone.
func TestAManagedAppsNoIsSaidInTheOneForm(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	call := func(op string) noOf {
		t.Helper()
		args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"` + op + `"}`)
		permit := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: op, Args: args})
		return readNo(t, e.s.call(context.Background(), g, "reply_ticket", args, permit))
	}
	for op, c := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"op_code":   {`{"data":{"status_code":403},"successful":false,"error":"{\"error\":{\"code\":\"ErrorAccessDenied\",\"message\":\"Access is denied.\"}}"}`, 403, "ErrorAccessDenied"},
		"op_inside": {`{"data":{},"successful":false,"error":"{\"error\":{\"code\":404,\"status\":\"NOT_FOUND\"}}"}`, 404, "NOT_FOUND"},
		"op_none":   {`{"data":{},"successful":false,"error":"No such ticket: 'ticket_demo'"}`, 0, ""},
	} {
		f.executeBody = c.body
		if n := call(op); !n.IsError || n.Structured.RefusedBy != "app" || n.Structured.Status != c.status || n.Structured.Code != c.code || n.Structured.Whole || n.Structured.One {
			t.Errorf("%s: %+v", op, n)
		}
	}
	f.executeStatus, f.executeBody = 403, `{"error":{"message":"this account may not run that action"}}`
	if n := call("op_service"); n.Structured.RefusedBy != "connection" || n.Structured.Code != CodeServiceRefused || n.Structured.Sent != true {
		t.Errorf("the service between said no: %+v", n)
	}
	if n := readNo(t, unreadAnswer("Helpdesk")); !n.IsError || n.Structured.RefusedBy != "connection" || n.Structured.Code != CodeAnswerWithheld || n.Structured.Sent != true {
		t.Errorf("an answer that planque kept back: %+v", n)
	}
}

// An app's own server says no in the same form, from what its text gives. Content of its own is passed on as it came.
func TestAServersNoIsSaidInTheOneForm(t *testing.T) {
	n := readNo(t, refusedByServer(json.RawMessage(`{"content":[{"type":"text","text":"{\"error\":{\"code\":\"resource_missing\"}}"}],"isError":true}`)))
	if !n.IsError || n.Structured.RefusedBy != "app" || n.Structured.Code != "resource_missing" || n.Structured.Whole {
		t.Errorf("a server's no: %+v", n)
	}
	for _, same := range []string{
		`{"content":[{"type":"text","text":"{\"error\":\"a_field\"}"}]}`,
		`{"content":[],"isError":true,"structuredContent":{"why":"its own"}}`,
	} {
		if got := mustJSONString(refusedByServer(json.RawMessage(same))); got != same {
			t.Errorf("%s was changed: %s", same, got)
		}
	}
}
