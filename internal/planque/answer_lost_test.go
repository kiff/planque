package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/fakes"
)

// saysLost holds res to what KIFF, and the app's own record, are told of a call whose end nobody knows.
func saysLost(t *testing.T, way string, res []byte) {
	t.Helper()
	var said struct {
		IsError    bool           `json:"isError"`
		Structured map[string]any `json:"structuredContent"`
	}
	if err := json.Unmarshal(res, &said); err != nil || !said.IsError || said.Structured["refused_by"] != "connection" ||
		said.Structured["code"] != contract.CodeAnswerLost || said.Structured["sent"] != "unknown" {
		t.Errorf("%s: KIFF isn't told that nobody knows the end of it: %s", way, res)
	}
	var app any
	_ = json.Unmarshal(res, &app)
	if end, code := (&ending{ended: true, state: OpUnknown}).how(app); end != endNoAnswer || code != "" || !broken(end, code, 0) {
		t.Errorf("%s: in its app's record: %s %q", way, end, code)
	}
}

// A payment whose answer was lost was told in words alone, which KIFF read as an error the app answered: asked for again, it
// went out twice. Whatever way the app is reached, KIFF is told by a code.
func TestACallWhoseAnswerWasLostSaysSo(t *testing.T) {
	ctx := context.Background()
	// The app does what was asked, and its answer never comes.
	drop := func(w http.ResponseWriter, r *http.Request, app http.Handler) {
		app.ServeHTTP(w, r)
		panic(http.ErrAbortHandler)
	}

	t.Run("by a key", func(t *testing.T) {
		e := newEnv(t)
		v := newRESTVendor(t)
		e.connectAPI(v)
		for charge, way := range map[string]string{"ch_boom": "the app broke", "ch_away": "sent somewhere else"} {
			res, _ := e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": charge, "amount": 5})
			saysLost(t, way, res.Result)
		}
		app := v.Config.Handler
		v.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			drop(httptest.NewRecorder(), r, app)
		})
		res, _ := e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 5})
		saysLost(t, "no answer", res.Result)
	})

	t.Run("by the app's own server", func(t *testing.T) {
		e := newEnv(t)
		e.connect()
		app := e.vendor.Config.Handler
		e.vendor.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte(`"tools/call"`)) {
				drop(httptest.NewRecorder(), r, app)
			}
			app.ServeHTTP(w, r)
		})
		res, err := e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 5})
		if err != nil {
			t.Fatal(err)
		}
		saysLost(t, "no answer", res.Result)
	})

	t.Run("by the managed connection", func(t *testing.T) {
		e, f := newConnectorFixture(t)
		g := connectConnector(t, e, f)
		args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_lost"}`)
		permit := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: "op_lost", Args: args})
		f.executeStatus, f.executeBody = 502, `{"message":"upstream timed out"}`
		first := mustJSONString(e.s.call(ctx, g, "reply_ticket", args, permit))
		saysLost(t, "no confirmed result", []byte(first))
		// The same call again is answered from the record, and says the same.
		f.executeStatus, f.executeBody = 200, `{"data":{},"successful":true}`
		sent := f.executions
		saysLost(t, "the same call again", []byte(mustJSONString(e.s.call(ctx, g, "reply_ticket", args, permit))))
		if f.executions != sent {
			t.Error("a call whose answer was lost was sent again")
		}
		// The app's own no is an answer.
		f.executeBody = `{"data":{},"successful":false,"error":"No such ticket"}`
		args = json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_no"}`)
		permit = e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: "op_no", Args: args})
		if no := mustJSONString(e.s.call(ctx, g, "reply_ticket", args, permit)); strings.Contains(no, contract.CodeAnswerLost) || !strings.Contains(no, "refused it") {
			t.Errorf("the app's own no: %s", no)
		}
	})

	t.Run("a message by Telegram's bot", func(t *testing.T) {
		e := newEnv(t)
		f := newTelegramFake(t, e)
		e.enrol()
		ask := map[string]any{"kind": "api_key", "agent": "agt_taf", "tools": []map[string]any{}, "api": map[string]any{"url": TelegramDescription}}
		_, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", ask, nil, "k_setup")
		at := "/v1/accounts/" + tenant + "/grants/" + out["id"].(string)
		e.giveKey(out["id"].(string), out["digest"].(string), f.token)
		_, out = e.do("POST", at+"/tools", map[string]any{"tools": []map[string]any{{"tool": "send_message", "name": "send_message", "title": "Answer in Telegram"}}}, nil, "k_setup")
		if st, out := e.do("POST", at+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, ""); st != 200 {
			t.Fatalf("approve: %d %v", st, out)
		}
		app := f.Config.Handler
		f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			drop(httptest.NewRecorder(), r, app)
		})
		res, err := e.kiff.Call(ctx, "k_taf", "send_message", map[string]any{"chat_id": "-100200300", "text": "It left today."})
		if err != nil {
			t.Fatal(err)
		}
		saysLost(t, "no answer", res.Result)
	})
}
