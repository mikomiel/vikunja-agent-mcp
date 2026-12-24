package main

import (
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
	serving := httptest.NewServer(httpHandler(server, "synthetic-token"))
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
	serving := httptest.NewServer(httpHandler(server, ""))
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
