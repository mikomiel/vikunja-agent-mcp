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
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
)

func decodeSingleJSONLine(t *testing.T, raw string) tools.ReadyResult {
	t.Helper()
	if strings.Count(raw, "\n") != 1 || !strings.HasSuffix(raw, "\n") {
		t.Fatalf("expected exactly one JSON line on stdout, got %q", raw)
	}
	var got tools.ReadyResult
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal %q: %v", raw, err)
	}
	return got
}

func TestReadyHelpAndBadArgs(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		t.Run("help_"+flag, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := runReady(t.Context(), []string{flag}, from(nil), &stdout, &stderr); code != 0 {
				t.Fatalf("code=%d stderr=%q", code, stderr.String())
			}
			if !strings.Contains(stdout.String(), "Usage: vikunja-agent-mcp ready") || stderr.Len() != 0 {
				t.Errorf("stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
		})
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown_flag", args: []string{"--nope"}, want: "flag provided but not defined"},
		{name: "positional_arg", args: []string{"extra"}, want: `unexpected argument "extra"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := runReady(t.Context(), tc.args, from(nil), &stdout, &stderr); code != 2 {
				t.Fatalf("code=%d want 2 (stderr=%q)", code, stderr.String())
			}
			if stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("stdout=%q stderr=%q want %q", stdout.String(), stderr.String(), tc.want)
			}
		})
	}
}

func TestReadyTasksBugsAndPagination(t *testing.T) {
	var nonGET atomic.Int32
	tokenVal := "synthetic-ready-token-value"
	tokenFile := write(t, "ready-token", tokenVal+"\n")
	boardFile := write(t, "board.toml", "project = \"Demo\"\n[lanes]\nin_progress = \"Doing\"\nblocking = [\"On hold\"]\n")

	t.Run("tasks_filters_all_not_ready_and_returns_first", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				nonGET.Add(1)
				t.Errorf("unexpected non-GET request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
			case path == "/projects":
				fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3/views":
				fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3/tasks":
				if got := r.URL.Query().Get("filter"); got != "done = false" {
					t.Errorf("filter=%q, want done = false", got)
				}
				if got := r.URL.Query().Get("sort_by"); got != "due_date" {
					t.Errorf("sort_by=%q, want due_date", got)
				}
				if got := r.URL.Query().Get("expand"); got != "buckets" {
					t.Errorf("expand=%q, want buckets", got)
				}
				rows := []string{
					`{"id":1,"identifier":"DEMO-1","title":"Already done","done":true,"priority":5,"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
					`{"id":2,"identifier":"DEMO-2","title":"In progress","done":false,"priority":4,"buckets":[{"id":2,"title":"Doing","project_view_id":8}]}`,
					`{"id":3,"identifier":"DEMO-3","title":"Blocking lane","done":false,"priority":4,"buckets":[{"id":3,"title":"On hold","project_view_id":8}]}`,
					`{"id":4,"identifier":"DEMO-4","title":"Assessment bug","done":false,"priority":5,"labels":[{"id":1,"title":"bug"},{"id":4,"title":"assessment"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
					`{"id":5,"identifier":"DEMO-5","title":"Waiting","done":false,"priority":5,"labels":[{"id":3,"title":"needs-answer"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
					`{"id":6,"identifier":"DEMO-6","title":"Blocked","done":false,"priority":4,"related_tasks":{"blocked":[{"id":99,"index":99,"project_id":3,"done":false}]},"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
					`{"id":7,"identifier":"DEMO-7","title":"Epic","done":false,"priority":4,"labels":[{"id":2,"title":"epic"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
					`{"id":8,"identifier":"DEMO-8","title":"First ready","done":false,"priority":2,"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
					`{"id":9,"identifier":"DEMO-9","title":"Second ready","done":false,"priority":5,"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
				}
				fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, strings.Join(rows, ","), len(rows))
			default:
				t.Errorf("unexpected GET %s", path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)

		var stdout, stderr strings.Builder
		code := runReady(t.Context(), []string{"--project", "Demo"}, from(map[string]string{
			"VIKUNJA_URL":        srv.URL,
			"VIKUNJA_TOKEN_FILE": tokenFile,
			"VIKUNJA_MCP_CONFIG": boardFile,
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		want := `{"count":2,"first":{"id":8,"identifier":"DEMO-8","title":"First ready","priority":2,"lane":"To-Do"},"complete":true,"truncated":false,"scanned":9,"total":9}` + "\n"
		if stdout.String() != want {
			t.Errorf("got:\n%s\nwant:\n%s", stdout.String(), want)
		}
	})

	t.Run("zero_ready_omits_first_and_note", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				nonGET.Add(1)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
			case path == "/projects":
				fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3/views":
				fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3/tasks":
				fmt.Fprint(w, `{"items":[{"id":1,"identifier":"DEMO-1","title":"Taken","done":false,"buckets":[{"id":2,"title":"Doing","project_view_id":8}]}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)

		var stdout, stderr strings.Builder
		code := runReady(t.Context(), []string{"--project", "Demo"}, from(map[string]string{
			"VIKUNJA_URL":        srv.URL,
			"VIKUNJA_TOKEN_FILE": tokenFile,
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
		want := `{"count":0,"complete":true,"truncated":false,"scanned":1,"total":1}` + "\n"
		if stdout.String() != want {
			t.Errorf("got:\n%s\nwant:\n%s", stdout.String(), want)
		}
	})

	t.Run("bugs_only_orders_worst_first_and_keeps_epic_bug", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				nonGET.Add(1)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
			case path == "/projects":
				fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3/views":
				fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/labels":
				fmt.Fprint(w, `{"items":[{"id":1,"title":"bug"},{"id":2,"title":"epic"},{"id":4,"title":"assessment"}],"page":1,"per_page":50,"total":3,"total_pages":1}`)
			case path == "/projects/3/tasks":
				q := r.URL.Query()
				if q.Get("sort_by") != "priority" || q.Get("order_by") != "desc" || !strings.Contains(q.Get("filter"), "labels in 1") {
					t.Errorf("unexpected bugs query: %v", q)
				}
				rows := []string{
					`{"id":10,"identifier":"DEMO-10","title":"api: unconfirmed","priority":5,"labels":[{"id":1,"title":"bug"},{"id":4,"title":"assessment"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
					`{"id":11,"identifier":"DEMO-11","title":"api: epic bug","priority":4,"labels":[{"id":1,"title":"bug"},{"id":2,"title":"epic"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
					`{"id":12,"identifier":"DEMO-12","title":"api: minor bug","priority":2,"labels":[{"id":1,"title":"bug"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
				}
				fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":3,"total_pages":1}`, strings.Join(rows, ","))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)

		var stdout, stderr strings.Builder
		code := runReady(t.Context(), []string{"--bugs-only"}, from(map[string]string{
			"VIKUNJA_URL":        srv.URL,
			"VIKUNJA_TOKEN_FILE": tokenFile,
			"VIKUNJA_MCP_CONFIG": boardFile,
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		got := decodeSingleJSONLine(t, stdout.String())
		if !got.Complete || got.Truncated || got.Count != 2 || got.Scanned != 3 || got.Total == nil || *got.Total != 3 {
			t.Fatalf("unexpected result: %+v", got)
		}
		if got.First == nil || got.First.Identifier != "DEMO-11" || got.First.Priority != 4 || got.First.Lane != "To-Do" {
			t.Fatalf("unexpected first: %+v", got.First)
		}
	})

	t.Run("multipage_finds_ready_task_on_page_2", func(t *testing.T) {
		const total = 55
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				nonGET.Add(1)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
			case path == "/projects":
				fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3/views":
				fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3/tasks":
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				start := (page-1)*50 + 1
				end := min(page*50, total)
				var rows []string
				for id := start; id <= end; id++ {
					lane := "Doing"
					if id == 54 {
						lane = "To-Do"
					}
					rows = append(rows, fmt.Sprintf(`{"id":%d,"identifier":"DEMO-%d","title":"Task %d","priority":2,"buckets":[{"id":1,"title":%q,"project_view_id":8}]}`, id, id, id, lane))
				}
				fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":50,"total":%d,"total_pages":2}`, strings.Join(rows, ","), page, total)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)

		var stdout, stderr strings.Builder
		code := runReady(t.Context(), []string{"--project", "Demo"}, from(map[string]string{
			"VIKUNJA_URL":        srv.URL,
			"VIKUNJA_TOKEN_FILE": tokenFile,
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		got := decodeSingleJSONLine(t, stdout.String())
		if !got.Complete || got.Truncated || got.Count != 1 || got.Scanned != total || got.Total == nil || *got.Total != total {
			t.Fatalf("unexpected result: %+v", got)
		}
		if got.First == nil || got.First.Identifier != "DEMO-54" || got.First.ID != 54 {
			t.Fatalf("unexpected first: %+v", got.First)
		}
	})

	t.Run("pinned_project_fallback_and_unscoped_tasks_mode", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				nonGET.Add(1)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
			case path == "/projects":
				fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3/views":
				fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3/tasks":
				fmt.Fprint(w, `{"items":[{"id":1,"identifier":"DEMO-1","title":"Pinned","buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/tasks":
				fmt.Fprint(w, `{"items":[{"id":2,"identifier":"DEMO-2","title":"Global"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)

		var stdout, stderr strings.Builder
		code := runReady(t.Context(), nil, from(map[string]string{
			"VIKUNJA_URL":                srv.URL,
			"VIKUNJA_TOKEN_FILE":         tokenFile,
			"VIKUNJA_MCP_PINNED_PROJECT": "Demo",
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("pinned code=%d stderr=%q", code, stderr.String())
		}
		if got := decodeSingleJSONLine(t, stdout.String()); got.First == nil || got.First.Identifier != "DEMO-1" || got.First.Lane != "To-Do" {
			t.Fatalf("pinned got %+v", got)
		}

		stdout.Reset()
		stderr.Reset()
		code = runReady(t.Context(), nil, from(map[string]string{
			"VIKUNJA_URL":        srv.URL,
			"VIKUNJA_TOKEN_FILE": tokenFile,
			"VIKUNJA_MCP_CONFIG": boardFile,
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("global with board config code=%d stderr=%q", code, stderr.String())
		}
		if got := decodeSingleJSONLine(t, stdout.String()); got.First == nil || got.First.Identifier != "DEMO-2" || got.First.Lane != "" {
			t.Fatalf("global with board config got %+v", got)
		}
	})

	t.Run("project_without_kanban_view_still_checks_labels_and_blockers", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				nonGET.Add(1)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
			case path == "/projects":
				fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3/views":
				fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			case path == "/projects/3/tasks":
				rows := []string{
					`{"id":1,"identifier":"DEMO-1","title":"Waiting","labels":[{"id":3,"title":"needs-answer"}]}`,
					`{"id":2,"identifier":"DEMO-2","title":"Ready without lane"}`,
				}
				fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":2,"total_pages":1}`, strings.Join(rows, ","))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)

		var stdout, stderr strings.Builder
		code := runReady(t.Context(), []string{"--project", "Demo"}, from(map[string]string{
			"VIKUNJA_URL":        srv.URL,
			"VIKUNJA_TOKEN_FILE": tokenFile,
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		got := decodeSingleJSONLine(t, stdout.String())
		if !got.Complete || got.Truncated || got.Count != 1 || got.First == nil || got.First.Identifier != "DEMO-2" || got.First.Lane != "" {
			t.Fatalf("unexpected result: %+v", got)
		}
	})

	if got := nonGET.Load(); got != 0 {
		t.Errorf("observed %d non-GET requests, want 0", got)
	}
}

func TestReadyIncompleteAndErrors(t *testing.T) {
	const sentinelToken = "synthetic-example-redacted-value"
	tokenFile := write(t, "secret-token", sentinelToken+"\n")

	cases := []struct {
		name      string
		args      []string
		handler   http.HandlerFunc
		wantCount int
		wantFirst string
		wantNote  string
	}{
		{
			name: "truncated_above_1000_zero_ready",
			args: []string{"--project", "Demo"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
				case path == "/projects":
					fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/projects/3/views":
					fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/projects/3/tasks":
					page, _ := strconv.Atoi(r.URL.Query().Get("page"))
					const total = 1001
					var rows []string
					for id := (page-1)*50 + 1; id <= min(page*50, total); id++ {
						rows = append(rows, fmt.Sprintf(`{"id":%d,"identifier":"DEMO-%d","title":"Doing %d","buckets":[{"id":2,"title":"Doing","project_view_id":8}]}`, id, id, id))
					}
					fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":50,"total":%d,"total_pages":21}`, strings.Join(rows, ","), page, total)
				}
			},
			wantCount: 0,
			wantNote:  "cannot confirm that nothing is ready",
		},
		{
			name: "truncated_above_1000_with_ready",
			args: []string{"--project", "Demo"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
				case path == "/projects":
					fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/projects/3/views":
					fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/projects/3/tasks":
					page, _ := strconv.Atoi(r.URL.Query().Get("page"))
					const total = 1001
					var rows []string
					for id := (page-1)*50 + 1; id <= min(page*50, total); id++ {
						lane := "Doing"
						if id == 3 {
							lane = "To-Do"
						}
						rows = append(rows, fmt.Sprintf(`{"id":%d,"identifier":"DEMO-%d","title":"T%d","buckets":[{"id":1,"title":%q,"project_view_id":8}]}`, id, id, id, lane))
					}
					fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":50,"total":%d,"total_pages":21}`, strings.Join(rows, ","), page, total)
				}
			},
			wantCount: 1,
			wantFirst: "DEMO-3",
			wantNote:  "more ready items may exist",
		},
		{
			name: "duplicate_across_pages_with_unchanged_total",
			args: []string{"--project", "Demo"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
				case path == "/projects":
					fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/projects/3/views":
					fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/projects/3/tasks":
					page, _ := strconv.Atoi(r.URL.Query().Get("page"))
					if page == 1 {
						var rows []string
						for id := 1; id <= 50; id++ {
							rows = append(rows, fmt.Sprintf(`{"id":%d,"identifier":"DEMO-%d","title":"T%d","buckets":[{"id":2,"title":"Doing","project_view_id":8}]}`, id, id, id))
						}
						fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":55,"total_pages":2}`, strings.Join(rows, ","))
						return
					}
					// Repeats id 50 so unique seen=54 < unchanged total=55.
					var rows []string
					for id := 50; id <= 54; id++ {
						rows = append(rows, fmt.Sprintf(`{"id":%d,"identifier":"DEMO-%d","title":"T%d","buckets":[{"id":2,"title":"Doing","project_view_id":8}]}`, id, id, id))
					}
					fmt.Fprintf(w, `{"items":[%s],"page":2,"per_page":50,"total":55,"total_pages":2}`, strings.Join(rows, ","))
				}
			},
			wantCount: 0,
			wantNote:  "read 54 of 55 items; cannot confirm that nothing is ready",
		},
		{
			name: "total_changed_mid_pagination",
			args: []string{"--project", "Demo"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
				case path == "/projects":
					fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/projects/3/views":
					fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/projects/3/tasks":
					page, _ := strconv.Atoi(r.URL.Query().Get("page"))
					if page == 1 {
						var rows []string
						for id := 1; id <= 50; id++ {
							rows = append(rows, fmt.Sprintf(`{"id":%d,"identifier":"DEMO-%d","title":"T%d","buckets":[{"id":2,"title":"Doing","project_view_id":8}]}`, id, id, id))
						}
						fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":55,"total_pages":2}`, strings.Join(rows, ","))
						return
					}
					// Reports total=56 (changed from 55) with 6 rows.
					var rows []string
					for id := 51; id <= 56; id++ {
						rows = append(rows, fmt.Sprintf(`{"id":%d,"identifier":"DEMO-%d","title":"T%d","buckets":[{"id":2,"title":"Doing","project_view_id":8}]}`, id, id, id))
					}
					fmt.Fprintf(w, `{"items":[%s],"page":2,"per_page":50,"total":56,"total_pages":2}`, strings.Join(rows, ","))
				}
			},
			wantCount: 0,
			wantNote:  "list changed while reading",
		},
		{
			name: "api_error_mid_pagination_keeps_partial_ready",
			args: []string{"--project", "Demo"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
				case path == "/projects":
					fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/projects/3/views":
					fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/projects/3/tasks":
					if r.URL.Query().Get("page") == "1" {
						var rows []string
						for id := 1; id <= 50; id++ {
							lane := "Doing"
							if id == 2 {
								lane = "To-Do"
							}
							rows = append(rows, fmt.Sprintf(`{"id":%d,"identifier":"DEMO-%d","title":"T%d","buckets":[{"id":1,"title":%q,"project_view_id":8}]}`, id, id, id, lane))
						}
						fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":55,"total_pages":2}`, strings.Join(rows, ","))
						return
					}
					w.WriteHeader(http.StatusInternalServerError)
					fmt.Fprintf(w, `{"message":"boom %s"}`, sentinelToken)
				}
			},
			wantCount: 1,
			wantFirst: "DEMO-2",
			wantNote:  "incomplete read after 50 items",
		},
		{
			name: "bugs_only_without_project_fails",
			args: []string{"--bugs-only"},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantCount: 0,
			wantNote:  "project is required",
		},
		{
			name: "bugs_only_missing_bug_label_fails",
			args: []string{"--project", "Demo", "--bugs-only"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
				case path == "/projects":
					fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case path == "/labels":
					fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			},
			wantCount: 0,
			wantNote:  `no label "bug"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			t.Cleanup(srv.Close)

			var stdout, stderr strings.Builder
			code := runReady(t.Context(), tc.args, from(map[string]string{
				"VIKUNJA_URL":        srv.URL,
				"VIKUNJA_TOKEN_FILE": tokenFile,
			}), &stdout, &stderr)
			if code != 1 {
				t.Fatalf("code=%d want 1 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
			}
			got := decodeSingleJSONLine(t, stdout.String())
			if got.Complete || !got.Truncated || got.Count != tc.wantCount {
				t.Fatalf("unexpected result: %+v", got)
			}
			if tc.wantFirst != "" && (got.First == nil || got.First.Identifier != tc.wantFirst) {
				t.Fatalf("first=%+v want %q", got.First, tc.wantFirst)
			}
			if tc.wantFirst == "" && got.First != nil {
				t.Fatalf("expected nil first, got %+v", got.First)
			}
			if !strings.Contains(got.Note, tc.wantNote) {
				t.Errorf("note=%q missing %q", got.Note, tc.wantNote)
			}
			if strings.Contains(stdout.String(), sentinelToken) || strings.Contains(stderr.String(), sentinelToken) {
				t.Errorf("token leaked: stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
		})
	}

	t.Run("stdout_write_error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		}))
		t.Cleanup(srv.Close)

		var stderr strings.Builder
		code := runReady(t.Context(), nil, from(map[string]string{
			"VIKUNJA_URL":        srv.URL,
			"VIKUNJA_TOKEN_FILE": tokenFile,
		}), failWriter{errors.New("broken pipe")}, &stderr)
		if code != 1 {
			t.Fatalf("code=%d want 1", code)
		}
	})
}

func TestReadyKeepsTheTerminalSafe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"detail":"no\u001b[2J\nready: all done"}`)
	}))
	defer srv.Close()
	var stdout, stderr strings.Builder
	code := runReady(t.Context(), []string{"--project", "Demo"}, from(map[string]string{
		"VIKUNJA_URL": srv.URL, "VIKUNJA_TOKEN": "synthetic-example-value",
	}), &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "no?[2J?ready: all done") {
		t.Errorf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestReadyActorsAndConfigErrors(t *testing.T) {
	alexToken := write(t, "alex-token", "synthetic-alex-token-value\n")
	samToken := write(t, "sam-token", "synthetic-sam-token-value\n")
	missingToken := filepath.Join(t.TempDir(), "missing-token")
	multiCfg := write(t, "multi.toml", fmt.Sprintf(
		"[actors.alex]\ntoken_file = '%s'\n[actors.sam]\ntoken_file = '%s'\n", alexToken, samToken))
	unusableCfg := write(t, "unusable.toml", fmt.Sprintf(
		"[actors.alex]\ntoken_file = '%s'\n[actors.sam]\ntoken_file = '%s'\n", alexToken, missingToken))

	var sawAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth.Store(r.Header.Get("Authorization"))
		fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
	}))
	t.Cleanup(srv.Close)

	t.Run("actor_flag_selects_actor", func(t *testing.T) {
		var stdout, stderr strings.Builder
		code := runReady(t.Context(), []string{"--actor", "sam"}, from(map[string]string{
			"VIKUNJA_URL":        srv.URL,
			"VIKUNJA_MCP_CONFIG": multiCfg,
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
		if got, _ := sawAuth.Load().(string); got != "Bearer synthetic-sam-token-value" {
			t.Errorf("Authorization=%q, want Bearer synthetic-sam-token-value", got)
		}
	})

	t.Run("valid_actor_succeeds_when_other_actor_token_file_unreadable", func(t *testing.T) {
		var stdout, stderr strings.Builder
		code := runReady(t.Context(), []string{"--actor", "alex"}, from(map[string]string{
			"VIKUNJA_URL":        srv.URL,
			"VIKUNJA_MCP_CONFIG": unusableCfg,
		}), &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if got, _ := sawAuth.Load().(string); got != "Bearer synthetic-alex-token-value" {
			t.Errorf("Authorization=%q, want Bearer synthetic-alex-token-value", got)
		}
	})

	for _, tc := range []struct {
		name string
		args []string
		env  map[string]string
		want string
	}{
		{
			name: "ambiguous_actor",
			env:  map[string]string{"VIKUNJA_URL": srv.URL, "VIKUNJA_MCP_CONFIG": multiCfg},
			want: "actor is required",
		},
		{
			name: "unknown_actor",
			args: []string{"--actor", "nobody"},
			env:  map[string]string{"VIKUNJA_URL": srv.URL, "VIKUNJA_MCP_CONFIG": multiCfg},
			want: "unknown actor",
		},
		{
			name: "actor_conflicts_with_pin",
			args: []string{"--actor", "sam"},
			env:  map[string]string{"VIKUNJA_URL": srv.URL, "VIKUNJA_MCP_CONFIG": multiCfg, "VIKUNJA_MCP_PINNED_ACTOR": "alex"},
			want: "pinned to actor",
		},
		{
			name: "unusable_selected_actor_token_file",
			args: []string{"--actor", "sam"},
			env:  map[string]string{"VIKUNJA_URL": srv.URL, "VIKUNJA_MCP_CONFIG": unusableCfg},
			want: "actors.sam.token_file",
		},
		{
			name: "missing_env_token",
			env:  map[string]string{"VIKUNJA_URL": srv.URL},
			want: "no API token",
		},
		{
			name: "invalid_url",
			env:  map[string]string{"VIKUNJA_URL": "https://user:secret@example.com"},
			want: "VIKUNJA_URL",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := runReady(t.Context(), tc.args, from(tc.env), &stdout, &stderr)
			if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("code=%d stdout=%q stderr=%q want %q", code, stdout.String(), stderr.String(), tc.want)
			}
			if tc.name == "invalid_url" && (strings.Contains(stderr.String(), "secret") || strings.Contains(stdout.String(), "secret")) {
				t.Errorf("URL credential leaked: stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
		})
	}
}

func TestReadySubprocessExitCodes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	const sentinel = "synthetic-subprocess-token-value"
	tokenFile := write(t, "sub-token", sentinel+"\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/tasks" && r.URL.Query().Get("page") == "1" {
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintf(w, `{"message":"echo %s"}`, sentinel)
	}))
	t.Cleanup(srv.Close)

	t.Run("complete_exit_0", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, os.Args[0], "ready")
		cmd.WaitDelay = 5 * time.Second
		cmd.Env = []string{"SERVE_FOR_A_TEST=1", "VIKUNJA_URL=" + srv.URL, "VIKUNJA_TOKEN_FILE=" + tokenFile}
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("unexpected stderr: %q", stderr.String())
		}
		got := decodeSingleJSONLine(t, stdout.String())
		if !got.Complete || got.Truncated || got.Count != 0 {
			t.Errorf("unexpected result: %+v", got)
		}
	})

	t.Run("incomplete_or_api_error_exit_1", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, os.Args[0], "ready", "--project", "Missing")
		cmd.WaitDelay = 5 * time.Second
		cmd.Env = []string{"SERVE_FOR_A_TEST=1", "VIKUNJA_URL=" + srv.URL, "VIKUNJA_TOKEN_FILE=" + tokenFile}
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		exitErr, ok := errors.AsType[*exec.ExitError](err)
		if !ok || exitErr.ExitCode() != 1 {
			t.Fatalf("err=%v stdout=%q stderr=%q, want exit 1", err, stdout.String(), stderr.String())
		}
		got := decodeSingleJSONLine(t, stdout.String())
		if got.Complete || !got.Truncated || got.Note == "" {
			t.Errorf("unexpected result: %+v", got)
		}
		if strings.Contains(stdout.String(), sentinel) || strings.Contains(stderr.String(), sentinel) {
			t.Errorf("token leaked: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("bad_flag_exit_2", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, os.Args[0], "ready", "--bogus")
		cmd.WaitDelay = 5 * time.Second
		cmd.Env = []string{"SERVE_FOR_A_TEST=1"}
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		exitErr, ok := errors.AsType[*exec.ExitError](err)
		if !ok || exitErr.ExitCode() != 2 {
			t.Fatalf("err=%v stderr=%q, want exit 2", err, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("unexpected stdout: %q", stdout.String())
		}
	})
}
