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

	"github.com/kiff/planque/internal/fakes"
)

// answering puts `with` where the vendor's answer says `was`.
type answering struct{ was, with string }

func (a answering) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	b = bytes.ReplaceAll(b, []byte(a.was), []byte(a.with))
	res.Body, res.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
	res.Header.Del("Content-Length")
	return res, err
}

// The three ways an app answers, each by a real call of a tool that writes: what it made is kept, what it only
// looked at is not, and KIFF's word in the permit is what says which.
func TestEveryWayAnAppAnswersLeavesOutTheSameLinks(t *testing.T) {
	const pass = "https://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt"
	ways := map[string]func(t *testing.T, said string) func(args map[string]any, op, does string) string{
		"a managed app": func(t *testing.T, said string) func(map[string]any, string, string) string {
			e, f := newConnectorFixture(t)
			g := connectConnector(t, e, f)
			f.executeBody = `{"data":{"id":"r1","made":"` + said + `"},"successful":true}`
			return callOf(e, g, "reply_ticket", map[string]any{"ticket": "ticket_demo", "text": "hello"})
		},
		"the vendor's own server": func(t *testing.T, said string) func(map[string]any, string, string) string {
			e := newEnv(t)
			g := e.connect()
			e.s.MCP.HTTP = &http.Client{Transport: answering{`\"refund\"`, `\"` + said + `\"`}}
			return callOf(e, g, "create_refund", map[string]any{"charge": "ch_1", "amount": 10})
		},
		"an API with a key": func(t *testing.T, said string) func(map[string]any, string, string) string {
			e := newEnv(t)
			v := newRESTVendor(t)
			g := e.connectAPI(v)
			inner := v.Server.Config.Handler
			v.Server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec := httptest.NewRecorder()
				inner.ServeHTTP(rec, r)
				w.WriteHeader(rec.Code)
				_, _ = io.WriteString(w, strings.ReplaceAll(rec.Body.String(), "succeeded", said))
			})
			return callOf(e, g, "create_refund", map[string]any{"charge": "ch_1", "amount": 10})
		},
	}
	for way, open := range ways {
		t.Run(way, func(t *testing.T) {
			for i, c := range []struct {
				what, said, does string
				cut              bool
			}{
				{"what the call made", pass, "change", false},
				{"what a call that reached nobody made", pass, "plain", true}, // KIFF let it run without asking for what comes back
				{"what the call only looked at", pass, "look", true},
				{"KIFF doesn't say", pass, "", true},
				{"what KIFF signed to hand over", pass, "hand_over", false},
				{"in words, handed over", "open " + pass + " now", "hand_over", false},
				{"a word planque doesn't know", pass, "hand_over_all", true},
				{"KIFF's word in other letters", pass, "Hand_Over", true},
				{"in words, in what a change answers", "open " + pass + " now", "change", true},
			} {
				call := open(t, c.said)
				out := call(nil, "op_way_"+string(rune('a'+i)), c.does)
				if strings.Contains(out, holeOpens) != c.cut || strings.Contains(out, "token=9fK2") == c.cut {
					t.Errorf("%s: %s", c.what, out)
				}
			}
			// A write that holds the hole is refused, and the vendor is never asked.
			call := open(t, "ok")
			for _, field := range []string{"text", "charge"} {
				out := call(map[string]any{field: "see " + linkLeftOut}, "op_hole_"+field, "change")
				if strings.Contains(out, "stands where a link was") {
					return
				}
			}
			t.Error("a write that holds the hole was sent")
		})
	}
}

// callOf calls tool with args, some changed, on a permit for exactly that.
func callOf(e *env, g *Grant, tool string, base map[string]any) func(map[string]any, string, string) string {
	return func(changed map[string]any, op, does string) string {
		args := map[string]any{IdempotencyArg: op}
		for k, v := range base {
			args[k] = v
		}
		for k, v := range changed {
			if _, takes := base[k]; takes {
				args[k] = v
			}
		}
		raw, _ := json.Marshal(args)
		p := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: tool, Sub: "agt_taf", Op: op, Args: raw, Does: does})
		return mustJSONString(e.s.call(context.Background(), g, tool, raw, p))
	}
}
