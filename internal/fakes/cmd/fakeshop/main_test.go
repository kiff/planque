package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
)

const testMACKey = "test-card-key-0123456789abcdef0123"

// `fakeshop mac` reads the key and the numbers from its input and writes
// the list the shop's secret holds; the shop built from it knows those
// numbers and no other.
func TestTheCardListMadeByMacIsTheShops(t *testing.T) {
	var out bytes.Buffer
	if err := cardMACs(strings.NewReader(testMACKey+"\n4000 0099 9900 0011\n\n4000009999000029\n"), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "0011") || strings.Contains(out.String(), testMACKey) {
		t.Fatalf("the list holds a number or the key: %q", out.String())
	}
	_, cards, err := chargerFrom("rk_test_x", testMACKey, strings.TrimSpace(out.String()), "acct_test1")
	if err != nil {
		t.Fatal(err)
	}
	if !cards.Known("4000009999000011") || !cards.Known("4000 0099 9900 0029") || cards.Known("0000000000000011") {
		t.Fatal("the list doesn't match its own numbers")
	}
	for _, in := range []string{"", "short\n4000009999000011\n", testMACKey + "\n"} {
		if err := cardMACs(strings.NewReader(in), &bytes.Buffer{}); err == nil {
			t.Errorf("%q was taken", in)
		}
	}
}

// The accounts setting: "platform" is the platform's own Issuing, an
// account id is a connected account, and an empty setting is refused, never
// read as the platform; the card list must be there and well formed.
func TestTheShopsChargeSettings(t *testing.T) {
	list := fakes.CardMAC(testMACKey, "4000009999000011")
	for _, accts := range []string{"platform", "acct_test1", "acct_a, acct_b"} {
		if _, _, err := chargerFrom("rk_test_x", testMACKey, list, accts); err != nil {
			t.Errorf("%q: %v", accts, err)
		}
	}
	for _, c := range []struct{ key, macKey, cards, accts string }{
		{"rk_test_x", testMACKey, list, ""},
		{"rk_test_x", testMACKey, list, " , "},
		{"rk_live_x", testMACKey, list, "platform"},
		{"rk_test_x", "short", list, "platform"},
		{"rk_test_x", testMACKey, "", "platform"},
		{"rk_test_x", testMACKey, "4000009999000011", "platform"},
	} {
		if _, _, err := chargerFrom(c.key, c.macKey, c.cards, c.accts); err == nil {
			t.Errorf("%+v was taken", c)
		}
	}
}
