package paytask

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/payjob"
)

// containerCredentialsHost is ECS's task-role credentials endpoint. The
// task's browser never reaches it: the pay proxy refuses link-local
// addresses.
const containerCredentialsHost = "http://169.254.170.2"

// TaskCredentials reads the task role's credentials from ECS
// (AWS_CONTAINER_CREDENTIALS_RELATIVE_URI), as every AWS SDK does.
func TaskCredentials(ctx context.Context, hc *http.Client) (awsapi.Credentials, error) {
	rel := os.Getenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI")
	if rel == "" || !strings.HasPrefix(rel, "/") {
		return awsapi.Credentials{}, errors.New("no task role: AWS_CONTAINER_CREDENTIALS_RELATIVE_URI isn't set")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, containerCredentialsHost+rel, nil)
	if err != nil {
		return awsapi.Credentials{}, err
	}
	res, err := hc.Do(req)
	if err != nil {
		return awsapi.Credentials{}, errors.New("the task role's credentials couldn't be read")
	}
	defer res.Body.Close()
	var c struct {
		AccessKeyID     string `json:"AccessKeyId"`
		SecretAccessKey string `json:"SecretAccessKey"`
		Token           string `json:"Token"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&c) != nil || c.AccessKeyID == "" || c.SecretAccessKey == "" {
		return awsapi.Credentials{}, errors.New("the task role's credentials couldn't be read")
	}
	return awsapi.Credentials{AccessKey: c.AccessKeyID, SecretKey: c.SecretAccessKey, SessionToken: c.Token}, nil
}

// Planque is planque's two pay routes, on its AWS_IAM function URL, signed
// with the task role.
type Planque struct {
	URL    string // https://<id>.lambda-url.<region>.on.aws, planque's IAM URL
	Region string
	Creds  func(ctx context.Context) (awsapi.Credentials, error)
	HTTP   *http.Client
	Now    func() time.Time
}

func (p *Planque) post(ctx context.Context, path string, in, out any) (int, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	creds, err := p.Creds(ctx)
	if err != nil {
		return 0, err
	}
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	awsapi.Sign(req, body, creds, "lambda", p.Region, now())
	res, err := p.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("planque couldn't be reached: %w", err)
	}
	defer res.Body.Close()
	if out != nil && res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(out); err != nil {
			return res.StatusCode, errors.New("planque's answer couldn't be read")
		}
	}
	return res.StatusCode, nil
}

// Claim fetches the assignment and its report token, once.
func (p *Planque) Claim(ctx context.Context, assignment string) (payjob.Assignment, string, error) {
	var out struct {
		Assignment payjob.Assignment `json:"assignment"`
		Token      string            `json:"token"`
	}
	status, err := p.post(ctx, "/thune/pay/claim", map[string]string{"assignment": assignment}, &out)
	if err != nil {
		return payjob.Assignment{}, "", err
	}
	if status != http.StatusOK || out.Token == "" {
		return payjob.Assignment{}, "", fmt.Errorf("planque refused the claim (%d)", status)
	}
	return out.Assignment, out.Token, nil
}

// Report sends the result back, once.
func (p *Planque) Report(ctx context.Context, assignment, token string, r payjob.PayResult) error {
	status, err := p.post(ctx, "/thune/pay/report", map[string]any{"assignment": assignment, "token": token, "result": r}, nil)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return fmt.Errorf("planque refused the report (%d)", status)
	}
	return nil
}

// Sites is the pay proxy's call: the sites planque gives one pay task
// (ECS's task id) for its assignment. A 410 is no sites: not claimed by
// that task, reported, or past its life.
func (p *Planque) Sites(ctx context.Context, assignment, task string) ([]string, error) {
	var out struct {
		Hosts []string `json:"hosts"`
	}
	status, err := p.post(ctx, "/thune/pay/sites", map[string]string{"assignment": assignment, "task": task}, &out)
	if err != nil {
		return nil, err
	}
	if status == http.StatusGone {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("planque refused the sites (%d)", status)
	}
	return out.Hosts, nil
}
