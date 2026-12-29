package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

func TestListReadyMatchesListTools(t *testing.T) {
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	policy.Project = "Demo"
	policy.Lanes.Blocking = []string{"Blocked"}

	tasks := []string{
		`{"id":1,"identifier":"DEMO-1","title":"Done task","done":true,"priority":5,"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
		`{"id":2,"identifier":"DEMO-2","title":"In progress","done":false,"priority":4,"buckets":[{"id":2,"title":"Doing","project_view_id":8}]}`,
		`{"id":3,"identifier":"DEMO-3","title":"Blocking lane","done":false,"priority":4,"buckets":[{"id":3,"title":"Blocked","project_view_id":8}]}`,
		`{"id":4,"identifier":"DEMO-4","title":"Waiting task","done":false,"priority":4,"labels":[{"id":3,"title":"needs-answer"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
		`{"id":5,"identifier":"DEMO-5","title":"Open blocker","done":false,"priority":4,"related_tasks":{"blocked":[{"id":9,"index":9,"project_id":3,"done":false}]},"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
		`{"id":6,"identifier":"DEMO-6","title":"Assessment bug","done":false,"priority":5,"labels":[{"id":1,"title":"bug"},{"id":4,"title":"assessment"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
		`{"id":7,"identifier":"DEMO-7","title":"Epic container","done":false,"priority":5,"labels":[{"id":2,"title":"epic"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
		`{"id":8,"identifier":"DEMO-8","title":"Epic bug","done":false,"priority":4,"labels":[{"id":1,"title":"bug"},{"id":2,"title":"epic"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
		`{"id":9,"identifier":"DEMO-9","title":"Ready task","done":false,"priority":2,"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
		`{"id":10,"identifier":"DEMO-10","title":"Ready bug","done":false,"priority":3,"labels":[{"id":1,"title":"bug"}],"buckets":[{"id":1,"title":"To-Do","project_view_id":8}]}`,
	}
	bugs := []string{tasks[5], tasks[7], tasks[9]} // priority 5, 4, 3

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
		case path == "/projects":
			fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case path == "/projects/3":
			fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
		case path == "/projects/3/views":
			fmt.Fprint(w, `{"items":[{"id":8,"title":"Board","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case path == "/labels":
			fmt.Fprint(w, `{"items":[{"id":1,"title":"bug"},{"id":2,"title":"epic"},{"id":3,"title":"needs-answer"},{"id":4,"title":"assessment"}],"page":1,"per_page":50,"total":4,"total_pages":1}`)
		case path == "/projects/3/tasks":
			q := r.URL.Query()
			filter := q.Get("filter")
			rows := tasks[1:] // done = false
			if strings.Contains(filter, "labels in 1") {
				if q.Get("sort_by") != "priority" || q.Get("order_by") != "desc" || q.Get("expand") != "buckets" {
					t.Errorf("unexpected bugs query: %v", q)
				}
				rows = bugs
			} else if q.Get("sort_by") != "due_date" || q.Get("order_by") != "" || q.Get("expand") != "buckets" {
				t.Errorf("unexpected project tasks query: %v", q)
			}
			fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, strings.Join(rows, ","), len(rows))
		case path == "/tasks":
			q := r.URL.Query()
			if q.Get("sort_by") != "due_date" || q.Get("order_by") != "" || q.Get("expand") != "" || q.Get("filter") != "done = false" {
				t.Errorf("unexpected global tasks query: %v", q)
			}
			fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, strings.Join(tasks[1:], ","), len(tasks[1:]))
		default:
			t.Errorf("unexpected GET %s", path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	mcpSession := connectedWithPolicy(t, policy, handler)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	settings, err := config.Load(func(k string) (string, bool) {
		if k == "VIKUNJA_URL" {
			return srv.URL, true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	actors, err := config.NewActors(nil, "", func(k string) string {
		if k == "VIKUNJA_TOKEN" {
			return "synthetic-test-token-value"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	actor, err := actors.Choose("")
	if err != nil {
		t.Fatal(err)
	}
	token, err := actors.Token(actor)
	if err != nil {
		t.Fatal(err)
	}
	client := vikunja.NewClient(srv.URL, settings.Timeout, nil)
	boardSession := &board.Session{
		Call:     client.Call(token),
		Settings: settings,
		Policy:   policy,
		Actors:   actors,
		Actor:    actor,
		Log:      slog.New(slog.DiscardHandler),
	}

	projRef := args.Ref("Demo")

	// Compare tasks mode with vikunja_list_tasks(ready_only=true).
	toolRes, err := mcpSession.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "vikunja_list_tasks",
		Arguments: map[string]any{"project": "Demo", "ready_only": true},
	})
	if err != nil || toolRes.IsError {
		t.Fatalf("vikunja_list_tasks failed: %v %+v", err, toolRes)
	}
	var listTasksOut struct {
		Count int `json:"count"`
		Tasks []struct {
			ID         int64  `json:"id"`
			Identifier string `json:"identifier"`
			Title      string `json:"title"`
			Priority   int    `json:"priority"`
			Lane       string `json:"lane"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(toolRes.Content[0].(*mcp.TextContent).Text), &listTasksOut); err != nil {
		t.Fatal(err)
	}
	readyTasks, err := tools.ListReady(t.Context(), boardSession, tools.ReadyOptions{Project: &projRef})
	if err != nil {
		t.Fatalf("ListReady(tasks) failed: %v", err)
	}
	if !readyTasks.Complete || readyTasks.Truncated || readyTasks.Count != listTasksOut.Count || readyTasks.Count != 2 {
		t.Fatalf("ListReady(tasks)=%+v, listTasks count=%d", readyTasks, listTasksOut.Count)
	}
	if readyTasks.First == nil || readyTasks.First.Identifier != listTasksOut.Tasks[0].Identifier || readyTasks.First.ID != 9 || readyTasks.First.Lane != "To-Do" {
		t.Fatalf("ListReady(tasks).First=%+v, want %+v", readyTasks.First, listTasksOut.Tasks[0])
	}

	// Compare bugs mode with vikunja_list_bugs(ready_only=true).
	bugRes, err := mcpSession.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "vikunja_list_bugs",
		Arguments: map[string]any{"project": "Demo"},
	})
	if err != nil || bugRes.IsError {
		t.Fatalf("vikunja_list_bugs failed: %v %+v", err, bugRes)
	}
	var listBugsOut struct {
		Count int `json:"count"`
		Bugs  []struct {
			ID         int64  `json:"id"`
			Identifier string `json:"identifier"`
			Title      string `json:"title"`
			Lane       string `json:"lane"`
		} `json:"bugs"`
	}
	if err := json.Unmarshal([]byte(bugRes.Content[0].(*mcp.TextContent).Text), &listBugsOut); err != nil {
		t.Fatal(err)
	}
	readyBugs, err := tools.ListReady(t.Context(), boardSession, tools.ReadyOptions{Project: &projRef, BugsOnly: true})
	if err != nil {
		t.Fatalf("ListReady(bugs) failed: %v", err)
	}
	if !readyBugs.Complete || readyBugs.Truncated || readyBugs.Count != listBugsOut.Count || readyBugs.Count != 2 {
		t.Fatalf("ListReady(bugs)=%+v, listBugs count=%d", readyBugs, listBugsOut.Count)
	}
	if readyBugs.First == nil || readyBugs.First.Identifier != listBugsOut.Bugs[0].Identifier || readyBugs.First.ID != 8 || readyBugs.First.Priority != 4 {
		t.Fatalf("ListReady(bugs).First=%+v, want %+v", readyBugs.First, listBugsOut.Bugs[0])
	}

	// With policy.Project set and project omitted, tasks mode matches vikunja_list_tasks(ready_only=true):
	// it scans /tasks across all projects without expanding buckets/checking lanes.
	globalToolRes, err := mcpSession.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "vikunja_list_tasks",
		Arguments: map[string]any{"ready_only": true},
	})
	if err != nil || globalToolRes.IsError {
		t.Fatalf("vikunja_list_tasks(global) failed: %v %+v", err, globalToolRes)
	}
	var globalListOut struct {
		Count int `json:"count"`
		Tasks []struct {
			ID         int64  `json:"id"`
			Identifier string `json:"identifier"`
			Lane       string `json:"lane"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(globalToolRes.Content[0].(*mcp.TextContent).Text), &globalListOut); err != nil {
		t.Fatal(err)
	}
	globalReady, err := tools.ListReady(t.Context(), boardSession, tools.ReadyOptions{})
	if err != nil {
		t.Fatalf("ListReady(global) failed: %v", err)
	}
	if !globalReady.Complete || globalReady.Truncated || globalReady.Count != globalListOut.Count || globalReady.Count != 4 {
		t.Fatalf("ListReady(global)=%+v, listTasks(global) count=%d", globalReady, globalListOut.Count)
	}
	if globalReady.First == nil || globalReady.First.Identifier != globalListOut.Tasks[0].Identifier || globalReady.First.ID != 2 || globalReady.First.Lane != "" {
		t.Fatalf("ListReady(global).First=%+v, want %+v", globalReady.First, globalListOut.Tasks[0])
	}
}
