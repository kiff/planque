package planque

import (
	"errors"
	"testing"

	"github.com/kiff/planque/internal/openapi"
)

// An API-key request refused for its key carries planque's code: a key sent
// another way is how the agent asked, and an API that takes no key planque
// sends is the person's to hear. The words are the description's, unchanged.
func TestAKeyRefusalCarriesItsCode(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	e.enrol()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": "api_key", "agent": "agt_taf", "tools": []any{},
		"api": map[string]any{"url": v.URL + "/openapi.json", "auth": map[string]any{"in": "query", "name": "key"}}}, nil, "k_setup")
	if st != 400 || out["code"] != CodeCoachRequest {
		t.Fatalf("%d %v", st, out)
	}

	for key, code := range map[string]string{openapi.KeyElsewhere: CodeCoachRequest, openapi.KeyNone: CodeNoKeyScheme} {
		err := &openapi.Refused{Why: "none of its security schemes is a key sent as asked; it offers x", Key: key}
		var ce apiCoded
		if !errors.As(keyRefusal(err), &ce) || ce.code != code || ce.status != 400 || ce.msg != err.Error() {
			t.Errorf("%s: %+v", key, ce)
		}
	}
	if keyRefusal(&openapi.Refused{Why: "no operation planque can call"}) != nil || keyRefusal(errors.New("read failed")) != nil {
		t.Fatal("a refusal that isn't the key's carries a code")
	}
}
