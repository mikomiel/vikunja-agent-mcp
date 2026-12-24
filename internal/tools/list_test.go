package tools_test

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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
		case path == "/projects":
			fmt.Fprintf(w, list, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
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
