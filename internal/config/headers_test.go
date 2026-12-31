package config_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

func TestHeadersForAProxy(t *testing.T) {
	const text = "\n# Cloudflare Access\r\ncf-access-client-id: synthetic-id.access\r\n\n  CF-Access-Client-Secret:synthetic:secret \n"
	want := []vikunja.Header{
		{Name: "Cf-Access-Client-Id", Value: "synthetic-id.access"}, {Name: "Cf-Access-Client-Secret", Value: "synthetic:secret"},
	}
	for name, environment := range map[string]map[string]string{
		"the variable":            {"VIKUNJA_HEADERS": text},
		"the file":                {"VIKUNJA_HEADERS_FILE": holding(t, text)},
		"a byte order mark":       {"VIKUNJA_HEADERS_FILE": holding(t, "\ufeff"+text)},
		"a blank variable":        {"VIKUNJA_HEADERS": " \n", "VIKUNJA_HEADERS_FILE": holding(t, text)},
		"a placeholder beside it": {"VIKUNJA_HEADERS": "${VIKUNJA_HEADERS}", "VIKUNJA_HEADERS_FILE": holding(t, text)},
	} {
		settings, err := config.Load(from(environment))
		if err != nil || !slices.Equal(settings.Headers, want) {
			t.Errorf("%s: got %v and %v", name, settings.Headers, err)
		}
	}
	if settings, err := config.Load(from(map[string]string{"VIKUNJA_HEADERS": " "})); err != nil || settings.Headers != nil {
		t.Errorf("blank: got %v and %v", settings.Headers, err)
	}
}

// Every wrong line holds "synthetic" where the secret can be, so that an error that shows it is seen.
func TestWrongHeadersStopTheStart(t *testing.T) {
	wrong := map[string]string{
		"synthetic-secret":                           "line 2 has no colon",
		"X Synthetic: synthetic":                     "line 2 does not start with a valid header name",
		": synthetic":                                "line 2 does not start with a valid header name",
		"synthetic-secret:":                          "line 2 has a header name without a value",
		"X-Gate: synthetic\x01":                      "line 2 has a value with a character",
		"X-Gate: ${SYNTHETIC:-synthetic}":            "line 2 holds a ${...} placeholder",
		"${SYNTHETIC:-synthetic}":                    "line 2 holds a ${...} placeholder",
		"X-Gate: synthetic\nx-gate: synthetic-other": "line 3 gives a header a second time",
	}
	for _, name := range []string{
		"Authorization", "host", "Accept", "Accept-Encoding", "Content-Type", "content-length", "Content-Encoding", "User-Agent",
		"Connection", "Expect", "Keep-Alive", "TE", "Trailer", "Transfer-Encoding", "Upgrade", "Proxy-Authorization", "proxy-connection",
	} {
		wrong[name+": synthetic"] = "line 2 sets "
	}
	for text, want := range wrong {
		text = "# first\n" + text
		for setting, value := range map[string]string{"VIKUNJA_HEADERS": text, "VIKUNJA_HEADERS_FILE": holding(t, text)} {
			_, err := config.Load(from(map[string]string{setting: value}))
			if err == nil || !strings.HasPrefix(err.Error(), setting+": "+want) || strings.Contains(strings.ToLower(err.Error()), "synthetic") {
				t.Errorf("%q in %s: got %v, want %q", text, setting, err, want)
			}
		}
	}
	for name, one := range faults(t) {
		_, err := config.Load(from(map[string]string{"VIKUNJA_HEADERS_FILE": one.path}))
		if err == nil || !strings.HasPrefix(err.Error(), "VIKUNJA_HEADERS_FILE: ") || !strings.Contains(err.Error(), one.reason) || shows(err, one.path) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	for want, environment := range map[string]map[string]string{
		"keep one of them":              {"VIKUNJA_HEADERS": "X-Gate: synthetic", "VIKUNJA_HEADERS_FILE": holding(t, "X-Gate: synthetic")},
		"VIKUNJA_HEADERS: it holds no ": {"VIKUNJA_HEADERS": "# only a comment"},
	} {
		if _, err := config.Load(from(environment)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}
