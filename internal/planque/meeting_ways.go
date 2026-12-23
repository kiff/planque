package planque

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// A meeting's way in lets whoever has it into the call: its link, its code, its passcode, its phone line's PIN. A link's
// own rule (letsIn) finds what a machine drew at random, and a Meet code or a PIN is too short to look it. They're found
// here by where the two calendars that publish their format put them, never by a word in a text:
//   - Google Calendar's conferenceData.entryPoints and hangoutLink (developers.google.com/calendar/api, Event);
//   - Microsoft Graph's onlineMeeting on an event, and its onlineMeeting resource (learn.microsoft.com/graph).
//
// What they hold is then left out wherever the same answer repeats it: the invitation's text, the event's place. The
// event keeps its title, its time, its people, and that there's a call. A passcode somebody typed, in no such field, stays.

// entryWays are the fields of one of Google's entry points that let somebody in, conferenceWays those beside the list.
var (
	entryWays      = []string{"uri", "label", "pin", "accessCode", "meetingCode", "passcode", "password"}
	conferenceWays = []string{"conferenceId", "signature"}
	// infoWays are onlineMeetingInfo's and audioConferencing's; resourceWays the onlineMeeting resource's own.
	infoWays     = []string{"joinUrl", "conferenceId", "quickDial", "dialinUrl"}
	resourceWays = []string{"joinWebUrl", "videoTeleconferenceId"}
	idWays       = []string{"joinMeetingId", "passcode"}
)

// fieldName is a field's name without its case or its separators: a connection service may answer hangoutLink as hangout_link.
func fieldName(k string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(k))
}

// entryList is the event's own list of the ways into its call. What's in it is one, whatever it says of itself: an entry can
// come with its type missing, null or empty, and its password lets somebody in all the same.
const entryList = "entryPoints"

// meetingFields are the fields of x that are a meeting's way in, by the formats above, as x names them. in is the field x
// stands in, "" for none.
func meetingFields(x map[string]any, in string) []string {
	named := map[string][]string{}
	for k := range x {
		named[fieldName(k)] = append(named[fieldName(k)], k)
	}
	has := func(k string, is func(any) bool) bool {
		return slices.ContainsFunc(named[fieldName(k)], func(n string) bool { return is(x[n]) })
	}
	isText := func(v any) bool { s, ok := v.(string); return ok && s != "" }
	text := func(k string) bool { return has(k, isText) }
	list := func(k string) bool { return has(k, func(v any) bool { _, ok := v.([]any); return ok }) }
	asksPasscode := len(named[fieldName("isPasscodeRequired")]) > 0
	var ways []string
	switch {
	case fieldName(in) == fieldName(entryList), len(named[fieldName("entryPointType")]) > 0:
		ways = entryWays
	case list(entryList):
		ways = conferenceWays
	case text("joinWebUrl"):
		ways = resourceWays
	case text("joinUrl"), text("conferenceId") && (text("tollNumber") || text("dialinUrl") || text("quickDial") || list("tollNumbers") || list("tollFreeNumbers") || list("phones")):
		ways = infoWays
	case text("joinMeetingId") && (asksPasscode || text("passcode")):
		ways = idWays
	}
	var out []string
	for _, k := range ways {
		for _, n := range named[fieldName(k)] {
			if len(waysIn(x[n])) > 0 {
				out = append(out, n)
			}
		}
	}
	// By themselves: each is a field of that name in a published format, with a link in it.
	for _, k := range []string{"hangoutLink", "onlineMeetingUrl", "dialinUrl"} {
		for _, n := range named[fieldName(k)] {
			if s, _ := x[n].(string); aLinkAlone(s) && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	// The invitation as Microsoft writes it, its links encoded: the meeting's own fields say the rest.
	if text("joinWebUrl") {
		for _, n := range named[fieldName("joinInformation")] {
			if x[n] != nil {
				out = append(out, n)
			}
		}
	}
	return out
}

// waysIn are what a field that's a way in holds, whatever it's sent as: a text, a number, or either of them further in.
func waysIn(v any) []string {
	var out []string
	switch x := v.(type) {
	case string:
		if x != "" {
			out = append(out, x)
		}
	case json.Number:
		out = append(out, x.String())
	case map[string]any:
		for _, e := range x {
			out = append(out, waysIn(e)...)
		}
	case []any:
		for _, e := range x {
			out = append(out, waysIn(e)...)
		}
	}
	return out
}

// meetingWays are the ways in an answer holds, to leave out of its texts; nil when it holds none.
type meetingWays struct {
	links []string
	codes []*regexp.Regexp
}

// shortestWay is the shortest way in left out of a text: a shorter number is anybody's.
const shortestWay = 6

func waysInto(v any) *meetingWays {
	found := map[string]bool{}
	var read func(v any, in string, depth int)
	read = func(v any, in string, depth int) {
		switch x := v.(type) {
		case map[string]any:
			for _, k := range meetingFields(x, in) {
				for _, s := range waysIn(x[k]) {
					found[s] = true
				}
			}
			for k, e := range x {
				read(e, k, depth)
			}
		case []any:
			for _, e := range x {
				read(e, in, depth)
			}
		case string:
			// A body answered as text, as cut reads it.
			if t := strings.TrimSpace(x); depth < layersRead && (strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")) {
				if inner, err := readAnswer([]byte(t)); err == nil {
					read(inner, in, depth+1)
				}
			}
		}
	}
	read(v, "", 0)
	if len(found) == 0 {
		return nil
	}
	w := &meetingWays{}
	for s := range found {
		if _, after, isLink := strings.Cut(s, "://"); isLink {
			// A host by itself lets nobody in, and a text may name it.
			if k := strings.IndexAny(after, "/?#"); k > 0 && strings.Trim(after[k:], "/?#") != "" {
				w.links = append(w.links, s, after)
			}
			continue
		}
		if s = strings.TrimSpace(s); strings.HasPrefix(s, "tel:") || len(s) < shortestWay {
			continue
		}
		// A number is written in groups for people: "123 456 789".
		var each []string
		for _, r := range s {
			each = append(each, regexp.QuoteMeta(string(r)))
		}
		between := ""
		if !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) {
			between = `[ \x{a0}\-]?`
		}
		w.codes = append(w.codes, regexp.MustCompile(strings.Join(each, between)))
	}
	return w
}

// leftOut is s without the ways in, and whether it held one. Every place one stands is found in the text as it came,
// and each stretch of them written once: what's written in their place is never read again.
func (w *meetingWays) leftOut(s string) (string, bool) {
	type stretch struct{ from, to int }
	var out []stretch
	for _, l := range w.links {
		for at := 0; l != ""; {
			k := strings.Index(s[at:], l)
			if k < 0 {
				break
			}
			out = append(out, stretch{at + k, at + k + len(l)})
			at += k + len(l)
		}
	}
	inWord := func(b byte) bool { return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' }
	for _, c := range w.codes {
		for at := 0; at < len(s); {
			m := c.FindStringIndex(s[at:])
			if m == nil {
				break
			}
			from, to := at+m[0], at+m[1]
			if from == to {
				break // a way with nothing in it stands nowhere
			}
			at = from + 1 // the next may begin inside one that was part of a longer number
			if (from == 0 || !inWord(s[from-1])) && (to == len(s) || !inWord(s[to])) {
				out = append(out, stretch{from, to})
				at = to
			}
		}
	}
	if len(out) == 0 {
		return s, false
	}
	slices.SortFunc(out, func(a, b stretch) int { return a.from - b.from })
	var b strings.Builder
	at := 0
	for i := 0; i < len(out); {
		from, to := out[i].from, out[i].to
		for i++; i < len(out) && out[i].from <= to; i++ {
			to = max(to, out[i].to)
		}
		b.WriteString(s[at:from])
		b.WriteString(linkLeftOut)
		at = to
	}
	b.WriteString(s[at:])
	return b.String(), true
}
