package planque

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/appconfig"
	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/store"
)

// refusedAsMoneyAccount: planque refused to connect it, and said why, with the reason of the one it names.
func refusedAsMoneyAccount(st int, out map[string]any) bool {
	why, _ := out["error"].(string)
	name, _, _ := strings.Cut(why, " can't")
	return st == http.StatusForbidden && out["code"] == CodeAppClosed && saysWhatItHolds(name, why)
}

// saysWhatItHolds: why says what the service of that name holds, and nothing that it doesn't.
func saysWhatItHolds(name, why string) bool {
	health := name == "athenahealth" || name == "Oracle Health"
	return strings.HasPrefix(why, name+" can't be connected through tafs: ") &&
		strings.Contains(why, "patients' health information") == health && strings.Contains(why, "its person's own money") != health
}

// Invariant: each closed service is refused with what it holds, a clinic's system never as somebody's bank
func TestEachClosedServiceSaysWhatItHolds(t *testing.T) {
	health := 0
	for _, m := range moneyAccounts {
		if m.Holds != "" {
			health++
		}
		if why := moneyAccountRefusal(m.Name); !saysWhatItHolds(m.Name, why) {
			t.Errorf("%s: %s", m.Name, why)
		}
		if found := closedApps("connect "+m.Name, nil); len(found) != 1 || found[0].App != m.Name || !saysWhatItHolds(m.Name, found[0].Why) {
			t.Errorf("a search for %s says %v", m.Name, found)
		}
	}
	if health != 2 {
		t.Errorf("%d systems of health information, want 2", health)
	}
}

// fromBefore keeps g as a planque from before the refusal did: saveGrant takes a money account no nearer to being connected.
func (e *env) fromBefore(g *Grant) {
	e.t.Helper()
	it := store.Item{PK: tenantPK(g.Tenant), SK: skGrant(g.ID), Ver: g.ver + 1, Live: liveKey(g)}
	if err := putDoc(context.Background(), e.kv, it, g, store.Cond{Ver: &g.ver}); err != nil {
		e.t.Fatal(err)
	}
	now, err := e.s.loadGrant(context.Background(), g.Tenant, g.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	*g = *now
}

// slugged is a name as the managed connector writes one.
func slugged(name string) string { return strings.ReplaceAll(strings.ToLower(name), " ", "_") }

// moneyAccountApps is a provider whose catalog and search have an app for each account of somebody's own money.
type moneyAccountApps struct{ connector.Provider }

func (moneyAccountApps) Platform() connector.Platform {
	return connector.Platform{Name: "Provider", URL: "https://connect.example"}
}
func (moneyAccountApps) Catalog(context.Context, string, string) (connector.Page[connector.App], error) {
	items := []connector.App{{Slug: "desk_demo", Name: "Desk", Setup: connector.SetupReady}}
	for _, m := range moneyAccounts {
		for _, slug := range append([]string{slugged(m.Name)}, m.Apps...) {
			items = append(items, connector.App{Slug: slug, Name: m.Name, Setup: connector.SetupReady})
		}
	}
	return connector.Page[connector.App]{Items: items}, nil
}
func (moneyAccountApps) Search(context.Context, string, []string, string) (connector.Search, error) {
	found := connector.Search{Apps: map[string]connector.App{}}
	for _, m := range moneyAccounts {
		for _, slug := range append([]string{slugged(m.Name)}, m.Apps...) {
			found.Tools = append(found.Tools, connector.Tool{Slug: strings.ToUpper(slug) + "_LIST", Toolkit: slug, Name: "List"})
			found.Apps[slug] = connector.App{Slug: slug, Name: m.Name, Setup: connector.SetupReady}
		}
	}
	return found, nil
}

// Invariant: an account that holds its person's own money is connected on no account, a test one included
// Category: authority, money
// Attack: it's asked for by an entry of its name, its server, its API with a key, a registered app, a published entry, or
// the managed connector, however its name is written there
// Refused: it's offered nowhere, and each is refused before planque reaches it at all: no sign-in starts
func TestNoMoneyAccountIsConnectedByAnyWayIn(t *testing.T) {
	for _, m := range moneyAccounts {
		for _, host := range m.Hosts {
			t.Run(host, func(t *testing.T) {
				e := newInProcessEnv(t)
				e.enrol()
				e.s.ManagedApps, e.s.ManagedExcept = nil, map[string]bool{} // every app
				e.s.ManagedTestTenants = map[string]bool{tenant: true}
				e.s.Connectors = map[string]connector.Provider{"fake": moneyAccountApps{}}
				api := "https://api." + host + "/v2"
				e.s.CatalogEntries = map[string]CatalogEntry{"bykey@1": {ID: "bykey@1", Vendor: m.Name, Title: m.Name + " by key",
					API: &apiAsk{URL: "https://specs.example/openapi.json", Bases: []string{"https://eu.example/v2", api}}}}
				e.s.Applications = map[string]appconfig.Application{"moneyapp": {Name: "An app", Kind: appconfig.REST, Server: api}}
				var reached []string
				none := &http.Client{Transport: applicationTransport(func(r *http.Request) (*http.Response, error) {
					reached = append(reached, r.URL.Host)
					return nil, errors.New("not reached in this test")
				})}
				e.s.OAuth.HTTP, e.s.REST.HTTP = none, none

				catalog, grants := "/v1/accounts/"+tenant+"/catalog", "/v1/accounts/"+tenant+"/grants"
				key := func(spec, base string) map[string]any {
					return map[string]any{"kind": "api_key", "agent": "agt_taf", "tools": []any{},
						"api": map[string]any{"url": spec, "base": base, "auth": map[string]any{"in": "header", "name": "Authorization"}}}
				}
				taf := map[string]any{"agent": "agt_taf"}
				type ask struct {
					path string
					body map[string]any
				}
				asks := map[string]ask{
					"an entry of its name":              {catalog + "/" + slugged(m.Name) + "/grants", taf},
					"its server":                        {grants, map[string]any{"agent": "agt_taf", "server": "https://mcp." + host + "/mcp", "tools": []any{}}},
					"its bare domain, with a dot":       {grants, map[string]any{"agent": "agt_taf", "server": "https://" + strings.ToUpper(host) + "./mcp", "tools": []any{}}},
					"its API with a key":                {grants, key("https://specs.example/openapi.json", api)},
					"its description with a key":        {grants, key("https://api."+host+"/openapi.json", "https://other.example")},
					"a registered app":                  {grants, map[string]any{"agent": "agt_taf", "application": "moneyapp", "tools": []any{}}},
					"a published entry":                 {catalog + "/bykey@1/grants", taf},
					"the connector":                     {catalog + "/connector:fake:" + slugged(m.Name) + "/grants", taf},
					"the connector, in capitals":        {catalog + "/connector:fake:" + strings.ToUpper(slugged(m.Name)) + "/grants", taf},
					"the connector, written in another": {catalog + "/connector:fake:" + url.PathEscape(m.Name[:2]+"_-"+m.Name[2:]) + "/grants", taf},
				}
				for _, app := range m.Apps {
					asks["the connector, as "+app] = ask{catalog + "/connector:fake:" + app + "/grants", taf}
				}
				described := "/v1/accounts/" + tenant + "/api/operations"
				asks["a look at its API's description"] = ask{described, map[string]any{"api": map[string]any{"url": "https://" + host + "/openapi.json"}}}
				asks["a look at a description, for its API"] = ask{described, map[string]any{"api": map[string]any{"url": "https://specs.example/openapi.json", "base": api}}}
				for way, ask := range asks {
					if st, out := e.do("POST", ask.path, ask.body, nil, "k_setup"); !refusedAsMoneyAccount(st, out) {
						t.Errorf("by %s: %d %v", way, st, out)
					}
				}
				for _, q := range []string{catalog, catalog + "?q=" + strings.ToLower(m.Name[:4])} {
					_, out := e.do("GET", q, nil, nil, "k_setup")
					for _, v := range out["entries"].([]any) {
						if strings.Contains(v.(map[string]any)["title"].(string), m.Name) {
							t.Errorf("offered: %v", v)
						}
					}
				}
				if st, out := e.do("GET", catalog+"/tools?q="+strings.ToLower(m.Name[:4]), nil, nil, "k_setup"); st != 200 || len(out["tools"].([]any)) != 0 {
					t.Errorf("found by a search of tools: %d %v", st, out)
				}
				// A search that names it says why it isn't there, in the words of the refusal, and one that doesn't says nothing.
				for q, says := range map[string]bool{"q=" + url.QueryEscape("payments in "+m.Name+", please"): true, "q=payments&apps=" + slugged(m.Name): true, "q=payments": false} {
					st, out := e.do("GET", catalog+"/tools?"+q, nil, nil, "k_setup")
					want := any(nil)
					if says {
						want = []any{map[string]any{"app": m.Name, "why": moneyAccountRefusal(m.Name)}}
					}
					if st != 200 || !reflect.DeepEqual(out["closed"], want) {
						t.Errorf("a search by %s: %d %v", q, st, out)
					}
				}
				if len(reached) != 0 {
					t.Errorf("planque reached %v", reached)
				}
				if started, _, _ := e.kv.ScanPage(context.Background(), "SIGNIN#", "", 100); len(started) != 0 {
					t.Errorf("%d sign-ins started", len(started))
				}
			})
		}
	}
}

// A description kept somewhere else that names a money account's server is refused once it's read, with the same reason.
func TestADescriptionOfAMoneyAccountKeptElsewhereIsRefused(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.REST.HTTP = &http.Client{Transport: applicationTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Request: r, Body: io.NopCloser(strings.NewReader(
			`{"openapi":"3.0.0","info":{"title":"Transfers","version":"1"},"servers":[{"url":"https://api.wise.com"}],"paths":{"/v1/profiles":{"get":{"operationId":"listProfiles","responses":{"200":{"description":"ok"}}}}}}`))}, nil
	})}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/api/operations", map[string]any{"api": map[string]any{"url": "https://specs.example/openapi.json",
		"auth": map[string]any{"in": "header", "name": "Authorization"}}}, nil, "k_setup")
	if !refusedAsMoneyAccount(st, out) {
		t.Errorf("%d %v", st, out)
	}
}

// Invariant: a connection to a money account from before does nothing
// Category: authority, money
// Attack: a grant made or asked for before is called, or approved now, whatever it's connected by
// Refused: no call is sent, and it isn't approved; it can be disconnected
func TestAMoneyAccountFromBeforeIsClosed(t *testing.T) {
	ctx := context.Background()
	for way, on := range map[string]func(*Grant){
		"its server": func(g *Grant) { g.Request.Server = "https://mcp.qonto.com/mcp" },
		"its key":    func(g *Grant) { g.Request.API = &APIRequest{Base: "https://api.wise.com"} },
		"its sign-in": func(g *Grant) {
			g.Vendor = oauth.Metadata{Resource: "https://mcp.qonto.com"}
		},
	} {
		t.Run(way, func(t *testing.T) {
			e := newEnv(t)
			put := func(id string) {
				t.Helper()
				g, err := e.s.loadGrant(ctx, tenant, id)
				if err != nil {
					t.Fatal(err)
				}
				on(g)
				if err := e.s.saveGrant(ctx, g); err != nil {
					t.Fatal(err)
				}
			}
			g := e.connect()
			put(g.ID)
			res, err := e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
			if err != nil {
				t.Fatal(err)
			}
			if got := string(res.Result); !strings.Contains(got, CodeAppClosed) || !strings.Contains(got, "Nothing was sent") || e.vendor.CallCount() != 0 {
				t.Errorf("a call: %s, vendor calls %d", got, e.vendor.CallCount())
			}
			if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"agent": "agt_other", "reuse": g.ID, "tools": []any{}}, nil, "k_setup"); !refusedAsMoneyAccount(st, out) {
				t.Errorf("reused for another taf: %d %v", st, out)
			}
			id, digest := e.request()
			put(id)
			if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, e.phone, ""); !refusedAsMoneyAccount(st, out) {
				t.Errorf("approved: %d %v", st, out)
			}
			if now, _ := e.s.loadGrant(ctx, tenant, id); now.Status != StatusPending {
				t.Errorf("the refused approval changed the grant: %s", now.Status)
			}
			if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 {
				t.Errorf("it can't be disconnected: %d %v", st, out)
			}
		})
	}
	// By the managed connector it's closed as an app taken off the list is, a test account's own included.
	s := &Server{ManagedTestTenants: map[string]bool{tenant: true}}
	for _, slug := range []string{"wise", "WISE", "qonto"} {
		g := &Grant{Tenant: tenant, Request: Request{Connector: &ConnectorRequest{Provider: "p", Toolkit: slug}}}
		if !s.managedClosed(g) || moneyAccountOf(g) == "" {
			t.Errorf("a managed connection to %s goes on", slug)
		}
	}
}

// A money account is told by its own domain and its own name, never by a part of another's.
func TestAMoneyAccountIsToldByItsDomainAndName(t *testing.T) {
	for raw, want := range map[string]string{
		"https://thirdparty.qonto.com/v2": "Qonto", "https://QONTO.com": "Qonto", "https://api.wise.com": "Wise", "https://api.transferwise.com/v1": "Wise",
		"https://notqonto.com": "", "https://qonto.com.example": "", "https://likewise.com": "", "https://trampoline.example": "", "https://www.mastercard.com": "", "https://wise.example": "", "https://mcp.stripe.com": "", "": "",
	} {
		if got := moneyAccountAt(raw); got != want {
			t.Errorf("%q is %q, want %q", raw, got, want)
		}
	}
	for app, want := range map[string]string{"wise": "Wise", "QONTO": "Qonto", "likewise": "", "rampup": "", "stripe": "", "square": "", "paypal": "", "": ""} {
		if got := moneyAccountNamed(app); got != want {
			t.Errorf("the app %q is %q, want %q", app, got, want)
		}
	}
	// What the subprocessors page is given to say.
	for _, m := range moneyAccounts {
		if !ManagedExcept[provedKey(m.Name)] {
			t.Errorf("managed_apps.json doesn't except %s", m.Name)
		}
	}
}

// A server at another address can't sign in at one: a server's metadata names that server and no other, so it's refused once
// read, and no sign-in starts.
func TestNoMoneyAccountBehindAnotherAddress(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.OAuth.HTTP = &http.Client{Transport: applicationTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.Path, "oauth-protected-resource"):
			return profileResponse(200, `{"resource":"https://mcp.qonto.com","authorization_servers":["https://mcp.qonto.com"],"scopes_supported":["client.read"]}`), nil
		case strings.Contains(r.URL.Path, "oauth-authorization-server"):
			return profileResponse(200, `{"issuer":"https://mcp.qonto.com","authorization_endpoint":"https://mcp.qonto.com/a","token_endpoint":"https://mcp.qonto.com/t","registration_endpoint":"https://mcp.qonto.com/r","code_challenge_methods_supported":["S256"]}`), nil
		}
		res := profileResponse(401, `{}`)
		res.Header.Set("WWW-Authenticate", `Bearer resource_metadata="https://tools.example/.well-known/oauth-protected-resource"`)
		return res, nil
	})}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"agent": "agt_taf", "server": "https://tools.example/mcp", "tools": []any{}}, nil, "k_setup")
	if st < 400 || out["grant"] != nil {
		t.Fatalf("a sign-in at a bank under another address: %d %v", st, out)
	}
	if started, _, _ := e.kv.ScanPage(context.Background(), "SIGNIN#", "", 100); len(started) != 0 {
		t.Fatalf("%d sign-ins started", len(started))
	}
}

// Invariant: no step that connects takes a connection to a money account from before any further, whatever it waits for
// Category: authority
// Attack: a card from before asks for its key, or for a sign-in, and its person answers it: the first time, again once it
// signed out, or in the place of the key it has
// Refused: at each such step, with nothing kept and nothing sent; and no way that's left keeps a sign-in to one
func TestNoStepConnectsAMoneyAccountFromBefore(t *testing.T) {
	ctx := context.Background()
	for _, status := range []string{StatusPending, StatusApproved, StatusSignedIn, StatusNeedsReconnect, StatusConnected} {
		t.Run(status, func(t *testing.T) {
			e := newEnv(t)
			e.enrol()
			v := newRESTVendor(t)
			st, out := e.askAPIGrant(v, []map[string]any{}, nil)
			if st != 201 {
				t.Fatalf("ask: %d %v", st, out)
			}
			id, digest := out["id"].(string), out["digest"].(string)
			g, err := e.s.loadGrant(ctx, tenant, id)
			if err != nil {
				t.Fatal(err)
			}
			g.Request.API.Base, g.Status = "https://api.wise.com/v1", status
			e.fromBefore(g)
			e.kiff.Keys["k_person"] = kiff.Me{TenantID: tenant, DeviceSession: true, DevicePlatform: "macos", DeviceID: "dev_desk", Subject: "p", Capabilities: []string{capConnect}}
			before := len(v.seen())
			if st, out := e.giveKey(id, digest, v.key); !refusedAsMoneyAccount(st, out) {
				t.Errorf("its key: %d %v", st, out)
			}
			for step, how := range stepsOfAGrant(t) {
				if step == "key" || how == connectsNothing {
					continue
				}
				signer, session := e.phone, ""
				if how == connectsByAClick {
					signer, session = nil, "k_person"
				}
				if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/"+step, map[string]string{"digest": digest}, signer, session); !refusedAsMoneyAccount(st, out) {
					t.Errorf("%s: %d %v", step, st, out)
				}
			}
			if e.s.storeToken(ctx, g, oauth.Token{Access: "k"}, nil) == nil {
				t.Error("a sign-in to it was kept")
			}
			if _, _, err := e.s.openToken(ctx, g); !errors.Is(err, errNotFound) {
				t.Errorf("a key is there: %v", err)
			}
			if now, _ := e.s.loadGrant(ctx, tenant, id); now.Status != status || len(v.seen()) != before {
				t.Errorf("it reads %s, and the service had %d calls", now.Status, len(v.seen())-before)
			}
		})
	}
}

// What a step of a grant does for its connection.
const (
	connects         = "connects it, signed"
	connectsByAClick = "opens or finishes its sign-in, by a click"
	connectsNothing  = "reads it, takes from it, or sets what it does once it's connected"
)

// stepsOfAGrant is every route that changes a grant, as the server has them, with what each does for its connection. One that
// nobody has judged here fails the test: a new way to connect goes by Server.connects, or it isn't one.
func stepsOfAGrant(t *testing.T) map[string]string {
	t.Helper()
	judged := map[string]string{
		"approve": connects, "key": connects, "connect-fresh": connects, "confirm": connects, "sign-in": connects,
		"sign-in/open": connectsByAClick, "sign-in/confirm": connectsByAClick,
		"chrome": connectsNothing, "describe": connectsNothing, "hands/{hand}/decline": connectsNothing, "hands/{hand}/send": connectsNothing,
		"hands/{hand}/view": connectsNothing, "health": connectsNothing, "picked": connectsNothing, "picking": connectsNothing, "read": connectsNothing,
		"setup-reads": connectsNothing, "sign-in/cancel": connectsNothing, "sites": connectsNothing, "sites/approve": connectsNothing,
		"tools": connectsNothing, "triggers": connectsNothing, "triggers/{trigger}/confirm": connectsNothing, "watch": connectsNothing,
	}
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	steps := map[string]string{}
	for _, m := range regexp.MustCompile(`"(?:POST|PUT|PATCH) /v1/accounts/\{tenant\}/grants/\{id\}/([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		if steps[m[1]] = judged[m[1]]; steps[m[1]] == "" {
			t.Errorf("nobody has said whether %q connects a grant", m[1])
		}
	}
	if len(steps) != len(judged) {
		t.Errorf("%d steps in the server, %d judged", len(steps), len(judged))
	}
	return steps
}

// Invariant: nothing that a closed app sends reaches a taf, a money account's and that of an app taken off the list alike
// Category: truth
// Attack: a subscription made while the app was open brings its events, one that waited to be sent on is sent, or another is
// asked for or confirmed
// Refused: each; what waited is dropped with what it held
func TestAClosedAppsEventsReachNobody(t *testing.T) {
	ctx := context.Background()
	for how, shut := range map[string]func(*env, *Grant){
		"it holds its person's own money": func(_ *env, g *Grant) { g.Request.Connector.Toolkit = "wise" },
		"it was taken off the list": func(e *env, _ *Grant) {
			e.s.ManagedApps, e.s.ManagedExcept, e.s.ManagedTestTenants = nil, map[string]bool{"slackbot": true}, nil
		},
	} {
		t.Run(how, func(t *testing.T) {
			e, f, g := newEventFixture(t)
			f.enable(t, g)
			f.status = 503
			if st := f.event(t, nil, false); st != 503 || f.sends != 1 {
				t.Fatalf("an event before: %d, sent %d", st, f.sends)
			}
			id := f.message.ID
			saved, err := e.s.loadGrant(ctx, tenant, g.ID)
			if err != nil {
				t.Fatal(err)
			}
			shut(e, saved)
			if err := e.s.saveGrant(ctx, saved); err != nil {
				t.Fatal(err)
			}
			f.status, f.now = 202, f.now.Add(61*time.Second)
			if again, err := e.s.deliverEvent(ctx, id); err != nil || again || f.sends != 1 {
				t.Errorf("what waited: again %v, %v, sent %d", again, err, f.sends)
			}
			var kept eventDelivery
			if _, err := getDoc(ctx, e.kv, deliveryPK, id, &kept); err != nil || kept.State != "dropped" || len(kept.Sealed) != 0 {
				t.Errorf("what waited is %q, %d bytes kept, %v", kept.State, len(kept.Sealed), err)
			}
			if st := f.event(t, func(v map[string]any) { v["data"].(map[string]any)["ts"] = "1800000009.001" }, false); st != 202 || f.sends != 1 {
				t.Errorf("a new event: %d, sent %d", st, f.sends)
			}
			path, creates := "/v1/accounts/"+tenant+"/grants/"+g.ID+"/triggers", f.creates
			ask := map[string]any{"account": g.Account, "slug": "SLACKBOT_CHANNEL_MESSAGE_RECEIVED", "channels": []string{"CDEMO124"}}
			if st, out := e.do("POST", path, ask, e.phone, ""); st != 403 || out["code"] != CodeAppClosed || f.creates != creates {
				t.Errorf("another subscription: %d %v", st, out)
			}
			if st, out := e.do("POST", path+"/trigger_events/confirm", nil, nil, "k_setup"); st != 403 || out["code"] != CodeAppClosed {
				t.Errorf("confirmed: %d %v", st, out)
			}
			if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 || f.deletes != 1 {
				t.Errorf("disconnected: %d %v, %d subscriptions ended at the provider", st, out, f.deletes)
			}
			if now, err := e.s.loadGrant(ctx, tenant, g.ID); err != nil || now.Status != StatusDisconnected {
				t.Errorf("it reads %v, %v", now, err)
			}
		})
	}
}

// Invariant: the sign-in of a money account from before is used for nothing but to end it
// Category: authority
// Attack: its list of tools is read again, a sign-in that ran out is renewed, or its account is looked up at the provider
// Refused: before anything is sent there; a disconnect still gives the sign-in back
func TestAMoneyAccountsSignInIsOnlyGivenBack(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	g := e.connect()
	if _, _, err := e.s.accessToken(ctx, g, 0); err != nil {
		t.Fatal(err)
	}
	g.Request.Server = "https://mcp.qonto.com/mcp"
	calls := e.vendor.CallCount()
	for _, stale := range []int64{0, 1} {
		if _, _, err := e.s.accessToken(ctx, g, stale); !errors.Is(err, errMoneyAccount) {
			t.Errorf("used, from version %d: %v", stale, err)
		}
	}
	if e.vendor.CallCount() != calls {
		t.Error("something was sent")
	}
	if tok, _, err := e.s.openToken(ctx, g); err != nil || tok.Access == "" {
		t.Errorf("a disconnect can't read it: %v", err)
	}
	managed := &Grant{Tenant: tenant, Request: Request{Connector: &ConnectorRequest{Provider: "fake", Toolkit: "wise"}}}
	e.s.Connectors = map[string]connector.Provider{"fake": moneyAccountApps{}}
	if err := e.s.checkConnector(ctx, managed); !errors.Is(err, errMoneyAccount) {
		t.Errorf("a managed one is looked up: %v", err)
	}
}

// Invariant: a sign-in begun before such an account was refused isn't finished after it
// Category: authority
// Attack: its person comes back from the bank's page, the first time or signing in again
// Refused: before the code is exchanged, with nothing kept and the connection where it was; it can still be disconnected
func TestASignInBegunBeforeIsntFinishedAtAMoneyAccount(t *testing.T) {
	ctx := context.Background()
	for _, again := range []bool{false, true} {
		t.Run(map[bool]string{false: "the first time", true: "again"}[again], func(t *testing.T) {
			e := newEnv(t)
			var g *Grant
			if again {
				g = e.connect()
				time.Sleep(1100 * time.Millisecond) // a signed request is told apart by its second
			} else {
				e.enrol()
				id, _ := e.request()
				g, _ = e.s.loadGrant(ctx, tenant, id)
			}
			st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/approve", map[string]string{"digest": g.Digest}, e.phone, "")
			if st != 200 || out["sign_in_url"] == nil {
				t.Fatalf("a sign-in begun: %d %v", st, out)
			}
			g, err := e.s.loadGrant(ctx, tenant, g.ID)
			if err != nil {
				t.Fatal(err)
			}
			g.Request.Server = "https://mcp.wise.com/mcp"
			e.fromBefore(g)
			stage, asked := stageOf(g), 0
			e.s.OAuth.HTTP = &http.Client{Transport: applicationTransport(func(q *http.Request) (*http.Response, error) {
				asked++
				return http.DefaultTransport.RoundTrip(q)
			})}
			res, err := http.Get(out["sign_in_url"].(string))
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			now, err := e.s.loadGrant(ctx, tenant, g.ID)
			if err != nil || res.StatusCode != http.StatusConflict || stageOf(now) != stage || asked != 0 {
				t.Errorf("back from its page: %d, from %s to %s, the service asked %d times, %v", res.StatusCode, stage, stageOf(now), asked, err)
			}
			if _, ok, _ := e.kv.Get(ctx, tenantPK(tenant), skRenewal(g.ID)); ok {
				t.Error("the new sign-in was kept")
			}
			if err := e.s.storeRenewal(ctx, now, oauth.Token{Access: "k"}); !errors.Is(err, errMoneyAccount) {
				t.Errorf("a new sign-in kept: %v", err)
			}
			if _, err := e.s.exchangeToken(ctx, now, "code", "verifier"); !errors.Is(err, errMoneyAccount) {
				t.Errorf("a code exchanged: %v", err)
			}
			if _, err := e.s.refreshToken(ctx, now, "refresh"); !errors.Is(err, errMoneyAccount) {
				t.Errorf("a sign-in renewed: %v", err)
			}
			if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 {
				t.Errorf("disconnected: %d %v", st, out)
			}
		})
	}
}

// Invariant: a job's yes connects no money account
// Category: authority
// Attack: a draft from before names one that waits with its tools, and its person signs the job
// Refused: it reads changed and stays as it was, a new draft is given none to name, and the job's other app is connected
func TestAJobsYesConnectsNoMoneyAccount(t *testing.T) {
	r := newJobRig(t)
	cs := r.both()
	g, err := r.s.loadGrant(t.Context(), tenant, r.shop)
	if err != nil {
		t.Fatal(err)
	}
	r.kiff.ApproveJob(tenant, "agt_taf", "drf_1", cs, r.approval, r.s.now())
	g.Request.Server = "https://mcp.wise.com/mcp"
	r.fromBefore(g)
	if _, ok := r.named(r.shop); ok {
		t.Error("a new draft can name it")
	}
	st, got := r.connect("drf_1")
	if st != 200 || got[r.shop] != jobChanged || got[r.desk] != jobConnected {
		t.Errorf("the job's yes: %d %v", st, got)
	}
}

// Invariant: whoever writes a grant, a money account gets no nearer to being connected, and its tools are listed to nobody
// Category: authority
// Attack: a way to connect that none of the tests above knows
// Refused: where every grant is written; ending one, and a save that leaves its step, go through
func TestNoSaveTakesAMoneyAccountFurther(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	g := e.connect()
	g.Request.Server = "https://mcp.wise.com/mcp"
	e.fromBefore(g)
	if len(g.inKIFF()) == 0 || len(e.s.relayTools(ctx, g)) != 0 {
		t.Errorf("%d tools of its %d are listed", len(e.s.relayTools(ctx, g)), len(g.inKIFF()))
	}
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Errorf("a save that leaves its step: %v", err)
	}
	g.Renewal = &Renewal{}
	if err := e.s.saveGrant(ctx, g); !errors.Is(err, errMoneyAccount) {
		t.Errorf("signing in again: %v", err)
	}
	g.Renewal, g.Status = nil, StatusNeedsReconnect
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatalf("signed out: %v", err)
	}
	for _, to := range []string{StatusApproved, StatusSignedIn, StatusListed, StatusConnected} {
		if g.Status = to; !errors.Is(e.s.saveGrant(ctx, g), errMoneyAccount) {
			t.Errorf("saved as %s", to)
		}
	}
	g.Status = StatusDisconnected
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Errorf("ended: %v", err)
	}
}

// Invariant: whoever holds the sign-in of a connection is known, and refuses a money account or gives its sign-in back
// Category: authority
// Attack: a function added later reads a kept sign-in, asks the service for one, or writes a grant by a way of its own
// Refused: here, until somebody has said what it does with a money account
func TestWhoeverHoldsASignInIsJudged(t *testing.T) {
	const refuses, givesBack = "refuses a money account", "gives the sign-in back or drops it"
	judged := map[string]string{
		"accessToken": refuses, "refresh": "reached from accessToken alone", "waitRefresh": "reached from accessToken alone",
		"exchangeToken": refuses, "refreshToken": refuses,
		"client": "its route goes by connects", "giveKey": "its route goes by connects", "replaceKey": "its route goes by connects", "otherMode": "it only compares the key held with one given",
		"confirm": "its route goes by connects", "confirmRenewal": "its route goes by connects", "reusable": "its request is refused before", "requestGrantFrom": refuses,
		"revokeUnused": givesBack, "revokeTokens": givesBack, "revokeLastOnShared": givesBack, "dropTelegramHook": givesBack, "dropRenewal": givesBack,
		"saveGrant": refuses,
	}
	holds := regexp.MustCompile(`s\.openToken\(|s\.openRenewal\(|s\.OAuth\.(?:Exchange|Refresh|Register)\(|putDoc\([^\n]*skGrant\(`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := parser.ParseFile(token.NewFileSet(), f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range tree.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || !holds.Match(src[fn.Body.Pos()-1:fn.Body.End()-1]) {
				continue
			}
			if found[fn.Name.Name] = true; judged[fn.Name.Name] == "" {
				t.Errorf("%s: %s holds a sign-in or writes a grant, and nobody has said what it does with a money account", f, fn.Name.Name)
			}
		}
	}
	for name := range judged {
		if !found[name] {
			t.Errorf("%s is judged and isn't there", name)
		}
	}
}

// Every row of an owner's list asks several times whether its app is a money account, so the names are folded once, and not at each ask.
func TestAMoneyAccountIsAskedForAtNoCost(t *testing.T) {
	for _, m := range moneyAccounts {
		for _, name := range append([]string{m.Name, strings.ToUpper(m.Name)}, m.Apps...) {
			if got := moneyAccountNamed(name); got != m.Name {
				t.Errorf("%q is %q, not %q", name, got, m.Name)
			}
		}
	}
	if got := moneyAccountNamed(""); got != "" {
		t.Errorf("no name at all is %q", got)
	}
	if n := testing.AllocsPerRun(100, func() { moneyAccountNamed("gmail") }); n > 0 {
		t.Errorf("asking for one app's name makes %v things", n)
	}
}
