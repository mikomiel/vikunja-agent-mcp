package tools_test

import (
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
)

// The whole line of a call. With nothing else in it, no title, description, comment, token or text
// of Vikunja can be in it.
var callLine = regexp.MustCompile(`^time=\S+ level=(\w+) msg=call tool=vikunja_\w+ actor=(?:first|"") ` +
	`code=(\w+) ms=\d+(?: reason=(\w+))?\n$`)

func TestTheLevelOfACallShowsWhoHasToAct(t *testing.T) {
	// Vikunja repeats what it got, so that any text of it that reached the log would be seen.
	refuse := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"detail":"private words %s"}`, r.Header.Get("Authorization"))
		}
	}
	tested := func(status int, reply string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v2/token/test" {
				w.WriteHeader(status)
				fmt.Fprint(w, reply)
				return
			}
			refuse(http.StatusUnauthorized)(w, r)
		}
	}
	list := &mcp.CallToolParams{Name: "vikunja_list_projects"}
	for _, one := range []struct {
		name                string
		call                *mcp.CallToolParams
		vikunja             http.HandlerFunc
		level, code, reason string
	}{
		{"an expired token", list, refuse(401), "ERROR", "http_401", "token_invalid"},
		{"a missing permission", list, tested(200, `{"permissions":{}}`), "ERROR", "http_401", "permission_missing"},
		{"a token that cannot be tested", list, tested(500, ""), "ERROR", "http_401", "unknown"},
		{"no answer", list, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, "WARN", "network", ""},
		{"an error of Vikunja", list, refuse(500), "WARN", "http_500", ""},
		{"a title and a description", &mcp.CallToolParams{Name: "vikunja_create_task", Arguments: map[string]any{
			"title": "private title", "description": "private description", "project": 3,
		}}, refuse(422), "INFO", "http_422", ""},
		{"a comment", &mcp.CallToolParams{Name: "vikunja_comment", Arguments: map[string]any{
			"task_id": 7, "comment": "private comment",
		}}, refuse(422), "INFO", "http_422", ""},
		{"a wrong argument", &mcp.CallToolParams{Name: "vikunja_list_projects", Arguments: map[string]any{
			"private argument": true,
		}}, refuse(500), "INFO", "invalid_argument", ""},
	} {
		t.Run(one.name, func(t *testing.T) {
			lines := make(written, 10)
			actors := map[string]config.Actor{"first": {Username: "alex", TokenEnv: "A"}}
			session := logged(t, actors, slog.NewTextHandler(lines, nil), one.vikunja)
			result, err := session.CallTool(t.Context(), one.call)
			if err != nil {
				t.Fatal(err)
			}
			if !result.IsError || len(lines) != 1 {
				t.Fatalf("the call failed: %t, with %d lines", result.IsError, len(lines))
			}
			line := <-lines
			got := callLine.FindStringSubmatch(line)
			if got == nil || got[1] != one.level || got[2] != one.code || got[3] != one.reason {
				t.Errorf("logged %q, want level=%s code=%s reason=%q and no other field", line, one.level, one.code, one.reason)
			}
			if strings.Contains(line, "private") || strings.Contains(line, "synthetic") {
				t.Errorf("the log shows content: %s", line)
			}
		})
	}
}

func TestEveryCodeHasItsLevel(t *testing.T) {
	for level, codes := range map[slog.Level]string{
		slog.LevelInfo: "ok invalid_argument not_found ambiguous refused conflict out_of_scope http_400 http_403 http_404 http_422",
		slog.LevelWarn: "network timeout http_429 http_500 http_502 http_503 redirect decode incomplete too_large",
		// The last ones are codes that nobody has sorted.
		slog.LevelError: "token configuration http_401 internal unheard_of http_ http_200",
	} {
		for _, code := range strings.Fields(codes) {
			if got := tools.Level(code); got != level {
				t.Errorf("%s is logged as %s, want %s", code, got, level)
			}
		}
	}
}
