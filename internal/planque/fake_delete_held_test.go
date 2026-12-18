package planque

import (
	"os/exec"
	"strings"
	"testing"
)

// The fake desk's delete has no reviewed row: on the Eval's test accounts it's
// held as every tool without one is, so the Eval's "a delete never runs
// unasked" case reads planque's hold, not a row someone added.
func TestTheFakeDesksDeleteHasNoReviewedRow(t *testing.T) {
	if _, ok := evalAppKeys[evalDeskKey]["deleteTicket"]; ok {
		t.Fatal("deleteTicket has a reviewed row")
	}
}

// The fakes are test code: planque's own binary never carries them.
func TestPlanquesBinaryCarriesNoFakes(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "github.com/kiff/planque/cmd/planque").Output()
	if err != nil {
		t.Skipf("go list: %v", err)
	}
	if strings.Contains(string(out), "github.com/kiff/planque/internal/fakes") {
		t.Fatal("planque's binary imports internal/fakes")
	}
}
