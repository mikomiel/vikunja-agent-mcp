package tools_test

import (
	"cmp"
	json "encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

// longRows serves a project with two bugs whose rows are so long that Vikunja's answer with both of them is
// too large to read. So is that with two comments.
func longRows(t *testing.T) *mcp.ClientSession {
	t.Helper()
	tooLarge := strings.Repeat(" ", 5<<20+1)
	return connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		const list = `{"items":[%s],"page":1,"per_page":50,"total":1,"total_pages":1}`
		switch path := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
		case r.Method == "GET" && (path == "/projects/3/tasks" || path == "/tasks/7/comments"):
			page, _ := strconv.Atoi(r.URL.Query().Get("page")) // The client checks the page that it gets.
			if r.URL.Query().Get("per_page") != "1" {
				fmt.Fprint(w, tooLarge)
				return
			}
			fmt.Fprintf(w, `{"items":[{"id":%d,"identifier":"DEMO-%d","title":"importer: fails"}],"page":%d,"per_page":1,"total":2,"total_pages":2}`, page, page, page)
		case path == "/labels":
			fmt.Fprintf(w, list, `{"id":5,"title":"bug"}`)
		case path == "/projects/3/views":
			fmt.Fprintf(w, list, `{"id":8,"view_kind":"kanban"}`)
		case strings.HasSuffix(path, "/buckets/tasks"):
			fmt.Fprint(w, `{"items":[]}`)
		case path == "/projects/3":
			fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
		default:
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-7","title":"importer: fails"}`)
		}
	})
}

func TestTheBugToolsReadLongRows(t *testing.T) {
	session := longRows(t)
	for _, one := range []struct {
		call
		want string
	}{
		{call{"vikunja_list_bugs", map[string]any{"project": 3, "limit": 1}}, `"total":2`},
		{call{"vikunja_find_duplicates", map[string]any{"project": 3, "title": "importer: fails"}}, `"duplicates_partial":false`},
	} {
		t.Run(one.tool, func(t *testing.T) {
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: one.tool, Arguments: one.arguments})
			if err != nil {
				t.Fatal(err)
			}
			if text := result.Content[0].(*mcp.TextContent).Text; result.IsError || !strings.Contains(text, one.want) {
				t.Errorf("got %s, want %s", text, one.want)
			}
		})
	}
}

// These two return the page that the call asks for, so only the caller can make it smaller.
func TestAPageThatIsTooLargeSaysWhatHelps(t *testing.T) {
	session := longRows(t)
	for tool, arguments := range map[string]map[string]any{
		"vikunja_list_tasks":    {"project": 3},
		"vikunja_list_comments": {"task_id": 7},
	} {
		text := refusal(t, session, tool, arguments)
		for _, part := range []string{`"code":"too_large"`, "smaller limit"} {
			if !strings.Contains(text, part) {
				t.Errorf("%s: %s is missing in %s", tool, part, text)
			}
		}
	}
}

type listedCommentsReply struct {
	Count      int    `json:"count"`
	Page       int    `json:"page"`
	PerPage    int    `json:"per_page"`
	Total      int    `json:"total"`
	TotalPages int    `json:"total_pages"`
	Truncated  bool   `json:"truncated"`
	Partial    *bool  `json:"partial"`
	Note       string `json:"note"`
	Comments   []struct {
		ID      int64  `json:"id"`
		Comment string `json:"comment"`
	} `json:"comments"`
}

func callListComments(t *testing.T, session *mcp.ClientSession, args map[string]any) (listedCommentsReply, string) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_list_comments", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	raw := result.Content[0].(*mcp.TextContent).Text
	if result.IsError {
		t.Fatalf("unexpected error: %s", raw)
	}
	var parsed listedCommentsReply
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return parsed, raw
}

func commentIDs(reply listedCommentsReply) []int64 {
	ids := make([]int64, len(reply.Comments))
	for i, c := range reply.Comments {
		ids[i] = c.ID
	}
	return ids
}

type commentRow struct {
	id      int64
	created string
}

func formatComments(rows []commentRow) string {
	parts := make([]string, len(rows))
	for i, row := range rows {
		parts[i] = fmt.Sprintf(`{"id":%d,"comment":"<p>c%d</p>","created":%q}`, row.id, row.id, row.created)
	}
	return strings.Join(parts, ",")
}

func TestListCommentsOrdersImportedCommentsByTime(t *testing.T) {
	// Imported comments keep old creation times with newer ids; created order wins.
	ordered := []commentRow{
		{12, "2026-01-01T10:00:00Z"},
		{11, "2026-02-01T10:00:00Z"},
		{10, "2026-03-01T10:00:00+01:00"},
	}
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v2")
		if path != "/tasks/7/comments" {
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-7","title":"Imported"}`)
			return
		}
		q := r.URL.Query()
		page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
		size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
		rows := slices.Clone(ordered)
		if q.Get("order_by") == "desc" {
			slices.Reverse(rows)
		}
		start := min((page-1)*size, len(rows))
		end := min(start+size, len(rows))
		fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
			formatComments(rows[start:end]), page, size, len(rows), (len(rows)+size-1)/size)
	})

	single, raw := callListComments(t, session, map[string]any{"task_id": 7})
	if got, want := commentIDs(single), []int64{12, 11, 10}; !slices.Equal(got, want) {
		t.Fatalf("single-page ids = %v, want %v (%s)", got, want, raw)
	}
	if single.Partial != nil || single.Note != "" {
		t.Fatalf("expected complete single-page reply, got %s", raw)
	}

	p1, raw1 := callListComments(t, session, map[string]any{"task_id": 7, "limit": 2, "page": 1})
	p2, raw2 := callListComments(t, session, map[string]any{"task_id": 7, "limit": 2, "page": 2})
	if got, want := commentIDs(p1), []int64{12, 11}; !slices.Equal(got, want) {
		t.Fatalf("page 1 ids = %v, want %v (%s)", got, want, raw1)
	}
	if got, want := commentIDs(p2), []int64{10}; !slices.Equal(got, want) {
		t.Fatalf("page 2 ids = %v, want %v (%s)", got, want, raw2)
	}
	if !p1.Truncated || p2.Truncated || p1.Partial != nil || p2.Partial != nil || p1.TotalPages != 2 || p2.TotalPages != 2 {
		t.Fatalf("unexpected paging metadata: p1=%s p2=%s", raw1, raw2)
	}
}

func TestListCommentsRecoversUnstableTiesAcrossPages(t *testing.T) {
	const total = 104
	const stamp = "2026-01-01T10:00:00Z"
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v2")
		if path != "/tasks/7/comments" {
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-7","title":"Tied"}`)
			return
		}
		q := r.URL.Query()
		page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
		size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
		rows := make([]commentRow, total)
		for i := range total {
			rows[i] = commentRow{id: int64(i + 1), created: stamp}
		}
		// Match fake_vikunja's unstable_ties shuffle so ASC 50 | DESC 50 misses rows.
		slices.SortFunc(rows, func(a, b commentRow) int {
			ka := uint32(a.id)*2654435761 ^ uint32(page)*0x9E3779B1 ^ uint32(size)*0x85EBCA77
			kb := uint32(b.id)*2654435761 ^ uint32(page)*0x9E3779B1 ^ uint32(size)*0x85EBCA77
			return cmp.Compare(ka, kb)
		})
		start := min((page-1)*size, len(rows))
		end := min(start+size, len(rows))
		fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
			formatComments(rows[start:end]), page, size, total, (total+size-1)/size)
	})

	var got []int64
	for _, tc := range []struct {
		page      int
		count     int
		truncated bool
	}{
		{1, 50, true},
		{2, 50, true},
		{3, 4, false},
	} {
		reply, raw := callListComments(t, session, map[string]any{"task_id": 7, "limit": 50, "page": tc.page})
		if reply.Count != tc.count || reply.Total != total || reply.TotalPages != 3 || reply.Truncated != tc.truncated {
			t.Fatalf("page %d metadata mismatch: %s", tc.page, raw)
		}
		if reply.Partial != nil || reply.Note != "" {
			t.Fatalf("page %d unexpectedly partial: %s", tc.page, raw)
		}
		got = append(got, commentIDs(reply)...)
	}
	want := make([]int64, total)
	for i := range total {
		want[i] = int64(i + 1)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("combined ids len=%d, want exact 1..%d without gaps or duplicates", len(got), total)
	}
}

func TestListCommentsReportsIncompleteThreads(t *testing.T) {
	const stamp = "2026-01-01T10:00:00Z"

	t.Run("permanently missing rows", func(t *testing.T) {
		const total = 104
		session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			if path != "/tasks/7/comments" {
				fmt.Fprint(w, `{"id":7,"identifier":"DEMO-7","title":"Short"}`)
				return
			}
			q := r.URL.Query()
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			if size == 1 {
				fmt.Fprintf(w, `{"items":[{"id":1,"comment":"<p>c1</p>","created":%q}],"page":1,"per_page":1,"total":%d,"total_pages":%d}`, stamp, total, total)
				return
			}
			rows := make([]commentRow, 0, total)
			for id := int64(1); id <= total; id++ {
				if id == 51 || id == 52 {
					continue
				}
				rows = append(rows, commentRow{id: id, created: stamp})
			}
			if q.Get("order_by") == "desc" {
				slices.Reverse(rows)
			}
			rows = append(rows, rows[0], rows[1])
			start := min((page-1)*size, total)
			end := min(start+size, total)
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				formatComments(rows[start:end]), page, size, total, (total+size-1)/size)
		})
		reply, raw := callListComments(t, session, map[string]any{"task_id": 7, "limit": 50, "page": 1})
		if reply.Partial == nil || !*reply.Partial || reply.Total != total || reply.TotalPages != 3 || !reply.Truncated || reply.Count != 50 || !strings.Contains(reply.Note, "only 102 of 104 comments") {
			t.Fatalf("unexpected reply: %s", raw)
		}
	})

	t.Run("51-comment gap keeps consistent metadata", func(t *testing.T) {
		const total = 51
		session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			if path != "/tasks/7/comments" {
				fmt.Fprint(w, `{"id":7,"identifier":"DEMO-7","title":"Gap51"}`)
				return
			}
			q := r.URL.Query()
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			if size == 1 {
				fmt.Fprintf(w, `{"items":[{"id":1,"comment":"<p>c1</p>","created":%q}],"page":1,"per_page":1,"total":%d,"total_pages":%d}`, stamp, total, total)
				return
			}
			// Omit id=51 on every request and duplicate id=1 to fill total.
			rows := make([]commentRow, 0, total)
			for id := int64(1); id <= 50; id++ {
				rows = append(rows, commentRow{id: id, created: stamp})
			}
			if q.Get("order_by") == "desc" {
				slices.Reverse(rows)
			}
			rows = append(rows, rows[0])
			start := min((page-1)*size, total)
			end := min(start+size, total)
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				formatComments(rows[start:end]), page, size, total, (total+size-1)/size)
		})
		reply, raw := callListComments(t, session, map[string]any{"task_id": 7, "limit": 50, "page": 1})
		if reply.Partial == nil || !*reply.Partial || reply.Count != 50 || reply.Total != 51 || reply.TotalPages != 2 || !reply.Truncated || !strings.Contains(reply.Note, "only 50 of 51 comments") {
			t.Fatalf("unexpected reply: %s", raw)
		}
	})

	t.Run("above 2*MaxRows skips full scan", func(t *testing.T) {
		const total = 2001
		var commentCalls atomic.Int64
		session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			if path != "/tasks/7/comments" {
				fmt.Fprint(w, `{"id":7,"identifier":"DEMO-7","title":"Huge"}`)
				return
			}
			commentCalls.Add(1)
			rows := make([]commentRow, 50)
			for i := range 50 {
				rows[i] = commentRow{id: int64(i + 1), created: stamp}
			}
			fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":%d}`,
				formatComments(rows), total, (total+49)/50)
		})
		reply, raw := callListComments(t, session, map[string]any{"task_id": 7, "limit": 50, "page": 1})
		if commentCalls.Load() != 1 {
			t.Fatalf("expected 1 comment request, got %d", commentCalls.Load())
		}
		if reply.Partial == nil || !*reply.Partial || !strings.Contains(reply.Note, "2001") || !strings.Contains(reply.Note, "2000") {
			t.Fatalf("unexpected reply: %s", raw)
		}
	})

	t.Run("count keeps changing", func(t *testing.T) {
		var calls atomic.Int64
		session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			if path != "/tasks/7/comments" {
				fmt.Fprint(w, `{"id":7,"identifier":"DEMO-7","title":"Churn"}`)
				return
			}
			n := calls.Add(1)
			q := r.URL.Query()
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			// First request serves the requested page coherently; subsequent passes shift total on every call.
			total := 60
			if n > 1 {
				total = 60 + int(n%2)
			}
			rows := make([]commentRow, total)
			for i := range total {
				rows[i] = commentRow{id: int64(i + 1), created: stamp}
			}
			start := min((page-1)*size, len(rows))
			end := min(start+size, len(rows))
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				formatComments(rows[start:end]), page, size, total, (total+size-1)/size)
		})
		reply, raw := callListComments(t, session, map[string]any{"task_id": 7, "limit": 50, "page": 1})
		if reply.Partial == nil || !*reply.Partial || !strings.Contains(reply.Note, "changed while reading") {
			t.Fatalf("unexpected reply: %s", raw)
		}
		if reply.Count != 50 {
			t.Fatalf("expected coherent fallback page of 50 rows, got %s", raw)
		}
	})

	t.Run("out-of-range page under count churn preserves metadata", func(t *testing.T) {
		var calls atomic.Int64
		session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			if path != "/tasks/7/comments" {
				fmt.Fprint(w, `{"id":7,"identifier":"DEMO-7","title":"Churn"}`)
				return
			}
			n := calls.Add(1)
			q := r.URL.Query()
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			total := 60
			if n > 1 {
				total = 60 + int(n%2)
			}
			rows := make([]commentRow, total)
			for i := range total {
				rows[i] = commentRow{id: int64(i + 1), created: stamp}
			}
			start := min((page-1)*size, len(rows))
			end := min(start+size, len(rows))
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				formatComments(rows[start:end]), page, size, total, (total+size-1)/size)
		})
		reply, raw := callListComments(t, session, map[string]any{"task_id": 7, "limit": 50, "page": 3})
		if reply.Partial == nil || !*reply.Partial || reply.Count != 0 || reply.Total != 60 || reply.TotalPages != 2 {
			t.Fatalf("unexpected metadata for out-of-range page under churn: %s", raw)
		}
		if !strings.Contains(reply.Note, "changed while reading") || strings.Contains(reply.Note, "0 of 0") {
			t.Fatalf("unexpected note: %s", raw)
		}
	})

	t.Run("context deadline during retry backoff returns coded timeout", func(t *testing.T) {
		var calls atomic.Int64
		session := logged(t, nil, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			if path != "/tasks/7/comments" {
				fmt.Fprint(w, `{"id":7,"identifier":"DEMO-7","title":"Slow"}`)
				return
			}
			n := calls.Add(1)
			q := r.URL.Query()
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			total := 60
			if n > 1 {
				total = 60 + int(n%2)
			}
			rows := make([]commentRow, total)
			for i := range total {
				rows[i] = commentRow{id: int64(i + 1), created: stamp}
			}
			start := min((page-1)*size, len(rows))
			end := min(start+size, len(rows))
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				formatComments(rows[start:end]), page, size, total, (total+size-1)/size)
		}, func(s *config.Settings) {
			// Expires during try=3's 300ms retry backoff (~300ms..600ms) while client stays live.
			s.Deadline = 450 * time.Millisecond
		})
		raw := refusal(t, session, "vikunja_list_comments", map[string]any{"task_id": 7, "limit": 50, "page": 1})
		if !strings.Contains(raw, `"code":"timeout"`) || !strings.Contains(raw, "the call ended while reading comments") {
			t.Fatalf("expected coded backoff timeout error, got %s", raw)
		}
	})
}

func callToolJSON(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) (map[string]any, string) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	raw := result.Content[0].(*mcp.TextContent).Text
	if result.IsError {
		t.Fatalf("%s returned error: %s", name, raw)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return parsed, raw
}

func TestGetTaskCompact(t *testing.T) {
	longDesc := strings.Repeat("ż", 450)
	longHandoff := strings.Repeat("é", 460)
	const checklistHTML = `<ul data-type="taskList"><li data-type="taskItem" data-checked="true"><p>First</p></li><li data-type="taskItem" data-checked="false"><p>Second</p></li></ul>`
	richTask := fmt.Sprintf(`{
		"id":7,"identifier":"DEMO-12","project_id":3,"title":"importer: handle large rows",
		"done":false,"priority":3,"percent_done":0.5,"repeat_after":86400,
		"due_date":"2026-06-01T12:00:00Z","start_date":"2026-05-01T08:00:00Z",
		"labels":[{"id":5,"title":"bug"},{"id":9,"title":"ready"}],
		"assignees":[{"id":1,"username":"alex","name":"Alex Doe"}],
		"reminders":[{"reminder":"2026-05-31T12:00:00Z"}],
		"buckets":[{"title":"Doing","project_view_id":20}],
		"related_tasks":{"subtask":[{"id":8,"index":13,"project_id":3,"title":"step A","done":true},{"id":9,"index":14,"project_id":3,"title":"step B","done":false}]},
		"updated":"2026-05-10T09:30:00Z",
		"description":%q,
		"comment_count":1,
		"comments":[{"id":21,"comment":%q,"created":"2026-05-10T09:00:00Z","author":{"id":1,"username":"alex","name":"Alex Doe"}}]
	}`, "<p>"+longDesc+"</p>"+checklistHTML, "<h3>Handoff</h3><h3>Next</h3><p>"+longHandoff+"</p>")

	minimalTask := `{
		"id":8,"identifier":"DEMO-13","project_id":3,"title":"plain task",
		"done":false,"priority":0,"percent_done":0,"repeat_after":0,
		"updated":"2026-05-11T10:00:00Z",
		"description":"",
		"comment_count":1,
		"comments":[{"id":22,"comment":"<h3>Handoff</h3><h3>Next</h3><p>done soon</p>","created":"2026-05-11T09:00:00Z","author":{"id":1,"username":"alex"}}]
	}`

	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v2")
		switch path {
		case "/projects/3/views":
			fmt.Fprint(w, `{"items":[{"id":20,"view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case "/tasks/7":
			fmt.Fprint(w, richTask)
		case "/tasks/8":
			fmt.Fprint(w, minimalTask)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	for _, tc := range []struct {
		name    string
		taskID  int
		compact any // nil omits the argument
	}{
		{"rich omitted", 7, nil},
		{"rich false", 7, false},
		{"rich true", 7, true},
		{"minimal true", 8, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{"task_id": tc.taskID}
			if tc.compact != nil {
				args["compact"] = tc.compact
			}
			got, raw := callToolJSON(t, session, "vikunja_get_task", args)
			task := got["task"].(map[string]any)
			comments := got["comments"].(map[string]any)
			handoff := comments["handoff"].(map[string]any)

			if tc.compact == true && tc.taskID == 7 {
				for _, dropped := range []string{"url", "project_id", "percent_done", "repeat_after", "reminders"} {
					if _, exists := task[dropped]; exists {
						t.Errorf("compact task kept %q: %s", dropped, raw)
					}
				}
				if got["updated"] != "2026-05-10T09:30:00Z" {
					t.Errorf("updated missing or changed: %v", got["updated"])
				}
				if got["subtask_progress"] != "1/2" || got["checklist_progress"] != "1/2" || len(got["checklist"].([]any)) != 2 {
					t.Errorf("progress or checklist lost: %s", raw)
				}
				if task["lane"] != "Doing" || task["priority"] != float64(3) {
					t.Errorf("lane/priority mismatch: %s", raw)
				}
				if labels := task["labels"].([]any); len(labels) != 2 || labels[0] != "bug" || labels[1] != "ready" {
					t.Errorf("labels should be titles: %#v", labels)
				}
				if assignees := task["assignees"].([]any); len(assignees) != 1 || assignees[0] != "alex" {
					t.Errorf("assignees should be usernames: %#v", assignees)
				}
				if task["due_date"] == nil || task["start_date"] == nil {
					t.Errorf("dates should be kept: %s", raw)
				}
				desc := task["description"].(string)
				if !utf8.ValidString(desc) || utf8.RuneCountInString(desc) != 400 || task["description_truncated"] != true {
					t.Errorf("description rune count=%d valid=%t truncated=%v", utf8.RuneCountInString(desc), utf8.ValidString(desc), task["description_truncated"])
				}
				hText := handoff["text"].(string)
				if !utf8.ValidString(hText) || utf8.RuneCountInString(hText) != 400 || handoff["truncated"] != true {
					t.Errorf("handoff rune count=%d valid=%t truncated=%v", utf8.RuneCountInString(hText), utf8.ValidString(hText), handoff["truncated"])
				}
				return
			}
			if tc.compact == true && tc.taskID == 8 {
				for _, omitted := range []string{"relations"} {
					if _, exists := got[omitted]; exists {
						t.Errorf("compact empty %q should be omitted: %s", omitted, raw)
					}
				}
				for _, omitted := range []string{"priority", "lane", "labels", "assignees", "due_date", "start_date", "description", "description_truncated", "url", "project_id", "percent_done", "repeat_after", "reminders"} {
					if _, exists := task[omitted]; exists {
						t.Errorf("compact minimal task should omit %q: %s", omitted, raw)
					}
				}
				if got["updated"] != "2026-05-11T10:00:00Z" {
					t.Errorf("updated missing: %s", raw)
				}
				if handoff["truncated"] != false || !strings.Contains(handoff["text"].(string), "done soon") {
					t.Errorf("short handoff altered: %s", raw)
				}
				return
			}
			// Full mode (omitted or false).
			for _, kept := range []string{"url", "project_id", "percent_done", "repeat_after", "reminders"} {
				if _, exists := task[kept]; !exists {
					t.Errorf("full task dropped %q: %s", kept, raw)
				}
			}
			if _, ok := task["description_truncated"]; ok {
				t.Errorf("full task should not have description_truncated: %s", raw)
			}
			if desc := task["description"].(string); utf8.RuneCountInString(desc) <= 450 {
				t.Errorf("full description was truncated: %d runes", utf8.RuneCountInString(desc))
			}
			if hText := handoff["text"].(string); utf8.RuneCountInString(hText) <= 460 || handoff["truncated"] != false {
				t.Errorf("full handoff was truncated: %d runes truncated=%v", utf8.RuneCountInString(hText), handoff["truncated"])
			}
		})
	}

	_, fullRaw := callToolJSON(t, session, "vikunja_get_task", map[string]any{"task_id": 7})
	_, compactRaw := callToolJSON(t, session, "vikunja_get_task", map[string]any{"task_id": 7, "compact": true})
	if len(compactRaw) >= len(fullRaw) {
		t.Errorf("expected compact payload (%d B) to be smaller than full (%d B)", len(compactRaw), len(fullRaw))
	}
	t.Logf("vikunja_get_task bytes: full=%d compact=%d", len(fullRaw), len(compactRaw))

	// Also verify empty relations are still serialized as {} when compact is omitted.
	minimalFull, minimalFullRaw := callToolJSON(t, session, "vikunja_get_task", map[string]any{"task_id": 8})
	if rels, ok := minimalFull["relations"].(map[string]any); !ok || len(rels) != 0 {
		t.Errorf("full minimal task should keep empty relations object: %s", minimalFullRaw)
	}
}

func TestListCommentsCompact(t *testing.T) {
	longBody := strings.Repeat("ż", 450)
	exactBody := strings.Repeat("a", 400)
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v2")
		if path != "/tasks/7/comments" {
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-12","title":"Commented task"}`)
			return
		}
		fmt.Fprintf(w, `{"items":[
			{"id":1,"comment":%q,"created":"2026-05-01T10:00:00Z","updated":"2026-05-01T10:00:00Z","author":{"id":1,"username":"alex","name":"Alex Doe"}},
			{"id":2,"comment":%q,"created":"2026-05-02T10:00:00Z","updated":"2026-05-02T11:00:00Z","author":{"id":2,"username":"sam","name":"sam"}}
		],"page":1,"per_page":50,"total":2,"total_pages":1}`, "<p>"+longBody+"</p>", "<p>"+exactBody+"</p>")
	})

	for _, tc := range []struct {
		name    string
		compact any // nil omits the argument
	}{
		{"omitted", nil},
		{"false", false},
		{"true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{"task_id": 7}
			if tc.compact != nil {
				args["compact"] = tc.compact
			}
			got, raw := callToolJSON(t, session, "vikunja_list_comments", args)
			comments := got["comments"].([]any)
			c1 := comments[0].(map[string]any)
			c2 := comments[1].(map[string]any)
			a1 := c1["author"].(map[string]any)
			a2 := c2["author"].(map[string]any)

			if tc.compact == true {
				if _, exists := got["task"]; exists {
					t.Errorf("compact reply should omit task: %s", raw)
				}
				for _, kept := range []string{"task_id", "count", "page", "per_page", "total", "total_pages", "truncated"} {
					if _, exists := got[kept]; !exists {
						t.Errorf("compact reply dropped %q: %s", kept, raw)
					}
				}
				body1 := c1["comment"].(string)
				if !utf8.ValidString(body1) || utf8.RuneCountInString(body1) != 400 || c1["truncated"] != true {
					t.Errorf("comment 1 rune count=%d valid=%t truncated=%v", utf8.RuneCountInString(body1), utf8.ValidString(body1), c1["truncated"])
				}
				if _, exists := c1["updated"]; exists {
					t.Errorf("comment 1 should omit updated when equal to created: %s", raw)
				}
				if _, exists := a1["name"]; exists || a1["username"] != "alex" || a1["id"] != float64(1) {
					t.Errorf("comment 1 author not compacted: %#v", a1)
				}
				body2 := c2["comment"].(string)
				if utf8.RuneCountInString(body2) != 400 {
					t.Errorf("comment 2 rune count=%d, want 400", utf8.RuneCountInString(body2))
				}
				if _, exists := c2["truncated"]; exists {
					t.Errorf("comment 2 should omit truncated when not cut: %s", raw)
				}
				if c2["updated"] == nil {
					t.Errorf("comment 2 should keep updated when different from created: %s", raw)
				}
				if _, exists := a2["name"]; exists || a2["username"] != "sam" || a2["id"] != float64(2) {
					t.Errorf("comment 2 author not compacted: %#v", a2)
				}
				return
			}
			// Full mode (omitted or false).
			if _, exists := got["task"]; !exists {
				t.Errorf("full reply dropped task: %s", raw)
			}
			if utf8.RuneCountInString(c1["comment"].(string)) != 450 {
				t.Errorf("full comment 1 was truncated")
			}
			if _, exists := c1["truncated"]; exists {
				t.Errorf("full comment 1 should not carry truncated")
			}
			if _, exists := c1["updated"]; exists || c2["updated"] == nil {
				t.Errorf("only an edited comment should state updated: %s", raw)
			}
			if a1["name"] != "Alex Doe" || a2["name"] != "sam" {
				t.Errorf("full author names changed: %#v %#v", a1, a2)
			}
		})
	}

	_, fullRaw := callToolJSON(t, session, "vikunja_list_comments", map[string]any{"task_id": 7})
	_, compactRaw := callToolJSON(t, session, "vikunja_list_comments", map[string]any{"task_id": 7, "compact": true})
	if len(compactRaw) >= len(fullRaw) {
		t.Errorf("expected compact payload (%d B) to be smaller than full (%d B)", len(compactRaw), len(fullRaw))
	}
	t.Logf("vikunja_list_comments bytes: full=%d compact=%d", len(fullRaw), len(compactRaw))
}
