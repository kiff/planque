package planque

import (
	"os/exec"
	"strings"
	"testing"
)

// The fakes are test code: planque's own binary never carries them. A list
// that can't be read fails here, since nothing else holds this.
func TestPlanquesBinaryCarriesNoFakes(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "github.com/kiff/planque/cmd/planque").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	if strings.Contains(string(out), "github.com/kiff/planque/internal/fakes") {
		t.Fatal("planque's binary imports internal/fakes")
	}
}
