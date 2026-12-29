package browser

import "testing"

// A page's address is given to a taf with what it sent in it, as it wrote it, at that same address alone: it knows that
// value. What the page changed, moved or wrote beside it is masked as any other.
// Category: a sign-in's code
// Attack: a page answers with a code of its own in the address that the taf sent
// Refused: that value is masked
func TestATafsOwnAddressComesBackAsItSentIt(t *testing.T) {
	const (
		key = "AbCdEfGh12345678AbCdEfGh12345678x"
		at  = "https://weather.example/forecast"
	)
	for name, c := range map[string]struct{ page, sent, want string }{
		"a query":                         {at + "?area_code=130000", at + "?area_code=130000", at + "?area_code=130000"},
		"after its #":                     {at + "#area_type=offices&area_code=130000", at + "#area_type=offices&area_code=130000", at + "#area_type=offices&area_code=130000"},
		"a route after its #":             {at + "#/p?area_code=130000", at + "#/p?area_code=130000", at + "#/p?area_code=130000"},
		"a place that is a key's shape":   {at + "#" + key, at + "#" + key, at + "#" + key},
		"a path":                          {at + "/" + key, at + "/" + key, at + "/" + key},
		"with https's port, and capitals": {at + "?area_code=1", "https://Weather.example:443/forecast?area_code=1", at + "?area_code=1"},
		"the page changed the value":      {at + "?area_code=270000", at + "?area_code=130000", at + "?area_code=%5Bmasked%5D"},
		"the page wrote one beside it":    {at + "?area_code=130000&code=99", at + "?area_code=130000", at + "?area_code=130000&code=%5Bmasked%5D"},
		"beside it, after its #":          {at + "#area_code=1&access_token=99", at + "#area_code=1", at + "#area_code=1&access_token=%5Bmasked%5D"},
		"moved behind the #":              {at + "#code=99", at + "?code=99", at + "#code=%5Bmasked%5D"},
		"moved to the query":              {at + "?code=99", at + "#code=99", at + "?code=%5Bmasked%5D"},
		"the same value, another name":    {at + "?code=130000", at + "?area_code=130000", at + "?code=%5Bmasked%5D"},
		"another path":                    {at + "/2?code=99", at + "?code=99", at + "/2?code=%5Bmasked%5D"},
		"another host":                    {"https://login.example/forecast?code=99", at + "?code=99", "https://login.example/forecast?code=%5Bmasked%5D"},
		"another port":                    {"https://weather.example:8443/forecast?code=99", at + "?code=99", "https://weather.example:8443/forecast?code=%5Bmasked%5D"},
		"nothing sent":                    {at + "?code=99", "", at + "?code=%5Bmasked%5D"},
		"a name and password before it":   {"https://ana:pw@weather.example/forecast?code=99", "https://ana:pw@weather.example/forecast?code=99", at + "?code=99"},
		"a card number, whoever wrote it": {at + "?q=4242424242424242", at + "?q=4242424242424242", AnswerURL(at + "?q=4242424242424242")},
	} {
		if got := AnswerURLAsSent(c.page, c.sent); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		// What's masked once stays as it is: an address that a taf passes back is held against this (planque's unmaskURL).
		if once := AnswerURL(c.page); AnswerURL(once) != once || AnswerURL(c.want) != once && c.sent != "" && name != "a card number, whoever wrote it" {
			t.Errorf("%s: masked again it's %s, and %s from what was told", name, AnswerURL(once), AnswerURL(c.want))
		}
	}
}

// What a page wrote into its own address stands in it, pair by pair as the browser said it, and nothing beside it.
// Category: a sign-in's code
// Attack: a value with a key's shape is said to be the page's own, or one that isn't there
// Refused: that value is masked
func TestWhatAPageWroteInItsAddressIsTold(t *testing.T) {
	const (
		key = "AbCdEfGh12345678AbCdEfGh12345678x"
		at  = "https://weather.example/forecast"
	)
	for name, c := range map[string]struct {
		page, sent string
		wrote      []string
		want       string
	}{
		"after its #":              {at + "#area_type=offices&area_code=130000", "", []string{"area_code=130000"}, at + "#area_type=offices&area_code=130000"},
		"a route after its #":      {at + "#/p?area_code=130000", "", []string{"area_code=130000"}, at + "#/p?area_code=130000"},
		"a query":                  {at + "?area_code=130000", "", []string{"area_code=130000"}, at + "?area_code=130000"},
		"beside what the taf sent": {at + "?code=7#area_code=130000", at + "?code=7", []string{"area_code=130000"}, at + "?code=7#area_code=130000"},
		"beside one that it isn't": {at + "#area_code=130000&access_token=99", "", []string{"area_code=130000"}, at + "#area_code=130000&access_token=%5Bmasked%5D"},
		"a key's shape":            {at + "#code=" + key, "", []string{"code=" + key}, at + "#code=%5Bmasked%5D"},
		"another value":            {at + "#area_code=140000", "", []string{"area_code=130000"}, at + "#area_code=%5Bmasked%5D"},
		"its path isn't a pair":    {at + "/" + key + "#area_code=1", "", []string{"area_code=1", key}, at + "/%5Bmasked%5D#area_code=1"},
		"a card number":            {at + "#card_token=4242424242424242", "", []string{"card_token=4242424242424242"}, MaskText(at + "#card_token=4242424242424242")},
		"a browser of before":      {at + "#area_code=130000", "", nil, at + "#area_code=%5Bmasked%5D"},
	} {
		if got := AnswerURLWritten(c.page, c.sent, c.wrote); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	if got := Mask(Page{URL: at, Wrote: []string{"area_code=1"}}, 0); got.Wrote != nil {
		t.Errorf("an answer has them: %v", got.Wrote)
	}
}
