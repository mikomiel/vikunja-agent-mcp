package tools_test

import (
	"fmt"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A board that is longer than one call reads still gives an answer, and the answer says so.
func TestListBugsSaysThatTheBoardIsLonger(t *testing.T) {
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		page := func(row string, total int) {
			const size = 50
			number, _ := strconv.Atoi(r.URL.Query().Get("page")) // The client checks the page that it gets.
			var rows []string
			for id := size*(number-1) + 1; id <= min(size*number, total); id++ {
				rows = append(rows, strings.ReplaceAll(row, "$id", strconv.Itoa(id)))
			}
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`, strings.Join(rows, ","), number, size, total, (total+size-1)/size)
		}
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/labels"):
			page(`{"id":5,"title":"bug"}`, 1)
		case strings.HasSuffix(path, "/views"):
			page(`{"id":8,"title":"Board","view_kind":"kanban"}`, 1)
		case strings.HasSuffix(path, "/tasks"):
			page(`{"id":$id,"identifier":"DEMO-$id","title":"importer: fails","priority":3,"updated":"2020-01-01T00:00:00Z",`+
				`"buckets":[{"id":2,"title":"Doing","project_view_id":8}]}`, 1001)
		case strings.HasSuffix(path, "/projects/3"):
			fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
		default:
			page(`{"id":3,"title":"Demo","identifier":"DEMO"}`, 1)
		}
	})
	list := func(arguments map[string]any) string {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_list_bugs", Arguments: arguments})
		if err != nil || result.IsError {
			t.Fatalf("%v: %+v", err, result)
		}
		return result.Content[0].(*mcp.TextContent).Text
	}
	text := list(map[string]any{"project": 3, "limit": 5, "page": 4, "ready_only": false})
	for _, part := range []string{`"count":5`, `"total":1000`, `"truncated":true`, `"by_severity_partial":true`, `"P1":1000`, `"stale_in_progress":1000`} {
		if !strings.Contains(text, part) {
			t.Errorf("%s is missing in %s", part, text)
		}
	}
	// Every bug of this board is in progress, so none is ready. The answer names only some of them.
	text = list(map[string]any{"project": 3})
	for _, part := range []string{`"count":0`, `"total":0`, `"skipped_total":1000`} {
		if !strings.Contains(text, part) {
			t.Errorf("%s is missing in %s", part, text)
		}
	}
	if named := strings.Count(text, `"reason"`) + strings.Count(text, `"blocked_by"`); named != 10 {
		t.Errorf("%d skipped bugs are named, want 10", named)
	}
	// All have the same priority, so the worst are the first ones that Vikunja gives.
	for _, part := range []string{`"identifier":"DEMO-1"`, `"identifier":"DEMO-10"`} {
		if !strings.Contains(text, part) {
			t.Errorf("%s is not named in %s", part, text)
		}
	}
}

// Vikunja puts a copy of every related task into a row. The answer needs none of these texts, and of the
// descriptions only the one that it shows.
func TestListBugsKeepsNoLongTexts(t *testing.T) {
	const mib = 1 << 20
	long := strings.Repeat("x", 2*mib)
	// Made once: under the race detector, quoting it for each row used up the time of the call.
	row := fmt.Sprintf(`"title":"importer: fails","description":%q,"related_tasks":{"parenttask":[{"id":9,"description":%q}]}`, long, long)
	var pages, held atomic.Int64
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		const list = `{"items":[%s],"page":1,"per_page":50,"total":1,"total_pages":1}`
		switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
		case path == "/labels":
			fmt.Fprintf(w, list, `{"id":5,"title":"bug"}`)
		case path == "/projects/3/views":
			fmt.Fprintf(w, list, `{"id":8,"view_kind":"kanban"}`)
		case path == "/projects/3":
			fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
		case r.URL.Query().Get("per_page") != "1":
			fmt.Fprint(w, strings.Repeat(" ", 5*mib+1))
		case pages.Load() == 40: // This must be over long before, and it must not fill the memory of the computer.
			w.WriteHeader(http.StatusInternalServerError)
		default:
			if pages.Add(1) == 20 {
				var memory runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&memory)
				held.Store(int64(memory.HeapAlloc / mib))
			}
			page, _ := strconv.Atoi(r.URL.Query().Get("page")) // The client checks the page that it gets.
			fmt.Fprintf(w, `{"page":%d,"per_page":1,"total":1000,"total_pages":1000,"items":[{"id":%d,%s}]}`, page, page, row)
		}
	})
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_list_bugs", Arguments: map[string]any{
		"project": 3, "limit": 1, "include_description": true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	text := result.Content[0].(*mcp.TextContent).Text
	for _, part := range []string{`"total":25`, `"truncated":true`, `"by_severity_partial":true`, `"description":"xxx`} {
		if !strings.Contains(text, part) {
			t.Errorf("%s is missing in %.300s", part, text)
		}
	}
	if held.Load() > 40 {
		t.Errorf("after 20 rows of 4 MiB the memory holds %d MiB", held.Load())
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
		{"slow on a later page", `"identifier":"DEMO-1","title":"importer: fails","score":`, func(w http.ResponseWriter, r *http.Request) {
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
			t.Parallel() // Two of them wait for the limit of the search.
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
				case strings.HasSuffix(path, "/projects/3"):
					fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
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
			// Not one of these searches has read all bugs.
			if result.IsError || !strings.Contains(text, one.want) || !strings.Contains(text, `"duplicates_partial":true`) ||
				!strings.Contains(text, `"identifier":"DEMO-9"`) {
				t.Errorf("got %s, want %s", text, one.want)
			}
		})
	}
}
