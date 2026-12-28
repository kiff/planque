package planque

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/trace"
)

// relayed is one tools/call through the relay's own handler, as KIFF's gateway makes it.
func relayed(t *testing.T, s *Server, g *Grant, transport, tool, args, permitToken string) string {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	r.SetPathValue("tenant", g.Tenant)
	r.SetPathValue("id", g.ID)
	r.Header.Set("Authorization", "Bearer "+transport)
	r.Header.Set(permit.Header, permitToken)
	w := httptest.NewRecorder()
	s.relay(w, r.WithContext(trace.With(r.Context(), trace.New())))
	if w.Code != http.StatusOK {
		t.Fatalf("relay: %d %s", w.Code, w.Body)
	}
	return w.Body.String()
}

// appHealthEnv is a managed app's connection, its log kept, and a transport credential the test knows.
func appHealthEnv(t *testing.T) (e *env, f *connectorFixture, call func(op string) string, lines func() []map[string]any) {
	e, f = newConnectorFixture(t)
	g := connectConnector(t, e, f)
	const transport = "transport-of-the-test"
	sum := sha256.Sum256([]byte(transport))
	g.Transports = append(g.Transports, hex.EncodeToString(sum[:]))
	if err := putDoc(context.Background(), e.kv, store.Item{PK: tenantPK(g.Tenant), SK: skGrant(g.ID), Ver: g.ver + 1}, g, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	var l logLines
	e.s.Logger = slog.New(trace.Handler{Next: slog.NewJSONHandler(&l, nil)}) // as cmd/planque makes it
	call = func(op string) string {
		args := `{"ticket":"ticket_of_somebody","text":"words of somebody","planque_op":"` + op + `"}`
		return relayed(t, e.s, g, transport, "reply_ticket", args, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: op, Args: json.RawMessage(args)}))
	}
	lines = func() (out []map[string]any) {
		for _, b := range bytes.Split([]byte(l.String()), []byte("\n")) {
			var m map[string]any
			if json.Unmarshal(b, &m) == nil && slices.Contains([]any{"call ended", "an app is failing", "an app works again"}, m["msg"]) {
				out = append(out, m)
			}
		}
		return out
	}
	return e, f, call, lines
}

// Each call leaves one line saying the app and how it ended, in the words the operator counts by, and a call answered
// from the record leaves none.
func TestEachCallSaysItsAppAndHowItEnded(t *testing.T) {
	_, f, call, lines := appHealthEnv(t)
	step := func(op, end string, more map[string]any) {
		t.Helper()
		n := len(lines())
		call(op)
		got := lines()
		if len(got) != n+1 {
			t.Fatalf("%s: %d lines more, want one: %v", op, len(got)-n, got)
		}
		l := got[n]
		if l["app"] != "desk-demo" || l["does"] == "unread" || l["end"] != end {
			t.Errorf("%s: %v, want %s", op, l, end)
		}
		for k, v := range more {
			if l[k] != v {
				t.Errorf("%s: %s is %v, want %v", op, k, l[k], v)
			}
		}
	}
	step("op_right", endRight, map[string]any{"sent": true})
	n := len(lines())
	call("op_right")
	if len(lines()) != n {
		t.Error("an answer from the record was counted as a call")
	}
	f.executeBody = `{"data":{"status_code":404},"successful":false,"error":"No such ticket: 'ticket_of_somebody'"}`
	step("op_no", endByApp, map[string]any{"status": float64(404), "sent": true})
	f.executeStatus, f.executeBody = 502, `{"message":"upstream timed out for somebody"}`
	step("op_5xx", endByApp, map[string]any{"status": float64(502)})
	f.executeStatus, f.executeBody = 0, ""
	f.accountDown = true
	step("op_down", endNoAnswer, map[string]any{"code": CodeVendorUnreachable, "sent": false})
	f.accountDown = false
	f.executeBody = `{"data":{"status_code":401},"successful":false,"error":"the access expired"}`
	step("op_401", endSignedOut, map[string]any{"sent": true})
	f.executeBody = ""
	f.accountStatus = "EXPIRED"
	step("op_out", endSignedOut, map[string]any{"sent": false})
}

// A call's line says how long its answer is, and holds none of it.
func TestACallsLineSaysHowLongItsAnswerIs(t *testing.T) {
	_, f, call, lines := appHealthEnv(t)
	f.executeBody = `{"data":{"note":"` + strings.Repeat("somebody ", 5000) + `"},"successful":true}`
	call("op_long")
	f.executeBody = ""
	call("op_short")
	got := lines()
	if len(got) != 2 {
		t.Fatalf("%d lines", len(got))
	}
	long, _ := got[0]["answer_bytes"].(float64)
	short, _ := got[1]["answer_bytes"].(float64)
	if long < 45000 || short <= 0 || short > 5000 {
		t.Errorf("answers of %v and %v bytes", long, short)
	}
	for _, l := range got {
		if b, _ := json.Marshal(l); strings.Contains(string(b), "somebody") {
			t.Errorf("a line holds its answer: %.200s", b)
		}
	}
}

// endedLines is what e's log says of its calls from now on.
func endedLines(e *env) func() []map[string]any {
	var l logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&l, nil))
	return func() (out []map[string]any) {
		for _, b := range strings.Split(l.String(), "\n") {
			var m map[string]any
			if json.Unmarshal([]byte(b), &m) == nil && m["msg"] == "call ended" {
				out = append(out, m)
			}
		}
		return out
	}
}

// slowRecord is a store whose clock goes on by a second as a connection is read.
type slowRecord struct {
	store.KV
	read func()
}

func (k slowRecord) Get(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	if strings.HasPrefix(sk, "GRANT#") {
		k.read()
	}
	return k.KV.Get(ctx, pk, sk)
}

// A call's line counts what planque reads before it knows what's asked: a call waits for that as for the app.
func TestACallsTimeBeginsWithItsConnection(t *testing.T) {
	e, _, call, lines := appHealthEnv(t)
	now := time.Now()
	e.s.Now = func() time.Time { return now }
	e.s.KV = slowRecord{e.s.KV, func() { now = now.Add(time.Second) }}
	call("op_1")
	if said := lines(); len(said) != 1 || said[0]["ms"].(float64) < 1000 {
		t.Fatalf("%v, for a connection that took a second to read", said)
	}
}

// An app reached with a key, and one on its own server, say their status too: without it their 5xx would read as a plain
// refusal, and an app that's down for everybody would never count.
func TestEveryWayToAnAppSaysItsStatus(t *testing.T) {
	last := func(t *testing.T, lines []map[string]any, end string, status any) {
		t.Helper()
		if len(lines) == 0 {
			t.Fatal("no line")
		}
		if l := lines[len(lines)-1]; l["end"] != end || l["status"] != status || l["app"] != anotherApp {
			t.Errorf("%v, want %s and %v", l, end, status)
		}
	}
	t.Run("with a key", func(t *testing.T) {
		e := newEnv(t)
		e.connectAPI(newRESTVendor(t))
		lines := endedLines(e)
		for _, c := range []struct {
			charge string
			amount int
			end    string
			status any
		}{{"ch_1", 5, endRight, nil}, {"ch_boom", 5, endByApp, float64(503)}, {"ch_1", 499, endByApp, float64(402)}} {
			if _, err := e.kiff.Call(context.Background(), "k_taf", "create_refund", map[string]any{"charge": c.charge, "amount": c.amount}); err != nil {
				t.Fatal(err)
			}
			last(t, lines(), c.end, c.status)
		}
	})
	t.Run("on its own server", func(t *testing.T) {
		e := newEnv(t)
		e.connect()
		answer := ""
		e.s.MCP = &mcp.Client{HTTP: &http.Client{Transport: applicationTransport(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if _ = json.Unmarshal(b, &m); m.Method != "tools/call" || answer == "" {
				return http.DefaultTransport.RoundTrip(r)
			}
			return &http.Response{StatusCode: 503, Header: http.Header{"Content-Type": {"application/json"}}, Request: r,
				Body: io.NopCloser(strings.NewReader(strings.Replace(answer, "ID", string(m.ID), 1)))}, nil
		})}}
		lines := endedLines(e)
		for _, c := range []struct {
			answer, end string
			status      any
		}{{"", endRight, nil}, {`{"jsonrpc":"2.0","id":ID,"error":{"code":-32603,"message":"down"}}`, endByApp, float64(503)}, {"<html>down", endNoAnswer, nil}} {
			answer = c.answer
			if _, err := e.kiff.Call(context.Background(), "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 5}); err != nil {
				t.Fatal(err)
			}
			last(t, lines(), c.end, c.status)
		}
	})
}

// An answer planque couldn't pass on isn't right: the person got none.
func TestAnAnswerWithheldIsNotRight(t *testing.T) {
	e := &ending{ended: true, state: OpDone}
	if end, code := e.how(unreadAnswer("Helpdesk")); end != endByUs || code != CodeAnswerWithheld {
		t.Errorf("%s %s", end, code)
	}
	// The service that reaches the app said no itself: that's no refusal of planque's.
	if end, code := e.how(noAnswer(CodeServiceRefused, "refused")); end != endByApp || code != CodeServiceRefused {
		t.Errorf("%s %s", end, code)
	}
}

// racing is a table where another call's row lands between this one's read and its write, once.
type racing struct {
	store.KV
	other func()
}

func (r *racing) Get(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	it, ok, err := r.KV.Get(ctx, pk, sk)
	if pk == healthPK && r.other != nil {
		f := r.other
		r.other = nil
		f()
	}
	return it, ok, err
}

// Two calls that end at once are both counted.
func TestTwoCallsThatEndAtOnceAreBothCounted(t *testing.T) {
	ctx, kv := context.Background(), &store.Memory{}
	(&Server{KV: kv}).noteApp(ctx, "desk", true)
	r := &racing{KV: kv, other: func() { (&Server{KV: kv}).noteApp(ctx, "desk", true) }}
	(&Server{KV: r}).noteApp(ctx, "desk", true)
	var h appHealth
	if _, err := getDoc(ctx, kv, healthPK, "desk", &h); err != nil || h.Bad != 3 {
		t.Errorf("%+v %v, want 3 bad endings", h, err)
	}
}

// A call planque refuses before it reads the permit has its line too.
func TestACallRefusedBeforeItsPermitHasItsLine(t *testing.T) {
	e, _, _, lines := appHealthEnv(t)
	gs, _ := e.kv.Query(context.Background(), tenantPK(tenant), skGrant(""))
	var g Grant
	_ = json.Unmarshal(gs[len(gs)-1].Doc, &g)
	relayed(t, e.s, &g, "transport-of-the-test", "reply_ticket", `{"planque_op":"x"}`, "not a permit")
	got := lines()
	if len(got) != 1 || got[0]["end"] != endByUs || got[0]["code"] != CodePermitInvalid || got[0]["does"] != "unread" || got[0]["sent"] != false {
		t.Fatalf("%v", got)
	}
}

// The line, as production writes it with its request's trace, holds these fields and no other, and nothing of anyone is in it or in the app's row.
func TestACallsLineHoldsNothingOfAnyone(t *testing.T) {
	e, f, call, lines := appHealthEnv(t)
	call("op_1")
	f.executeStatus, f.executeBody = 500, `{"message":"words of somebody"}`
	call("op_2")
	fields := []string{"time", "level", "msg", "app", "does", "end", "ms", "answer_bytes", "sent", "code", "status", "trace", "span"}
	for _, l := range lines() {
		for k := range l {
			if !slices.Contains(fields, k) {
				t.Errorf("a call's line has %q", k)
			}
		}
		if l["trace"] == nil {
			t.Error("the line isn't as production writes it: it has no trace")
		}
	}
	rows, _ := e.kv.Query(context.Background(), healthPK, "")
	if len(rows) != 1 || rows[0].SK != "desk-demo" {
		t.Fatalf("rows %v", rows)
	}
	all, _ := json.Marshal(lines())
	for _, s := range []string{"somebody", tenant, "agt_taf", "account_demo", "op_1", "reply_ticket", "ticket"} {
		if strings.Contains(string(all), s) || strings.Contains(string(rows[0].Doc), s) {
			t.Errorf("%q is kept", s)
		}
	}
	var row map[string]any
	_ = json.Unmarshal(rows[0].Doc, &row)
	for k := range row {
		if !slices.Contains([]string{"worked", "bad", "since", "failing"}, k) {
			t.Errorf("the row has %q", k)
		}
	}
}

// An app is failing after three bad endings in a row over ten minutes, said once, and once more when it works.
func TestAnAppThatBreaksIsSaidOnceAndWhenItWorksAgain(t *testing.T) {
	at := time.Date(2026, 12, 23, 1, 2, 3, 0, time.UTC)
	type c struct {
		after time.Duration
		bad   bool
	}
	for name, x := range map[string]struct {
		calls       []c
		began, over int
	}{
		"three over ten minutes":             {[]c{{0, true}, {5 * time.Minute, true}, {5 * time.Minute, true}}, 1, 0},
		"said once":                          {[]c{{0, true}, {5 * time.Minute, true}, {5 * time.Minute, true}, {time.Hour, true}, {time.Hour, true}}, 1, 0},
		"one bad minute":                     {[]c{{0, true}, {20 * time.Second, true}, {20 * time.Second, true}, {20 * time.Second, true}}, 0, 0},
		"a bad minute that lasts":            {[]c{{0, true}, {20 * time.Second, true}, {20 * time.Second, true}, {10 * time.Minute, true}}, 1, 0},
		"one right between":                  {[]c{{0, true}, {9 * time.Minute, true}, {time.Minute, false}, {time.Minute, true}, {9 * time.Minute, true}}, 0, 0},
		"works again, then breaks once more": {[]c{{0, true}, {5 * time.Minute, true}, {5 * time.Minute, true}, {time.Minute, false}, {time.Minute, false}, {time.Minute, true}, {5 * time.Minute, true}, {5 * time.Minute, true}}, 2, 1},
	} {
		h, now, began, over := appHealth{}, at, 0, 0
		for _, call := range x.calls {
			now = now.Add(call.after)
			n, write, b, o := h.next(now, call.bad)
			if b {
				began++
			}
			if o {
				over++
			}
			if write {
				h = n
			} else if n != h && call.bad {
				t.Errorf("%s: a change that isn't written", name)
			}
		}
		if began != x.began || over != x.over {
			t.Errorf("%s: began %d, over %d; want %d, %d", name, began, over, x.began, x.over)
		}
	}
	// While all is well, an app's row is written once an hour, whatever its calls.
	h, _, _, _ := appHealth{}.next(at, false)
	if _, write, _, _ := h.next(at.Add(50*time.Minute), false); write {
		t.Error("a second right call in the hour is written")
	}
	if _, write, _, _ := h.next(at.Add(time.Hour), false); !write {
		t.Error("a right call an hour later isn't written")
	}
}

// Only the app's fault or ours counts: the call's own refusals and one person's sign-in never do.
func TestOnlyAnAppsOwnFaultCounts(t *testing.T) {
	for _, x := range []struct {
		end, code string
		status    int
		want      bool
	}{
		{endByApp, "", 500, true}, {endByApp, "", 503, true}, {endNoAnswer, "", 0, true}, {endNoAnswer, CodeVendorUnreachable, 0, true},
		{endByUs, CodeDefinitionUnread, 0, true}, {endByApp, "", 404, false}, {endByApp, "", 429, false}, {endByApp, "", 0, false},
		{endSignedOut, "", 0, false}, {endByUs, CodePermitInvalid, 0, false}, {endByUs, CodeArgumentsRefused, 0, false}, {endRight, "", 200, false},
	} {
		if got := broken(x.end, x.code, x.status); got != x.want {
			t.Errorf("%+v: %v", x, got)
		}
	}
}

// downKV is a table whose health rows can't be read or written.
type downKV struct{ store.KV }

func (d downKV) Get(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	if pk == healthPK {
		<-ctx.Done() // as slow as it may be
		return store.Item{}, false, errors.New("down")
	}
	return d.KV.Get(ctx, pk, sk)
}

// The row decides nothing: with its table down, the call is answered as it was, and waits healthWait at most.
func TestARowThatCantBeKeptChangesNoCall(t *testing.T) {
	e, _, call, _ := appHealthEnv(t)
	want := call("op_up")
	e.s.KV = downKV{e.kv}
	start := time.Now()
	if got := call("op_kept"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if took := time.Since(start); took > healthWait+2*time.Second {
		t.Errorf("the call waited %v", took)
	}
}

// The alarm reads the two lines by their exact words.
func TestTheAlarmReadsTheLinesPlanqueWrites(t *testing.T) {
	b, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	e, _, _, lines := appHealthEnv(t)
	now := time.Now()
	e.s.Now = func() time.Time { return now }
	for _, bad := range []bool{true, true, true, false} {
		e.s.noteApp(context.Background(), "desk-demo", bad)
		now = now.Add(5 * time.Minute)
	}
	var said []string
	for _, l := range lines() {
		if m := l["msg"].(string); m != "call ended" {
			said = append(said, m)
			if l["level"] != "WARN" || l["app"] != "desk-demo" {
				t.Errorf("%v", l)
			}
			if !strings.Contains(string(b), `($.msg = "`+m+`")`) {
				t.Errorf("deploy/aws.sh has no alarm on %q", m)
			}
		}
	}
	if len(said) != 2 {
		t.Errorf("said %v, want that it's failing and that it works again", said)
	}
}

// The alarm on a late list reads the line and the fields that planque writes of a list, and leaves out one asked for with
// the ended connections, which no card waits for.
func TestTheLateListsAlarmReadsTheLineOfAList(t *testing.T) {
	b, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	e, _, _, _ := appHealthEnv(t)
	var l logLines
	e.s.Logger = slog.New(trace.Handler{Next: slog.NewJSONHandler(&l, nil)}) // as cmd/planque makes it
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants", nil, e.phone, ""); st != 200 {
		t.Fatalf("%d %v", st, out)
	}
	for _, line := range bytes.Split([]byte(l.String()), []byte("\n")) {
		var m map[string]any
		if json.Unmarshal(line, &m) != nil || m["list_ms"] == nil {
			continue
		}
		if _, ok := m["list_ms"].(float64); !ok || m["ended"] != false {
			t.Errorf("%s", line)
		}
		for _, part := range []string{fmt.Sprintf(`(\$.msg = \"%s\") && (\$.ended IS FALSE)`, m["msg"]), `metricValue=\$.list_ms"`} {
			if !strings.Contains(string(b), part) {
				t.Errorf("deploy/aws.sh has no alarm reading %s", part)
			}
		}
		return
	}
	t.Error("a list says nothing of its time")
}
