package tools_test

import (
	"cmp"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A board that is longer than one call reads still gives an answer, and the answer says so.
func TestListBugsSaysThatTheBoardIsLonger(t *testing.T) {
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		page := func(items string, total int) {
			number := cmp.Or(r.URL.Query().Get("page"), "1")
			fmt.Fprintf(w, `{"items":[%s],"page":%s,"per_page":1,"total":%d,"total_pages":%d}`, strings.ReplaceAll(items, "$page", number), number, total, total)
		}
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/labels"):
			page(`{"id":5,"title":"bug"}`, 1)
		case strings.HasSuffix(path, "/views"):
			page(`{"id":8,"title":"Board","view_kind":"kanban"}`, 1)
		case strings.HasSuffix(path, "/tasks"):
			page(`{"id":$page,"identifier":"DEMO-$page","title":"importer: fails","priority":3,"updated":"2020-01-01T00:00:00Z",`+
				`"buckets":[{"id":2,"title":"Doing","project_view_id":8}]}`, 21)
		default:
			page(`{"id":3,"title":"Demo","identifier":"DEMO"}`, 1)
		}
	})
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_list_bugs", Arguments: map[string]any{"project": 3, "limit": 5, "page": 4}})
	if err != nil || result.IsError {
		t.Fatalf("%v: %+v", err, result)
	}
	text := result.Content[0].(*mcp.TextContent).Text
	for _, part := range []string{`"count":5`, `"total":20`, `"truncated":true`, `"by_severity_partial":true`, `"P1":20`, `"stale_in_progress":20`} {
		if !strings.Contains(text, part) {
			t.Errorf("%s is missing in %s", part, text)
		}
	}
}

// The caller repeats a call that failed after its relation.
func TestResolveDoesNotClaimAnOldRelation(t *testing.T) {
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
		case r.Method == "POST":
			if path != "/tasks/7/comments" {
				t.Errorf("the call wrote %s", path)
			}
			w.WriteHeader(http.StatusForbidden)
		case path == "/tasks/8":
			fmt.Fprint(w, `{"id":8,"identifier":"DEMO-2"}`)
		default:
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1","related_tasks":{"duplicateof":[{"id":8}]}}`)
		}
	})
	text := refusal(t, session, "vikunja_resolve_bug",
		map[string]any{"task_id": 7, "resolution": "Same", "resolution_kind": "duplicate", "duplicate_of": 8})
	if strings.Contains(text, "was changed") || strings.Contains(text, "failed_step") {
		t.Errorf("nothing was written, but the error is %s", text)
	}
}

func TestResolveSaysWhatIsWritten(t *testing.T) {
	for _, one := range []struct {
		name, fails string
		parts       []string
	}{
		{"the comment is refused", "POST /tasks/7/comments", []string{"DEMO-1 was changed (duplicateof 8)", `"task_id":7`, `"failed_step":"comment"`}},
		{"the task stays open", "PATCH /tasks/7", []string{"DEMO-1 was changed (duplicateof 8, comment)", `"comment_id":7`, `"failed_step":"done"`}},
	} {
		t.Run(one.name, func(t *testing.T) {
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/api/v2")
				if r.Method+" "+path == one.fails {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				id := 7
				if path == "/tasks/8" {
					id = 8
				}
				fmt.Fprintf(w, `{"id":%d,"identifier":"DEMO-%d"}`, id, id-6)
			})
			text := refusal(t, session, "vikunja_resolve_bug",
				map[string]any{"task_id": 7, "resolution": "Same cause", "resolution_kind": "duplicate", "duplicate_of": 8})
			for _, part := range append(one.parts, `"code":"http_403"`) {
				if !strings.Contains(text, part) {
					t.Errorf("%s is missing in %s", part, text)
				}
			}
		})
	}
}

// The search for duplicates is a hint: when Vikunja is slow or refuses it, the bug is filed all the same.
func TestFilingDoesNotDependOnTheSearch(t *testing.T) {
	for _, one := range []struct {
		name, want string
		tasks      http.HandlerFunc
	}{
		{"slow", `"possible_duplicates":{"status":"unavailable","duplicates_partial":true}`, func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}},
		{"slow on a later page", `"possible_duplicates":{"status":"unavailable","duplicates_partial":true}`, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				<-r.Context().Done()
				return
			}
			fmt.Fprint(w, `{"items":[{"id":7,"identifier":"DEMO-1","title":"importer: fails"}],"page":1,"per_page":1,"total":2,"total_pages":2}`)
		}},
		{"refused", `"possible_duplicates":{"status":"unavailable","duplicates_partial":true}`, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}},
		{"cut short", `"identifier":"DEMO-1","title":"importer: fails","score":`, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			fmt.Fprint(w, `{"items":[{"id":7,"identifier":"DEMO-1","title":"importer: fails"}],"page":1,"per_page":1,"total":2,"total_pages":2}`)
		}},
	} {
		t.Run(one.name, func(t *testing.T) {
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				list := `{"items":[%s],"page":1,"per_page":50,"total":1,"total_pages":1}`
				switch path := r.URL.Path; {
				case r.Method != "GET":
					fmt.Fprint(w, `{"id":9,"identifier":"DEMO-9","title":"importer: fails","labels":[{"id":5,"title":"bug"}]}`)
				case strings.HasSuffix(path, "/labels"):
					fmt.Fprintf(w, list, `{"id":5,"title":"bug"}`)
				case strings.HasSuffix(path, "/views"):
					fmt.Fprintf(w, list, `{"id":8,"title":"Board","view_kind":"kanban"}`)
				case strings.HasSuffix(path, "/buckets"):
					fmt.Fprintf(w, list, `{"id":2,"title":"Backlog","project_view_id":8}`)
				case strings.HasSuffix(path, "/projects/3/tasks"):
					one.tasks(w, r)
				case strings.HasSuffix(path, "/tasks/9"):
					fmt.Fprint(w, `{"id":9,"identifier":"DEMO-9","title":"importer: fails","labels":[{"id":5,"title":"bug"}]}`)
				default:
					fmt.Fprintf(w, list, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
				}
			})
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_file_bug", Arguments: map[string]any{
				"project": 3, "component": "importer", "summary": "fails", "severity": "P2", "evidence": "e", "impact": "i", "fix": "f", "found_while": "w",
			}})
			if err != nil {
				t.Fatal(err)
			}
			text := result.Content[0].(*mcp.TextContent).Text
			if result.IsError || !strings.Contains(text, one.want) || !strings.Contains(text, `"identifier":"DEMO-9"`) {
				t.Errorf("got %s, want %s", text, one.want)
			}
		})
	}
}
