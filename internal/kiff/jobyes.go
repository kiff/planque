package kiff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// JobConnection is a connection a taf's draft names, for its one approval to connect: planque's own statement of it,
// which the version the person signs holds, whole.
type JobConnection struct {
	Grant string `json:"grant"`
	// Digest is the grant's, over its request.
	Digest string `json:"digest"`
	App    string `json:"app"`
	// Account is who it's signed in as, as the app names them; "" when it names nobody.
	Account string `json:"account"`
	// Profile is the SHA-256 of the profile its tools come with; "" for none.
	Profile string   `json:"profile"`
	Tools   []string `json:"tools"`
	// Suggested are a browser's sites, each one of App's, that the agent setting it up suggested for the job rather than
	// its person named, for the card to say so beside each. The version its person signs names them where there are any
	// (VersionConnecting), so what the card said is what was signed: a list read back unlike the one stated isn't this one.
	// A browser always says it, [] where its person named every site, so that KIFF tells "nobody suggested any" from
	// "nobody said" (null, an app with a sign-in, which has no sites); in the signed version the two are the same.
	Suggested []string `json:"suggested"`
}

// JobYes is a confirmed draft's approval, as its person signed it to KIFF. Nothing in it is believed: whoever acts on it
// rebuilds the message (Message) and the version (VersionConnecting), and has the signature checked.
type JobYes struct {
	Draft       string          `json:"draft"`
	Agent       string          `json:"agent_id"`
	Inner       string          `json:"inner_version"`
	ConfirmedAt time.Time       `json:"confirmed_at"`
	Connections []JobConnection `json:"connections"`
	Approval    struct {
		DeviceID  string `json:"device_id"`
		Method    string `json:"method"`
		URI       string `json:"uri"`
		Body      string `json:"body"`
		SignedAt  string `json:"signed_at"`
		Signature string `json:"signature"`
	} `json:"approval"`
}

// ErrNoJobYes is a draft nobody approved, or that names no connection, or that isn't the account's.
var ErrNoJobYes = errors.New("kiff: no approval of that draft connects anything")

// JobYes reads a draft's approval, with the account's connector key.
func (c *Client) JobYes(ctx context.Context, connectorKey, draft string) (JobYes, error) {
	var y JobYes
	status, err := c.do(ctx, http.MethodGet, c.API+"/v1/me/agent-drafts/"+url.PathEscape(draft)+"/approval", connectorKey, nil, &y)
	if status == http.StatusNotFound {
		return JobYes{}, ErrNoJobYes
	}
	return y, err
}

// Message is what the person's device signed for this approval, built here from its parts for tenant: KIFF's message of
// one request (kiff.request.v1).
func (y JobYes) Message(tenant string) []byte {
	a := y.Approval
	sum := sha256.Sum256([]byte(a.Body))
	return []byte(strings.Join([]string{"kiff.request.v1", tenant, a.Method, a.URI, hex.EncodeToString(sum[:]), a.SignedAt}, "\n"))
}

// VersionConnecting is the version a person signs of a draft that connects cs, from its version without them. KIFF
// computes the same (testdata/connects-v1.json is both services').
func VersionConnecting(version string, cs []JobConnection) string {
	h := sha256.New()
	put := func(s string) {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	put(version)
	put("connects.v1")
	put(strconv.Itoa(len(cs)))
	for _, c := range cs {
		put(c.Grant)
		put(c.Digest)
		put(c.App)
		put(c.Account)
		put(c.Profile)
		put(strconv.Itoa(len(c.Tools)))
		for _, t := range c.Tools {
			put(t)
		}
		// Only where there are any: a connection with none signs the same version it did before they were stated
		// (testdata/connects-v1.json), and one with some signs them (testdata/connects-suggested.json). What follows a
		// connection's tools is read one way only: a grant id always begins "grt_" (KIFF's grantShape refuses any other,
		// and planque loads each by its id), so it's the next connection, this tag, or the end, never one for another.
		if len(c.Suggested) > 0 {
			put("suggested")
			put(strconv.Itoa(len(c.Suggested)))
			for _, site := range c.Suggested {
				put(site)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
