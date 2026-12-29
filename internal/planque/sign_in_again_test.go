package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// signedOutRig is a connection its vendor signed out, joined one of two ways: through a provider, or by the vendor's own sign-in.
type signedOutRig struct {
	t     *testing.T
	e     *env
	f     *connectorFixture // nil for a vendor's own
	was   *Grant            // as it stood signed out
	path  string
	press int
}

// eachWay runs do on a signed-out connection of each way of joining an app.
func eachWay(t *testing.T, do func(t *testing.T, r *signedOutRig)) {
	t.Run("through a provider", func(t *testing.T) { do(t, signedOutManaged(t)) })
	t.Run("a vendor's own sign-in", func(t *testing.T) { do(t, signedOutOwn(t)) })
}

func signedOutManaged(t *testing.T) *signedOutRig {
	t.Helper()
	e, f := newConnectorFixture(t)
	f.distinct = true
	first := connectConnector(t, e, f)
	signOut401(t, e, f, first)
	g, err := e.s.loadGrant(t.Context(), tenant, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	g.Connector.Tools = []connector.Tool{{Name: "DESK_DEMO_REPLY"}, {Name: "DESK_DEMO_GET_ME"}} // what it knows of its app's
	if err := e.s.saveGrant(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	return rigOf(t, e, f, first.ID)
}

func signedOutOwn(t *testing.T) *signedOutRig {
	t.Helper()
	e := newEnv(t)
	e.vendor.Account = "acct_1"
	g := e.connect()
	tok, it, _ := e.s.openToken(t.Context(), g)
	tok.Expiry = time.Now().Add(-time.Second)
	_ = e.s.storeToken(t.Context(), g, tok, &it.Ver)
	e.vendor.SignOut()
	_, _ = e.kiff.Call(t.Context(), "k_taf", "list_charges", map[string]any{})
	return rigOf(t, e, nil, g.ID)
}

func rigOf(t *testing.T, e *env, f *connectorFixture, id string) *signedOutRig {
	t.Helper()
	r := &signedOutRig{t: t, e: e, f: f, path: "/v1/accounts/" + tenant + "/grants/" + id}
	r.was = &Grant{ID: id}
	r.was = r.now()
	if r.was.Status != StatusNeedsReconnect || r.was.Reconnect {
		t.Fatalf("signed out: %s, reconnect %v", r.was.Status, r.was.Reconnect)
	}
	return r
}

func (r *signedOutRig) now() *Grant {
	r.t.Helper()
	g, err := r.e.s.loadGrant(r.t.Context(), tenant, r.was.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return g
}

// at moves planque's clock and p's: a signed request is told apart by its second.
func (r *signedOutRig) at(d time.Duration, p *fakes.Phone) {
	r.e.at(d)
	p.Now = func() time.Time { return time.Now().Add(d) }
}

// yes is Sign in again pressed on p, its page not finished: the answer.
func (r *signedOutRig) yes(d time.Duration, p *fakes.Phone) map[string]any {
	r.t.Helper()
	if r.f != nil {
		r.f.accountStatus = "INITIATED"
	}
	r.at(d, p)
	body := reapprove(r.now())
	if r.f == nil {
		delete(body, "kiff_profile")
	}
	st, out := r.e.do("POST", r.path+"/approve", body, p, "")
	if st != 200 || out["sign_in_url"] == nil || out["status"] != StatusApproved {
		r.t.Fatalf("sign in again: %d %v", st, out)
	}
	return out
}

// page is where the sign-in page of out sends the person back once they're signed in.
func (r *signedOutRig) page(out map[string]any) string {
	if r.f == nil {
		return out["sign_in_url"].(string)
	}
	r.f.accountStatus = "ACTIVE"
	return r.f.callback + "&status=ACTIVE"
}

// finish does the sign-in of out to its end, on p.
func (r *signedOutRig) finish(out map[string]any, p *fakes.Phone) (int, map[string]any) {
	r.t.Helper()
	return r.e.do("POST", r.path+"/confirm", map[string]string{"confirm": r.e.signIn(r.page(out))}, p, "")
}

// open is a sign-in page's way back as a browser meets it.
func open(t *testing.T, e *env, link string) (int, string) {
	t.Helper()
	resp, err := cmp.Or(e.client, http.DefaultClient).Get(link)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// listed holds that every list says the connection is signed out, with its button.
func (r *signedOutRig) listed(when string, newSignIn any) {
	r.t.Helper()
	row := listRow(r.t, r.e, r.was.ID, "")
	if row["new_sign_in"] != newSignIn {
		r.t.Fatalf("%s, the list says of the new sign-in: %v", when, row["new_sign_in"])
	}
	if row["status"] != StatusNeedsReconnect || !strings.HasPrefix(row["status_words"].(string), "Signed out") || health(row)["state"] != HealthSignedOut || action(row, ActionSignInAgain) == nil {
		r.t.Fatalf("%s, the list says: %v, %v, health %v, actions %v", when, row["status"], row["status_words"], health(row), actionIDs(row))
	}
	if r.f != nil && row["reconnect"] != "same" {
		r.t.Fatalf("%s, the list says reconnect %v", when, row["reconnect"])
	}
	if c := connectionOf(r.now()); c.Status != StatusNeedsReconnect {
		r.t.Fatalf("%s, the account's connections say: %s", when, c.Status)
	}
}

// asItWas holds that the connection is signed out as it stood before the new sign-in, and nothing of the new one is left.
func (r *signedOutRig) asItWas(when string) {
	r.t.Helper()
	r.listed(when, nil)
	g := r.now()
	if g.Status != StatusNeedsReconnect || g.Reconnect || g.SignedOutOf != nil || g.ReconnectName != "" || g.FreshFrom != "" || !g.HeldUntil.IsZero() || g.ConfirmHash != "" {
		r.t.Fatalf("%s: %s, reconnect %v, kept %v, name %q, from %q, held until %v", when, g.Status, g.Reconnect, g.SignedOutOf, g.ReconnectName, g.FreshFrom, g.HeldUntil)
	}
	if g.Account != r.was.Account || g.AccountName != r.was.AccountName || len(g.Tools) != len(r.was.Tools) || len(g.Tools) == 0 || g.Digest != r.was.Digest {
		r.t.Fatalf("%s: account %q (was %q), %d tools (were %d), the same request %v", when, g.Account, r.was.Account, len(g.Tools), len(r.was.Tools), g.Digest == r.was.Digest)
	}
	if r.f != nil && (g.Connector.Account != r.was.Connector.Account || g.Connector.AccountName != r.was.Connector.AccountName || len(g.Connector.Tools) != len(r.was.Connector.Tools)) {
		r.t.Fatalf("%s: the provider's side is %q %q, was %q %q", when, g.Connector.Account, g.Connector.AccountName, r.was.Connector.Account, r.was.Connector.AccountName)
	}
	for _, tool := range g.Tools {
		if _, ok := r.e.kiff.Connection(tenant, tool.Name); !ok {
			r.t.Fatalf("%s: %s left KIFF, so the taf's Card covers nothing", when, tool.Name)
		}
	}
}

func (r *signedOutRig) connected(when string, st int, out map[string]any) {
	r.t.Helper()
	g := r.now()
	if st != 200 || out["status"] != StatusConnected || g.Status != StatusConnected || g.Reconnect || g.SignedOutOf != nil || len(g.Tools) != len(r.was.Tools) {
		r.t.Fatalf("%s: %d %v; %s, reconnect %v, %d tools", when, st, out, g.Status, g.Reconnect, len(g.Tools))
	}
	if r.f != nil && len(g.Connector.Tools) != len(r.was.Connector.Tools) {
		r.t.Fatalf("%s: it knows %d of its app's tools, knew %d", when, len(g.Connector.Tools), len(r.was.Connector.Tools))
	}
}

// refused holds that a call through the connection isn't sent, and says it's signed out.
func (r *signedOutRig) refused(when string) {
	r.t.Helper()
	g := r.now()
	tool, args := g.Tools[0].Name, json.RawMessage(`{"planque_op":"op_wait"}`)
	if r.f != nil {
		tool, args = "reply_ticket", json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_wait"}`)
	}
	sent := r.sent()
	permit := r.e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: tool, Sub: "agt_taf", Op: "op_wait", Args: args})
	got := mustJSONString(r.e.s.call(context.Background(), g, tool, args, permit))
	if !strings.Contains(got, `"code":"`+CodeSignedOut+`"`) || r.sent() != sent {
		r.t.Fatalf("%s, a call: %s, sent %d", when, got, r.sent()-sent)
	}
}

func (r *signedOutRig) sent() int {
	if r.f != nil {
		return r.f.executions
	}
	return r.e.vendor.CallCount()
}

// A yes to sign in again connects nothing. Until the new sign-in is confirmed, every list says the connection is signed out and
// offers the button, and no call goes through it; the connection's own answer says how far the sign-in is, for the phone's steps.
// Category: authority
// Attack: a yes whose sign-in page nobody finished, taken for a sign-in
// Refused: a call is refused as signed out, at the yes and once the page is back, until the phone confirms
func TestAYesToSignInAgainIsntASignIn(t *testing.T) {
	eachWay(t, func(t *testing.T, r *signedOutRig) {
		out := r.yes(time.Minute, r.e.phone)
		r.listed("after the yes", StatusApproved)
		r.refused("after the yes")
		if _, own := r.e.do("GET", r.path, nil, nil, "k_setup"); own["status"] != StatusApproved {
			t.Fatalf("the connection's own answer: %v", own["status"])
		}
		code := r.e.signIn(r.page(out))
		r.listed("before the confirm", StatusSignedIn)
		r.refused("before the confirm")
		if _, own := r.e.do("GET", r.path, nil, nil, "k_setup"); own["status"] != StatusSignedIn {
			t.Fatalf("the connection's own answer: %v", own["status"])
		}
		st, done := r.e.do("POST", r.path+"/confirm", map[string]string{"confirm": code}, r.e.phone, "")
		r.connected("confirmed", st, done)
		if row := listRow(t, r.e, r.was.ID, ""); row["status"] != StatusConnected {
			t.Fatalf("the list says %v", row["status"])
		}
	})
}

// A sign-in page that's closed, or signed in to and never confirmed, ends with its hour: the connection is signed out as it was,
// never failed, and the button works again.
func TestASignInAgainNeverFinishedGoesBackToSignedOut(t *testing.T) {
	for _, back := range []bool{false, true} {
		t.Run(map[bool]string{false: "the page closed", true: "signed in, never confirmed"}[back], func(t *testing.T) {
			eachWay(t, func(t *testing.T, r *signedOutRig) {
				out := r.yes(time.Minute, r.e.phone)
				if back {
					_ = r.e.signIn(r.page(out))
				}
				r.e.at(signInTTL - time.Minute)
				if _, err := r.e.s.Sweep(t.Context()); err != nil {
					t.Fatal(err)
				}
				if g := r.now(); !g.signingInAgain() {
					t.Fatalf("inside its hour: %s", g.Status)
				}
				r.e.at(signInTTL + 3*time.Minute)
				if _, err := r.e.s.Sweep(t.Context()); err != nil {
					t.Fatal(err)
				}
				r.at(signInTTL+3*time.Minute, r.e.phone)
				r.asItWas("after its hour")
				if r.f != nil && !slices.Equal(r.f.revoked, []string{"account_demo_2"}) {
					t.Fatalf("given back at the provider: %v", r.f.revoked)
				}
				st, done := r.finish(r.yes(signInTTL+4*time.Minute, r.e.phone), r.e.phone)
				r.connected("pressed again after the hour", st, done)
			})
		})
	}
}

// A sign-in to another account of the same app connects nothing, however often it's tried: the connection keeps the account its
// tools and Card were approved for.
// Category: authority
// Attack: the same other account signed in to twice in a row, the second held to the first one's name
// Refused: each is refused, and the connection stays signed out of its own account
func TestAnotherAccountTwiceInARowConnectsNothing(t *testing.T) {
	eachWay(t, func(t *testing.T, r *signedOutRig) {
		for i := range 3 {
			out := r.yes(time.Duration(i+1)*time.Minute, r.e.phone)
			if r.f == nil {
				r.e.vendor.Account = "acct_2"
				if st, page := open(t, r.e, r.page(out)); st != 409 || !strings.Contains(page, "for another account") {
					t.Fatalf("another account, time %d: %d %s", i+1, st, page)
				}
			} else {
				r.f.accountName = "Another Shop"
				if st, done := r.finish(out, r.e.phone); st != 409 || !strings.Contains(mustJSONString(done), "another account") {
					t.Fatalf("another account, time %d: %d %v", i+1, st, done)
				}
			}
			r.asItWas("another account refused")
		}
		if r.f == nil {
			r.e.vendor.Account = "acct_1"
		} else {
			r.f.accountName = ""
		}
		st, done := r.finish(r.yes(5*time.Minute, r.e.phone), r.e.phone)
		r.connected("its own account", st, done)
	})
}

// After a cancel too, the connection knows whose it is.
// Category: authority
// Attack: a sign-in again cancelled first, so that nothing is left to hold the next one to
// Refused: the next one on another account is refused
func TestACancelledSignInAgainKeepsItsAccount(t *testing.T) {
	eachWay(t, func(t *testing.T, r *signedOutRig) {
		for i, back := range []bool{false, true} {
			out := r.yes(time.Duration(2*i+1)*time.Minute, r.e.phone)
			if back {
				_ = r.e.signIn(r.page(out))
			}
			r.at(time.Duration(2*i+2)*time.Minute, r.e.phone)
			if st, out := r.e.do("POST", r.path+"/sign-in/cancel", nil, r.e.phone, ""); st != 200 || out["status"] != StatusNeedsReconnect {
				t.Fatalf("cancel: %d %v", st, out)
			}
			r.asItWas("cancelled")
		}
		if r.f != nil {
			r.f.accountName = "Another Shop"
			if st, done := r.finish(r.yes(6*time.Minute, r.e.phone), r.e.phone); st != 409 {
				t.Fatalf("another account after a cancel: %d %v", st, done)
			}
			r.asItWas("another account refused")
			r.f.accountName = ""
		}
		st, done := r.finish(r.yes(7*time.Minute, r.e.phone), r.e.phone)
		r.connected("after the cancels", st, done)
	})
}

// Sign in again pressed a second time while a page is still open works: from the same phone and from another. Only one of the
// sign-ins connects, and it's the last one asked for.
// Category: authority
// Attack: two devices with a sign-in each on one connection, the first one's finished after the second's yes
// Refused: the first link connects nothing, and the first phone confirms nothing
func TestASecondPressOfSignInAgain(t *testing.T) {
	t.Run("from the same phone", func(t *testing.T) {
		eachWay(t, func(t *testing.T, r *signedOutRig) {
			_ = r.yes(time.Minute, r.e.phone)
			st, done := r.finish(r.yes(2*time.Minute, r.e.phone), r.e.phone)
			r.connected("the second press", st, done)
		})
	})
	t.Run("from another phone", func(t *testing.T) {
		eachWay(t, func(t *testing.T, r *signedOutRig) {
			ipad := r.e.device("dev_ipad")
			out := r.yes(time.Minute, r.e.phone)
			first := r.page(out)
			second := r.yes(2*time.Minute, ipad)
			if st, page := open(t, r.e, first); st == 200 {
				t.Fatalf("the first phone's link after the second's yes: %d %s", st, page)
			}
			if g := r.now(); g.Status != StatusApproved || !g.Approval.SameSigner(Approval{DeviceID: "dev_ipad", DeviceKey: g.Approval.DeviceKey, Subject: g.Approval.Subject}) {
				t.Fatalf("whose sign-in it is: %s %+v", g.Status, g.Approval)
			}
			code := r.e.signIn(r.page(second))
			r.at(3*time.Minute, r.e.phone)
			if st, out := r.e.do("POST", r.path+"/confirm", map[string]string{"confirm": code}, r.e.phone, ""); st != 403 {
				t.Fatalf("the first phone confirms the second's: %d %v", st, out)
			}
			st, done := r.e.do("POST", r.path+"/confirm", map[string]string{"confirm": code}, ipad, "")
			r.connected("the second phone", st, done)
		})
	})
}

// What ends a connection wins over a sign-in on its way: the page finished after it connects nothing.
// Category: authority
// Attack: a sign-in begun before a Disconnect or a deleted account's halt, finished after it
// Refused: its page comes back to nothing, and the connection stays ended or signed out
func TestADisconnectOrAHaltWinsOverASignInAgain(t *testing.T) {
	t.Run("a disconnect", func(t *testing.T) {
		eachWay(t, func(t *testing.T, r *signedOutRig) {
			out := r.yes(time.Minute, r.e.phone)
			if st, gone := r.e.do("DELETE", r.path, nil, r.e.phone, ""); st != 200 || gone["status"] != StatusDisconnected {
				t.Fatalf("disconnect: %d %v", st, gone)
			}
			if st, page := open(t, r.e, r.page(out)); st == 200 {
				t.Fatalf("the page after a disconnect: %d %s", st, page)
			}
			r.e.at(signInTTL + 3*time.Minute)
			if _, err := r.e.s.Sweep(t.Context()); err != nil {
				t.Fatal(err)
			}
			if g := r.now(); g.Status != StatusDisconnected {
				t.Fatalf("after a disconnect: %s", g.Status)
			}
		})
	})
	t.Run("the account deleted", func(t *testing.T) {
		eachWay(t, func(t *testing.T, r *signedOutRig) {
			out := r.yes(time.Minute, r.e.phone)
			r.e.kiff.SetDeletionState(tenant, kiff.DeletionState{State: "deleted_pending"})
			if st, halted := r.e.signedStep(permit.StepHalt); st != 200 {
				t.Fatalf("halt: %d %v", st, halted)
			}
			g := r.now()
			if !haltedForDeletion(g) || g.Reconnect || g.SignedOutOf != nil {
				t.Fatalf("after the halt: %s %q, reconnect %v", g.Status, g.SignedOutCause, g.Reconnect)
			}
			if r.f != nil && g.Connector.AccountName != r.was.Connector.AccountName {
				t.Fatalf("after the halt its account is %q, was %q", g.Connector.AccountName, r.was.Connector.AccountName)
			}
			if st, page := open(t, r.e, r.page(out)); st == 200 {
				t.Fatalf("the page after a halt: %d %s", st, page)
			}
		})
	})
}

// A vendor that takes no code back leaves a signed-out connection signed out; a first sign-in still fails.
func TestACodeRefusedLeavesASignedOutConnectionAsItWas(t *testing.T) {
	bad := func(t *testing.T, e *env, out map[string]any) {
		u, err := url.Parse(out["sign_in_url"].(string))
		if err != nil {
			t.Fatal(err)
		}
		back := url.Values{"state": {u.Query().Get("state")}, "code": {"not_a_code"}}
		if st, page := open(t, e, e.s.redirect()+"?"+back.Encode()); st != 502 {
			t.Fatalf("a refused code: %d %s", st, page)
		}
	}
	r := signedOutOwn(t)
	bad(t, r.e, r.yes(time.Minute, r.e.phone))
	r.asItWas("a refused code")
	e := newEnv(t)
	e.enrol()
	id, digest := e.request()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, e.phone, "")
	if st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	bad(t, e, out)
	if g, _ := e.s.loadGrant(t.Context(), tenant, id); g.Status != StatusFailed {
		t.Fatalf("a first sign-in whose code was refused: %s", g.Status)
	}
}

// A sign-in again that was begun before planque kept what it replaces ends the same way.
func TestASignInAgainBegunBeforeItsEndWasKept(t *testing.T) {
	eachWay(t, func(t *testing.T, r *signedOutRig) {
		_ = r.yes(time.Minute, r.e.phone)
		g := r.now()
		g.SignedOutOf = nil
		if r.f == nil {
			g.HeldUntil = time.Time{}
		}
		if err := r.e.s.saveGrant(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		r.listed("under way", StatusApproved)
		r.at(signInTTL+3*time.Minute, r.e.phone)
		if _, err := r.e.s.expire(t.Context(), r.now()); err != nil {
			t.Fatal(err)
		}
		g = r.now()
		if g.Status != StatusNeedsReconnect || g.Reconnect || r.f != nil && (g.Connector.Account != r.was.Connector.Account || g.Connector.AccountName != r.was.Connector.AccountName) {
			t.Fatalf("after its hour: %s, reconnect %v, %+v", g.Status, g.Reconnect, g.Connector)
		}
		st, done := r.finish(r.yes(signInTTL+4*time.Minute, r.e.phone), r.e.phone)
		if st != 200 || done["status"] != StatusConnected {
			t.Fatalf("pressed again: %d %v", st, done)
		}
	})
}

// An app's events that a taf listens for stay asked for while its connection signs in again: an unfinished page ends none. A
// Disconnect meanwhile ends them, though they're of the account that's signed out and not of the new sign-in's.
func TestTheEventsOfAConnectionThatSignsInAgain(t *testing.T) {
	listening := func(t *testing.T) (*signedOutRig, func() bool) {
		r := signedOutManaged(t)
		g := r.now()
		rec := triggerRecord{Tenant: tenant, Grant: g.ID, Provider: g.Request.Connector.Provider, Account: g.Connector.Account, User: g.Connector.User, ID: "trg_1", Active: true}
		if err := putDoc(t.Context(), r.e.s.KV, store.Item{PK: triggerPK(rec.Provider, rec.ID), SK: "-", Ver: 1}, rec, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		g.TriggerIDs = []string{rec.ID}
		if err := r.e.s.saveGrant(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		_ = r.yes(time.Minute, r.e.phone)
		return r, func() bool {
			var now triggerRecord
			if _, err := getDoc(t.Context(), r.e.s.KV, triggerPK(rec.Provider, rec.ID), "-", &now); err != nil {
				t.Fatal(err)
			}
			return now.Active
		}
	}
	t.Run("the page never finished", func(t *testing.T) {
		r, active := listening(t)
		r.e.at(signInTTL + 3*time.Minute)
		if _, err := r.e.s.Sweep(t.Context()); err != nil {
			t.Fatal(err)
		}
		if g := r.now(); g.Status != StatusNeedsReconnect || g.signingInAgain() || !slices.Equal(g.TriggerIDs, []string{"trg_1"}) || !active() || len(r.f.triggersEnded) > 0 {
			t.Fatalf("after its hour: %s, events %v, still sent %v", g.Status, g.TriggerIDs, active())
		}
	})
	t.Run("a disconnect meanwhile", func(t *testing.T) {
		r, active := listening(t)
		if st, gone := r.e.do("DELETE", r.path, nil, r.e.phone, ""); st != 200 || gone["status"] != StatusDisconnected {
			t.Fatalf("disconnect: %d %v", st, gone)
		}
		if active() || !slices.Equal(r.f.triggersEnded, []string{"trg_1"}) {
			t.Fatalf("the events of a disconnected connection: still sent on %v, ended at the provider %v", active(), r.f.triggersEnded)
		}
	})
}
