package oauth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// A refresh the vendor refuses is ErrInvalidGrant, and keeps what the vendor said of it, so a log can tell an end by time
// from one by another sign-in; never a token or an id it names.
//
// Category: privacy
// Attack: a vendor's description that names the refused token, written into planque's log
// Refused: each word that looks like a token or an id is "[…]", and the description is cut to plain words
func TestARefusedRefreshSaysWhyInPlainWords(t *testing.T) {
	for name, c := range map[string]struct{ body, why string }{
		"an end by time": {`{"error":"invalid_grant","error_description":"Refresh token expired after 14 days"}`, "Refresh token expired after 14 days"},
		"it names the token": {`{"error":"invalid_grant","error_description":"The refresh token rt_8Fq2m9ZkXp4 is no longer valid"}`,
			"The refresh token […] is no longer valid"},
		"a long one":   {`{"error":"invalid_grant","error_description":"Grant aBcDeFgHiJkLmNoPqRsTuVwXyZ was revoked"}`, "Grant […] was revoked"},
		"a line break": {`{"error":"invalid_grant","error_description":"used\nonce"}`, "used once"},
		"nothing said": {`{"error":"invalid_grant"}`, ""},
	} {
		cl := &Client{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 400, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(c.body))}, nil
		})}}
		_, err := cl.Refresh(context.Background(), Metadata{Token: "https://auth.example/token"}, "c", "rt_8Fq2m9ZkXp4")
		var refused *GrantRefused
		if !errors.Is(err, ErrInvalidGrant) || !errors.As(err, &refused) || refused.Why != c.why {
			t.Errorf("%s: %v, want invalid_grant saying %q", name, err, c.why)
		}
		if strings.Contains(err.Error(), "rt_8Fq2m9ZkXp4") {
			t.Errorf("%s: the refused token stands in the error: %v", name, err)
		}
	}
	long := `{"error":"invalid_grant","error_description":"` + strings.Repeat("words ", 60) + `"}`
	cl := &Client{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 400, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(long))}, nil
	})}}
	_, err := cl.Refresh(context.Background(), Metadata{Token: "https://auth.example/token"}, "c", "r")
	var refused *GrantRefused
	if !errors.As(err, &refused) || len([]rune(refused.Why)) > 160 {
		t.Errorf("a long description: %v", err)
	}
}
