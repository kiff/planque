// Command browserworker is the browser worker (kiff/planque#86): the
// headless browser planque drives for a browser grant, run next to planque
// (hosted) or beside it (self-hosted), reached only by planque with the
// shared key.
//
// Environment:
//
//	PLANQUE_WORKER_LISTEN      address to listen on (default :8787)
//	PLANQUE_WORKER_KEY_SHA256  SHA-256, hex, of the key planque presents
//	PLANQUE_CHROME             the browser's path (default: looked up)
//	PLANQUE_WORKER_IDLE        how long an unused session lives (default 2m)
//	PLANQUE_WORKER_MAX_SESSIONS how many sessions run at once (default 3)
//	PLANQUE_WORKER_ONE_SESSION  "1": serve one browser session, then end (the
//	                            hosted worker: each gets a fresh task; a plain
//	                            read runs no browser, and doesn't count)
//	PLANQUE_WORKER_TLS          its TLS certificate and private key, PEM: set,
//	                            it serves TLS 1.3 only (planque pins the key)
//	PLANQUE_WORKER_INIT         an init (the image's tini) the worker, as a
//	                            container's first process, starts itself under
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/kiff/planque/internal/browserworker"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/trace"
	"github.com/kiff/planque/internal/webbotauth"
)

func main() {
	// Each line logged with a request's context names its trace (trace.Handler).
	logger := slog.New(trace.Handler{Next: slog.NewJSONHandler(os.Stdout, nil)})
	listen := os.Getenv("PLANQUE_WORKER_LISTEN")
	if listen == "" {
		listen = ":8787"
	}
	keySum := os.Getenv("PLANQUE_WORKER_KEY_SHA256")
	if len(keySum) != 64 {
		logger.Error("PLANQUE_WORKER_KEY_SHA256 is required: the SHA-256, hex, of planque's key")
		os.Exit(2)
	}
	idle := 2 * time.Minute
	if v := os.Getenv("PLANQUE_WORKER_IDLE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			logger.Error("PLANQUE_WORKER_IDLE isn't a duration", slog.String("value", v))
			os.Exit(2)
		}
		idle = d
	}
	maxSessions := 0
	if v := os.Getenv("PLANQUE_WORKER_MAX_SESSIONS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			logger.Error("PLANQUE_WORKER_MAX_SESSIONS is a count of at least 1", slog.String("value", v))
			os.Exit(2)
		}
		maxSessions = n
	}
	// The agent's identity (Web Bot Auth): each request signed, the
	// product token in the User-Agent, robots.txt obeyed. Unset, none.
	// The seeds leave the environment first: started again without them,
	// they're read from a pipe (hideKeys), so no process can read them from
	// this one's /proc environ.
	self, err := os.Executable()
	if err != nil {
		logger.Error("the worker's own path couldn't be read", logerr.Err(err))
		os.Exit(2)
	}
	// As a container's first process, the worker becomes its init first,
	// with the seeds already out of the environment (underInit).
	if err := underInit(self, os.Args, os.Environ()); err != nil {
		logger.Error("the worker couldn't start its init", logerr.Err(err))
		os.Exit(2)
	}
	keys, err := hideKeys(self, os.Args, os.Environ())
	if err != nil {
		logger.Error(logerr.Text(err))
		os.Exit(2)
	}
	signer, err := webbotauth.FromSettings(os.Getenv("PLANQUE_AGENT_ORIGIN"), keys.Agent)
	if err != nil {
		logger.Error(logerr.Text(err))
		os.Exit(2)
	}
	var agent *browserworker.Agent
	if signer != nil {
		agent = &browserworker.Agent{Signer: signer, Token: webbotauth.AgentToken}
		logger.Info("web bot auth on", slog.String("agent", signer.Agent), slog.String("keyid", signer.KeyID()))
	}
	oneSession := os.Getenv("PLANQUE_WORKER_ONE_SESSION") == "1"
	if oneSession && maxSessions != 1 {
		// One session in the task's life means one at a time too.
		logger.Error("PLANQUE_WORKER_ONE_SESSION needs PLANQUE_WORKER_MAX_SESSIONS=1")
		os.Exit(2)
	}
	// A worker for plain reads alone runs no browser: it serves any account's
	// plain read, one after another, and no other session.
	plainOnly := os.Getenv("PLANQUE_WORKER_PLAIN_ONLY") == "1"
	if plainOnly && oneSession {
		logger.Error("PLANQUE_WORKER_PLAIN_ONLY runs no browser, so it takes no PLANQUE_WORKER_ONE_SESSION")
		os.Exit(2)
	}
	srv := &browserworker.Server{Local: &browserworker.Local{Options: browserworker.Options{Chrome: os.Getenv("PLANQUE_CHROME"), Logger: logger, Agent: agent}, MaxSessions: maxSessions, PlainOnly: plainOnly},
		KeySHA256: keySum, Idle: idle, Logger: logger, OneSession: oneSession, PlainOnly: plainOnly}
	if oneSession {
		// The task before this one ended before it started: waiting out the
		// longest spacing the agent keeps first means no site is visited
		// sooner than it asks, though each task keeps its pace in memory.
		srv.NotBefore = time.Now().Add(browserworker.MaxCrawlDelay)
	}
	hs := &http.Server{Addr: listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	if keys.TLS != "" {
		cfg, pin, err := serverTLS(keys.TLS)
		if err != nil {
			logger.Error(logerr.Text(err))
			os.Exit(2)
		}
		hs.TLSConfig = cfg
		logger.Info("tls on", slog.String("pin", pin))
	} else {
		logger.Warn("tls off: what crosses to planque is readable on the private network")
	}
	// The one session over, the server stops once its last answer is
	// written, and the process exits 0: ECS starts a fresh task. main waits
	// for the shutdown to finish, so the close's own answer is never cut.
	//
	// Stopped (a deploy or the weekly roll: SIGTERM), it drains first: no
	// new session, while the open one runs on for up to drain, then the
	// browsers close. drain plus the two 10-second closes fit inside the
	// task's stopTimeout (deploy/browserworker/aws.sh sets both), so ECS
	// never kills the worker mid-close.
	drain, err := drainFor(os.Getenv("PLANQUE_WORKER_DRAIN"))
	if err != nil {
		logger.Error(logerr.Text(err))
		os.Exit(2)
	}
	shutDown := make(chan struct{})
	var once sync.Once
	shutdown := func(browsers bool) {
		once.Do(func() {
			defer close(shutDown)
			if browsers {
				dctx, dcancel := context.WithTimeout(context.Background(), drain)
				if !srv.Drain(dctx) {
					logger.Warn("stopping: a session was still open after the drain, so it's closed", slog.Duration("drain", drain))
				}
				dcancel()
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				srv.Shutdown(ctx)
				cancel()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = hs.Shutdown(ctx)
		})
	}
	srv.Ended = func() { shutdown(false) }
	go func() {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
		<-stop
		shutdown(true)
	}()
	logger.Info("browser worker listening", slog.String("addr", listen))
	serve := hs.ListenAndServe
	if hs.TLSConfig != nil {
		serve = func() error { return hs.ListenAndServeTLS("", "") }
	}
	if err := serve(); err != nil && err != http.ErrServerClosed {
		logger.Error("serve", logerr.Err(err))
		os.Exit(1)
	}
	<-shutDown
}

// drainFor is how long a stopped worker lets its open session run on
// (PLANQUE_WORKER_DRAIN, whole seconds, 0 for none): 15 seconds unset,
// which fits ECS's default stopTimeout of 30 with the closes after it.
func drainFor(v string) (time.Duration, error) {
	if v == "" {
		return 15 * time.Second, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 100 {
		return 0, fmt.Errorf("PLANQUE_WORKER_DRAIN is whole seconds from 0 to 100, not %q", v)
	}
	return time.Duration(n) * time.Second, nil
}
