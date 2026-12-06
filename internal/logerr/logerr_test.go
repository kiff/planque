package logerr

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// What an error can carry that a log must not is masked; the rest of its
// text, which says what went wrong, stays.
func TestTextMasksWhatALogMustNotCarry(t *testing.T) {
	for _, c := range []struct {
		err        error
		gone, kept []string
	}{
		{fmt.Errorf("refresh: %w", errors.New(`Post "https://auth.example/oauth/token?code=abc123def456&client_secret=s3cr3tvalue99": dial tcp: i/o timeout`)),
			[]string{"abc123def456", "s3cr3tvalue99"}, []string{"refresh: Post", "auth.example/oauth/token", "i/o timeout"}},
		{errors.New(`wsapi POST: 401 {"error":"invalid token","token":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcDEF123"}`),
			[]string{"eyJhbGciOiJIUzI1NiJ9"}, []string{"wsapi POST: 401", "invalid token"}},
		{errors.New("Authorization: Bearer abcdefghijklmnopqrstuvwx1234 rejected"),
			[]string{"abcdefghijklmnopqrstuvwx1234"}, []string{"rejected"}},
		{errors.New("vendor said: key sk_live_51HxYzAbCdEfGhIjKlMn is revoked"),
			[]string{"sk_live_51HxYzAbCdEfGhIjKlMn"}, []string{"is revoked"}},
		{errors.New("issuing: Stripe answered 402: Your card 4242 4242 4242 4242 was declined"),
			[]string{"4242 4242 4242 4242"}, []string{"Stripe answered 402", "was declined"}},
		{errors.New("no account for jane.doe@mail.example"),
			[]string{"jane.doe@mail.example"}, []string{"no account for [email]"}},
		{errors.New("grant grt_01HXYZ7Q8R9S at 2026-12-06T02:41:00Z: ConditionalCheckFailedException"),
			nil, []string{"grant grt_01HXYZ7Q8R9S at 2026-12-06T02:41:00Z: ConditionalCheckFailedException"}},
	} {
		got := Text(c.err)
		for _, s := range c.gone {
			if strings.Contains(got, s) {
				t.Errorf("%q kept %q", got, s)
			}
		}
		for _, s := range c.kept {
			if !strings.Contains(got, s) {
				t.Errorf("%q lost %q", got, s)
			}
		}
	}
	if Text(nil) != "" {
		t.Errorf("a nil error: %q", Text(nil))
	}
	if a := Err(errors.New("password=hunter2 refused")); a.Key != "err" || strings.Contains(a.Value.String(), "hunter2") {
		t.Errorf("Err: %v", a)
	}
	if a := Attr("error", errors.New("x")); a.Key != "error" || a.Value.String() != "x" {
		t.Errorf("Attr: %v", a)
	}
}
