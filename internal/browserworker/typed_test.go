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
