package planque

import "strings"

// foldedName is an app's name as the gallery's recipes write it: lower
// case, without a leading underscore, with dots, spaces, dashes and
// underscores dropped (Google Calendar, google-calendar and googlecalendar
// are one app).
func foldedName(name string) string {
	name = strings.TrimLeft(strings.ToLower(name), "_")
	return foldedDrops.Replace(name)
}

var foldedDrops = strings.NewReplacer(" ", "", ".", "", "-", "", "_", "", "\t", "")
