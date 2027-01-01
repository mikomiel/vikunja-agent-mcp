package main

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type cliCloseTask struct {
	id          int64
	index       int64
	identifier  string
	description string
	done        bool
	comments    []map[string]any
}

type cliCloseServer struct {
	mu          sync.Mutex
	tasks       map[int64]*cliCloseTask
	writes      []string
	nextComment int64
	echoSecret  string
}

func newCLICloseServer(tasks ...*cliCloseTask) *cliCloseServer {
	s := &cliCloseServer{tasks: map[int64]*cliCloseTask{}, nextComment: 1}
	for _, task := range tasks {
		s.tasks[task.id] = task
	}
	return s
}

func (s *cliCloseServer) toAPI(task *cliCloseTask) map[string]any {
	return map[string]any{
		"id":          task.id,
		"index":       task.index,
		"project_id":  3,
		"identifier":  task.identifier,
		"title":       "Task " + task.identifier,
		"description": task.description,
		"done":        task.done,
		"labels":      []map[string]any{},
		"buckets":     []map[string]any{},
	}
}

func (s *cliCloseServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	route := strings.TrimPrefix(r.URL.Path, "/api/v2")
	s.mu.Lock()
	defer s.mu.Unlock()

	if r.Method != http.MethodGet {
		s.writes = append(s.writes, r.Method+" "+route)
	}
	if s.echoSecret != "" && strings.HasPrefix(route, "/tasks/") {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintf(w, `{"detail":"upstream leaked %s"}`, s.echoSecret)
		return
	}

	switch {
	case route == "/projects" && r.Method == http.MethodGet:
		_ = json.MarshalWrite(w, map[string]any{
			"items":       []map[string]any{{"id": 3, "title": "Demo", "identifier": "DEMO"}},
			"page":        1,
			"per_page":    50,
			"total":       1,
			"total_pages": 1,
		})
	case r.Method == http.MethodGet && strings.HasPrefix(route, "/projects/3/tasks/by-index/"):
		idx, _ := strconv.ParseInt(path.Base(route), 10, 64)
		for _, task := range s.tasks {
			if task.index == idx {
				_ = json.MarshalWrite(w, s.toAPI(task))
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	case r.Method == http.MethodGet && strings.HasPrefix(route, "/tasks/") && strings.HasSuffix(route, "/comments"):
		id, _ := strconv.ParseInt(path.Base(path.Dir(route)), 10, 64)
		task, ok := s.tasks[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		items := task.comments
		if items == nil {
			items = []map[string]any{}
		}
		_ = json.MarshalWrite(w, map[string]any{
			"items": items, "page": 1, "per_page": 50, "total": len(items), "total_pages": 1,
		})
	case r.Method == http.MethodPost && strings.HasPrefix(route, "/tasks/") && strings.HasSuffix(route, "/comments"):
		id, _ := strconv.ParseInt(path.Base(path.Dir(route)), 10, 64)
		var payload struct {
			Comment string `json:"comment"`
		}
		_ = json.Unmarshal(body, &payload)
		s.nextComment++
		comment := map[string]any{"id": s.nextComment, "comment": payload.Comment}
		s.tasks[id].comments = append(s.tasks[id].comments, comment)
		_ = json.MarshalWrite(w, comment)
	case r.Method == http.MethodPatch && strings.HasPrefix(route, "/tasks/"):
		id, _ := strconv.ParseInt(path.Base(route), 10, 64)
		var patch struct {
			Done *bool `json:"done"`
		}
		_ = json.Unmarshal(body, &patch)
		if patch.Done != nil {
			s.tasks[id].done = *patch.Done
		}
		_ = json.MarshalWrite(w, s.toAPI(s.tasks[id]))
	case r.Method == http.MethodGet && strings.HasPrefix(route, "/tasks/"):
		id, _ := strconv.ParseInt(path.Base(route), 10, 64)
		task, ok := s.tasks[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.MarshalWrite(w, s.toAPI(task))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestCloseHelpAndExitTwoCases(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		t.Run("help_"+flag, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := runClose(t.Context(), []string{flag}, from(nil), &stdout, &stderr)
			if code != 0 || !strings.Contains(stdout.String(), "Usage: vikunja-agent-mcp close") || stderr.Len() != 0 {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
		})
	}

	oversized := filepath.Join(t.TempDir(), "big-body.md")
	if err := os.WriteFile(oversized, []byte(strings.Repeat("a", maxCloseBodyBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	missingFile := filepath.Join(t.TempDir(), "missing-body.md")
	bodyFile := write(t, "body.md", "Closes DEMO-12\n")
	utf16File := write(t, "utf16.md", "\xff\xfeC\x00l\x00o\x00s\x00e\x00s\x00 \x00D\x00E\x00M\x00O\x00-\x001\x002\x00")
	latinFile := write(t, "latin.md", "Caf\xe9\n\nCloses DEMO-12\n")

	cases := []struct {
		name string
		args []string
		env  map[string]string
		want string
	}{
		{name: "unknown_flag", args: []string{"--nope"}, want: "flag provided but not defined"},
		{name: "positional_arg", args: []string{"--pr", "example/repo#1", "--task", "DEMO-1", "extra"}, want: `unexpected argument "extra"`},
		{name: "missing_pr", args: []string{"--task", "DEMO-1"}, want: "--pr is required"},
		{name: "missing_task_source", args: []string{"--pr", "example/repo#1"}, want: "provide at least one task source"},
		{name: "blank_actor", args: []string{"--pr", "example/repo#1", "--task", "DEMO-1", "--actor", " "}, want: "--actor must not be blank"},
		{name: "blank_task", args: []string{"--pr", "example/repo#1", "--task", " "}, want: "must not be blank"},
		{name: "both_body_sources", args: []string{"--pr", "example/repo#1", "--from-body-env", "PR_BODY", "--from-body-file", bodyFile}, want: "cannot be used together"},
		{name: "unset_body_env", args: []string{"--pr", "example/repo#1", "--from-body-env", "MISSING_BODY"}, want: "close: --from-body-env: MISSING_BODY is not set"},
		{name: "unset_body_env_trimmed", args: []string{"--pr", "example/repo#1", "--from-body-env", " MISSING_BODY "}, want: "close: --from-body-env: MISSING_BODY is not set"},
		{name: "missing_body_file", args: []string{"--pr", "example/repo#1", "--from-body-file", missingFile}, want: "--from-body-file:"},
		{name: "oversized_body_file", args: []string{"--pr", "example/repo#1", "--from-body-file", oversized}, want: "exceeds 256 KiB"},
		{name: "utf16_body_file", args: []string{"--pr", "example/repo#1", "--from-body-file", utf16File}, want: "--from-body-file: the file is not UTF-8 text"},
		{name: "latin_body_file", args: []string{"--pr", "example/repo#1", "--from-body-file", latinFile}, want: "--from-body-file: the file is not UTF-8 text"},
		{name: "read_only_mode", args: []string{"--pr", "example/repo#1", "--task", "DEMO-1"}, env: map[string]string{"VIKUNJA_MCP_READ_ONLY": "true", "VIKUNJA_TOKEN": "ci-demo-token"}, want: "VIKUNJA_MCP_READ_ONLY"},
		{name: "bad_url", args: []string{"--pr", "example/repo#1", "--task", "DEMO-1"}, env: map[string]string{"VIKUNJA_URL": "ftp://bad.example"}, want: "VIKUNJA_URL"},
		{name: "bad_pr_ref", args: []string{"--pr", "not-a-pr", "--task", "DEMO-1"}, env: map[string]string{"VIKUNJA_TOKEN": "ci-demo-token"}, want: "PR_REF_INVALID"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := runClose(t.Context(), tc.args, from(tc.env), &stdout, &stderr)
			if code != 2 {
				t.Fatalf("got code %d, want 2 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("stdout=%q stderr=%q, want substring %q", stdout.String(), stderr.String(), tc.want)
			}
		})
	}
}

func TestCloseSourcesOutputsAndIdempotency(t *testing.T) {
	markedFile := write(t, "marked.md", "\ufeffCloses DEMO-12\n")
	bodyFile := write(t, "pr-body.md", "Summary\n\nCloses DEMO-12\n<!-- Closes DEMO-99 -->\n")

	t.Run("from_body_env_text_and_rerun_idempotency", func(t *testing.T) {
		fake := newCLICloseServer(&cliCloseTask{id: 1, index: 12, identifier: "DEMO-12"})
		srv := httptest.NewServer(fake)
		env := from(map[string]string{
			"VIKUNJA_URL":   srv.URL,
			"VIKUNJA_TOKEN": "ci-demo-token",
			"PR_BODY":       "Fixes DEMO-12\nCloses #7\n",
		})

		var out1, err1 strings.Builder
		code := runClose(t.Context(), []string{"--pr", "example/repo#9", "--from-body-env", "PR_BODY", "--comment", "Merged"}, env, &out1, &err1)
		if code != 0 || err1.Len() != 0 || !strings.Contains(out1.String(), "DEMO-12: closed") {
			srv.Close()
			t.Fatalf("first run: code=%d stdout=%q stderr=%q", code, out1.String(), err1.String())
		}

		var out2, err2 strings.Builder
		code = runClose(t.Context(), []string{"--pr", "example/repo#9", "--from-body-env", "PR_BODY"}, env, &out2, &err2)
		srv.Close()
		if code != 0 || err2.Len() != 0 || !strings.Contains(out2.String(), "DEMO-12: already_closed") {
			t.Fatalf("second run: code=%d stdout=%q stderr=%q", code, out2.String(), err2.String())
		}
		if len(fake.writes) != 2 {
			t.Errorf("expected exactly 2 writes across both runs, got %v", fake.writes)
		}
	})

	t.Run("from_body_file_and_repeatable_task_json", func(t *testing.T) {
		fake := newCLICloseServer(
			&cliCloseTask{id: 1, index: 12, identifier: "DEMO-12"},
			&cliCloseTask{id: 2, index: 13, identifier: "DEMO-13"},
		)
		srv := httptest.NewServer(fake)
		env := from(map[string]string{
			"VIKUNJA_URL":   srv.URL,
			"VIKUNJA_TOKEN": "ci-demo-token",
		})

		var stdout, stderr strings.Builder
		code := runClose(t.Context(), []string{
			"--pr", "example/repo#10",
			"--task", "DEMO-13",
			"--task", "demo-12",
			"--from-body-file", bodyFile,
			"--json",
		}, env, &stdout, &stderr)
		srv.Close()
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if strings.Count(stdout.String(), "\n") != 1 {
			t.Fatalf("expected single-line JSON, got %q", stdout.String())
		}
		var got struct {
			OK    bool   `json:"ok"`
			PR    string `json:"pr"`
			Tasks []struct {
				Ref    string `json:"ref"`
				Status string `json:"status"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal([]byte(stdout.String()), &got); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if !got.OK || got.PR != "example/repo#10" || len(got.Tasks) != 2 {
			t.Fatalf("unexpected JSON report: %+v", got)
		}
		if got.Tasks[0].Ref != "DEMO-13" || got.Tasks[1].Ref != "demo-12" {
			t.Errorf("unexpected task ordering/dedup: %+v", got.Tasks)
		}
	})

	t.Run("body_file_with_byte_order_mark", func(t *testing.T) {
		srv := httptest.NewServer(newCLICloseServer(&cliCloseTask{id: 1, index: 12, identifier: "DEMO-12"}))
		defer srv.Close()
		env := from(map[string]string{"VIKUNJA_URL": srv.URL, "VIKUNJA_TOKEN": "ci-demo-token"})
		var stdout, stderr strings.Builder
		code := runClose(t.Context(), []string{"--pr", "example/repo#10", "--from-body-file", markedFile}, env, &stdout, &stderr)
		if code != 0 || !strings.Contains(stdout.String(), "DEMO-12: closed") {
			t.Errorf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("unset_body_env_exits_two_without_calls", func(t *testing.T) {
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		var stdout, stderr strings.Builder
		code := runClose(t.Context(), []string{"--pr", "example/repo#11", "--from-body-env", "MISSING_BODY", "--json"}, from(map[string]string{
			"VIKUNJA_URL":   srv.URL,
			"VIKUNJA_TOKEN": "ci-demo-token",
		}), &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || stderr.String() != "close: --from-body-env: MISSING_BODY is not set\n" {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if got := hits.Load(); got != 0 {
			t.Errorf("expected 0 HTTP calls for unset env var, got %d", got)
		}
	})

	t.Run("set_empty_body_env_exits_zero_without_calls", func(t *testing.T) {
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		var stdout, stderr strings.Builder
		code := runClose(t.Context(), []string{"--pr", "example/repo#11", "--from-body-env", "EMPTY_BODY", "--json"}, from(map[string]string{
			"VIKUNJA_URL":   srv.URL,
			"VIKUNJA_TOKEN": "ci-demo-token",
			"EMPTY_BODY":    "",
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), `"ok":true`) || !strings.Contains(stdout.String(), `"no closing task references found"`) {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if got := hits.Load(); got != 0 {
			t.Errorf("expected 0 HTTP calls for empty env var, got %d", got)
		}
	})

	t.Run("empty_body_exits_zero_without_calls", func(t *testing.T) {
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		var stdout, stderr strings.Builder
		code := runClose(t.Context(), []string{"--pr", "example/repo#11", "--from-body-env", "EMPTY_BODY", "--json"}, from(map[string]string{
			"VIKUNJA_URL":   srv.URL,
			"VIKUNJA_TOKEN": "ci-demo-token",
			"EMPTY_BODY":    "No closing refs here, just #12 and CVE-2026-1234",
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), `"ok":true`) || !strings.Contains(stdout.String(), `"no closing task references found"`) {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if got := hits.Load(); got != 0 {
			t.Errorf("expected 0 HTTP calls for body with no refs, got %d", got)
		}
	})

	t.Run("checklist_refusal_exits_one", func(t *testing.T) {
		fake := newCLICloseServer(&cliCloseTask{
			id:          1,
			index:       12,
			identifier:  "DEMO-12",
			description: `<ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p>Open item</p></li></ul>`,
		})
		srv := httptest.NewServer(fake)
		cfgPath := write(t, "closing.toml", "[closing]\nrequire_checklist = true\n")
		var stdout, stderr strings.Builder
		code := runClose(t.Context(), []string{"--pr", "example/repo#12", "--task", "DEMO-12"}, from(map[string]string{
			"VIKUNJA_URL":        srv.URL,
			"VIKUNJA_TOKEN":      "ci-demo-token",
			"VIKUNJA_MCP_CONFIG": cfgPath,
		}), &stdout, &stderr)
		srv.Close()
		if code != 1 || !strings.Contains(stdout.String(), "CLOSING_CHECKLIST_OPEN") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if len(fake.writes) != 0 {
			t.Errorf("expected 0 writes on refusal, got %v", fake.writes)
		}
	})

	t.Run("text_of_vikunja_keeps_the_terminal_safe", func(t *testing.T) {
		fake := newCLICloseServer(&cliCloseTask{id: 1, index: 12, identifier: "DEMO-12"})
		fake.echoSecret = `\u001b[2J\nDEMO-12: closed`
		srv := httptest.NewServer(fake)
		defer srv.Close()
		var stdout, stderr strings.Builder
		code := runClose(t.Context(), []string{"--pr", "example/repo#13", "--task", "1"}, from(map[string]string{
			"VIKUNJA_URL":   srv.URL,
			"VIKUNJA_TOKEN": "ci-demo-token",
		}), &stdout, &stderr)
		if code != 1 || !strings.Contains(stdout.String(), "upstream leaked ?[2J?DEMO-12: closed") {
			t.Errorf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("token_never_leaks_stdout_or_stderr", func(t *testing.T) {
		const secret = "ci-demo-redacted-token"
		fake := newCLICloseServer(&cliCloseTask{id: 1, index: 12, identifier: "DEMO-12"})
		fake.echoSecret = secret
		srv := httptest.NewServer(fake)
		var stdout, stderr strings.Builder
		code := runClose(t.Context(), []string{"--pr", "example/repo#13", "--task", "1", "--json"}, from(map[string]string{
			"VIKUNJA_URL":   srv.URL,
			"VIKUNJA_TOKEN": secret,
		}), &stdout, &stderr)
		srv.Close()
		if code != 1 {
			t.Fatalf("got code %d, want 1", code)
		}
		if strings.Contains(stdout.String(), secret) || strings.Contains(stderr.String(), secret) {
			t.Fatalf("token leaked: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "[token]") {
			t.Errorf("expected [token] placeholder in %q", stdout.String())
		}
	})
}

func TestCloseLimitsTheReferencesOfABody(t *testing.T) {
	for _, tc := range []struct{ refs, code int }{{20, 0}, {21, 2}} {
		var lines strings.Builder
		for i := range tc.refs {
			fmt.Fprintf(&lines, "Closes DEMO-%d, demo-%d\n", i+1, i+1)
		}
		file := write(t, "body.md", lines.String())
		for _, source := range [][]string{{"--from-body-file", file}, {"--from-body-env", "PR_BODY"}} {
			var hits atomic.Int64
			fake := newCLICloseServer(&cliCloseTask{id: 1, index: 1, identifier: "DEMO-1"})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				fake.ServeHTTP(w, r)
			}))
			var stdout, stderr strings.Builder
			code := runClose(t.Context(), append([]string{"--pr", "example/repo#14", "--task", "DEMO-99", "--json"}, source...), from(map[string]string{
				"VIKUNJA_URL":   srv.URL,
				"VIKUNJA_TOKEN": "ci-demo-token",
				"PR_BODY":       lines.String(),
			}), &stdout, &stderr)
			srv.Close()
			if code != tc.code {
				t.Errorf("%d references, %s: got code %d, want %d (stdout=%q stderr=%q)", tc.refs, source[0], code, tc.code, stdout.String(), stderr.String())
			}
			if tc.code != 0 && (hits.Load() != 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "names 21 tasks to close, and the limit is 20")) {
				t.Errorf("%s: %d calls, stdout=%q stderr=%q", source[0], hits.Load(), stdout.String(), stderr.String())
			}
		}
	}
}

func TestCloseRefusesABodyThatIsNestedTooDeeply(t *testing.T) {
	var stdout, stderr strings.Builder
	code := runClose(t.Context(), []string{"--pr", "example/repo#14", "--from-body-env", "PR_BODY"}, from(map[string]string{
		"PR_BODY": "Closes DEMO-1\n\n" + strings.Repeat("- ", 101) + "a\n",
	}), &stdout, &stderr)
	if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "nothing changed. Name the tasks with --task") {
		t.Errorf("code %d, stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

// The parser goes on after a limit, so this test needs processes that end. Each body uses time and
// memory, and the speed of the machine decides which limit it reaches first. So the case "time" gets
// a very short time, and the others get a long one.
func TestCloseRefusesABodyThatIsHardToRead(t *testing.T) {
	var tags strings.Builder
	for i := range 400 {
		fmt.Fprintf(&tags, "<b title=%d>", i)
	}
	for name, tc := range map[string]struct{ body, limit, want string }{
		"time":   {strings.Repeat("[a\n", 43000) + strings.Repeat("b]\n", 43000), "200ms", "takes more than 200ms to read"},
		"memory": {tags.String() + strings.Repeat("<p>x", 6000), "25s", "takes more than 256 MiB of memory to read"},
		"links":  {"[a]: /" + strings.Repeat("x", 10000) + "\n\n" + strings.Repeat("[a]", 1000), "25s", "repeats too many links or footnotes"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "close", "--pr", "example/repo#1", "--from-body-file", write(t, "body.md", "Closes DEMO-1\n\n"+tc.body))
			cmd.WaitDelay = 5 * time.Second
			cmd.Env = []string{"SERVE_FOR_A_TEST=1", "CLOSE_BODY_TIME_FOR_A_TEST=" + tc.limit}
			var stdout, stderr strings.Builder
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			exitErr, ok := errors.AsType[*exec.ExitError](err)
			if !ok || exitErr.ExitCode() != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.want+"; nothing changed. Name the tasks with --task") {
				t.Errorf("err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
			}
		})
	}
}

func TestCloseSubprocessExitCode(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, os.Args[0], "close", "--pr", "example/repo#1", "--from-body-env", "PR_BODY")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = []string{
		"SERVE_FOR_A_TEST=1",
		"VIKUNJA_TOKEN=ci-demo-token",
		"PR_BODY=Closes #42",
	}
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("exit err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "no closing task references found") || stderr.Len() != 0 {
		t.Errorf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	bad := exec.CommandContext(ctx, os.Args[0], "close", "--task", "DEMO-1")
	bad.WaitDelay = 5 * time.Second
	bad.Env = []string{"SERVE_FOR_A_TEST=1"}
	stdout.Reset()
	stderr.Reset()
	bad.Stdout = &stdout
	bad.Stderr = &stderr
	err := bad.Run()
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("got err=%v stderr=%q, want exit code 2", err, stderr.String())
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "--pr is required") {
		t.Errorf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}
