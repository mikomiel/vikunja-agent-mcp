package main

import (
	"context"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

// takes answers as a Vikunja that takes every token.
func takes(w http.ResponseWriter, _ *http.Request) {
	fmt.Fprint(w, `{"message":"ok","permissions":{}}`)
}

// probed returns the HTTP server of this environment in front of a Vikunja that answers with
// handler, the service behind it, and what it logs.
func probed(t *testing.T, environment map[string]string, handler http.HandlerFunc) (*httptest.Server, *service, *strings.Builder) {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	if _, set := environment["VIKUNJA_URL"]; !set {
		environment["VIKUNJA_URL"] = upstream.URL
	}
	log := &strings.Builder{}
	server, settings, err := newServer(from(environment), slog.New(slog.NewTextHandler(log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	serving := httptest.NewServer(httpHandler(server, settings, slog.New(slog.NewTextHandler(log, nil))))
	t.Cleanup(serving.Close)
	return serving, server, log
}

// probe sends a request with the headers, and returns the status and the body.
func probe(t *testing.T, serving *httptest.Server, path string, headers ...string) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, serving.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		if headers[i] == "Host" {
			request.Host = headers[i+1]
		} else {
			request.Header.Set(headers[i], headers[i+1])
		}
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
	return response.StatusCode, strings.TrimSpace(string(body))
}

// Health needs no token and no Vikunja. Readiness needs the token, because it asks Vikunja.
func TestHealthIsOpenAndReadinessIsNot(t *testing.T) {
	var asked atomic.Int32
	serving, _, _ := probed(t, map[string]string{
		"VIKUNJA_TOKEN": "synthetic-token", "VIKUNJA_MCP_AUTH_TOKEN": "synthetic-client",
	}, func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})
	for _, authorization := range []string{"", "Bearer another"} {
		if status, body := probe(t, serving, "/healthz", "Authorization", authorization); status != http.StatusOK || body != "ok" {
			t.Errorf("health with %q gave %d %q", authorization, status, body)
		}
		if status, _ := probe(t, serving, "/readyz", "Authorization", authorization); status != http.StatusUnauthorized {
			t.Errorf("readiness with %q gave %d", authorization, status)
		}
	}
	head, err := serving.Client().Head(serving.URL + "/healthz") // Some monitors send HEAD.
	if err != nil {
		t.Fatal(err)
	}
	if err := head.Body.Close(); err != nil || head.StatusCode != http.StatusOK {
		t.Errorf("HEAD of health gave %d and %v", head.StatusCode, err)
	}
	if asked.Load() != 0 {
		t.Errorf("Vikunja got %d requests", asked.Load())
	}
	status, body := probe(t, serving, "/readyz", "Authorization", "Bearer synthetic-client")
	if status != http.StatusServiceUnavailable || body != "http_502" {
		t.Errorf("readiness gave %d %q", status, body)
	}
}

func TestProbesNameALoopbackHost(t *testing.T) {
	serving, _, _ := probed(t, map[string]string{"VIKUNJA_TOKEN": "synthetic-token"}, takes)
	for _, path := range []string{"/healthz", "/readyz"} {
		for host, want := range map[string]int{
			"127.0.0.1:8000": http.StatusOK, "localhost": http.StatusOK, "LocalHost:8000": http.StatusOK,
			"[::1]:8000": http.StatusOK, "[::1]": http.StatusOK,
			"evil.example": http.StatusForbidden, "localhost.evil.example:8000": http.StatusForbidden,
		} {
			if status, _ := probe(t, serving, path, "Host", host); status != want {
				t.Errorf("%s with the host %s gave %d, want %d", path, host, status, want)
			}
		}
	}
	// A probe of another machine, or of an orchestrator, arrives on another address and names it.
	request := httptest.NewRequestWithContext(context.WithValue(t.Context(), http.LocalAddrContextKey,
		&net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 8000}), http.MethodGet, "http://192.0.2.1:8000/healthz", nil)
	answer := httptest.NewRecorder()
	onlyKnownHosts(config.Settings{}, slog.New(slog.DiscardHandler), http.HandlerFunc(healthy)).ServeHTTP(answer, request)
	if answer.Code != http.StatusOK {
		t.Errorf("a probe on another address gave %d", answer.Code)
	}
}

func TestReadinessNamesWhatIsWrong(t *testing.T) {
	answers := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/v2/token/test" {
				t.Errorf("readiness sent %s %s", r.Method, r.URL.Path)
			}
			w.WriteHeader(status)
			fmt.Fprint(w, body)
		}
	}
	for _, one := range []struct {
		name, token  string
		vikunja      http.HandlerFunc
		status       int
		body, logged string
	}{
		{"a valid token", "synthetic-token", takes, 200, "ok", ""},
		{"no token", "", takes, 503, "token", "level=ERROR msg=\"not ready\" setting=VIKUNJA_TOKEN code=token"},
		{"a refused token", "synthetic-token", answers(401, `{"code":11,"message":"private words"}`), 503, "http_401",
			"level=ERROR msg=\"not ready\" setting=VIKUNJA_TOKEN code=http_401 reason=token_invalid"},
		{"a 401 of a proxy", "synthetic-token", answers(401, "{}"), 503, "http_401",
			"level=ERROR msg=\"not ready\" setting=VIKUNJA_TOKEN code=http_401 reason=unknown"},
		{"a wrong path", "synthetic-token", answers(404, ""), 503, "http_404", "level=WARN"},
		{"a page of a proxy", "synthetic-token", answers(200, "<html>private words"), 503, "decode", "level=WARN"},
		{"another service", "synthetic-token", answers(200, `{"status":"private words"}`), 503, "decode", "level=WARN"},
		{"a null answer", "synthetic-token", answers(200, "null"), 503, "decode", "level=WARN"},
		{"no permissions", "synthetic-token", answers(200, `{"permissions":{}}`), 200, "ok", ""},
		{"null permissions", "synthetic-token", answers(200, `{"permissions":null}`), 200, "ok", ""},
		{"Vikunja 2.8.0", "synthetic-token",
			answers(200, `{"$schema":"http://vikunja.example/api/v2/schemas/TokenTestBodyBody.json","message":"ok"}`), 200, "ok", ""},
		{"another service that is well", "synthetic-token", answers(200, `{"message":"ok"}`), 503, "decode", "level=WARN"},
		{"no Vikunja", "synthetic-token", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, 503, "network", "level=WARN"},
	} {
		t.Run(one.name, func(t *testing.T) {
			environment := map[string]string{"VIKUNJA_TOKEN": one.token}
			serving, _, log := probed(t, environment, one.vikunja)
			status, body := probe(t, serving, "/readyz")
			if status != one.status || body != one.body { // So no address, name or upstream text.
				t.Errorf("got %d %q, want %d %q", status, body, one.status, one.body)
			}
			if !strings.Contains(log.String(), one.logged) || one.logged == "" && log.Len() != 0 ||
				strings.Contains(log.String(), "private") || strings.Contains(log.String(), "synthetic") {
				t.Errorf("logged %q, want %q", log, one.logged)
			}
		})
	}
}

func TestTheCAFileReachesTheClient(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(takes))
	defer upstream.Close()
	file := write(t, "ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})))
	serving, _, log := probed(t, map[string]string{
		"VIKUNJA_TOKEN": "synthetic-token", "VIKUNJA_URL": upstream.URL, "VIKUNJA_CA_FILE": file,
	}, takes)
	if status, body := probe(t, serving, "/readyz"); status != 200 {
		t.Errorf("got %d %q and logged %q", status, body, log)
	}
}

func TestReadinessHasADeadline(t *testing.T) {
	release := make(chan struct{})
	serving, server, _ := probed(t, map[string]string{"VIKUNJA_TOKEN": "synthetic-token"},
		func(http.ResponseWriter, *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	server.ready.deadline = 50 * time.Millisecond
	started := time.Now()
	// The limit of one request is 30 s.
	if status, body := probe(t, serving, "/readyz"); status != 503 || body != "timeout" || time.Since(started) > 10*time.Second {
		t.Errorf("got %d %q after %s", status, body, time.Since(started))
	}
}

// Actors can share a token, and parallel probes can share a check.
func TestEachTokenIsCheckedOnceForTheCacheTime(t *testing.T) {
	policy := write(t, "config.toml", "[actors.first]\ntoken_env = 'ONE'\n[actors.second]\ntoken_env = 'TWO'\n"+
		"[actors.third]\ntoken_env = 'ONE'\n")
	var lock sync.Mutex
	asked := map[string]int{}
	var refuse atomic.Bool
	environment := map[string]string{"VIKUNJA_MCP_CONFIG": policy, "ONE": "synthetic-one", "TWO": "synthetic-two"}
	serving, server, log := probed(t, environment, func(w http.ResponseWriter, r *http.Request) {
		lock.Lock()
		asked[r.Header.Get("Authorization")]++
		lock.Unlock()
		time.Sleep(50 * time.Millisecond) // The other probes arrive while this check runs.
		if refuse.Load() && r.Header.Get("Authorization") == "Bearer synthetic-two" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		takes(w, r)
	})
	probes := func(want string) {
		t.Helper()
		var all sync.WaitGroup
		for range 8 {
			all.Go(func() {
				response, err := serving.Client().Get(serving.URL + "/readyz")
				if err != nil {
					t.Error(err)
					return
				}
				defer response.Body.Close() // Only read from.
				if body, err := io.ReadAll(response.Body); err != nil || strings.TrimSpace(string(body)) != want {
					t.Errorf("got %q and %v, want %q", body, err, want)
				}
			})
		}
		all.Wait()
	}
	counted := func(want int) {
		t.Helper()
		lock.Lock()
		defer lock.Unlock()
		if len(asked) != 2 || asked["Bearer synthetic-one"] != want || asked["Bearer synthetic-two"] != want {
			t.Errorf("the tokens were checked %v times, want %d each", asked, want)
		}
	}
	probes("ok")
	refuse.Store(true)
	probes("ok") // The answer is kept.
	counted(1)
	server.ready.keep = 0
	// One probe, because with no cache time each probe makes its own check.
	if status, body := probe(t, serving, "/readyz"); status != 503 || body != "http_401" {
		t.Errorf("after the cache time: %d %q", status, body)
	}
	counted(2)
	if !strings.Contains(log.String(), "setting=TWO ") || strings.Contains(log.String(), "setting=ONE") {
		t.Errorf("logged %q, want the setting that failed", log)
	}
}

func TestAProbeThatGivesUpDoesNotFailTheCheck(t *testing.T) {
	arrived, release := make(chan struct{}), make(chan struct{})
	var asked atomic.Int32
	_, server, _ := probed(t, map[string]string{"VIKUNJA_TOKEN": "synthetic-token"}, func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 {
			close(arrived)
		}
		<-release
		takes(w, r)
	})
	ctx, giveUp := context.WithCancel(t.Context())
	got := make(chan string)
	go func() { got <- server.ready.state(ctx) }()
	<-arrived
	giveUp()
	time.Sleep(50 * time.Millisecond) // A check that ended with its probe would be over by now.
	close(release)
	if first, next := <-got, server.ready.state(t.Context()); first != "" || next != "" || asked.Load() != 1 {
		t.Errorf("got %q and %q with %d checks", first, next, asked.Load())
	}
}

// A pinned server never acts for another actor, so it does not test the token of one.
func TestReadinessLeavesTheTokensOfOthersAlone(t *testing.T) {
	policy := write(t, "config.toml", "[actors.first]\ntoken_env = 'ONE'\n[actors.second]\ntoken_env = 'TWO'\n")
	serving, _, _ := probed(t, map[string]string{
		"VIKUNJA_MCP_CONFIG": policy, "VIKUNJA_MCP_PINNED_ACTOR": "first", "ONE": "synthetic-one",
	}, takes)
	if status, body := probe(t, serving, "/readyz"); status != 200 {
		t.Errorf("got %d %q", status, body)
	}
}
