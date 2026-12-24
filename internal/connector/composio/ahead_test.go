package composio

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
)

// Whoever opens their apps waits for none of the provider's lists, on a server that just started too, as long as planque's
// schedule runs: an hour of it, and every open is answered from what was read ahead.
func TestNobodyWaitsForTheProvidersListsWhileTheyreReadAhead(t *testing.T) {
	now := time.Unix(1800000000, 0)
	kv := &store.Memory{Now: func() time.Time { return now }}
	p := newKeptProvider()
	var signIns atomic.Int32
	var down atomic.Bool
	server := func() *Client {
		c := p.client(kv, &now)
		next := c.HTTP.Transport
		c.HTTP = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			if down.Load() {
				return nil, errors.New("the provider is down")
			}
			if r.URL.Path == "/api/v3.1/auth_configs" {
				signIns.Add(1)
			}
			return next.RoundTrip(r)
		})}
		return c
	}
	schedule := server()
	for range 13 {
		if _, err := schedule.ReadAhead(context.Background()); err != nil {
			t.Fatal(err)
		}
		reads, walks := signIns.Load(), p.catalog.Load()
		for range 2 {
			firstPage(t, server())
			now = now.Add(150 * time.Second)
		}
		if signIns.Load() != reads || p.catalog.Load() != walks {
			t.Fatalf("somebody waited for the provider: %d and %d reads, from %d and %d", signIns.Load(), p.catalog.Load(), reads, walks)
		}
	}
	if n := p.catalog.Load(); n != 3 {
		t.Errorf("the catalog was walked %d times in an hour, want once each half", n)
	}

	// The provider fails: what was kept stands for a while, and then the page says so, as before.
	down.Store(true)
	if _, err := schedule.ReadAhead(context.Background()); err == nil {
		t.Error("a failed read said nothing")
	}
	firstPage(t, server())
	now = now.Add(signInsKept)
	if _, err := server().Catalog(context.Background(), "", ""); err == nil {
		t.Error("sign-ins read long ago still stood")
	}
	down.Store(false)

	// A sign-in changed at the provider is on every server's page with the next read ahead, whatever the page's age.
	if _, err := schedule.ReadAhead(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.config.Store("ac_new")
	if _, err := schedule.ReadAhead(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := firstPage(t, server()).Items[0].AuthConfig; got != "ac_new" {
		t.Errorf("another server still opens %q", got)
	}
}

// Invariant: an app's sign-in is set up once, whatever list the servers keep
// Category: truth
// Attack: a sign-in was made a moment ago, by hand or by another server, and the kept list lacks it, so it's made again
// Refused: setting one up reads the provider's own list first; and once made, no server goes on from the list before it
func TestASignInIsMadeOnceWhateverIsKept(t *testing.T) {
	now := time.Unix(1800000000, 0)
	kv := &store.Memory{Now: func() time.Time { return now }}
	made, there := 0, false
	server := func() *Client {
		c := testClient(func(r *http.Request) (*http.Response, error) {
			switch {
			case r.URL.Path == "/api/v3.1/auth_configs" && r.Method == "POST":
				made, there = made+1, true
				return response(201, `{"toolkit":{"slug":"mail"},"auth_config":{"id":"ac_mail","auth_scheme":"oauth2","is_composio_managed":true}}`), nil
			case r.URL.Path == "/api/v3.1/auth_configs" && there:
				return response(200, `{"items":[{"id":"ac_mail","auth_scheme":"OAUTH2","status":"ENABLED","is_composio_managed":true,"toolkit":{"slug":"mail"}}]}`), nil
			case r.URL.Path == "/api/v3.1/auth_configs":
				return response(200, `{"items":[]}`), nil
			case r.URL.Path == "/api/v3.1/toolkits/mail":
				return response(200, `{"slug":"mail","name":"Mail","composio_managed_auth_schemes":["OAUTH2"]}`), nil
			}
			return response(200, `{"items":[{"slug":"mail","name":"Mail","composio_managed_auth_schemes":["OAUTH2"]}]}`), nil
		})
		c.Pages, c.Now = kv, func() time.Time { return now }
		return c
	}
	ctx := context.Background()
	for _, byHand := range []bool{true, false} {
		made, there = 0, false
		if _, err := server().ReadAhead(ctx); err != nil {
			t.Fatal(err)
		}
		there = byHand
		if _, err := server().SetUp(ctx, "mail"); err != nil {
			t.Fatal(err)
		}
		if want := map[bool]int{true: 0, false: 1}[byHand]; made != want {
			t.Errorf("made by hand before: %v; made %d, want %d", byHand, made, want)
		}
		if app, err := server().App(ctx, "mail"); err != nil || app.AuthConfig != "ac_mail" {
			t.Errorf("made by hand before: %v; another server has %+v, %v", byHand, app, err)
		}
	}
}

// Invariant: what's newest about an app's sign-in is what every server says
// Category: truth
// Attack: a sign-in is made while the schedule's own read of the list is under way, and another server has read it before
// Refused: that read's list, without the sign-in, isn't kept, and no server goes on from its own older reading
func TestAReadThatBeganBeforeASignInDoesntHideIt(t *testing.T) {
	now := time.Unix(1800000000, 0)
	kv := &store.Memory{Now: func() time.Time { return now }}
	there := false
	var meanwhile func()
	server := func() *Client {
		c := testClient(func(r *http.Request) (*http.Response, error) {
			switch {
			case r.URL.Path == "/api/v3.1/auth_configs" && r.Method == "POST":
				there = true
				return response(201, `{"toolkit":{"slug":"mail"},"auth_config":{"id":"ac_mail","auth_scheme":"oauth2","is_composio_managed":true}}`), nil
			case r.URL.Path == "/api/v3.1/auth_configs" && there:
				return response(200, `{"items":[{"id":"ac_mail","auth_scheme":"OAUTH2","status":"ENABLED","is_composio_managed":true,"toolkit":{"slug":"mail"}}]}`), nil
			case r.URL.Path == "/api/v3.1/auth_configs":
				if then := meanwhile; then != nil {
					meanwhile = nil
					then()
				}
				return response(200, `{"items":[]}`), nil
			}
			return response(200, `{"slug":"mail","name":"Mail","composio_managed_auth_schemes":["OAUTH2"]}`), nil
		})
		c.Pages, c.Now = kv, func() time.Time { return now }
		return c
	}
	ctx := context.Background()
	ready := func(who string, c *Client, want string) {
		t.Helper()
		if app, err := c.App(ctx, "mail"); err != nil || app.AuthConfig != want {
			t.Errorf("%s: sign-in %q, want %q (%v)", who, app.AuthConfig, want, err)
		}
	}
	for _, keptBefore := range []bool{true, false} {
		kv, there = &store.Memory{Now: func() time.Time { return now }}, false
		other := server()
		if keptBefore {
			ready("before it's set up", other, "")
		}
		meanwhile = func() {
			if _, err := server().SetUp(ctx, "mail"); err != nil {
				t.Error(err)
			}
		}
		_, _ = server().ReadAhead(ctx) // the catalog's page has nothing here; the sign-ins are what's read
		if !there {
			t.Fatal("nothing was set up meanwhile")
		}
		ready("a server that may have read the list before", other, "ac_mail")
		ready("a new one", server(), "ac_mail")
	}
}

// Invariant: an app the provider adds is named to us once, by whatever server reads it first, and what was there isn't
// Category: truth
// Attack: the first read of all names every app; or a new one that Connect apps doesn't open on is left out; or it's named each time
func TestAnAppTheProviderAddsIsNamedOnce(t *testing.T) {
	now := time.Unix(1800000000, 0)
	kv := &store.Memory{Now: func() time.Time { return now }}
	apps := `{"slug":"desk","name":"Support desk"},{"slug":"wiki","name":"Wiki","composio_managed_auth_schemes":["OAUTH2"]}`
	ahead := func(want ...string) {
		t.Helper()
		now = now.Add(firstAhead)
		c := testClient(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/v3.1/auth_configs" {
				return response(200, `{"items":[]}`), nil
			}
			return response(200, `{"items":[`+apps+`]}`), nil
		})
		c.Pages, c.Now = kv, func() time.Time { return now }
		if got, err := c.ReadAhead(context.Background()); err != nil || !slices.Equal(got, want) {
			t.Errorf("named %v, want %v (%v)", got, want, err)
		}
	}
	ahead()
	ahead()
	before := apps
	apps += `,{"slug":"NewBank","name":"New bank"}` // needs an operator's credentials, so no page opens on it
	ahead("newbank")
	ahead()
	apps = before + `,{"slug":"notes","name":"Notes","auth_schemes":["API_KEY"]}` // one leaves as another comes
	ahead("notes")
	apps += `,{"slug":"newbank","name":"New bank"}` // and it's back
	ahead()
}
