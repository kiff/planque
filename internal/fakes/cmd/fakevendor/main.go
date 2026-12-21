// Command fakevendor runs the fake vendor (internal/fakes) on Lambda, for
// the live check and kiff/agents' nightly simulated-owner test: an MCP server
// behind its own OAuth (discovery, client registration, PKCE), as Stripe's
// is, that consents on its own. It is a test tool, never part of planque.
//
//	FAKEVENDOR_BASE   its own public URL
//	FAKEVENDOR_TOKEN  the bearer GET /fake/calls takes: what tools/call it ran
//	FAKEVENDOR_TABLE  the DynamoDB table its state is in, so any of its
//	                  instances answers (in memory without it)
//	FAKEVENDOR_DESK_KEY  the API key the desk takes (its X-Desk-Key), and
//	                  billing too (its X-Billing-Key); each refuses every
//	                  call without one
//	FAKEVENDOR_REDIRECTS  the redirect URIs a client may register, comma-
//	                  separated: planque's callback. It consents on its own,
//	                  so it never sends anyone anywhere else.
//	FAKEVENDOR_CONNECT_KEY  the key the connect API takes (its X-Connect-Key):
//	                  the fake as a managed connector, for the slow-tools
//	                  Eval (connect.go); it refuses every call without one
//	FAKEVENDOR_CONNECT_CALLBACKS  the URL prefixes, comma-separated, the
//	                  connect API sends a person (sign-in) or an event
//	                  (webhook) to: planque's. None, and it sends nowhere.
package main

import (
	"cmp"
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/store"
)

func main() {
	base, token := os.Getenv("FAKEVENDOR_BASE"), os.Getenv("FAKEVENDOR_TOKEN")
	if base == "" || len(token) < 16 {
		log.Fatal("FAKEVENDOR_BASE and a FAKEVENDOR_TOKEN of 16 or more characters are required")
	}
	var redirects []string
	for _, r := range strings.Split(os.Getenv("FAKEVENDOR_REDIRECTS"), ",") {
		if r = strings.TrimSpace(r); r != "" {
			redirects = append(redirects, r)
		}
	}
	if len(redirects) == 0 {
		log.Fatal("FAKEVENDOR_REDIRECTS is required: the redirect URIs a client may register (planque's callback)")
	}
	v, h := fakes.NewVendorAt(base)
	v.Redirects = redirects
	// The desk (an API-key vendor, kiff/agents#293) and billing answer only
	// with a key.
	v.DeskKey = os.Getenv("FAKEVENDOR_DESK_KEY")
	// The connect API (the slow-tools Eval's managed connector) answers only
	// with its key, and sends only to planque.
	v.ConnectKey = os.Getenv("FAKEVENDOR_CONNECT_KEY")
	v.StrictCharges = strictCharges(os.Getenv("FAKEVENDOR_STRICT_CHARGES"))
	for _, c := range strings.Split(os.Getenv("FAKEVENDOR_CONNECT_CALLBACKS"), ",") {
		if c = strings.TrimSpace(c); strings.HasPrefix(c, "https://") {
			v.Callbacks = append(v.Callbacks, c)
		}
	}
	if t := os.Getenv("FAKEVENDOR_TABLE"); t != "" {
		v.KV = &store.Dynamo{Table: t, API: &awsapi.Client{Service: "dynamodb", Region: cmp.Or(os.Getenv("AWS_REGION"), "eu-west-1"),
			Target: "DynamoDB_20120810", JSONType: "application/x-amz-json-1.0", Creds: awsapi.FromEnv}}
	}
	mux := http.NewServeMux()
	mux.Handle("/", h)
	mountCopies(mux, base, v)
	mux.HandleFunc("GET /fake/calls", callsHandler(v, token))
	if lambda.Running() {
		log.Fatal(lambda.Start(mux, nil))
	}
	log.Fatal(http.ListenAndServe(":8082", mux))
}

// mountCopies serves copies of every app at <base>/i/<n>: the same vendor,
// settings and store at another address, so Eval runs side by side never share
// an app's address (a Coach reuses a live connection to the same one). planque
// reviews a copy only where it pins the copy's key (eval_apps.go).
func mountCopies(mux *http.ServeMux, base string, v *fakes.Vendor) {
	for _, n := range []string{"2", "3"} {
		c, ch := fakes.NewVendorAt(base + "/i/" + n)
		c.Redirects, c.DeskKey, c.KV, c.StrictCharges, c.Copy = v.Redirects, v.DeskKey, v.KV, v.StrictCharges, n
		prefix := "/i/" + n
		mux.Handle(prefix+"/", http.StripPrefix(prefix, ch))
		// Where a client looks for a copy's metadata from its address alone (RFC 9728, RFC 8414).
		mux.HandleFunc("GET /.well-known/oauth-protected-resource"+prefix+"/mcp", func(w http.ResponseWriter, r *http.Request) {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/.well-known/oauth-protected-resource/mcp"
			ch.ServeHTTP(w, r2)
		})
		mux.HandleFunc("GET /.well-known/oauth-authorization-server"+prefix+"/as", func(w http.ResponseWriter, r *http.Request) {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/.well-known/oauth-authorization-server/as"
			ch.ServeHTTP(w, r2)
		})
	}
}

// strictCharges is the deployed fake's StrictCharges from its setting: on unless turned off by name, so a deployed
// fake refuses a charge it doesn't hold, as Stripe does, and an unset or misspelt setting never loosens it.
func strictCharges(setting string) bool {
	return setting != "off"
}

// callsHandler answers GET /fake/calls with the tools/call the vendor and its
// copies ran, to the bearer of token: with ?copy=<n>, only those that came
// through the copy at <base>/i/<n>, and with ?copy= (empty), only the
// vendor's own at its address, since the copies keep one store and runs side
// by side read back only their own calls; with no copy, every call.
func callsHandler(v *fakes.Vendor, token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		calls, err := v.CallsSoFar(r.Context())
		if err != nil {
			log.Printf("reading the calls: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if q := r.URL.Query(); q.Has("copy") {
			calls = slices.DeleteFunc(calls, func(c fakes.VendorCall) bool { return c.Copy != q.Get("copy") })
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"calls": calls})
	}
}
