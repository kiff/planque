package oauth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// A revocation is done when the vendor answers 200, or when it answers 400
// invalid_token or invalid_grant: the token was already revoked or had
// expired, so it no longer works, and asking again would never succeed.
// Every other answer is a failure, tried again by the caller.
func TestARevocationTheVendorSaysIsAlreadyDoneIsDone(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		want   error // nil, ErrAlreadyRevoked, or errOther for any other error
	}{
		"revoked":                  {200, ``, nil},
		"invalid_token":            {400, `{"error":"invalid_token"}`, ErrAlreadyRevoked},
		"invalid_grant":            {400, `{"error":"invalid_grant","error_description":"Token expired or revoked"}`, ErrAlreadyRevoked},
		"another 400":              {400, `{"error":"invalid_request"}`, errOther},
		"a 400 with no JSON":       {400, `Bad Request`, errOther},
		"invalid_token, not a 400": {401, `{"error":"invalid_token"}`, errOther},
		"down":                     {503, ``, errOther},
	} {
		cl := &Client{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: c.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(c.body))}, nil
		})}}
		err := cl.Revoke(context.Background(), Metadata{Revocation: "https://auth.example/revoke"}, "c", "t", "refresh_token")
		switch {
		case c.want == nil && err != nil:
			t.Errorf("%s: %v, want done", name, err)
		case c.want == ErrAlreadyRevoked && !errors.Is(err, ErrAlreadyRevoked):
			t.Errorf("%s: %v, want already revoked", name, err)
		case c.want == errOther && (err == nil || errors.Is(err, ErrAlreadyRevoked)):
			t.Errorf("%s: %v, want a failure to try again", name, err)
		}
	}
}

var errOther = errors.New("any other error")
