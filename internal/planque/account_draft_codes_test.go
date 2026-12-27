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
		if _, code, _, why := callAccount(c.grant, "stripe_api_write", json.RawMessage(c.args)); why == "" || code != c.code {
			t.Errorf("%s: code %q, why %q", c.name, code, why)
		}
	}
	// Negative: a call that passes carries no code.
	if _, code, _, why := callAccount(g, "stripe_api_read", json.RawMessage(`{"stripe_context":"acct_one"}`)); why != "" || code != "" {
		t.Errorf("its own account: code %q, why %q", code, why)
	}
}
