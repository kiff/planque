package awsapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Invoker invokes one Lambda function directly (RequestResponse) and reads
// its answer: planque's way to ask the browser pool's setter.
type Invoker struct {
	Function string // the function's name or ARN
	Region   string
	Creds    func() (Credentials, error)
	HTTP     *http.Client
	Endpoint string // optional override, for tests
}

// Invoke sends payload and returns the function's answer. A function that
// failed (X-Amz-Function-Error) is an error, with its message.
func (v *Invoker) Invoke(ctx context.Context, payload []byte) ([]byte, error) {
	if v.Function == "" {
		return nil, errors.New("awsapi: no function to invoke")
	}
	endpoint := v.Endpoint
	if endpoint == "" {
		endpoint = "https://lambda." + v.Region + ".amazonaws.com"
	}
	u := endpoint + "/2015-03-31/functions/" + url.PathEscape(v.Function) + "/invocations"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Amz-Invocation-Type", "RequestResponse")
	creds, err := v.Creds()
	if err != nil {
		return nil, err
	}
	Sign(req, payload, creds, "lambda", v.Region, time.Now())
	hc := v.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &Error{Status: resp.StatusCode, Type: "Invoke", Message: string(b)}
	}
	if fe := resp.Header.Get("X-Amz-Function-Error"); fe != "" {
		return nil, fmt.Errorf("awsapi: %s failed (%s): %s", v.Function, fe, b)
	}
	return b, nil
}
