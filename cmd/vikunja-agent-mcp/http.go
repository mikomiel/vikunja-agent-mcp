package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

const (
	mcpPath           = "/mcp"
	maxRequestBytes   = 4 << 20
	maxUnreadBytes    = 256 << 10 // As much as net/http reads itself to keep a connection open.
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	restTimeout       = 5 * time.Second  // For what a refusal left of the body.
	writeMargin       = 30 * time.Second // For the answer of a tool call that took as long as it can.
	idleTimeout       = 2 * time.Minute
	refusalInterval   = time.Second // Between two log lines about refused requests, for each reason.
)

// listen opens the address of the settings. An IPv4 address is served on IPv4 only: Go would serve
// 0.0.0.0 on IPv6 too.
func listen(ctx context.Context, address string) (net.Listener, error) {
	network := "tcp"
	if host, _, err := net.SplitHostPort(address); err == nil && net.ParseIP(host).To4() != nil {
		network = "tcp4"
	}
	var options net.ListenConfig
	listener, err := options.Listen(ctx, network, address)
	if err != nil {
		return nil, fmt.Errorf("listen for HTTP: %w", err)
	}
	return listener, nil
}

// longestCall is the most time that a tool call takes. A write that is sent just before the deadline
// is waited for, and after a 401 the token is tested, each with the time limit of one request.
func longestCall(settings config.Settings) time.Duration {
	return settings.Deadline + 2*settings.Timeout + writeMargin
}

func newHTTPServer(server *service, settings config.Settings, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           httpHandler(server, settings, log),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      readTimeout + longestCall(settings),
		IdleTimeout:       idleTimeout,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelError),
	}
}

// serveHTTP serves MCP until ctx ends, and then lets the calls in flight finish. It does not serve
// without a token on an address that others can reach: the settings see only the name of the host,
// and a name such as localhost can resolve to such an address.
func serveHTTP(ctx context.Context, listener net.Listener, server *service, settings config.Settings, log *slog.Logger) error {
	address, ok := listener.Addr().(*net.TCPAddr)
	exposed := !ok || !address.IP.IsLoopback()
	if exposed && settings.AuthToken == "" {
		return errors.Join(fmt.Errorf("the server would listen on %s, which others can reach: "+
			"set VIKUNJA_MCP_AUTH_TOKEN or VIKUNJA_MCP_AUTH_TOKEN_FILE",
			listener.Addr()), listener.Close())
	}
	serving := newHTTPServer(server, settings, log)
	log.Info("serving MCP over HTTP", "address", listener.Addr().String(), "path", mcpPath,
		"token_required", settings.AuthToken != "")
	if exposed {
		log.Warn("this server speaks plain HTTP, so others on the network can read the token: " +
			"put a proxy with TLS in front of it")
	}
	served := make(chan error, 1)
	go func() { served <- serving.Serve(listener) }()
	select {
	case err := <-served:
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
	}
	// A call in flight may be writing to Vikunja, so it gets the time that a call may take.
	stopping, cancel := context.WithTimeout(context.WithoutCancel(ctx), longestCall(settings))
	defer cancel()
	if err := serving.Shutdown(stopping); err != nil {
		return fmt.Errorf("stop the HTTP server: %w", errors.Join(err, serving.Close()))
	}
	return nil
}

// httpHandler puts the checks of a request in front of the routes: its Host, then its origin, then
// its token.
func httpHandler(server *service, settings config.Settings, log *slog.Logger) http.Handler {
	routes := http.NewServeMux()
	routes.Handle(mcpPath, mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server.Server },
		&mcp.StreamableHTTPOptions{Stateless: true, MaxRequestBodyBytes: maxRequestBytes,
			DisableLocalhostProtection: true})) // Its check of Host takes no other name: onlyKnownHosts makes it.
	routes.Handle("GET "+readyPath, server.ready) // Behind the token: it asks Vikunja.
	var handler http.Handler = routes
	if settings.AuthToken != "" {
		handler = withToken(settings.AuthToken, log, handler)
	}
	// Health is in front of the token, because it says only that the process serves. No ServeMux
	// picks it out: one would redirect an unclean path before the token is checked.
	open := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == healthPath && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			healthy(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	})
	return readRest(onlyKnownHosts(settings, log, http.NewCrossOriginProtection().Handler(open)))
}

// readRest reads what a refusal left of the body. A client that asks to close the connection gets a
// reset for body bytes that arrive after the close, and on Windows a reset can discard the answer.
// The short answer of a refusal is sent only when this returns. A client that waits for
// "100 Continue" has sent no body, and a read would ask for it. A client that stalls gets its answer
// after restTimeout. The server sets its own deadline again for the next request.
func readRest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if r.Header.Get("Expect") == "" {
			// A test without a connection has no deadline to set.
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(restTimeout))
			_, _ = io.CopyN(io.Discard, r.Body, maxUnreadBytes) // An error leaves the answer as it is.
		}
	})
}

// onlyKnownHosts gives nothing to a page that a browser was led to by DNS rebinding: a request that
// arrives on a loopback address must name this machine or an allowed host. With allowed hosts, a
// request on any other address must too. A probe of 127.0.0.1 or localhost names this machine.
func onlyKnownHosts(settings config.Settings, log *slog.Logger, next http.Handler) http.Handler {
	refused := refusals{log: log, reason: "invalid_host"}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		checked := len(settings.AllowedHosts) > 0 || ok && config.IsLoopback(local.String())
		if checked && !settings.Allows(r.Host) {
			refused.add(r)
			http.Error(w, "Forbidden: invalid Host header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withToken lets through only a request with the token. Both sides are hashed, so that the time of
// the comparison says nothing about the token.
func withToken(token string, log *slog.Logger, next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(token))
	refused := refusals{log: log, reason: "unauthorized"}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, given, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		got := sha256.Sum256([]byte(strings.TrimSpace(given)))
		if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			refused.add(r)
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "a valid bearer token is required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// refusals logs the requests that one check refuses. Anybody can send them, so a line holds only the
// start of the path, which the log escapes, and there is at most one line in refusalInterval.
type refusals struct {
	log    *slog.Logger
	reason string

	lock    sync.Mutex
	logged  time.Time
	omitted int // Refusals without a line since the last line.
}

func (r *refusals) add(request *http.Request) {
	r.lock.Lock()
	defer r.lock.Unlock()
	if !r.logged.IsZero() && time.Since(r.logged) < refusalInterval {
		r.omitted++
		return
	}
	r.log.Warn("request refused", "path", fmt.Sprintf("%.100s", request.URL.Path), "reason", r.reason, "omitted", r.omitted)
	r.logged, r.omitted = time.Now(), 0
}
