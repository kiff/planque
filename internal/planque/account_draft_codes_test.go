package planque

import (
	"encoding/json"
	"testing"
)

// Each reason the account check refuses a call for carries its own code, so
// the caller reads what to do from the code, never from the words.
func TestEachAccountRefusalCarriesItsCode(t *testing.T) {
	g := &Grant{Account: "acct_one"}
	for _, c := range []struct {
		name  string
		grant *Grant
		args  string
		code  string
	}{
		{"no single account", &Grant{}, `{}`, CodeAccountUnclear},
		{"not an object", g, `[1]`, CodeBadArguments},
		{"another account", g, `{"stripe_context":"acct_two"}`, CodeArgumentsRefused},
		{"an account that isn't a string", g, `{"stripe_context":7}`, CodeArgumentsRefused},
	} {
		if _, code, why := callAccount(c.grant, "stripe_api_write", json.RawMessage(c.args)); why == "" || code != c.code {
			t.Errorf("%s: code %q, why %q", c.name, code, why)
		}
	}
	// Negative: a call that passes carries no code.
	if _, code, why := callAccount(g, "stripe_api_read", json.RawMessage(`{"stripe_context":"acct_one"}`)); why != "" || code != "" {
		t.Errorf("its own account: code %q, why %q", code, why)
	}
}

// Each reason the draft-only check refuses a Qonto client invoice for
// carries its own code: what the taf asked for that only the owner does,
// what the taf wrote wrong, and what the vendor's schema leaves planque
// unable to keep a draft are told apart.
func TestEachDraftOnlyRefusalCarriesItsCode(t *testing.T) {
	takes := GrantedTool{ToolRequest: ToolRequest{Tool: "create_client_invoice"},
		InputSchema: json.RawMessage(`{"type":"object","properties":{"client_id":{"type":"string"},"status":{"type":"string"},"report_einvoicing":{"type":"boolean"},
			"payment_reporting":{"type":"object"},"settings":{"type":"object"}}}`)}
	schema := func(s string) GrantedTool {
		return GrantedTool{ToolRequest: ToolRequest{Tool: "create_client_invoice"}, InputSchema: json.RawMessage(s)}
	}
	for _, c := range []struct {
		name    string
		tool    GrantedTool
		args    string
		country string
		code    string
	}{
		{"no schema on record", schema(`{"type":"object"}`), `{}`, "", CodeDefinitionUnread},
		{"no status to pin", schema(`{"type":"object","properties":{"client_id":{"type":"string"}}}`), `{}`, "", CodeDraftUnkept},
		{"a nested status", schema(`{"type":"object","properties":{"status":{"type":"string"},"invoice":{"type":"object","properties":{"status":{"type":"string"}}}}}`), `{}`, "", CodeDraftUnkept},
		{"not an object", takes, `[]`, "", CodeBadArguments},
		{"an argument Qonto doesn't list", takes, `{"memo":"hello"}`, "", CodeArgumentsRefused},
		{"finalized", takes, `{"status":"unpaid"}`, "", CodeDraftOnly},
		{"reported for e-invoicing", takes, `{"report_einvoicing":true}`, "", CodeDraftOnly},
		{"sent, nested", takes, `{"settings":{"send_email":true}}`, "", CodeDraftOnly},
		{"an Italian-only field elsewhere", takes, `{"client_id":"c1","payment_reporting":{"conditions":"TP02"}}`, "FR", CodeArgumentsRefused},
	} {
		if _, _, code, why := qontoDraftOnly(qontoServer, c.tool, json.RawMessage(c.args), c.country); why == "" || code != c.code {
			t.Errorf("%s: code %q, why %q", c.name, code, why)
		}
	}
	// Negative: a draft that passes carries no code.
	if _, _, code, why := qontoDraftOnly(qontoServer, takes, json.RawMessage(`{"client_id":"c1"}`), ""); why != "" || code != "" {
		t.Errorf("a draft: code %q, why %q", code, why)
	}
}
