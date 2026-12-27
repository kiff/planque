package browserworker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/kiff/planque/internal/browser"
)

// keepSends puts on each field and control of p what a press of it sends
// (browser.Control.Sends), as a digest, from what page.js listed in raw: the
// address, every field with its value, the ones the page hides included, and
// what's written in the page's editors.
// The list holds what no answer may, so it ends here. A press the page can't
// say whole has none, and nor does one the lists don't hold.
func keepSends(p *browser.Page, raw []byte) {
	type part struct {
		Press *int `json:"press"`
	}
	var said struct {
		Fields   []part `json:"fields"`
		Controls []part `json:"controls"`
		Sends    struct {
			Lists   []json.RawMessage   `json:"lists"`
			Presses [][]json.RawMessage `json:"presses"`
		} `json:"sends"`
	}
	if json.Unmarshal(raw, &said) != nil || len(said.Fields) != len(p.Fields) || len(said.Controls) != len(p.Controls) {
		return
	}
	digests := make([]string, len(said.Sends.Presses))
	for i, press := range said.Sends.Presses {
		// A press ends with which of the lists it sends.
		var lists []int
		if len(press) == 0 || json.Unmarshal(press[len(press)-1], &lists) != nil || slices.ContainsFunc(lists, func(n int) bool { return n < 0 || n >= len(said.Sends.Lists) }) {
			continue
		}
		whole := slices.Clone(press[:len(press)-1])
		for _, n := range lists {
			whole = append(whole, said.Sends.Lists[n])
		}
		b, err := json.Marshal(whole)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(b)
		digests[i] = hex.EncodeToString(sum[:])
	}
	of := func(x part) string {
		if x.Press == nil || *x.Press < 0 || *x.Press >= len(digests) {
			return ""
		}
		return digests[*x.Press]
	}
	for i := range p.Fields {
		p.Fields[i].Sends = of(said.Fields[i])
	}
	for i := range p.Controls {
		p.Controls[i].Sends = of(said.Controls[i])
	}
}
