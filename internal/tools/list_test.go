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
