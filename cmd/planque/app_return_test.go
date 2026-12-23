package main

import "testing"

// planque writes PLANQUE_APP_RETURN into its pages as a link, so it takes only
// the app's address or an https one.
func TestTheWayBackIsAnAppsAddressOrHTTPS(t *testing.T) {
	for v, want := range map[string]bool{
		"tafs://planque/signed-in": true, "https://app.example/confirm": true, "TAFS://planque/signed-in": true,
		"": false, "javascript:alert(1)": false, "javascript://planque/%0aalert(1)": false, "data:text/html,x": false,
		"http://app.example/confirm": false, "/signed-in": false, "https:": false, "https://me:pw@app.example/": false,
	} {
		if got := validAppReturn(v); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}
