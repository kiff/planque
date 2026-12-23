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
	"time"
)

// ClassifyTool is what KIFF's classing reads of one tool (POST /v1/classify):
// the vendor's facts only, never planque's opinion of them. KIFF runs the
// same rules on them it runs at connect, so the class planque shows before a
// connection is the one KIFF stores after.
type ClassifyTool struct {
	VendorTool      string          `json:"vendor_tool"`
	Name            string          `json:"name"`
	App             string          `json:"app,omitempty"`
	Description     string          `json:"description,omitempty"`
	InputSchema     json.RawMessage `json:"input_schema,omitempty"`
	OutputSchema    json.RawMessage `json:"output_schema,omitempty"`
	ReadOnlyHint    bool            `json:"read_only_hint"`
	DestructiveHint bool            `json:"destructive_hint"`
	// Money: planque declares an amount for the tool.
	Money bool `json:"money"`
	// Operation is the vendor operation a narrowed tool pins
	// (stripe_api_write's PostInvoicesInvoiceVoid).
	Operation string `json:"operation,omitempty"`
}

// ToolClass is KIFF's class of one tool, in the order asked.
type ToolClass struct {
	VendorTool  string          `json:"vendor_tool"`
	Class       string          `json:"class"`
	Opens       json.RawMessage `json:"opens,omitempty"`
	Conditioned bool            `json:"conditioned"`
	Unknown     bool            `json:"unknown"`
	Floor       string          `json:"floor"`
	// RunsWith are the arguments a call may send and run without asking,
	// where another the tool takes is what it's held for (a sheet's folder, an
	// event's guests); none for any other tool, or from a KIFF that doesn't say.
	RunsWith []string `json:"runs_with,omitempty"`
}

// Reads is whether KIFF lets the tool be signed as a read: its floor, the
// lowest kind a Card may sign for it, is read. That's a read by KIFF's rules,
// a conditioned read (KIFF raises the call that sends what hands out a
// link), or a tool its vendor marks read-only that no rule knows, which the
// person may say only reads at setup (KIFF's PersonMaySayRead). Only then
// does planque mark it read-only.
func (t ToolClass) Reads() bool { return t.Floor == "read" }

// Classes is KIFF's answer: each tool's class, in the order asked, and the
// digest of the class tables that gave them (a reviewed table's change
// changes it).
type Classes struct {
	Tools   []ToolClass `json:"tools"`
	Version string      `json:"classes_version"`
}

// ErrClassesShape is an answer that doesn't class each tool asked.
var ErrClassesShape = errors.New("kiff: the classes answer doesn't class each tool asked")

// ErrNoClassifySecret is a Client with no secret to sign a classing with.
var ErrNoClassifySecret = errors.New("kiff: no secret to sign KIFF's classing with")

// SignClassify is the signature KIFF's classing takes: HMAC-SHA256 with the
// secret planque's KIFF events are signed with, over "classify:" + id + "." +
// ts + "." + body, so an event's signature never signs a classing.
func SignClassify(secret, id, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("classify:" + id + "." + ts + "."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// ClassifyMax is the most tools one classing takes (KIFF answers 422 past it), and ClassifyMaxBytes the most its body may
// weigh: KIFF reads 4 MB of one, and answers 413 past it. An app's tools, each with its schemas, can pass that long before
// they're a thousand.
const (
	ClassifyMax      = 1000
	ClassifyMaxBytes = 3 << 20
)

// Classify asks KIFF to class tools as it would at connect
// (POST /v1/classify), signed with ClassifySecret, in as many requests as
// their number and their size ask for; all under one version of KIFF's
// tables, or an error.
func (c *Client) Classify(ctx context.Context, tools []ClassifyTool) (Classes, error) {
	sent := make([]json.RawMessage, len(tools))
	for i, t := range tools {
		one, err := json.Marshal(t)
		if err != nil {
			return Classes{}, err
		}
		sent[i] = one
	}
	var out Classes
	for start := 0; start < len(tools); {
		end, size := start, 0
		for end < len(tools) && end-start < ClassifyMax && (end == start || size+len(sent[end]) <= ClassifyMaxBytes) {
			size += len(sent[end]) + 1
			end++
		}
		part, err := c.classify(ctx, tools[start:end], sent[start:end])
		if err != nil {
			return Classes{}, err
		}
		if out.Version != "" && part.Version != out.Version {
			return Classes{}, ErrClassesShape
		}
		out.Version, out.Tools = part.Version, append(out.Tools, part.Tools...)
		start = end
	}
	return out, nil
}

// classify is one classing, of tools, sent as sent.
func (c *Client) classify(ctx context.Context, tools []ClassifyTool, sent []json.RawMessage) (Classes, error) {
	if c.ClassifySecret == nil {
		return Classes{}, ErrNoClassifySecret
	}
	secret, err := c.ClassifySecret(ctx)
	if err != nil || secret == "" {
		return Classes{}, ErrNoClassifySecret
	}
	body, err := json.Marshal(sent)
	if err != nil {
		return Classes{}, err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Classes{}, err
	}
	id, ts := hex.EncodeToString(raw[:]), strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Gateway+"/v1/classify", bytes.NewReader(body))
	if err != nil {
		return Classes{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "planque")
	req.Header.Set("Planque-Request-Id", id)
	req.Header.Set("Planque-Request-Timestamp", ts)
	req.Header.Set("Planque-Request-Signature", SignClassify(secret, id, ts, body))
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Classes{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Classes{}, fmt.Errorf("kiff: classing answered %d", resp.StatusCode)
	}
	var out Classes
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return Classes{}, err
	}
	if len(out.Tools) != len(tools) || out.Version == "" {
		return Classes{}, ErrClassesShape
	}
	// Answered in the order asked: a tool answered for another is no answer.
	for i := range tools {
		if out.Tools[i].VendorTool != tools[i].VendorTool {
			return Classes{}, ErrClassesShape
		}
	}
	return out, nil
}
