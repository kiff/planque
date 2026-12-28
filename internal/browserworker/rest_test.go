package browserworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// restless is a page that does all a page does by itself: it polls, asks its
// page host, keeps a line open, and loads itself again.
const restless = `<!doctype html><html lang=en><head><title>Restless</title></head><body><p id=typed>as it was</p><script>
setInterval(() => fetch('/poll').catch(() => {}), 50);
setInterval(() => { const i = new Image(); i.src = 'https://cdn.example/dot.png?' + Math.random(); }, 50);
new EventSource('/line');
setTimeout(() => location.reload(), 1500);
</script></body></html>`

// restRig is a session on a restless page of shop.example, with its page
// host cdn.example, that counts what reaches either by path, and the open
// lines that ended.
type restRig struct {
	w    *Local
	sess *session
	mu   sync.Mutex
	seen map[string]int
	all  int
	line int
}

func (r *restRig) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.all
}

func (r *restRig) at(path string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen[path]
}

func (r *restRig) linesEnded() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.line
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("not seen: %s", what)
}

func newRestRig(t *testing.T, robots string) *restRig {
	t.Helper()
	w, _ := agentWorker(t)
	r := &restRig{w: w, seen: map[string]int{}}
	serve := http.HandlerFunc(func(rw http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		r.seen[q.URL.Path]++
		r.all++
		r.mu.Unlock()
		switch q.URL.Path {
		case "/robots.txt":
			if robots == "" {
				http.NotFound(rw, q)
				return
			}
			_, _ = rw.Write([]byte(robots))
		case "/line":
			rw.Header().Set("Content-Type", "text/event-stream")
			rw.WriteHeader(http.StatusOK)
			rw.(http.Flusher).Flush()
			<-q.Context().Done()
			r.mu.Lock()
			r.line++
			r.mu.Unlock()
		case "/restless":
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = rw.Write([]byte(restless))
		default:
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = rw.Write([]byte("<!doctype html><title>Still</title><p>A still page</p>"))
		}
	})
	shop := httptest.NewTLSServer(serve)
	t.Cleanup(shop.Close)
	cdn := httptest.NewTLSServer(serve)
	t.Cleanup(cdn.Close)
	w.Map = map[string]string{"shop.example:443": shop.Listener.Addr().String(), "cdn.example:443": cdn.Listener.Addr().String()}
	w.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("169.254.170.2")}, nil
	}
	s, err := w.Start(context.Background(), browser.Start{Grant: "grt_test", Sites: []string{"shop.example"}, PageHosts: []string{"cdn.example"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.Close(context.Background()) })
	r.sess = s.(*session)
	return r
}

// A resting session's page reaches nothing: its polls, its page host's
// files, its open line and its own reload are cut, the page stays as it was,
// and once it wakes the same page goes on and another opens.
func TestARestingSessionsPageReachesNothing(t *testing.T) {
	r := newRestRig(t, "")
	ctx := context.Background()
	if _, err := r.sess.Open(ctx, "https://shop.example/restless"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the page at work", func() bool { return r.at("/poll") > 2 && r.at("/dot.png") > 2 && r.at("/line") > 0 })
	if _, _, err := r.sess.Rest(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the open line's end", func() bool { return r.linesEnded() == r.at("/line") })
	// What had left before the rest may still be on its way to a handler.
	time.Sleep(200 * time.Millisecond)
	before := r.total()
	time.Sleep(2500 * time.Millisecond) // past the page's own reload
	if after := r.total(); after != before {
		t.Fatalf("a resting session's page sent %d requests: %v", after-before, r.seen)
	}
	p, err := r.sess.Look(ctx)
	if err != nil || p.Title != "Restless" || !strings.Contains(p.Text, "as it was") {
		t.Fatalf("the page didn't stay as it was: %+v %v", p, err)
	}
	if err := r.sess.Wake(ctx, time.Now().Add(time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the woken page at work", func() bool { return r.total() > before })
	if p, err := r.sess.Open(ctx, "https://shop.example/still"); err != nil || p.Title != "Still" {
		t.Fatalf("a woken session opens no page: %+v %v", p, err)
	}
}

// The pace a rest answers is the last word: a page the resting session tries
// takes no slot of the site's spacing.
func TestARestingSessionTakesNoSlotOfTheSitesSpacing(t *testing.T) {
	r := newRestRig(t, "User-agent: KIFF-agent\nCrawl-delay: 1\n")
	ctx := context.Background()
	if _, err := r.sess.Open(ctx, "https://shop.example/restless"); err != nil {
		t.Fatal(err)
	}
	_, pace, err := r.sess.Rest(ctx, time.Now().Add(time.Minute))
	if err != nil || pace["shop.example"] == 0 {
		t.Fatalf("the rest's pace: %v %v", pace, err)
	}
	// What had left before the rest may still be on its way to a handler; and
	// a page that never goes quiet may have loaded itself again while it opened.
	time.Sleep(200 * time.Millisecond)
	loaded := r.at("/restless")
	time.Sleep(2500 * time.Millisecond) // the page's own reload is due
	if now := r.w.PaceNow(); now["shop.example"] != pace["shop.example"] {
		t.Fatalf("the resting page moved the site's spacing by %d ms", now["shop.example"]-pace["shop.example"])
	}
	if n := r.at("/restless"); n != loaded {
		t.Fatalf("the resting page was loaded %d times more", n-loaded)
	}
	// Nor does a page that was let through before the rest, and got to the
	// site's spacing after it.
	u, _ := url.Parse("https://shop.example/still")
	if got := r.sess.robotsAllow(ctx, u, r.sess.rest.now()-1); got != robotsRested {
		t.Fatalf("a page let through before the rest: %v", got)
	}
	if now := r.w.PaceNow(); now["shop.example"] != pace["shop.example"] {
		t.Fatalf("a page let through before the rest moved the site's spacing by %d ms", now["shop.example"]-pace["shop.example"])
	}
}

// Another session opened a page there while this one rested: a woken
// session's next page waits the pause out from that page.
func TestAWokenSessionKeepsTheSpacingOfThePagesOpenedMeanwhile(t *testing.T) {
	r := newRestRig(t, "User-agent: KIFF-agent\nCrawl-delay: 2\n")
	ctx := context.Background()
	if _, err := r.sess.Open(ctx, "https://shop.example/still"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.sess.Rest(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond) // its own page's pause is over
	other := time.Now()
	if err := r.sess.Wake(ctx, time.Now().Add(time.Minute), browser.Pace{"shop.example": other.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.sess.Open(ctx, "https://shop.example/still"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(other); took < 2*time.Second-10*time.Millisecond {
		t.Fatalf("the page came %v after the other session's, inside the pause", took)
	}
}

// A page that waits for its slot when the session goes to rest is given up,
// also when the session wakes before that slot: others' pages came between.
func TestAPageThatWaitedThroughARestIsNotSent(t *testing.T) {
	r := newRestRig(t, "User-agent: KIFF-agent\nCrawl-delay: 2\n")
	ctx := context.Background()
	if _, err := r.sess.Open(ctx, "https://shop.example/still"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.sess.Open(ctx, "https://shop.example/late")
		done <- err
	}()
	time.Sleep(500 * time.Millisecond)
	if _, _, err := r.sess.Rest(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := r.sess.Wake(ctx, time.Now().Add(time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Error("the page that waited through the rest was opened")
	}
	if n := r.at("/late"); n != 0 {
		t.Fatalf("the page that waited through the rest was sent %d times", n)
	}
}

// A held send stays held through a rest: nothing of it is sent, a release
// while the session rests sends nothing either, and after the wake it goes
// on once, as it was held.
func TestAHeldSendStaysHeldThroughARest(t *testing.T) {
	r := newHoldRig(t)
	ctx := context.Background()
	held := heldBy(t, r.click(t, jsonSend, "Order"))
	if _, _, err := r.sess.Rest(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if v, err := r.sess.Held(ctx); err != nil || v.Digest != held.Digest {
		t.Fatalf("the send isn't held through the rest: %+v %v", v, err)
	}
	if _, err := r.sess.Release(ctx, held.Hold, held.Digest); !errors.Is(err, browser.ErrResting) {
		t.Fatalf("a release while the session rests answered %v", err)
	}
	if got := r.arrivedNow(); len(got) != 0 {
		t.Fatalf("a resting session sent %q", got)
	}
	if err := r.sess.Wake(ctx, time.Now().Add(time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.sess.Release(ctx, held.Hold, held.Digest); err != nil {
		t.Fatalf("the release after the wake: %v", err)
	}
	if got := r.waitArrived(1); len(got) != 1 {
		t.Fatalf("the send went on %d times: %q", len(got), got)
	}
}

// Every act on a resting session is refused by one word, and changes
// nothing: only a wake opens it.
func TestARestingSessionRefusesEveryAct(t *testing.T) {
	r := newRestRig(t, "")
	ctx := context.Background()
	if _, err := r.sess.Open(ctx, "https://shop.example/still"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.sess.Rest(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.sess.Open(ctx, "https://shop.example/late"); !errors.Is(err, browser.ErrResting) {
		t.Errorf("an open answered %v", err)
	}
	if _, err := r.sess.Do(ctx, browser.Step{Scroll: "down"}); !errors.Is(err, browser.ErrResting) {
		t.Errorf("a step answered %v", err)
	}
	if _, err := r.sess.View(ctx, browser.ViewRequest{}); !errors.Is(err, browser.ErrResting) {
		t.Errorf("a view act answered %v", err)
	}
	if n := r.at("/late"); n != 0 {
		t.Fatalf("a resting session opened a page %d times", n)
	}
}

// Over the API: a rest answers the worker's pace, a wake hands the newer one
// in, and an act between them answers its word to planque.
func TestTheRestAndTheWakeOverTheAPI(t *testing.T) {
	r := newRestRig(t, "")
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: r.w, KeySHA256: hex.EncodeToString(sum[:]), Idle: time.Minute}
	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)
	ctx := context.Background()
	t.Cleanup(func() { srv.Shutdown(ctx) })
	c := &browser.Client{URL: api.URL, Key: "worker-key"}
	if n, err := c.WorkerContract(ctx); err != nil || n < browser.RestContract {
		t.Fatalf("the worker's contract: %d %v", n, err)
	}
	sess, err := c.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Open(ctx, "https://shop.example/still"); err != nil {
		t.Fatal(err)
	}
	rs := sess.(browser.Rester)
	state, pace, err := rs.Rest(ctx, time.Now().Add(time.Minute))
	if err != nil || pace["shop.example"] == 0 {
		t.Fatalf("the rest's pace: %v %v", pace, err)
	}
	// What a close answers, for planque to seal while the session waits.
	if !strings.Contains(string(state), `"cookies"`) {
		t.Fatalf("the rest's state: %q", state)
	}
	if _, err := sess.Open(ctx, "https://shop.example/late"); !errors.Is(err, browser.ErrResting) {
		t.Fatalf("an open of a resting session answered %v", err)
	}
	later := pace["shop.example"] + 5
	if err := rs.Wake(ctx, time.Now().Add(time.Minute), browser.Pace{"shop.example": later}); err != nil {
		t.Fatal(err)
	}
	if now := r.w.PaceNow(); now["shop.example"] != later {
		t.Fatalf("the wake's pace isn't the worker's: %v, want %d", now, later)
	}
	if p, err := sess.Open(ctx, "https://shop.example/still"); err != nil || p.Title != "Still" {
		t.Fatalf("a woken session: %+v %v", p, err)
	}
}
