package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

func parseCheckConfigFlags(args []string) (string, bool, error) {
	fs := flag.NewFlagSet(name+" check-config", flag.ContinueOnError)
	var out bytes.Buffer
	fs.SetOutput(&out)
	fs.Usage = func() {
		fmt.Fprintf(&out, "Usage: %s check-config\n", name)
		fmt.Fprintln(&out, "\nValidate environment settings, board config, CA PEM, and active token files without starting the server or making network calls.")
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return out.String(), true, nil
		}
		return "", false, errors.New(strings.TrimSpace(out.String()))
	}
	if fs.NArg() > 0 {
		return "", false, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	return "", false, nil
}

// runCheckConfig validates configuration and active actor token files (matching server startup:
// when VIKUNJA_MCP_PINNED_ACTOR is set, other actors' files are skipped, and [actors] replaces
// VIKUNJA_TOKEN_FILE) without binding a port, starting an MCP transport, or making any network calls.
// Exit codes: 0 when valid or --help; 1 on stdout write error; 2 on invalid flags, args, or config.
func runCheckConfig(args []string, environment config.Environment, stdout, stderr io.Writer) int {
	helpText, showHelp, err := parseCheckConfigFlags(args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "check-config: %s\n", err.Error())
		return 2
	}
	if showHelp {
		if _, err := io.WriteString(stdout, helpText); err != nil {
			_, _ = fmt.Fprintf(stderr, "check-config: write output: %v\n", err)
			return 1
		}
		return 0
	}

	cfg, err := loadConfig(environment)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "check-config: %v\n", err)
		return 2
	}
	if problems := cfg.actors.Unusable(); len(problems) > 0 {
		for _, problem := range problems {
			_, _ = fmt.Fprintf(stderr, "check-config: %v\n", problem)
		}
		return 2
	}

	// Only a warning: CI and image builds check a config without a secret.
	warned := map[string]bool{}
	for _, actor := range cfg.actors.Active() {
		if _, err := cfg.actors.Token(actor); err != nil && !warned[actor.TokenEnv] {
			warned[actor.TokenEnv] = true
			_, _ = fmt.Fprintf(stderr, "check-config: warning: %v\n", err)
		}
	}
	if warning := cfg.policy.LabelVocabularyWarning(cfg.settings); warning != "" {
		_, _ = fmt.Fprintf(stderr, "check-config: warning: %s\n", warning)
	}

	transport := "stdio"
	if cfg.settings.HTTP {
		transport = "http"
	}
	if _, err := fmt.Fprintf(stdout, "config ok (transport=%s)\n", transport); err != nil {
		_, _ = fmt.Fprintf(stderr, "check-config: write output: %v\n", err)
		return 1
	}
	return 0
}
