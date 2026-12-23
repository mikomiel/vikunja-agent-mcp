package main

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func empty(string) string { return "" }

func TestWrongConfigurationStopsTheStart(t *testing.T) {
	for name, value := range map[string]string{
		"VIKUNJA_URL": "vikunja.example.com", "VIKUNJA_MCP_CONFIG": "/nonexistent.toml",
		"VIKUNJA_MCP_PINNED_ACTOR": "nobody", "VIKUNJA_MCP_TRANSPORT": "sse",
	} {
		var stdout strings.Builder
		err := run(t.Context(), nil, func(asked string) string {
			if asked == name {
				return value
			}
			return ""
		}, &stdout, io.Discard)
		if err == nil || !strings.Contains(err.Error(), name) && !strings.Contains(err.Error(), value) || stdout.Len() != 0 {
			t.Errorf("%s=%s gave %v and wrote %q", name, value, err, stdout.String())
		}
	}
}

func TestVersionOptionAnswersWithoutConfiguration(t *testing.T) {
	var stdout strings.Builder
	if err := run(t.Context(), []string{"--version"}, empty, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "vikunja-agent-mcp "+version()+"\n"; got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
}

func TestCommandLineItDoesNotKnowIsRefused(t *testing.T) {
	for _, argument := range []string{"--verson", "serve"} {
		var stdout strings.Builder
		if err := run(t.Context(), []string{argument}, empty, &stdout, io.Discard); err == nil {
			t.Errorf("%s was accepted", argument)
		}
		if stdout.Len() != 0 {
			t.Errorf("%s wrote %q to stdout, which carries the protocol", argument, stdout.String())
		}
	}
}

func TestClientsSeeThisProgramAndVersion(t *testing.T) {
	serverSide, clientSide := mcp.NewInMemoryTransports()
	server, _, err := newServer(empty, slog.New(slog.DiscardHandler))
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
