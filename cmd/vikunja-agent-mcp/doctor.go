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
	"strconv"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
)

func parseDoctorFlags(args []string) (actor string, jsonOut bool, helpText string, showHelp bool, err error) {
	fs := flag.NewFlagSet(name+" doctor", flag.ContinueOnError)
	var out bytes.Buffer
	fs.SetOutput(&out)
	fs.Usage = func() {
		fmt.Fprintf(&out, "Usage: %s doctor [--actor NAME] [--json]\n", name)
		fmt.Fprintln(&out, "\nCheck Vikunja reachability, version, token permissions, account identity, and visible projects using only HTTP GET requests.")
		fmt.Fprintln(&out, "\nOptions:")
		fs.PrintDefaults()
	}
	fs.StringVar(&actor, "actor", "", "check only the named actor")
	fs.BoolVar(&jsonOut, "json", false, "emit deterministic single-line JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return "", false, out.String(), true, nil
		}
		return "", false, "", false, errors.New(strings.TrimSpace(out.String()))
	}
	if fs.NArg() > 0 {
		return "", false, "", false, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	var actorSet bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "actor" {
			actorSet = true
		}
	})
	if actorSet && strings.TrimSpace(actor) == "" {
		return "", false, "", false, errors.New("--actor must not be empty")
	}
	return strings.TrimSpace(actor), jsonOut, "", false, nil
}

// runDoctor executes read-only HTTP GET diagnostics against Vikunja and prints either
// human-readable text or deterministic single-line JSON.
// Exit codes: 0 when report.OK or --help; 1 on problems or stdout write error; 2 on invalid flags,
// args, actor selection, or configuration.
func runDoctor(ctx context.Context, args []string, environment config.Environment, stdout, stderr io.Writer) int {
	actor, jsonOut, helpText, showHelp, err := parseDoctorFlags(args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "doctor: %s\n", err.Error())
		return 2
	}
	if showHelp {
		if _, werr := io.WriteString(stdout, helpText); werr != nil {
			_, _ = fmt.Fprintf(stderr, "doctor: write output: %v\n", werr)
			return 1
		}
		return 0
	}

	cfg, err := loadConfig(environment)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "doctor: %v\n", err)
		return 2
	}

	ctx, cancel := context.WithTimeout(ctx, cfg.settings.Deadline)
	defer cancel()

	client := cfg.client()
	report, err := tools.RunDoctor(ctx, tools.Backend{
		Settings: cfg.settings,
		Policy:   cfg.policy,
		Actors:   cfg.actors,
		Client:   client,
		Log:      slog.New(slog.DiscardHandler),
	}, tools.DoctorOptions{Actor: actor})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "doctor: %v\n", err)
		return 2
	}

	if jsonOut {
		encoded, err := json.Marshal(report, json.Deterministic(true))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "doctor: encode JSON output: %v\n", err)
			return 1
		}
		if _, err := stdout.Write(append(encoded, '\n')); err != nil {
			_, _ = fmt.Fprintf(stderr, "doctor: write output: %v\n", err)
			return 1
		}
	} else {
		if err := writeDoctorText(stdout, report); err != nil {
			_, _ = fmt.Fprintf(stderr, "doctor: write output: %v\n", err)
			return 1
		}
	}

	if !report.OK {
		return 1
	}
	return 0
}

func writeDoctorText(w io.Writer, report tools.DoctorReport) error {
	var b strings.Builder

	reachability := "unreachable"
	if report.Server.Reachable {
		reachability = "reachable"
	}
	fprintClean(&b, "server: %s (%s", report.URL, reachability)
	if report.Server.Version != "" {
		fprintClean(&b, ", version=%s", report.Server.Version)
	}
	switch {
	case report.Server.Supported == nil:
		if report.Server.Version != "" {
			b.WriteString(", supported=unknown")
		}
	case *report.Server.Supported:
		b.WriteString(", supported=yes")
	default:
		b.WriteString(", supported=no")
	}
	b.WriteString(")\n")
	if report.Server.Error != "" {
		fprintClean(&b, "server error: %s\n", report.Server.Error)
	}
	if report.Server.Note != "" {
		fprintClean(&b, "server note: %s\n", report.Server.Note)
	}
	if len(report.Headers) > 0 {
		fprintClean(&b, "extra headers: %s (values not shown)\n", strings.Join(report.Headers, ", "))
	}
	fprintClean(&b, "mode: %s\n", report.Mode)
	for _, warning := range report.Warnings {
		fprintClean(&b, "warning: %s\n", warning)
	}

	for _, actor := range report.Actors {
		fprintClean(&b, "\nactor: %s", actor.Name)
		if actor.Username != "" {
			fprintClean(&b, " (username=%s)", actor.Username)
		}
		b.WriteByte('\n')
		valid := "unknown"
		if actor.TokenValid != nil {
			valid = strconv.FormatBool(*actor.TokenValid)
		}
		fprintClean(&b, "  token: setting=%s source=%s present=%t valid=%s\n",
			actor.TokenSetting, actor.TokenSource, actor.TokenPresent, valid)

		fprintClean(&b, "  account: kind=%s", actor.Account.Kind)
		if actor.Account.ID != nil {
			fprintClean(&b, " id=%d", *actor.Account.ID)
		}
		if actor.Account.Username != "" {
			fprintClean(&b, " username=%s", actor.Account.Username)
		}
		if actor.Account.OwnerID != nil {
			fprintClean(&b, " owner_id=%d", *actor.Account.OwnerID)
		}
		b.WriteByte('\n')

		if len(actor.MissingPermissions) > 0 {
			fprintClean(&b, "  missing permissions: %s\n", strings.Join(actor.MissingPermissions, ", "))
		}
		if len(actor.UnnecessaryPermissions) > 0 {
			fprintClean(&b, "  unnecessary permissions: %s\n", strings.Join(actor.UnnecessaryPermissions, ", "))
		}
		if len(actor.OptionalPermissions) > 0 {
			fprintClean(&b, "  optional permissions: %s\n", strings.Join(actor.OptionalPermissions, ", "))
		}

		switch {
		case actor.ProjectsTruncated && actor.ProjectsVisible != nil:
			fprintClean(&b, "  projects: %d (truncated)\n", *actor.ProjectsVisible)
		case actor.ProjectsTruncated:
			b.WriteString("  projects: truncated\n")
		case actor.ProjectsVisible != nil:
			fprintClean(&b, "  projects: %d\n", *actor.ProjectsVisible)
			for _, p := range actor.Projects {
				fprintClean(&b, "    - %s (id %d", p.Title, p.ID)
				if p.Identifier != "" {
					fprintClean(&b, ", identifier %s", p.Identifier)
				}
				if p.IsArchived {
					b.WriteString(", archived")
				}
				b.WriteString(")\n")
			}
		}

		if actor.PinnedProject != "" {
			fprintClean(&b, "  pinned project: %s\n", actor.PinnedProject)
		}
		if actor.Board != nil {
			vis := "unknown"
			if actor.Board.Visible != nil {
				vis = fmt.Sprintf("%t", *actor.Board.Visible)
			}
			fprintClean(&b, "  board: %s (visible=%s)\n", actor.Board.Name, vis)
			if actor.Board.Problem != "" {
				fprintClean(&b, "    problem: %s\n", actor.Board.Problem)
			}
		}
		if len(actor.Problems) > 0 {
			b.WriteString("  problems:\n")
			for _, problem := range actor.Problems {
				fprintClean(&b, "    - %s\n", problem)
			}
		}
	}

	b.WriteString("\nnot checked (read-only):\n")
	for _, item := range report.NotChecked {
		fprintClean(&b, "  - %s\n", item)
	}

	if report.OK {
		b.WriteString("\nstatus: ok\n")
	} else {
		b.WriteString("\nstatus: problems found\n")
	}

	_, err := io.WriteString(w, b.String())
	return err
}
