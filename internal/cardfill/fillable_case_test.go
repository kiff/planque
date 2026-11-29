package cardfill

import (
	"errors"
	"strings"
	"testing"
)

// The issued-card fill rule: in test mode, at a listed shop, either a
// published test card or the case's own issued card as the worker read it
// from Stripe; every other card refused, and no refusal names the number.
func TestFillableCase(t *testing.T) {
	const issuedNumber = "4000009990001234" // a test-mode issued card's number, not on the published list
	listed := func(h string) bool { return h == "shop-abc.lambda-url.eu-west-1.on.aws" }
	c := Case{ID: "pc_1", Host: "shop-abc.lambda-url.eu-west-1.on.aws", Amount: 250, Currency: "EUR"}
	own := func() Card {
		return Card{Number: issuedNumber, ExpMonth: 12, ExpYear: 2030, CVC: "123",
			Issued: &Issued{CardID: "ic_1", CaseID: "pc_1", Livemode: false, Cap: 250, Currency: "eur"}}
	}
	if err := FillableCase(Test, own(), c, listed); err != nil {
		t.Fatalf("the case's own test-mode card: %v", err)
	}
	if err := FillableCase(Test, Card{Number: "4242 4242 4242 4242"}, c, listed); err != nil {
		t.Fatalf("a published test card: %v", err)
	}
	refusals := map[string]struct {
		mode  Mode
		card  func() Card
		c     Case
		sites func(string) bool
		want  error
	}{
		"fill off":                {Off, own, c, listed, nil},
		"a host not listed":       {Test, own, Case{ID: "pc_1", Host: "amazon.fr", Amount: 250, Currency: "EUR"}, listed, ErrHostNotListed},
		"no list at all":          {Test, own, c, nil, ErrHostNotListed},
		"a live card":             {Test, func() Card { k := own(); k.Issued.Livemode = true; return k }, c, listed, ErrLiveCard},
		"another case's card":     {Test, func() Card { k := own(); k.Issued.CaseID = "pc_2"; return k }, c, listed, ErrOtherCase},
		"a card naming no case":   {Test, func() Card { k := own(); k.Issued.CaseID = ""; return k }, c, listed, ErrOtherCase},
		"a cap above the case's":  {Test, func() Card { k := own(); k.Issued.Cap = 251; return k }, c, listed, ErrCardOutsideCap},
		"another currency":        {Test, func() Card { k := own(); k.Issued.Currency = "usd"; return k }, c, listed, ErrCardOutsideCap},
		"an issued number unread": {Test, func() Card { k := own(); k.Number = ""; return k }, c, listed, nil},
		// The same number with no Issued record (from arguments or a page) is
		// just a number, and isn't a published test card.
		"the number without Stripe's read": {Test, func() Card { return Card{Number: issuedNumber} }, c, listed, ErrNotATestCard},
		"a real-looking card":              {Test, func() Card { return Card{Number: "4111111111111111"} }, c, listed, ErrNotATestCard},
	}
	for name, r := range refusals {
		err := FillableCase(r.mode, r.card(), r.c, r.sites)
		if err == nil {
			t.Errorf("%s: filled, want refused", name)
			continue
		}
		if r.want != nil && !errors.Is(err, r.want) {
			t.Errorf("%s: %v, want %v", name, err, r.want)
		}
		if strings.Contains(err.Error(), issuedNumber) || strings.Contains(err.Error(), "1234") {
			t.Errorf("%s: the refusal names the number", name)
		}
	}
}
