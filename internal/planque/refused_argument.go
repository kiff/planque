package planque

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/kiff/planque/internal/browser"
)

// The check that refused a call's arguments, as its line in the log says it (noteCall). One code covers them all
// (arguments_refused), and the answer's text, which says the rest, may hold a value, so it's in no log.
const (
	checkFixed    = "fixed_argument" // another value than the one the grant or KIFF fixed
	checkProfile  = "profile"        // what the signed profile requires, or sets itself
	checkValues   = "listed_values"  // a value the app doesn't list for the field, or the account doesn't hold
	checkWords    = "fixed_words"    // a message's words are fixed, and none is the taf's
	checkGrant    = "grant"          // not in the grant, of another type, or missing
	checkAccount  = "account"        // another account or mode than the connection's, or more than its read may ask for
	checkReaches  = "who_it_reaches" // it would go to somebody the approval doesn't name
	checkLinkHole = "link_left_out"  // it holds planque's words for a link that was taken out
	checkDraft    = "draft_only"     // more than a draft
	checkAppsOwn  = "app_schema"     // it doesn't fit the operation as the app describes it
)

// argumentError is what's wrong with one argument, its name kept apart from the words, which may hold its value.
type argumentError struct{ name, says string }

func (e *argumentError) Error() string    { return e.says }
func (e *argumentError) Argument() string { return e.name }

func argumentErrorf(name, format string, a ...any) error {
	return &argumentError{name, fmt.Sprintf(format, a...)}
}

// argumentOf is the argument err is about, or "" when it names none.
func argumentOf(err error) string {
	var e interface{ Argument() string }
	if errors.As(err, &e) {
		return e.Argument()
	}
	return ""
}

// anArgumentsName is what the log may say of an argument: a name as apps write theirs. The caller writes the ones no
// tool lists, so anything else (an address, a number, a sentence) could be somebody's.
var anArgumentsName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\[\]-]{0,63}$`)

// refusedArgs notes which check refused the call, and the argument it's about where it's one, for the log alone.
func (e *ending) refusedArgs(check, argument string) {
	e.check, e.argument = check, argument
	// A key is written with a name's own letters, so one that the caller wrote as a name is told by its shape.
	if argument != "" && (!anArgumentsName.MatchString(argument) || browser.MaskSecrets(argument, "") != argument) {
		e.argument = "(not a name)"
	}
}
