package awsapi

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

// Sixteen reads side by side leave their connections open for the next sixteen, by a client that's given none of its own.
func TestCallsSideBySideKeepTheirConnections(t *testing.T) {
	var opened atomic.Int32
	var under sync.WaitGroup
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		under.Done()
		under.Wait() // each answered once all sixteen are there, so each has a connection of its own
		_, _ = w.Write([]byte("{}"))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			opened.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()
	c := &Client{Service: "dynamodb", Region: "eu-west-1", Target: "T", JSONType: "application/json", Endpoint: srv.URL + "/",
		Creds: func() (Credentials, error) { return Credentials{AccessKey: "AKID", SecretKey: "secret"}, nil }}
	for round := range 3 {
		under.Add(16)
		var calls sync.WaitGroup
		for range 16 {
			calls.Go(func() {
				if err := c.Do(context.Background(), "GetItem", struct{}{}, &struct{}{}); err != nil {
					t.Error(err)
				}
			})
		}
		calls.Wait()
		if n := opened.Load(); n != 16 {
			t.Fatalf("round %d: %d connections opened for sixteen calls at a time", round+1, n)
		}
	}
}
