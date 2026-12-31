package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// connect returns a client of the server that this environment gives.
func connect(t *testing.T, environment map[string]string, log *strings.Builder) *mcp.ClientSession {
	t.Helper()
	server, _, err := newServer(from(environment),
		slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	if err != nil {
		t.Fatal(err)
	}
	here, there := mcp.NewInMemoryTransports()
	if _, err := server.Connect(t.Context(), there, nil); err != nil {
		t.Fatal(err)
	}
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), here, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() }) // Nothing to lose at the end of a test.
	return client
}

// whoami returns whether the call failed, and its whole answer as text.
func whoami(t *testing.T, client *mcp.ClientSession, arguments map[string]any) (bool, string) {
	t.Helper()
	answer, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_whoami", Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	shown, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	return answer.IsError, string(shown)
}

func write(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// accepting is a Vikunja that takes this token until refuse is set.
func accepting(t *testing.T, token string, refuse *atomic.Bool) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+token {
			t.Errorf("Vikunja got %q", got)
		}
		if refuse.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"code":11,"message":"invalid token"}`)
			return
		}
		fmt.Fprint(w, `{"id":1,"username":"alex","items":[],"page":1,"per_page":50,"total":0,"total_pages":1}`)
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL
}

// The value of a token file goes to Vikunja and nowhere else: no result, error or log holds it, and
// the setting is named where the variable of a token would be.
func TestATokenFromAFileIsNamedAndNeverShown(t *testing.T) {
	const secret = "synthetic-file-token"
	token := write(t, "token", secret+"\n")
	configured := write(t, "config.toml", fmt.Sprintf("[actors.alex]\ntoken_file = '%s'\n", token))
	for setting, environment := range map[string]map[string]string{
		"VIKUNJA_TOKEN_FILE":     {"VIKUNJA_TOKEN_FILE": token},
		"actors.alex.token_file": {"VIKUNJA_MCP_CONFIG": configured},
	} {
		t.Run(setting, func(t *testing.T) {
			var refuse atomic.Bool
			var log strings.Builder
			environment["VIKUNJA_URL"] = accepting(t, secret, &refuse)
			client := connect(t, environment, &log)
			failed, shown := whoami(t, client, nil)
			for _, want := range []string{`\"token_source\":\"file\"`, `\"secret_key\":\"` + setting + `\"`} {
				if failed || !strings.Contains(shown, want) {
					t.Errorf("no %s in %s", want, shown)
				}
			}
			refuse.Store(true)
			failedNow, refused := whoami(t, client, nil)
			if !failedNow || !strings.Contains(refused, "The API token "+setting+" is not valid") {
				t.Errorf("after a 401: %s", refused)
			}
			for _, text := range []string{shown, refused, log.String()} {
				if strings.Contains(text, secret) {
					t.Errorf("the token is shown: %s", text)
				}
			}
		})
	}
}

// One person whose token file is wrong does not stop the other.
func TestAWrongTokenFileStopsItsActorOnly(t *testing.T) {
	const secret = "synthetic-file-token"
	none := filepath.Join(t.TempDir(), "synthetic-none")
	configured := write(t, "config.toml", fmt.Sprintf("[actors.alex]\ntoken_file = '%s'\n[actors.sam]\ntoken_file = '%s'\n",
		write(t, "token", secret), none))
	var refuse atomic.Bool
	var log strings.Builder
	client := connect(t, map[string]string{"VIKUNJA_MCP_CONFIG": configured, "VIKUNJA_URL": accepting(t, secret, &refuse)}, &log)

	atStart := log.String()
	if strings.Count(atStart, "level=ERROR") != 1 || !strings.Contains(atStart, "actors.sam.token_file: cannot read the file") {
		t.Errorf("the log of the start: %s", atStart)
	}
	if failed, shown := whoami(t, client, map[string]any{"actor": "alex"}); failed {
		t.Errorf("alex: %s", shown)
	}
	failed, shown := whoami(t, client, map[string]any{"actor": "sam"})
	if want := `no API token for actor \"sam\": the file of actors.sam.token_file gave no token`; !failed || !strings.Contains(shown, want) {
		t.Errorf("sam: %s", shown)
	}
	for _, text := range []string{shown, log.String()} {
		if strings.Contains(text, secret) || strings.Contains(text, none) {
			t.Errorf("the token or the path is shown: %s", text)
		}
	}
}

// program is this server or one of its subcommands, run as a program.
func program(t *testing.T, environment []string, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append([]string{"SERVE_FOR_A_TEST=1"}, environment...)
	return cmd
}

// A client that has no value for ${VIKUNJA_TOKEN} passes this text on. It is a missing token, not a
// wrong one, and it can hold a default with a secret.
func TestATokenThatTheClientDidNotFillIn(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/info" {
			t.Errorf("Vikunja got %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"version":"2.8.0"}`)
	}))
	t.Cleanup(upstream.Close)
	const reason = "VIKUNJA_TOKEN holds a ${...} placeholder that was not filled in"

	for _, value := range []string{"${VIKUNJA_TOKEN}", "${env:VIKUNJA_TOKEN}", "${VIKUNJA_TOKEN:-synthetic-default}"} {
		t.Run(value, func(t *testing.T) {
			environment := []string{"VIKUNJA_URL=" + upstream.URL, "VIKUNJA_TOKEN=" + value}
			hidden := func(text string) {
				if strings.Contains(text, value) || strings.Contains(text, "synthetic") {
					t.Errorf("the value is shown: %s", text)
				}
			}

			var log strings.Builder
			serving := program(t, environment)
			serving.Stderr = &log
			client, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(),
				&mcp.CommandTransport{Command: serving}, nil)
			if err != nil {
				t.Fatal(err)
			}
			failed, shown := whoami(t, client, nil)
			if !failed || !strings.Contains(shown, reason) {
				t.Errorf("whoami: %s", shown)
			}
			if err := client.Close(); err != nil {
				t.Error(err)
			}
			hidden(shown + log.String())

			out, err := program(t, environment, "doctor", "--json").Output()
			if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
				t.Errorf("doctor ended with %v", err)
			}
			for _, want := range []string{`"token_present":false`, `"token_setting":"VIKUNJA_TOKEN"`, reason} {
				if !strings.Contains(string(out), want) {
					t.Errorf("doctor: no %s in %s", want, out)
				}
			}
			hidden(string(out))

			var stdout, stderr strings.Builder
			checking := program(t, environment, "check-config")
			checking.Stdout, checking.Stderr = &stdout, &stderr
			if err := checking.Run(); err != nil || stdout.String() != "config ok (transport=stdio)\n" {
				t.Errorf("check-config printed %q and ended with %v", stdout.String(), err)
			}
			if !strings.HasPrefix(stderr.String(), "check-config: warning: ") || !strings.Contains(stderr.String(), reason) {
				t.Errorf("check-config warned %q", stderr.String())
			}
			hidden(stderr.String())
		})
	}
}
