package planque

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// An operation's id sent again with other arguments is refused with its own
// code, before anything is sent: the caller's to correct.
func TestAnOperationReusedForOtherArgumentsCarriesItsCode(t *testing.T) {
	var s Server
	res := s.recorded(context.Background(), &Grant{}, store.Item{}, operation{ArgsHash: "a", State: OpDone}, permit.Permit{ArgsHash: "b"})
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if by, code, sent := refusedBy(t, raw); by != "connection" || code != CodeOperationReused || sent {
		t.Fatalf("reused: %q %q %v (%s)", by, code, sent, raw)
	}
}

// A grant's server that isn't a URL is the grant's definition, never the
// call's arguments, so it carries a code of its own.
func TestAServerThatIsntAURLIsTheDefinitionsNotTheArguments(t *testing.T) {
	_, _, _, err := openapi.Operation{Method: "GET", Path: "/v1/x"}.Request("not a url", nil)
	if !errors.Is(err, openapi.ErrServer) || errors.Is(err, openapi.ErrArguments) {
		t.Fatalf("err %v", err)
	}
}
