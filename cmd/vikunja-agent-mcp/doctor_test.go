package main

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
)

const doctorTestWorkflowPerms = `{"permissions":{` +
	`"labels":["create","delete","read_all"],` +
	`"other":["user"],` +
	`"projects":["create","read_all","read_one","tasks_by_index","users_search","views_buckets_tasks","views_buckets_tasks_update"],` +
	`"projects_views":["read_all"],` +
	`"tasks":["create","delete","read_all","read_one","update"],` +
	`"tasks_assignees":["create","delete","update_bulk"],` +
	`"tasks_comments":["create","read_all"],` +
	`"tasks_labels":["create","delete"],` +
	`"tasks_relations":["create","delete"]` +
	`}}`

func newDoctorTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected non-GET request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDoctorHelpAndBadArgs(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		t.Run("help_"+flag, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := runDoctor(t.Context(), []string{flag}, from(nil), &stdout, &stderr); code != 0 {
				t.Fatalf("got code %d stderr=%q", code, stderr.String())
			}
			if !strings.Contains(stdout.String(), "Usage: vikunja-agent-mcp doctor [--actor NAME] [--json]") || stderr.Len() != 0 {
				t.Errorf("stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
		})
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown_flag", args: []string{"--bogus"}, want: "flag provided but not defined"},
		{name: "positional_arg", args: []string{"extra"}, want: `unexpected argument "extra"`},
		{name: "empty_actor", args: []string{"--actor="}, want: "--actor must not be empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := runDoctor(t.Context(), tc.args, from(nil), &stdout, &stderr); code != 2 {
				t.Fatalf("got code %d, want 2 (stderr=%q)", code, stderr.String())
			}
			if stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("stdout=%q stderr=%q, want %q", stdout.String(), stderr.String(), tc.want)
			}
		})
	}

	t.Run("invalid_config_exit_2", func(t *testing.T) {
		var stdout, stderr strings.Builder
		code := runDoctor(t.Context(), nil, from(map[string]string{
			"VIKUNJA_URL": "https://user:pass@vikunja.example.com",
		}), &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "VIKUNJA_URL") {
			t.Errorf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})
}

func TestDoctorHealthyAndActorFiltering(t *testing.T) {
	const (
		tokAlex   = "synthetic-doctor-token-value"
		tokSam    = "synthetic-doctor-second-token"
		userEmail = "bot@example.com"
	)
	cfg := write(t, "actors.toml", "[actors.alex]\ntoken_env = \"TOK_ALEX\"\n[actors.sam]\ntoken_env = \"TOK_SAM\"\n")
	srv := newDoctorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/info":
			fmt.Fprint(w, `{"version":"v2.9.1"}`)
		case "/api/v2/token/test":
			fmt.Fprint(w, doctorTestWorkflowPerms)
		case "/api/v2/user":
			if r.Header.Get("Authorization") == "Bearer "+tokSam {
				fmt.Fprintf(w, `{"id":20,"username":"sam-bot","name":%q,"email":%q,"bot_owner_id":8}`, userEmail, userEmail)
				return
			}
			fmt.Fprintf(w, `{"id":10,"username":"alex-bot","name":%q,"email":%q,"bot_owner_id":7}`, userEmail, userEmail)
		case "/api/v2/projects":
			fmt.Fprint(w, `{"items":[{"id":1,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		default:
			http.NotFound(w, r)
		}
	})
	env := from(map[string]string{
		"VIKUNJA_URL":        srv.URL,
		"VIKUNJA_MCP_CONFIG": cfg,
		"TOK_ALEX":           tokAlex,
		"TOK_SAM":            tokSam,
	})

	t.Run("healthy_text", func(t *testing.T) {
		var stdout, stderr strings.Builder
		code := runDoctor(t.Context(), nil, env, &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		out := stdout.String()
		for _, want := range []string{
			srv.URL, "reachable", "version=v2.9.1", "supported=yes", "mode: standard",
			"actor: alex", "actor: sam", "kind=bot", "optional permissions: projects.create",
			"Demo (id 1, identifier DEMO)", "not checked (read-only):", "status: ok",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("text output missing %q:\n%s", want, out)
			}
		}
		for _, secret := range []string{tokAlex, tokSam, userEmail, "@example.com"} {
			if strings.Contains(out, secret) {
				t.Errorf("text output leaked %q:\n%s", secret, out)
			}
		}
	})

	t.Run("healthy_json_filtered_actor", func(t *testing.T) {
		var stdout, stderr strings.Builder
		code := runDoctor(t.Context(), []string{"--actor", "sam", "--json"}, env, &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
		raw := stdout.String()
		if strings.Count(raw, "\n") != 1 || !strings.HasSuffix(raw, "\n") {
			t.Fatalf("expected single-line JSON, got %q", raw)
		}
		for _, secret := range []string{tokAlex, tokSam, userEmail, "@example.com"} {
			if strings.Contains(raw, secret) {
				t.Errorf("JSON output leaked %q: %s", secret, raw)
			}
		}
		var report tools.DoctorReport
		if err := json.Unmarshal([]byte(raw), &report); err != nil {
			t.Fatalf("unmarshal failed: %v", err)
		}
		if !report.OK || len(report.Actors) != 1 || report.Actors[0].Name != "sam" {
			t.Errorf("unexpected report: %+v", report)
		}
	})

	t.Run("unknown_actor_exit_2", func(t *testing.T) {
		var stdout, stderr strings.Builder
		code := runDoctor(t.Context(), []string{"--actor", "nobody"}, env, &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "unknown actor") {
			t.Errorf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("pinned_actor_without_flag_checks_only_pinned", func(t *testing.T) {
		pinnedEnv := from(map[string]string{
			"VIKUNJA_URL":              srv.URL,
			"VIKUNJA_MCP_CONFIG":       cfg,
			"VIKUNJA_MCP_PINNED_ACTOR": "alex",
			"TOK_ALEX":                 tokAlex,
			"TOK_SAM":                  tokSam,
		})
		var stdout, stderr strings.Builder
		code := runDoctor(t.Context(), []string{"--json"}, pinnedEnv, &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		var report tools.DoctorReport
		if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
			t.Fatalf("unmarshal failed: %v", err)
		}
		if !report.OK || len(report.Actors) != 1 || report.Actors[0].Name != "alex" {
			t.Errorf("unexpected report: %+v", report)
		}
	})

	t.Run("mismatched_pinned_actor_exit_2", func(t *testing.T) {
		pinnedEnv := from(map[string]string{
			"VIKUNJA_URL":              srv.URL,
			"VIKUNJA_MCP_CONFIG":       cfg,
			"VIKUNJA_MCP_PINNED_ACTOR": "alex",
			"TOK_ALEX":                 tokAlex,
			"TOK_SAM":                  tokSam,
		})
		var stdout, stderr strings.Builder
		code := runDoctor(t.Context(), []string{"--actor", "sam"}, pinnedEnv, &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "pinned to actor") {
			t.Errorf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})
}

func TestDoctorProblemsAndRedaction(t *testing.T) {
	const (
		tok       = "synthetic-doctor-token-value"
		userEmail = "alice@example.com"
	)
	srv := newDoctorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/info":
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintf(w, `{"message":"echo %s"}`, tok)
		case "/api/v2/token/test":
			fmt.Fprint(w, `{"permissions":{"other":["user"]}}`)
		case "/api/v2/user":
			fmt.Fprintf(w, `{"id":5,"username":"alice","name":%q,"email":%q}`, userEmail, userEmail)
		case "/api/v2/projects":
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		default:
			http.NotFound(w, r)
		}
	})
	env := from(map[string]string{
		"VIKUNJA_URL":   srv.URL,
		"VIKUNJA_TOKEN": tok,
	})

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "text", args: nil, want: "status: problems found"},
		{name: "json", args: []string{"--json"}, want: `"ok":false`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := runDoctor(t.Context(), tc.args, env, &stdout, &stderr)
			if code != 1 || stderr.Len() != 0 {
				t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr.String(), stdout.String())
			}
			out := stdout.String()
			if !strings.Contains(out, tc.want) || !strings.Contains(out, "[token]") {
				t.Errorf("unexpected output: %s", out)
			}
			for _, secret := range []string{tok, userEmail, "@example.com"} {
				if strings.Contains(out, secret) {
					t.Errorf("output leaked %q: %s", secret, out)
				}
			}
		})
	}

	t.Run("stdout_write_error", func(t *testing.T) {
		var stderr strings.Builder
		code := runDoctor(t.Context(), []string{"--json"}, env, failWriter{errors.New("broken pipe")}, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "write output") {
			t.Errorf("code=%d stderr=%q", code, stderr.String())
		}
	})
}

func TestDoctorTextKeepsTheTerminalSafe(t *testing.T) {
	srv := newDoctorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/info":
			fmt.Fprint(w, `{"version":"2.9.1\u001b[2J"}`)
		case "/api/v2/token/test":
			fmt.Fprint(w, doctorTestWorkflowPerms)
		case "/api/v2/user":
			fmt.Fprint(w, `{"id":1,"username":"alex\u0007\u009b1m"}`)
		case "/api/v2/projects":
			fmt.Fprint(w, `{"items":[{"id":1,"title":"Zażółć\r\nstatus: ok\u2028","identifier":"DE\u202eMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		default:
			http.NotFound(w, r)
		}
	})
	env := from(map[string]string{"VIKUNJA_URL": srv.URL, "VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

	var stdout, stderr strings.Builder
	runDoctor(t.Context(), nil, env, &stdout, &stderr)
	for _, want := range []string{
		"version=2.9.1?[2J", `version "2.9.1`, "username=alex??1m", "- Zażółć??status: ok? (id 1, identifier DE?MO)\n",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("text output misses %q: %q", want, stdout.String())
		}
	}
	if strings.ContainsAny(stdout.String(), "\x1b\a\r\u009b\u2028\u202e") {
		t.Errorf("text output can control a terminal: %q", stdout.String())
	}

	stdout.Reset()
	runDoctor(t.Context(), []string{"--json"}, env, &stdout, &stderr)
	var report tools.DoctorReport
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatal(err)
	}
	if got := report.Actors[0].Projects[0].Title; got != "Zażółć\r\nstatus: ok\u2028" {
		t.Errorf("the JSON output changed the title to %q", got)
	}
}

func TestDoctorSubprocessExitCodes(t *testing.T) {
	srv := newDoctorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/info":
			fmt.Fprint(w, `{"version":"2.9.1"}`)
		case "/api/v2/token/test":
			fmt.Fprint(w, doctorTestWorkflowPerms)
		case "/api/v2/user":
			fmt.Fprint(w, `{"id":1,"username":"alex"}`)
		case "/api/v2/projects":
			fmt.Fprint(w, `{"items":[{"id":1,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		default:
			http.NotFound(w, r)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	t.Run("ok_exit_0", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, os.Args[0], "doctor", "--json")
		cmd.WaitDelay = 5 * time.Second
		cmd.Env = []string{
			"SERVE_FOR_A_TEST=1",
			"VIKUNJA_URL=" + srv.URL,
			"VIKUNJA_TOKEN=synthetic-doctor-token-value",
		}
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("exit err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
		if stderr.Len() != 0 || !strings.Contains(stdout.String(), `"ok":true`) {
			t.Errorf("unexpected output: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("bad_flag_exit_2", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, os.Args[0], "doctor", "--unknown")
		cmd.WaitDelay = 5 * time.Second
		cmd.Env = []string{"SERVE_FOR_A_TEST=1"}
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		exitErr, ok := errors.AsType[*exec.ExitError](err)
		if !ok || exitErr.ExitCode() != 2 || stdout.Len() != 0 {
			t.Fatalf("got err=%v stdout=%q stderr=%q, want exit 2", err, stdout.String(), stderr.String())
		}
	})
}
