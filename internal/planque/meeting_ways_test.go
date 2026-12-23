package planque

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// An event as each calendar's API answers it, in the published shape, with a meeting's ways in where people meet them.
const googleEvent = `{"items":[{"id":"ev1","summary":"Quote for the bathroom","location":"https://meet.google.com/abc-defg-hij",
 "start":{"dateTime":"2027-01-08T10:00:00+01:00"},"attendees":[{"email":"client@example.com"}],
 "htmlLink":"https://www.google.com/calendar/event?eid=ev1","hangoutLink":"https://meet.google.com/abc-defg-hij",
 "description":"Join: https://meet.google.com/abc-defg-hij or by phone, PIN 123 456 789#. Again: 123456789,123456789 123456789. Bring 123456 tiles.",
 "conferenceData":{"conferenceId":"abc-defg-hij","signature":"AGirE/xyz","conferenceSolution":{"name":"Google Meet"},"entryPoints":[
  {"entryPointType":"video","uri":"https://meet.google.com/abc-defg-hij","label":"meet.google.com/abc-defg-hij"},
  {"entryPointType":"phone","uri":"tel:+33-1-87-40-41-42","label":"+33 1 87 40 41 42","pin":"123456789","regionCode":"FR"}]}}]}`

const microsoftEvent = `{"value":[{"id":"ev2","subject":"Weekly review","isOnlineMeeting":true,"onlineMeetingProvider":"teamsForBusiness","onlineMeetingUrl":null,
 "onlineMeeting":{"joinUrl":"https://teams.microsoft.com/l/meetup-join/19%3ameeting_x","conferenceId":"987654321","tollNumber":"+33 1 70 99 00 00","quickDial":"+33170990000,,987654321#"},
 "body":{"contentType":"html","content":"<a href=\"https://teams.microsoft.com/l/meetup-join/19%3ameeting_x\">Join</a> Phone conference ID: 987 654 321# Meeting passcode: aB3xY9"}}]}`

func TestALookLeavesTheWaysIntoAMeetingOut(t *testing.T) {
	for _, c := range []struct {
		name, app, tool, answer string
		gone, stays             []string
	}{
		{"Google's", "googlecalendar", "GOOGLECALENDAR_FIND_EVENT", googleEvent,
			[]string{"abc-defg-hij", "123456789", "123 456 789", "AGirE", "87 40 41 42"},
			[]string{"Quote for the bathroom", "2027-01-08T10:00:00+01:00", "client@example.com", "Google Meet", "Bring 123456 tiles", "eid=ev1", `"video"`}},
		{"Microsoft's", "outlook", "OUTLOOK_LIST_EVENTS", microsoftEvent,
			[]string{"meetup-join", "987654321", "987 654 321"},
			// A passcode somebody typed is in no field of the format: it stays, and that's said.
			[]string{"Weekly review", "teamsForBusiness", "+33 1 70 99 00 00", "aB3xY9"}},
		{"Microsoft's meeting itself", "teams", "TEAMS_GET_MEETING", `{"subject":"Review","joinWebUrl":"https://teams.microsoft.com/l/meetup-join/19%3ameeting_x","videoTeleconferenceId":"112233445","joinInformation":{"content":"data:text/html,%3Ca%20href%3D%22https%3A%2F%2Fteams.example%2Fj%2Fq7\u0022%3EJoin%3C%2Fa%3E","contentType":"html"},
			"joinMeetingIdSettings":{"isPasscodeRequired":true,"joinMeetingId":"2233445566","passcode":"zXy123"},"audioConferencing":{"conferenceId":"987654321","dialinUrl":"https://dialin.teams.microsoft.com/x?id=987654321"}}`,
			[]string{"meetup-join", "112233445", "2233445566", "zXy123", "987654321", "dialin.teams", "teams.example"}, []string{"Review", "isPasscodeRequired"}},
		{"Microsoft's phone line alone", "teams", "TEAMS_GET_MEETING", `{"subject":"Review","audioConferencing":{"dialinUrl":"https://dialin.teams.microsoft.com/x?id=482913558"}}`,
			[]string{"482913558", "dialin.teams"}, []string{"Review"}},
		// A connection service may answer the same fields in snake case.
		{"Google's, renamed", "googlecalendar", "GOOGLECALENDAR_FIND_EVENT", snakeCase(t, googleEvent),
			[]string{"abc-defg-hij", "123456789", "123 456 789", "AGirE", "87 40 41 42"}, []string{"Quote for the bathroom", "Google Meet", "eid=ev1", "entry_points"}},
		{"Microsoft's, renamed", "outlook", "OUTLOOK_LIST_EVENTS", snakeCase(t, microsoftEvent),
			[]string{"meetup-join", "987654321", "987 654 321"}, []string{"Weekly review", "+33 1 70 99 00 00", "toll_number"}},
	} {
		if !json.Valid([]byte(c.answer)) {
			t.Fatalf("%s: the test's own answer isn't JSON", c.name)
		}
		text, _ := json.Marshal(c.answer)
		for way, answer := range map[string]string{"as it is": c.answer, "as a text": `{"content":[{"type":"text","text":` + string(text) + `}]}`} {
			out, ok := withoutLinks(c.app, c.tool, asked{look: true}, json.RawMessage(answer))
			if !ok {
				t.Fatalf("%s, %s: unreadable", c.name, way)
			}
			for _, s := range c.gone {
				if strings.Contains(string(out), s) {
					t.Errorf("%s, %s: %q is still there: %s", c.name, way, s, out)
				}
			}
			for _, s := range c.stays {
				if !strings.Contains(strings.ReplaceAll(string(out), `\"`, `"`), s) {
					t.Errorf("%s, %s: %q is gone: %s", c.name, way, s, out)
				}
			}
			if !holdsTheHole(out) {
				t.Errorf("%s, %s: it isn't said", c.name, way)
			}
		}
	}
}

// Invariant: no answer to a look holds a way into a call, or a payment's secret, however what has it is written
// Category: authority, and one contract read on both sides
// Attack: an entry point whose type is missing, null or empty, or whose password is a number, or holds it further in: KIFF runs
// the look by its format, and the answer let it through
// Refused: testdata/ways-in.json is KIFF's own file of cases (kiff/cloud, gateway/internal/gateway/testdata), byte for byte, and
// KIFF's tests hold that it runs only those; meeting-ways.json has the ways in that no format calls a key, each repeated in the
// event's own text
func TestALookLeavesOutWhatKIFFRunsItOn(t *testing.T) {
	for _, file := range []string{"ways-in.json", "meeting-ways.json"} {
		raw, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var f struct {
			Cases []struct {
				Name, App, Tool string
				Answer          json.RawMessage
				Gone            []string
			}
		}
		if err := json.Unmarshal(raw, &f); err != nil || len(f.Cases) == 0 {
			t.Fatalf("%s: no cases: %v", file, err)
		}
		for _, c := range f.Cases {
			text, _ := json.Marshal(string(c.Answer))
			for way, answer := range map[string]string{"as it is": string(c.Answer), "as a text": `{"content":[{"type":"text","text":` + string(text) + `}]}`} {
				out, ok := withoutLinks(c.App, c.Tool, asked{look: true}, json.RawMessage(answer))
				if !ok || len(c.Gone) == 0 {
					t.Errorf("%s, %s, %s: read %v, and it names %d that go", file, c.Name, way, ok, len(c.Gone))
				}
				for _, s := range c.Gone {
					if strings.Contains(string(out), s) {
						t.Errorf("%s, %s, %s: %q is still there: %s", file, c.Name, way, s, out)
					}
				}
			}
		}
	}
}

// snakeCase is an answer with each of its fields' names in snake case.
func snakeCase(t *testing.T, answer string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(answer), &v); err != nil {
		t.Fatal(err)
	}
	var renamed func(v any) any
	renamed = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			out := map[string]any{}
			for k, e := range x {
				out[strings.ToLower(regexp.MustCompile(`([a-z])([A-Z])`).ReplaceAllString(k, "${1}_${2}"))] = renamed(e)
			}
			return out
		case []any:
			for i := range x {
				x[i] = renamed(x[i])
			}
		}
		return v
	}
	out, err := json.Marshal(renamed(v))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// A read KIFF holds because it hands the links over is asked about each time, and its person's yes gets the answer whole.
// KIFF's row decides it: the day the row says the read only looks, the ways in are left out of it too.
func TestAReadTheyAreAskedAboutHandsTheMeetingOver(t *testing.T) {
	const tool = "GOOGLECALENDAR_EVENTS_LIST"
	out, ok := withoutLinks("googlecalendar", tool, asked{look: true}, json.RawMessage(googleEvent))
	if whole := ok && string(out) == googleEvent; whole != connector.KIFFHandsOut("googlecalendar", tool) {
		t.Fatalf("whole %v, held by KIFF's row %v", whole, !whole)
	}
}

// The same read, once KIFF signs that one call to hand its links over: the answer as the calendar gave it, byte for byte.
func TestAReadKIFFSignsToHandOverComesWhole(t *testing.T) {
	for _, handed := range []bool{true, false} {
		out, ok := withoutLinks("googlecalendar", "GOOGLECALENDAR_FIND_EVENT", asked{look: true, handsOver: handed}, json.RawMessage(googleEvent))
		if !ok || (string(out) == googleEvent) != handed {
			t.Errorf("handed over %v: %s", handed, out)
		}
	}
}

// Somebody who asks for a meeting to be made gets its link: it's what the call was for.
func TestAMeetingJustMadeHandsItsLinkOver(t *testing.T) {
	out, ok := withoutLinks("googlecalendar", "GOOGLECALENDAR_CREATE_EVENT", asked{}, json.RawMessage(googleEvent))
	if !ok || !strings.Contains(string(out), `"hangoutLink":"https://meet.google.com/abc-defg-hij"`) || !strings.Contains(string(out), `"pin":"123456789"`) {
		t.Fatalf("%v %s", ok, out)
	}
}

// What only looks like one isn't: a field of the same name with nothing of the format beside it, and an answer with none.
func TestWhatIsntAMeetingIsLeftAlone(t *testing.T) {
	for _, in := range []string{
		`{"label":"Kitchen","pin":"123456","uri":"https://shop.example.com/a"}`,
		`{"conferenceId":"987654321","name":"PyCon"}`,
		`{"passcode":"123456"}`,
		`{"hangoutLink":"none","onlineMeetingUrl":""}`,
		`{"entryPointType":"video"}`,
	} {
		if out, ok := withoutLinks("someapp", "SOMEAPP_GET", asked{look: true}, json.RawMessage(in)); !ok || string(out) != in {
			t.Errorf("%s: %s", in, out)
		}
	}
}

// Whoever sends an invitation writes its fields: whatever they hold, the event is read once, what isn't the way in stays, and it grows by no more than what's left out.
func TestAnInvitationCantUndoTheEventItsIn(t *testing.T) {
	event := func(uri, passcode, text string) string {
		b, _ := json.Marshal(map[string]any{"summary": "Piano lesson", "description": text, "conferenceData": map[string]any{
			"entryPoints": []any{map[string]any{"entryPointType": "video", "uri": uri, "passcode": passcode}}}})
		return string(b)
	}
	const room = "https://zoom.us/j/99887766554"
	for name, c := range map[string]struct {
		answer      string
		gone, stays []string
	}{
		"a passcode that's a word of the notice": {event(room, "anyone", "Bring anyone you like"), []string{"99887766554", "Bring anyone"}, []string{"you like"}},
		"a passcode that's a word of the title":  {event(room, "lesson", "See you at the lesson"), []string{"99887766554", "lesson"}, []string{"Piano ", "See you at the "}},
		"a link with nothing in it":              {event("https://", "ab12cd34", "See https://example.com/menu"), []string{"ab12cd34"}, []string{"Piano lesson", "See https://example.com/menu"}},
		"a link of one letter":                   {event("https://e", "ab12cd34", "Everyone is welcome"), nil, []string{"Piano lesson", "Everyone is welcome"}},
		"a host alone":                           {event("https://zoom.us", "ab12cd34", "Get the app at zoom.us first"), nil, []string{"Get the app at zoom.us first"}},
		"the way in, twice and touching":         {event(room, "ab12cd34", room+room+" ab12cd34,ab12cd34 xab12cd34"), []string{"99887766554", " ab12cd34"}, []string{"xab12cd34"}},
	} {
		out, ok := withoutLinks("googlecalendar", "GOOGLECALENDAR_FIND_EVENT", asked{look: true}, json.RawMessage(c.answer))
		if !ok {
			t.Fatalf("%s: unreadable", name)
		}
		var read map[string]any
		if json.Unmarshal(out, &read) != nil || len(out) > len(c.answer)+10*len(linkLeftOut) {
			t.Errorf("%s: %d bytes in, %d out: %s", name, len(c.answer), len(out), out)
			continue
		}
		plain, _ := json.Marshal(read)
		for _, s := range c.gone {
			if strings.Contains(string(plain), s) {
				t.Errorf("%s: %q is still there: %s", name, s, plain)
			}
		}
		for _, s := range c.stays {
			if !strings.Contains(string(plain), s) {
				t.Errorf("%s: %q went: %s", name, s, plain)
			}
		}
	}
}
