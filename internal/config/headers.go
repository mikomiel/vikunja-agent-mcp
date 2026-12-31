package config

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"golang.org/x/net/http/httpguts"

	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// ownedHeaders are those that the server sets itself, and those with which HTTP says how a message is
// sent.
var ownedHeaders = []string{
	"Authorization", "Host", "Accept", "Accept-Encoding", "Content-Type", "Content-Length", "Content-Encoding", "User-Agent",
	"Connection", "Expect", "Keep-Alive", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

// loadHeaders reads the headers for a proxy in front of Vikunja. An error says neither the value nor
// the line, which may be a secret.
func loadHeaders(getenv func(string) string) ([]vikunja.Header, error) {
	setting := "VIKUNJA_HEADERS"
	path, err := tokenFile(besideFile(getenv, setting), setting, "VIKUNJA_HEADERS_FILE")
	if err != nil {
		return nil, err
	}
	text := getenv(setting)
	if path != "" {
		setting = "VIKUNJA_HEADERS_FILE"
		if text, err = readSecret(path, "headers"); err != nil {
			return nil, fmt.Errorf("%s: %w", setting, err)
		}
	} else if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	headers, err := parseHeaders(text)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", setting, err)
	}
	return headers, nil
}

func parseHeaders(text string) ([]vikunja.Header, error) {
	var headers []vikunja.Header
	number := 0
	for line := range strings.SplitSeq(text, "\n") {
		number++
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, found := strings.Cut(line, ":")
		name, value = http.CanonicalHeaderKey(name), strings.TrimSpace(value)
		same := func(one vikunja.Header) bool { return one.Name == name }
		switch {
		case placeholder(line) || placeholder(value):
			return nil, fmt.Errorf("line %d holds a ${...} placeholder that was not filled in: "+
				"what it names is not set where this server is started", number)
		case !found:
			return nil, fmt.Errorf(`line %d has no colon: write one "Name: value" on each line`, number)
		case !httpguts.ValidHeaderFieldName(name):
			return nil, fmt.Errorf("line %d does not start with a valid header name before its colon", number)
		case slices.Contains(ownedHeaders, name) || strings.HasPrefix(name, "Proxy-"):
			return nil, fmt.Errorf("line %d sets %s, which belongs to the server or to HTTP itself: remove it", number, name)
		case value == "":
			return nil, fmt.Errorf("line %d has a header name without a value", number)
		case !httpguts.ValidHeaderFieldValue(value):
			return nil, fmt.Errorf("line %d has a value with a character that a header cannot hold", number)
		case slices.ContainsFunc(headers, same):
			return nil, fmt.Errorf("line %d gives a header a second time: keep one of them", number)
		}
		headers = append(headers, vikunja.Header{Name: name, Value: value})
	}
	if headers == nil {
		return nil, errors.New(`it holds no header: write one "Name: value" on each line`)
	}
	return headers, nil
}
