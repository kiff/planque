package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTask is one worker task: it takes a session unless busy, and records
// which session's calls reached it.
type fakeTask struct {
	busy bool
	// settling: a fresh task still keeping a site's spacing, with these
	// seconds left.
	settling int
	mu       sync.Mutex
	calls    []string
}

func (f *fakeTask) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/sessions" && f.settling > 0:
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprintf(w, `{"error":"the browser worker is busy: every session is in use","settling":%d}`, f.settling)
	case r.URL.Path == "/sessions" && f.busy:
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"the browser worker is busy: every session is in use"}`))
	case r.URL.Path == "/sessions":
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"session":"s1"}`))
	case strings.HasSuffix(r.URL.Path, "/open"):
		_, _ = w.Write([]byte(`{"page":{"url":"https://shop.example/cart","title":"Cart"}}`))
	case r.Method == http.MethodDelete:
		_, _ = w.Write([]byte(`{"state":{},"pace":{"shop.example":1700000000000}}`))
	default:
		_, _ = w.Write([]byte(`{}`))
	}
}

func (f *fakeTask) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// twoTasks serves two fake tasks on one port, at 127.0.0.1 and 127.0.0.2,
// as the worker's name answers two tasks' addresses, and a client that
// reaches them by name.
func twoTasks(t *testing.T) (*Client, *fakeTask, *fakeTask, string) {
	t.Helper()
	l1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(l1.Addr().(*net.TCPAddr).Port)
	l2, err := net.Listen("tcp", "127.0.0.2:"+port)
	if err != nil {
		l1.Close()
		t.Skip("no second loopback address here: ", err)
	}
	a, b := &fakeTask{}, &fakeTask{}
	s1, s2 := &http.Server{Handler: a}, &http.Server{Handler: b}
	go func() { _ = s1.Serve(l1) }()
	go func() { _ = s2.Serve(l2) }()
	t.Cleanup(func() { s1.Close(); s2.Close() })
	c := &Client{URL: "http://worker.test:" + port, Key: "k", Lookup: func(_ context.Context, host string) ([]string, error) {
		if host != "worker.test" {
			t.Errorf("looked up %q", host)
		}
		return []string{"127.0.0.1", "127.0.0.2"}, nil
	}}
	return c, a, b, port
}

// A start goes to a task that takes it: one busy with its one session
// passes it to the next. Every call of that session, and its close, reaches
// that task and no other, and its id names the task for a Resume.
func TestASessionsCallsAllReachTheTaskThatStartedIt(t *testing.T) {
	c, a, b, port := twoTasks(t)
	a.busy = true
	ctx := context.Background()
	sess, err := c.Start(ctx, Start{Grant: "g", Pace: Pace{"shop.example": 1}})
	if err != nil {
		t.Fatal(err)
	}
	if got := sess.ID(); got != "127.0.0.2:"+port+"/s1" {
		t.Fatalf("the session's id: %q", got)
	}
	if _, err := sess.Open(ctx, "https://shop.example/cart"); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Do(ctx, Step{Click: "c1"}); err != nil {
		t.Fatal(err)
	}
	st, pace, err := sess.(Paced).ClosePace(ctx)
	if err != nil || string(st) != "{}" || pace["shop.example"] != 1700000000000 {
		t.Fatalf("the close: %s %v %v", st, pace, err)
	}
	if got := a.got(); len(got) != 1 || got[0] != "POST /sessions" {
		t.Fatalf("the busy task saw %v", got)
	}
	want := []string{"POST /sessions", "POST /sessions/s1/open", "POST /sessions/s1/step", "DELETE /sessions/s1"}
	if got := b.got(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("the task that took it saw %v", got)
	}
	if sent := sess.(Paced).Sent(); sent["shop.example"] == 0 {
		t.Fatalf("the page planque opened isn't in its record: %v", sent)
	}

	// A Resume reaches the same task, from another request.
	again, err := c.Resume(ctx, sess.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.Frame(ctx); err != nil {
		t.Fatal(err)
	}
	if got := b.got(); got[len(got)-1] != "POST /sessions/s1/frame" {
		t.Fatalf("the resumed session's call went elsewhere: %v / %v", got, a.got())
	}
}

// A Resume reaches only a task the worker's name still answers: an address
// it doesn't list (a task gone, or an id that names another host) is
// refused, and nothing is sent.
func TestAResumeRefusesAnAddressTheNameDoesntAnswer(t *testing.T) {
	c, a, b, port := twoTasks(t)
	for _, id := range []string{"127.0.0.9:" + port + "/s1", "127.0.0.1:1/s1", "evil.example:" + port + "/s1", "127.0.0.1:" + port + "/", "127.0.0.1:" + port + "/s1/x"} {
		if _, err := c.Resume(context.Background(), id); err == nil {
			t.Errorf("Resume(%q) was taken", id)
		}
	}
	if len(a.got())+len(b.got()) != 0 {
		t.Fatalf("a refused Resume sent something: %v %v", a.got(), b.got())
	}
}

// Every task busy: the start is refused as busy, and a task that fails
// otherwise (not a 503) ends the tries there.
func TestAStartWithEveryTaskBusyIsRefused(t *testing.T) {
	c, a, b, _ := twoTasks(t)
	a.busy, b.busy = true, true
	if _, err := c.Start(context.Background(), Start{Grant: "g"}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("every task busy: %v", err)
	}
	if len(a.got()) != 1 || len(b.got()) != 1 {
		t.Fatalf("each task asked once: %v %v", a.got(), b.got())
	}
}

// Sent is each host the session arrived on, at the time before the call
// that loaded its first page there: an open, and a step that moved to
// another host. A read, a look or a step that stays on the host notes
// nothing, and a host's first arrival stays its time.
func TestSentNamesEachHostsFirstLoadOnly(t *testing.T) {
	page := "https://shop.example/cart"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			URL  string `json:"url"`
			Step Step   `json:"step"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch {
		case r.URL.Path == "/sessions":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"session":"s1"}`))
			return
		case strings.HasSuffix(r.URL.Path, "/open"):
			page = in.URL
		case strings.HasSuffix(r.URL.Path, "/step") && in.Step.Click == "away":
			page = "https://pay.example/"
		case strings.HasSuffix(r.URL.Path, "/step") && in.Step.Click == "back":
			page = "https://shop.example/done"
		case strings.HasSuffix(r.URL.Path, "/page"):
			// A page script moved the tab to another host between calls.
			page = "https://elsewhere.example/"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"page": map[string]string{"url": page}, "answer": map[string]string{"url": page}})
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL, Key: "k"}
	ctx := context.Background()
	sess, err := c.Start(ctx, Start{Grant: "g"})
	if err != nil {
		t.Fatal(err)
	}
	before := time.Now().UnixMilli()
	if _, err := sess.Open(ctx, "https://shop.example/cart"); err != nil {
		t.Fatal(err)
	}
	after := time.Now().UnixMilli()
	time.Sleep(5 * time.Millisecond)
	_, _ = sess.(TreeReader).ReadPage(ctx, TreeRequest{})
	_, _ = sess.Do(ctx, Step{Click: "stay"})
	sent := sess.(Paced).Sent()
	if at := sent["shop.example"]; at < before || at > after || len(sent) != 1 {
		t.Fatalf("after an open, a read and a step on the host: %v (open between %d and %d)", sent, before, after)
	}
	stepAt := time.Now().UnixMilli()
	_, _ = sess.Do(ctx, Step{Click: "away"})
	if at := sess.(Paced).Sent()["pay.example"]; at < stepAt {
		t.Fatalf("a step to another host isn't noted from before it: %v", sess.(Paced).Sent())
	}
	_, _ = sess.Do(ctx, Step{Click: "back"})
	if at := sess.(Paced).Sent()["shop.example"]; at > after {
		t.Fatalf("a host's later arrival moved its first: %v", sess.(Paced).Sent())
	}
	_, _ = sess.(Looker).Look(ctx)
	_, _ = sess.Do(ctx, Step{Click: "stay"})
	if _, ok := sess.(Paced).Sent()["elsewhere.example"]; ok {
		t.Fatalf("a host a page script moved to, between calls, is noted: %v", sess.(Paced).Sent())
	}
}

// A fresh task still settling is passed over for a free one; when none
// takes the start, the answer is the soonest settling one's wait, not busy,
// and every task was asked once. Busy everywhere stays busy.
func TestAStartSaysTheSoonestSettlingTask(t *testing.T) {
	c, a, b, _ := twoTasks(t)
	a.settling = 40
	if _, err := c.Start(context.Background(), Start{Grant: "g"}); err != nil || len(b.got()) != 1 {
		t.Fatalf("a free task beside a settling one: %v (%v)", err, b.got())
	}
	c, a, b, _ = twoTasks(t)
	a.settling, b.settling = 12, 40
	var se *SettlingError
	if _, err := c.Start(context.Background(), Start{Grant: "g"}); !errors.As(err, &se) || se.RetryAfter != 12 || !NotReady(err) {
		t.Fatalf("both settling: %v", err)
	}
	c, a, b, _ = twoTasks(t)
	a.busy, b.settling = true, 30
	if _, err := c.Start(context.Background(), Start{Grant: "g"}); !errors.As(err, &se) || se.RetryAfter != 30 {
		t.Fatalf("one busy, one settling: %v", err)
	}
	if len(a.got()) != 1 || len(b.got()) != 1 {
		t.Fatalf("each task asked once: %v %v", a.got(), b.got())
	}
	c, a, b, _ = twoTasks(t)
	a.busy, b.busy = true, true
	if _, err := c.Start(context.Background(), Start{Grant: "g"}); errors.As(err, &se) || !NotReady(err) {
		t.Fatalf("every task busy: %v", err)
	}
}

// A worker no task of which can be reached is ErrUnreachable, its words as
// before; a name with no address too. Neither is a SettlingError: only the
// worker's own word, or planque's record of a recent end, says that.
func TestAnUnreachableWorkerIsMarkedWithItsWordsKept(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	c := &Client{URL: "http://" + addr, Key: "k"}
	_, err = c.Start(context.Background(), Start{Grant: "g"})
	var se *SettlingError
	if !errors.Is(err, ErrUnreachable) || !NotReady(err) || errors.As(err, &se) || !strings.HasPrefix(err.Error(), "the browser worker couldn't be reached: ") {
		t.Fatalf("a closed port: %v", err)
	}
	c = &Client{URL: "http://worker.test:1", Key: "k", Lookup: func(context.Context, string) ([]string, error) { return []string{"not-an-address"}, nil }}
	if _, err := c.Start(context.Background(), Start{Grant: "g"}); !errors.Is(err, ErrUnreachable) || err.Error() != "the browser worker couldn't be reached: its name has no address" {
		t.Fatalf("a name with no address: %v", err)
	}
	// A worker's other answers aren't not-ready: a bad body ends there.
	if NotReady(&workerError{status: http.StatusBadRequest, msg: "bad body"}) {
		t.Fatal("a 400 is not ready")
	}
}

// A start that reached a task and then lost its answer (the connection
// dropped after the request was read) may have been taken: it's unreachable,
// but not ErrNotSent and not NotReady, so it's never sent again. A refused
// connection and a name with no address are ErrNotSent: nothing was sent.
func TestOnlyAStartThatNeverReachedATaskIsNotReady(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	read := make(chan struct{}, 4)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 4096)
			_, _ = conn.Read(buf)
			read <- struct{}{}
			conn.Close()
		}
	}()
	c := &Client{URL: "http://" + l.Addr().String(), Key: "k"}
	_, err = c.Start(context.Background(), Start{Grant: "g"})
	if !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrNotSent) || NotReady(err) {
		t.Fatalf("a start read and then dropped: %v (not sent %v, not ready %v)", err, errors.Is(err, ErrNotSent), NotReady(err))
	}
	select {
	case <-read:
	default:
		t.Fatal("the task never read the start")
	}

	// The same, when the task resets the connection after reading the start
	// (a read error, not a failed dial): it may have been taken, so it's
	// never sent again.
	reset, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer reset.Close()
	resetRead := make(chan struct{}, 4)
	go func() {
		for {
			conn, err := reset.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 4096)
			_, _ = conn.Read(buf)
			resetRead <- struct{}{}
			_ = conn.(*net.TCPConn).SetLinger(0)
			conn.Close()
		}
	}()
	c = &Client{URL: "http://" + reset.Addr().String(), Key: "k"}
	_, err = c.Start(context.Background(), Start{Grant: "g"})
	var op *net.OpError
	if !errors.As(err, &op) || op.Op == "dial" {
		t.Fatalf("a start read and then reset should fail on its read: %v", err)
	}
	if !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrNotSent) || NotReady(err) {
		t.Fatalf("a start read and then reset: %v (not sent %v, not ready %v)", err, errors.Is(err, ErrNotSent), NotReady(err))
	}
	if len(resetRead) != 1 {
		t.Fatalf("the reset task read the start %d times, want once", len(resetRead))
	}

	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := closed.Addr().String()
	closed.Close()
	c = &Client{URL: "http://" + addr, Key: "k"}
	if _, err := c.Start(context.Background(), Start{Grant: "g"}); !errors.Is(err, ErrNotSent) || !NotReady(err) {
		t.Fatalf("a refused connection: %v", err)
	}
	c = &Client{URL: "http://worker.test:1", Key: "k", Lookup: func(context.Context, string) ([]string, error) { return []string{"not-an-address"}, nil }}
	if _, err := c.Start(context.Background(), Start{Grant: "g"}); !errors.Is(err, ErrNotSent) || !NotReady(err) {
		t.Fatalf("a name with no address: %v", err)
	}
	c = &Client{URL: "http://worker.test:1", Key: "k", Lookup: func(context.Context, string) ([]string, error) { return nil, errors.New("no such host") }}
	if _, err := c.Start(context.Background(), Start{Grant: "g"}); !errors.Is(err, ErrNotSent) || !NotReady(err) || err.Error() != "the browser worker couldn't be reached: no such host" {
		t.Fatalf("a name that doesn't resolve: %v", err)
	}
}

// Only a 503 says a task is settling: another answer that carries settling
// seconds (a 409, a 500) is the worker's error as it is, never a
// SettlingError, and not a reason to send the start again.
func TestOnlyA503IsSettling(t *testing.T) {
	for _, status := range []int{http.StatusConflict, http.StatusInternalServerError, http.StatusTooManyRequests} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"the browser worker is busy: every session is in use","settling":30}`))
		}))
		c := &Client{URL: srv.URL, Key: "k"}
		_, err := c.Start(context.Background(), Start{Grant: "g"})
		srv.Close()
		var se *SettlingError
		if err == nil || errors.As(err, &se) || NotReady(err) {
			t.Fatalf("a %d carrying settling: %v (settling %v, not ready %v)", status, err, errors.As(err, &se), NotReady(err))
		}
	}
}
