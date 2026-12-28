package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
)

// replyOn makes a permitted reply on g, as KIFF's gateway would after allowing it.
func replyOn(e *env, g *Grant, op string) string {
	args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"` + op + `"}`)
	permit := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: op, Args: args})
	return mustJSONString(e.s.call(context.Background(), g, "reply_ticket", args, permit))
}

// What a provider tags a tool and what KIFF classes it are two words from two parties, and they often differ: a list of
// notebooks is tagged read-only, and KIFF holds it. A tool whose tag never changed is called, whatever KIFF says of it.
func TestAToolWhoseTagIsntKIFFsClassIsCalled(t *testing.T) {
	for _, c := range []struct{ name, tags, class string }{
		{"tagged read-only, and no read to KIFF", `["readOnlyHint"]`, "write"},
		{"a read to KIFF, with no tag", `[]`, "read"},
		{"both say a read", `["readOnlyHint"]`, "read"},
		{"neither does", `[]`, "write"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			f.replyTags = c.tags
			e.kiff.Classes = map[string]kiff.ToolClass{"DESK_DEMO_REPLY": {Class: c.class, Floor: c.class}, "reply_ticket": {Class: c.class, Floor: c.class}}
			g := connectConnector(t, e, f)
			if got := g.Tools[0].Connector.ReadOnly; got != (c.class == "read") {
				t.Fatalf("the grant doesn't hold KIFF's word: read %v", got)
			}
			got := replyOn(e, g, "op_tag")
			if f.executions != 1 || strings.Contains(got, `"isError":true`) {
				t.Fatalf("called %d times: %s", f.executions, got)
			}
			if g, _ = e.s.loadGrant(context.Background(), tenant, g.ID); g.Paused != nil {
				t.Fatalf("the connection is paused: %+v", g.Paused)
			}
		})
	}
}

// A connection paused before each party's word had a field of its own goes on by itself where those two words are all that
// differs: its person approves nothing, since nothing changed. Every other pause stands.
func TestAPauseThatRestsOnNoChangeEnds(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name, tags string
		changed    bool
		scopes     []string
		pause      Pause
		ends       bool
		field      string
	}{
		{"the two words alone differ", `["readOnlyHint"]`, false, nil, Pause{Kind: pauseChanged}, true, ""},
		{"paused before kinds were kept", `["readOnlyHint"]`, false, nil, Pause{}, true, ""},
		{"its input fields differ", `["readOnlyHint"]`, true, nil, Pause{Kind: pauseChanged}, false, "input_schema"},
		{"what it asks the vendor for differs", `["readOnlyHint"]`, false, []string{"tickets.all"}, Pause{Kind: pauseChanged}, false, "scopes"},
		{"the vendor changed it back", `[]`, false, nil, Pause{Kind: pauseChanged}, false, "changed_back"},
		{"paused since, for a part it names", `["readOnlyHint"]`, false, nil, Pause{Kind: pauseChanged, Field: "scopes"}, false, "scopes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, f := newConnectorFixture(t)
			g := connectConnector(t, e, f)
			f.replyTags, f.changed, f.replyScopes = c.tags, c.changed, c.scopes
			c.pause.Tool, c.pause.Why, c.pause.At = "reply_ticket", "a pause from before", e.s.now().Add(-24*time.Hour).UTC()
			g.Paused = &c.pause
			if err := e.s.saveGrant(ctx, g); err != nil {
				t.Fatal(err)
			}
			got := replyOn(e, g, "op_paused")
			kept, _ := e.s.loadGrant(ctx, tenant, g.ID)
			if c.ends {
				if f.executions != 1 || kept.Paused != nil || !strings.Contains(mustJSONString(kept.Events), "goes on: ") {
					t.Fatalf("called %d times, paused %+v: %s", f.executions, kept.Paused, got)
				}
				return
			}
			if f.executions != 0 || !strings.Contains(got, CodeOperationChanged) || kept.Paused == nil || kept.Paused.Field != c.field || strings.Contains(mustJSONString(kept.Events), "goes on: ") {
				t.Fatalf("called %d times, paused %+v: %s", f.executions, kept.Paused, got)
			}
			// It's the pause that stood, and not a new one: lifted for a tool that differs, the call's own check would pause it
			// again, and it would look the same from outside.
			if !kept.Paused.At.Equal(c.pause.At) || kept.Paused.Why != c.pause.Why || strings.Contains(mustJSONString(kept.Events), "paused: ") {
				t.Fatalf("the pause was lifted and made again: %+v", kept.Paused)
			}
			// Looked at once: a pause that stands isn't read again, whatever the provider answers next.
			f.replyTags, f.changed, f.replyScopes = `["readOnlyHint"]`, false, nil
			if got := replyOn(e, kept, "op_again"); f.executions != 0 || !strings.Contains(got, CodeOperationChanged) {
				t.Fatalf("a pause that stands was lifted later: %s", got)
			}
		})
	}
}

// A tool that was signed while its provider tagged it read-only, and isn't tagged so any more, did change: what somebody read
// as a look may be none. The pause says which part differs.
func TestAReadOnlyTagThatsGoneIsAChange(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.replyTags = `["readOnlyHint"]`
	g := connectConnector(t, e, f)
	f.replyTags = `[]`
	if got := replyOn(e, g, "op_gone"); f.executions != 0 || !strings.Contains(got, CodeOperationChanged) {
		t.Fatalf("called %d times: %s", f.executions, got)
	}
	if g, _ = e.s.loadGrant(context.Background(), tenant, g.ID); g.Paused == nil || g.Paused.Field != "read_only_tag" {
		t.Fatalf("the pause: %+v", g.Paused)
	}
}

// Two calls at once on such a connection both go on, and the pause ends once.
func TestTwoCallsAtOnceEndAPauseOnce(t *testing.T) {
	ctx := context.Background()
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	f.replyTags = `["readOnlyHint"]`
	g.Paused = &Pause{Tool: "reply_ticket", Why: "a pause from before", Kind: pauseChanged}
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	first, err1 := e.s.loadGrant(ctx, tenant, g.ID)
	second, err2 := e.s.loadGrant(ctx, tenant, g.ID)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	a, b := replyOn(e, first, "op_first"), replyOn(e, second, "op_second")
	if f.executions != 2 {
		t.Fatalf("called %d times: %s\n%s", f.executions, a, b)
	}
	kept, _ := e.s.loadGrant(ctx, tenant, g.ID)
	if n := strings.Count(mustJSONString(kept.Events), "goes on: "); kept.Paused != nil || n != 1 {
		t.Fatalf("paused %+v, ended %d times", kept.Paused, n)
	}
}
