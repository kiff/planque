package browserworker

import (
	"fmt"
	"testing"
)

// A form a step names takes what was typed on its own page, and nothing typed on another site earlier in the session.
//
// Fails when sendsTo lets every value kept in the session go to the form's host.
func TestAFormsHostTakesOnlyWhatWasTypedOnItsPage(t *testing.T) {
	f := &sendFence{}
	f.typedOn("Ada Lovelace", "https://bank.example")
	f.typedOn("12 Rue des Lilas", "https://shop.example")
	f.sendsTo("https://pay.example", "https://shop.example")
	if f.typedLeaves("https://pay.example/checkout?ship=12%20Rue%20des%20Lilas", "https://pay.example") {
		t.Error("what was typed on the form's page can't go to the host it names")
	}
	if !f.typedLeaves("https://pay.example/checkout?name=Ada+Lovelace", "https://pay.example") {
		t.Error("what was typed on another site goes to a form's host on this one")
	}
	if !f.typedLeaves("https://other.example/px?a=12+rue+des+lilas", "https://other.example") {
		t.Error("what was typed goes to a host nobody named")
	}
}

// A session that holds as many typed values as it may refuses a new one, and still holds the first.
//
// Fails when the oldest value is let go to make room.
func TestASessionFullOfTypedValuesRefusesANewOneAndLetsNoneGo(t *testing.T) {
	f := &sendFence{}
	for i := range typedMost {
		if !f.typedOn(fmt.Sprintf("value number %d", i), "https://shop.example") {
			t.Fatalf("value %d refused", i)
		}
	}
	if f.typedOn("one value more", "https://shop.example") {
		t.Error("a value past what's held was kept")
	}
	if !f.typedOn("value number 3", "https://shop.example") {
		t.Error("a value held already can't be typed again")
	}
	if !f.typedLeaves("https://other.example/px?a=value+number+0", "https://other.example") {
		t.Error("the first value typed was let go")
	}
}

// A value typed on a page whose origin can't be read isn't typed: there's nowhere to hold it to.
//
// Fails when such a value is let through unheld.
func TestAValueTypedWhereTheOriginCantBeReadIsRefused(t *testing.T) {
	f := &sendFence{}
	if f.typedOn("12 Rue des Lilas", "") {
		t.Error("a value with no origin to hold it to was let through")
	}
	if len(f.typed) != 0 {
		t.Errorf("kept %d values", len(f.typed))
	}
	if !f.typedOn("ab", "") {
		t.Error("a value too short to keep was refused")
	}
}

// A short value counts only as a whole value of the query or a whole segment of the path, and a long one anywhere.
//
// Fails when a short value is looked for anywhere, or a long one only whole.
func TestAShortTypedValueCountsWholeAndALongOneAnywhere(t *testing.T) {
	f := &sendFence{}
	f.typedOn("Paris", "https://shop.example")
	f.typedOn("12 Rue des Lilas, 75011", "https://shop.example")
	for raw, held := range map[string]bool{
		"https://cdn.example/paris-skyline.jpg":                                  false,
		"https://cdn.example/px?city=parisian":                                   false,
		"https://cdn.example/px?city=Paris":                                      true,
		"https://cdn.example/px?a=1&city=paris&b=2":                              true,
		"https://cdn.example/where/paris/map.png":                                true,
		"https://cdn.example/where/Par%2569s":                                    true,
		"https://cdn.example/px?d=" + "ship%3A12%20rue%20des%20lilas%2C%2075011": true,
		"https://cdn.example/t/x12+Rue+des+Lilas,+75011y":                        true,
	} {
		if got := f.typedLeaves(raw, "https://cdn.example"); got != held {
			t.Errorf("%s: held %v, want %v", raw, got, held)
		}
	}
}
