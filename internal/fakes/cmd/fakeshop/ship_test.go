package main

import "testing"

// FAKESHOP_SHIP sets the pay checkout's delivery address whole or not at all: three parts, each set, a
// five-digit postal code. Unset, the shop keeps the contract's test address.
func TestTheShipSettingIsWholeOrRefused(t *testing.T) {
	if s, err := shipFrom(""); s != nil || err != nil {
		t.Fatalf("unset: %v %v", s, err)
	}
	s, err := shipFrom(" 1 Rue de Test | 75001 | Paris ")
	if err != nil || *s != [3]string{"1 Rue de Test", "75001", "Paris"} {
		t.Fatalf("a whole address: %v %v", s, err)
	}
	for _, v := range []string{"1 Rue de Test|75001", "1 Rue de Test||Paris", "1 Rue de Test|7500|Paris", "1 Rue de Test|7500A|Paris", "a|b|c|d"} {
		if s, err := shipFrom(v); err == nil {
			t.Errorf("%q taken as %v", v, s)
		}
	}
}
