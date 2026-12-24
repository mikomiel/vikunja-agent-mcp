package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const (
	healthPath    = "/healthz"
	readyPath     = "/readyz"
	readyFor      = 30 * time.Second // How long an answer of /readyz is kept.
	readyDeadline = 10 * time.Second // For one check, over all of its tokens.
)

func healthy(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") }

// readiness answers /readyz: whether Vikunja takes every token that a call can use. A reply holds
// "ok" or the code of a failure and nothing else; the log names the setting of the token.
type readiness struct {
	actors         *config.Actors
	client         *vikunja.Client
	log            *slog.Logger
	keep, deadline time.Duration

	lock    sync.Mutex // Held during a check, so that parallel probes wait for its answer.
	checked time.Time
	failed  string // The code of the last check, or "".
}

func (r *readiness) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	if code := r.state(request.Context()); code != "" {
		http.Error(w, code, http.StatusServiceUnavailable)
		return
	}
	healthy(w, request)
}

func (r *readiness) state(ctx context.Context) string {
	r.lock.Lock()
	defer r.lock.Unlock()
	if r.checked.IsZero() || time.Since(r.checked) >= r.keep {
		// A probe that gives up must not turn the answer that is kept into a failure.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.deadline)
		defer cancel()
		r.failed = r.check(ctx)
		r.checked = time.Now()
	}
	return r.failed
}

// check tests the tokens side by side, so that each one has the whole deadline.
func (r *readiness) check(ctx context.Context) string {
	tokens := r.actors.Tokens()
	failures := make([]error, len(tokens))
	var checks sync.WaitGroup
	for i, token := range tokens {
		checks.Go(func() {
			if token.Value == "" {
				failures[i] = &vikunja.Error{Kind: vikunja.NoToken}
				return
			}
			failures[i] = r.client.Call(token).CheckToken(ctx)
		})
	}
	checks.Wait()
	first := ""
	for i, err := range failures {
		if err == nil {
			continue
		}
		code, reason := "internal", ""
		if failed, ok := errors.AsType[*vikunja.Error](err); ok {
			code, reason = failed.Code(), failed.Reason
		}
		fields := []any{"setting", tokens[i].Name, "code", code}
		if reason != "" {
			fields = append(fields, "reason", reason)
		}
		// Whatever the code means for one call, here it stops the server from being ready.
		r.log.Log(ctx, max(tools.Level(code), slog.LevelWarn), "not ready", fields...)
		if first == "" {
			first = code
		}
	}
	return first
}

// onlyLocalHost does for the other routes what the SDK does for MCP: a request that arrives on a
// loopback address must name a loopback host, so that a page that a browser was led to by DNS
// rebinding gets nothing. A probe of 127.0.0.1 or localhost names one.
func onlyLocalHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		if ok && isLoopback(local.String()) && !isLoopback(r.Host) {
			http.Error(w, "Forbidden: invalid Host header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopback reports whether an address, with or without a port, names this machine.
func isLoopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = strings.Trim(address, "[]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}
