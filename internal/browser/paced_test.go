package browser

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The worker's pause crosses as a PacedError with its seconds; any other
// error stays its text.
func TestTheWorkersPauseCrossesAsPaced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.URL.Query().Get("x") == "1" {
			_, _ = w.Write([]byte(`{"error":"no such session"}`))
			return
		}
		_, _ = w.Write([]byte(`{"error":"the page couldn't be opened yet","retry_after":12}`))
	}))
	t.Cleanup(srv.Close)
	c := &Client{URL: srv.URL}
	var paced *PacedError
	if err := c.do(context.Background(), "POST", "/open", nil, nil); !errors.As(err, &paced) || paced.RetryAfter != 12 {
		t.Fatalf("the pause: %v", err)
	}
	if err := c.do(context.Background(), "POST", "/open?x=1", nil, nil); errors.As(err, &paced) || err == nil || err.Error() != "no such session" {
		t.Fatalf("another error: %v", err)
	}
}
