package updater

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
)

const (
	defaultPATH        = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	cmdWaitDelay       = 5 * time.Second
	maxCmdOutputBytes  = 4 << 20
	maxErrSnippetBytes = 512
	maxTokenFileBytes  = 4096
)

var (
	errOutputTooLarge = errors.New("command output exceeded size limit")
	bearerPattern     = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	vikunjaTokPattern = regexp.MustCompile(`\btk_[A-Za-z0-9._-]+`)
	userinfoPattern   = regexp.MustCompile(`://[^/\s]+@`) // The user and password of a URL.
)

var (
	proxyKeys = []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"}
	// networkKeys is how podman and gh reach a registry behind a proxy, also one with its own certificate.
	networkKeys = append([]string{"NO_PROXY", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"}, proxyKeys...)
)

// CommandSpec describes a single subprocess invocation without a shell.
type CommandSpec struct {
	Name    string
	Args    []string
	Env     []string
	Timeout time.Duration
}

// CommandResult holds bounded stdout and stderr bytes returned by a subprocess.
type CommandResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// CommandRunner executes external tools (podman, gh, systemctl) without a shell.
type CommandRunner interface {
	Run(ctx context.Context, spec CommandSpec) (CommandResult, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, spec CommandSpec) (CommandResult, error) {
	runCtx := ctx
	var cancel context.CancelFunc
	if spec.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, spec.Timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(runCtx, spec.Name, spec.Args...)
	cmd.Env = spec.Env
	cmd.WaitDelay = cmdWaitDelay
	configureProcessGroup(cmd)

	stdout := &limitedBuffer{limit: maxCmdOutputBytes}
	stderr := &limitedBuffer{limit: maxCmdOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	res := CommandResult{
		Stdout: stdout.buf.Bytes(),
		Stderr: stderr.buf.Bytes(),
	}
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
		return res, err
	}
	if stdout.overflow || stderr.overflow {
		return res, errOutputTooLarge
	}
	return res, nil
}

type limitedBuffer struct {
	limit    int
	buf      bytes.Buffer
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.overflow = true
		return 0, errOutputTooLarge
	}
	if len(p) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.overflow = true
		return remaining, errOutputTooLarge
	}
	return b.buf.Write(p)
}

// Redactor strips registered secret values and known token patterns from logs and errors.
type Redactor struct {
	mu      sync.RWMutex
	secrets []string
}

// NewRedactor returns an empty Redactor safe for concurrent use.
func NewRedactor() *Redactor {
	return &Redactor{}
}

// redactorFor returns a Redactor that knows the passwords of the proxies in env, because podman and
// gh get these variables and can name them in an error.
func redactorFor(env func(string) (string, bool)) *Redactor {
	redactor := NewRedactor()
	for _, key := range proxyKeys {
		value, _ := env(key)
		_, rest, hasScheme := strings.Cut(value, "://")
		if !hasScheme {
			rest = value
		}
		at := strings.LastIndex(rest, "@")
		if at < 0 {
			continue
		}
		_, password, _ := strings.Cut(rest[:at], ":")
		redactor.Add(password)
		if decoded, err := url.PathUnescape(password); err == nil {
			redactor.Add(decoded)
		}
	}
	return redactor
}

// Add registers a secret value for redaction. Strings shorter than 4 bytes are
// ignored so ordinary words, ports, and booleans are not mangled.
func (r *Redactor) Add(value string) {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) < 4 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.Contains(r.secrets, trimmed) {
		return
	}
	r.secrets = append(r.secrets, trimmed)
	slices.SortFunc(r.secrets, func(a, b string) int {
		return len(b) - len(a)
	})
}

// String replaces all registered secrets and recognizable token patterns with [REDACTED].
func (r *Redactor) String(text string) string {
	if text == "" {
		return ""
	}
	r.mu.RLock()
	secrets := slices.Clone(r.secrets)
	r.mu.RUnlock()

	out := text
	for _, secret := range secrets {
		out = strings.ReplaceAll(out, secret, "[REDACTED]")
	}
	out = bearerPattern.ReplaceAllString(out, "Bearer [REDACTED]")
	out = vikunjaTokPattern.ReplaceAllString(out, "tk_[REDACTED]")
	out = userinfoPattern.ReplaceAllString(out, "://[REDACTED]@")
	return out
}

func commandError(redactor *Redactor, op string, res CommandResult, err error) error {
	detail := strings.TrimSpace(string(res.Stderr))
	if detail == "" {
		detail = strings.TrimSpace(string(res.Stdout))
	}
	detail = redactor.String(detail)
	if len(detail) > maxErrSnippetBytes {
		detail = detail[:maxErrSnippetBytes] + "..."
	}
	msg := redactor.String(err.Error())
	if detail != "" {
		return fmt.Errorf("%s: %s: %s", op, msg, detail)
	}
	return fmt.Errorf("%s: %s", op, msg)
}

func lookupEnvFunc(env func(string) (string, bool)) func(string) (string, bool) {
	if env == nil {
		return os.LookupEnv
	}
	return env
}

func pickEnv(env func(string) (string, bool), keys []string, extra []string) []string {
	out := make([]string, 0, len(keys)+len(extra))
	hasPATH := false
	for _, key := range keys {
		val, ok := env(key)
		if !ok || val == "" {
			continue
		}
		if key == "PATH" {
			hasPATH = true
		}
		out = append(out, key+"="+val)
	}
	if !hasPATH {
		out = append(out, "PATH="+defaultPATH)
	}
	return append(out, extra...)
}

func podmanEnv(env func(string) (string, bool)) []string {
	return pickEnv(env, append([]string{
		"PATH", "HOME", "TMPDIR",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR",
		"DBUS_SESSION_BUS_ADDRESS",
		"CONTAINERS_CONF", "CONTAINERS_STORAGE_CONF", "REGISTRY_AUTH_FILE",
	}, networkKeys...), []string{"LC_ALL=C"})
}

func ghEnv(env func(string) (string, bool), redactor *Redactor) []string {
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if val, ok := env(key); ok {
			redactor.Add(val)
		}
	}
	return pickEnv(env, append([]string{
		"PATH", "HOME", "TMPDIR",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME",
		"GH_CONFIG_DIR", "GH_TOKEN", "GITHUB_TOKEN",
	}, networkKeys...), []string{"GH_HOST=github.com", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1"})
}

func systemctlEnv(env func(string) (string, bool)) []string {
	return pickEnv(env, []string{
		"PATH", "HOME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS",
	}, []string{"LC_ALL=C"})
}

func isSensitiveEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, marker := range []string{"TOKEN", "SECRET", "PASSWORD", "CREDENTIAL", "API_KEY", "AUTH", "HEADERS"} {
		if strings.Contains(upper, marker) && !strings.HasSuffix(upper, "_FILE") {
			return true
		}
	}
	return false
}

// readTokenFile reads a single token file without ever including the path or content in errors.
func readTokenFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
			return "", fmt.Errorf("cannot read token file: %w", pathErr.Err)
		}
		return "", errors.New("cannot read token file")
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxTokenFileBytes+1))
	closeErr := file.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
			return "", fmt.Errorf("cannot read token file: %w", pathErr.Err)
		}
		return "", errors.New("cannot read token file")
	}
	if len(data) > maxTokenFileBytes {
		return "", fmt.Errorf("token file exceeds %d bytes", maxTokenFileBytes)
	}
	text, err := values.FileText(data)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(text)
	if token == "" {
		return "", errors.New("token file is empty")
	}
	return token, nil
}
