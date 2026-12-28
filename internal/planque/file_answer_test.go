package planque

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/fakes"
)

// The file goes to the agent as MCP embeds one, and planque's own record of the call holds none of it.
func TestAFileIsGivenOnceAndNeverKept(t *testing.T) {
	res := withFile(toolResult(`{"id":"f1"}`, false), &connector.File{Name: "reçu 1.pdf", Type: "application/pdf", Bytes: []byte("%PDF-1.7 secret")})
	raw, _ := json.Marshal(res)
	blob := base64.StdEncoding.EncodeToString([]byte("%PDF-1.7 secret"))
	if s := string(raw); !strings.Contains(s, `"type":"resource"`) || !strings.Contains(s, blob) || !strings.Contains(s, `"mimeType":"application/pdf"`) || !strings.Contains(s, `attachment:re%C3%A7u%201.pdf`) || !strings.Contains(s, `f1`) {
		t.Fatalf("given: %s", s)
	}
	kept, _ := json.Marshal(keptWithoutFile(res))
	if s := string(kept); strings.Contains(s, blob) || strings.Contains(s, "resource") || !strings.Contains(s, "planque keeps none of it") || !strings.Contains(s, "f1") {
		t.Fatalf("kept: %s", s)
	}
	plain := toolResult("hello", false)
	if got, _ := json.Marshal(keptWithoutFile(withFile(plain, nil))); string(got) != `{"content":[{"text":"hello","type":"text"}],"isError":false}` {
		t.Fatalf("an answer with no file changed: %s", got)
	}
}

// givesAFile is a provider whose every call answers a file beside its data.
type givesAFile struct {
	connector.Provider
	withheld bool
	text     string
}

func (p givesAFile) Execute(ctx context.Context, id connector.Identity, account string, t connector.Tool, args json.RawMessage, live func() bool) (connector.Result, error) {
	r, err := p.Provider.Execute(ctx, id, account, t, args, live)
	r.Withheld = p.withheld
	r.File = &connector.File{Name: "receipt.pdf", Type: "application/pdf", Bytes: []byte("%PDF-1.7 secret")}
	if p.text != "" {
		r.File = &connector.File{Name: "mail.txt", Type: "text/plain", Bytes: []byte(p.text)}
	}
	return r, err
}

// A whole call: the agent gets the file, planque's record holds none of it, and the same call again sends nothing and
// gives no file.
func TestACallsRecordHoldsNoneOfItsFile(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	real := e.s.Connectors["composio"]
	e.s.Connectors["composio"] = givesAFile{Provider: real}
	ctx := context.Background()
	call := func(op string) string {
		args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"` + op + `"}`)
		return mustJSONString(e.s.call(ctx, g, "reply_ticket", args, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: op, Args: args})))
	}
	blob := base64.StdEncoding.EncodeToString([]byte("%PDF-1.7 secret"))
	if first := call("op_file"); !strings.Contains(first, blob) || !strings.Contains(first, "reply_demo") {
		t.Fatalf("the agent didn't get the file: %s", first)
	}
	if again := call("op_file"); f.executions != 1 || strings.Contains(again, blob) || !strings.Contains(again, "planque keeps none of it") {
		t.Fatalf("again: %d sends: %s", f.executions, again)
	}
	// An answer whose link couldn't be taken out isn't passed on, nor its file.
	e.s.Connectors["composio"] = givesAFile{Provider: real, withheld: true}
	if held := call("op_held"); strings.Contains(held, blob) || strings.Contains(held, "reply_demo") || !strings.Contains(held, "isn't passed on") ||
		!strings.Contains(held, `"refused_by":"connection"`) || !strings.Contains(held, CodeAnswerWithheld) {
		t.Fatalf("withheld: %s", held)
	}
	// A saved mail is text: a link in it that lets its holder in is left out, as in any answer. An ordinary one stays.
	e.s.Connectors["composio"] = givesAFile{Provider: real, text: "Reset your password: https://shop.example.com/reset?token=9f8e7d6c5b4a39281706f5e4d3c2b1a0\nOur page: https://shop.example.com/help"}
	mail := call("op_mail")
	var res struct {
		Content []struct {
			Resource struct{ Blob string }
		}
	}
	if err := json.Unmarshal([]byte(mail), &res); err != nil || len(res.Content) != 2 {
		t.Fatalf("%v %s", err, mail)
	}
	text, _ := base64.StdEncoding.DecodeString(res.Content[1].Resource.Blob)
	if strings.Contains(string(text), "9f8e7d6c") || !strings.Contains(string(text), linkLeftOut) || !strings.Contains(string(text), "https://shop.example.com/help") {
		t.Fatalf("a text file's links: %s", text)
	}
}
