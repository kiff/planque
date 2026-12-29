package browserworker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// chrome is one headless Chromium, driven over its remote-debugging pipe
// (fds 3 and 4, JSON messages ended by a NUL): the Chrome DevTools
// Protocol with nothing but the standard library.
// eventsKept is how many of the browser's latest events are kept for waits.
const eventsKept = 500

type chrome struct {
	cmd     *exec.Cmd
	w       *os.File
	dir     string
	next    atomic.Int64
	mu      sync.Mutex
	pending map[int64]chan cdpMessage
	events  []cdpMessage // kept for waits, bounded
	dropped int          // events dropped from events' front: a wait's position counts them, so it holds across a drop
	eventCh chan struct{}
	asks    asks    // what the pages have asked for (drawn.go)
	acts    acts    // where something was done (ownpost.go)
	wrote   written // what a page wrote into its own address (written.go)
	done    chan struct{}
	err     error
	// handlers run for every event, each in a goroutine of its own, so
	// one may call the browser back (the reader never waits on them).
	handlers []func(cdpMessage)
}

// handle adds a handler for the browser's events.
func (c *chrome) handle(h func(cdpMessage)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.handlers = append(c.handlers, h)
}

type cdpMessage struct {
	ID        int64           `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// chromePath finds the browser: PLANQUE_CHROME, then the usual names, then
// the Playwright install.
func chromePath(configured string) (string, error) {
	candidates := []string{configured, os.Getenv("PLANQUE_CHROME")}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome", "chromium-headless-shell"} {
		if p, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, p)
		}
	}
	candidates = append(candidates, "/opt/pw-browsers/chromium", "/usr/bin/chromium")
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", errors.New("no Chromium found: set PLANQUE_CHROME")
}

// launch starts a Chromium that goes out only through proxy, with a fresh
// profile directory it deletes on exit, its password manager off.
func launch(ctx context.Context, path, proxy string, testCerts bool, extra ...string) (*chrome, error) {
	return launchIn(ctx, path, proxy, testCerts, "", "planque-browser-", browsePrefs, extra...)
}

// browsePrefs are a browse session's preferences: no saved passwords, so
// the browser never offers to keep what a page's sign-in form was given.
// (A payment's are payPrefs, stricter.)
var browsePrefs = []byte(`{"credentials_enable_service":false,"profile":{"password_manager_enabled":false}}`)

// launchIn is launch with the profile under root (empty, the system's
// temporary directory), its directory named prefix and something random,
// and prefs, when given, written as the profile's preferences before the
// browser starts.
func launchIn(ctx context.Context, path, proxy string, testCerts bool, root, prefix string, prefs []byte, extra ...string) (*chrome, error) {
	dir, err := os.MkdirTemp(root, prefix)
	if err != nil {
		return nil, err
	}
	if prefs != nil {
		if err := os.MkdirAll(filepath.Join(dir, "Default"), 0o700); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "Default", "Preferences"), prefs, 0o600); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
	}
	toChrome, w, err := os.Pipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	r, fromChrome, err := os.Pipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	args := launchArgs(path, dir, proxy)
	if len(extra) > 0 {
		// Before the last argument, the first page.
		args = append(append(args[:len(args)-1:len(args)-1], extra...), args[len(args)-1])
	}
	if testCerts {
		// Tests only: the shop's certificate is a test one.
		args = append([]string{"--ignore-certificate-errors"}, args...)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.ExtraFiles = []*os.File{toChrome, fromChrome}
	cmd.Dir = dir
	cmd.Env = chromeEnv(os.Getenv, dir)
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("start the browser: %w", err)
	}
	toChrome.Close()
	fromChrome.Close()
	c := &chrome{cmd: cmd, w: w, dir: dir, pending: map[int64]chan cdpMessage{}, eventCh: make(chan struct{}, 1), done: make(chan struct{})}
	go c.read(bufio.NewReaderSize(r, 1<<20))
	return c, nil
}

// chromeEnv is the browser's whole environment: the few variables it reads
// (where programs, fonts, the zone and the language are), its home in its
// own profile, and nothing else. Its temporary files go where the system's
// do (/tmp, a volume of the task's own). Never the worker's
// environment: that holds the agent's signing keys and the worker's
// settings, and a page that broke out of a renderer reads its own process's
// environment first.
func chromeEnv(getenv func(string) string, dir string) []string {
	env := []string{"HOME=" + dir}
	for _, k := range chromeEnvKept {
		if v := getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// chromeEnvKept are the worker's variables the browser is given, by name.
var chromeEnvKept = []string{"PATH", "TZ", "LANG", "LC_ALL", "FONTCONFIG_FILE", "FONTCONFIG_PATH", "XDG_CACHE_HOME"}

// launchArgs are the browser's flags: headless, a profile of its own, and
// every way out through the proxy. Chromium's headless shell (the image's
// browser: no GTK, so none of the desktop libraries a page never reaches)
// is headless by itself and takes plain --headless; a full Chromium runs
// its new headless mode. In the headless shell, --force-webrtc-ip-handling-policy
// and --disable-extensions, --disable-sync and --disable-translate do nothing:
// it has no WebRTC policy, extensions, sync or translate to turn off. They stay
// for a full Chromium. WebRTC is held in both by the per-target script (attach),
// not by the flag. WebRTC's UDP (a page's STUN or TURN
// candidates) would go around an HTTP proxy, so it is confined to what
// the proxy carries, which is nothing: a page gathers no candidate and
// probes no address.
func launchArgs(path, dir, proxy string) []string {
	headless := "--headless=new"
	if headlessShell(path) {
		headless = "--headless"
	}
	return []string{
		headless, "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage",
		"--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-sync",
		"--disable-background-networking", "--disable-component-update", "--disable-default-apps",
		"--disable-translate", "--metrics-recording-only", "--mute-audio", "--hide-scrollbars",
		"--window-size=1280,900", "--lang=en-US",
		// No system keychain or keyring: on a Mac (a local run) the
		// browser's own store would otherwise ask the login keychain, which
		// shows its owner a password prompt; on Linux, a desktop keyring.
		// The profile is thrown away with the session, so nothing needs one.
		"--use-mock-keychain", "--password-store=basic",
		"--remote-debugging-pipe",
		"--user-data-dir=" + dir,
		"--proxy-server=http://" + proxy,
		// Loopback too goes through the proxy: nothing bypasses it.
		"--proxy-bypass-list=<-loopback>",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		// Every site in a process of its own, cross-site frames included:
		// the boundary the per-target script relies on, and the stronger
		// isolation anyway.
		"--site-per-process",
		// No shared workers: one isn't attached to its page, so its requests
		// would go around the session's pause (and a view act's fence).
		"--disable-blink-features=SharedWorker",
		"about:blank",
	}
}

// headlessShell says whether path is Chromium's headless shell, by its file
// name (Debian's chromium-headless-shell, or Chrome for Testing's
// chrome-headless-shell).
func headlessShell(path string) bool {
	return strings.Contains(filepath.Base(path), "headless-shell")
}

// read dispatches what the browser sends: answers to their callers, events
// to the kept list.
func (c *chrome) read(r *bufio.Reader) {
	defer close(c.done)
	for {
		line, err := r.ReadBytes(0)
		if err != nil {
			c.mu.Lock()
			c.err = errors.New("the browser ended")
			for id, ch := range c.pending {
				close(ch)
				delete(c.pending, id)
			}
			c.mu.Unlock()
			return
		}
		var m cdpMessage
		if json.Unmarshal(line[:len(line)-1], &m) != nil {
			continue
		}
		c.mu.Lock()
		if m.ID != 0 {
			if ch, ok := c.pending[m.ID]; ok {
				ch <- m
				delete(c.pending, m.ID)
			}
		} else if m.Method != "" {
			c.keep(m)
			for _, h := range c.handlers {
				go h(m)
			}
		}
		c.mu.Unlock()
	}
}

// call sends one method and waits for its answer.
func (c *chrome) call(ctx context.Context, session, method string, params any, out any) error {
	id := c.next.Add(1)
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if session != "" {
		msg["sessionId"] = session
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	ch := make(chan cdpMessage, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return c.err
	}
	c.pending[id] = ch
	c.mu.Unlock()
	if _, err := c.w.Write(append(b, 0)); err != nil {
		return fmt.Errorf("the browser isn't listening: %w", err)
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return errors.New("the browser ended")
		}
		if m.Error != nil {
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		if out != nil && len(m.Result) > 0 {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// keep adds an event for waits, dropping the oldest past eventsKept, and
// wakes a wait. c.mu is held.
func (c *chrome) keep(m cdpMessage) {
	c.follow(m)
	c.followWritten(m)
	c.events = append(c.events, m)
	if len(c.events) > eventsKept {
		c.dropped += len(c.events) - eventsKept
		c.events = c.events[len(c.events)-eventsKept:]
	}
	select {
	case c.eventCh <- struct{}{}:
	default:
	}
}

// frameAsked is why a frame's page load was last asked for, in the browser's
// own word (formSubmissionGet, initialFrameNavigation, scriptInitiated, …),
// or "" where it isn't among the events kept. The browser says it before the
// load's request pauses, and events are kept in the order they came, so a
// paused load's reason is there already.
func (c *chrome) frameAsked(frame string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range slices.Backward(c.events) {
		if e.Method != "Page.frameRequestedNavigation" {
			continue
		}
		var asked struct {
			FrameID string `json:"frameId"`
			Reason  string `json:"reason"`
		}
		if json.Unmarshal(e.Params, &asked) == nil && asked.FrameID == frame {
			return asked.Reason
		}
	}
	return ""
}

// waitEvent waits for an event of a session from position from (as
// eventsSeen gives it); it returns the position after it, for the next wait.
func (c *chrome) waitEvent(ctx context.Context, session, method string, from int) (json.RawMessage, int, error) {
	for {
		c.mu.Lock()
		// from counts every event since the browser started, dropped ones
		// too; one dropped before the wait looked is past.
		for i := max(from, c.dropped); i < c.dropped+len(c.events); i++ {
			e := c.events[i-c.dropped]
			if e.Method == method && (session == "" || e.SessionID == session) {
				c.mu.Unlock()
				return e.Params, i + 1, nil
			}
		}
		from = c.dropped + len(c.events)
		c.mu.Unlock()
		select {
		case <-c.eventCh:
		case <-c.done:
			return nil, from, errors.New("the browser ended")
		case <-ctx.Done():
			return nil, from, ctx.Err()
		}
	}
}

// eventsSeen is how many events the browser has sent: the point a wait
// starts from. It counts the ones dropped from what's kept, so a wait that
// starts after eventsKept events still sees the next one.
func (c *chrome) eventsSeen() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dropped + len(c.events)
}

// stop ends the browser and deletes its profile: nothing it wrote stays.
// The whole process group is killed after the browser closes (or is found
// dead), so no child process is left to write to the profile once it is
// deleted; the delete is tried again while a straggler exits.
func (c *chrome) stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = c.call(ctx, "", "Browser.close", nil, nil)
	cancel()
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
	}
	killGroup(c.cmd)
	_ = c.cmd.Wait()
	c.w.Close()
	for attempt := 0; attempt < 20; attempt++ {
		if err := os.RemoveAll(c.dir); err == nil {
			if _, err := os.Stat(c.dir); errors.Is(err, os.ErrNotExist) {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ChromePath is the browser the worker would run, or why none: for a test
// elsewhere to skip when there is none.
func ChromePath(configured string) (string, error) { return chromePath(configured) }
