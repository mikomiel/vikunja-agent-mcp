// Package updater implements upgrade, rollback, and doctor commands for a
// Podman Quadlet deployment of vikunja-agent-mcp using the Go standard library.
package updater

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	// Name is the CLI binary name printed in usage and error messages.
	Name = "vikunja-agent-mcp-updater"

	// DefaultUnit is the default systemd unit managed by the updater.
	DefaultUnit = "vikunja-agent-mcp.service"
	// DefaultContainer is the default Podman container name managed by the Quadlet unit.
	DefaultContainer = "vikunja-agent-mcp"
	// DefaultHealthURL is the default loopback HTTP base URL for /healthz and /readyz probes.
	DefaultHealthURL = "http://127.0.0.1:8000"
	// DefaultHealthTimeout is the default wait window for /healthz and /readyz after restart.
	DefaultHealthTimeout = 30 * time.Second

	systemctlTimeout = 60 * time.Second
	maxConfirmLine   = 128
)

func transitionTimeout(healthTimeout time.Duration) time.Duration {
	return 2*podmanTagTimeout + systemctlTimeout + healthTimeout + 2*podmanInspectTimeout
}

// Config supplies process I/O and test fakes for Run.
type Config struct {
	Env          func(string) (string, bool)
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
	IsTTY        func() bool
	Runner       CommandRunner
	HTTPClient   *http.Client
	PollInterval time.Duration
}

func (c *Config) normalize() {
	c.Env = lookupEnvFunc(c.Env)
	if c.Stdin == nil {
		c.Stdin = os.Stdin
	}
	if c.Stdout == nil {
		c.Stdout = os.Stdout
	}
	if c.Stderr == nil {
		c.Stderr = os.Stderr
	}
	if c.IsTTY == nil {
		stdin, stdout := c.Stdin, c.Stdout
		c.IsTTY = func() bool {
			return isCharDevice(stdin) && isCharDevice(stdout)
		}
	}
	if c.Runner == nil {
		c.Runner = execRunner{}
	}
	if c.HTTPClient == nil {
		c.HTTPClient = newHealthClient()
	}
	if c.PollInterval <= 0 {
		c.PollInterval = time.Second
	}
}

func isCharDevice(v any) bool {
	f, ok := v.(*os.File)
	if !ok || f == nil {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// Run dispatches the updater subcommands (upgrade, rollback, doctor).
func Run(ctx context.Context, args []string, cfg Config) error {
	cfg.normalize()
	if len(args) == 0 {
		return errors.Join(errors.New("missing command: expected upgrade, rollback, or doctor"), printUsage(cfg.Stderr))
	}
	switch args[0] {
	case "-h", "--help", "help":
		return printUsage(cfg.Stdout)
	case "upgrade":
		return runUpgrade(ctx, args[1:], cfg)
	case "rollback":
		return runRollback(ctx, args[1:], cfg)
	case "doctor":
		return runDoctor(ctx, args[1:], cfg)
	default:
		return errors.Join(fmt.Errorf("unknown command %q: expected upgrade, rollback, or doctor", args[0]), printUsage(cfg.Stderr))
	}
}

func printUsage(w io.Writer) error {
	if _, err := fmt.Fprintf(w, "Usage: %s <command> [options]\n\n", Name); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "Commands:"); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "  upgrade X.Y.Z [--digest sha256:...]  verify attestation, check config, upgrade, and verify health"); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "  rollback                             swap :current back to :previous, restart, and verify health"); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w, "  doctor                               run read-only checks against host tools, tags, unit, and health")
	return err
}

type commonFlags struct {
	unit          string
	container     string
	healthURL     string
	healthTimeout time.Duration
}

func registerCommonFlags(fs *flag.FlagSet, cf *commonFlags) {
	fs.StringVar(&cf.unit, "unit", DefaultUnit, "systemd unit name")
	fs.StringVar(&cf.container, "container", DefaultContainer, "Podman container name")
	fs.StringVar(&cf.healthURL, "health-url", DefaultHealthURL, "loopback HTTP base URL for /healthz and /readyz")
	fs.DurationVar(&cf.healthTimeout, "health-timeout", DefaultHealthTimeout, "timeout waiting for /healthz and /readyz")
}

func validateCommonFlags(cf *commonFlags) error {
	if strings.TrimSpace(cf.unit) == "" || strings.HasPrefix(cf.unit, "-") || strings.ContainsAny(cf.unit, " \t\r\n") {
		return fmt.Errorf("invalid unit name %q", cf.unit)
	}
	if strings.TrimSpace(cf.container) == "" || strings.HasPrefix(cf.container, "-") || strings.ContainsAny(cf.container, " \t\r\n") {
		return fmt.Errorf("invalid container name %q", cf.container)
	}
	cleanURL, err := ValidateHealthURL(cf.healthURL)
	if err != nil {
		return err
	}
	cf.healthURL = cleanURL
	if cf.healthTimeout <= 0 {
		return fmt.Errorf("invalid health-timeout %s: must be positive", cf.healthTimeout)
	}
	return nil
}

type upgradeOptions struct {
	commonFlags
	version string
	digest  string
}

func parseUpgradeArgs(args []string, stderr io.Writer) (upgradeOptions, bool, error) {
	var opts upgradeOptions
	fs := flag.NewFlagSet(Name+" upgrade", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: %s upgrade X.Y.Z [--digest sha256:...]\n\n", Name)
		fs.PrintDefaults()
	}
	registerCommonFlags(fs, &opts.commonFlags)
	fs.StringVar(&opts.digest, "digest", "", "optional expected sha256:<64 hex> image digest to compare against")

	// Support both `upgrade X.Y.Z --digest ...` and `upgrade --digest ... X.Y.Z`.
	parseArgs := args
	var leadingVersion string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		leadingVersion = args[0]
		parseArgs = args[1:]
	}
	if err := fs.Parse(parseArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return opts, true, nil
		}
		return opts, false, err
	}
	if leadingVersion != "" {
		if fs.NArg() > 0 {
			return opts, false, fmt.Errorf("unexpected argument %q", fs.Arg(0))
		}
		opts.version = leadingVersion
	} else {
		if fs.NArg() != 1 {
			return opts, false, errors.New("upgrade requires exactly one target version X.Y.Z")
		}
		opts.version = fs.Arg(0)
	}

	version, err := ValidateVersion(opts.version)
	if err != nil {
		return opts, false, err
	}
	opts.version = version

	if opts.digest != "" {
		digest, err := ValidateDigest(opts.digest)
		if err != nil {
			return opts, false, err
		}
		opts.digest = digest
	}
	if err := validateCommonFlags(&opts.commonFlags); err != nil {
		return opts, false, err
	}
	return opts, false, nil
}

func runUpgrade(ctx context.Context, args []string, cfg Config) error {
	opts, showHelp, err := parseUpgradeArgs(args, cfg.Stderr)
	if err != nil {
		return err
	}
	if showHelp {
		return nil
	}

	if !cfg.IsTTY() {
		return errors.New("refusing non-interactive upgrade: stdin and stdout must be attached to a terminal for confirmation")
	}

	redactor := redactorFor(cfg.Env)

	current, err := inspectImage(ctx, cfg.Runner, cfg.Env, redactor, CurrentTag)
	if err != nil {
		return fmt.Errorf("inspect %s (run first setup first): %w", CurrentTag, err)
	}
	runningVersion := current.Version
	if runningVersion == "" {
		runningVersion = "unknown"
	}

	activeContainer, err := inspectContainer(ctx, cfg.Runner, cfg.Env, redactor, opts.container)
	if err != nil {
		return fmt.Errorf("inspect running container %s: %w", opts.container, err)
	}

	digest, err := verifyAttestation(ctx, cfg.Runner, cfg.Env, redactor, opts.version, opts.digest)
	if err != nil {
		return err
	}

	releaseURL := ReleaseTagURLPrefix + opts.version
	if _, err := fmt.Fprintf(cfg.Stdout,
		"Running version: %s\nTarget version:  %s\nImage digest:    %s\nRelease notes:   %s\n",
		runningVersion, opts.version, digest, releaseURL,
	); err != nil {
		return fmt.Errorf("write upgrade summary: %w", err)
	}

	confirmed, err := promptConfirm(cfg.Stdin, cfg.Stdout)
	if err != nil {
		return err
	}
	if !confirmed {
		return errors.New("upgrade cancelled by operator")
	}

	if err := pullImage(ctx, cfg.Runner, cfg.Env, redactor, digest); err != nil {
		return err
	}
	candidate, err := inspectImage(ctx, cfg.Runner, cfg.Env, redactor, ImageRepository+"@"+digest)
	if err != nil {
		return fmt.Errorf("inspect pulled image: %w", err)
	}
	if candidate.Version != opts.version {
		return fmt.Errorf("pulled image version label %q does not match target %q", candidate.Version, opts.version)
	}

	// Validate candidate configuration before touching local tags or stopping the running service.
	if err := checkCandidateConfig(ctx, cfg.Runner, cfg.Env, redactor, candidate.ID, activeContainer); err != nil {
		return fmt.Errorf("candidate config validation failed (running service untouched): %w", err)
	}

	// Protect tag swap, restart, and automatic rollback from a stray SIGINT mid-transition.
	txCtx, txCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*transitionTimeout(opts.healthTimeout))
	defer txCancel()

	// Tag :previous before :current so a SIGKILL or power loss mid-transition leaves a valid
	// fallback tag for manual rollback. Clean automatic rollback in handleUpgradeFailure keeps
	// :previous pointing at current.ID instead of re-tagging any older image, avoiding an extra
	// tag step/timeout and an untag path on first upgrade.
	if candidate.ID != current.ID {
		if err := tagImage(txCtx, cfg.Runner, cfg.Env, redactor, current.ID, PreviousTag); err != nil {
			return fmt.Errorf("tag %s (running service untouched): %w", PreviousTag, err)
		}
	}
	if err := tagImage(txCtx, cfg.Runner, cfg.Env, redactor, candidate.ID, CurrentTag); err != nil {
		return fmt.Errorf("tag %s (running service untouched): %w", CurrentTag, err)
	}

	if err := restartUnit(txCtx, cfg.Runner, cfg.Env, redactor, opts.unit); err != nil {
		return handleUpgradeFailure(txCtx, cfg, redactor, opts, current, activeContainer.AuthToken, err)
	}
	if err := waitHealthy(txCtx, cfg.HTTPClient, redactor, opts.healthURL, activeContainer.AuthToken, opts.healthTimeout, cfg.PollInterval); err != nil {
		return handleUpgradeFailure(txCtx, cfg, redactor, opts, current, activeContainer.AuthToken, err)
	}

	activeAfter := reportActiveVersion(txCtx, cfg, redactor, opts.container)
	if _, err := fmt.Fprintf(cfg.Stdout, "Upgrade succeeded: running version %s (%s)\n", activeAfter, digest); err != nil {
		return fmt.Errorf("write upgrade result: %w", err)
	}
	return nil
}

func handleUpgradeFailure(
	ctx context.Context,
	cfg Config,
	redactor *Redactor,
	opts upgradeOptions,
	previous imageInfo,
	authToken string,
	upgradeErr error,
) error {
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), transitionTimeout(opts.healthTimeout))
	defer cancel()

	if err := tagImage(rbCtx, cfg.Runner, cfg.Env, redactor, previous.ID, CurrentTag); err != nil {
		active := reportActiveVersion(rbCtx, cfg, redactor, opts.container)
		return fmt.Errorf("upgrade failed (%w) and automatic rollback failed to restore %s (%w); active container reports %s",
			upgradeErr, CurrentTag, err, active)
	}
	if err := restartUnit(rbCtx, cfg.Runner, cfg.Env, redactor, opts.unit); err != nil {
		active := reportActiveVersion(rbCtx, cfg, redactor, opts.container)
		return fmt.Errorf("upgrade failed (%w) and automatic rollback failed to restart %s (%w); active container reports %s",
			upgradeErr, opts.unit, err, active)
	}
	if err := waitHealthy(rbCtx, cfg.HTTPClient, redactor, opts.healthURL, authToken, opts.healthTimeout, cfg.PollInterval); err != nil {
		active := reportActiveVersion(rbCtx, cfg, redactor, opts.container)
		return fmt.Errorf("upgrade failed (%w); restored %s and restarted %s, but readiness check failed (%w); active container reports %s",
			upgradeErr, previous.Version, opts.unit, err, active)
	}
	active := reportActiveVersion(rbCtx, cfg, redactor, opts.container)
	return fmt.Errorf("upgrade failed (%w); automatically rolled back and verified healthy (running version: %s)", upgradeErr, active)
}

func promptConfirm(stdin io.Reader, stdout io.Writer) (bool, error) {
	if _, err := fmt.Fprint(stdout, "Proceed with upgrade? [y/N]: "); err != nil {
		return false, fmt.Errorf("write confirmation prompt: %w", err)
	}
	// Read at most maxConfirmLine bytes so unexpected input cannot exhaust memory.
	reader := bufio.NewReaderSize(io.LimitReader(stdin, maxConfirmLine), maxConfirmLine)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read confirmation: %w", err)
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

func runRollback(ctx context.Context, args []string, cfg Config) error {
	var cf commonFlags
	fs := flag.NewFlagSet(Name+" rollback", flag.ContinueOnError)
	fs.SetOutput(cfg.Stderr)
	registerCommonFlags(fs, &cf)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if err := validateCommonFlags(&cf); err != nil {
		return err
	}

	redactor := redactorFor(cfg.Env)

	previous, err := inspectImage(ctx, cfg.Runner, cfg.Env, redactor, PreviousTag)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", PreviousTag, err)
	}
	current, currentErr := inspectImage(ctx, cfg.Runner, cfg.Env, redactor, CurrentTag)

	var authToken string
	if ci, err := inspectContainer(ctx, cfg.Runner, cfg.Env, redactor, cf.container); err != nil {
		if errors.Is(err, errAuthToken) {
			return err
		}
	} else {
		authToken = ci.AuthToken
	}

	txCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), transitionTimeout(cf.healthTimeout))
	defer cancel()

	if err := tagImage(txCtx, cfg.Runner, cfg.Env, redactor, previous.ID, CurrentTag); err != nil {
		return fmt.Errorf("restore %s from %s: %w", CurrentTag, PreviousTag, err)
	}
	if currentErr == nil && current.ID != "" && current.ID != previous.ID {
		if err := tagImage(txCtx, cfg.Runner, cfg.Env, redactor, current.ID, PreviousTag); err != nil {
			return fmt.Errorf("update %s after swap: %w", PreviousTag, err)
		}
	}

	if err := restartUnit(txCtx, cfg.Runner, cfg.Env, redactor, cf.unit); err != nil {
		active := reportActiveVersion(txCtx, cfg, redactor, cf.container)
		return fmt.Errorf("restart %s after rollback failed (%w); active container reports %s", cf.unit, err, active)
	}
	// Quadlet runs containers with --rm, so if the container was stopped before rollback,
	// inspect it again now that the unit has restarted to load the auth token for /readyz.
	if authToken == "" {
		if ci, err := inspectContainer(txCtx, cfg.Runner, cfg.Env, redactor, cf.container); err != nil {
			active := reportActiveVersion(txCtx, cfg, redactor, cf.container)
			if errors.Is(err, errAuthToken) {
				return fmt.Errorf("rollback restarted %s but could not load auth token (%w); active container reports %s", cf.unit, err, active)
			}
			return fmt.Errorf("rollback restarted %s but could not inspect container %s (%w); active container reports %s", cf.unit, cf.container, err, active)
		} else {
			authToken = ci.AuthToken
		}
	}
	if err := waitHealthy(txCtx, cfg.HTTPClient, redactor, cf.healthURL, authToken, cf.healthTimeout, cfg.PollInterval); err != nil {
		active := reportActiveVersion(txCtx, cfg, redactor, cf.container)
		return fmt.Errorf("rollback restarted %s but readiness check failed (%w); active container reports %s", cf.unit, err, active)
	}

	active := reportActiveVersion(txCtx, cfg, redactor, cf.container)
	if _, err := fmt.Fprintf(cfg.Stdout, "Rollback succeeded: running version %s\n", active); err != nil {
		return fmt.Errorf("write rollback result: %w", err)
	}
	return nil
}

func runDoctor(ctx context.Context, args []string, cfg Config) error {
	var cf commonFlags
	fs := flag.NewFlagSet(Name+" doctor", flag.ContinueOnError)
	fs.SetOutput(cfg.Stderr)
	registerCommonFlags(fs, &cf)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if err := validateCommonFlags(&cf); err != nil {
		return err
	}

	redactor := redactorFor(cfg.Env)
	failed := 0
	var writeErr error
	record := func(check string, ok bool, detail, fix string) {
		var err error
		if ok {
			_, err = fmt.Fprintf(cfg.Stdout, "PASS %s: %s\n", check, detail)
		} else {
			failed++
			_, err = fmt.Fprintf(cfg.Stdout, "FAIL %s: %s\n  Fix: %s\n", check, detail, fix)
		}
		if err != nil && writeErr == nil {
			writeErr = fmt.Errorf("write doctor output: %w", err)
		}
	}

	if res, err := cfg.Runner.Run(ctx, CommandSpec{
		Name:    "podman",
		Args:    []string{"--version"},
		Env:     podmanEnv(cfg.Env),
		Timeout: podmanInspectTimeout,
	}); err != nil {
		record("podman", false, commandError(redactor, "podman --version", res, err).Error(),
			"install Podman and ensure it is on PATH")
	} else {
		record("podman", true, firstLine(string(res.Stdout)), "")
	}

	if res, err := cfg.Runner.Run(ctx, CommandSpec{
		Name:    "gh",
		Args:    []string{"attestation", "verify", "--help"},
		Env:     ghEnv(cfg.Env, redactor),
		Timeout: ghTimeout,
	}); err != nil {
		record("gh", false, commandError(redactor, "gh attestation verify --help", res, err).Error(),
			"install GitHub CLI (gh) with `gh attestation verify` support (2.60+) and ensure it is on PATH")
	} else {
		record("gh", true, "gh attestation verify is available", "")
	}

	if res, err := cfg.Runner.Run(ctx, CommandSpec{
		Name:    "systemctl",
		Args:    []string{"is-active", cf.unit},
		Env:     systemctlEnv(cfg.Env),
		Timeout: systemctlTimeout,
	}); err != nil {
		detail := strings.TrimSpace(redactor.String(string(res.Stdout)))
		if detail == "" {
			detail = redactor.String(err.Error())
		} else {
			detail = firstLine(detail)
		}
		record("unit", false, fmt.Sprintf("%s is not active (%s)", cf.unit, detail),
			fmt.Sprintf("run `systemctl daemon-reload && systemctl start %s` and inspect `journalctl -u %s`", cf.unit, cf.unit))
	} else {
		record("unit", true, fmt.Sprintf("%s is %s", cf.unit, firstLine(string(res.Stdout))), "")
	}

	if info, err := inspectImage(ctx, cfg.Runner, cfg.Env, redactor, CurrentTag); err != nil {
		record("current-tag", false, err.Error(),
			fmt.Sprintf("verify and pull an attested release by digest, then run `podman tag %s@sha256:<digest> %s`", ImageRepository, CurrentTag))
	} else {
		record("current-tag", true, formatImageDetail(CurrentTag, info), "")
	}

	if info, err := inspectImage(ctx, cfg.Runner, cfg.Env, redactor, PreviousTag); err != nil {
		record("previous-tag", false, err.Error(),
			fmt.Sprintf("tag a known-good fallback image as %s (created automatically on the first upgrade)", PreviousTag))
	} else {
		record("previous-tag", true, formatImageDetail(PreviousTag, info), "")
	}

	var authToken string
	var authTokenErr error
	if ci, err := inspectContainer(ctx, cfg.Runner, cfg.Env, redactor, cf.container); err != nil {
		if errors.Is(err, errAuthToken) {
			authTokenErr = err
		}
	} else {
		authToken = ci.AuthToken
	}

	if err := checkHealthEndpoint(ctx, cfg.HTTPClient, redactor, cf.healthURL, "/healthz", ""); err != nil {
		record("healthz", false, err.Error(),
			fmt.Sprintf("confirm %s is listening on %s and inspect `journalctl -u %s`", cf.container, cf.healthURL, cf.unit))
	} else {
		record("healthz", true, cf.healthURL+"/healthz returned ok", "")
	}

	if authTokenErr != nil {
		record("readyz", false, authTokenErr.Error(),
			fmt.Sprintf("check VIKUNJA_MCP_AUTH_TOKEN_FILE bind mount and permissions, then inspect `journalctl -u %s`", cf.unit))
	} else if err := checkHealthEndpoint(ctx, cfg.HTTPClient, redactor, cf.healthURL, "/readyz", authToken); err != nil {
		record("readyz", false, err.Error(),
			fmt.Sprintf("check VIKUNJA_URL, API token files, and VIKUNJA_MCP_AUTH_TOKEN_FILE permissions, then inspect `journalctl -u %s`", cf.unit))
	} else {
		record("readyz", true, cf.healthURL+"/readyz returned ok", "")
	}

	if writeErr != nil {
		return writeErr
	}
	if failed > 0 {
		return fmt.Errorf("%d doctor check(s) failed", failed)
	}
	return nil
}

func restartUnit(
	ctx context.Context,
	runner CommandRunner,
	env func(string) (string, bool),
	redactor *Redactor,
	unit string,
) error {
	res, err := runner.Run(ctx, CommandSpec{
		Name:    "systemctl",
		Args:    []string{"restart", unit},
		Env:     systemctlEnv(env),
		Timeout: systemctlTimeout,
	})
	if err != nil {
		return commandError(redactor, "systemctl restart "+unit, res, err)
	}
	return nil
}

func reportActiveVersion(ctx context.Context, cfg Config, redactor *Redactor, containerName string) string {
	ci, err := inspectContainer(ctx, cfg.Runner, cfg.Env, redactor, containerName)
	if err == nil && ci.ImageID != "" {
		if info, imgErr := inspectImage(ctx, cfg.Runner, cfg.Env, redactor, ci.ImageID); imgErr == nil && info.Version != "" {
			return info.Version
		}
	}
	if info, err := inspectImage(ctx, cfg.Runner, cfg.Env, redactor, CurrentTag); err == nil && info.Version != "" {
		return info.Version
	}
	return "unknown"
}

func formatImageDetail(tag string, info imageInfo) string {
	if info.Version != "" {
		return fmt.Sprintf("%s -> version %s (%s)", tag, info.Version, shortID(info.ID))
	}
	return fmt.Sprintf("%s -> %s", tag, shortID(info.ID))
}

func shortID(id string) string {
	trimmed := strings.TrimPrefix(id, "sha256:")
	if len(trimmed) > 12 {
		return trimmed[:12]
	}
	return trimmed
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if line == "" {
		return "no output"
	}
	return line
}
