// Package rest is how planque reaches a vendor's REST API for an API-key
// grant (kiff/planque#64): it fetches the vendor's OpenAPI description once,
// and makes each call the relay builds. Redirects are never followed: a call
// goes to the grant's server and nowhere else.
package rest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kiff/planque/internal/openapi"
)

type secretHeaderKey struct{}

// SecretHeader is one header whose value is a credential: it goes to Host alone, and CallAs refuses it for
// any other host. It rides the call's context so no call site's signature carries a secret.
type SecretHeader struct{ Name, Value, Host string }

// WithSecretHeader returns ctx carrying h for CallAs.
func WithSecretHeader(ctx context.Context, h SecretHeader) context.Context {
	return context.WithValue(ctx, secretHeaderKey{}, h)
}

// MaxAnswer is how much of a vendor's answer a call reads: more than leaves
// planque, so what leaves can end at a whole record and keep what the app says
// after its list.
const MaxAnswer = 4 << 20

// Client reaches vendors' REST APIs.
type Client struct {
	// HTTP reaches vendors: in production, only at public addresses.
	HTTP *http.Client
	// AllowHTTP lets tests use a plain-http fake vendor.
	AllowHTTP bool
}

func (c *Client) http() *http.Client {
	base := c.HTTP
	if base == nil {
		base = &http.Client{Timeout: 30 * time.Second}
	}
	cp := *base
	// A redirect is the vendor's answer, never followed: the key goes to the
	// grant's server only.
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

// CheckURL refuses a URL planque won't reach: https only (http in tests),
// with a host, and no user info. The host is plain letters: the HTTP client
// reads letters of other alphabets as plain ones before it connects (a wide
// "a", an ideographic full stop), so one written so isn't the address called,
// and whoever approves it, or compares it, reads another. A host in another
// alphabet is written by its xn-- name, which is the one dialled.
func (c *Client) CheckURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("%s isn't a URL planque can reach", ShownURL(raw))
	}
	if strings.IndexFunc(u.Host, func(r rune) bool { return r <= ' ' || r > '~' }) >= 0 {
		return fmt.Errorf("%s has letters of another alphabet in its host: write it by its xn-- name", ShownURL(raw))
	}
	if u.Scheme != "https" && !(c.AllowHTTP && u.Scheme == "http") {
		return fmt.Errorf("%s isn't an https URL", ShownURL(raw))
	}
	return nil
}

// Fetch reads a description, at most openapi.MaxBytes.
func (c *Client) Fetch(ctx context.Context, raw string) ([]byte, error) {
	if err := c.CheckURL(raw); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json, application/yaml;q=0.9, text/yaml;q=0.9, */*;q=0.5")
	res, err := c.http().Do(req)
	if err != nil {
		// Go's error repeats the address, its query too: said without it.
		var ue *url.Error
		if errors.As(err, &ue) {
			ue.URL = ShownURL(ue.URL)
		}
		return nil, fmt.Errorf("it couldn't be read: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("it answered %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, openapi.MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("it couldn't be read: %w", err)
	}
	if len(b) > openapi.MaxBytes {
		return nil, &openapi.Refused{Why: "it is over 16 MB"}
	}
	return b, nil
}

// ShownURL is raw as planque says it in an answer or a log: no sign-in, no
// query and no fragment, which a pasted address can carry a token in.
func ShownURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "the address given"
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return u.String()
}

// Answer is a vendor's answer to a call.
type Answer struct {
	Status int
	Body   []byte // at most MaxAnswer
	Cut    bool   // the answer was longer and was cut
}

// CallError is a call that has no answer. Sent says whether the request
// may have reached the vendor: a call that may have is never sent again.
type CallError struct {
	Sent bool
	Err  error
}

func (e *CallError) Error() string { return e.Err.Error() }
func (e *CallError) Unwrap() error { return e.Err }

// Call makes one request with a JSON body, with the key where auth says.
func (c *Client) Call(ctx context.Context, method, target string, body []byte, auth openapi.Auth, key string, pins ...*VersionPin) (Answer, error) {
	return c.CallAs(ctx, method, target, "application/json", body, auth, key, pins...)
}

// CallAs is Call with the body written as contentType says (an operation's
// ContentType: JSON or a form).
func (c *Client) CallAs(ctx context.Context, method, target, contentType string, body []byte, auth openapi.Auth, key string, pins ...*VersionPin) (Answer, error) {
	// Checked when the grant was asked for, and here again: an Auth that reached the client unchecked (a grant
	// stored before a rule, a later bug) never lets a fixed header replace the key or a Basic part break its header.
	if auth != (openapi.Auth{}) {
		if err := auth.Check(); err != nil {
			return Answer{}, &CallError{Err: err}
		}
	}
	if err := c.CheckURL(target); err != nil {
		return Answer{}, &CallError{Err: err}
	}
	if auth.In == "query" {
		u, _ := url.Parse(target)
		q := u.Query()
		q.Set(auth.Name, key)
		u.RawQuery = q.Encode()
		target = u.String()
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return Answer{}, &CallError{Err: hideKey(err, key)}
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	switch auth.In {
	case "header":
		req.Header.Set(auth.Name, auth.Prefix+key)
	case "basic":
		if auth.User != "" {
			req.SetBasicAuth(auth.User, key)
		} else if strings.Contains(key, ":") {
			// As Basic's username, a colon would end it early.
			return Answer{}, &CallError{Err: errors.New("this key can't be a Basic username: it holds a colon")}
		} else {
			req.SetBasicAuth(key, auth.Password)
		}
	}
	if auth.Fixed != nil {
		// Checked when the grant was asked for (Auth.Check): never a credential's or the request's own header,
		// and never the key again, which would put it where its approval doesn't say.
		if key != "" && strings.Contains(auth.Fixed.Value, key) {
			return Answer{}, &CallError{Err: errors.New("the fixed header can't carry the key")}
		}
		req.Header.Set(auth.Fixed.Name, auth.Fixed.Value)
	}
	for _, pin := range pins {
		if pin == nil {
			continue
		}
		if auth.Fixed != nil && strings.EqualFold(pin.Name, auth.Fixed.Name) {
			return Answer{}, &CallError{Err: errors.New("the version header cannot replace the fixed header")}
		}
		if err := pin.Validate(); err != nil {
			return Answer{}, &CallError{Err: err}
		}
		if auth.In == "header" && strings.EqualFold(pin.Name, auth.Name) || auth.In == "basic" && strings.EqualFold(pin.Name, "Authorization") {
			return Answer{}, &CallError{Err: errors.New("the version header cannot replace authentication")}
		}
		req.Header.Set(pin.Name, pin.Value)
	}
	if h, ok := ctx.Value(secretHeaderKey{}).(SecretHeader); ok {
		// The value goes to the approved host only, and never replaces the key's or a pin's header.
		switch {
		case h.Name == "" || h.Value == "":
			return Answer{}, &CallError{Err: errors.New("the secret header has no value")}
		case !strings.EqualFold(req.URL.Host, h.Host):
			return Answer{}, &CallError{Err: errors.New("the secret header is for another host")}
		case auth.In == "header" && strings.EqualFold(h.Name, auth.Name) || strings.EqualFold(h.Name, "Authorization") || auth.Fixed != nil && strings.EqualFold(h.Name, auth.Fixed.Name):
			return Answer{}, &CallError{Err: errors.New("the secret header cannot replace authentication")}
		}
		for _, pin := range pins {
			if pin != nil && strings.EqualFold(pin.Name, h.Name) {
				return Answer{}, &CallError{Err: errors.New("the version header cannot be the secret header")}
			}
		}
		req.Header.Set(h.Name, h.Value)
	}
	res, err := c.http().Do(req)
	if err != nil {
		// A request that failed before a connection was made never reached
		// the vendor; any later failure may have.
		return Answer{}, &CallError{Sent: !notConnected(err), Err: hideKey(err, key)}
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, MaxAnswer+1))
	if err != nil {
		return Answer{}, &CallError{Sent: true, Err: hideKey(err, key)}
	}
	a := Answer{Status: res.StatusCode, Body: b}
	if len(b) > MaxAnswer {
		a.Body, a.Cut = b[:MaxAnswer], true
	}
	return a, nil
}

// hideKey is err without the key, so it can be logged: Go's url.Error
// carries the whole URL, and a query key is in it. The URL loses its query,
// and the key, as it is or escaped, is replaced with [key] anywhere else.
func hideKey(err error, key string) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if u, perr := url.Parse(ue.URL); perr == nil {
			u.RawQuery = ""
			ue.URL = u.String()
		} else {
			ue.URL = "[url]"
		}
	}
	msg := err.Error()
	if key == "" || !(strings.Contains(msg, key) || strings.Contains(msg, url.QueryEscape(key))) {
		return err
	}
	msg = strings.ReplaceAll(msg, key, "[key]")
	return errors.New(strings.ReplaceAll(msg, url.QueryEscape(key), "[key]"))
}

// HideKey is text with the key replaced with [key]: a vendor's answer can
// echo it back ("invalid key sk_…").
func HideKey(text, key string) string {
	if key == "" {
		return text
	}
	return strings.ReplaceAll(text, key, "[key]")
}

// notConnected: err happened before planque connected to the vendor (the
// name didn't resolve, the address was refused, the dial failed).
func notConnected(err error) bool {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Timeout() {
		return false // a timeout may come after the request was written
	}
	msg := err.Error()
	for _, s := range []string{"no such host", "connection refused", "not a public", "blocked", "dial tcp"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}
