package browserworker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
)

// Server is the worker's API, which planque's client calls: a session per
// call, opened, stepped, screenshotted and closed. Every request carries
// the shared key; a session is its caller's for its life and ends on its
// own after idle time, so a planque that died mid-call leaves no browser.
//
//	GET    /contract                                        → {contract}
//	POST   /sessions                  {grant, state, sites, downloads, pace} → {session}
//	POST   /sessions/{id}/open        {url}                 → {page}
//	POST   /sessions/{id}/step        {step}                → {page}
//	POST   /sessions/{id}/screenshot                        → {png (base64)}
//	GET    /sessions/{id}/held                              → {held}: the send kept for the person
//	POST   /sessions/{id}/held/release {hold, digest}       → {page}: it goes on, once
//	POST   /sessions/{id}/held/drop    {hold}               → {}: it's failed
//	POST   /sessions/{id}/keep         {seconds}            → {}: not ended for idleness until then
//	POST   /sessions/{id}/rest         {seconds}            → {state, pace}: its network shut, the page as it was
//	POST   /sessions/{id}/wake         {seconds, pace}      → {}: its network open again
//	DELETE /sessions/{id}                                   → {state, pace, goes_on}: goes_on, this worker takes the next start
type Server struct {
	// Local runs the sessions: the in-process worker.
	Local browser.Worker
	// KeySHA256 is the SHA-256, hex, of the key planque presents in
	// KeyHeader. The key itself is only in planque's environment.
	KeySHA256 string
	// Idle is how long a session may go unused before the worker ends it.
	Idle   time.Duration
	Logger *slog.Logger
	// OneSession makes the worker serve one session, a health check
	// included, and no other: once it has started one, every other start is
	// refused as busy, and once it has ended (closed, reaped when idle, or
	// failed to start), Ended is called, so the task ends and a fresh one
	// serves the next. Chromium runs without its sandbox here, so a page
	// that broke out of it stays in this task and never meets the next
	// session, another account's. A plain session (browser.Start.Plain) runs
	// no browser, so nothing can break out of it: it's served alone, like any
	// other, and the worker then takes the next start.
	OneSession bool
	// Ended is called once, in its own goroutine, when OneSession's session
	// has ended.
	Ended func()
	// NotBefore refuses every start as busy until then. A fresh task sets it
	// to its own start plus the longest spacing the agent keeps between two
	// pages on a host (MaxCrawlDelay): the task before it ended before it
	// started, so a site's spacing holds from one task to the next with the
	// pace kept in memory, and the worker needs no store and no credentials.
	NotBefore time.Time

	mu       sync.Mutex
	sessions map[string]*held
	// used: OneSession's session has been started; endOnce calls Ended.
	used    bool
	endOnce sync.Once
	// draining: the task is stopping (Drain), so no start is taken;
	// starting counts the starts and health checks claimed and not yet
	// answered, which Drain waits for like a session.
	draining bool
	starting int
}

// claim takes this worker's one session, or false when it's taken. Without
// OneSession, always true.
func (s *Server) claim() bool {
	if time.Now().Before(s.NotBefore) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.draining {
		return false
	}
	if s.OneSession {
		if s.used {
			return false
		}
		s.used = true
	}
	s.starting++
	return true
}

// claimed says a claimed start or health check has answered: its session,
// if any, is in sessions by now.
func (s *Server) claimed() {
	s.mu.Lock()
	s.starting--
	s.mu.Unlock()
}

// unclaim gives the session back: no browser ran in this task, since the
// worker was busy or the session was a plain one.
func (s *Server) unclaim() {
	if !s.OneSession {
		return
	}
	s.mu.Lock()
	s.used = false
	s.mu.Unlock()
}

// claimRefused is why a start was refused: still settling, or served. A
// fresh worker still keeping a site's spacing also says how many seconds are
// left of it (settling); 0 for any other refusal.
func (s *Server) claimRefused() (why string, settling int) {
	s.mu.Lock()
	draining := s.draining
	s.mu.Unlock()
	if draining {
		return "session not started: this worker is stopping", 0
	}
	if left := time.Until(s.NotBefore); left > 0 {
		return "session not started: a fresh worker keeps a site's spacing first", int((left + time.Second - 1) / time.Second)
	}
	return "session not started: this worker served its one session", 0
}

// refuseClaim answers a start or health check this worker didn't take as
// busy, as it always has, so an older planque reads it as before. A fresh
// worker still keeping a site's spacing adds the seconds left of it
// (settling): planque's start then waits for it, or says the browser is
// getting ready, never that every session is in use. It's its own field, not
// retry_after, which planque reads as a site's crawl-delay.
func (s *Server) refuseClaim(w http.ResponseWriter) {
	why, settling := s.claimRefused()
	s.log().Warn(why)
	if settling > 0 {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": ErrBusy.Error(), "settling": settling})
		return
	}
	writeErr(w, http.StatusServiceUnavailable, ErrBusy.Error())
}

// ended says OneSession's session is over: Ended is called, once.
func (s *Server) ended() {
	if !s.OneSession {
		return
	}
	s.endOnce.Do(func() {
		s.log().Info("this worker's one session has ended: the worker ends, and a fresh one serves the next")
		if s.Ended != nil {
			go s.Ended()
		}
	})
}

// goesOn says this worker takes another start now that h has ended: it isn't
// stopping, and h wasn't its one session.
func (s *Server) goesOn(h *held) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.draining && (h.plain || !s.OneSession)
}

// pacer is a worker that gives its pace (Local.PaceNow).
type pacer interface{ PaceNow() browser.Pace }

// KeyHeader carries the shared key.
const KeyHeader = "Planque-Worker-Key"

type held struct {
	sess browser.Session
	last time.Time
	mu   sync.Mutex // one call at a time per session
	// plain: it runs no browser, so its end isn't OneSession's.
	plain bool
}

func (s *Server) log() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

// Handler is the API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]bool{"ok": true}) })
	mux.HandleFunc("GET /contract", s.keyed(func(w http.ResponseWriter, _ *http.Request) {
		// The worker speaks every contract up to a session's rest.
		writeJSON(w, http.StatusOK, map[string]any{"contract": browser.NoSignInContract, "commit": browser.WorkerCommit})
	}))
	mux.HandleFunc("POST /sessions", s.keyed(s.start))
	mux.HandleFunc("POST /health", s.keyed(s.health))
	mux.HandleFunc("POST /sessions/{id}/open", s.keyed(s.open))
	mux.HandleFunc("POST /sessions/{id}/step", s.keyed(s.step))
	mux.HandleFunc("POST /sessions/{id}/tree", s.keyed(s.tree))
	mux.HandleFunc("POST /sessions/{id}/view", s.keyed(s.view))
	mux.HandleFunc("POST /sessions/{id}/screenshot", s.keyed(s.screenshot))
	mux.HandleFunc("POST /sessions/{id}/input", s.keyed(s.input))
	mux.HandleFunc("POST /sessions/{id}/frame", s.keyed(s.frame))
	mux.HandleFunc("POST /sessions/{id}/page", s.keyed(s.look))
	mux.HandleFunc("POST /sessions/{id}/picture", s.keyed(s.picture))
	mux.HandleFunc("GET /sessions/{id}/picture/last", s.keyed(s.lastPicture))
	mux.HandleFunc("POST /sessions/{id}/downloads", s.keyed(s.downloads))
	mux.HandleFunc("GET /sessions/{id}/held", s.keyed(s.held))
	mux.HandleFunc("POST /sessions/{id}/held/release", s.keyed(s.releaseHeld))
	mux.HandleFunc("POST /sessions/{id}/held/drop", s.keyed(s.dropHeld))
	mux.HandleFunc("POST /sessions/{id}/keep", s.keyed(s.keep))
	mux.HandleFunc("POST /sessions/{id}/rest", s.keyed(s.rest))
	mux.HandleFunc("POST /sessions/{id}/wake", s.keyed(s.wake))
	mux.HandleFunc("DELETE /sessions/{id}", s.keyed(s.close))
	return s.traced(mux)
}

// keyed checks the shared key before anything is read.
func (s *Server) keyed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sum := sha256.Sum256([]byte(strings.TrimSpace(r.Header.Get(KeyHeader))))
		want := strings.ToLower(s.KeySHA256)
		got := hexOf(sum[:])
		if want == "" || len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			// Said in the log, never with the key: a planque whose key
			// doesn't match would otherwise fail with nothing here.
			s.log().Warn("request refused: the key didn't match", slog.String("method", r.Method), slog.String("path", r.URL.Path))
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "the worker's key is required"})
			return
		}
		h(w, r)
	}
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, c := range b {
		out[i*2], out[i*2+1] = digits[c>>4], digits[c&15]
	}
	return string(out)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// startBody is what a session begins with.
type startBody struct {
	Grant string          `json:"grant"`
	State json.RawMessage `json:"state,omitempty"`
	Sites []string        `json:"sites,omitempty"`
	// Downloads lets the session's pages give files (browser.Downloader).
	Downloads bool `json:"downloads,omitempty"`
	// PageHosts are reached for a page's assets only (browser.Start).
	PageHosts []string `json:"page_hosts,omitempty"`
	// Pace is the spacing the session starts with (browser.Start.Pace).
	Pace browser.Pace `json:"pace,omitempty"`
	// HoldSends keeps a step's first held send for the person (hold.go).
	HoldSends bool `json:"hold_sends,omitempty"`
	// GPC sends Global Privacy Control in the session's tabs (gpc.go).
	GPC bool `json:"gpc,omitempty"`
	// NoSignIn says the state holds nobody's sign-in (browser.Start).
	NoSignIn bool `json:"no_sign_in,omitempty"`
	// Plain asks for a session that runs no browser (plain.go).
	Plain bool `json:"plain,omitempty"`
	// Catalog asks the plain session for the shop's public catalog (catalog.go).
	Catalog bool `json:"catalog,omitempty"`
}

func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	var in startBody
	if err := decode(r, &in); err != nil {
		// The decoder's words name a field planque sent that this worker
		// doesn't know (an older worker than planque), never a value.
		s.log().Warn("session not started: bad body", logerr.Err(err), slog.Int("contract", browser.Contract))
		writeErr(w, http.StatusBadRequest, "bad body: "+err.Error())
		return
	}
	if !s.claim() {
		s.refuseClaim(w)
		return
	}
	defer s.claimed()
	sess, err := s.Local.Start(r.Context(), browser.Start{Grant: in.Grant, State: in.State, Sites: in.Sites, Downloads: in.Downloads, PageHosts: in.PageHosts, Pace: in.Pace, HoldSends: in.HoldSends, GPC: in.GPC, NoSignIn: in.NoSignIn, Plain: in.Plain, Catalog: in.Catalog})
	if errors.Is(err, ErrBusy) {
		s.unclaim()
		s.log().Warn("session not started: busy")
		writeErr(w, http.StatusServiceUnavailable, ErrBusy.Error())
		return
	}
	if err != nil {
		if in.Plain {
			s.unclaim()
		} else {
			// A browser may have started and stopped: the task ends all the same.
			defer s.ended()
		}
		s.log().Warn("session not started", logerr.Err(err))
		writeErr(w, http.StatusServiceUnavailable, "the browser couldn't be started")
		return
	}
	id := rand.Text()
	s.mu.Lock()
	if s.sessions == nil {
		s.sessions = map[string]*held{}
	}
	s.sessions[id] = &held{sess: sess, last: time.Now(), plain: in.Plain}
	s.mu.Unlock()
	s.reapLater(id)
	writeJSON(w, http.StatusCreated, map[string]string{"session": id})
}

// reapLater ends the session when it has gone idle.
func (s *Server) reapLater(id string) {
	idle := s.Idle
	if idle == 0 {
		idle = 2 * time.Minute
	}
	go func() {
		for {
			time.Sleep(idle / 4)
			s.mu.Lock()
			h, ok := s.sessions[id]
			if !ok {
				s.mu.Unlock()
				return
			}
			// A session in a call is never idle, however long the call
			// takes: idle time counts from the end of the last call.
			// A session planque keeps as a view, or one holding a send for
			// the person, isn't idle until its keep ends (hold.go).
			kept := false
			if k, ok := h.sess.(interface{ keptUntil() time.Time }); ok && time.Now().Before(k.keptUntil()) {
				kept = true
			}
			if kept || time.Since(h.last) < idle || !h.mu.TryLock() {
				s.mu.Unlock()
				continue
			}
			delete(s.sessions, id)
			s.mu.Unlock()
			_, _ = h.sess.Close(context.Background())
			h.mu.Unlock()
			s.log().Info("idle session ended", slog.String("session", id))
			if h.plain {
				s.unclaim()
			} else {
				s.ended()
			}
			return
		}
	}()
}

// take is the session, held for one call; release ends the call and
// starts its idle time.
func (s *Server) take(w http.ResponseWriter, r *http.Request) (*held, bool) {
	s.mu.Lock()
	h, ok := s.sessions[r.PathValue("id")]
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, "no such session")
		return nil, false
	}
	h.mu.Lock()
	s.mu.Lock()
	h.last = time.Now()
	s.mu.Unlock()
	return h, true
}

func (s *Server) release(h *held) {
	s.mu.Lock()
	h.last = time.Now()
	s.mu.Unlock()
	h.mu.Unlock()
}

func (s *Server) open(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	p, err := h.sess.Open(r.Context(), in.URL)
	// A plain read's refusal: its code and status, never the page's words.
	if pe := (*browser.PlainReadError)(nil); errors.As(err, &pe) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": pe.Code, "plain": true, "status": pe.Status})
		return
	}
	var paced *browser.PacedError
	if errors.As(err, &paced) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error(), "retry_after": paced.RetryAfter})
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": p})
}

func (s *Server) step(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Step browser.Step     `json:"step"`
		Yes  *browser.FormYes `json:"yes"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	in.Step.Yes = in.Yes
	p, err := h.sess.Do(r.Context(), in.Step)
	if held := (*browser.HeldSendError)(nil); errors.As(err, &held) {
		// What was held, by what it is: never the page's words.
		out := map[string]any{"error": browser.CodeHeldSend, "method": held.Method, "origin": held.Origin, "passed": held.Passed}
		if held.Hold != "" {
			out["hold"], out["digest"] = held.Hold, held.Digest
			if held.Mark != nil {
				out["mark"] = held.Mark
			}
		}
		// Whether the answer names a kept hold: a step that answered a send
		// the session then kept, unnamed, is what this tells apart.
		s.log().Info("a step's send was held", slog.String("method", held.Method), slog.String("origin", held.Origin), slog.Bool("kept", held.Hold != ""))
		if held.Unshown != "" {
			out["unshown"] = held.Unshown
		}
		writeJSON(w, http.StatusConflict, out)
		return
	}
	if refused := (*browser.StepRefusedError)(nil); errors.As(err, &refused) {
		// The page's own check refused the step before anything was done:
		// its code, and a consent wall's banner name, masked.
		out := map[string]any{"error": refused.Code}
		if refused.Code == browser.CodeConsentWall {
			out["wall"] = refused.Wall
		}
		writeJSON(w, http.StatusConflict, out)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": p})
}

// tree is the structured read (tree.go): read_page, or find with a query.
func (s *Server) tree(w http.ResponseWriter, r *http.Request) {
	var in browser.TreeRequest
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	t, ok := h.sess.(browser.TreeReader)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "this browser has no structured read")
		return
	}
	out, err := t.ReadPage(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"answer": out})
}

// view is a view act (tree.go), answered with the read after it.
func (s *Server) view(w http.ResponseWriter, r *http.Request) {
	var in browser.ViewRequest
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	t, ok := h.sess.(browser.TreeReader)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "this browser has no structured read")
		return
	}
	out, err := t.View(r.Context(), in)
	var paced *browser.PacedError
	if errors.As(err, &paced) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error(), "retry_after": paced.RetryAfter})
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"answer": out})
}

func (s *Server) screenshot(w http.ResponseWriter, r *http.Request) {
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	png, err := h.sess.Screenshot(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"png": png})
}

func (s *Server) input(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Input browser.Input `json:"input"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	if err := h.sess.Input(r.Context(), in.Input); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) frame(w http.ResponseWriter, r *http.Request) {
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	jpeg, err := h.sess.Frame(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jpeg": jpeg})
}

// look is the page the session shows now, read without acting.
func (s *Server) look(w http.ResponseWriter, r *http.Request) {
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	l, ok := h.sess.(browser.Looker)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "this session can't read its page")
		return
	}
	p, err := l.Look(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": p})
}

// picture is a covered picture of the page as shown (browser.Picturer), or
// why there's none.
func (s *Server) picture(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Ref      string `json:"ref"`
		MaxBytes int    `json:"max_bytes"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	p, ok := h.sess.(browser.Picturer)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "this session can't take a picture")
		return
	}
	jpeg, why, err := p.Covered(r.Context(), in.Ref, in.MaxBytes)
	switch {
	case errors.Is(err, browser.ErrRefUnknown):
		writeErr(w, http.StatusNotFound, "ref_unknown")
	case err != nil:
		writeErr(w, http.StatusBadGateway, err.Error())
	case why != "":
		writeJSON(w, http.StatusOK, map[string]any{"why": why})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"jpeg": jpeg})
	}
}

// lastPicture is the session's last covered picture (browser.Watcher), for
// the owner's watch. It doesn't take the session: it never waits behind a
// step that runs, and a poll never keeps an idle session alive.
func (s *Server) lastPicture(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	h, ok := s.sessions[r.PathValue("id")]
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, "no such session")
		return
	}
	wt, ok := h.sess.(browser.Watcher)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "this session keeps no picture")
		return
	}
	held, ok, err := wt.LastCovered(r.Context())
	switch {
	case err != nil:
		writeErr(w, http.StatusBadGateway, err.Error())
	case !ok:
		writeJSON(w, http.StatusOK, map[string]any{"held": nil})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"held": held})
	}
}

// downloads hands over the files the session's pages gave since the last
// ask, each taken or refused.
func (s *Server) downloads(w http.ResponseWriter, r *http.Request) {
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	d, ok := h.sess.(browser.Downloader)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "this session takes no downloads")
		return
	}
	list, err := d.Downloads(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"downloads": list})
}

func (s *Server) close(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	h, ok := s.sessions[id]
	delete(s.sessions, id)
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, "no such session")
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	st, err := h.sess.Close(r.Context())
	if h.plain {
		// Free before its answer: planque's next start may follow at once.
		s.unclaim()
	} else {
		// Ended once its answer is written: the task ends after the session.
		defer s.ended()
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	out := map[string]any{"state": json.RawMessage(st), "goes_on": s.goesOn(h)}
	// The task's pace after the session, for planque to hand to the next
	// one, whichever task serves it.
	if p, ok := s.Local.(pacer); ok {
		out["pace"] = p.PaceNow()
	}
	writeJSON(w, http.StatusOK, out)
}

// Drain is a stopping task's wait: from now on every start is refused as
// busy (planque reads that as the worker not answering, and tries again),
// while the sessions already open run on until they end or ctx does, so a
// roll of the worker cuts no call that fits in the wait. It says whether
// every session ended in time; Shutdown then closes what's left.
func (s *Server) Drain(ctx context.Context) bool {
	s.mu.Lock()
	s.draining = true
	s.mu.Unlock()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		s.mu.Lock()
		idle := s.starting == 0 && len(s.sessions) == 0
		s.mu.Unlock()
		if idle {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}

// Shutdown ends every session.
func (s *Server) Shutdown(ctx context.Context) {
	s.mu.Lock()
	all := s.sessions
	s.sessions = nil
	s.mu.Unlock()
	for _, h := range all {
		h.mu.Lock()
		_, _ = h.sess.Close(ctx)
		h.mu.Unlock()
	}
}

// health runs one sign-in health check (Local.Health): no session is kept,
// and only the verdict comes back.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	var in browser.HealthCheck
	if err := decode(r, &in); err != nil || in.Site == "" || in.URL == "" || strings.TrimSpace(in.Shows) == "" {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	checker, ok := s.Local.(browser.HealthChecker)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "this worker runs no health checks")
		return
	}
	// A health check opens a site in a browser too: it is the worker's one
	// session.
	if !s.claim() {
		s.refuseClaim(w)
		return
	}
	defer s.claimed()
	res, err := checker.Health(r.Context(), in)
	if errors.Is(err, ErrBusy) {
		s.unclaim()
	} else {
		defer s.ended()
	}
	if errors.Is(err, ErrBusy) {
		writeErr(w, http.StatusServiceUnavailable, ErrBusy.Error())
		return
	}
	if err != nil {
		s.log().Warn("health check not run", logerr.Err(err))
		writeErr(w, http.StatusServiceUnavailable, "the browser couldn't be started")
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// holder is the session's held send, or an answer that it has none.
func (s *Server) holder(w http.ResponseWriter, h *held) (browser.Holder, bool) {
	hd, ok := h.sess.(browser.Holder)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "this browser keeps no held send")
		return nil, false
	}
	return hd, true
}

// heldAnswer writes a held-send error by its code.
func heldAnswer(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, browser.ErrHeldGone):
		writeErr(w, http.StatusGone, browser.ErrHeldGone.Error())
	case errors.Is(err, browser.ErrHeldMismatch), errors.Is(err, browser.ErrHeldLapsed):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		writeErr(w, http.StatusBadGateway, err.Error())
	}
}

// held is the send kept for the person, as the view shows it.
func (s *Server) held(w http.ResponseWriter, r *http.Request) {
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	hd, ok := s.holder(w, h)
	if !ok {
		return
	}
	v, err := hd.Held(r.Context())
	if err != nil {
		heldAnswer(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"held": v})
}

// releaseHeld lets the held send go on, once, as it was held.
func (s *Server) releaseHeld(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hold   string `json:"hold"`
		Digest string `json:"digest"`
	}
	if err := decode(r, &in); err != nil || in.Hold == "" || in.Digest == "" {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	hd, ok := s.holder(w, h)
	if !ok {
		return
	}
	p, err := hd.Release(r.Context(), in.Hold, in.Digest)
	if err != nil {
		heldAnswer(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": p})
}

// dropHeld fails the held send: nothing is sent.
func (s *Server) dropHeld(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hold string `json:"hold"`
	}
	if err := decode(r, &in); err != nil || in.Hold == "" {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	hd, ok := s.holder(w, h)
	if !ok {
		return
	}
	if err := hd.Drop(r.Context(), in.Hold); err != nil {
		heldAnswer(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// keep keeps the session from its idle end for seconds, at most a held
// send's window and a minute.
func (s *Server) keep(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Seconds int `json:"seconds"`
	}
	if err := decode(r, &in); err != nil || in.Seconds <= 0 {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	k, ok := h.sess.(browser.Keeper)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "this browser keeps no session")
		return
	}
	if err := k.Keep(r.Context(), time.Now().Add(time.Duration(in.Seconds)*time.Second)); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
