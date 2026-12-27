package planque

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/store"
)

// Through the relay's own handler: a call refused for its arguments says in the log which check refused it and which
// argument it was about, by its name. The answer doesn't say the check, and no line holds a value, or a name that could
// be somebody's.
func TestACallRefusedForItsArgumentsSaysWhichCheckAndWhichArgument(t *testing.T) {
	e, _, _, lines := appHealthEnv(t)
	gs, _ := e.kv.Query(context.Background(), tenantPK(tenant), skGrant(""))
	var g Grant
	if err := json.Unmarshal(gs[len(gs)-1].Doc, &g); err != nil {
		t.Fatal(err)
	}
	// The tool takes the two fields its person approved, and no other.
	for i := range g.Tools {
		if g.Tools[i].Name == "reply_ticket" {
			g.Tools[i].Arguments = map[string]Argument{"ticket": {Path: "ticket", Type: "string", Required: true}, "text": {Path: "text", Type: "string", Required: true}}
		}
	}
	if err := putDoc(context.Background(), e.kv, store.Item{PK: tenantPK(g.Tenant), SK: skGrant(g.ID), Ver: gs[len(gs)-1].Ver + 1}, &g, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ op, args, check, argument string }{
		{"op_more", `"ticket":"t_1","text":"Hello.","subject":"words of somebody"`, checkGrant, "subject"},
		{"op_type", `"ticket":"t_1","text":["words of somebody"]`, checkGrant, "text"},
		{"op_less", `"ticket":"somebody"`, checkProfile, "text"},
		{"op_address", `"ticket":"t_1","text":"Hello.","somebody@shop.example":true`, checkGrant, "(not a name)"},
		{"op_number", `"ticket":"t_1","text":"Hello.","0612345678 somebody":true`, checkGrant, "(not a name)"},
		{"op_key", `"ticket":"t_1","text":"Hello.","` + "sk_live" + `_somebodysOwnKey0123456789":true`, checkGrant, "(not a name)"},
		{"op_hole", `"ticket":"t_1","text":"somebody: ` + linkLeftOut + `"`, checkLinkHole, "text"},
	} {
		args := `{` + c.args + `,"planque_op":"` + c.op + `"}`
		n := len(lines())
		answer := relayed(t, e.s, &g, "transport-of-the-test", "reply_ticket", args,
			e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: c.op, Args: json.RawMessage(args)}))
		got := lines()
		if len(got) != n+1 {
			t.Fatalf("%s: %d lines more, want one: %s", c.op, len(got)-n, answer)
		}
		l := got[n]
		if l["code"] != CodeArgumentsRefused || l["sent"] != false || l["check"] != c.check || l["argument"] != c.argument {
			t.Errorf("%s: %v, want check %s and argument %s", c.op, l, c.check, c.argument)
		}
		if strings.Contains(answer, `"check"`) {
			t.Errorf("%s: the answer says the check: %s", c.op, answer)
		}
	}
	all, _ := json.Marshal(lines())
	if s := string(all); strings.Contains(s, "somebody") || strings.Contains(s, "0612345678") || strings.Contains(s, "Hello") {
		t.Errorf("a line holds what the call said: %s", s)
	}
}

// Each check that knows its argument names it apart from its words, which may hold the value.
func TestEachCheckNamesItsArgumentApartFromItsWords(t *testing.T) {
	op := openapi.Operation{Name: "read", Method: "GET", Path: "/orders/{order}", Params: []openapi.Param{{Name: "order", In: "path", Required: true}}}
	request := func(args map[string]any) error {
		_, _, _, err := op.Request("https://shop.example", args)
		return err
	}
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"a value the app doesn't list":   {outsideEnum(json.RawMessage(`{"properties":{"status":{"enum":["open"]}}}`), map[string]any{"status": "new"}), "status"},
		"another field than the app has": {request(map[string]any{"order": "o1", "colour": "red"}), "colour"},
		"a field the app requires":       {request(map[string]any{}), "order"},
		"one the app takes as a scalar":  {request(map[string]any{"order": []any{"o1"}}), "order"},
	} {
		if c.err == nil || argumentOf(c.err) != c.want {
			t.Errorf("%s: %v names %q, want %q", name, c.err, argumentOf(c.err), c.want)
		}
	}
	if err := request(map[string]any{}); !errors.Is(err, openapi.ErrArguments) || err.Error() != "the arguments don't fit the operation: order is required" {
		t.Errorf("what's said has changed: %v", err)
	}
	if argumentOf(errors.New("anything else")) != "" {
		t.Error("an error that names no argument has one")
	}
	if err := stripeReadPinned(stripeListPayouts).takeKIFFFixed(map[string]any{stripeOperation: stripeListInvoices}); argumentOf(err) != stripeOperation {
		t.Errorf("another value than the fixed one: %v", err)
	}
	one := &Grant{Account: "acct_one"}
	for args, want := range map[string]string{`{"stripe_context":"acct_two"}`: stripeContext, `{"stripe_api_operation_id":"GetCharges","parameters":{"expand":["data.customer"]}}`: narrowedParams} {
		if _, code, argument, _ := callAccount(one, stripeRead, json.RawMessage(args)); code != CodeArgumentsRefused || argument != want {
			t.Errorf("%s: %s names %q, want %q", args, code, argument, want)
		}
	}
}
