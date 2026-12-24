package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

const (
	mcpPath           = "/mcp"
	maxRequestBytes   = 4 << 20
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	writeMargin       = 30 * time.Second // For the answer of a tool call that took as long as it can.
	idleTimeout       = 2 * time.Minute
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
		Handler:           httpHandler(server, settings.AuthToken),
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

// httpHandler puts the checks of a request in front of MCP. A request from a page of another origin
// is refused here, and a foreign Host on a loopback address is refused by the SDK.
func httpHandler(server *service, token string) http.Handler {
	routes := http.NewServeMux()
	routes.Handle(mcpPath, mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server.Server },
		&mcp.StreamableHTTPOptions{Stateless: true, MaxRequestBodyBytes: maxRequestBytes}))
	routes.Handle("GET "+readyPath, onlyLocalHost(server.ready)) // Behind the token: it asks Vikunja.
	var handler http.Handler = routes
	if token != "" {
		handler = withToken(token, handler)
	}
	// Health is in front of the token, because it says only that the process serves. No ServeMux
	// picks it out: one would redirect an unclean path before the token is checked.
	alive := onlyLocalHost(http.HandlerFunc(healthy))
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == healthPath && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			alive.ServeHTTP(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	}))
}

// withToken lets through only a request with the token. Both sides are hashed, so that the time of
// the comparison says nothing about the token.
func withToken(token string, next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, given, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		got := sha256.Sum256([]byte(strings.TrimSpace(given)))
		if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "a valid bearer token is required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
