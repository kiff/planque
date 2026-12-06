// Package logerr puts an error in a log line with its secrets masked.
//
// An error's text can carry what a log must not: a token in a URL's query
// (net/http puts the whole URL in its errors), a vendor's answer quoted
// back, a card number, a person's email. Every error a log line carries goes
// through Text first; TestNoRawErrorInALogLine fails on one that doesn't.
package logerr

import (
	"log/slog"
	"regexp"

	"github.com/kiff/planque/internal/browser"
)

// email is an address as an error may quote it: a person's, so it's masked.
var email = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

// Text is err's message as a log line may carry it: masked as a page's text
// is before a taf reads it (browser.MaskShown: labelled secrets, URL query
// values, bearer tokens and keys, card numbers, one-time codes), and with
// every email address masked (Mask). A nil error is "".
func Text(err error) string {
	if err == nil {
		return ""
	}
	return Mask(err.Error())
}

// Mask is text from outside planque, a vendor's or a provider's words
// quoted back, as a log line may carry it: masked as Text masks an error.
func Mask(s string) string {
	return email.ReplaceAllString(browser.MaskShown(s, ""), "[email]")
}

// Attr is err, masked by Text, under key.
func Attr(key string, err error) slog.Attr { return slog.String(key, Text(err)) }

// Err is err, masked by Text, under "err", as most log lines name it.
func Err(err error) slog.Attr { return Attr("err", err) }
