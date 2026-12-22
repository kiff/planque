package planque

import (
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
	infoWays     = []string{"joinUrl", "conferenceId", "quickDial"}
	resourceWays = []string{"joinWebUrl", "videoTeleconferenceId"}
	idWays       = []string{"joinMeetingId", "passcode"}
)

// meetingFields are the fields of x that are a meeting's way in, by the formats above.
func meetingFields(x map[string]any) []string {
	text := func(k string) bool { s, ok := x[k].(string); return ok && s != "" }
	list := func(k string) bool { _, ok := x[k].([]any); return ok }
	_, asksPasscode := x["isPasscodeRequired"]
	var out []string
	switch {
	case text("entryPointType"):
		out = entryWays
	case list("entryPoints"):
		out = conferenceWays
	case text("joinWebUrl"):
		out = resourceWays
	case text("joinUrl"), text("conferenceId") && (text("tollNumber") || text("dialinUrl") || text("quickDial") || list("tollNumbers") || list("tollFreeNumbers") || list("phones")):
		out = infoWays
	case text("joinMeetingId") && (asksPasscode || text("passcode")):
		out = idWays
	}
	// On the event itself: each is a field of that name in the published format, with a link in it.
	for _, k := range []string{"hangoutLink", "onlineMeetingUrl"} {
		if s, _ := x[k].(string); aLinkAlone(s) {
			out = append(slices.Clone(out), k)
		}
	}
	return slices.DeleteFunc(slices.Clone(out), func(k string) bool { return !text(k) })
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
	var read func(v any, depth int)
	read = func(v any, depth int) {
		switch x := v.(type) {
		case map[string]any:
			for _, k := range meetingFields(x) {
				found[x[k].(string)] = true
			}
			for _, e := range x {
				read(e, depth)
			}
		case []any:
			for _, e := range x {
				read(e, depth)
			}
		case string:
			// A body answered as text, as cut reads it.
			if t := strings.TrimSpace(x); depth < layersRead && (strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")) {
				if inner, err := readAnswer([]byte(t)); err == nil {
					read(inner, depth+1)
				}
			}
		}
	}
	read(v, 0)
	if len(found) == 0 {
		return nil
	}
	w := &meetingWays{}
	for s := range found {
		if _, after, isLink := strings.Cut(s, "://"); isLink {
			w.links = append(w.links, s, after)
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
		w.codes = append(w.codes, regexp.MustCompile(`(^|[^0-9A-Za-z])`+strings.Join(each, between)+`($|[^0-9A-Za-z])`))
	}
	// The longest first, so a link goes whole and not by the piece another one shares.
	slices.SortFunc(w.links, func(a, b string) int { return len(b) - len(a) })
	return w
}

// leftOut is s without the ways in, and whether it held one.
func (w *meetingWays) leftOut(s string) (string, bool) {
	out := s
	for _, l := range w.links {
		out = strings.ReplaceAll(out, l, linkLeftOut)
	}
	for _, c := range w.codes {
		// Again until none is left: a match takes the character after it, which may be the next one's own edge ("123456,123456").
		for c.MatchString(out) {
			out = c.ReplaceAllString(out, "${1}"+linkLeftOut+"${2}")
		}
	}
	return out, out != s
}
