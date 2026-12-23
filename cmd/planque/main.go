// Command planque is the one binary: on AWS Lambda behind a function
// URL, or as an HTTP server anywhere else. `planque guides` writes every
// app's generated guide part instead (deploy/guides/README.md).
//
// Configuration (environment):
//
//	PLANQUE_BASE_URL   planque's public URL, e.g. its function URL (required)
//	PLANQUE_APP_RETURN where a finished vendor sign-in sends the owner's
//	                   browser with its confirmation code: the owner's app,
//	                   e.g. tafs://planque/signed-in (required; tafs: or https:)
//	PLANQUE_TABLE      DynamoDB table; without it records stay in memory
//	PLANQUE_KMS_KEY    KMS key id or alias for envelope encryption, or
//	PLANQUE_LOCAL_KEY  a base64 32-byte AES key (self-hosted)
//	AWS_REGION         the region of the table and key (eu-west-1)
//	KIFF_API           default https://api.kiff.dev
//	KIFF_GATEWAY       default https://mcp.kiff.dev
//	KIFF_ISSUER        the permit issuer, default KIFF_API
//	KIFF_JWKS_URL      default KIFF_ISSUER/.well-known/kiff-permit-keys.json
//	PLANQUE_DOOR_URL fixed HTTPS receiver for approved incoming door events
//	PLANQUE_DOOR_SECRET Secrets Manager reference containing {secret}
//	PLANQUE_FILE_HOST optional host the connection service keeps the files
//	                   its tools answer on; without it none is opened
//	PLANQUE_EVENT_URL fixed HTTPS receiver for approved app events, signed
//	                   with PLANQUE_DOOR_SECRET; unset, no app event can be approved
//	PLANQUE_COMPOSIO_SECRET optional Secrets Manager reference for {api_key}
//	PLANQUE_EVAL_CONNECTOR_URL the fake vendor's origin (https) for the
//	                   slow-tools Eval's fake managed connector; only with
//	                   PLANQUE_EVAL_CONNECTOR_TENANTS (tenants:<id>[,<id>]),
//	                   the only accounts that reach it, or planque won't start.
//	                   Its key: the one secret's eval_connector_key, else
//	                   PLANQUE_EVAL_CONNECTOR_SECRET's {key}. Unset, no fake.
//	PLANQUE_KIFF_CLASSIFY_SECRET optional Secrets Manager reference containing
//	                   {secret}: signs KIFF's classing (POST /v1/classify)
//	                   alone, a key KIFF takes there and nowhere else, for a
//	                   planque that holds no KIFF event secret (the test
//	                   stack). With PLANQUE_KIFF_EVENT_SECRET or the one
//	                   secret also set, planque won't start. Unset, classing
//	                   is signed with the event secret, as before.
//	PLANQUE_ADDR       listen address outside Lambda, default :8080
//	PLANQUE_APPS_FILE  optional credential-free registered app definitions
//	PLANQUE_APP_SECRETS optional JSON map of app ids to secret references
//	PLANQUE_APP_SECRET_PREFIX optional: an app's secret is the one named
//	                   this prefix plus its id (planque/apps/), unless
//	                   PLANQUE_APP_SECRETS names its own
//	PLANQUE_MANAGED_TEST_TENANTS optional tenants:<id>[,<id>]: the test
//	                   accounts that may make a managed connection to any app;
//	                   set at deploy, never kept in the repository
//	PLANQUE_BROWSER_OFFER which accounts planque's hosted browser is offered
//	                   to, once PLANQUE_BROWSER_URL is set: on (every one),
//	                   test (only PLANQUE_BROWSER_TENANTS, tenants:<id>[,<id>]),
//	                   or off; unset, none
//	PLANQUE_BROWSER_PAY on lets the hosted browser pay (browse_pay, held
//	                   for the owner each time); unset or anything else, it
//	                   pays nothing and doesn't offer browse_pay
//	PLANQUE_BROWSER_PAY_SITES the only shops it pays at, host names separated
//	                   by commas (test merchants, such as the fake shop); unset,
//	                   none: with PLANQUE_BROWSER_PAY on it still pays nowhere;
//	                   a refused entry (a suffix, a platform, not a host) means
//	                   none at all, said in the log, and planque runs on
//	PLANQUE_GOOGLE_PICKER_KEY a browser API key restricted to Google's Picker
//	                   API and planque's origin, and PLANQUE_GOOGLE_PROJECT_NUMBER
//	                   the project of the app's client: the picker where the
//	                   owner picks the files an app that reaches only picked
//	                   files may use. Unset, such an app's sign-in is refused
//	                   and its token revoked
//	PLANQUE_BROWSER_HOLDS on makes each hosted browser session hold its
//	                   credits at KIFF before it starts and settle them at its
//	                   close (KIFF's /v1/browser/holds, with the account's
//	                   connector key); a hold refused or unanswered starts
//	                   nothing. Unset, none is asked. Set only once the KIFF
//	                   it calls serves the holds: on before, every session is
//	                   refused
//	PLANQUE_PICKED_FILES on turns picked files on: a new Google Sheets grant
//	                   asks for drive.file, with the pick after its sign-in
//	                   (and needs the two picker settings above); unset, a new
//	                   grant asks for spreadsheets as before, with no pick. A
//	                   grant keeps what it was approved with
//	PLANQUE_KIFF_SWITCHES on makes planque follow KIFF's operator switches
//	                   (GET /v1/switches, read every 10 s): the hosted browser
//	                   stops within seconds when KIFF's hosted_browser is off,
//	                   or can't be read; unset, they aren't read
//	PLANQUE_QONTO_ALL_ACCOUNTS on makes Qonto available to every account; unset,
//	                   it's the owner's only (PLANQUE_FULL_SCOPES' named
//	                   tenants): no other account connects it, and no call is
//	                   sent on a Qonto connection it has. Set only on the
//	                   owner's yes
//	PLANQUE_PROOF_TEST_TENANTS optional tenants:<id>[,<id>]: the accounts a
//	                   robot test user runs (KIFF_PROOF_TEST_TENANTS' ids):
//	                   no live Stripe key and no browse_pay there; set at
//	                   deploy, never kept in the repository
//	PLANQUE_CHROME_OFFER which accounts the owner's own Chrome is offered to,
//	                   once a build is listed: on (every one), test (only
//	                   PLANQUE_CHROME_TENANTS, tenants:<id>[,<id>]), or off;
//	                   unset, none
//	PLANQUE_CHROME_SCREENSHOTS on keeps an image of each acting step in the
//	                   owner's own Chrome, sealed, for 30 days; unset or
//	                   anything else, off
//	PLANQUE_PICTURES_URL fixed HTTPS read of an account's picture yes in tafs
//	                   cloud (…/v1/planque/pictures; the tenant is added);
//	                   unset, no account has the yes and no picture is taken
//	PLANQUE_GPC_URL    fixed HTTPS read of whether an account's hosted browser
//	                   sends Global Privacy Control, in tafs cloud
//	                   (…/v1/planque/gpc; the tenant is added), with the
//	                   picture read's key; unset, no session sends it
//	PLANQUE_PICTURES_KEY Secrets Manager reference containing {key}, a key
//	                   that opens tafs cloud's two read-only routes for
//	                   planque, the picture yes and the hosted GPC choice,
//	                   and nothing that writes (or PLANQUE_SECRET's
//	                   pictures_key)
//	PLANQUE_CHROME_HAND off stops offering the hand-over's two tools
//	                   (browse_hand, browse_hand_result) to new connections
//	                   in the owner's Chrome; unset or anything else, on
//	PLANQUE_CHROME_FULL on offers the full scope to connections in the owner's
//	                   own Chrome: no site list, the Card's named sites for
//	                   writes, signed on the phone (tafs-chrome/sites/v2);
//	                   unset or anything else, off, and a full connection
//	                   runs nothing
//	PLANQUE_NEVER_USE  optional grants:<id>[,<id>]: grants whose sign-ins are
//	                   never reused or called, by any grant on the same
//	                   account at the app; set at deploy, never in the repository
//	PLANQUE_OWN_CLIENT_TENANTS optional tenants:<id>[,<id>]: accounts shown an
//	                   app's own entry instead of the managed connector's
//	                   toolkit for it; set at deploy, never kept in the repository
//	PLANQUE_SIGNIN_READER_SHA256 optional: the hex SHA-256 of the one key that
//	                   reads an app's managed sign-in state; unset, no one can
//	PLANQUE_DESCRIBER_SERVERS optional JSON map of HTTPS servers, besides
//	                   Stripe's own, to the describing tools their first
//	                   request gets with its sign-in: the Eval's vendor, which
//	                   serves Stripe's tools on a host we run; not secret
//	PLANQUE_CATALOG_OPERATORS optional JSON list of the catalog's operators:
//	                   {id, token_sha256, device_key}; unset, the catalog kept
//	                   as data can't be drafted or published
package main

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/planque/internal/appconfig"
	"github.com/kiff/planque/internal/appcredentials"
	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/connector/composio"
	"github.com/kiff/planque/internal/door"
	"github.com/kiff/planque/internal/egress"
	"github.com/kiff/planque/internal/issuing"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/planque"
	"github.com/kiff/planque/internal/rest"
	"github.com/kiff/planque/internal/seal"
	"github.com/kiff/planque/internal/secretstore"
	"github.com/kiff/planque/internal/stepkey"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/trace"
	"github.com/kiff/planque/internal/webbotauth"
	"github.com/kiff/planque/internal/wsapi"
)

// appSecretPrefix is a Secrets Manager name path: letters, digits and
// /_+=.@-, ending in a slash, so Prefix+id names one secret under it.
var appSecretPrefix = regexp.MustCompile(`^[A-Za-z0-9/_+=.@-]{1,200}/$`)

// fileHost is one host's name alone: no scheme, port or path. sharedStore is one anybody can keep files on, so naming it
// would let any bucket through: the host must be the provider's own, or its bucket's.
var (
	fileHost    = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
	sharedStore = regexp.MustCompile(`^(s3[a-z0-9.-]*\.amazonaws\.com|storage\.googleapis\.com|r2\.cloudflarestorage\.com)$`)
)

func main() {
	// Every line logged with a request's context names its trace (internal/trace): ids only.
	logger := slog.New(trace.Handler{Next: slog.NewJSONHandler(os.Stderr, nil)})
	// fatal ends planque on an error it can't start or serve past, its text
	// masked as every logged error is.
	fatal := func(msg string, err error) {
		logger.Error(msg, logerr.Err(err))
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "guides" {
		if err := guides(os.Args[2:]); err != nil {
			fatal("guides not written", err)
		}
		return
	}
	s, err := build(logger)
	if err != nil {
		fatal("planque not started", err)
	}
	if lambda.Running() {
		fatal("lambda ended", lambda.Start(s.Handler(), s))
	}
	addr := cmp.Or(os.Getenv("PLANQUE_ADDR"), ":8080")
	logger.Info("planque listening", slog.String("addr", addr))
	srv := &http.Server{Addr: addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	fatal("server ended", srv.ListenAndServe())
}

// validAppReturn says whether v can be PLANQUE_APP_RETURN: an address of the
// tafs app, or an https one. planque writes it into its pages as a link, so
// one that runs in the page (javascript:, data:) is refused at start.
func validAppReturn(v string) bool {
	u, err := url.Parse(v)
	return err == nil && u.Host != "" && u.User == nil && slices.Contains([]string{"tafs", "https"}, u.Scheme)
}

func build(logger *slog.Logger) (*planque.Server, error) {
	base := strings.TrimRight(os.Getenv("PLANQUE_BASE_URL"), "/")
	if base == "" {
		return nil, errors.New("PLANQUE_BASE_URL is required")
	}
	appReturn := os.Getenv("PLANQUE_APP_RETURN")
	if !validAppReturn(appReturn) {
		return nil, errors.New("PLANQUE_APP_RETURN is required: the owner's app, which confirms each sign-in, at a tafs: or https: address")
	}
	browserSessions, err := browserSessionsFrom(os.Getenv("PLANQUE_BROWSER_SESSIONS"))
	if err != nil {
		return nil, err
	}
	region := cmp.Or(os.Getenv("AWS_REGION"), "eu-west-1")
	creds := awsapi.FromEnv
	browserSetter, err := browserSetterFrom(os.Getenv("PLANQUE_BROWSER_SETTER"), os.Getenv("PLANQUE_BROWSER_WARM"), region, creds)
	if err != nil {
		return nil, err
	}
	var kv store.KV = &store.Memory{}
	if t := os.Getenv("PLANQUE_TABLE"); t != "" {
		kv = &store.Dynamo{Table: t, API: &awsapi.Client{Service: "dynamodb", Region: region,
			Target: "DynamoDB_20120810", JSONType: "application/x-amz-json-1.0", Creds: creds}}
	}
	var sealer seal.Sealer
	switch {
	case os.Getenv("PLANQUE_KMS_KEY") != "":
		sealer = &seal.KMS{KeyID: os.Getenv("PLANQUE_KMS_KEY"), API: &awsapi.Client{Service: "kms", Region: region,
			Target: "TrentService", JSONType: "application/x-amz-json-1.1", Creds: creds, RetryDropped: true}}
	case os.Getenv("PLANQUE_LOCAL_KEY") != "":
		l, err := seal.NewLocal(os.Getenv("PLANQUE_LOCAL_KEY"))
		if err != nil {
			return nil, err
		}
		sealer = l
	default:
		return nil, errors.New("set PLANQUE_KMS_KEY or PLANQUE_LOCAL_KEY")
	}
	applications := map[string]appconfig.Application{}
	if path := os.Getenv("PLANQUE_APPS_FILE"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, errors.New("the registered application definitions could not be read")
		}
		applications, err = appconfig.Decode(raw)
		if err != nil {
			return nil, err
		}
	}
	catalog := map[string]planque.CatalogEntry{}
	if path := os.Getenv("PLANQUE_CATALOG_FILE"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, errors.New("the vendor catalog could not be read")
		}
		catalog, err = planque.DecodeCatalog(raw, applications)
		if err != nil {
			return nil, err
		}
	}
	// Who may work on the catalog kept as data: each operator's credential
	// (by its SHA-256) and enrolled device, catalog-only.
	var operators map[string]planque.CatalogOperator
	if raw := os.Getenv("PLANQUE_CATALOG_OPERATORS"); raw != "" {
		var err error
		if operators, err = planque.DecodeCatalogOperators([]byte(raw)); err != nil {
			return nil, err
		}
	}
	// Which app a vendor's own server is: a reviewed list, read like the
	// catalog, shipped with the function by deploy/aws.sh.
	var serverApps map[string]string
	if path := os.Getenv("PLANQUE_SERVER_APPS_FILE"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, errors.New("the server apps could not be read")
		}
		if serverApps, err = planque.DecodeServerApps(raw); err != nil {
			return nil, err
		}
	}
	var describerServers map[string][]string
	if raw := os.Getenv("PLANQUE_DESCRIBER_SERVERS"); raw != "" {
		var err error
		if describerServers, err = planque.DecodeDescriberServers([]byte(raw)); err != nil {
			return nil, err
		}
	}
	// planque's one secret (PLANQUE_SECRET): the values below, read from it
	// first, each from its own secret while it lacks it or can't be read.
	secretsAPI := &awsapi.Client{Service: "secretsmanager", Region: region, Target: "secretsmanager", JSONType: "application/x-amz-json-1.1", Creds: creds}
	bundle := secretstore.NewBundle(secretsAPI, strings.TrimSpace(os.Getenv("PLANQUE_SECRET")))
	// own reads one value from its own secret's field, as before; none when
	// it isn't named.
	own := func(reference, field string) func(context.Context) (string, error) {
		if reference == "" {
			return nil
		}
		return secretstore.Reader(secretsAPI, reference, field)
	}
	var applicationCredentials appcredentials.Reader = &appcredentials.Sealed{KV: kv, Sealer: sealer}
	raw, prefix := os.Getenv("PLANQUE_APP_SECRETS"), os.Getenv("PLANQUE_APP_SECRET_PREFIX")
	if raw != "" || prefix != "" {
		var references map[string]string
		if raw != "" && (json.Unmarshal([]byte(raw), &references) != nil || len(references) == 0) {
			return nil, errors.New("PLANQUE_APP_SECRETS must map application ids to secret references")
		}
		if prefix != "" && !appSecretPrefix.MatchString(prefix) {
			return nil, errors.New("PLANQUE_APP_SECRET_PREFIX must be a secret-name path ending in /")
		}
		applicationCredentials = &appcredentials.SecretsManager{References: references, Prefix: prefix, API: secretsAPI}
	}
	if bundle != nil {
		applicationCredentials = &appcredentials.Bundled{Bundle: bundle, Next: applicationCredentials}
	}
	api := cmp.Or(os.Getenv("KIFF_API"), "https://api.kiff.dev")
	issuer := cmp.Or(os.Getenv("KIFF_ISSUER"), api)
	// KIFF is configured here; vendors are named by agents and servers, so
	// they are reached only at public addresses.
	hc := &http.Client{Timeout: 30 * time.Second}
	vendors := egress.Client(30 * time.Second)
	connectors, gated, err := buildConnectors(os.Getenv, func(name, reference, field string) func(context.Context) (string, error) {
		return bundle.Or(name, own(reference, field))
	}, bundle != nil, vendors)
	if err != nil {
		return nil, err
	}
	// Every instance answers Connect apps' first catalog page from the one
	// kept in the table, while it's fresh (composio.Client.Pages).
	if c, ok := connectors["composio"].(*composio.Client); ok {
		c.Pages = kv
		c.Files.Host = strings.TrimSpace(os.Getenv("PLANQUE_FILE_HOST"))
		if h := c.Files.Host; h != "" && (!fileHost.MatchString(h) || sharedStore.MatchString(h)) {
			return nil, errors.New("PLANQUE_FILE_HOST must be the one host the connection service keeps files on, its own and not one anybody can use: its name alone, in lower case")
		}
		c.Files.Seen = func(ctx context.Context, host string) {
			slog.InfoContext(ctx, "an app's file isn't opened: PLANQUE_FILE_HOST isn't set", slog.String("host", host))
		}
	}
	var doorSink door.Sink
	doorURL, doorSecret := strings.TrimSpace(os.Getenv("PLANQUE_DOOR_URL")), strings.TrimSpace(os.Getenv("PLANQUE_DOOR_SECRET"))
	if doorURL != "" || doorSecret != "" {
		u, err := url.Parse(doorURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (doorSecret == "" && bundle == nil) {
			return nil, errors.New("PLANQUE_DOOR_URL and PLANQUE_DOOR_SECRET (or PLANQUE_SECRET) must name the fixed HTTPS receiver and its secret")
		}
		reader := bundle.Or("door_secret", own(doorSecret, "secret"))
		doorSink = &door.HTTP{URL: doorURL, Secret: reader, Client: egress.Client(10 * time.Second)}
	}
	var eventSink door.EventSink
	if eventURL := strings.TrimSpace(os.Getenv("PLANQUE_EVENT_URL")); eventURL != "" {
		u, err := url.Parse(eventURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (doorSecret == "" && bundle == nil) {
			return nil, errors.New("PLANQUE_EVENT_URL must name the fixed HTTPS receiver, and PLANQUE_DOOR_SECRET (or PLANQUE_SECRET) the secret it's signed with")
		}
		reader := bundle.Or("door_secret", own(doorSecret, "secret"))
		eventSink = &door.HTTP{URL: eventURL, Secret: reader, Client: egress.Client(10 * time.Second)}
	}
	// The refund events a profile's case block names, for KIFF: its own
	// fixed HTTPS receiver and its own signing secret.
	var kiffEventSink door.EventSink
	kiffURL, kiffSecret := strings.TrimSpace(os.Getenv("PLANQUE_KIFF_EVENT_URL")), strings.TrimSpace(os.Getenv("PLANQUE_KIFF_EVENT_SECRET"))
	if kiffURL != "" || kiffSecret != "" {
		u, err := url.Parse(kiffURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (kiffSecret == "" && bundle == nil) {
			return nil, errors.New("PLANQUE_KIFF_EVENT_URL and PLANQUE_KIFF_EVENT_SECRET (or PLANQUE_SECRET) must name KIFF's fixed HTTPS receiver and its secret")
		}
		reader := bundle.Or("kiff_event_secret", own(kiffSecret, "secret"))
		kiffEventSink = &door.HTTP{URL: kiffURL, Secret: reader, Client: egress.Client(10 * time.Second)}
	}
	// KIFF's classing (POST /v1/classify) is signed with the same secret as
	// its events; with none, no tool is classed a read.
	var kiffEventSecret func(context.Context) (string, error)
	if kiffSecret != "" || bundle != nil {
		kiffEventSecret = bundle.Or("kiff_event_secret", own(kiffSecret, "secret"))
	}
	classifySigner, err := classifySecret(strings.TrimSpace(os.Getenv("PLANQUE_KIFF_CLASSIFY_SECRET")), kiffEventSecret, own)
	if err != nil {
		return nil, err
	}
	// The picture yes (pictures.go): tafs cloud's one read-only route, and
	// its own key, kept apart from every key that writes. Without both, no
	// account has the yes, so no picture of any kind is taken.
	var pictures *planque.Pictures
	picturesURL, picturesKey := strings.TrimSpace(os.Getenv("PLANQUE_PICTURES_URL")), strings.TrimSpace(os.Getenv("PLANQUE_PICTURES_KEY"))
	if picturesURL != "" || picturesKey != "" {
		u, err := url.Parse(picturesURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (picturesKey == "" && bundle == nil) {
			return nil, errors.New("PLANQUE_PICTURES_URL and PLANQUE_PICTURES_KEY (or PLANQUE_SECRET) must name tafs cloud's fixed HTTPS picture read and its key")
		}
		pictures = &planque.Pictures{URL: picturesURL, Key: bundle.Or("pictures_key", own(picturesKey, "key")), Client: egress.Client(5 * time.Second)}
	}
	// The hosted browser's Global Privacy Control (gpc.go): tafs cloud's
	// read of the account's yes, with the picture read's key, which tafs
	// cloud's route takes. That key opens two read-only routes now, the
	// picture yes and this one, and nothing that writes. Without both, no
	// session sends it.
	var gpc *planque.GPC
	if gpcURL := strings.TrimSpace(os.Getenv("PLANQUE_GPC_URL")); gpcURL != "" {
		u, err := url.Parse(gpcURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (picturesKey == "" && bundle == nil) {
			return nil, errors.New("PLANQUE_GPC_URL must name tafs cloud's fixed HTTPS read of the hosted browser's choice, with PLANQUE_PICTURES_KEY (or PLANQUE_SECRET) for its key")
		}
		gpc = &planque.GPC{URL: gpcURL, Key: bundle.Or("pictures_key", own(picturesKey, "key")), Client: egress.Client(5 * time.Second)}
	}
	// The browser worker (kiff/planque#86): where it listens, on a private
	// address, and the key it checks. Without both, no browser is offered.
	var browserWorker browser.Worker
	workerRaw, workerKey := strings.TrimSpace(os.Getenv("PLANQUE_BROWSER_URL")), strings.TrimSpace(os.Getenv("PLANQUE_BROWSER_KEY"))
	if workerRaw != "" || workerKey != "" {
		u, err := workerURL(workerRaw, workerKey)
		if err != nil {
			return nil, err
		}
		hc, err := workerHTTP(u.Scheme, os.Getenv("PLANQUE_BROWSER_PIN"))
		if err != nil {
			return nil, err
		}
		browserWorker = &browser.Client{URL: strings.TrimRight(u.String(), "/"), Key: workerKey, HTTP: hc}
	}
	// The tafs Chrome extension's released builds: only these pair and
	// connect, and with none the owner's own Chrome isn't offered.
	var chromeBuilds map[string]planque.ChromeBuild
	if path := os.Getenv("PLANQUE_CHROME_BUILDS_FILE"); path != "" {
		f, err := os.Open(path)
		if err != nil {
			return nil, errors.New("PLANQUE_CHROME_BUILDS_FILE: " + err.Error())
		}
		chromeBuilds, err = planque.ChromeBuildsFrom(f)
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	// The relay to the owner's own Chrome: planque's step key in KMS, and the
	// WebSocket API's management endpoint. Half a setting is a mistake.
	var chromeSigner stepkey.Signer
	var chromePoster wsapi.Poster
	stepKey, wsEndpoint := strings.TrimSpace(os.Getenv("PLANQUE_CHROME_STEP_KEY")), strings.TrimSpace(os.Getenv("PLANQUE_CHROME_WS_ENDPOINT"))
	if stepKey != "" || wsEndpoint != "" {
		if stepKey == "" || !strings.HasPrefix(wsEndpoint, "https://") {
			return nil, errors.New("PLANQUE_CHROME_STEP_KEY and PLANQUE_CHROME_WS_ENDPOINT must name the step key and the WebSocket API's https endpoint")
		}
		chromeSigner = stepkey.KMS{KeyID: stepKey, Client: &awsapi.Client{Service: "kms", Region: region,
			Target: "TrentService", JSONType: "application/x-amz-json-1.1", Creds: creds, RetryDropped: true}}
		chromePoster = wsapi.API{Endpoint: strings.TrimRight(wsEndpoint, "/"), Region: region, Creds: creds}
	}
	// Hand-over notes (hand_note.go): planque's hand-note key in KMS, never the
	// step key, and tafs cloud's https URL for them. Both or neither; with
	// neither, no note is sent.
	handNotes, err := handNotesFrom(os.Getenv("PLANQUE_HAND_KEY"), os.Getenv("PLANQUE_HANDS_URL"), stepKey, func(key string) stepkey.Signer {
		return stepkey.KMS{KeyID: key, Client: &awsapi.Client{Service: "kms", Region: region,
			Target: "TrentService", JSONType: "application/x-amz-json-1.1", Creds: creds, RetryDropped: true}}
	})
	if err != nil {
		return nil, err
	}
	// Which accounts planque's hosted browser is offered to: every one, a
	// few, or none (the default), whatever worker is configured.
	// A refused list pays nowhere and stops nothing else (PaySitesOrNone).
	paySites := planque.PaySitesOrNone(os.Getenv("PLANQUE_BROWSER_PAY_SITES"), nil)
	browserOffer, err := planque.BrowserOfferFrom(os.Getenv("PLANQUE_BROWSER_OFFER"), os.Getenv("PLANQUE_BROWSER_TENANTS"))
	if err != nil {
		return nil, err
	}
	// Which accounts the owner's Chrome is offered to: every one, a few, or
	// none (the default), whatever builds are listed.
	chromeOffer, err := planque.ChromeOfferFrom(os.Getenv("PLANQUE_CHROME_OFFER"), os.Getenv("PLANQUE_CHROME_TENANTS"))
	if err != nil {
		return nil, err
	}
	// The hosted browser's agent identity (Web Bot Auth): planque serves its
	// key directory; the worker signs with the same keys.
	// The key is read by reference, at start (PLANQUE_AGENT_KEYS_SECRET's
	// "keys"), never from planque's own environment. A key that can't be
	// read leaves the directory off and says so: the worker signs either way.
	agentOrigin, agentRef := strings.TrimSpace(os.Getenv("PLANQUE_AGENT_ORIGIN")), strings.TrimSpace(os.Getenv("PLANQUE_AGENT_KEYS_SECRET"))
	if (agentOrigin == "") != (agentRef == "") {
		return nil, errors.New("PLANQUE_AGENT_ORIGIN and PLANQUE_AGENT_KEYS_SECRET go together: the agent's https origin, and the secret holding its keys")
	}
	var agent *webbotauth.Signer
	if agentRef != "" {
		keys, kerr := own(agentRef, "keys")(context.Background())
		if kerr != nil {
			slog.Error("the agent's keys couldn't be read: its key directory stays off")
		} else if agent, err = webbotauth.FromSettings(agentOrigin, keys); err != nil {
			return nil, err
		}
	}
	neverUse, err := planque.NeverUseFrom(os.Getenv("PLANQUE_NEVER_USE"))
	if err != nil {
		return nil, err
	}
	testTenants, err := planque.ManagedTestTenantsFrom(os.Getenv("PLANQUE_MANAGED_TEST_TENANTS"))
	if err != nil {
		return nil, errors.New("PLANQUE_MANAGED_TEST_TENANTS " + err.Error())
	}
	ownTenants, err := planque.ManagedTestTenantsFrom(os.Getenv("PLANQUE_OWN_CLIENT_TENANTS"))
	if err != nil {
		return nil, errors.New("PLANQUE_OWN_CLIENT_TENANTS " + err.Error())
	}
	proofTenants, err := planque.ManagedTestTenantsFrom(os.Getenv("PLANQUE_PROOF_TEST_TENANTS"))
	if err != nil {
		return nil, errors.New("PLANQUE_PROOF_TEST_TENANTS " + err.Error())
	}
	// KIFF's proof monitor, when set, is the only source of proved marks. Half
	// a setting is a mistake, never a silent fall back to the shipped file. Its
	// read-only token is read from planque's one secret (proof_state_token)
	// first, and from PLANQUE_PROOF_STATE_TOKEN while the secret lacks it, so
	// moving it there takes nothing away.
	proofState, err := proofStateFrom(os.Getenv("PLANQUE_PROOF_STATE_URL"), os.Getenv("PLANQUE_PROOF_STATE_TOKEN"), bundle)
	if err != nil {
		return nil, err
	}
	// Thune's single-use cards (thune_cards.go), in test mode only: on with
	// PLANQUE_ISSUING=test and a test cardholder, the key read once, at
	// start, from planque's one secret (issuing_test_key), else from its own
	// (PLANQUE_ISSUING_SECRET's "key"). A live key, or a key that can't be
	// read, stops start-up: planque never runs believing it can make a card
	// it can't.
	cards, err := issuingFrom(os.Getenv("PLANQUE_ISSUING"), os.Getenv("PLANQUE_ISSUING_CARDHOLDER"),
		bundle.Or("issuing_test_key", own(strings.TrimSpace(os.Getenv("PLANQUE_ISSUING_SECRET")), "key")))
	if err != nil {
		return nil, err
	}
	// The tenants with their own connected test account
	// (PLANQUE_ISSUING_ACCOUNTS, "tenant=acct_…:ich_…" comma-separated):
	// their cards are made there, never on the platform's. Account and
	// cardholder ids, no secret. Set without Issuing on, start-up stops.
	issuingAccounts, err := issuingAccountsFrom(os.Getenv("PLANQUE_ISSUING_ACCOUNTS"), cards != nil)
	if err != nil {
		return nil, err
	}
	// planque-pay (deploy/pay/aws.sh sets these): one ECS task per Thune
	// payment, and the two roles its routes serve. Unset, no payment runs.
	pay, err := payFrom(os.Getenv("PLANQUE_PAY_CLUSTER"), os.Getenv("PLANQUE_PAY_TASK_DEF"), os.Getenv("PLANQUE_PAY_SUBNETS"),
		os.Getenv("PLANQUE_PAY_SECURITY_GROUP"), os.Getenv("PLANQUE_PAY_ROLE"), os.Getenv("PLANQUE_PAY_PROXY_ROLE"),
		&awsapi.Client{Service: "ecs", Region: region, Target: "AmazonEC2ContainerServiceV20141113", JSONType: "application/x-amz-json-1.1", Creds: creds})
	if err != nil {
		return nil, err
	}
	// The secrets the settings name, each checked hourly that it can still
	// be read (checkSecrets): a deleted one shows within the hour.
	secretChecks := map[string]func(context.Context) error{}
	for _, name := range []string{"PLANQUE_SECRET", "PLANQUE_COMPOSIO_SECRET", "PLANQUE_DOOR_SECRET", "PLANQUE_KIFF_EVENT_SECRET", "PLANQUE_PICTURES_KEY", "PLANQUE_EVAL_CONNECTOR_SECRET", "PLANQUE_KIFF_CLASSIFY_SECRET"} {
		if reference := strings.TrimSpace(os.Getenv(name)); reference != "" {
			secretChecks[name] = secretstore.Readable(secretsAPI, reference)
		}
	}
	srv := &planque.Server{
		Secrets:            secretChecks,
		Pay:                pay.runner,
		PayRole:            pay.role,
		PayProxyRole:       pay.proxyRole,
		Issuing:            cards,
		IssuingAccounts:    issuingAccounts,
		ProofState:         proofState,
		ManagedTestTenants: testTenants,
		ProofTestTenants:   proofTenants,
		NeverUse:           neverUse,
		OwnClientTenants:   ownTenants,
		DigestV2:           os.Getenv("PLANQUE_DIGEST") == "v2",
		LiveIndex:          os.Getenv("PLANQUE_LIVE_GSI") == "on",
		LiveListTest:       os.Getenv("PLANQUE_LIVE_LIST") == "test",
		PictureHosts:       os.Getenv("PLANQUE_PICTURE_HOSTS") == "on",
		Browser:            browserWorker,
		BrowserOffer:       browserOffer,
		ChromeBuilds:       chromeBuilds,
		ChromeOffer:        chromeOffer,
		Agent:              agent,
		ChromeScreenshots:  strings.TrimSpace(os.Getenv("PLANQUE_CHROME_SCREENSHOTS")) == "on",
		HostedScreenshots:  strings.TrimSpace(os.Getenv("PLANQUE_HOSTED_SCREENSHOTS")) == "on",
		Pictures:           pictures,
		GPC:                gpc,
		// The hand-over's tools, offered to new Chrome connections only: on
		// unless PLANQUE_CHROME_HAND=off (chromeHandOn).
		ChromeHand: chromeHandOn(os.Getenv("PLANQUE_CHROME_HAND")),
		ChromeFull: strings.TrimSpace(os.Getenv("PLANQUE_CHROME_FULL")) == "on",
		HostedHand: os.Getenv("PLANQUE_HOSTED_HAND") == "on",
		Watch:      os.Getenv("PLANQUE_WATCH") == "on",
		// browse_look, pictures of a page for the model: on only when set to
		// on, and then only on a grant the owner signed with browser.look.
		Look: strings.TrimSpace(os.Getenv("PLANQUE_LOOK")) == "on",
		// browse_product, a product page's own facts for a pick: on only
		// when set to on, and then only on an ask that names it.
		Product: strings.TrimSpace(os.Getenv("PLANQUE_PRODUCT")) == "on",
		// Paying in the hosted browser: on only when set to on.
		BrowserPay:   strings.TrimSpace(os.Getenv("PLANQUE_BROWSER_PAY")) == "on",
		KIFFSwitches: strings.TrimSpace(os.Getenv("PLANQUE_KIFF_SWITCHES")) == "on",
		PickedFiles:  strings.TrimSpace(os.Getenv("PLANQUE_PICKED_FILES")) == "on",
		BrowserHolds: strings.TrimSpace(os.Getenv("PLANQUE_BROWSER_HOLDS")) == "on",
		Picker: planque.PickerConfig{APIKey: strings.TrimSpace(os.Getenv("PLANQUE_GOOGLE_PICKER_KEY")),
			AppID: strings.TrimSpace(os.Getenv("PLANQUE_GOOGLE_PROJECT_NUMBER"))},
		// The only shops it pays at: test merchants until a real one is listed.
		BrowserPaySites: paySites,
		// Sessions per account in the hosted browser: 1 to 3, 1 unset.
		BrowserSessions: browserSessions,
		// The pool's setter, which alone sets the worker's task count:
		// unset, the count stays what the deploy gave it.
		BrowserSetter: browserSetter,
		// One hosted session at a time across accounts, a site's spacing
		// handed from each to the next: what lets the browser worker run a
		// second task, kept warm (deploy/browserworker/aws.sh, BROWSER_TASKS).
		BrowserWarm: strings.TrimSpace(os.Getenv("PLANQUE_BROWSER_WARM")) == "on",
		// The accounts whose hosted browser keeps downloads, listed.
		BrowserDownloads: refundTenants(os.Getenv("PLANQUE_BROWSER_DOWNLOADS")),
		// The accounts whose calls are refused on a pin difference: tenants:a,b, or all.
		EnforcePins: tenantsOrAll(os.Getenv("PLANQUE_ENFORCE_PINS")),
		// The accounts whose sign-ins ask a reviewed server (Qonto) for every
		// scope it lists: tenants:a,b, or all.
		FullScopes: tenantsOrAll(os.Getenv("PLANQUE_FULL_SCOPES")),
		// Qonto is the owner's only: PLANQUE_FULL_SCOPES' own tenants, never "all".
		QontoTenants: namedTenants(tenantsOrAll(os.Getenv("PLANQUE_FULL_SCOPES"))),
		// Qonto for every account: only with the owner's yes.
		QontoAllAccounts: strings.TrimSpace(os.Getenv("PLANQUE_QONTO_ALL_ACCOUNTS")) == "on",
		// The reviewed fixed pages the sign-in health check opens, by site.
		HealthPages: planque.ReviewedHealthPages(),
		// The seller's Stripe profile read with a checkout, when on.
		StripeProfiles: os.Getenv("PLANQUE_STRIPE_PROFILE") == "on",
		// A sealed fill in the owner's Chrome, off unless turned on.
		SealedFill:   os.Getenv("PLANQUE_SEALED_FILL") == "on",
		ChromeSigner: chromeSigner,
		ChromePoster: chromePoster,
		HandNotes:    handNotes,
		// The wake's VAPID contact: planque's own public address. Its key is planque's own (chrome_vapid.go).
		VAPIDSubject:  base,
		DoorSink:      doorSink,
		EventSink:     eventSink,
		KIFFEventSink: kiffEventSink,
		// The reviewed Stripe refunds profile, off unless turned on.
		StripeRefunds:        os.Getenv("PLANQUE_STRIPE_REFUNDS") == "on",
		StripeRefundsTenants: refundTenants(os.Getenv("PLANQUE_STRIPE_REFUNDS")),
		Connectors:           connectors,
		GatedConnectors:      gated,
		BaseURL:              base,
		AppReturn:            appReturn,
		SignInReader:         signInReader(os.Getenv("PLANQUE_SIGNIN_READER_SHA256")),
		// tafs cloud's key for the kept product reads: only from the
		// bundle's part tafs_products, read again each minute, so a new key
		// is taken without a restart. No bundle, no part: the route answers 503.
		ProductsKeys: productsKeys(bundle),
		KV:           kv,
		Sealer:       sealer,
		KIFF:         &kiff.Client{API: api, Gateway: cmp.Or(os.Getenv("KIFF_GATEWAY"), "https://mcp.kiff.dev"), HTTP: hc, ClassifySecret: classifySigner},
		Permits: &permit.Verifier{Issuer: issuer, Keys: &permit.JWKS{
			URL: cmp.Or(os.Getenv("KIFF_JWKS_URL"), issuer+"/.well-known/kiff-permit-keys.json"), HTTP: hc}},
		OAuth:                  &oauth.Client{HTTP: vendors},
		MCP:                    &mcp.Client{HTTP: vendors},
		REST:                   &rest.Client{HTTP: vendors},
		Logger:                 logger,
		WindowRequired:         strings.EqualFold(strings.TrimSpace(os.Getenv("PLANQUE_WINDOW_REQUIRED")), "true"),
		ComputerWindowRequired: strings.EqualFold(strings.TrimSpace(os.Getenv("PLANQUE_COMPUTER_WINDOW_REQUIRED")), "true"),
		CatalogEntries:         catalog,
		CatalogOperators:       operators,
		ServerApps:             serverApps,
		DescriberServers:       describerServers,
		Applications:           applications,
		ApplicationCredentials: applicationCredentials,
	}
	// The evidence pictures, sealed in planque's table: on only when set.
	if os.Getenv("PLANQUE_EVIDENCE") == "on" {
		srv.Evidence = srv.SealedEvidence()
	}
	// Whether picked files are on, and whether the picker they need is set:
	// on with no picker, a new Sheets sign-in is refused, never widened.
	logger.Info("planque picked files", slog.Bool("picked_files", srv.PickedFiles),
		slog.Bool("picker_set", srv.Picker.APIKey != "" && srv.Picker.AppID != ""))
	return srv, nil
}

// browserSetterFrom reads PLANQUE_BROWSER_SETTER, the pool setter's
// function name (cmd/browsersetter): unset, there's none. A setter needs the
// warm browser (PLANQUE_BROWSER_WARM=on), since only it keeps a site's
// spacing across the worker's tasks.
func browserSetterFrom(fn, warm, region string, creds func() (awsapi.Credentials, error)) (planque.Invoker, error) {
	fn = strings.TrimSpace(fn)
	if fn == "" {
		return nil, nil
	}
	if strings.TrimSpace(warm) != "on" {
		return nil, errors.New("PLANQUE_BROWSER_SETTER needs PLANQUE_BROWSER_WARM=on: more than one worker task keeps a site's spacing only through planque's warm browser")
	}
	for _, c := range fn {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return nil, fmt.Errorf("PLANQUE_BROWSER_SETTER is %q: a function's name, letters, digits, - and _", fn)
		}
	}
	return &awsapi.Invoker{Function: fn, Region: region, Creds: creds}, nil
}

// browserSessionsFrom reads PLANQUE_BROWSER_SESSIONS: unset is 1, and 1 to
// 3 are taken; anything else stops planque, so a typo never runs more.
func browserSessionsFrom(v string) (int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 3 {
		return 0, fmt.Errorf("PLANQUE_BROWSER_SESSIONS is %q: sessions per account are 1, 2 or 3", v)
	}
	return n, nil
}

// chromeHandOn reads PLANQUE_CHROME_HAND: the hand-over is on by default,
// now that KIFF's Coach names its tools for the person's own step (kiff/agents
// browse_hand words, tafs a-browser-taf@3). Only "off" turns it off, so a
// typo never turns it off by accident and the env can still stop it at once.
// handNotesFrom is planque's hand notes from PLANQUE_HAND_KEY and
// PLANQUE_HANDS_URL: both or neither, the key never the Chrome step key, the
// URL https. Neither is nil: no note is sent.
func handNotesFrom(key, rawURL, stepKey string, signer func(string) stepkey.Signer) (*planque.HandNotes, error) {
	key = strings.TrimSpace(key)
	url, err := planque.HandNotesURL(rawURL)
	if err != nil {
		return nil, err
	}
	if key == "" && url == "" {
		return nil, nil
	}
	if key == "" || url == "" {
		return nil, errors.New("PLANQUE_HAND_KEY and PLANQUE_HANDS_URL go together: the hand-note key and tafs cloud's https URL, or neither")
	}
	if key == strings.TrimSpace(stepKey) {
		return nil, errors.New("PLANQUE_HAND_KEY is the hand-note key, never the Chrome step key")
	}
	return &planque.HandNotes{URL: url, Signer: signer(key)}, nil
}

func chromeHandOn(v string) bool {
	return strings.TrimSpace(v) != "off"
}

// tenantsOrAll reads a list of accounts: "all" is every account ("*"),
// tenants:<id>[,<id>] the accounts listed; anything else lists none, so a
// typo turns nothing on.
func tenantsOrAll(v string) map[string]bool {
	if strings.TrimSpace(v) == "all" {
		return map[string]bool{"*": true}
	}
	return refundTenants(v)
}

// refundTenants reads PLANQUE_STRIPE_REFUNDS=tenants:<id>[,<id>]: the
// accounts offered the Stripe refunds profile. Anything else lists none.
func refundTenants(v string) map[string]bool {
	list, ok := strings.CutPrefix(strings.TrimSpace(v), "tenants:")
	if !ok {
		return nil
	}
	out := map[string]bool{}
	for _, t := range strings.Split(list, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out[t] = true
		}
	}
	return out
}

// productsKeysPart is the bundle part that holds tafs cloud's key for the
// kept product reads: one key, or a JSON list of the one in use and the next.
const productsKeysPart = "tafs_products"

// productsKeys reads tafs cloud's product keys from the bundle (Keys: a
// string or a list), or nothing without a bundle.
func productsKeys(bundle *secretstore.Bundle) func(context.Context) (string, error) {
	if bundle == nil {
		return nil
	}
	return bundle.Keys(productsKeysPart)
}

// signInReader is the sign-in reader key's SHA-256 from its hex, or none when
// it isn't 64 lowercase hex characters.
func signInReader(h string) []byte {
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != 32 || strings.ToLower(h) != h {
		return nil
	}
	return b
}

// proofStateFrom is the reader for KIFF's proof state at rawURL: its token
// from bundle's proof_state_token, else token (PLANQUE_PROOF_STATE_TOKEN).
// No address and no token is no reader; an address with no token anywhere,
// a token with no address, or an address that isn't KIFF's is refused.
func proofStateFrom(rawURL, token string, bundle *secretstore.Bundle) (*planque.ProofState, error) {
	rawURL, token = strings.TrimSpace(rawURL), strings.TrimSpace(token)
	if rawURL == "" && token == "" {
		return nil, nil
	}
	var fallback func(context.Context) (string, error)
	if token != "" {
		fallback = func(context.Context) (string, error) { return token, nil }
	}
	var p *planque.ProofState
	if rawURL != "" && (bundle != nil || fallback != nil) {
		p = planque.NewProofStateFrom(rawURL, bundle.Or("proof_state_token", fallback))
	}
	if p == nil {
		return nil, errors.New("PLANQUE_PROOF_STATE_URL must name KIFF's proof state (https), with its read-only token in PLANQUE_SECRET (proof_state_token) or PLANQUE_PROOF_STATE_TOKEN")
	}
	return p, nil
}

// issuingFrom is the Issuing client PLANQUE_ISSUING asks for: none unset;
// with "test", one made from the key read now and the test cardholder.
// issuing.New refuses any key that isn't a test key. Anything else is an
// error, never a silent "no cards".
func issuingFrom(mode, cardholder string, key func(context.Context) (string, error)) (*issuing.Client, error) {
	switch strings.TrimSpace(mode) {
	case "":
		return nil, nil
	case "test":
	default:
		return nil, fmt.Errorf("PLANQUE_ISSUING is %q: only test (or unset) is accepted; there are no live cards", mode)
	}
	if strings.TrimSpace(cardholder) == "" {
		return nil, errors.New("PLANQUE_ISSUING=test needs PLANQUE_ISSUING_CARDHOLDER, the test cardholder's id")
	}
	if key == nil {
		return nil, errors.New("PLANQUE_ISSUING=test needs the key: issuing_test_key in PLANQUE_SECRET, or PLANQUE_ISSUING_SECRET")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	k, err := key(ctx)
	if err != nil {
		return nil, fmt.Errorf("PLANQUE_ISSUING=test: the key couldn't be read: %w", err)
	}
	return issuing.New(strings.TrimSpace(k), strings.TrimSpace(cardholder))
}

// paySettings is planque-pay as start-up read it.
type paySettings struct {
	runner          planque.PayRunner
	role, proxyRole string
}

// payFrom is planque-pay from its settings: none when the cluster is unset;
// every setting when it's set, or start-up stops.
func payFrom(cluster, taskDef, subnets, group, role, proxyRole string, ecs planque.JSONAPI) (paySettings, error) {
	cluster = strings.TrimSpace(cluster)
	if cluster == "" {
		return paySettings{}, nil
	}
	var nets []string
	for _, s := range strings.Split(subnets, ",") {
		if s = strings.TrimSpace(s); s != "" {
			nets = append(nets, s)
		}
	}
	isRole := func(v string) bool { return strings.HasPrefix(v, "arn:aws:iam::") && strings.Contains(v, ":role/") }
	if strings.TrimSpace(taskDef) == "" || len(nets) == 0 || strings.TrimSpace(group) == "" || !isRole(role) || !isRole(proxyRole) {
		return paySettings{}, errors.New("PLANQUE_PAY_CLUSTER needs PLANQUE_PAY_TASK_DEF, PLANQUE_PAY_SUBNETS, PLANQUE_PAY_SECURITY_GROUP and the two role ARNs, PLANQUE_PAY_ROLE and PLANQUE_PAY_PROXY_ROLE")
	}
	return paySettings{
		runner: &planque.ECSRunner{API: ecs, Cluster: cluster, TaskDefinition: strings.TrimSpace(taskDef), Container: "pay",
			Subnets: nets, SecurityGroups: []string{strings.TrimSpace(group)}},
		role: strings.TrimSpace(role), proxyRole: strings.TrimSpace(proxyRole),
	}, nil
}

// issuingAccountsFrom reads PLANQUE_ISSUING_ACCOUNTS: "tenant=acct_…:ich_…"
// pairs, comma-separated, one account per tenant. Unset is none; set while
// Issuing is off, or malformed, is an error.
func issuingAccountsFrom(v string, on bool) (map[string]issuing.Account, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	if !on {
		return nil, errors.New("PLANQUE_ISSUING_ACCOUNTS is set but PLANQUE_ISSUING isn't test: no card can be made on them")
	}
	out := map[string]issuing.Account{}
	probe := &issuing.Client{}
	for _, pair := range strings.Split(v, ",") {
		tenant, ids, ok := strings.Cut(strings.TrimSpace(pair), "=")
		acct, holder, ok2 := strings.Cut(ids, ":")
		a := issuing.Account{ID: strings.TrimSpace(acct), Cardholder: strings.TrimSpace(holder)}
		tenant = strings.TrimSpace(tenant)
		if !ok || !ok2 || tenant == "" {
			return nil, fmt.Errorf("PLANQUE_ISSUING_ACCOUNTS: %q isn't tenant=acct_…:ich_…", pair)
		}
		if _, err := probe.OnAccount(a); err != nil {
			return nil, fmt.Errorf("PLANQUE_ISSUING_ACCOUNTS: %q: %w", pair, err)
		}
		if _, dup := out[tenant]; dup {
			return nil, fmt.Errorf("PLANQUE_ISSUING_ACCOUNTS: tenant %q twice", tenant)
		}
		out[tenant] = a
	}
	return out, nil
}

// namedTenants are the tenants a list names, "all" left out: a setting meant
// for every account never opens what's for named accounts only.
func namedTenants(m map[string]bool) map[string]bool {
	out := map[string]bool{}
	for t, on := range m {
		if on && t != "*" {
			out[t] = true
		}
	}
	return out
}

// workerURL is the browser worker's address as planque starts with it: https
// only, a host, no user, query or fragment, and its key. Plain http is
// refused: the worker has been reached by TLS with its key pinned since
// 9 Dec, and over http typed text, pages and sign-ins would cross the network
// readable.
func workerURL(raw, key string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || key == "" {
		return nil, errors.New("PLANQUE_BROWSER_URL and PLANQUE_BROWSER_KEY must name the browser worker and the key it checks")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return nil, errors.New("PLANQUE_BROWSER_URL must be https: the browser worker is reached by TLS with its key pinned (PLANQUE_BROWSER_PIN), never over plain http")
	}
	u.Scheme = "https"
	return u, nil
}

// workerHTTP is planque's client to the browser worker, over https only: the
// worker's key must be pinned (PLANQUE_BROWSER_PIN: its SPKI SHA-256, hex,
// two comma-separated through a key's rotation), and no other key is
// reached.
func workerHTTP(scheme, pins string) (*http.Client, error) {
	var list []string
	for _, p := range strings.Split(pins, ",") {
		if p = strings.TrimSpace(p); p != "" {
			list = append(list, strings.ToLower(p))
		}
	}
	if !strings.EqualFold(scheme, "https") {
		return nil, errors.New("PLANQUE_BROWSER_URL must be https: the browser worker is reached by TLS with its key pinned, never over plain http")
	}
	if len(list) == 0 || len(list) > 2 {
		return nil, errors.New("an https PLANQUE_BROWSER_URL needs PLANQUE_BROWSER_PIN: the worker's key's SPKI SHA-256, hex, one, or two through a rotation")
	}
	return browser.PinnedHTTP(list, 90*time.Second)
}
