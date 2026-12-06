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
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/kiff/planque/internal/browserworker"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/webbotauth"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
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
	signer, err := webbotauth.FromSettings(os.Getenv("PLANQUE_AGENT_ORIGIN"), os.Getenv("PLANQUE_AGENT_KEYS"))
	if err != nil {
		logger.Error(logerr.Text(err))
		os.Exit(2)
	}
	var agent *browserworker.Agent
	if signer != nil {
		agent = &browserworker.Agent{Signer: signer, Token: webbotauth.AgentToken}
		logger.Info("web bot auth on", slog.String("agent", signer.Agent), slog.String("keyid", signer.KeyID()))
	}
	srv := &browserworker.Server{Local: &browserworker.Local{Options: browserworker.Options{Chrome: os.Getenv("PLANQUE_CHROME"), Logger: logger, Agent: agent}, MaxSessions: maxSessions},
		KeySHA256: keySum, Idle: idle, Logger: logger}
	hs := &http.Server{Addr: listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
		<-stop
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
		_ = hs.Shutdown(ctx)
	}()
	logger.Info("browser worker listening", slog.String("addr", listen))
	if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("serve", logerr.Err(err))
		os.Exit(1)
	}
}
