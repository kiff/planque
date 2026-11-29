package main

import "testing"

// The accounts setting: "platform" is the platform's own Issuing, an
// account id is a connected account, and an empty setting is refused, never
// read as the platform; only a test key is taken.
func TestTheShopsChargeSettings(t *testing.T) {
	for _, accts := range []string{"platform", "acct_test1", "acct_a, acct_b"} {
		if _, err := chargerFrom("rk_test_x", accts); err != nil {
			t.Errorf("%q: %v", accts, err)
		}
	}
	for _, c := range []struct{ key, accts string }{
		{"rk_test_x", ""},
		{"rk_test_x", " , "},
		{"rk_live_x", "platform"},
	} {
		if _, err := chargerFrom(c.key, c.accts); err == nil {
			t.Errorf("%+v was taken", c)
		}
	}
}
