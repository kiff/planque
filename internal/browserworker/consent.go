package browserworker

import (
	_ "embed"
	"strings"
)

// consentJS is the consent wall's rule (consent.js): the tafs extension's,
// put into the step script and the structured read at their
// "/* consent.js */" line, so an act and a view act each meet it.
//
//go:embed consent.js
var consentJS string

// withConsent is src with consent.js in place of its "/* consent.js */"
// line. A script without the line is a build mistake: it panics at start,
// never running an act that skips the rule.
func withConsent(name, src string) string {
	const at = "  /* consent.js */\n"
	if strings.Count(src, at) != 1 {
		panic("browserworker: " + name + " has no single consent.js line")
	}
	return strings.Replace(src, at, consentJS, 1)
}
