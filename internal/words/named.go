package words

import (
	"fmt"
	"strings"
	"unicode"
)

// Named is a name from outside planque as the owner's text writes it: a name, on one line. It says what a name may hold,
// and leaves everything else out: letters with their marks, digits, spaces, an apostrophe and a few signs names have.
func Named(name string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(".,&-'/@+_", r):
			return r
		case strings.ContainsRune("’ʼʻ׳", r):
			return '\''
		case unicode.Is(unicode.Cf, r):
			return -1 // nobody sees it, so it's no gap
		case r >= 0x02B0 && r <= 0x02FF:
			return ' ' // letters by their kind, and signs to whoever reads
		case unicode.In(r, unicode.L, unicode.Mn, unicode.Mc, unicode.Nd):
			return r
		}
		return ' '
	}, name)), " ")
}

// Name is a name from outside planque between the language's own marks, so what's a name and what planque says are told
// apart.
func (a Approval) Name(name string) string { return fmt.Sprintf(a.NameF, Named(name)) }
