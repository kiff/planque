package connector

import (
	"slices"
	"strings"
	"testing"
)

// KIFF names a toolkit with hyphens (microsoft-teams) where planque's own
// entries use underscores (microsoft_teams). Every review lookup reads a
// toolkit through kiffToolkit, so either spelling finds the same holds.

// Each pinned row that hands out access is found under the hyphenated name.
func TestAHyphenatedToolkitFindsKIFFsHandsOutRows(t *testing.T) {
	found := map[string]int{}
	for toolkit, rows := range kiffRows() {
		if !strings.Contains(toolkit, "_") {
			continue
		}
		hyphen := strings.ReplaceAll(toolkit, "_", "-")
		for name, r := range rows {
			if r.HandsOut == "" {
				continue
			}
			found[toolkit]++
			if !kiffHandsOut(hyphen, name) {
				t.Errorf("%s under %q: KIFF's hands_out row not found", name, hyphen)
			}
		}
	}
	for _, toolkit := range []string{"one_drive", "microsoft_teams"} {
		if found[toolkit] == 0 {
			t.Fatalf("no hands_out row checked for %s", toolkit)
		}
	}
}

// heldByReview under the hyphenated name lists KIFF's holds and planque's
// entries, the same list as under the underscore name.
func TestAHyphenatedToolkitListsKIFFsHoldsAndPlanques(t *testing.T) {
	for _, tc := range []struct {
		toolkit, kiffRow string
		planque          bool
	}{
		{"microsoft_teams", "MICROSOFT_TEAMS_CREATE_DRIVE_UPLOAD_SESSION", false},
		{"zoho_books", "", true},
	} {
		hyphen := strings.ReplaceAll(tc.toolkit, "_", "-")
		got := heldByReview(hyphen)
		if !slices.Equal(got, heldByReview(tc.toolkit)) {
			t.Errorf("heldByReview(%q) = %v, want the same as %q: %v", hyphen, got, tc.toolkit, heldByReview(tc.toolkit))
		}
		if tc.kiffRow != "" && !slices.Contains(got, tc.kiffRow) {
			t.Errorf("heldByReview(%q) leaves out KIFF's row %s", hyphen, tc.kiffRow)
		}
		if tc.planque && len(reviewedHeld[tc.toolkit]) == 0 {
			t.Fatalf("no planque entries for %s", tc.toolkit)
		}
		for _, slug := range reviewedHeld[tc.toolkit] {
			if !slices.Contains(got, slug) {
				t.Errorf("heldByReview(%q) leaves out planque's entry %s", hyphen, slug)
			}
		}
	}
}

// The reads KIFF holds unless the select leaves the link out are found under
// either name too.
func TestAHyphenatedToolkitFindsKIFFsLinkUnlessSelectedReads(t *testing.T) {
	want := KIFFLinkUnlessSelected("one_drive")
	if len(want) == 0 {
		t.Fatal("no OneDrive reads in the pinned table's hands_out_unless")
	}
	if got := KIFFLinkUnlessSelected("one-drive"); !slices.Equal(got, want) {
		t.Fatalf("KIFFLinkUnlessSelected(\"one-drive\") = %v, want %v", got, want)
	}
}
