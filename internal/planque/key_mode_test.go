package planque

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/words"
)

// keysSayTheirMode has Stripe's row at the stand-in's address too.
func keysSayTheirMode(t *testing.T, v *restVendor) {
	u, err := url.Parse(v.URL)
	if err != nil {
		t.Fatal(err)
	}
	was := moneyApps
	t.Cleanup(func() { moneyApps = was })
	moneyApps = slices.Clone(was)
	for i, a := range moneyApps {
		if a.App == "Stripe" {
			moneyApps[i].APIHosts = append(slices.Clone(a.APIHosts), u.Hostname())
		}
	}
}

// Somebody signs for a tool that moves money knowing whether it's real money: a connection by key says its mode, by how the key
// begins, to Coach before a job is set up and on the connection itself. What doesn't say test is live, and before there's a key
// it isn't known, and said so.
func TestAConnectionByKeySaysItsMode(t *testing.T) {
	for name, c := range map[string]struct{ key, mode string }{
		"a test key":                    {"sk_test_secret_123", "test"},
		"a restricted test key":         {"rk_test_secret_123", "test"},
		"a live key":                    {"sk_live_secret_123", "live"},
		"a key that doesn't say":        {"secret_123", "live"},
		"one that says test in between": {"sk_live_sk_test_123", "live"},
	} {
		t.Run(name, func(t *testing.T) {
			e, v := stripeShop(t)
			keysSayTheirMode(t, v)
			v.key = c.key
			// The line they sign under, in the language they read: what it is, and as real where nobody can say yet.
			reads := func(out map[string]any, want func(words.MoneyMode) string) {
				t.Helper()
				g, err := e.s.loadGrant(t.Context(), tenant, out["id"].(string))
				if err != nil {
					t.Fatal(err)
				}
				for _, lang := range []string{"en", "de", "ja"} {
					if _, text := g.shown(lang); !strings.HasSuffix(text, "\n"+want(words.MoneyModeIn(lang))) {
						t.Errorf("%s: %q", lang, text)
					}
				}
			}
			unknown := func(m words.MoneyMode) string { return m.Unknown }
			known := func(m words.MoneyMode) string {
				if c.mode == "test" {
					return m.Test
				}
				return m.Real
			}
			st, out := e.askAPIGrant(v, deposit(nil), nil)
			reads(out, unknown)
			if st != 201 || out["mode"] != ModeUnknown || out["mode_words"] != modeWords[ModeUnknown] {
				t.Fatalf("before a key: %d %v %v", st, out["mode"], out["mode_words"])
			}
			id := out["id"].(string)
			if st, out = e.giveKey(id, out["digest"].(string), v.key); st != 200 || out["mode"] != c.mode || out["mode_words"] != modeWords[c.mode] {
				t.Fatalf("with it: %d %v %v", st, out["mode"], out["mode_words"])
			}
			// What Coach reads when a chat starts.
			st, out = e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, "k_setup")
			if row := out["connections"].([]any)[0].(map[string]any); st != 200 || row["mode"] != c.mode {
				t.Fatalf("to Coach: %d %v", st, row)
			}
			// A record from before says nothing; a job on that key is told its mode before its yes, from the key.
			g, err := e.s.loadGrant(t.Context(), tenant, id)
			if err != nil {
				t.Fatal(err)
			}
			g.AccountLive = nil
			if err := e.s.saveGrant(t.Context(), g); err != nil {
				t.Fatal(err)
			}
			st, out = e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_other", "tools": deposit(func(m map[string]any) { m["name"] = "take_deposit_2" })}, nil, "k_setup")
			if st != 201 || out["status"] != StatusPending || out["mode"] != c.mode {
				t.Fatalf("a second job on the key: %d %v", st, out)
			}
			reads(out, known)
		})
	}
}

// An app whose keys say no mode has none, and who signs for money with it reads that it's to be taken as real.
func TestAKeyThatSaysNoModeHasNone(t *testing.T) {
	e, v := stripeShop(t)
	st, out := e.askAPIGrant(v, deposit(nil), nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	if st, out = e.giveKey(out["id"].(string), out["digest"].(string), v.key); st != 200 || out["mode"] != nil || strings.Contains(mustJSONString(out), "mode_words") {
		t.Fatalf("%d %v", st, out["mode"])
	}
	if text := out["text"].(string); !strings.HasSuffix(text, words.MoneyModeIn("en").Unknown) {
		t.Fatalf("%q", text)
	}
}

// A tool that only looks things up moves no money, whatever its key is for, so nothing is said of it.
func TestALookSaysNothingOfMoney(t *testing.T) {
	live := true
	g := &Grant{AccountLive: &live, Request: Request{Tools: []ToolRequest{{Tool: "read_charge", ReadOnly: true}}}}
	if said := g.moneyMode("en"); said != "" {
		t.Errorf("a look says %q", said)
	}
	g.Request.Tools = append(g.Request.Tools, ToolRequest{Tool: "refund", AmountArg: "amount"})
	if said := g.moneyMode("en"); said != words.MoneyModeIn("en").Real {
		t.Errorf("a refund says %q", said)
	}
}

// A connection approved for test money stays one: a live key in place of its test key isn't taken, on it or for the connections
// that use the same key, and one that was stopped isn't started with it. Another test key is.
func TestATestConnectionTakesNoLiveKey(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		e, v := stripeShop(t)
		keysSayTheirMode(t, v)
		v.key = "sk_test_secret_123"
		st, out := e.askAPIGrant(v, deposit(nil), nil)
		id := out["id"].(string)
		if st, out = e.giveKey(id, out["digest"].(string), v.key); st != 200 {
			t.Fatalf("key: %d %v", st, out)
		}
		g, err := e.s.loadGrant(t.Context(), tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		// A record from before the mode was kept: the key held says it.
		g.AccountLive = nil
		if stopped {
			g.Status = StatusNeedsReconnect
		}
		if err := e.s.saveGrant(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		give := func(key string) (int, map[string]any) {
			t.Helper()
			g, err := e.s.loadGrant(t.Context(), tenant, id)
			if err != nil {
				t.Fatal(err)
			}
			sum, err := g.digestIn("en")
			if err != nil {
				t.Fatal(err)
			}
			v.key = key
			return e.giveKey(id, sum, key)
		}
		if st, out := give("sk_live_secret_456"); st != 409 || !strings.Contains(out["error"].(string), "approved for test money") {
			t.Fatalf("stopped %v: a live key: %d %v", stopped, st, out)
		}
		g, _ = e.s.loadGrant(t.Context(), tenant, id)
		if tok, _, err := e.s.openToken(t.Context(), g); err != nil || tok.Access != "sk_test_secret_123" {
			t.Fatalf("stopped %v: the key it had isn't kept: %v", stopped, err)
		}
		if !stopped {
			continue // this shop has no plain read to check a new key with, so a connected one takes none
		}
		if st, out := give("sk_test_secret_456"); st != 200 || out["mode"] != "test" {
			t.Fatalf("stopped %v: another test key: %d %v", stopped, st, out)
		}
	}
}
