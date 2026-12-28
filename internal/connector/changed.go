package connector

import (
	"fmt"
	"slices"

	"github.com/kiff/planque/internal/jcs"
)

// ChangedError is ErrChanged with which part of the definition differs, for the log and the grant's record. It never carries
// either definition.
type ChangedError struct{ Field string }

func (e *ChangedError) Error() string { return fmt.Sprintf("%s (%s)", ErrChanged, e.Field) }

func (e *ChangedError) Unwrap() error { return ErrChanged }

// Changed says whether current, an approved tool as its provider defines it now, is still what was approved: nil, a
// *ChangedError naming the first part that differs, or ErrDefinition where either can't be compared.
//
// The provider's read-only tag is held to the provider's own word (Tagged) and never to ReadOnly, which is KIFF's class: the
// two often differ for a tool that nobody changed. Only a tag that's gone is a change, since what was signed as a look may be
// none any more. One that's new lets nothing through: KIFF's class stands as it was signed. A definition kept before the tag
// stood by itself doesn't say what it was, and its tag isn't compared.
func Changed(approved, current Tool) error {
	want, e1 := jcs.SHA256(approved.InputSchema)
	got, e2 := jcs.SHA256(current.InputSchema)
	if e1 != nil || e2 != nil {
		return ErrDefinition
	}
	switch {
	case approved.Slug != current.Slug:
		return &ChangedError{"slug"}
	case approved.Toolkit != current.Toolkit:
		return &ChangedError{"toolkit"}
	case approved.Version != current.Version:
		return &ChangedError{"version"}
	case want != got:
		return &ChangedError{"input_schema"}
	case !slices.Equal(sorted(approved.Scopes), sorted(current.Scopes)):
		return &ChangedError{"scopes"}
	case approved.Tagged && !current.Tagged:
		return &ChangedError{"read_only_tag"}
	}
	return nil
}

func sorted(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return s
}
