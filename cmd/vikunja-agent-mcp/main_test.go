package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

func from(environment map[string]string) config.Environment {
	return func(name string) (string, bool) {
		value, set := environment[name]
		return value, set
	}
}

func TestWrongConfigurationStopsTheStart(t *testing.T) {
	for name, value := range map[string]string{
		"VIKUNJA_URL": "vikunja.example.com", "VIKUNJA_MCP_CONFIG": "/nonexistent.toml",
		"VIKUNJA_MCP_PINNED_ACTOR": "nobody", "VIKUNJA_MCP_TRANSPORT": "sse",
		"VIKUNJA_CA_FILE": "/nonexistent.pem",
	} {
		var stdout strings.Builder
		err := run(t.Context(), nil, from(map[string]string{name: value}), &stdout, io.Discard)
		if err == nil || !strings.Contains(err.Error(), name) && !strings.Contains(err.Error(), value) || stdout.Len() != 0 {
			t.Errorf("%s=%s gave %v and wrote %q", name, value, err, stdout.String())
		}
	}
}

// The test program runs itself as the server to be sent a signal.
func TestMain(m *testing.M) {
	if os.Getenv("SERVE_FOR_A_TEST") != "" {
		if limit, err := time.ParseDuration(os.Getenv("CLOSE_BODY_TIME_FOR_A_TEST")); err == nil {
			maxCloseBodyTime = limit
		}
		main()
		return
	}
	os.Exit(m.Run())
}

// A token can come through a pipe that nobody writes to, and then the start waits.
func TestASignalEndsAStartThatWaits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there is no /dev/stdin and no SIGTERM")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	serving := exec.CommandContext(ctx, os.Args[0])
	serving.Env = []string{"SERVE_FOR_A_TEST=1", "VIKUNJA_TOKEN_FILE=/dev/stdin"}
	if _, err := serving.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := serving.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // Nothing shows from outside that the start waits.
	if err := serving.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := serving.Wait(); err == nil || err.Error() != "signal: "+syscall.SIGTERM.String() {
		t.Errorf("the start ended with %v", err)
	}
}

func TestVersionOptionAnswersWithoutConfiguration(t *testing.T) {
	var stdout strings.Builder
	if err := run(t.Context(), []string{"--version"}, from(nil), &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "vikunja-agent-mcp "+version()+"\n"; got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
}

func TestCommandLineItDoesNotKnowIsRefused(t *testing.T) {
	for _, argument := range []string{"--verson", "serve"} {
		var stdout strings.Builder
		if err := run(t.Context(), []string{argument}, from(nil), &stdout, io.Discard); err == nil {
			t.Errorf("%s was accepted", argument)
		}
		if stdout.Len() != 0 {
			t.Errorf("%s wrote %q to stdout, which carries the protocol", argument, stdout.String())
		}
	}
}

func TestClientsSeeThisProgramAndVersion(t *testing.T) {
	serverSide, clientSide := mcp.NewInMemoryTransports()
	server, _, err := newServer(from(nil), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.Connect(t.Context(), serverSide, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(t.Context(), clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() }) // Nothing to lose at the end of a test.
	info := session.InitializeResult().ServerInfo
	if info.Name != "vikunja-agent-mcp" || info.Version != version() {
		t.Errorf("server reports %s %s", info.Name, info.Version)
	}
}

func TestAClearTextAddressIsWarnedAboutAtTheStart(t *testing.T) {
	for address, lines := range map[string]int{"http://vikunja.example.com": 1, "http://vikunja:3456": 0} {
		var log strings.Builder
		environment := from(map[string]string{"VIKUNJA_URL": address, "VIKUNJA_TOKEN": "synthetic-token-value"})
		if _, _, err := newServer(environment, slog.New(slog.NewTextHandler(&log, nil))); err != nil {
			t.Fatal(err)
		}
		if strings.Count(log.String(), "VIKUNJA_URL uses http") != lines || strings.Contains(log.String(), "synthetic-token-value") {
			t.Errorf("%s logged %q, want %d warnings", address, log.String(), lines)
		}
	}
}

func TestAMissingAllowedLabelIsWarnedAboutAndNotRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.toml")
	if err := os.WriteFile(path, []byte("project = 'Demo'\n[labels]\nallowed = ['bug', 'assessment']"), 0o600); err != nil {
		t.Fatal(err)
	}
	environment := from(map[string]string{"VIKUNJA_MCP_CONFIG": path, "VIKUNJA_TOKEN": "synthetic-token-value"})
	var log, stdout, stderr strings.Builder
	if _, _, err := newServer(environment, slog.New(slog.NewTextHandler(&log, nil))); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"check-config"}, environment, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{"the start": log.String(), "check-config": stderr.String()} {
		if strings.Count(got, "labels.waiting") != 1 {
			t.Errorf("%s printed %q, want one warning about labels.waiting", name, got)
		}
	}
	if stdout.String() != "config ok (transport=stdio)\n" {
		t.Errorf("check-config printed %q", stdout.String())
	}
}
