package planque

import (
	"encoding/json"
	"slices"
	"testing"
)

// A phone's approval that answers an ask KIFF holds (a computer asked the
// phone to approve a grant) is verified with the request's fields, so KIFF
// rebuilds planque's message, matches the ask and closes it. Only a grant's
// approve answers one, signed on its own: an ask on any other route, or an
// ask id of another shape, is refused before KIFF is asked. With no ask,
// the message goes to KIFF as before.
func TestAnApprovalThatAnswersAnAskIsVerifiedByItsFields(t *testing.T) {
	e := newEnv(t)
	e.kiff.PlanqueBase = e.url
	e.enrol()
	id, digest := e.request()

	e.ask = "ask_1"
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/confirm", map[string]string{"confirm": "x"}, e.phone, ""); st != 400 {
		t.Fatalf("an ask on a route that answers none: %d %v", st, out)
	}
	e.ask = "ask 1"
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, e.phone, ""); st != 400 {
		t.Fatalf("an ask id of another shape: %d %v", st, out)
	}
	if len(e.kiff.AsksAnswered) != 0 {
		t.Fatalf("a refused ask reached KIFF: %v", e.kiff.AsksAnswered)
	}

	e.ask = "ask_1"
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, e.phone, ""); st != 200 {
		t.Fatalf("the approval that answers the ask: %d %v", st, out)
	}
	if !slices.Equal(e.kiff.AsksAnswered, []string{"ask_1"}) {
		t.Fatalf("KIFF was asked about %v; want the ask answered, by its fields", e.kiff.AsksAnswered)
	}
	// KIFF gets the body itself, the bytes planque received, so it reads the
	// fields the ask is matched on (the digest, a profile's hash) from what
	// the phone signed.
	if want, _ := json.Marshal(map[string]string{"digest": digest}); len(e.kiff.AskBodies) != 1 || e.kiff.AskBodies[0] != string(want) {
		t.Fatalf("KIFF was sent %q; want the body as received, %s", e.kiff.AskBodies, want)
	}

	// KIFF verifies the signature but doesn't close the ask with it: planque
	// acts on none.
	e.kiff.AskAnswer = "ask_not_this_request"
	id3, digest3 := e.request()
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id3+"/approve", map[string]string{"digest": digest3}, e.phone, ""); st != 401 {
		t.Fatalf("an ask KIFF didn't close: %d %v", st, out)
	}
	e.kiff.AskAnswer = ""

	e.ask = ""
	id2, digest2 := e.request()
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id2+"/approve", map[string]string{"digest": digest2}, e.phone, ""); st != 200 || len(e.kiff.AsksAnswered) != 2 {
		t.Fatalf("an approval with no ask: %d %v (asks %v)", st, out, e.kiff.AsksAnswered)
	}
}
