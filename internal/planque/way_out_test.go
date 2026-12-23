package planque

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/store"
)

// Each secret is written as an app or a connection provider writes one: in JSON, in a sentence, in Python's quotes, escaped twice.
const (
	asJSON      = `{"message":"Your card was declined.","payment_intent":{"id":"pi_1","client_secret":"pi_1_secret_AbCdEfGhIjKlMnOp"}}`
	inASentence = `Your card was declined: ` + asJSON
	asPython    = `Your card was declined: {'id': 'pi_1', 'client_secret': 'pi_1_secret_AbCdEfGhIjKlMnOp', 'temp_clone_token': 'AAABBBCCCDDDEEEFFF'}`
	twiceOver   = `Your card was declined: {\"id\":\"pi_1\",\"client_secret\":\"pi_1_secret_AbCdEfGhIjKlMnOp\"}`
	theSecret   = "pi_1_secret"
	theToken    = "AAABBBCCC"
	whyItEnded  = "declined"
	theWayIn    = "https://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt"
)

// Invariant: however a call ends and whichever way its app is connected, what lets its holder act is in neither the answer, planque's record of it, nor its log
// Category: exfiltration
// Attack: an app refuses a call, or its provider can't say how it ended, and the words it gives hold the payment's client_secret
// Refused: every end leaves through finish, which asks the one place that takes it out; why the app said no is still told
func TestEveryEndOfACallLeavesByOneWay(t *testing.T) {
	quoted := func(s string) string { return mustJSONString(s) }
	type end struct {
		way, how string
		call     func(t *testing.T, e *env) string
		says     string
	}
	managed := func(status int, bodies ...string) func(*testing.T, *env) string {
		return func(t *testing.T, _ *env) string {
			e, f := newConnectorFixture(t)
			g := connectConnector(t, e, f)
			f.executeStatus, f.executeBodies, f.executeBody = status, bodies[1:], bodies[0]
			return ended(t, e, func() string {
				return callOf(e, g, "reply_ticket", map[string]any{"ticket": "ticket_demo", "text": "hello"})(nil, "op_1", "look")
			})
		}
	}
	server := func(answers func(string) (any, string)) func(*testing.T, *env) string {
		return func(t *testing.T, e *env) string {
			g := e.connect()
			e.vendor.Answers = answers
			return ended(t, e, func() string {
				return callOf(e, g, "create_refund", map[string]any{"charge": "ch_1", "amount": 10})(nil, "op_1", "look")
			})
		}
	}
	key := func(amount int) func(*testing.T, *env) string {
		return func(t *testing.T, e *env) string {
			g := e.connectAPI(newRESTVendor(t))
			return ended(t, e, func() string {
				return callOf(e, g, "create_refund", map[string]any{"charge": "ch_1", "amount": amount})(nil, "op_1", "look")
			})
		}
	}
	unauthorized := `{"data":{"status_code":401},"successful":false,"error":` + quoted(inASentence) + `}`
	ends := []end{
		{"managed", "done", managed(0, `{"data":`+asJSON+`,"successful":true}`), "pi_1"},
		{"managed", "refused by the app", managed(0, `{"data":{},"successful":false,"error":`+quoted(inASentence)+`}`), whyItEnded},
		{"managed", "refused, in Python's quotes", managed(0, `{"data":{},"successful":false,"error":`+quoted(asPython)+`}`), whyItEnded},
		{"managed", "refused, escaped twice", managed(0, `{"data":{},"successful":false,"error":`+quoted(twiceOver)+`}`), whyItEnded},
		{"managed", "refused by the provider", managed(403, `{"error":{"message":`+quoted(inASentence)+`}}`), whyItEnded},
		{"managed", "unknown", managed(502, `{"message":`+quoted(inASentence)+`}`), whyItEnded},
		{"managed", "signed out, tried twice", managed(0, unauthorized, unauthorized, unauthorized), ""},
		{"server", "done", server(func(string) (any, string) { return toolResult(asJSON, false), "" }), "pi_1"},
		{"server", "done, in its parts", server(func(string) (any, string) {
			return map[string]any{"content": []any{}, "structuredContent": json.RawMessage(asJSON)}, ""
		}), "pi_1"},
		{"server", "refused", server(func(string) (any, string) { return toolResult(asPython, true), "" }), whyItEnded},
		{"server", "refused, with a link in", server(func(string) (any, string) {
			return toolResult(`{"error":"expired, so declined","reset_url":"`+theWayIn+`"}`, true), ""
		}), whyItEnded},
		{"server", "refused with a link alone", server(func(string) (any, string) { return toolResult(theWayIn, true), "" }), "left out"},
		{"server", "done, with Stripe's way back", server(func(string) (any, string) {
			return toolResult(`{"id":"pi_1","next":"https://shop.example.com/back?payment_intent=pi_1&payment_intent_client_secret=pi_1_secret_AbCdEfGhIjKlMnOp&redirect_status=failed","setup_intent_client_secret":"pi_1_secret_AbCdEfGhIjKlMnOp"}`, false), ""
		}), "pi_1"},
		{"server", "an error of the protocol", server(func(string) (any, string) { return nil, inASentence }), whyItEnded},
		{"key", "done", key(497), "pi_2"},
		{"key", "refused", key(498), whyItEnded},
	}
	for _, c := range ends {
		t.Run(c.way+", "+c.how, func(t *testing.T) {
			got := c.call(t, newEnv(t))
			for _, secret := range []string{theSecret, "pi_2_secret", theToken, "9fK2mQ7x"} {
				if strings.Contains(got, secret) {
					t.Errorf("%s is handed over: %s", secret, got)
				}
			}
			if !strings.Contains(got, c.says) {
				t.Errorf("why, or what else it answered, went too: %s", got)
			}
		})
	}
}

// ended is what a call leaves behind: its answer, each record planque holds after it, and its log.
func ended(t *testing.T, e *env, call func() string) string {
	t.Helper()
	var logged bytes.Buffer
	e.s.Logger = slog.New(slog.NewTextHandler(&logged, nil))
	out := call()
	items, err := e.s.KV.Query(t.Context(), tenantPK(tenant), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		out += "\n" + string(it.Doc)
	}
	return out + "\n" + logged.String()
}

// An answer planque kept before a rule was written is asked for again: it leaves by the rule as it stands.
func TestAKeptAnswerLeavesByTheSameWay(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.vendor.Answers = func(string) (any, string) { return toolResult(asJSON, false), "" }
	call := func() string {
		return callOf(e, g, "create_refund", map[string]any{"charge": "ch_1", "amount": 10})(nil, "op_1", "look")
	}
	call()
	key := skOp(g.ID, "op_1")
	var op operation
	it, err := getDoc(t.Context(), e.s.KV, tenantPK(tenant), key, &op)
	if err != nil {
		t.Fatal(err)
	}
	op.Result, op.SealedResult = json.RawMessage(mustJSONString(toolResult(asJSON, false))), nil
	if err := putDoc(t.Context(), e.s.KV, it, op, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if again := call(); strings.Contains(again, theSecret) || !strings.Contains(again, "pi_1") {
		t.Fatalf("asked again: %s", again)
	}
}

// The rule the test above rests on, held by the code itself: once a call is claimed it ends by finish or completed alone, finish
// asks the way out, and nothing else in the package takes a link or a field out of an answer, so nobody writes a way of their own.
func TestNothingCutsAnAnswerButTheWayOut(t *testing.T) {
	cutters := map[string][]string{ // what cuts, and where it may be called from
		"withoutLinks":      {"way_out.go"},
		"withoutLinksIn":    {"way_out.go"},
		"withoutEntryLinks": {"way_out.go"},
		"refusalWithout":    {"image_links.go"},
		"newCutter":         {"image_links.go"},
		"cutLinks":          {"image_links.go", "entry_links.go"},
		"cutEntryLinks":     {"image_links.go", "entry_links.go"},
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	asked, claimed := false, false
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				called := calledName(call)
				if where, cuts := cutters[called]; cuts && !slices.Contains(where, name) {
					t.Errorf("%s: %s cuts an answer by itself (%s): hand on what the app said, and let it leave through wayOut", fset.Position(call.Pos()), fn.Name.Name, called)
				}
				if fn.Name.Name == "finish" && called == "leaves" {
					asked = true
				}
				return true
			})
			if name == "relay.go" && fn.Name.Name == "call" {
				claimed = endsByFinish(t, fset, fn)
			}
		}
	}
	if !asked {
		t.Error("finish no longer asks the way out")
	}
	if !claimed {
		t.Error("the claim of an operation wasn't found in call")
	}
}

// endsByFinish says that every return after an operation is claimed is finish's, or the record's, which finish wrote.
func endsByFinish(t *testing.T, fset *token.FileSet, fn *ast.FuncDecl) bool {
	var claim token.Pos
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == "OpStarted" {
			claim = id.Pos()
		}
		return true
	})
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if _, inner := n.(*ast.FuncLit); inner {
			return false
		}
		r, ok := n.(*ast.ReturnStmt)
		if !ok || !claim.IsValid() || r.Pos() < claim {
			return true
		}
		call, _ := r.Results[0].(*ast.CallExpr)
		if call == nil || !slices.Contains([]string{"finish", "completed", "recorded", "refused"}, calledName(call)) {
			t.Errorf("%s: a call ends without finish", fset.Position(r.Pos()))
		}
		return true
	})
	return claim.IsValid()
}

func calledName(call *ast.CallExpr) string {
	switch f := call.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}
