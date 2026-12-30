// Package words holds the lines planque's own browser pages show a person:
// the result of a vendor's sign-in and the sign-in view, in the eight
// languages tafs ships. A page speaks the language of the app that started
// the connection, as the app said it, else the browser's. The terms follow
// tafs' glossary (kiff/tafs docs/languages.md): connection, Approve, Done.
package words

import (
	"fmt"
	"strconv"
	"strings"
)

// Lines is one language's lines. A field ending in a format verb takes
// its values through the methods below, never through the caller's
// English.
type Lines struct {
	// Titles.
	NotConnected     string
	NotSignedInAgain string
	SignInView       string
	SignedIn         string

	// The result of a vendor's sign-in.
	MissingState          string
	LinkUnknown           string
	LinkUsed              string
	SignInWentThroughF    string // the app's name
	SignedInOpenF         string // the app's name: a computer's sign-in, finished with the Open tafs link
	OpenTafs              string // that link's words
	BrowserMayAsk         string // under that link: the browser's own question before it opens an app
	StartAgainInTafs      string // under a sign-in that didn't finish
	MadeByKIFF            string // every page's foot, before kiff.dev
	LinkUsedStartAgain    string
	NotCompletedF         string // the vendor's host
	NotCompletedRenewF    string // the vendor's host
	OtherServer           string
	NotFinishedF          string // the vendor's host
	NotFinishedRenewF     string // the vendor's host
	CantConfirm           string
	OtherAccountUnknownF  string // the vendor's name
	OtherAccountF         string // the vendor's name
	SignInTafAccount      string
	SignInTafAccountRenew string
	NotKept               string
	NothingChanged        string

	// The sign-in view.
	ViewTitleF         string // the site
	Go                 string
	TypeHere           string
	Send               string
	Enter              string
	Tab                string
	Done               string
	FrameAlt           string
	ViewNoteF          string // the site, then its minutes
	ViewTitleAny       string // the title when no site is named
	ViewNoteAnyF       string // its minutes, when no site is named
	DidntWork          string
	DoneWords          string
	NotHandedBack      string
	ViewUnknown        string
	ViewGone           string
	ViewLapsedF        string // its minutes
	ViewConnectionGone string
	ViewFinished       string
	ViewNoBrowser      string
	ViewBrowserEnded   string

	// The picker page: an app that reaches only the files the owner picks.
	PickTitle       string
	PickTitleF      string // the vendor's name
	PickNoteF       string // how many files at most
	PickNone        string
	PickTooManyF    string // how many files at most
	PickNotOpened   string
	PickUnknown     string
	PickUnavailable string
	PickedChange    string

	// The held send's view: a send the page made that the hosted browser
	// held, shown to the owner before it goes, and what the view says after.
	// The site is where the send goes. A masked value shows its length and,
	// above 8 characters, its last 4 (data, never translated). The lapse
	// line takes the time the window ended, as the owner's clock says it.
	SendTitleF       string // where the send goes
	SendNote         string
	SendFields       string
	SendMaskedF      string // the value's length, then its last 4 characters
	SendMaskedShortF string // the value's length: 8 characters or fewer
	DontSend         string
	SendIt           string
	SentTitleF       string // where it went
	SentNote         string
	SendWaits        string // its site is in use: the page waits and sends it by itself
	NotSent          string
	NotSentDeclined  string // Don't send
	NotSentNotNow    string // Not now, quoting the Needs you button
	NotSentLapsedF   string // the time no one had answered by
	NotSentGaveUp    string // the page stopped waiting
	NotSentMoved     string // the page moved to a payment or off the grant's sites
	SendNotKnown     string // a Send let the request go and its answer was lost: whether it reached the site isn't known
	SendNotKnownNote string // what the person does about it: look at the site before they send it again

	// Opening the sign-in view from the phone: the line it opens with, and
	// why it didn't open. A busy line takes the seconds to wait.
	ViewOpened string
	BusyTafF   string // seconds until the taf's call ends
	BusyFreshF string // seconds until a fresh session is ready
	// NoBrowserCredits: KIFF held no credits for the browser session (no
	// plan, credits used up, the spend limit reached); BrowserCreditsUnread:
	// KIFF couldn't be asked. Neither is a wait.
	NoBrowserCredits     string
	BrowserCreditsUnread string
	URLNotListed         string
	URLBad               string
	URLPrivate           string
	URLRefused           string
	NoSuchGrant          string
	NotABrowser          string
	OwnChrome            string
	NotConnectedNow      string
	SitesUnsafe          string
	BrowserOff           string
	BrowserPaused        string
	ViewUnsupported      string

	// The owner's own view on a page that takes a payment (owner_pays.go):
	// why nothing typed was sent, what Done kept (nothing), and why the view
	// ended.
	WhyCardTyped       string
	WhyPaymentTyped    string
	WhyPageUnread      string
	PaidDone           string
	PaidNotForgot      string
	PaidStillThere     string
	UncheckedDone      string
	WipedDone          string
	WhyNotForgotEnded  string
	WhyStillThereEnded string
	WhyNotKeptSafe     string
}

func (l Lines) BusyTaf(secs int) string   { return fmt.Sprintf(l.BusyTafF, secs) }
func (l Lines) BusyFresh(secs int) string { return fmt.Sprintf(l.BusyFreshF, secs) }

// NoCredits is the browser's credit refusal said for why, KIFF's code:
// unavailable when KIFF couldn't be asked.
func (l Lines) NoCredits(why string) string {
	if why == "unavailable" {
		return l.BrowserCreditsUnread
	}
	return l.NoBrowserCredits
}

func (l Lines) SendTitle(to string) string     { return fmt.Sprintf(l.SendTitleF, to) }
func (l Lines) SentTitle(to string) string     { return fmt.Sprintf(l.SentTitleF, to) }
func (l Lines) NotSentLapsed(hm string) string { return fmt.Sprintf(l.NotSentLapsedF, hm) }

// SendMasked is a masked value's line: its length always, and its last 4
// above 8 characters. The length is in ASCII digits, as every count here.
func (l Lines) SendMasked(length int, last4 string) string {
	if length <= 8 {
		return fmt.Sprintf(l.SendMaskedShortF, length)
	}
	return fmt.Sprintf(l.SendMaskedF, length, last4)
}

func (l Lines) PickTitleFor(vendor string) string { return fmt.Sprintf(l.PickTitleF, vendor) }
func (l Lines) PickNote(max int) string           { return fmt.Sprintf(l.PickNoteF, max) }
func (l Lines) PickTooMany(max int) string        { return fmt.Sprintf(l.PickTooManyF, max) }

func (l Lines) NotCompleted(host string) string      { return fmt.Sprintf(l.NotCompletedF, host) }
func (l Lines) SignInWentThrough(app string) string  { return fmt.Sprintf(l.SignInWentThroughF, app) }
func (l Lines) SignedInOpen(app string) string       { return fmt.Sprintf(l.SignedInOpenF, app) }
func (l Lines) NotCompletedRenew(host string) string { return fmt.Sprintf(l.NotCompletedRenewF, host) }
func (l Lines) NotFinished(host string) string       { return fmt.Sprintf(l.NotFinishedF, host) }
func (l Lines) NotFinishedRenew(host string) string  { return fmt.Sprintf(l.NotFinishedRenewF, host) }
func (l Lines) OtherAccountUnknown(vendor string) string {
	return fmt.Sprintf(l.OtherAccountUnknownF, vendor)
}
func (l Lines) OtherAccount(vendor string) string { return fmt.Sprintf(l.OtherAccountF, vendor) }
func (l Lines) ViewTitle(site string) string      { return fmt.Sprintf(l.ViewTitleF, site) }
func (l Lines) ViewNote(site string, minutes int) string {
	return fmt.Sprintf(l.ViewNoteF, site, minutes)
}
func (l Lines) ViewNoteAny(minutes int) string { return fmt.Sprintf(l.ViewNoteAnyF, minutes) }
func (l Lines) ViewLapsed(minutes int) string  { return fmt.Sprintf(l.ViewLapsedF, minutes) }

// Languages are the languages planque speaks, English first: the ones
// tafs ships.
var Languages = []string{"en", "de", "fr", "es", "it", "pt", "nl", "pl"}

// For is lang's lines, English's for a language planque doesn't speak.
func For(lang string) Lines {
	if l, ok := catalog[lang]; ok {
		return l
	}
	return catalog["en"]
}

// Dir is the direction a page in lang is laid out in, for its dir.
func Dir(lang string) string {
	switch lang {
	case "ar", "dv", "he":
		return "rtl"
	}
	return "ltr"
}

// Pick is the language a page speaks: stored (the language the app that
// started the connection asked in) when planque speaks it, else the
// acceptLanguage (an Accept-Language header) tag with the highest q that
// planque speaks, the earlier one on a tie, else English. A tag counts by
// its language ("pt-PT" is "pt"); q=0 is refused.
func Pick(stored, acceptLanguage string) string {
	if code := Code(stored); code != "" {
		return code
	}
	best, bestQ := "en", 0.0
	for _, part := range strings.Split(acceptLanguage, ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		code := Code(tag)
		if q := quality(params); code != "" && q > bestQ {
			best, bestQ = code, q
		}
	}
	return best
}

// quality is a language's q (1 when it gives none, 0 when it's malformed).
func quality(params string) float64 {
	for _, p := range strings.Split(params, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if !ok || strings.TrimSpace(k) != "q" {
			continue
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || q < 0 || q > 1 {
			return 0
		}
		return q
	}
	return 1
}

// Code is tag's language when planque speaks it ("de-CH" is "de"), or "".
func Code(tag string) string {
	code, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(tag)), "-")
	code, _, _ = strings.Cut(code, "_")
	if _, ok := catalog[code]; ok {
		return code
	}
	return ""
}
