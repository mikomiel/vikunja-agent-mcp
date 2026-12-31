package tools_test

import (
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
)

// The whole line of a call. With nothing else in it, no title, description, comment, token or text
// of Vikunja can be in it.
var callLine = regexp.MustCompile(`^time=\S+ level=(\w+) msg=call tool=vikunja_\w+ actor=(?:first|"") ` +
	`code=(\w+) ms=\d+ requests=(\d+) bytes=(\d+) args=(""|[a-z_,]+)(?: reason=(\w+))?\n$`)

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
	invalid := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"code":11,"message":"private words"}`)
	}
	list := &mcp.CallToolParams{Name: "vikunja_list_projects"}
	for _, one := range []struct {
		name                          string
		call                          *mcp.CallToolParams
		vikunja                       http.HandlerFunc
		level, code, reason, requests string
		args                          string
	}{
		{"an expired token", list, invalid, "ERROR", "http_401", "token_invalid", "2", `""`},
		{"a 401 of a proxy", list, refuse(401), "ERROR", "http_401", "unknown", "2", `""`},
		{"a missing permission", list, tested(200, `{"permissions":{}}`), "ERROR", "http_401", "permission_missing", "2", `""`},
		{"a token that cannot be tested", list, tested(500, ""), "ERROR", "http_401", "unknown", "2", `""`},
		{"no answer", list, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, "WARN", "network", "", "2", `""`},
		{"an error of Vikunja", list, refuse(500), "WARN", "http_500", "", "1", `""`},
		{"a title and a description", &mcp.CallToolParams{Name: "vikunja_create_task", Arguments: map[string]any{
			"title": "private title", "description": "private description", "project": 3,
		}}, refuse(422), "INFO", "http_422", "", "1", "title,project,description"},
		{"a comment", &mcp.CallToolParams{Name: "vikunja_comment", Arguments: map[string]any{
			"task_id": 7, "comment": "private comment",
		}}, refuse(422), "INFO", "http_422", "", "1", "task_id,comment"},
		{"a wrong argument", &mcp.CallToolParams{Name: "vikunja_list_projects", Arguments: map[string]any{
			"private argument": true, "actor": "private actor",
		}}, refuse(500), "INFO", "invalid_argument", "", "0", "actor"},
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
			if got == nil {
				t.Fatalf("logged %q, which has another field or lacks one", line)
			}
			size := fmt.Sprint(len(result.Content[0].(*mcp.TextContent).Text))
			if want := []string{one.level, one.code, one.requests, size, one.args, one.reason}; !slices.Equal(got[1:], want) {
				t.Errorf("logged %q, want %q", got[1:], want)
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
