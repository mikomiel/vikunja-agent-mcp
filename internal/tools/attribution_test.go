package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type attributionBoard struct {
	mu          sync.Mutex
	tasks       map[int]map[string]any
	comments    map[int][]map[string]any
	nextTask    int
	nextComment int
}

func newAttributionBoard() *attributionBoard {
	return &attributionBoard{
		tasks:       map[int]map[string]any{},
		comments:    map[int][]map[string]any{},
		nextTask:    10,
		nextComment: 100,
	}
}

func (b *attributionBoard) seedTask(id int, title, description string, labels ...map[string]any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if labels == nil {
		labels = []map[string]any{}
	}
	b.tasks[id] = map[string]any{
		"id":          id,
		"project_id":  3,
		"identifier":  fmt.Sprintf("DEMO-%d", id),
		"title":       title,
		"description": description,
		"done":        false,
		"labels":      labels,
		"assignees":   []map[string]any{},
		"buckets":     []map[string]any{{"id": 1, "title": "To-Do", "project_view_id": 9}},
	}
}

func (b *attributionBoard) taskDesc(id int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	desc, _ := b.tasks[id]["description"].(string)
	return desc
}

func (b *attributionBoard) taskComments(id int) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.comments[id]))
	for _, c := range b.comments[id] {
		text, _ := c["comment"].(string)
		out = append(out, text)
	}
	return out
}

func writeJSON(w http.ResponseWriter, raw []byte, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(raw)
}

func (b *attributionBoard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	route := strings.TrimPrefix(r.URL.Path, "/api/v2")
	switch {
	case route == "/user":
		fmt.Fprint(w, `{"id":9,"username":"shared-bot"}`)
	case route == "/projects":
		fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
	case route == "/projects/3":
		fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
	case route == "/projects/3/users/search":
		fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"},{"id":2,"username":"sam"},{"id":9,"username":"shared-bot"}],"page":1,"per_page":50,"total":3,"total_pages":1}`)
	case route == "/projects/3/views":
		fmt.Fprint(w, `{"items":[{"id":9,"view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
	case route == "/projects/3/views/9/buckets/tasks":
		fmt.Fprint(w, `{"items":[{"id":1,"title":"To-Do","project_view_id":9},{"id":2,"title":"Doing","project_view_id":9}]}`)
	case route == "/labels":
		fmt.Fprint(w, `{"items":[{"id":5,"title":"bug"},{"id":6,"title":"needs-answer"}],"page":1,"per_page":50,"total":2,"total_pages":1}`)
	case route == "/projects/3/tasks" && r.Method == "GET":
		b.mu.Lock()
		items := make([]map[string]any, 0, len(b.tasks))
		for _, task := range b.tasks {
			items = append(items, task)
		}
		raw, err := json.Marshal(map[string]any{"items": items, "page": 1, "per_page": 50, "total": len(items), "total_pages": 1})
		b.mu.Unlock()
		writeJSON(w, raw, err)
	case route == "/projects/3/tasks" && r.Method == "POST":
		var body map[string]any
		_ = json.UnmarshalRead(r.Body, &body)
		b.mu.Lock()
		id := b.nextTask
		b.nextTask++
		body["id"] = id
		body["project_id"] = 3
		body["identifier"] = fmt.Sprintf("DEMO-%d", id)
		body["done"] = false
		if _, ok := body["description"]; !ok {
			body["description"] = ""
		}
		body["labels"] = []map[string]any{}
		body["assignees"] = []map[string]any{}
		body["buckets"] = []map[string]any{{"id": 1, "title": "To-Do", "project_view_id": 9}}
		b.tasks[id] = body
		raw, err := json.Marshal(body)
		b.mu.Unlock()
		writeJSON(w, raw, err)
	case strings.HasPrefix(route, "/tasks/") && strings.HasSuffix(route, "/comments") && r.Method == "POST":
		id, _ := strconv.Atoi(path.Base(path.Dir(route)))
		var body map[string]any
		_ = json.UnmarshalRead(r.Body, &body)
		b.mu.Lock()
		cid := b.nextComment
		b.nextComment++
		entry := map[string]any{
			"id":      cid,
			"comment": body["comment"],
			"author":  map[string]any{"id": 9, "username": "shared-bot"},
			"created": "2026-01-02T03:04:05Z",
			"updated": "2026-01-02T03:04:05Z",
		}
		b.comments[id] = append(b.comments[id], entry)
		raw, err := json.Marshal(entry)
		b.mu.Unlock()
		writeJSON(w, raw, err)
	case strings.HasPrefix(route, "/tasks/") && strings.HasSuffix(route, "/comments") && r.Method == "GET":
		id, _ := strconv.Atoi(path.Base(path.Dir(route)))
		b.mu.Lock()
		items := slices.Clone(b.comments[id])
		raw, err := json.Marshal(map[string]any{"items": items, "page": 1, "per_page": 50, "total": len(items), "total_pages": 1})
		b.mu.Unlock()
		writeJSON(w, raw, err)
	case strings.HasPrefix(route, "/tasks/") && strings.HasSuffix(route, "/labels") && r.Method == "POST":
		id, _ := strconv.Atoi(path.Base(path.Dir(route)))
		var body struct {
			LabelID int `json:"label_id"`
		}
		_ = json.UnmarshalRead(r.Body, &body)
		titles := map[int]string{5: "bug", 6: "needs-answer"}
		b.mu.Lock()
		labels, _ := b.tasks[id]["labels"].([]map[string]any)
		labels = append(labels, map[string]any{"id": body.LabelID, "title": titles[body.LabelID]})
		b.tasks[id]["labels"] = labels
		b.mu.Unlock()
		fmt.Fprint(w, `{}`)
	case strings.HasPrefix(route, "/tasks/") && strings.HasSuffix(route, "/assignees") && r.Method == "POST":
		id, _ := strconv.Atoi(path.Base(path.Dir(route)))
		b.mu.Lock()
		b.tasks[id]["assignees"] = []map[string]any{{"id": 9, "username": "shared-bot"}}
		b.mu.Unlock()
		fmt.Fprint(w, `{}`)
	case strings.HasPrefix(route, "/tasks/") && strings.Contains(route, "/assignees/") && r.Method == "DELETE":
		id, _ := strconv.Atoi(path.Base(path.Dir(path.Dir(route))))
		b.mu.Lock()
		b.tasks[id]["assignees"] = []map[string]any{}
		b.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case strings.Contains(route, "/buckets/") && r.Method == "PUT":
		var body struct {
			TaskID   int `json:"task_id"`
			BucketID int `json:"bucket_id"`
		}
		_ = json.UnmarshalRead(r.Body, &body)
		titles := map[int]string{1: "To-Do", 2: "Doing"}
		b.mu.Lock()
		b.tasks[body.TaskID]["buckets"] = []map[string]any{{"id": body.BucketID, "title": titles[body.BucketID], "project_view_id": 9}}
		b.mu.Unlock()
		fmt.Fprint(w, `{}`)
	case strings.HasPrefix(route, "/tasks/") && r.Method == "PATCH":
		id, _ := strconv.Atoi(path.Base(route))
		var body map[string]any
		_ = json.UnmarshalRead(r.Body, &body)
		b.mu.Lock()
		for k, v := range body {
			b.tasks[id][k] = v
		}
		raw, err := json.Marshal(b.tasks[id])
		b.mu.Unlock()
		writeJSON(w, raw, err)
	case strings.HasPrefix(route, "/tasks/") && r.Method == "GET":
		id, _ := strconv.Atoi(path.Base(route))
		b.mu.Lock()
		task := b.tasks[id]
		comments := slices.Clone(b.comments[id])
		resp := map[string]any{}
		for k, v := range task {
			resp[k] = v
		}
		resp["comments"] = comments
		resp["comment_count"] = len(comments)
		raw, err := json.Marshal(resp)
		b.mu.Unlock()
		writeJSON(w, raw, err)
	default:
		http.NotFound(w, r)
	}
}

func connectAttributionServer(t *testing.T, enabled bool, board *attributionBoard) *mcp.ClientSession {
	t.Helper()
	upstream := httptest.NewServer(board)
	t.Cleanup(upstream.Close)
	table := map[string]config.Actor{
		"alex": {Username: "shared-bot", TokenEnv: "SHARED_TOKEN"},
		"sam":  {Username: "shared-bot", TokenEnv: "SHARED_TOKEN"},
	}
	actors, err := config.NewActors(table, "", func(name string) string {
		if name == "SHARED_TOKEN" {
			return "ci-demo-token"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	policy.Attribution.Enabled = enabled
	settings := config.Settings{URL: upstream.URL, Timezone: time.UTC, Timeout: 20 * time.Second, Deadline: 20 * time.Second}
	server, err := tools.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, tools.Backend{
		Settings: settings,
		Policy:   policy,
		Actors:   actors,
		Client:   vikunja.NewClient(upstream.URL, settings.Timeout, nil),
		Log:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	here, there := mcp.NewInMemoryTransports()
	if _, err := server.Connect(t.Context(), there, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), here, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	return session
}

func callOK(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s failed: %v", name, err)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("%s marshal failed: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("%s returned error: %s", name, raw)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s unmarshal failed: %v", name, err)
	}
	return out
}

func TestActorAttributionDisabledByDefault(t *testing.T) {
	board := newAttributionBoard()
	board.seedTask(1, "Existing", "<p>Old body</p>")
	session := connectAttributionServer(t, false, board)

	callOK(t, session, "vikunja_create_task", map[string]any{"actor": "alex", "project": 3, "title": "New", "description": "Body"})
	callOK(t, session, "vikunja_update_task", map[string]any{"actor": "sam", "task_id": 1, "description": "Edited"})
	callOK(t, session, "vikunja_comment", map[string]any{"actor": "alex", "task_id": 1, "comment": "Hello"})

	if got := board.taskDesc(10); got != "<p>Body</p>" {
		t.Errorf("created desc = %q", got)
	}
	if got := board.taskDesc(1); got != "<p>Edited</p>" {
		t.Errorf("updated desc = %q", got)
	}
	if got := board.taskComments(1); !slices.Equal(got, []string{"<p>Hello</p>"}) {
		t.Errorf("comments = %q", got)
	}
}

func TestActorAttributionDescriptionsAndIdempotency(t *testing.T) {
	board := newAttributionBoard()
	board.seedTask(1, "Unattributed", "<p>Legacy body</p>")
	session := connectAttributionServer(t, true, board)

	// New task with description uses actor key ("alex"), not shared Vikunja username ("shared-bot").
	callOK(t, session, "vikunja_create_task", map[string]any{"actor": "alex", "project": 3, "title": "With desc", "description": "First plan"})
	if got := board.taskDesc(10); got != "<p>First plan</p><p>Actor: alex</p>" {
		t.Fatalf("create with desc = %q", got)
	}

	// New task with checklist only gets attribution after the checklist, and check_item keeps it untouched.
	callOK(t, session, "vikunja_create_task", map[string]any{"actor": "alex", "project": 3, "title": "Checklist only", "checklist": []string{"Step one"}})
	wantChecklist := `<ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p>Step one</p></li></ul><p>Actor: alex</p>`
	if got := board.taskDesc(11); got != wantChecklist {
		t.Fatalf("create checklist only = %q, want %q", got, wantChecklist)
	}
	callOK(t, session, "vikunja_check_item", map[string]any{"actor": "sam", "task_id": 11, "item": 0})
	if got := board.taskDesc(11); !strings.HasSuffix(got, "<p>Actor: alex</p>") || strings.Count(got, "Actor: ") != 1 {
		t.Fatalf("after check_item = %q", got)
	}

	// New task without description or checklist stays empty.
	callOK(t, session, "vikunja_create_task", map[string]any{"actor": "alex", "project": 3, "title": "Bare"})
	if got := board.taskDesc(12); got != "" {
		t.Fatalf("bare task desc = %q, want empty", got)
	}

	// File bug gets attribution on its structured description.
	callOK(t, session, "vikunja_file_bug", map[string]any{
		"actor": "alex", "project": 3, "component": "parser", "summary": "skips last line",
		"severity": "P2", "found_while": "testing", "evidence": "last row gone", "impact": "data loss", "fix": "flush buffer",
	})
	if got := board.taskDesc(13); !strings.HasSuffix(got, "<p>Actor: alex</p>") || strings.Count(got, "Actor: ") != 1 {
		t.Fatalf("filed bug desc = %q", got)
	}

	// Editing an unattributed task adds the editing actor once.
	callOK(t, session, "vikunja_update_task", map[string]any{"actor": "alex", "task_id": 1, "description": "Now owned"})
	if got := board.taskDesc(1); got != "<p>Now owned</p><p>Actor: alex</p>" {
		t.Fatalf("first edit of unattributed = %q", got)
	}

	// Same actor re-editing with the footer kept does not duplicate it.
	callOK(t, session, "vikunja_update_task", map[string]any{"actor": "alex", "task_id": 1, "description": "Second edit\n\nActor: alex"})
	if got := board.taskDesc(1); got != "<p>Second edit</p><p>Actor: alex</p>" {
		t.Fatalf("same-actor edit keeping footer = %q", got)
	}

	// Different actor re-editing with the footer kept leaves the original line alone.
	callOK(t, session, "vikunja_update_task", map[string]any{"actor": "sam", "task_id": 1, "description": "Third edit\n\nActor: alex"})
	if got := board.taskDesc(1); got != "<p>Third edit</p><p>Actor: alex</p>" {
		t.Fatalf("other-actor edit keeping footer = %q", got)
	}

	// Different actor re-editing without the footer preserves the earlier actor once.
	callOK(t, session, "vikunja_update_task", map[string]any{"actor": "sam", "task_id": 1, "description": "Fourth edit"})
	if got := board.taskDesc(1); got != "<p>Fourth edit</p><p>Actor: alex</p>" {
		t.Fatalf("other-actor edit dropping footer = %q", got)
	}

	// Clearing the description leaves no orphan attribution line.
	callOK(t, session, "vikunja_update_task", map[string]any{"actor": "sam", "task_id": 1, "description": ""})
	if got := board.taskDesc(1); got != "" {
		t.Fatalf("cleared desc = %q, want empty", got)
	}
}

func TestActorAttributionCommentsAndProtocols(t *testing.T) {
	board := newAttributionBoard()
	board.seedTask(1, "Work", "<p>Body</p>")
	board.seedTask(2, "Bug", "<p>Body</p>", map[string]any{"id": 5, "title": "bug"})
	session := connectAttributionServer(t, true, board)

	// Ordinary comment.
	callOK(t, session, "vikunja_comment", map[string]any{"actor": "alex", "task_id": 1, "comment": "Investigating"})

	// Handoff comment remains detectable via vikunja_get_task comments.handoff.
	callOK(t, session, "vikunja_comment", map[string]any{"actor": "sam", "task_id": 1, "kind": "handoff", "next": "Run checks", "comment": "Patched parser"})

	// Question comment keeps <mention-user> intact and remains detectable via comments.question.
	callOK(t, session, "vikunja_comment", map[string]any{
		"actor": "alex", "task_id": 1, "kind": "question", "comment": "Which format?",
		"options": []string{"JSON", "TOML"}, "recommended": 1, "person": "sam",
	})

	// Move, complete, and resolve comments also get attributed.
	callOK(t, session, "vikunja_move_task", map[string]any{"actor": "sam", "task_id": 1, "lane": "Doing", "comment": "Starting"})
	callOK(t, session, "vikunja_complete_task", map[string]any{"actor": "alex", "task_id": 1, "comment": "Done", "pr": "example/widget#4"})
	callOK(t, session, "vikunja_resolve_bug", map[string]any{"actor": "sam", "task_id": 2, "resolution": "Fixed root cause"})

	got := board.taskComments(1)
	want := []string{
		"<p>Investigating</p><p>Actor: alex</p>",
		"<h3>Handoff</h3><h3>Next</h3><p>Run checks</p><h3>Done</h3><p>Patched parser</p><p>Actor: sam</p>",
		`<h3>Question</h3><p>Which format?</p><ol><li><p>JSON</p></li><li><p>TOML</p></li></ol><p>Recommended: 1</p><p><mention-user data-id="sam" data-label="sam">@sam</mention-user></p><p>Actor: alex</p>`,
		"<p>Starting</p><p>Actor: sam</p>",
		"<p>Done</p><p>PR: example/widget#4</p><p>Actor: alex</p>",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("task 1 comments:\n got %q\nwant %q", got, want)
	}
	if gotBug := board.taskComments(2); !slices.Equal(gotBug, []string{"<p>Resolved (fixed): Fixed root cause</p><p>Actor: sam</p>"}) {
		t.Fatalf("task 2 comments = %q", gotBug)
	}

	task := callOK(t, session, "vikunja_get_task", map[string]any{"actor": "alex", "task_id": 1})
	commentsObj, _ := task["comments"].(map[string]any)
	if _, ok := commentsObj["handoff"].(map[string]any); !ok {
		t.Fatalf("expected comments.handoff to be recognized, got %+v", commentsObj)
	}
	if _, ok := commentsObj["question"].(map[string]any); !ok {
		t.Fatalf("expected comments.question to be recognized, got %+v", commentsObj)
	}

	// Claim and release protocol comments MUST NOT carry Actor: lines and must still be parsed as active claims.
	board.seedTask(3, "Claimable", "<p>Body</p>")
	claimed := callOK(t, session, "vikunja_claim_task", map[string]any{"actor": "alex", "task_id": 3, "worker": "session-a"})
	claimID, _ := claimed["claim_id"].(string)
	task3 := callOK(t, session, "vikunja_get_task", map[string]any{"actor": "sam", "task_id": 3})
	if c3, _ := task3["comments"].(map[string]any); c3["claim"] == nil {
		t.Fatalf("expected active claim to be recognized, got %+v", c3)
	}
	callOK(t, session, "vikunja_claim_task", map[string]any{"actor": "alex", "task_id": 3, "claim_id": claimID, "release": true})
	for _, entry := range board.taskComments(3) {
		if strings.Contains(entry, "Actor: ") {
			t.Fatalf("claim/release comment must not carry attribution: %q", entry)
		}
	}
}
