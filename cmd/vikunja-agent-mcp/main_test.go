package main

import (
	"io"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestVersionOptionAnswersWithoutConfiguration(t *testing.T) {
	var stdout strings.Builder
	if err := run(t.Context(), []string{"--version"}, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "vikunja-agent-mcp "+version()+"\n"; got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
}

func TestCommandLineItDoesNotKnowIsRefused(t *testing.T) {
	for _, argument := range []string{"--verson", "serve"} {
		var stdout strings.Builder
		if err := run(t.Context(), []string{argument}, &stdout, io.Discard); err == nil {
			t.Errorf("%s was accepted", argument)
		}
		if stdout.Len() != 0 {
			t.Errorf("%s wrote %q to stdout, which carries the protocol", argument, stdout.String())
		}
	}
}

func TestClientsSeeThisProgramAndVersion(t *testing.T) {
	serverSide, clientSide := mcp.NewInMemoryTransports()
	if _, err := newServer().Connect(t.Context(), serverSide, nil); err != nil {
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
