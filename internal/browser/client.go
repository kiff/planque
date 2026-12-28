package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kiff/planque/internal/trace"
)

// Client is planque's Worker over the browser worker's API (the worker
// is internal/browserworker, run next to planque). Every request carries
// the shared key; a session is one call's.
type Client struct {
	// URL is the worker, without a trailing slash.
	URL string
	// Key is the shared key the worker checks (its SHA-256 is configured there).
	Key string
	// Lookup resolves the worker's name to its tasks' addresses (the
	// name's A records); nil, the system's resolver. A URL that names an
	// address is that one task.
	Lookup func(ctx context.Context, host string) ([]string, error)
	// HTTP reaches the worker: a private address, so not planque's egress
	// client. Nil, a default with a timeout.
	HTTP *http.Client
}

// KeyHeader carries the shared key: the same name the worker reads.
const KeyHeader = "Planque-Worker-Key"

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

// headers sets what every request to the worker carries: the shared key,
// and the request's trace onward to planque's own worker (ids only).
func (c *Client) headers(ctx context.Context, req *http.Request) {
	req.Header.Set(KeyHeader, c.Key)
	if tp := trace.Header(ctx); tp != "" {
		req.Header.Set(trace.HeaderName, tp)
	}
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	return c.doAt(ctx, strings.TrimRight(c.URL, "/"), method, path, in, out)
}

// workerError is the worker's answer to a request it didn't serve.
type workerError struct {
	status int
	msg    string
}

func (e *workerError) Error() string { return e.msg }

// Is makes a worker's busy answer (503, its ErrWorkerBusy words) the
// ErrWorkerBusy it is: errors.Is(err, ErrWorkerBusy).
func (e *workerError) Is(target error) bool {
	return target == ErrWorkerBusy && e.status == http.StatusServiceUnavailable && e.msg == ErrWorkerBusy.Error()
}

// ErrWorkerBusy is the worker refusing a session's start because it already
// runs its most: a task that served its one session and is ending, a fresh
// task still keeping a site's spacing (its first minute), or a task being
// stopped. It's a wait for the next task, never the browser being down; the
// worker answers it as 503 with these words (browserworker.ErrBusy is this).
var ErrWorkerBusy = errors.New("the browser worker is busy: every session is in use")

// unavailable says the task didn't take the request: it's busy with its one
// session, it couldn't start one, or it's a fresh one still keeping a site's
// spacing (SettlingError). Another task may.
func unavailable(err error) bool {
	var we *workerError
	var se *SettlingError
	return errors.As(err, &we) && we.status == http.StatusServiceUnavailable || errors.As(err, &se)
}

// ErrUnreachable: the browser worker couldn't be reached at all (its name
// has no address, or no task answered). Its words stay "the browser worker
// couldn't be reached: …".
var ErrUnreachable = errors.New("the browser worker couldn't be reached")

// ErrNotSent marks a request that never reached a task: the worker's name had
// no address, or no connection was made. Its words are the cause's own, after
// ErrUnreachable's. A request that failed after it was sent (a timeout, or a
// connection dropped while its answer was read) isn't ErrNotSent: its task
// may have taken it.
var ErrNotSent = errors.New("the request never reached a task")

// notSent is a cause that left the request unsent (errors.Is ErrNotSent).
type notSent struct{ err error }

func (e notSent) Error() string        { return e.err.Error() }
func (e notSent) Unwrap() error        { return e.err }
func (e notSent) Is(target error) bool { return target == ErrNotSent }

// neverSent says a client's error came before any connection was made: a
// dial that failed (no listener, no route, a name that didn't resolve).
func neverSent(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// SettlingError is a start or health check no task took because a fresh
// one-session worker is still keeping a site's spacing from the session
// before it (browserworker's NotBefore): nothing was started, and a start
// may be taken after RetryAfter seconds. It's a wait, never a failure.
type SettlingError struct {
	RetryAfter int
}

// Is makes a settling task a busy one too (errors.Is(err, ErrWorkerBusy)):
// both are a wait for a task, never the browser being down. A caller that
// can say how long checks for SettlingError first.
func (e *SettlingError) Is(target error) bool { return target == ErrWorkerBusy }

func (e *SettlingError) Error() string {
	return fmt.Sprintf("the browser worker is getting ready: a fresh worker keeps a site's spacing first (%d s left)", e.RetryAfter)
}

// NotReady says a start found no task ready to take it, so it can be sent
// again: every task busy, a fresh one still settling, or none reached before
// anything was sent (ErrNotSent). Right after a one-session worker ends, its
// next one is starting, so this is how that gap looks; a worker that is down
// looks the same, which only waiting tells apart. A start that failed after
// it was sent is not: its task may have started the session, and sending it
// again would start a second one.
func NotReady(err error) bool {
	return unavailable(err) || errors.Is(err, ErrNotSent)
}

// tasks are the worker's tasks, each as a base URL, in the order the name
// gave them: one when the URL names an address.
func (c *Client) tasks(ctx context.Context) ([]string, error) {
	base := strings.TrimRight(c.URL, "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, errors.New("the browser worker's URL isn't one")
	}
	host := u.Hostname()
	if net.ParseIP(host) != nil {
		return []string{base}, nil
	}
	lookup := c.Lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}
	addrs, err := lookup(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, notSent{err})
	}
	var out []string
	for _, a := range addrs {
		if net.ParseIP(a) == nil {
			continue
		}
		t := *u
		t.Host = hostPort(a, u.Port())
		out = append(out, t.String())
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, notSent{errors.New("its name has no address")})
	}
	return out, nil
}

func hostPort(addr, port string) string {
	if port != "" {
		return net.JoinHostPort(addr, port)
	}
	if strings.Contains(addr, ":") {
		return "[" + addr + "]"
	}
	return addr
}

// onFreeTask sends a request that takes a task (a session's start, a health
// check) to each of the worker's tasks in turn until one takes it: a task
// busy with its one session answers 503, and another may be free. It
// answers the base of the task that took it.
func (c *Client) onFreeTask(ctx context.Context, send func(base string) error) (string, error) {
	bases, err := c.tasks(ctx)
	if err != nil {
		return "", err
	}
	// A task still settling is the one to wait for: when no task takes the
	// request, the soonest one's wait is the answer.
	var soonest *SettlingError
	for _, b := range bases {
		if err = send(b); err == nil {
			return b, nil
		} else if !unavailable(err) {
			return "", err
		}
		var se *SettlingError
		if errors.As(err, &se) && (soonest == nil || se.RetryAfter < soonest.RetryAfter) {
			soonest = se
		}
	}
	if soonest != nil {
		return "", soonest
	}
	return "", err
}

func (c *Client) doAt(ctx context.Context, base, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return err
	}
	c.headers(ctx, req)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http().Do(req)
	if err != nil {
		if neverSent(err) {
			err = notSent{err}
		}
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var e struct {
			Error      string    `json:"error"`
			RetryAfter int       `json:"retry_after"`
			Method     string    `json:"method"`
			Origin     string    `json:"origin"`
			Passed     bool      `json:"passed"`
			Hold       string    `json:"hold"`
			Digest     string    `json:"digest"`
			Mark       *FormMark `json:"mark"`
			Unshown    string    `json:"unshown"`
			Wall       string    `json:"wall"`
			Settling   int       `json:"settling"`
			Plain      bool      `json:"plain"`
			Status     int       `json:"status"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Settling > 0 && res.StatusCode == http.StatusServiceUnavailable {
			return &SettlingError{RetryAfter: e.Settling}
		}
		if e.Plain && res.StatusCode == http.StatusConflict && e.Error != "" {
			return &PlainReadError{Code: e.Error, Status: e.Status}
		}
		if refused := StepRefusal(e.Error, e.Wall); refused != nil && res.StatusCode == http.StatusConflict {
			return refused
		}
		if e.RetryAfter > 0 {
			return &PacedError{RetryAfter: e.RetryAfter}
		}
		if e.Error == CodeHeldSend {
			return &HeldSendError{Method: e.Method, Origin: e.Origin, Passed: e.Passed, Hold: e.Hold, Digest: e.Digest, Mark: e.Mark, Unshown: e.Unshown}
		}
		if e.Error == ErrResting.Error() {
			return ErrResting
		}
		if held := HeldError(e.Error); held != nil {
			return held
		}
		if e.Error == "" {
			e.Error = fmt.Sprintf("the browser worker answered %d", res.StatusCode)
		}
		return &workerError{status: res.StatusCode, msg: e.Error}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// Contract is the version of the worker's API that this planque speaks:
// what /sessions takes, and the routes it calls. The worker reports its own
// at GET /contract (keyed); a worker older than planque refuses what planque
// sends (a field it doesn't know is a bad body), so planque reads it to say
// so and its deploy checks it. 2: /sessions takes downloads, and /contract
// exists. 3: /sessions takes page_hosts. Raise it whenever the worker must
// change before planque may send something new.
const Contract = 3

// TreeContract is the worker contract that has the structured read:
// /sessions/{id}/tree and /sessions/{id}/view. A worker that reports less
// still serves every other call; planque answers a structured step on it
// as the browser being unavailable, so the read rolls out with the worker,
// not before it.
const TreeContract = 4

// PictureContract is the worker contract that takes a covered picture of a
// page (/sessions/{id}/picture, look.go). planque offers browse_look only on
// a worker that reports it.
const PictureContract = 5

// PaceContract is the worker contract that takes a session's pace at its
// start (Start.Pace, HealthCheck.Pace) and gives it back at its close: the
// warm browser hands a site's spacing from one task to the next with it.
const PaceContract = 6

// FenceContract is the worker contract that holds every act's sends (a
// request that isn't a GET or HEAD, or one with a body) and answers a step
// that tried with held_send.
const FenceContract = 7

// GPCContract is the worker contract that takes Start.GPC: Global Privacy
// Control in a session's tabs. planque asks for it only of a worker that
// reports it, since an older one refuses the field.
const GPCContract = 9

// ProductDataContract is the worker contract that takes Start.Plain: a
// session that runs no browser and reads a product page's structured data
// by plain GET (browse_product_data). planque offers browse_product_data only on a
// worker that reports it.
const ProductDataContract = 10

// ProductCatalogContract is the worker contract that takes Start.Catalog: a
// plain session that reads a product from its shop's own public catalog
// (browse_product_data with catalog). planque asks for one only of a worker
// that reports it.
const ProductCatalogContract = 11

// WorkerContract is the contract the worker reports: 0 for a worker that
// predates GET /contract (it answers 404), which is older than any planque
// that asks.
func (c *Client) WorkerContract(ctx context.Context) (int, error) {
	n, _, err := c.WorkerBuild(ctx)
	return n, err
}

// WorkerCommit is the commit the worker was built from, set at build
// (deploy/browserworker/Dockerfile, -X); "" in a build that didn't set it.
var WorkerCommit = ""

// WorkerBuild is the worker's contract and the commit it was built from
// ("" from a worker too old to say).
func (c *Client) WorkerBuild(ctx context.Context) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.URL, "/")+"/contract", nil)
	if err != nil {
		return 0, "", err
	}
	c.headers(ctx, req)
	res, err := c.http().Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("the browser worker couldn't be reached: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return 0, "", nil
	}
	if res.StatusCode != http.StatusOK {
		return 0, "", fmt.Errorf("the browser worker answered %d", res.StatusCode)
	}
	var out struct {
		Contract int    `json:"contract"`
		Commit   string `json:"commit"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<10)).Decode(&out); err != nil {
		return 0, "", err
	}
	return out.Contract, out.Commit, nil
}

// Start begins a session on the worker.
func (c *Client) Start(ctx context.Context, start Start) (Session, error) {
	var out struct {
		Session string `json:"session"`
	}
	in := map[string]any{"grant": start.Grant, "sites": start.Sites}
	// Downloads only when asked: a worker older than it refuses the field,
	// and it's on only for the accounts that take files.
	if start.Downloads {
		in["downloads"] = true
	}
	// Page hosts likewise: only a worker of contract 3 takes them, and
	// planque gives them only to one (Server.pageHostsFor).
	if len(start.PageHosts) > 0 {
		in["page_hosts"] = start.PageHosts
	}
	// A held send kept for the person likewise: only a worker of
	// HoldContract takes it, and planque asks for it only of one.
	if start.HoldSends {
		in["hold_sends"] = true
	}
	// Global Privacy Control likewise: only a worker of GPCContract takes
	// it, and planque asks for it only of one, with the account's yes.
	if start.GPC {
		in["gpc"] = true
	}
	// A plain session likewise: only a worker of ProductDataContract takes
	// it, and planque asks for one only of such a worker.
	if start.Plain {
		in["plain"] = true
	}
	// And a catalog read: only a worker of ProductCatalogContract takes it.
	if start.Catalog {
		in["catalog"] = true
	}
	if len(start.State) > 0 {
		in["state"] = json.RawMessage(start.State)
	}
	// Whose sign-in the state holds likewise: only a worker of
	// NoSignInContract takes it.
	if start.NoSignIn {
		in["no_sign_in"] = true
	}
	// The pace only when there is one: a worker older than it refuses the
	// field, and planque hands one only with its warm browser on.
	if len(start.Pace) > 0 {
		in["pace"] = start.Pace
	}
	base, err := c.onFreeTask(ctx, func(base string) error {
		return c.doAt(ctx, base, http.MethodPost, "/sessions", in, &out)
	})
	if err != nil {
		return nil, err
	}
	if out.Session == "" || strings.Contains(out.Session, "/") {
		return nil, errors.New("the browser worker gave no session")
	}
	return c.remoteAt(base, out.Session), nil
}

// remote is a session at the worker task that started it: every call goes
// to that task (base), never to the worker's name, which may answer
// another task's address.
type remote struct {
	c    *Client
	id   string
	base string
	// addr is the task's address and port, when the worker's name was
	// resolved to reach it: part of ID, so a Resume reaches the same task.
	addr string
	sent sentHosts
	// goesOn: its worker said, as it closed, that it takes another start.
	goesOn atomic.Bool
}

func (c *Client) remoteAt(base, id string) *remote {
	r := &remote{c: c, id: id, base: base}
	if u, err := url.Parse(base); err == nil && u.Host != "" && base != strings.TrimRight(c.URL, "/") {
		r.addr = u.Host
	}
	return r
}

// ID is the worker's session id, after the task's address when the
// worker's name was resolved to reach it: "10.0.1.5:8787/<id>".
func (r *remote) ID() string {
	if r.addr != "" {
		return r.addr + "/" + r.id
	}
	return r.id
}

func (r *remote) do(ctx context.Context, method, path string, in, out any) error {
	return r.c.doAt(ctx, r.base, method, path, in, out)
}

// Resume is the session the worker holds under id, for the sign-in view's
// next frame or input from another planque request: at the task that
// started it, which must still be one the worker's name answers.
func (c *Client) Resume(ctx context.Context, id string) (Session, error) {
	if id == "" {
		return nil, errors.New("no session")
	}
	addr, sid, pinned := strings.Cut(id, "/")
	if !pinned {
		return &remote{c: c, id: id, base: strings.TrimRight(c.URL, "/")}, nil
	}
	if sid == "" || strings.Contains(sid, "/") {
		return nil, errors.New("no session")
	}
	bases, err := c.tasks(ctx)
	if err != nil {
		return nil, err
	}
	for _, b := range bases {
		if u, err := url.Parse(b); err == nil && u.Host == addr {
			return c.remoteAt(b, sid), nil
		}
	}
	return nil, errors.New("the browser worker's task that held this session is gone")
}

func (r *remote) Sent() Pace { return r.sent.copy() }

// GoesOn is Continuing.GoesOn.
func (r *remote) GoesOn() bool { return r.goesOn.Load() }

func (r *remote) Input(ctx context.Context, in Input) error {
	return r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/input", map[string]any{"input": in}, nil)
}

// Held is the send the session keeps paused for the person.
func (r *remote) Held(ctx context.Context) (HeldView, error) {
	var out struct {
		Held HeldView `json:"held"`
	}
	if err := r.do(ctx, http.MethodGet, "/sessions/"+r.id+"/held", nil, &out); err != nil {
		return HeldView{}, err
	}
	return out.Held, nil
}

// Release lets the held send go on, as it was held, once.
func (r *remote) Release(ctx context.Context, hold, digest string) (Page, error) {
	var out struct {
		Page Page `json:"page"`
	}
	if err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/held/release", map[string]string{"hold": hold, "digest": digest}, &out); err != nil {
		return Page{}, err
	}
	return out.Page, nil
}

// Drop fails the held send: nothing is sent.
func (r *remote) Drop(ctx context.Context, hold string) error {
	return r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/held/drop", map[string]string{"hold": hold}, nil)
}

// Keep asks the worker not to end the session for idleness until until.
func (r *remote) Keep(ctx context.Context, until time.Time) error {
	secs := int(time.Until(until).Seconds() + 0.5)
	if secs < 1 {
		return nil
	}
	return r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/keep", map[string]int{"seconds": secs}, nil)
}

func (r *remote) Look(ctx context.Context) (Page, error) {
	var out struct {
		Page Page `json:"page"`
	}
	err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/page", nil, &out)
	r.sent.saw(out.Page.URL)
	return Mask(out.Page, 0), err
}

func (r *remote) Downloads(ctx context.Context) ([]Download, error) {
	var out struct {
		Downloads []Download `json:"downloads"`
	}
	err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/downloads", nil, &out)
	return out.Downloads, err
}

// Covered is the worker's covered picture of the page (Picturer): a JPEG,
// or why there's none.
func (r *remote) Covered(ctx context.Context, ref string, maxBytes int) ([]byte, string, error) {
	var out struct {
		JPEG []byte `json:"jpeg"`
		Why  string `json:"why"`
	}
	err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/picture", map[string]any{"ref": ref, "max_bytes": maxBytes}, &out)
	switch {
	case err != nil && err.Error() == ErrRefUnknown.Error():
		return nil, "", ErrRefUnknown
	case err != nil:
		return nil, "", err
	case out.Why != "":
		if !LookReason(out.Why) {
			out.Why = LookUncovered
		}
		return nil, out.Why, nil
	case len(out.JPEG) == 0 || len(out.JPEG) > LookMaxBytes:
		return nil, LookUncovered, nil
	}
	return out.JPEG, "", nil
}

// LastCovered is the worker's last covered picture of the session (Watcher),
// read without waiting for a call that runs on it.
func (r *remote) LastCovered(ctx context.Context) (Held, bool, error) {
	var out struct {
		Held *Held `json:"held"`
	}
	if err := r.do(ctx, http.MethodGet, "/sessions/"+r.id+"/picture/last", nil, &out); err != nil {
		return Held{}, false, err
	}
	if out.Held == nil {
		return Held{}, false, nil
	}
	h := *out.Held
	if h.Why != "" && !LookReason(h.Why) {
		h.Why = LookUncovered
	}
	if h.Why != "" || len(h.JPEG) > LookMaxBytes {
		h.JPEG = nil
	}
	if h.Why == "" && len(h.JPEG) == 0 {
		h.Why = LookUncovered
	}
	return h, true, nil
}

func (r *remote) Frame(ctx context.Context) ([]byte, error) {
	var out struct {
		JPEG []byte `json:"jpeg"`
	}
	err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/frame", nil, &out)
	return out.JPEG, err
}

func (r *remote) Open(ctx context.Context, url string) (Page, error) {
	var out struct {
		Page Page `json:"page"`
	}
	t := time.Now()
	err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/open", map[string]string{"url": url}, &out)
	if err == nil {
		// An open always loads a page: the worker spaces it after t.
		r.sent.arrived(url, t)
		r.sent.arrived(out.Page.URL, t)
	}
	r.sent.saw(out.Page.URL)
	return out.Page, err
}

func (r *remote) Do(ctx context.Context, step Step) (Page, error) {
	var out struct {
		Page Page `json:"page"`
	}
	t, before := time.Now(), r.sent.last()
	in := map[string]any{"step": step}
	if step.Yes != nil {
		in["yes"] = step.Yes
	}
	err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/step", in, &out)
	if err == nil && PaceKey(out.Page.URL) != before {
		// The step took the page to another host: a page load the worker
		// spaced after t. A step that stays on the host (a click, a form, a
		// page script's own move) isn't noted: the host's first arrival is.
		r.sent.arrived(out.Page.URL, t)
	}
	r.sent.saw(out.Page.URL)
	return out.Page, err
}

// ReadPage reads the page as a tree, or finds nodes (TreeRequest.Query).
func (r *remote) ReadPage(ctx context.Context, in TreeRequest) (json.RawMessage, error) {
	var out struct {
		Answer json.RawMessage `json:"answer"`
	}
	err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/tree", in, &out)
	r.sent.sawRaw(out.Answer)
	return out.Answer, err
}

// View runs a view act and answers the read after it.
func (r *remote) View(ctx context.Context, in ViewRequest) (json.RawMessage, error) {
	var out struct {
		Answer json.RawMessage `json:"answer"`
	}
	err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/view", in, &out)
	r.sent.sawRaw(out.Answer)
	return out.Answer, err
}

func (r *remote) Screenshot(ctx context.Context) ([]byte, error) {
	var out struct {
		PNG []byte `json:"png"`
	}
	err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/screenshot", nil, &out)
	return out.PNG, err
}

func (r *remote) Close(ctx context.Context) ([]byte, error) {
	st, _, err := r.ClosePace(ctx)
	return st, err
}

func (r *remote) ClosePace(ctx context.Context) ([]byte, Pace, error) {
	var out struct {
		State  json.RawMessage `json:"state"`
		Pace   Pace            `json:"pace"`
		GoesOn bool            `json:"goes_on"`
	}
	err := r.do(ctx, http.MethodDelete, "/sessions/"+r.id, nil, &out)
	r.goesOn.Store(err == nil && out.GoesOn)
	return out.State, out.Pace, err
}

// Health runs one sign-in health check at the worker (POST /health), on
// a task free to take it.
func (c *Client) Health(ctx context.Context, check HealthCheck) (HealthResult, error) {
	var out HealthResult
	_, err := c.onFreeTask(ctx, func(base string) error {
		out = HealthResult{}
		return c.doAt(ctx, base, "POST", "/health", check, &out)
	})
	return out, err
}

// PacedError is a page not opened yet because its site's robots.txt asks for
// a pause between pages (its crawl-delay) that the call couldn't wait out:
// nothing was opened, and the page can be opened again after RetryAfter
// seconds. It's a pause to wait for, never a failure.
type PacedError struct {
	RetryAfter int
}

func (e *PacedError) Error() string {
	return fmt.Sprintf("the page couldn't be opened yet: the site asks for a pause between pages; open it again in %d seconds", e.RetryAfter)
}
