package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	json "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	defaultCheckUpdateURL     = "https://api.github.com/repos/mikomiel/vikunja-agent-mcp/releases/latest"
	expectedReleasePrefix     = "https://github.com/mikomiel/vikunja-agent-mcp/releases/"
	canonicalReleaseTagPrefix = "https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/"
	uvUpgradeCommand          = "uv tool upgrade vikunja-agent-mcp"
	pipxUpgradeCommand        = "pipx upgrade vikunja-agent-mcp"
	containerDocsURL          = "https://github.com/mikomiel/vikunja-agent-mcp/blob/main/docs/container.md"
	checkUpdateTimeout        = 10 * time.Second
	maxCheckUpdateBytes       = 1 << 20
	maxVersionLen             = 64
	maxReleaseURLLen          = 512
)

var (
	releaseTagPattern  = regexp.MustCompile(`^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)
	semverPattern      = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)
	errRedirectRefused = errors.New("redirects are refused")
)

// checkUpdateOptions configures runCheckUpdate for CLI execution and unit tests.
type checkUpdateOptions struct {
	Args           []string
	CurrentVersion string
	EndpointURL    string
	HTTPClient     *http.Client
	ExecutablePath string
	FileExists     func(string) bool
	Stdout         io.Writer
	Stderr         io.Writer
}

type checkUpdateResult struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	Status          string `json:"status"`
	UpdateAvailable bool   `json:"update_available"`
	ReleaseURL      string `json:"release_url"`
	InstallMethod   string `json:"install_method"`
	UpdateCommand   string `json:"update_command"`
}

type semverTuple struct {
	major uint64
	minor uint64
	patch uint64
}

type githubLatestRelease struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
}

func refuseRedirect(*http.Request, []*http.Request) error {
	return errRedirectRefused
}

func defaultCheckUpdateClient() *http.Client {
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		tlsCfg := transport.TLSClientConfig.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS12 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
		transport.TLSClientConfig = tlsCfg
	}
	return &http.Client{
		Timeout:       checkUpdateTimeout,
		Transport:     transport,
		CheckRedirect: refuseRedirect,
	}
}

func parseCheckUpdateFlags(args []string) (bool, string, bool, error) {
	fs := flag.NewFlagSet(name+" check-update", flag.ContinueOnError)
	var out bytes.Buffer
	fs.SetOutput(&out)
	fs.Usage = func() {
		fmt.Fprintf(&out, "Usage: %s check-update [--json]\n", name)
		fmt.Fprintf(&out, "\nManually check GitHub Releases for a newer %s version.\n", name)
		fmt.Fprintln(&out, "\nOptions:")
		fs.PrintDefaults()
	}
	var jsonOut bool
	fs.BoolVar(&jsonOut, "json", false, "emit deterministic single-line JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return false, out.String(), true, nil
		}
		return false, "", false, errors.New(strings.TrimSpace(out.String()))
	}
	if fs.NArg() > 0 {
		return false, "", false, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	return jsonOut, "", false, nil
}

func validateCheckUpdateURL(raw string) (string, error) {
	endpoint := strings.TrimSpace(raw)
	if endpoint == "" {
		endpoint = defaultCheckUpdateURL
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.Contains(endpoint, "#") {
		return "", errors.New("endpoint URL must use HTTPS without query, fragment, or credentials")
	}
	return endpoint, nil
}

func validateReleaseURL(raw, latestVersion string) (string, error) {
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", errors.New("release URL contains control characters")
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return canonicalReleaseTagPrefix + "v" + latestVersion, nil
	}
	if len(trimmed) > maxReleaseURLLen {
		return "", errors.New("release URL exceeds maximum length")
	}
	for _, r := range trimmed {
		if unicode.IsSpace(r) {
			return "", errors.New("release URL must not contain whitespace")
		}
	}
	if !strings.HasPrefix(trimmed, expectedReleasePrefix) {
		return "", errors.New("release URL has unexpected host or prefix")
	}
	if strings.Contains(trimmed, "#") {
		return "", errors.New("release URL must not contain a fragment")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" || parsed.Host != "github.com" || parsed.User != nil || parsed.Fragment != "" ||
		!strings.HasPrefix(parsed.Path, "/mikomiel/vikunja-agent-mcp/releases/") || strings.Contains(parsed.Path, "..") {
		return "", errors.New("release URL has unexpected host or prefix")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery {
		return "", errors.New("release URL must not contain a query string")
	}
	want := canonicalReleaseTagPrefix + "v" + latestVersion
	if trimmed != want {
		return "", errors.New("release URL does not match release tag")
	}
	return trimmed, nil
}

func parseSemverString(raw string) (semverTuple, bool) {
	if !semverPattern.MatchString(raw) {
		return semverTuple{}, false
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return semverTuple{}, false
	}
	maj, err1 := strconv.ParseUint(parts[0], 10, 64)
	minV, err2 := strconv.ParseUint(parts[1], 10, 64)
	pat, err3 := strconv.ParseUint(parts[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return semverTuple{}, false
	}
	return semverTuple{major: maj, minor: minV, patch: pat}, true
}

func compareSemver(a, b semverTuple) int {
	return cmp.Or(
		cmp.Compare(a.major, b.major),
		cmp.Compare(a.minor, b.minor),
		cmp.Compare(a.patch, b.patch),
	)
}

func resolveCheckStatus(currentVersion, latestVersion string) (string, bool) {
	trimmed := strings.TrimSpace(currentVersion)
	if trimmed == "" || trimmed == "dev" {
		return "dev_build", false
	}
	cur, ok := parseSemverString(strings.TrimPrefix(trimmed, "v"))
	if !ok {
		return "dev_build", false
	}
	latest, ok := parseSemverString(latestVersion)
	if !ok {
		return "up_to_date", false
	}
	if compareSemver(latest, cur) > 0 {
		return "update_available", true
	}
	return "up_to_date", false
}

func sanitizeText(s string, maxLen int) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if maxLen <= 0 {
		return ""
	}
	runes := 0
	for i := range cleaned {
		if runes == maxLen {
			return cleaned[:i]
		}
		runes++
	}
	return cleaned
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// detectInstallMethod infers the installation method from the executable path and
// container marker files without writing to disk. uv_tool is checked before
// claude_plugin so persistent uv tool installs are never misclassified as uvx caches.
func detectInstallMethod(exe string, fileExists func(string) bool, getenv func(string) string, latest string) (string, string) {
	normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(exe)), "\\", "/")
	switch {
	case strings.Contains(normalized, "/uv/tools/"),
		strings.Contains(normalized, "/uv-tools/"),
		strings.Contains(normalized, "/uv/data/tools/"):
		return "uv_tool", uvUpgradeCommand
	case strings.Contains(normalized, "/pipx/venvs/"):
		return "pipx", pipxUpgradeCommand
	case strings.Contains(normalized, "/.claude/plugins/"),
		(strings.Contains(normalized, "/archive-v0/") &&
			(strings.Contains(normalized, "/uv/cache/") ||
				strings.Contains(normalized, "/uv-cache/") ||
				strings.Contains(normalized, "/.cache/uv/") ||
				strings.Contains(normalized, "/caches/uv/"))):
		return "claude_plugin", "claude plugin marketplace update vikunja-agent-mcp && claude plugin update vikunja-agent-mcp@vikunja-agent-mcp"
	case strings.Contains(normalized, strings.Join([]string{"", "opt", "homebrew", ""}, "/")),
		strings.Contains(normalized, strings.Join([]string{"", "home", "linuxbrew", ""}, "/")),
		strings.Contains(normalized, "/cellar/"):
		return "homebrew", "brew upgrade vikunja-agent-mcp"
	case strings.Contains(normalized, "/nix/store/"):
		return "nix", "Upgrade through your Nix package manager configuration"
	case fileExists("/.dockerenv"), fileExists("/run/.containerenv"):
		return "container", "Pull the new attested image digest (see " + containerDocsURL + ")"
	}
	switch byUV, byPipx := copiedByUV(exe, fileExists, getenv), copiedByPipx(exe, fileExists, getenv); {
	case byUV && byPipx: // Both use the same directory for programs, so nothing tells whose copy this is.
		return "standalone", uvUpgradeCommand + ", or " + pipxUpgradeCommand + ", whichever installed it"
	case byUV:
		return "uv_tool", uvUpgradeCommand
	case byPipx:
		return "pipx", pipxUpgradeCommand
	default:
		return "standalone", "Install via uv tool install vikunja-agent-mcp, go install github.com/mikomiel/vikunja-agent-mcp/cmd/vikunja-agent-mcp@v" + latest + ", or download from GitHub Releases"
	}
}

// copiedByUV reports whether exe is the copy that uv tool made of a program. On Windows, uv puts a
// copy in its directory for programs, not a link, so the path does not name the tool environment.
func copiedByUV(exe string, fileExists func(string) bool, getenv func(string) string) bool {
	tools := cmp.Or(getenv("UV_TOOL_DIR"), under(getenv("APPDATA"), "uv", "data", "tools"))
	bin := cmp.Or(getenv("UV_TOOL_BIN_DIR"), getenv("XDG_BIN_HOME"), under(getenv("XDG_DATA_HOME"), "..", "bin"),
		under(getenv("USERPROFILE"), ".local", "bin"))
	return tools != "" && inDirectory(exe, bin) && fileExists(filepath.Join(tools, name, "uv-receipt.toml"))
}

// copiedByPipx is copiedByUV for pipx, which also copies where it cannot make a link. An older pipx
// used other homes, and a newer one keeps them.
func copiedByPipx(exe string, fileExists func(string) bool, getenv func(string) string) bool {
	user := getenv("USERPROFILE")
	homes := []string{getenv("PIPX_HOME")}
	if homes[0] == "" {
		homes = []string{under(user, ".local", "pipx"), under(user, "pipx"), under(getenv("LOCALAPPDATA"), "pipx", "pipx")}
	}
	return inDirectory(exe, cmp.Or(getenv("PIPX_BIN_DIR"), under(user, ".local", "bin"))) &&
		slices.ContainsFunc(homes, func(home string) bool {
			return home != "" && fileExists(filepath.Join(home, "venvs", name, "pipx_metadata.json"))
		})
}

// under joins the parts to a base from the environment, or returns "" without the base.
func under(base string, parts ...string) string {
	if base == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, parts...)...)
}

// inDirectory compares the directories themselves: Windows spells one path in several ways.
func inDirectory(exe, directory string) bool {
	if directory == "" {
		return false
	}
	of, err := os.Stat(filepath.Dir(exe))
	if err != nil {
		return false
	}
	want, err := os.Stat(directory)
	return err == nil && os.SameFile(of, want)
}

// runCheckUpdate implements the on-demand `vikunja-agent-mcp check-update [--json]` subcommand.
// It is never invoked automatically during MCP server startup or tool calls.
// Exit codes: 0 on successful check or --help; 1 on network/HTTP/TLS/redirect/parse/oversize/write error; 2 on invalid flags/args.
func runCheckUpdate(ctx context.Context, opts checkUpdateOptions) int {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}

	jsonOut, helpText, showHelp, err := parseCheckUpdateFlags(opts.Args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "check-update: %s\n", err.Error())
		return 2
	}
	if showHelp {
		if _, werr := io.WriteString(stdout, helpText); werr != nil {
			_, _ = fmt.Fprintf(stderr, "check-update: write output: %v\n", werr)
			return 1
		}
		return 0
	}

	endpoint, err := validateCheckUpdateURL(opts.EndpointURL)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "check-update: %s\n", err.Error())
		return 1
	}

	current := strings.TrimPrefix(sanitizeText(opts.CurrentVersion, maxVersionLen), "v")
	if current == "" {
		current = "dev"
	}

	client := opts.HTTPClient
	if client == nil {
		client = defaultCheckUpdateClient()
	} else {
		copied := *client
		if copied.Timeout == 0 {
			copied.Timeout = checkUpdateTimeout
		}
		if copied.CheckRedirect == nil {
			copied.CheckRedirect = refuseRedirect
		}
		client = &copied
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "check-update: failed to build request")
		return 1
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", name+"/"+current)

	resp, err := client.Do(req)
	if err != nil {
		netErr, isNetErr := errors.AsType[net.Error](err)
		switch {
		case errors.Is(err, errRedirectRefused):
			_, _ = fmt.Fprintln(stderr, "check-update: redirects are refused")
		case errors.Is(err, context.DeadlineExceeded), isNetErr && netErr.Timeout():
			_, _ = fmt.Fprintln(stderr, "check-update: request timed out")
		case errors.Is(err, context.Canceled):
			_, _ = fmt.Fprintln(stderr, "check-update: request canceled")
		default:
			_, _ = fmt.Fprintln(stderr, "check-update: request failed")
		}
		return 1
	}
	defer func() { _ = resp.Body.Close() }() // Read-only response body.

	if resp.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(stderr, "check-update: unexpected HTTP status %d\n", resp.StatusCode)
		return 1
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCheckUpdateBytes+1))
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "check-update: failed to read response body")
		return 1
	}
	if len(body) > maxCheckUpdateBytes {
		_, _ = fmt.Fprintln(stderr, "check-update: response body exceeds 1 MiB limit")
		return 1
	}

	var release githubLatestRelease
	if err := json.Unmarshal(body, &release); err != nil {
		_, _ = fmt.Fprintln(stderr, "check-update: invalid JSON response")
		return 1
	}

	if !releaseTagPattern.MatchString(release.TagName) {
		_, _ = fmt.Fprintln(stderr, "check-update: invalid release tag format")
		return 1
	}
	latest := strings.TrimPrefix(release.TagName, "v")
	if _, ok := parseSemverString(latest); !ok {
		_, _ = fmt.Fprintln(stderr, "check-update: invalid release version")
		return 1
	}

	releaseURL, err := validateReleaseURL(release.HTMLURL, latest)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "check-update: %s\n", err.Error())
		return 1
	}

	exe := opts.ExecutablePath
	if exe == "" {
		if resolved, exeErr := os.Executable(); exeErr == nil {
			// Advisory install-method display only, not a path or security boundary.
			if target, symErr := filepath.EvalSymlinks(resolved); symErr == nil {
				resolved = target
			}
			exe = resolved
		}
	}
	exists := opts.FileExists
	if exists == nil {
		exists = pathExists
	}
	installMethod, updateCommand := detectInstallMethod(exe, exists, os.Getenv, latest)

	status, updateAvailable := resolveCheckStatus(current, latest)
	result := checkUpdateResult{
		CurrentVersion:  current,
		LatestVersion:   latest,
		Status:          status,
		UpdateAvailable: updateAvailable,
		ReleaseURL:      releaseURL,
		InstallMethod:   installMethod,
		UpdateCommand:   updateCommand,
	}

	if jsonOut {
		encoded, err := json.Marshal(result, json.Deterministic(true))
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "check-update: failed to encode JSON output")
			return 1
		}
		if _, err := stdout.Write(append(encoded, '\n')); err != nil {
			_, _ = fmt.Fprintf(stderr, "check-update: write output: %v\n", err)
			return 1
		}
		return 0
	}

	var writeErr error
	switch result.Status {
	case "update_available":
		_, writeErr = fmt.Fprintf(
			stdout,
			"update available: %s -> %s\ninstall method: %s\nupgrade: %s\nrelease: %s\n",
			result.CurrentVersion,
			result.LatestVersion,
			result.InstallMethod,
			result.UpdateCommand,
			result.ReleaseURL,
		)
	case "dev_build":
		_, writeErr = fmt.Fprintf(
			stdout,
			"dev build: %s (latest release %s)\ninstall method: %s\nrelease: %s\n",
			result.CurrentVersion,
			result.LatestVersion,
			result.InstallMethod,
			result.ReleaseURL,
		)
	default:
		_, writeErr = fmt.Fprintf(
			stdout,
			"up to date: %s (latest %s)\ninstall method: %s\n",
			result.CurrentVersion,
			result.LatestVersion,
			result.InstallMethod,
		)
	}
	if writeErr != nil {
		_, _ = fmt.Fprintf(stderr, "check-update: write output: %v\n", writeErr)
		return 1
	}
	return 0
}
