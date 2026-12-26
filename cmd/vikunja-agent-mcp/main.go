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
	if err := run(context.Background(), os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, name+":", err)
		os.Exit(1)
	}
}

// run answers --version, or else serves MCP until ctx or a signal stops it: on stdin and stdout until
// the client leaves, or over HTTP if the settings say so.
func run(ctx context.Context, arguments []string, environment config.Environment, stdout, stderr io.Writer) error {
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
	server, settings, err := newServer(environment, log)
	if err != nil {
		return err
	}
	// Only now: until here a signal ends the program at once, also while it waits for a token file.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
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

// service is the MCP server, and what the HTTP routes beside it ask.
type service struct {
	*mcp.Server
	ready *readiness
}

// newServer reads the configuration and refuses a wrong one before a client sees the server.
func newServer(environment config.Environment, log *slog.Logger) (*service, config.Settings, error) {
	settings, err := config.Load(environment)
	if err != nil {
		return nil, settings, err
	}
	roots, err := config.LoadRoots(environment)
	if err != nil {
		return nil, settings, err
	}
	policy, err := config.LoadPolicy(strings.TrimSpace(environment.Get("VIKUNJA_MCP_CONFIG")))
	if err != nil {
		return nil, settings, err
	}
	actors, err := config.NewActors(policy.Actors, settings.PinnedActor, environment.Get)
	if err != nil {
		return nil, settings, err
	}
	for _, problem := range actors.Unusable() {
		log.Error("no API token from a file, so every call for that actor fails", "error", problem)
	}
	client := vikunja.NewClient(settings.URL, settings.Timeout, roots)
	server, err := tools.NewServer(&mcp.Implementation{Name: name, Version: version()}, tools.Backend{
		Settings: settings,
		Policy:   policy,
		Actors:   actors,
		Client:   client,
		Log:      log,
	})
	ready := &readiness{actors: actors, client: client, log: log, keep: readyFor, deadline: readyDeadline}
	return &service{server, ready}, settings, err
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
