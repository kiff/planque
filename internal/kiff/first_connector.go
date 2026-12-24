package kiff

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrNoFirstConnector is a KIFF that gives planque no account's key here: planque holds no secret to ask with, or KIFF doesn't
// take it, or has no such route.
var ErrNoFirstConnector = errors.New("kiff: planque isn't given an account's key here")

// ErrFirstConnectorJustGiven is KIFF having given the account's key a moment ago: whoever has it keeps it in a moment, or it was
// lost and KIFF gives another, soon.
var ErrFirstConnectorJustGiven = errors.New("kiff: the account's key was just given")

// NoFirstConnector is KIFF saying why a signed message makes no key: its own word (unknown_device, view_only, key_before …).
type NoFirstConnector string

func (n NoFirstConnector) Error() string { return "kiff: no key for the account: " + string(n) }

// FirstConnector asks KIFF for account's first connector key (POST /v1/planque/connector-key), on message, a request to planque
// that a device of the account's signed. planque signs the asking itself (EventSecret), since it has no key of the account's to
// ask with; KIFF checks the device's signature, and gives the key on that alone.
func (c *Client) FirstConnector(ctx context.Context, account, device string, message []byte, sig string) (string, error) {
	if c.EventSecret == nil {
		return "", ErrNoFirstConnector
	}
	secret, err := c.EventSecret(ctx)
	if err != nil {
		return "", fmt.Errorf("kiff: the secret that signs planque's own requests couldn't be read: %w", err)
	}
	if secret == "" {
		return "", ErrNoFirstConnector
	}
	body, err := json.Marshal(map[string]string{"account": account, "device_id": device, "message": base64.StdEncoding.EncodeToString(message), "signature": sig})
	if err != nil {
		return "", err
	}
	resp, err := c.signedPost(ctx, c.API+"/v1/planque/connector-key", secret, "connector-key:", body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		Key   string `json:"key"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out)
	switch {
	case resp.StatusCode == http.StatusCreated && strings.TrimSpace(out.Key) != "":
		return out.Key, nil
	case resp.StatusCode == http.StatusForbidden && out.Error != "":
		return "", NoFirstConnector(out.Error)
	case resp.StatusCode == http.StatusConflict:
		return "", ErrFirstConnectorJustGiven
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
		return "", ErrNoFirstConnector
	}
	return "", fmt.Errorf("kiff: asking for an account's key answered %d", resp.StatusCode)
}

// signedPost posts body to url under planque's own signature. what opens the signed text, and says what the request is, so a
// signature over one kind is never one over another.
func (c *Client) signedPost(ctx context.Context, url, secret, what string, body []byte) (*http.Response, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	id, ts := hex.EncodeToString(raw[:]), strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "planque")
	req.Header.Set("Planque-Request-Id", id)
	req.Header.Set("Planque-Request-Timestamp", ts)
	req.Header.Set("Planque-Request-Signature", SignRequest(secret, what, id, ts, body))
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return hc.Do(req)
}

// SignRequest is the signature of a request planque makes in its own name: HMAC-SHA256 with secret over what + id + "." + ts +
// "." + body.
func SignRequest(secret, what, id, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(what + id + "." + ts + "."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}
