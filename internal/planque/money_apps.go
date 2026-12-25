package planque

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// moneyAppsJSON is the reviewed table of apps that move money, read for a
// proof test account (test_tenants.go): each app's managed toolkits, its own
// MCP hosts and its API hosts, as the vendor's own docs give them (a sandbox
// host is left out, so a test account may use it), and what a proof test
// account may do with it. A row is data: a new money app is a new row, never
// a branch in code.
//
//go:embed money_apps.json
var moneyAppsJSON []byte

// MoneyApp is one row of money_apps.json.
type MoneyApp struct {
	App string `json:"app"`
	// TestAccount is what a proof test account may do with the app:
	// "test_key_only" (an API key in test mode, nothing else) or "refused"
	// (no way to connect it at all).
	TestAccount     string   `json:"test_account"`
	Toolkits        []string `json:"toolkits"`
	MCPHosts        []string `json:"mcp_hosts"`
	APIHosts        []string `json:"api_hosts"`
	TestKeyPrefixes []string `json:"test_key_prefixes"`
	LiveKeyPrefixes []string `json:"live_key_prefixes"`
}

const (
	moneyTestKeyOnly = "test_key_only"
	moneyRefused     = "refused"
)

var moneyApps = mustMoneyApps(moneyAppsJSON)

// mustMoneyApps reads the table, and refuses one planque can't apply as
// written: an unknown test_account, a test_key_only row without its test
// prefixes, a row naming nothing, or a host that isn't a bare lower-case name.
func mustMoneyApps(raw []byte) []MoneyApp {
	var apps []MoneyApp
	if err := json.Unmarshal(raw, &apps); err != nil {
		panic(fmt.Sprintf("money_apps.json: %v", err))
	}
	for _, a := range apps {
		if err := a.check(); err != nil {
			panic(fmt.Sprintf("money_apps.json: %s: %v", a.App, err))
		}
	}
	return apps
}

func (a MoneyApp) check() error {
	switch {
	case a.App == "":
		return fmt.Errorf("no app")
	case a.TestAccount != moneyTestKeyOnly && a.TestAccount != moneyRefused:
		return fmt.Errorf("test_account %q", a.TestAccount)
	case a.TestAccount == moneyTestKeyOnly && len(a.TestKeyPrefixes) == 0:
		return fmt.Errorf("test_key_only with no test_key_prefixes")
	case len(a.Toolkits)+len(a.MCPHosts)+len(a.APIHosts) == 0:
		return fmt.Errorf("names no toolkit or host")
	}
	for _, h := range slices.Concat(a.MCPHosts, a.APIHosts) {
		if h == "" || h != strings.ToLower(h) || strings.ContainsAny(h, ":/ ") {
			return fmt.Errorf("host %q", h)
		}
	}
	return nil
}

// moneyAppByToolkit is the row whose managed toolkit is toolkit, folded as
// proofs are (foldedName), or nil.
func moneyAppByToolkit(toolkit string) *MoneyApp {
	k := foldedName(toolkit)
	for i := range moneyApps {
		for _, t := range moneyApps[i].Toolkits {
			if k != "" && foldedName(t) == k {
				return &moneyApps[i]
			}
		}
	}
	return nil
}

// moneyAppByServer is the row whose own MCP host server is on, or nil.
func moneyAppByServer(server string) *MoneyApp {
	for i := range moneyApps {
		for _, h := range moneyApps[i].MCPHosts {
			if onHost(server, h) {
				return &moneyApps[i]
			}
		}
	}
	return nil
}

// moneyAppByAPI is the row whose API host g, an API-key grant, calls, or nil.
func moneyAppByAPI(g *Grant) *MoneyApp {
	if g == nil || g.Request.API == nil {
		return nil
	}
	if _, err := url.Parse(g.Request.API.Base); err != nil {
		return nil
	}
	for i := range moneyApps {
		for _, h := range moneyApps[i].APIHosts {
			if onHost(g.Request.API.Base, h) {
				return &moneyApps[i]
			}
		}
	}
	return nil
}

// testKey says key starts with a row's test-mode prefix.
func testKey(key string) bool {
	for _, a := range moneyApps {
		for _, p := range a.TestKeyPrefixes {
			if strings.HasPrefix(key, p) {
				return true
			}
		}
	}
	return false
}

// saysItsMode is whether the keys of g's app say which mode they're for, by how they begin.
func saysItsMode(g *Grant) bool {
	a := moneyAppByAPI(g)
	return a != nil && len(a.TestKeyPrefixes) > 0
}

// keyLive is whether key, given for g, moves real money: nil where its app's keys don't say. One that doesn't say test is live.
func keyLive(g *Grant, key string) *bool {
	if !saysItsMode(g) {
		return nil
	}
	live := !testKey(key)
	return &live
}

// liveKeyApp is the row whose live key key is, given for any vendor, or nil.
func liveKeyApp(key string) *MoneyApp {
	for i := range moneyApps {
		for _, p := range moneyApps[i].LiveKeyPrefixes {
			if strings.HasPrefix(key, p) {
				return &moneyApps[i]
			}
		}
	}
	return nil
}

// orList is prefixes as "a or b".
func orList(xs []string) string { return strings.Join(xs, " or ") }

// onlyByTestKey is why a proof test account doesn't connect a by a managed
// connection or a sign-in: a test_key_only row takes only its test key, and a
// refused row nothing.
func (a *MoneyApp) onlyByTestKey() string {
	if a.TestAccount == moneyTestKeyOnly {
		return "this is a test account: " + a.App + " connects here only with an API key in test mode (" + orList(a.TestKeyPrefixes) + "), never a managed connection or a sign-in. Nothing was kept"
	}
	return a.refusedHere()
}

// refusedHere is why a refused row isn't connected on a proof test account.
func (a *MoneyApp) refusedHere() string {
	return "this is a test account: " + a.App + " moves real money, so it isn't connected here. Nothing was kept"
}
