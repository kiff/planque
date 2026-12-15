package awsapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Invoke posts the payload, signed for Lambda, to the function's own path,
// and a function's failure is an error.
func TestInvokeCallsTheFunctionAndReadsItsFailure(t *testing.T) {
	var path, auth, body string
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		if fail {
			w.Header().Set("X-Amz-Function-Error", "Unhandled")
			_, _ = w.Write([]byte(`{"errorMessage":"no"}`))
			return
		}
		_, _ = w.Write([]byte(`{"count":3}`))
	}))
	defer srv.Close()
	v := &Invoker{Function: "planque-browser-setter", Region: "eu-west-1", Endpoint: srv.URL,
		Creds: func() (Credentials, error) { return Credentials{AccessKey: "AK", SecretKey: "SK"}, nil }}
	out, err := v.Invoke(context.Background(), []byte(`{"count":3}`))
	if err != nil || string(out) != `{"count":3}` {
		t.Fatalf("%s, %v", out, err)
	}
	if path != "/2015-03-31/functions/planque-browser-setter/invocations" || body != `{"count":3}` ||
		!strings.Contains(auth, "/eu-west-1/lambda/aws4_request") {
		t.Fatalf("path %s, body %s, auth %s", path, body, auth)
	}
	fail = true
	if _, err := v.Invoke(context.Background(), []byte(`{"count":3}`)); err == nil {
		t.Fatal("a failed function read as an answer")
	}
}
