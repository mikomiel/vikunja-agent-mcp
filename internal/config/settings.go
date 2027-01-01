// Package config reads the settings from the environment and the board rules from an optional TOML
// file. The defaults fit an unmodified Vikunja: any label is allowed, a severity sets only the
// priority, and the lanes are the ones that Vikunja gives a new project.
package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // The binary must know the time zones on a host that has no database of them.

	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// Settings is how this process reaches Vikunja and its clients, and the limits it keeps.
type Settings struct {
	URL      string
	Headers  []vikunja.Header // For a proxy in front of Vikunja. The values are secrets.
	Timezone *time.Location
	Timeout  time.Duration // For one request.
	Deadline time.Duration // For one tool call, over all of its requests.
	// PinnedProject limits every tool to one project (id, identifier or title).
	PinnedProject string
	PinnedActor   string
	AdminTools    bool
	ReadOnlyTools bool

	HTTP      bool // Serve over HTTP instead of stdin and stdout.
	Address   string
	AuthToken string
	// AllowedHosts is what a Host header can name besides this machine. A proxy forwards such a name.
	AllowedHosts []string
}

// Environment is os.LookupEnv, or a map in a test.
type Environment func(name string) (value string, set bool)

// Get returns the value of a variable, and "" for one that is not set.
func (e Environment) Get(name string) string {
	value, _ := e(name)
	return value
}

// Load reads the settings.
func Load(environment Environment) (Settings, error) {
	text := func(name, fallback string) string {
		if value := strings.TrimSpace(environment.Get(name)); value != "" {
			return value
		}
		return fallback
	}
	settings := Settings{
		PinnedProject: text("VIKUNJA_MCP_PINNED_PROJECT", ""),
		PinnedActor:   text("VIKUNJA_MCP_PINNED_ACTOR", ""),
		AuthToken:     text("VIKUNJA_MCP_AUTH_TOKEN", ""),
	}
	var err error
	if settings.URL, err = baseURL(text("VIKUNJA_URL", "http://localhost:3456")); err != nil {
		return Settings{}, err
	}
	// Headers that cannot be used stop the start: without them the proxy refuses every request.
	if settings.Headers, err = loadHeaders(environment.Get); err != nil {
		return Settings{}, err
	}
	if settings.Timezone, err = time.LoadLocation(text("VIKUNJA_TZ", "UTC")); err != nil {
		return Settings{}, fmt.Errorf("VIKUNJA_TZ names no known time zone: %w", err)
	}
	if settings.Timeout, err = seconds("VIKUNJA_TIMEOUT", text("VIKUNJA_TIMEOUT", "30")); err != nil {
		return Settings{}, err
	}
	if settings.Deadline, err = seconds("VIKUNJA_DEADLINE", text("VIKUNJA_DEADLINE", "60")); err != nil {
		return Settings{}, err
	}
	if settings.AdminTools, err = flag("VIKUNJA_MCP_ADMIN_TOOLS", text("VIKUNJA_MCP_ADMIN_TOOLS", "false")); err != nil {
		return Settings{}, err
	}
	if settings.ReadOnlyTools, err = flag("VIKUNJA_MCP_READ_ONLY", text("VIKUNJA_MCP_READ_ONLY", "false")); err != nil {
		return Settings{}, err
	}
	if settings.ReadOnlyTools && settings.AdminTools {
		return Settings{}, fmt.Errorf("VIKUNJA_MCP_READ_ONLY and VIKUNJA_MCP_ADMIN_TOOLS cannot both be true")
	}
	switch transport := text("VIKUNJA_MCP_TRANSPORT", "stdio"); strings.ToLower(transport) {
	case "stdio":
	case "http":
		settings.HTTP = true
	default:
		return Settings{}, fmt.Errorf("VIKUNJA_MCP_TRANSPORT must be stdio or http, not %q", transport)
	}
	hosts := text("VIKUNJA_MCP_ALLOWED_HOSTS", "")
	host, port := text("VIKUNJA_MCP_HOST", "127.0.0.1"), text("VIKUNJA_MCP_PORT", "8000")
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return Settings{}, fmt.Errorf("VIKUNJA_MCP_PORT must be a port number, not %q", port)
	}
	// A token file that gives no token stops the start, so the server never runs without the token
	// that somebody configured.
	path, err := tokenFile(besideFile(environment.Get, "VIKUNJA_MCP_AUTH_TOKEN"), "VIKUNJA_MCP_AUTH_TOKEN",
		"VIKUNJA_MCP_AUTH_TOKEN_FILE")
	if err != nil {
		return Settings{}, err
	}
	if path != "" {
		if settings.AuthToken, err = readToken(path); err != nil {
			return Settings{}, fmt.Errorf("VIKUNJA_MCP_AUTH_TOKEN_FILE: %w", err)
		}
	}
	// Anybody can guess the name of a variable, so this text must never open the server.
	if placeholder(settings.AuthToken) {
		if path != "" {
			return Settings{}, fmt.Errorf("VIKUNJA_MCP_AUTH_TOKEN_FILE: the file holds a ${...} placeholder that was not " +
				"filled in: write the token into it")
		}
		return Settings{}, fmt.Errorf("VIKUNJA_MCP_AUTH_TOKEN holds a ${...} placeholder that was not filled in: " +
			"set what it names where the server starts, or remove it")
	}
	// A blank value is a mistake of whoever set it, and must not switch a limit off without a word.
	for _, one := range []struct{ name, value string }{
		{"VIKUNJA_MCP_PINNED_PROJECT", settings.PinnedProject}, {"VIKUNJA_MCP_PINNED_ACTOR", settings.PinnedActor},
		{"VIKUNJA_MCP_AUTH_TOKEN", settings.AuthToken}, {"VIKUNJA_MCP_AUTH_TOKEN_FILE", settings.AuthToken},
		{"VIKUNJA_MCP_CONFIG", text("VIKUNJA_MCP_CONFIG", "")}, {"VIKUNJA_MCP_ALLOWED_HOSTS", hosts},
	} {
		if _, set := environment(one.name); set && one.value == "" {
			return Settings{}, fmt.Errorf("%s is set but blank: give it a value or remove it", one.name)
		}
	}
	if hosts != "" {
		for one := range strings.SplitSeq(hosts, ",") {
			one = strings.TrimSpace(one)
			if !hostName.MatchString(one) {
				return Settings{}, fmt.Errorf("VIKUNJA_MCP_ALLOWED_HOSTS must be host names with commas between them, " +
					"such as mcp.example.com, without a scheme, a port, a path or a wildcard")
			}
			settings.AllowedHosts = append(settings.AllowedHosts, one)
		}
		if settings.HTTP && settings.AuthToken == "" {
			return Settings{}, fmt.Errorf("VIKUNJA_MCP_ALLOWED_HOSTS lets others reach the server through a proxy: " +
				"set VIKUNJA_MCP_AUTH_TOKEN or VIKUNJA_MCP_AUTH_TOKEN_FILE")
		}
	}
	if settings.HTTP && !IsLoopback(host) && settings.AuthToken == "" {
		return Settings{}, fmt.Errorf("VIKUNJA_MCP_HOST is %s, which others can reach: "+
			"set VIKUNJA_MCP_AUTH_TOKEN or VIKUNJA_MCP_AUTH_TOKEN_FILE", host)
	}
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		host = ip.String() // JoinHostPort adds the brackets of an IPv6 address itself.
	}
	settings.Address = net.JoinHostPort(host, port)
	return settings, nil
}

// hostName is a name as a Host header has it, or an IPv4 address.
var hostName = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)

// IsLoopback reports whether an address, with or without a port, names this machine.
func IsLoopback(address string) bool {
	host := withoutPort(address)
	ip, err := netip.ParseAddr(host)
	return strings.EqualFold(host, "localhost") || err == nil && ip.IsLoopback()
}

// ClearTextWarning says that the API token travels in clear text to a host that is not known to be
// this machine, or "". A name without a dot, such as a service in a container network, gets no
// warning.
func (s Settings) ClearTextWarning() string {
	parts, err := url.Parse(s.URL)
	if err != nil || parts.Scheme != "http" || IsLoopback(parts.Hostname()) {
		return ""
	}
	if _, err := netip.ParseAddr(parts.Hostname()); err != nil && !strings.Contains(parts.Hostname(), ".") {
		return ""
	}
	return "VIKUNJA_URL uses http, so the API token travels in clear text to a host that is not known " +
		"to be this machine: use https if others can read that network"
}

// Allows reports whether a Host header names this machine or an allowed host.
func (s Settings) Allows(host string) bool {
	return IsLoopback(host) || slices.ContainsFunc(s.AllowedHosts, func(allowed string) bool {
		return strings.EqualFold(allowed, withoutPort(host))
	})
}

func withoutPort(address string) string {
	if host, _, err := net.SplitHostPort(address); err == nil {
		return host
	}
	return strings.Trim(address, "[]")
}

// apiPath is the end of an address of the API or of Vikunja's own MCP server. Only the end counts:
// a proxy can serve Vikunja below any path, also below /api.
var apiPath = regexp.MustCompile(`(?i)/api/(v1|v2(/mcp)?)/*$`)

func baseURL(value string) (string, error) {
	parts, err := url.Parse(value)
	if err != nil || parts.Scheme != "http" && parts.Scheme != "https" || parts.Hostname() == "" ||
		parts.User != nil || strings.ContainsAny(value, "?#") {
		// The value is not shown: it may hold credentials.
		return "", fmt.Errorf("VIKUNJA_URL must be the address of Vikunja, such as https://vikunja.example.com, " +
			"without credentials, a query or a fragment")
	}
	if apiPath.MatchString(parts.Path) {
		return "", fmt.Errorf("VIKUNJA_URL must be the address of Vikunja without /api/v1, /api/v2 or /api/v2/mcp at its end: " +
			"the server adds the path of the API itself")
	}
	return strings.TrimRight(value, "/"), nil
}

func seconds(name, value string) (time.Duration, error) {
	const limit = 1e6 * time.Second
	duration, err := time.ParseDuration(value)
	if number, plain := strconv.ParseFloat(value, 64); plain == nil {
		duration, err = 0, nil
		if number > 0 && number < limit.Seconds() { // Not so for NaN.
			duration = time.Duration(number * float64(time.Second))
		}
	}
	if err != nil || duration <= 0 || duration >= limit { // Under a nanosecond is zero.
		return 0, fmt.Errorf("%s must be a time above zero, such as 30 (seconds), 30s or 2m, not %q", name, value)
	}
	return duration, nil
}

func flag(name, value string) (bool, error) {
	switch strings.ToLower(value) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("%s must be true or false, not %q", name, value)
}
