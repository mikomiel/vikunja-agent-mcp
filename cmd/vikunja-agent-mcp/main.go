// Command vikunja-agent-mcp is an MCP server that gives agents an issue workflow on Vikunja.
package main

import (
	"context"
	"crypto/x509"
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
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const (
	name                 = "vikunja-agent-mcp"
	configurationDocsURL = "https://github.com/mikomiel/vikunja-agent-mcp/blob/main/docs/configuration.md"
)

// exitError carries a non-zero exit code for a subcommand that has already
// written its diagnostic message to stderr.
type exitError struct {
	code int
}

func (e exitError) Error() string {
	return fmt.Sprintf("exit status %d", e.code)
}

type subcommand struct {
	name    string
	summary string
	run     func(ctx context.Context, args []string, environment config.Environment, stdout, stderr io.Writer) int
}

func subcommands() []subcommand {
	return []subcommand{
		{
			name:    "check-config",
			summary: "validate configuration and token files without starting the server",
			run: func(_ context.Context, args []string, environment config.Environment, stdout, stderr io.Writer) int {
				return runCheckConfig(args, environment, stdout, stderr)
			},
		},
		{
			name:    "check-update",
			summary: "check GitHub Releases for a newer version",
			run: func(ctx context.Context, args []string, _ config.Environment, stdout, stderr io.Writer) int {
				return runCheckUpdate(ctx, checkUpdateOptions{
					Args:           args,
					CurrentVersion: version(),
					Stdout:         stdout,
					Stderr:         stderr,
				})
			},
		},
		{
			name:    "close",
			summary: "close tasks referenced by a merged pull request from CI",
			run: func(ctx context.Context, args []string, environment config.Environment, stdout, stderr io.Writer) int {
				return runClose(ctx, args, environment, stdout, stderr)
			},
		},
		{
			name:    "doctor",
			summary: "check Vikunja connectivity, token permissions, and visible projects without writing",
			run: func(ctx context.Context, args []string, environment config.Environment, stdout, stderr io.Writer) int {
				return runDoctor(ctx, args, environment, stdout, stderr)
			},
		},
		{
			name:    "ready",
			summary: "report whether ready tasks or bugs exist (read-only JSON)",
			run: func(ctx context.Context, args []string, environment config.Environment, stdout, stderr io.Writer) int {
				return runReady(ctx, args, environment, stdout, stderr)
			},
		},
	}
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr); err != nil {
		if coded, ok := errors.AsType[exitError](err); ok {
			os.Exit(coded.code)
		}
		fmt.Fprintln(os.Stderr, name+":", err)
		os.Exit(1)
	}
}

// fprintClean is Fprintf for text of Vikunja on a terminal. In each string of args it puts "?" for a
// character that can control the terminal, start a line of its own or turn the direction of the text.
func fprintClean(w io.Writer, format string, args ...any) (int, error) {
	for i, arg := range args {
		if text, ok := arg.(string); ok {
			args[i] = strings.Map(func(r rune) rune {
				if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control, unicode.Zl, unicode.Zp) {
					return '?'
				}
				return r
			}, text)
		}
	}
	return fmt.Fprintf(w, format, args...)
}

// run answers --version, dispatches known subcommands, or else serves MCP until ctx or a signal
// stops it: on stdin and stdout until the client leaves, or over HTTP if the settings say so.
func run(ctx context.Context, arguments []string, environment config.Environment, stdout, stderr io.Writer) error {
	commands := subcommands()
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprintf(stderr, "Usage: %s [options] [command]\n\n", name)
		fmt.Fprintln(stderr, "Without a command, serve MCP on stdin and stdout (or over HTTP).")
		fmt.Fprintln(stderr, "\nCommands:")
		for _, cmd := range commands {
			fmt.Fprintf(stderr, "  %-14s %s\n", cmd.name, cmd.summary)
		}
		fmt.Fprintln(stderr, "\nOptions:")
		flags.PrintDefaults()
		fmt.Fprintf(stderr, "\nSettings are configured via environment variables:\n  %s\n", configurationDocsURL)
	}
	showVersion := flags.Bool("version", false, "print the version and stop")
	if err := flags.Parse(arguments); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if *showVersion {
		if flags.NArg() > 0 {
			return fmt.Errorf("unexpected argument %q", flags.Arg(0))
		}
		_, err := fmt.Fprintln(stdout, name, version())
		return err
	}
	if flags.NArg() > 0 {
		for _, cmd := range commands {
			if cmd.name == flags.Arg(0) {
				if code := cmd.run(ctx, flags.Args()[1:], environment, stdout, stderr); code != 0 {
					return exitError{code: code}
				}
				return nil
			}
		}
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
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

// loadedConfig holds the validated configuration shared by server startup, check-config, close, doctor, and ready.
type loadedConfig struct {
	settings config.Settings
	roots    *x509.CertPool
	policy   config.Policy
	actors   *config.Actors
}

// client is the only way to a client for Vikunja, so that none lacks the headers.
func (c loadedConfig) client() *vikunja.Client {
	return vikunja.NewClient(c.settings.URL, c.settings.Timeout, c.roots, c.settings.Headers...)
}

func loadConfig(environment config.Environment) (loadedConfig, error) {
	settings, err := config.Load(environment)
	if err != nil {
		return loadedConfig{}, err
	}
	roots, err := config.LoadRoots(environment)
	if err != nil {
		return loadedConfig{}, err
	}
	policy, err := config.LoadPolicy(strings.TrimSpace(environment.Get("VIKUNJA_MCP_CONFIG")))
	if err != nil {
		return loadedConfig{}, err
	}
	actors, err := config.NewActors(policy.Actors, settings.PinnedActor, environment.Get)
	if err != nil {
		return loadedConfig{}, err
	}
	return loadedConfig{settings: settings, roots: roots, policy: policy, actors: actors}, nil
}

// service is the MCP server, and what the HTTP routes beside it ask.
type service struct {
	*mcp.Server
	ready *readiness
}

// newServer reads the configuration and refuses a wrong one before a client sees the server.
func newServer(environment config.Environment, log *slog.Logger) (*service, config.Settings, error) {
	cfg, err := loadConfig(environment)
	if err != nil {
		return nil, cfg.settings, err
	}
	for _, problem := range cfg.actors.Unusable() {
		log.Error("no API token from a file, so every call for that actor fails", "error", problem)
	}
	if warning := cfg.settings.ClearTextWarning(); warning != "" {
		log.Warn(warning)
	}
	if warning := cfg.policy.LabelVocabularyWarning(cfg.settings); warning != "" {
		log.Warn(warning)
	}
	client := cfg.client()
	server, err := tools.NewServer(&mcp.Implementation{Name: name, Version: version()}, tools.Backend{
		Settings: cfg.settings,
		Policy:   cfg.policy,
		Actors:   cfg.actors,
		Client:   client,
		Log:      log,
	})
	ready := &readiness{actors: cfg.actors, client: client, log: log, keep: readyFor, deadline: readyDeadline}
	return &service{server, ready}, cfg.settings, err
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
