package main

import (
	"bytes"
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime/metrics"
	"strings"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const maxCloseBodyBytes = 256 << 10

// maxCloseBodyTime limits the read of a body. An ordinary body takes some milliseconds, but the
// Markdown parser needs quadratic time for some bodies, such as one with many open brackets.
// Only a test changes it.
var maxCloseBodyTime = 3 * time.Second

// maxCloseBodyMemory limits the memory of the command during that read. An ordinary body needs less
// than 64 MiB, but the HTML parser repeats each open <b title="..."> in every later paragraph.
const maxCloseBodyMemory = 256 << 20

type taskListFlag []string

func (f *taskListFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *taskListFlag) Set(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("must not be blank")
	}
	*f = append(*f, value)
	return nil
}

type closeFlags struct {
	pr           string
	tasks        taskListFlag
	fromBodyEnv  string
	bodyEnvSet   bool
	fromBodyFile string
	bodyFileSet  bool
	comment      string
	actor        string
	force        bool
	jsonOut      bool
}

func parseCloseFlags(args []string) (closeFlags, string, bool, error) {
	fs := flag.NewFlagSet(name+" close", flag.ContinueOnError)
	var out bytes.Buffer
	fs.SetOutput(&out)
	fs.Usage = func() {
		fmt.Fprintf(&out, "Usage: %s close --pr <owner/repo#N|url> [--task <ref>]... [--from-body-env <VAR> | --from-body-file <PATH>] [options]\n", name)
		fmt.Fprintln(&out, "\nClose Vikunja tasks referenced by a merged pull request from CI.")
		fmt.Fprintln(&out, "\nOptions:")
		fs.PrintDefaults()
	}

	var parsed closeFlags
	fs.StringVar(&parsed.pr, "pr", "", "merged pull request reference (owner/repo#N or URL, required)")
	fs.Var(&parsed.tasks, "task", "task reference such as DEMO-12 or numeric ID (repeatable)")
	fs.StringVar(&parsed.fromBodyEnv, "from-body-env", "", "read pull request body from the named environment variable")
	fs.StringVar(&parsed.fromBodyFile, "from-body-file", "", "read pull request body from a file (max 256 KiB)")
	fs.StringVar(&parsed.comment, "comment", "", "optional closing comment or resolution summary")
	fs.StringVar(&parsed.actor, "actor", "", "actor name from [actors] when more than one is configured")
	fs.BoolVar(&parsed.force, "force", false, "close non-bug tasks even when open subtasks remain")
	fs.BoolVar(&parsed.jsonOut, "json", false, "emit deterministic single-line JSON output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return closeFlags{}, out.String(), true, nil
		}
		return closeFlags{}, "", false, errors.New(strings.TrimSpace(out.String()))
	}
	if fs.NArg() > 0 {
		return closeFlags{}, "", false, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	var actorSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "actor":
			actorSet = true
		case "from-body-env":
			parsed.bodyEnvSet = true
		case "from-body-file":
			parsed.bodyFileSet = true
		}
	})

	switch {
	case strings.TrimSpace(parsed.pr) == "":
		return closeFlags{}, "", false, errors.New("--pr is required")
	case actorSet && strings.TrimSpace(parsed.actor) == "":
		return closeFlags{}, "", false, errors.New("--actor must not be blank")
	case parsed.bodyEnvSet && parsed.bodyFileSet:
		return closeFlags{}, "", false, errors.New("--from-body-env and --from-body-file cannot be used together")
	case parsed.bodyEnvSet && strings.TrimSpace(parsed.fromBodyEnv) == "":
		return closeFlags{}, "", false, errors.New("--from-body-env must not be blank")
	case parsed.bodyFileSet && strings.TrimSpace(parsed.fromBodyFile) == "":
		return closeFlags{}, "", false, errors.New("--from-body-file must not be blank")
	case len(parsed.tasks) == 0 && !parsed.bodyEnvSet && !parsed.bodyFileSet:
		return closeFlags{}, "", false, errors.New("provide at least one task source: --task, --from-body-env, or --from-body-file")
	}
	return parsed, "", false, nil
}

func readCloseBodyFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("--from-body-file: %w", err)
	}
	defer func() { _ = f.Close() }() // Read-only file.

	data, err := io.ReadAll(io.LimitReader(f, maxCloseBodyBytes+1))
	if err != nil {
		return "", fmt.Errorf("--from-body-file: %w", err)
	}
	if len(data) > maxCloseBodyBytes {
		return "", errors.New("--from-body-file: exceeds 256 KiB limit")
	}
	// The parser finds no reference in UTF-16, and that would look like a body that closes nothing.
	text, err := values.FileText(data)
	if err != nil {
		return "", fmt.Errorf("--from-body-file: %w", err)
	}
	return text, nil
}

// closingRefs reads the references of a body, or stops the wait at maxCloseBodyTime or
// maxCloseBodyMemory. The parser cannot be stopped: after an error it goes on until the command ends,
// and that is the next step.
func closingRefs(body string) ([]string, error) {
	type result struct {
		refs []string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		refs, err := tools.ParseClosingTaskRefs(body)
		done <- result{refs, err}
	}()
	timeout := time.After(maxCloseBodyTime)
	look := time.NewTicker(5 * time.Millisecond)
	defer look.Stop()
	heap := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	for {
		select {
		case r := <-done:
			return r.refs, r.err
		case <-timeout:
			return nil, fmt.Errorf("the pull request body takes more than %s to read", maxCloseBodyTime)
		case <-look.C:
			if metrics.Read(heap); heap[0].Value.Uint64() > maxCloseBodyMemory {
				return nil, fmt.Errorf("the pull request body takes more than %d MiB of memory to read", maxCloseBodyMemory>>20)
			}
		}
	}
}

// runClose implements `vikunja-agent-mcp close`.
// Exit codes: 0 when all referenced tasks succeeded or --help; 1 on task/runtime/write errors;
// 2 on invalid flags, args, unset --from-body-env variable, body file, a body with too many references, levels or repeated links or one that takes too much time or memory to read, read-only mode, or configuration/actor/token errors.
func runClose(ctx context.Context, args []string, environment config.Environment, stdout, stderr io.Writer) int {
	parsed, helpText, showHelp, err := parseCloseFlags(args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "close: %s\n", err.Error())
		return 2
	}
	if showHelp {
		if _, err := io.WriteString(stdout, helpText); err != nil {
			_, _ = fmt.Fprintf(stderr, "close: write output: %v\n", err)
			return 1
		}
		return 0
	}

	var body string
	if parsed.bodyEnvSet {
		envName := strings.TrimSpace(parsed.fromBodyEnv)
		value, set := environment(envName)
		if !set {
			_, _ = fmt.Fprintf(stderr, "close: --from-body-env: %s is not set\n", envName)
			return 2
		}
		body = value
	} else if parsed.bodyFileSet {
		if body, err = readCloseBodyFile(parsed.fromBodyFile); err != nil {
			_, _ = fmt.Fprintf(stderr, "close: %v\n", err)
			return 2
		}
	}
	refs, err := closingRefs(body)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "close: %v; nothing changed. Name the tasks with --task instead\n", err)
		return 2
	}
	if len(refs) > tools.MaxClosingRefs {
		_, _ = fmt.Fprintf(stderr, "close: the pull request body names %d tasks to close, and the limit is %d; nothing changed. Name them with --task instead\n", len(refs), tools.MaxClosingRefs)
		return 2
	}
	tasks := append([]string(parsed.tasks), refs...)

	cfg, err := loadConfig(environment)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "close: %v\n", err)
		return 2
	}

	client := vikunja.NewClient(cfg.settings.URL, cfg.settings.Timeout, cfg.roots)
	report, err := tools.CloseFromCI(ctx, tools.Backend{
		Settings: cfg.settings,
		Policy:   cfg.policy,
		Actors:   cfg.actors,
		Client:   client,
		Log:      slog.New(slog.DiscardHandler),
	}, tools.CloseOptions{
		Tasks:   tasks,
		PR:      parsed.pr,
		Comment: parsed.comment,
		Actor:   parsed.actor,
		Force:   parsed.force,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "close: %v\n", err)
		if _, isCfg := errors.AsType[*tools.CloseConfigError](err); isCfg {
			return 2
		}
		return 1
	}

	if err := writeCloseReport(stdout, report, parsed.jsonOut); err != nil {
		_, _ = fmt.Fprintf(stderr, "close: write output: %v\n", err)
		return 1
	}
	if !report.OK {
		return 1
	}
	return 0
}

func writeCloseReport(stdout io.Writer, report tools.CloseReport, jsonOut bool) error {
	if jsonOut {
		encoded, err := json.Marshal(report, json.Deterministic(true))
		if err != nil {
			return fmt.Errorf("encode JSON output: %w", err)
		}
		_, err = stdout.Write(append(encoded, '\n'))
		return err
	}
	if len(report.Tasks) == 0 {
		_, err := fmt.Fprintln(stdout, cmp.Or(report.Note, "no closing task references found"))
		return err
	}
	for _, task := range report.Tasks {
		id := cmp.Or(task.Identifier, task.Ref)
		var err error
		switch {
		case task.Status == "error":
			_, err = fprintClean(stdout, "%s: error: %s\n", id, task.Error)
		case task.Message != "":
			_, err = fprintClean(stdout, "%s: %s (%s)\n", id, task.Status, task.Message)
		case task.Note != "":
			_, err = fprintClean(stdout, "%s: %s (%s)\n", id, task.Status, task.Note)
		default:
			_, err = fprintClean(stdout, "%s: %s\n", id, task.Status)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
