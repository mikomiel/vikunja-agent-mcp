// Command vikunja-agent-mcp is an MCP server that gives agents an issue workflow on Vikunja.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const name = "vikunja-agent-mcp"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, name+":", err)
		os.Exit(1)
	}
}

// run answers --version, or else serves MCP until it is stopped: on stdin and stdout until the
// client leaves, or over HTTP if the settings say so.
func run(ctx context.Context, arguments []string, getenv func(string) string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	showVersion := flags.Bool("version", false, "print the version and stop")
	if err := flags.Parse(arguments); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if *showVersion {
		_, err := fmt.Fprintln(stdout, name, version())
		return err
	}
	log := slog.New(slog.NewTextHandler(stderr, nil)) // Never stdout, which carries the protocol.
	server, settings, err := newServer(getenv, log)
	if err != nil {
		return err
	}
	if settings.HTTP {
		listener, err := listen(ctx, settings.Address)
		if err != nil {
			return err
		}
		return serveHTTP(ctx, listener, server, settings, log)
	}
	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		return fmt.Errorf("serve on stdin and stdout: %w", err)
	}
	return nil
}

// newServer reads the configuration and refuses a wrong one before a client sees the server.
func newServer(getenv func(string) string, log *slog.Logger) (*mcp.Server, config.Settings, error) {
	settings, err := config.Load(getenv)
	if err != nil {
		return nil, settings, err
	}
	policy, err := config.LoadPolicy(strings.TrimSpace(getenv("VIKUNJA_MCP_CONFIG")))
	if err != nil {
		return nil, settings, err
	}
	actors, err := config.NewActors(policy.Actors, settings.PinnedActor, getenv)
	if err != nil {
		return nil, settings, err
	}
	for _, problem := range actors.Unusable() {
		log.Error("no API token from a file, so every call for that actor fails", "error", problem)
	}
	server, err := tools.NewServer(&mcp.Implementation{Name: name, Version: version()}, tools.Backend{
		Settings: settings,
		Policy:   policy,
		Actors:   actors,
		Client:   vikunja.NewClient(settings.URL, settings.Timeout),
		Log:      log,
	})
	return server, settings, err
}

// version is the release that Go recorded in this program: the tag for `go install` and for a
// build of a tagged commit, and "dev" without a record.
func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}
