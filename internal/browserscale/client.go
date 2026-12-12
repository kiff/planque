package browserscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kiff/planque/internal/awsapi"
)

// Client is planque's way to the setter: its AWS_IAM function URL, each
// request signed with planque's own role, the only principal it lets in.
type Client struct {
	URL    string // https://<id>.lambda-url.<region>.on.aws
	Region string
	Creds  func() (awsapi.Credentials, error)
	HTTP   *http.Client
	Now    func() time.Time
}

// Count asks for n tasks: the setter answers the count it set, between its
// own minimum and maximum.
func (c *Client) Count(ctx context.Context, n int) (int, error) {
	var out struct {
		Set int `json:"set"`
	}
	if err := c.post(ctx, "/v1/count", map[string]int{"count": n}, &out); err != nil {
		return 0, err
	}
	return out.Set, nil
}

// Protect asks the setter to keep the task at addr from scale-in while its
// session runs. ErrNoSession when the setter finds no live record for it.
func (c *Client) Protect(ctx context.Context, addr string) error {
	return c.post(ctx, "/v1/protect", map[string]string{"task": addr}, nil)
}

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	creds, err := c.Creds()
	if err != nil {
		return err
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	awsapi.Sign(req, body, creds, "lambda", c.Region, now())
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("the browser's task setter couldn't be reached: %w", err)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusConflict:
		return ErrNoSession
	case res.StatusCode != http.StatusOK:
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("the browser's task setter answered %d: %s", res.StatusCode, strings.TrimSpace(string(msg)))
	case out != nil:
		if json.NewDecoder(io.LimitReader(res.Body, 4<<10)).Decode(out) != nil {
			return errors.New("the browser's task setter's answer couldn't be read")
		}
	}
	return nil
}
