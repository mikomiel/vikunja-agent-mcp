package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

const (
	checklistOpenOne = `<ul data-type="taskList"><li data-type="taskItem" data-checked="true"><p>First</p></li><li data-type="taskItem" data-checked="false"><p>Second</p></li></ul>`
	checklistOpenTwo = `<ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p>First</p></li><li data-type="taskItem" data-checked="false"><p>Second</p></li></ul>`
	checklistAllDone = `<ul data-type="taskList"><li data-type="taskItem" data-checked="true"><p>First</p></li><li data-type="taskItem" data-checked="true"><p>Second</p></li></ul>`
)

type closingBoard struct {
	mu          sync.Mutex
	tasks       map[int]map[string]any
	lanes       []map[string]any
	noKanban    bool
	doneBucket  int
	writes      []string
	failMove    bool
	nextComment int
}

func newClosingBoard(t *testing.T, tasks ...map[string]any) *closingBoard {
	t.Helper()
	b := &closingBoard{
		tasks: map[int]map[string]any{},
		lanes: []map[string]any{
			{"id": 1, "title": "To-Do", "project_view_id": 9},
			{"id": 2, "title": "Doing", "project_view_id": 9},
			{"id": 3, "title": "Review", "project_view_id": 9},
			{"id": 4, "title": "Done", "project_view_id": 9},
		},
		doneBucket:  4,
		nextComment: 100,
	}
	for _, task := range tasks {
		id, ok := task["id"].(int)
		if !ok {
			t.Fatalf("task is missing int id: %+v", task)
		}
		if _, ok := task["project_id"]; !ok {
			task["project_id"] = 3
		}
		if _, ok := task["identifier"]; !ok {
			task["identifier"] = fmt.Sprintf("DEMO-%d", id)
		}
		if _, ok := task["done"]; !ok {
			task["done"] = false
		}
		b.tasks[id] = task
	}
	return b
}

func (b *closingBoard) writeCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.writes)
}

func (b *closingBoard) writesCopy() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.writes)
}

func (b *closingBoard) taskDone(t *testing.T, id int) bool {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	task, ok := b.tasks[id]
	if !ok {
		t.Fatalf("unknown task %d", id)
	}
	done, ok := task["done"].(bool)
	if !ok {
		t.Fatalf("task %d has non-bool done: %+v", id, task["done"])
	}
	return done
}

func (b *closingBoard) taskDueDate(t *testing.T, id int) string {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	task, ok := b.tasks[id]
	if !ok {
		t.Fatalf("unknown task %d", id)
	}
	due, ok := task["due_date"].(string)
	if !ok {
		t.Fatalf("task %d has non-string due_date: %+v", id, task["due_date"])
	}
	return due
}

func (b *closingBoard) laneOf(bucketID int) map[string]any {
	for _, lane := range b.lanes {
		if lane["id"] == bucketID {
			return lane
		}
	}
	return nil
}

func (b *closingBoard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	route := strings.TrimPrefix(r.URL.Path, "/api/v2")
	b.mu.Lock()
	defer b.mu.Unlock()

	if r.Method != http.MethodGet {
		b.writes = append(b.writes, r.Method+" "+route)
	}
	switch {
	case route == "/projects/3/views":
		if b.noKanban {
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			return
		}
		_ = json.MarshalWrite(w, map[string]any{
			"items":       []map[string]any{{"id": 9, "view_kind": "kanban", "done_bucket_id": b.doneBucket}},
			"page":        1,
			"per_page":    50,
			"total":       1,
			"total_pages": 1,
		})
	case route == "/projects/3/views/9/buckets/tasks":
		_ = json.MarshalWrite(w, map[string]any{"items": b.lanes})
	case r.Method == http.MethodPut && strings.HasPrefix(route, "/projects/3/views/9/buckets/") && strings.HasSuffix(route, "/tasks"):
		if b.failMove {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"detail":"move failed"}`)
			return
		}
		bucketID, _ := strconv.Atoi(path.Base(path.Dir(route)))
		var payload struct {
			TaskID int `json:"task_id"`
		}
		_ = json.Unmarshal(body, &payload)
		task := b.tasks[payload.TaskID]
		lane := b.laneOf(bucketID)
		task["buckets"] = []map[string]any{lane}
		// Model Vikunja's kanban behavior: entering done closes (or advances repeating tasks),
		// leaving done reopens.
		if bucketID == b.doneBucket {
			if after, ok := task["repeat_after"].(int); ok && after > 0 {
				task["due_date"] = "2031-05-02T09:00:00Z"
			} else {
				task["done"] = true
			}
		} else {
			task["done"] = false
		}
		fmt.Fprint(w, `{}`)
	case r.Method == http.MethodPost && strings.HasSuffix(route, "/comments"):
		b.nextComment++
		_ = json.MarshalWrite(w, map[string]any{"id": b.nextComment})
	case r.Method == http.MethodPost && strings.HasSuffix(route, "/relations"):
		fmt.Fprint(w, `{}`)
	case r.Method == http.MethodPatch && strings.HasPrefix(route, "/tasks/"):
		id, _ := strconv.Atoi(path.Base(route))
		task := b.tasks[id]
		var patch map[string]any
		_ = json.Unmarshal(body, &patch)
		for k, v := range patch {
			task[k] = v
		}
		_ = json.MarshalWrite(w, task)
	case r.Method == http.MethodGet && strings.HasPrefix(route, "/tasks/"):
		id, _ := strconv.Atoi(path.Base(route))
		task, ok := b.tasks[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.MarshalWrite(w, task)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func closingPolicy(t *testing.T, closing config.Closing) config.Policy {
	t.Helper()
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	policy.Closing = closing
	return policy
}

func textOf(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatalf("empty tool result content: %+v", res)
	}
	part, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected *mcp.TextContent, got %T", res.Content[0])
	}
	return part.Text
}

func TestClosingDefaultsLeaveBehaviorUnchanged(t *testing.T) {
	board := newClosingBoard(t, map[string]any{"id": 7, "title": "Task", "description": checklistOpenOne})
	session := connectedWithPolicy(t, closingPolicy(t, config.Closing{}), board.ServeHTTP)

	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "vikunja_complete_task",
		Arguments: map[string]any{"task_id": 7},
	})
	if err != nil || res.IsError {
		t.Fatalf("got %+v and %v", res, err)
	}
	if !board.taskDone(t, 7) {
		t.Fatal("task was not closed")
	}
}

func TestClosingRequireEvidence(t *testing.T) {
	policy := closingPolicy(t, config.Closing{RequireEvidence: true})
	t.Run("refuses all closing tools before first write", func(t *testing.T) {
		board := newClosingBoard(t,
			map[string]any{"id": 7, "title": "One"},
			map[string]any{"id": 8, "title": "Two"},
		)
		session := connectedWithPolicy(t, policy, board.ServeHTTP)
		for _, tc := range []struct {
			name string
			tool string
			args map[string]any
			want []string
		}{
			{"complete without evidence", "vikunja_complete_task", map[string]any{"task_id": 7}, []string{"closing.require_evidence", "comment or pr"}},
			{"complete with blank comment", "vikunja_complete_task", map[string]any{"task_id": 7, "comment": "   "}, []string{"closing.require_evidence"}},
			{"complete with force=true", "vikunja_complete_task", map[string]any{"task_id": 7, "force": true}, []string{"closing.require_evidence"}},
			{"resolve with blank resolution", "vikunja_resolve_bug", map[string]any{"task_id": 7, "resolution": "  "}, []string{"closing.require_evidence"}},
			{"move to done even with comment", "vikunja_move_task", map[string]any{"task_id": 7, "lane": "Done", "comment": "done"}, []string{"closing.require_evidence", "vikunja_complete_task", "vikunja_resolve_bug"}},
			{"update single to done", "vikunja_update_task", map[string]any{"task_id": 7, "lane": "Done"}, []string{"closing.require_evidence", "vikunja_complete_task", "vikunja_resolve_bug"}},
			{"update several to done", "vikunja_update_task", map[string]any{"task_id": []int{7, 8}, "lane": "Done"}, []string{"no task was changed", "closing.require_evidence"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				text := refusal(t, session, tc.tool, tc.args)
				for _, part := range tc.want {
					if !strings.Contains(text, part) {
						t.Errorf("%q missing in %s", part, text)
					}
				}
			})
		}
		if got := board.writeCount(); got != 0 {
			t.Fatalf("expected 0 writes, got %d: %v", got, board.writesCopy())
		}
	})

	t.Run("accepts comment, pr, resolution and reopening", func(t *testing.T) {
		board := newClosingBoard(t,
			map[string]any{"id": 7, "title": "One"},
			map[string]any{"id": 8, "title": "Two"},
			map[string]any{"id": 9, "title": "Three", "done": true},
			map[string]any{"id": 10, "title": "Bug"},
		)
		session := connectedWithPolicy(t, policy, board.ServeHTTP)
		for _, tc := range []call{
			{"vikunja_complete_task", map[string]any{"task_id": 7, "comment": "Verified"}},
			{"vikunja_complete_task", map[string]any{"task_id": 8, "pr": "example/widget#12"}},
			{"vikunja_complete_task", map[string]any{"task_id": 9, "done": false}},
			{"vikunja_resolve_bug", map[string]any{"task_id": 10, "resolution": "Patched"}},
		} {
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.arguments})
			if err != nil || res.IsError {
				t.Errorf("%s failed: %+v and %v", tc.tool, res, err)
			}
		}
		if !board.taskDone(t, 7) || !board.taskDone(t, 8) || board.taskDone(t, 9) || !board.taskDone(t, 10) {
			t.Errorf("unexpected task states: 7=%t 8=%t 9=%t 10=%t",
				board.taskDone(t, 7), board.taskDone(t, 8), board.taskDone(t, 9), board.taskDone(t, 10))
		}
	})
}

func TestClosingRequireChecklist(t *testing.T) {
	policy := closingPolicy(t, config.Closing{RequireChecklist: true})

	t.Run("refuses open items across all closing paths before first write", func(t *testing.T) {
		board := newClosingBoard(t,
			map[string]any{"id": 7, "title": "Clean", "description": checklistAllDone},
			map[string]any{"id": 8, "title": "One open", "description": checklistOpenOne},
			map[string]any{"id": 9, "title": "Two open", "description": checklistOpenTwo},
			map[string]any{"id": 10, "title": "Other"},
		)
		session := connectedWithPolicy(t, policy, board.ServeHTTP)
		for _, tc := range []struct {
			name string
			tool string
			args map[string]any
			want []string
		}{
			{"complete one open", "vikunja_complete_task", map[string]any{"task_id": 8, "comment": "done"}, []string{"closing.require_checklist", "1 checklist item remains open"}},
			{"complete two open with force=true", "vikunja_complete_task", map[string]any{"task_id": 9, "comment": "done", "force": true}, []string{"closing.require_checklist", "2 checklist items remain open"}},
			{"resolve fixed with open item", "vikunja_resolve_bug", map[string]any{"task_id": 8, "resolution": "fixed"}, []string{"closing.require_checklist", "1 checklist item remains open"}},
			{"move to done with open item", "vikunja_move_task", map[string]any{"task_id": 8, "lane": "Done"}, []string{"closing.require_checklist", "1 checklist item remains open"}},
			{"update single to done with open item", "vikunja_update_task", map[string]any{"task_id": 8, "lane": "Done"}, []string{"closing.require_checklist", "1 checklist item remains open"}},
			{"update replacing open checklist while closing", "vikunja_update_task", map[string]any{"task_id": 8, "description": "Done", "replace_checklist": true, "lane": "Done"}, []string{"closing.require_checklist", "1 checklist item remains open"}},
			{"update adding open checklist while closing", "vikunja_update_task", map[string]any{"task_id": 10, "description": "- [ ] Verify before closing", "lane": "Done"}, []string{"closing.require_checklist", "1 checklist item remains open"}},
			{"update several refuses when second task has open item", "vikunja_update_task", map[string]any{"task_id": []int{7, 8}, "lane": "Done"}, []string{"no task was changed", "8", "closing.require_checklist"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				text := refusal(t, session, tc.tool, tc.args)
				for _, part := range tc.want {
					if !strings.Contains(text, part) {
						t.Errorf("%q missing in %s", part, text)
					}
				}
			})
		}
		if got := board.writeCount(); got != 0 {
			t.Fatalf("expected 0 writes, got %d: %v", got, board.writesCopy())
		}
	})

	t.Run("exempts non-fixed bug resolutions and accepts empty or checked checklists", func(t *testing.T) {
		board := newClosingBoard(t,
			map[string]any{"id": 1, "title": "Target"},
			map[string]any{"id": 2, "title": "Dup", "description": checklistOpenTwo},
			map[string]any{"id": 3, "title": "Not a bug", "description": checklistOpenOne},
			map[string]any{"id": 4, "title": "Wontfix", "description": checklistOpenOne},
			map[string]any{"id": 5, "title": "Obsolete", "description": checklistOpenOne},
			map[string]any{"id": 6, "title": "No list"},
			map[string]any{"id": 7, "title": "All checked", "description": checklistAllDone},
		)
		session := connectedWithPolicy(t, policy, board.ServeHTTP)
		for _, tc := range []call{
			{"vikunja_resolve_bug", map[string]any{"task_id": 2, "resolution": "Same", "resolution_kind": "duplicate", "duplicate_of": 1}},
			{"vikunja_resolve_bug", map[string]any{"task_id": 3, "resolution": "Intended", "resolution_kind": "notabug"}},
			{"vikunja_resolve_bug", map[string]any{"task_id": 4, "resolution": "Out of scope", "resolution_kind": "wontfix"}},
			{"vikunja_resolve_bug", map[string]any{"task_id": 5, "resolution": "Removed", "resolution_kind": "obsolete"}},
			{"vikunja_complete_task", map[string]any{"task_id": 6}},
			{"vikunja_complete_task", map[string]any{"task_id": 7}},
		} {
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.arguments})
			if err != nil || res.IsError {
				t.Errorf("%s %v failed: %+v and %v", tc.tool, tc.arguments, res, err)
			}
			id, ok := tc.arguments["task_id"].(int)
			if !ok {
				t.Fatalf("missing int task_id in %+v", tc.arguments)
			}
			if !board.taskDone(t, id) {
				t.Errorf("task %d was not closed", id)
			}
		}
	})
}

func TestClosingReviewLane(t *testing.T) {
	policy := closingPolicy(t, config.Closing{ReviewLane: "Review"})

	t.Run("moves complete and resolve to review lane instead of done", func(t *testing.T) {
		board := newClosingBoard(t,
			map[string]any{"id": 1, "title": "Target"},
			map[string]any{"id": 7, "title": "Task", "related_tasks": map[string]any{"subtask": []map[string]any{{"id": 99, "done": false}}}},
			map[string]any{"id": 8, "title": "Bug"},
		)
		session := connectedWithPolicy(t, policy, board.ServeHTTP)

		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "vikunja_complete_task",
			Arguments: map[string]any{"task_id": 7, "comment": "Ready", "force": true},
		})
		if err != nil || res.IsError {
			t.Fatalf("complete failed: %+v and %v", res, err)
		}
		text := textOf(t, res)
		for _, want := range []string{`"done":false`, `"lane":"Review"`, `"note":"Moved to Review for a person to close`} {
			if !strings.Contains(text, want) {
				t.Errorf("%s missing in %s", want, text)
			}
		}

		res, err = session.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "vikunja_resolve_bug",
			Arguments: map[string]any{"task_id": 8, "resolution": "Same", "resolution_kind": "duplicate", "duplicate_of": 1},
		})
		if err != nil || res.IsError {
			t.Fatalf("resolve failed: %+v and %v", res, err)
		}
		text = textOf(t, res)
		for _, want := range []string{`"done":false`, `"lane":"Review"`, `"note":"Moved to Review for a person to close`, `"kind":"duplicateof"`} {
			if !strings.Contains(text, want) {
				t.Errorf("%s missing in %s", want, text)
			}
		}
		writes := board.writesCopy()
		if slices.ContainsFunc(writes, func(w string) bool { return strings.HasPrefix(w, "PATCH /tasks/") }) {
			t.Fatalf("must not PATCH done when review_lane is set, writes: %v", writes)
		}
	})

	t.Run("refuses already done tasks instead of reopening them", func(t *testing.T) {
		board := newClosingBoard(t, map[string]any{"id": 9, "title": "Already done", "done": true})
		session := connectedWithPolicy(t, policy, board.ServeHTTP)
		for _, tc := range []struct {
			tool string
			args map[string]any
			want string
		}{
			{"vikunja_complete_task", map[string]any{"task_id": 9, "comment": "Again"}, "done=false"},
			{"vikunja_resolve_bug", map[string]any{"task_id": 9, "resolution": "Again"}, "reopen=true"},
		} {
			text := refusal(t, session, tc.tool, tc.args)
			for _, part := range []string{"CLOSING_ALREADY_DONE", "closing.review_lane", tc.want} {
				if !strings.Contains(text, part) {
					t.Errorf("%s: %q missing in %s", tc.tool, part, text)
				}
			}
		}
		if got := board.writeCount(); got != 0 {
			t.Fatalf("expected 0 writes, got %d: %v", got, board.writesCopy())
		}
		if !board.taskDone(t, 9) {
			t.Fatal("already-done task was reopened")
		}
	})

	t.Run("does not advance repeating task dates before a person closes it", func(t *testing.T) {
		board := newClosingBoard(t, map[string]any{
			"id":           7,
			"title":        "Weekly report",
			"repeat_after": 86400,
			"due_date":     "2031-05-01T09:00:00Z",
		})
		session := connectedWithPolicy(t, policy, board.ServeHTTP)
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "vikunja_complete_task",
			Arguments: map[string]any{"task_id": 7, "comment": "Draft ready"},
		})
		if err != nil || res.IsError {
			t.Fatalf("complete failed: %+v and %v", res, err)
		}
		if board.taskDone(t, 7) {
			t.Fatal("repeating task must remain open in review")
		}
		if got := board.taskDueDate(t, 7); got != "2031-05-01T09:00:00Z" {
			t.Fatalf("due_date advanced before close: got %s", got)
		}
	})

	t.Run("refuses direct moves to done before first write", func(t *testing.T) {
		board := newClosingBoard(t,
			map[string]any{"id": 7, "title": "One"},
			map[string]any{"id": 8, "title": "Two"},
			map[string]any{"id": 9, "title": "Already done", "done": true},
		)
		session := connectedWithPolicy(t, policy, board.ServeHTTP)
		for _, tc := range []struct {
			tool string
			args map[string]any
		}{
			{"vikunja_move_task", map[string]any{"task_id": 7, "lane": "Done"}},
			{"vikunja_update_task", map[string]any{"task_id": 7, "lane": "Done"}},
			{"vikunja_update_task", map[string]any{"task_id": []int{9, 8}, "lane": "Done"}},
		} {
			text := refusal(t, session, tc.tool, tc.args)
			for _, want := range []string{"closing.review_lane", "Review", "person"} {
				if !strings.Contains(text, want) {
					t.Errorf("%s: %q missing in %s", tc.tool, want, text)
				}
			}
		}
		if got := board.writeCount(); got != 0 {
			t.Fatalf("expected 0 writes, got %d: %v", got, board.writesCopy())
		}
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "vikunja_move_task",
			Arguments: map[string]any{"task_id": 9, "lane": "Done"},
		})
		if err != nil || res.IsError {
			t.Fatalf("moving already-done task failed: %+v and %v", res, err)
		}
	})

	t.Run("refuses missing lane, missing kanban view, ambiguous lane, closing lane, and severity lane before first write", func(t *testing.T) {
		cases := []struct {
			name       string
			reviewLane string
			setup      func(*closingBoard)
			want       string
			target     string
		}{
			{"missing lane", "Review", func(b *closingBoard) { b.lanes = b.lanes[:2] }, "CLOSING_REVIEW_LANE_MISSING", "Review"},
			{"no kanban view", "Review", func(b *closingBoard) { b.noKanban = true }, "CLOSING_REVIEW_LANE_MISSING", "no kanban view"},
			{"ambiguous lane", "Review", func(b *closingBoard) {
				b.lanes = append(b.lanes, map[string]any{"id": 5, "title": "Review", "project_view_id": 9})
			}, "CLOSING_REVIEW_LANE_AMBIGUOUS", "closing.review_lane"},
			{"review lane is done bucket", "Review", func(b *closingBoard) { b.doneBucket = 3 }, "CLOSING_REVIEW_LANE_INVALID", "closing lane"},
			{"review lane is severity lane", "P1", func(b *closingBoard) {
				b.lanes = append(b.lanes, map[string]any{"id": 5, "title": "P1", "project_view_id": 9})
			}, "CLOSING_REVIEW_LANE_INVALID", "severity lane"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				board := newClosingBoard(t,
					map[string]any{"id": 1, "title": "Target"},
					map[string]any{"id": 7, "title": "Bug"},
				)
				tc.setup(board)
				session := connectedWithPolicy(t, closingPolicy(t, config.Closing{ReviewLane: tc.reviewLane}), board.ServeHTTP)
				for _, call := range []struct {
					tool string
					args map[string]any
				}{
					{"vikunja_complete_task", map[string]any{"task_id": 7, "comment": "done"}},
					{"vikunja_resolve_bug", map[string]any{"task_id": 7, "resolution": "Same", "resolution_kind": "duplicate", "duplicate_of": 1}},
				} {
					text := refusal(t, session, call.tool, call.args)
					if !strings.Contains(text, tc.want) || !strings.Contains(text, tc.target) {
						t.Errorf("%s: got %s, want %q and %q", call.tool, text, tc.want, tc.target)
					}
				}
				if got := board.writeCount(); got != 0 {
					t.Fatalf("expected 0 writes, got %d: %v", got, board.writesCopy())
				}
			})
		}
	})

	t.Run("reports partial failure when moving to review fails after comment", func(t *testing.T) {
		board := newClosingBoard(t, map[string]any{"id": 7, "title": "Task"})
		board.failMove = true
		session := connectedWithPolicy(t, policy, board.ServeHTTP)
		text := refusal(t, session, "vikunja_complete_task", map[string]any{"task_id": 7, "comment": "Ready"})
		for _, part := range []string{"DEMO-7 was changed (comment)", `"failed_step":"lane"`, `"task_id":7`, `"comment_id":101`} {
			if !strings.Contains(text, part) {
				t.Errorf("%s missing in %s", part, text)
			}
		}
	})
}

func TestClosingCombinedRules(t *testing.T) {
	policy := closingPolicy(t, config.Closing{
		RequireEvidence:  true,
		RequireChecklist: true,
		ReviewLane:       "Review",
	})
	board := newClosingBoard(t,
		map[string]any{"id": 7, "title": "Open list", "description": checklistOpenOne},
		map[string]any{"id": 8, "title": "Checked list", "description": checklistAllDone},
	)
	session := connectedWithPolicy(t, policy, board.ServeHTTP)

	if text := refusal(t, session, "vikunja_complete_task", map[string]any{"task_id": 7}); !strings.Contains(text, "closing.require_evidence") {
		t.Fatalf("expected evidence refusal first, got %s", text)
	}
	if text := refusal(t, session, "vikunja_complete_task", map[string]any{"task_id": 7, "comment": "Ready"}); !strings.Contains(text, "closing.require_checklist") {
		t.Fatalf("expected checklist refusal second, got %s", text)
	}
	if got := board.writeCount(); got != 0 {
		t.Fatalf("expected 0 writes after refusals, got %d: %v", got, board.writesCopy())
	}

	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "vikunja_complete_task",
		Arguments: map[string]any{"task_id": 8, "comment": "All items verified"},
	})
	if err != nil || res.IsError {
		t.Fatalf("complete failed: %+v and %v", res, err)
	}
	text := textOf(t, res)
	for _, want := range []string{`"done":false`, `"lane":"Review"`, `"note":"Moved to Review for a person to close`} {
		if !strings.Contains(text, want) {
			t.Errorf("%s missing in %s", want, text)
		}
	}
	if board.taskDone(t, 8) {
		t.Fatal("task must remain open in review")
	}
}
