package main

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type readyFlags struct {
	project  string
	actor    string
	bugsOnly bool
}

func parseReadyFlags(arguments []string) (readyFlags, string, bool, error) {
	var parsed readyFlags
	fs := flag.NewFlagSet(name+" ready", flag.ContinueOnError)
	var out bytes.Buffer
	fs.SetOutput(&out)
	fs.Usage = func() {
		fmt.Fprintf(&out, "Usage: %s ready [--project REF] [--actor NAME] [--bugs-only]\n", name)
		fmt.Fprintln(&out, "\nReport whether ready tasks or bugs exist using read-only Vikunja requests.")
		fmt.Fprintln(&out, "\nPrints one deterministic JSON line to stdout. Exits 0 only when the scan is complete.")
		fmt.Fprintln(&out, "\nOptions:")
		fs.PrintDefaults()
	}
	fs.StringVar(&parsed.project, "project", "", "project id, identifier, or title (tasks default to VIKUNJA_MCP_PINNED_PROJECT, else all projects; bugs default to board config, then VIKUNJA_MCP_PINNED_PROJECT)")
	fs.StringVar(&parsed.actor, "actor", "", "actor name (defaults to VIKUNJA_MCP_PINNED_ACTOR or the single configured actor)")
	fs.BoolVar(&parsed.bugsOnly, "bugs-only", false, "check ready bugs using vikunja_list_bugs rules instead of vikunja_list_tasks")
	if err := fs.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return readyFlags{}, out.String(), true, nil
		}
		return readyFlags{}, "", false, errors.New(strings.TrimSpace(out.String()))
	}
	if fs.NArg() > 0 {
		return readyFlags{}, "", false, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	return parsed, "", false, nil
}

func writeReadyJSON(stdout io.Writer, result tools.ReadyResult) error {
	encoded, err := json.Marshal(result, json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("encode JSON output: %w", err)
	}
	_, err = stdout.Write(append(encoded, '\n'))
	return err
}

// runReady checks whether ready tasks or bugs exist without changing Vikunja.
// Exit codes: 0 when complete or --help; 1 when the read failed, was incomplete, or stdout write failed;
// 2 on invalid flags, unexpected arguments, invalid config, or unusable actor/token configuration.
func runReady(ctx context.Context, arguments []string, environment config.Environment, stdout, stderr io.Writer) int {
	opts, helpText, showHelp, err := parseReadyFlags(arguments)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ready: %s\n", err.Error())
		return 2
	}
	if showHelp {
		if _, err := io.WriteString(stdout, helpText); err != nil {
			_, _ = fmt.Fprintf(stderr, "ready: write output: %v\n", err)
			return 1
		}
		return 0
	}

	cfg, err := loadConfig(environment)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ready: %v\n", err)
		return 2
	}
	actor, err := cfg.actors.Choose(strings.TrimSpace(opts.actor))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ready: %v\n", err)
		return 2
	}
	token, err := cfg.actors.Token(actor)
	if err != nil {
		prefix := "actors." + actor.Name + ".token_file: "
		if _, hasActors := cfg.policy.Actors[actor.Name]; !hasActors {
			prefix = "VIKUNJA_TOKEN_FILE: "
		}
		matched := false
		for _, problem := range cfg.actors.Unusable() {
			if strings.HasPrefix(problem.Error(), prefix) {
				_, _ = fmt.Fprintf(stderr, "ready: %v\n", problem)
				matched = true
			}
		}
		if !matched {
			_, _ = fmt.Fprintf(stderr, "ready: %v\n", err)
		}
		return 2
	}

	var projectRef *args.Ref
	if project := strings.TrimSpace(opts.project); project != "" {
		ref := args.Ref(project)
		projectRef = &ref
	}

	ctx, cancel := context.WithTimeout(ctx, cfg.settings.Deadline)
	defer cancel()

	client := vikunja.NewClient(cfg.settings.URL, cfg.settings.Timeout, cfg.roots)
	session := &board.Session{
		Call:     client.Call(token),
		Settings: cfg.settings,
		Policy:   cfg.policy,
		Actors:   cfg.actors,
		Actor:    actor,
		Log:      slog.New(slog.DiscardHandler),
	}

	result, err := tools.ListReady(ctx, session, tools.ReadyOptions{
		Project:  projectRef,
		BugsOnly: opts.bugsOnly,
	})
	if err != nil {
		result.Complete = false
		result.Truncated = true
		if result.Note == "" {
			result.Note = err.Error()
		}
		if werr := writeReadyJSON(stdout, result); werr != nil {
			_, _ = fmt.Fprintf(stderr, "ready: write output: %v\n", werr)
		}
		_, _ = fprintClean(stderr, "ready: %s\n", err.Error())
		return 1
	}
	if werr := writeReadyJSON(stdout, result); werr != nil {
		_, _ = fmt.Fprintf(stderr, "ready: write output: %v\n", werr)
		return 1
	}
	if !result.Complete {
		_, _ = fprintClean(stderr, "ready: %s\n", result.Note)
		return 1
	}
	return 0
}
