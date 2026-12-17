package planque

import (
	"context"
	"strings"
	"testing"
)

// A connector key KIFF can't be asked about is not a refused key: the app
// drops a key planque answers 400 for, so KIFF out of reach answers 502,
// stores nothing, and the same key enrols once KIFF answers again. A key
// KIFF does refuse still answers 400.
func TestEnrolWhileKIFFIsDownKeepsTheKeysAnswerApart(t *testing.T) {
	e := newEnv(t)
	iphone := e.device("dev_iphone")

	e.kiff.MeDown = true
	st, out := e.enrolAs(iphone)
	if st != 502 || strings.Contains(out["error"].(string), "did not accept") {
		t.Fatalf("enrol while KIFF is down: %d %v, want 502 and not a refused key", st, out)
	}
	if _, ok, err := e.kv.Get(context.Background(), tenantPK(tenant), skEnrolment); err != nil || ok {
		t.Fatalf("an enrolment was stored while KIFF was down: %v %v", ok, err)
	}

	e.kiff.MeDown = false
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/enrolment", map[string]string{"connector_key": "k_nobody"}, iphone, ""); st != 400 ||
		!strings.Contains(out["error"].(string), "did not accept the connector key") {
		t.Fatalf("a key KIFF refuses: %d %v, want 400", st, out)
	}
	if st, out := e.enrolAs(iphone); st != 201 || out["device"] != "dev_iphone" {
		t.Fatalf("the same key once KIFF answers: %d %v, want 201", st, out)
	}
}
