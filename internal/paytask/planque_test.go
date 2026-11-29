package paytask

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/payjob"
)

// The task's calls to planque are SigV4-signed for the lambda service, and a
// refusal (410, 403) is an error, never an empty assignment.
func TestPlanqueClaimAndReport(t *testing.T) {
	claimStatus := http.StatusOK
	var reported payjob.PayResult
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") || !strings.Contains(auth, "/eu-west-1/lambda/aws4_request") || r.Header.Get("X-Amz-Security-Token") != "session" {
			t.Errorf("not signed for lambda: %q", auth)
		}
		switch r.URL.Path {
		case "/thune/pay/claim":
			if claimStatus != http.StatusOK {
				w.WriteHeader(claimStatus)
				return
			}
			_, _ = w.Write([]byte(`{"assignment":{"id":"a1","card_id":"ic_1","lease":{"case":"pc_1","amount":250}},"token":"tok"}`))
		case "/thune/pay/report":
			var in struct {
				Token  string           `json:"token"`
				Result payjob.PayResult `json:"result"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Token != "tok" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			reported = in.Result
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	p := &Planque{URL: srv.URL, Region: "eu-west-1", HTTP: srv.Client(), Now: func() time.Time { return time.Unix(1_800_000_000, 0) },
		Creds: func(context.Context) (awsapi.Credentials, error) {
			return awsapi.Credentials{AccessKey: "AKIA", SecretKey: "secret", SessionToken: "session"}, nil
		}}
	ctx := context.Background()
	a, tok, err := p.Claim(ctx, "a1")
	if err != nil || tok != "tok" || a.CardID != "ic_1" || a.Lease.Amount != 250 {
		t.Fatalf("claim: %+v, %q, %v", a, tok, err)
	}
	if err := p.Report(ctx, "a1", "tok", payjob.PayResult{Outcome: "ordered", Last4: "1234"}); err != nil || reported.Outcome != "ordered" {
		t.Fatalf("report: %v, %+v", err, reported)
	}
	if err := p.Report(ctx, "a1", "wrong", payjob.PayResult{Outcome: "ordered"}); err == nil {
		t.Error("a refused report wasn't an error")
	}
	claimStatus = http.StatusGone
	if _, _, err := p.Claim(ctx, "a1"); err == nil {
		t.Error("a 410 claim wasn't an error")
	}
}
