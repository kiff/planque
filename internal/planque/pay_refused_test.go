package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/cloud/contract"
)

// The refusals that end a case's card are the ones KIFF takes planque's word of, by its shared cases, and no others.
func TestARefusalThatEndsACardIsOneKIFFTakesPlanquesWordOf(t *testing.T) {
	vs, err := contract.PayRefusedVectors()
	if err != nil || len(vs) == 0 {
		t.Fatal(len(vs), err)
	}
	for _, v := range vs {
		var said contract.PayRefused
		if err := json.Unmarshal(v.Refused, &said); err != nil {
			t.Fatal(v.ID, err)
		}
		if said.V != contract.PayRefusedLabel {
			continue
		}
		if got := finalCaseRefusal(browserRefusal(said.Code, "x", false)); got != v.NothingLeft {
			t.Errorf("%s: ends the card %v, KIFF takes the word %v", v.ID, got, v.NothingLeft)
		}
	}
}
