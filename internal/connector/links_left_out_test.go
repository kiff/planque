package connector

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// oneCharge is Stripe's read of one charge. No row of KIFF's says yet where its link is, and this build leaves it out all the
// same, by a cut of its own (internal/planque/stripe_charge_read.go, held by TestAStripeChargeReadAnswersNoLink there). Its line
// is said here until its row in KIFF's tables says it, and that cut goes with this line.
const oneCharge = "GetChargesCharge"

// linksLeftOut is each tool whose link this build leaves out of its answer, and where its row says that link is. It's made
// from what readKiffTables decided, and not from the rows: KIFF holds a copy of it, and lets a look run with no question
// only when the look is in it, so a row that says a place this build does nothing with opens nothing.
func linksLeftOut() string {
	var b strings.Builder
	b.WriteString("# app\ttool\twhere the way in is taken out of its answer: signed, the fields it's in, and those whose link is kept\n")
	rows := kiffRows()
	for _, app := range slices.Sorted(maps.Keys(rows)) {
		looks := maps.Clone(rows[app])
		if _, pinned := looks[oneCharge]; app == "stripe" && !pinned {
			looks[oneCharge] = kiffRow{Name: oneCharge, LinkIn: []string{"receipt_url"}, linkGoes: true}
		}
		for _, name := range slices.Sorted(maps.Keys(looks)) {
			r := looks[name]
			if !r.linkGoes {
				continue
			}
			var where []string
			if r.LinkSigned {
				where = append(where, "signed")
			}
			for _, f := range r.LinkIn {
				where = append(where, "in "+f)
			}
			for _, f := range r.LinksKept {
				where = append(where, "kept "+f)
			}
			fmt.Fprintf(&b, "%s\t%s\t%s\n", app, name, strings.Join(where, ", "))
		}
	}
	return b.String()
}

// Invariant: KIFF is told of a link this build leaves out only when it does
// Category: authority
// Attack: a row in KIFF's tables says where a link is, and KIFF lets the look run, while this build passes the link on
// Refused: the file KIFF copies is what this build decides, tool by tool; each of them is tried on an answer in
// internal/planque (TestEachListedLookKeepsNoWayIn)
func TestTheLinksLeftOutAreTheOnesKIFFIsTold(t *testing.T) {
	const file = "testdata/links-left-out.tsv"
	want := linksLeftOut()
	if os.Getenv("UPDATE_LINKS_LEFT_OUT") != "" {
		if err := os.WriteFile(file, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("%s isn't what this build leaves out: make it again with UPDATE_LINKS_LEFT_OUT=1, and read what changed", file)
	}
}
