package planque

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Every request is logged once, by its route pattern, and a grant's every
// step is logged, so a vendor authorization is never invisible in planque's
// log (a Stripe sign-in finished with nothing logged between "grant
// requested" and the refused confirms). Nothing secret is in a line: not the
// sign-in link's state, the vendor's code, the confirm code, or a token.
func TestASignInIsLoggedStepByStepWithNoSecretInAnyLine(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	id, digest := e.request()

	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, e.phone, "")
	if st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	link := out["sign_in_url"].(string)
	lu, _ := url.Parse(link)
	state := lu.Query().Get("state")
	// The browser's way back to planque carries the vendor's code.
	var code string
	client := &http.Client{CheckRedirect: func(r *http.Request, _ []*http.Request) error {
		if r.URL.Path == "/oauth/callback" {
			code = r.URL.Query().Get("code")
		}
		return nil
	}}
	resp, err := client.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	confirm := e.app.code()
	if state == "" || code == "" || confirm == "" {
		t.Fatalf("the sign-in's values: state %q code %q confirm %q", state, code, confirm)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/confirm", map[string]string{"confirm": confirm}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("confirm: %d %v", st, out)
	}
	// The same link again: refused, and logged as such.
	if resp, err := http.Get(e.url + "/oauth/callback?state=" + state + "&code=" + code); err == nil {
		io.Copy(io.Discard, resp.Body) // to its end: the request is logged once it's answered whole
		resp.Body.Close()
	}

	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) != nil {
			t.Fatalf("not a JSON line: %s", l)
		}
		lines = append(lines, m)
	}
	has := func(want map[string]any) bool {
		for _, m := range lines {
			ok := true
			for k, v := range want {
				if m[k] != v {
					ok = false
					break
				}
			}
			if ok {
				return true
			}
		}
		return false
	}
	for _, want := range []map[string]any{
		{"msg": "grant step", "grant": id, "from": StatusPending, "to": StatusApproved},
		{"msg": "grant step", "grant": id, "from": StatusApproved, "to": StatusSignedIn},
		{"msg": "grant step", "grant": id, "from": StatusSignedIn, "to": StatusConnected},
		{"msg": "request", "method": "POST", "route": "POST /v1/accounts/{tenant}/grants/{id}/approve", "status": float64(200), "grant": id},
		{"msg": "request", "method": "GET", "route": "GET /oauth/callback", "status": float64(200)},
		{"msg": "request", "method": "POST", "route": "POST /v1/accounts/{tenant}/grants/{id}/confirm", "status": float64(200), "grant": id},
		{"msg": "sign-in callback refused", "reason": "link_spent_or_unknown"},
	} {
		if !has(want) {
			t.Errorf("no line %v in:\n%s", want, logs.String())
		}
	}
	tokenish := regexp.MustCompile(`(access|refresh)_[0-9a-f]{24}`)
	for _, secret := range []string{state, code, confirm} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("a sign-in value is in the log: %s", logs.String())
		}
	}
	if m := tokenish.FindString(logs.String()); m != "" {
		t.Errorf("a vendor token is in the log")
	}
}

// A request's line names its route, never its path's values beyond the grant
// id, nor its query.
func TestTheRequestLineIsTheRouteNotThePath(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	g := e.connect()
	logs.Reset()
	e.do("GET", "/v1/accounts/"+tenant+"/grants/"+g.ID+"?canary=c4n4ry-q", nil, nil, "k_connector")
	e.do("GET", "/no/such/route/c4n4ry-p", nil, nil, "")
	s := logs.String()
	if strings.Contains(s, "c4n4ry") || strings.Contains(s, tenant) {
		t.Errorf("a path or query value is in the log:\n%s", s)
	}
	if !strings.Contains(s, `"route":"GET /v1/accounts/{tenant}/grants/{id}"`) || !strings.Contains(s, `"grant":"`+g.ID+`"`) ||
		!strings.Contains(s, `"route":"(none)","status":404`) {
		t.Errorf("the request lines:\n%s", s)
	}
}
