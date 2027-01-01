package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

const hello = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":` +
	`{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`

func TestOnlyTheTokenOpensTheServer(t *testing.T) {
	server, _, err := newServer(from(nil), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	serving := httptest.NewServer(httpHandler(server, config.Settings{AuthToken: "synthetic-token"}, slog.New(slog.DiscardHandler)))
	t.Cleanup(serving.Close)
	// A redirect of a request without the token must not pass for the 401 of its target.
	serving.Client().CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, one := range []struct {
		authorization, path string
		status              int
	}{
		{"Bearer synthetic-token", "/mcp", http.StatusOK},
		{"bearer synthetic-token", "/mcp", http.StatusOK},
		{"", "/mcp", http.StatusUnauthorized},
		{"synthetic-token", "/mcp", http.StatusUnauthorized},
		{"Basic synthetic-token", "/mcp", http.StatusUnauthorized},
		{"Bearer synthetic-token-and-more", "/mcp", http.StatusUnauthorized},
		{"Bearer synthetic", "/mcp", http.StatusUnauthorized},
		{"Bearer ", "/mcp", http.StatusUnauthorized},
		{"", "/other", http.StatusUnauthorized},
		{"", "//mcp", http.StatusUnauthorized},
		{"", "/x/../mcp", http.StatusUnauthorized},
		{"", "/healthz", http.StatusUnauthorized}, // Only a GET is open.
		{"Bearer synthetic-token", "/other", http.StatusNotFound},
	} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, serving.URL+one.path, strings.NewReader(hello))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		if one.authorization != "" {
			request.Header.Set("Authorization", one.authorization)
		}
		response, err := serving.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if err := response.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != one.status || strings.Contains(string(body), "synthetic") {
			t.Errorf("%q on %s gave %d: %s", one.authorization, one.path, response.StatusCode, body)
		}
	}
}

// A proxy on this machine forwards the name that its clients use. Another name still gets nothing,
// so DNS rebinding does not work, and the name does not replace the token.
func TestAnAllowedHostReachesEveryRoute(t *testing.T) {
	const token = "Bearer synthetic-client"
	open := map[string]int{"/mcp": http.StatusMethodNotAllowed, "/healthz": http.StatusOK, "/readyz": http.StatusOK} // For a GET.
	closed := map[string]int{"/mcp": http.StatusUnauthorized, "/healthz": http.StatusOK, "/readyz": http.StatusUnauthorized}
	refused := map[string]int{"/mcp": http.StatusForbidden, "/healthz": http.StatusForbidden, "/readyz": http.StatusForbidden}
	for _, one := range []struct {
		allowed, host, authorization string
		want                         map[string]int
	}{
		{"mcp.example.com, other.example.com", "mcp.example.com", token, open},
		{"mcp.example.com, other.example.com", "other.example.com:443", token, open},
		{"MCP.example.com", "mcp.EXAMPLE.com:8443", token, open},
		{"mcp.example.com", "LOCALHOST:8000", token, open},
		{"mcp.example.com", "[::1]:8000", token, open},
		{"mcp.example.com", "mcp.example.com", "", closed},
		{"mcp.example.com", "evil.example", token, refused},
		{"mcp.example.com", "sub.mcp.example.com", token, refused},
		{"mcp.example.com", "mcp.example.com.evil.example:443", token, refused},
		{"", "mcp.example.com", token, refused},
	} {
		environment := map[string]string{"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_TOKEN": "synthetic-token",
			"VIKUNJA_MCP_AUTH_TOKEN": "synthetic-client"}
		if one.allowed != "" {
			environment["VIKUNJA_MCP_ALLOWED_HOSTS"] = one.allowed
		}
		serving, _, _ := probed(t, environment, takes)
		for path, want := range one.want {
			if status, body := probe(t, serving, path, "Host", one.host, "Authorization", one.authorization); status != want {
				t.Errorf("%s with the host %s, allowed %q, token %q: got %d %q, want %d",
					path, one.host, one.allowed, one.authorization, status, body, want)
			}
		}
	}
}

// from192 is a request that arrived on an address that is not loopback.
func from192(t *testing.T, target, host string) *http.Request {
	request := httptest.NewRequestWithContext(context.WithValue(t.Context(), http.LocalAddrContextKey,
		&net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 8000}), http.MethodGet, target, nil)
	request.Host = host
	return request
}

func TestAllowedHostsCountOnEveryAddress(t *testing.T) {
	handler := httpHandler(&service{}, config.Settings{AllowedHosts: []string{"mcp.example.com"}}, slog.New(slog.DiscardHandler))
	for host, want := range map[string]int{
		"mcp.example.com": http.StatusOK, "localhost:8000": http.StatusOK, "192.0.2.1:8000": http.StatusForbidden,
	} {
		answer := httptest.NewRecorder()
		handler.ServeHTTP(answer, from192(t, "/healthz", host))
		if answer.Code != want {
			t.Errorf("the host %s gave %d, want %d", host, answer.Code, want)
		}
	}
}

// Anybody can send a request that is refused, so it must not forge a line, fill the log or put a
// token there.
func TestRefusedRequestsAreLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // For the time between two lines.
		log := &strings.Builder{}
		handler := httpHandler(&service{}, config.Settings{AuthToken: "synthetic-client", AllowedHosts: []string{"mcp.example.com"}},
			slog.New(slog.NewTextHandler(log, nil)))
		refuse := func(target, host string, status int, want string) {
			t.Helper()
			log.Reset()
			request := from192(t, target, host)
			request.Header.Set("Authorization", "Bearer synthetic-guess")
			answer := httptest.NewRecorder()
			handler.ServeHTTP(answer, request)
			_, got, _ := strings.Cut(log.String(), " ") // Without the time.
			if answer.Code != status || got != want {
				t.Errorf("%.50s on %s gave %d and logged %q, want %d and %q", target, host, answer.Code, got, status, want)
			}
		}
		refuse("/mcp", "evil.example", 403, "level=WARN msg=\"request refused\" path=/mcp reason=invalid_host omitted=0\n")
		refuse("/mcp", "mcp.example.com", 401, "level=WARN msg=\"request refused\" path=/mcp reason=unauthorized omitted=0\n")
		refuse("/mcp", "mcp.example.com", 401, "")
		refuse("/readyz", "mcp.example.com", 401, "")
		time.Sleep(refusalInterval)
		refuse("/x%0Alevel=ERROR", "mcp.example.com", 401,
			`level=WARN msg="request refused" path="/x\nlevel=ERROR" reason=unauthorized omitted=2`+"\n")
		time.Sleep(refusalInterval)
		refuse("/"+strings.Repeat("x", 5000), "mcp.example.com", 401,
			"level=WARN msg=\"request refused\" path=/"+strings.Repeat("x", 99)+" reason=unauthorized omitted=0\n")
	})
}

// The rest of a body that arrives after the connection is closed can cost the client its answer.
func TestARefusalReadsTheBody(t *testing.T) {
	handler := httpHandler(&service{}, config.Settings{AuthToken: "synthetic-client"}, slog.New(slog.DiscardHandler))
	for name, one := range map[string]struct {
		header, value string
		size          int
		status, left  int
	}{
		"no token":         {"", "", 1000, http.StatusUnauthorized, 0},
		"a foreign origin": {"Origin", "https://evil.example", 1000, http.StatusForbidden, 0},
		"a large body":     {"", "", maxUnreadBytes + 1000, http.StatusUnauthorized, 1000},
		"a body not sent":  {"Expect", "100-continue", 1000, http.StatusUnauthorized, 1000},
	} {
		t.Run(name, func(t *testing.T) {
			body := strings.NewReader(strings.Repeat("x", one.size))
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, mcpPath, body)
			if one.header != "" {
				request.Header.Set(one.header, one.value)
			}
			answer := httptest.NewRecorder()
			handler.ServeHTTP(answer, request)
			if answer.Code != one.status || body.Len() != one.left {
				t.Errorf("got %d with %d bytes left, want %d with %d", answer.Code, body.Len(), one.status, one.left)
			}
		})
	}
}

// piped is a listener that gives one connection, in memory, so that a test can use the time of synctest.
type piped struct {
	conn   chan net.Conn
	closed chan struct{}
}

func (p piped) Accept() (net.Conn, error) {
	select {
	case conn := <-p.conn:
		return conn, nil
	case <-p.closed:
		return nil, net.ErrClosed
	}
}
func (p piped) Close() error { close(p.closed); return nil }
func (piped) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8000} }

// A client that announces a body and sends nothing must not hold its connection for long, and the
// short deadline must not reach the next request of a client that is well.
func TestAStalledBodyDoesNotHoldTheConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		near, far := net.Pipe()
		listener := piped{make(chan net.Conn, 1), make(chan struct{})}
		listener.conn <- far
		server := newHTTPServer(&service{}, config.Settings{AuthToken: "synthetic-client"}, slog.New(slog.DiscardHandler))
		done := make(chan error, 1)
		go func() { done <- server.Serve(listener) }()
		defer func() {
			_ = near.Close()
			_ = server.Close()
			<-done
			time.Sleep(time.Second) // The server waits a moment before it closes a connection with an unread body.
		}()
		answers := bufio.NewReader(near)
		ask := func(length int, body string) time.Duration {
			t.Helper()
			start := time.Now()
			fmt.Fprintf(near, "POST /mcp HTTP/1.1\r\nHost: 127.0.0.1:8000\r\nContent-Length: %d\r\n\r\n%s", length, body)
			answer, err := http.ReadResponse(answers, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer answer.Body.Close()
			if _, err := io.Copy(io.Discard, answer.Body); err != nil || answer.StatusCode != http.StatusUnauthorized {
				t.Errorf("got %d and %v", answer.StatusCode, err)
			}
			return time.Since(start)
		}
		for range 2 {
			if took := ask(4, "body"); took != 0 {
				t.Errorf("a whole body took %s", took)
			}
			time.Sleep(2 * restTimeout)
		}
		if took := ask(10_000_000, ""); took != restTimeout {
			t.Errorf("a stalled body took %s, want %s", took, restTimeout)
		}
	})
}

// reached is a listener on an address that others can reach, whatever its name in the settings was.
type reached struct{ net.Listener }

func (reached) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 8000} }

// The settings see only the name of the host, and localhost can resolve to any address.
func TestAnAddressThatOthersReachNeedsAToken(t *testing.T) {
	server, settings, err := newServer(from(nil), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	listener, err := listen(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	err = serveHTTP(ctx, reached{listener}, server, settings, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "VIKUNJA_MCP_AUTH_TOKEN") {
		t.Errorf("got %v", err)
	}
	if _, err := listener.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("the listener is still open: %v", err)
	}
}

func TestOnlyASmallPostIsTaken(t *testing.T) {
	server, _, err := newServer(from(nil), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	serving := httptest.NewServer(httpHandler(server, config.Settings{}, slog.New(slog.DiscardHandler)))
	t.Cleanup(serving.Close)
	large := strings.Repeat(" ", maxRequestBytes) + hello
	for name, one := range map[string]struct {
		method string
		body   io.Reader
		status int
	}{
		"a call":                 {http.MethodPost, strings.NewReader(hello), http.StatusOK},
		"a large body":           {http.MethodPost, strings.NewReader(large), http.StatusRequestEntityTooLarge},
		"a large body in chunks": {http.MethodPost, struct{ io.Reader }{strings.NewReader(large)}, http.StatusRequestEntityTooLarge},
		"a GET":                  {http.MethodGet, nil, http.StatusMethodNotAllowed},
		"a DELETE":               {http.MethodDelete, nil, http.StatusMethodNotAllowed},
	} {
		t.Run(name, func(t *testing.T) {
			request, err := http.NewRequestWithContext(t.Context(), one.method, serving.URL+mcpPath, one.body)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json, text/event-stream")
			response, err := serving.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			if err := response.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != one.status {
				t.Errorf("got %d, want %d", response.StatusCode, one.status)
			}
		})
	}
}

// The answer of a write that took as long as a call can still has to go out.
func TestAnAnswerHasTheTimeOfTheLongestCall(t *testing.T) {
	settings := config.Settings{Deadline: time.Minute, Timeout: 2 * time.Minute}
	serving := newHTTPServer(&service{}, settings, slog.New(slog.DiscardHandler))
	// After a write that gets a 401, the token is tested.
	if longest := settings.Deadline + 2*settings.Timeout; serving.WriteTimeout <= longest {
		t.Errorf("the server writes for %s, and a call takes up to %s", serving.WriteTimeout, longest)
	}
}

// A call that is cut off may have written to Vikunja, and its caller would not know what. A write
// that was sent is waited for also after the deadline of its call.
func TestStopLetsACallInFlightFinish(t *testing.T) {
	arrived, release := make(chan struct{}, 1), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1","project_id":2}`)
			return
		}
		arrived <- struct{}{}
		<-release
		fmt.Fprint(w, `{"id":99}`)
	}))
	t.Cleanup(upstream.Close)
	server, settings, err := newServer(from(map[string]string{
		"VIKUNJA_URL": upstream.URL, "VIKUNJA_TOKEN": "synthetic-token", "VIKUNJA_DEADLINE": "2",
	}), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	listener, err := listen(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	served := make(chan error, 1)
	go func() { served <- serveHTTP(ctx, listener, server, settings, slog.New(slog.DiscardHandler)) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: "http://" + listener.Addr().String() + mcpPath,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	answered := make(chan error, 1)
	go func() {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_comment",
			Arguments: map[string]any{"task_id": 7, "comment": "Ready"}})
		if err == nil && result.IsError {
			err = fmt.Errorf("the call failed: %s", result.Content[0].(*mcp.TextContent).Text)
		}
		answered <- err
	}()
	select {
	case <-arrived:
	case err := <-answered:
		t.Fatalf("the call ended before it reached Vikunja: %v", err)
	}
	stop()
	for limit := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		connection, err := net.Dial("tcp", listener.Addr().String())
		if err != nil {
			break // The server has begun to stop.
		}
		_ = connection.Close() // Only opened to see whether the server still listens.
		if time.Now().After(limit) {
			t.Fatal("the server still listens")
		}
	}
	time.Sleep(2 * time.Second) // The deadline of the call is over then.
	close(release)
	if err := <-answered; err != nil {
		t.Errorf("the call in flight: %v", err)
	}
	_ = session.Close() // The server is gone, so the end of the session cannot be told to it.
	if err := <-served; err != nil {
		t.Errorf("the server stopped with: %v", err)
	}
}
