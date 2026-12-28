package tools_test

import (
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

// The field write is about the step that failed, and a program decides by it whether to try again.
func TestAFailedWriteSaysWhatItDid(t *testing.T) {
	comment := map[string]any{"task_id": 7, "comment": "x"}
	update := map[string]any{"task_id": 7, "title": "x", "labels": []string{"docs"}}
	bug := map[string]any{"component": "a", "summary": "b", "severity": "P1", "evidence": "c", "impact": "d",
		"fix": "e", "found_while": "f", "project": 2}
	linked := maps.Clone(bug)
	linked["related_to"] = []int{8}
	move := map[string]any{"task_id": 7, "lane": "P1", "project": 2, "comment": "x"}
	question := map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1, "person": "ann"}
	const (
		refused = `"write":"refused"`
		unsure  = `"write":"maybe_made"`
		nothing = `"write":"not_sent"`
		list    = `200 {"items":[{"id":5,"title":"P1"}],"page":1,"per_page":50,"total":1,"total_pages":1}`
		waiting = `200 {"items":[{"id":2,"title":"needs-answer"}],"page":1,"per_page":50,"total":1,"total_pages":1}`
		people  = `200 {"items":[{"id":1,"username":"ann"},{"id":2,"username":"bob"}],"page":1,"per_page":50,"total":2,"total_pages":1}`
		step    = `200 {"id":7,"identifier":"DEMO-1","project_id":2,"description":"<ul data-type=\"taskList\"><li data-type=\"taskItem\" data-checked=\"false\"><p>go</p></li></ul>"}`
		teams   = `200 {"items":[{"id":3,"name":"Builders"}],"page":1,"per_page":50,"total":1,"total_pages":1}`
		none    = `200 {"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`
	)
	for name, one := range map[string]struct {
		tool      string
		arguments map[string]any
		// To a request: its status and body. "later" is after a write, "2nd" the second request of a kind.
		answers map[string]string
		want    []string
	}{
		"a bad argument":       {"vikunja_comment", map[string]any{"task_id": 7}, nil, []string{`"write":"not_sent"`}},
		"the read before it":   {"vikunja_comment", comment, map[string]string{"GET /tasks/7": "500"}, []string{`"write":"not_sent"`}},
		"Vikunja refuses":      {"vikunja_comment", comment, map[string]string{"POST /tasks/7/comments": "403"}, []string{`"write":"refused"`}},
		"a proxy gives up":     {"vikunja_comment", comment, map[string]string{"POST /tasks/7/comments": "504"}, []string{`"write":"maybe_made"`}},
		"an unreadable answer": {"vikunja_comment", comment, map[string]string{"POST /tasks/7/comments": "200 <html>"}, []string{`"write":"maybe_made"`}},
		// It comes from a proxy, and nobody says what happened before it.
		"a redirect": {"vikunja_comment", comment, map[string]string{"POST /tasks/7/comments": "303"}, []string{`"write":"maybe_made"`}},
		"the read after it": {"vikunja_update_task", map[string]any{"task_id": 7, "title": "x"},
			map[string]string{"later GET /tasks/7": "500"}, []string{`"failed_step":"read"`, `"write":"not_sent"`}},
		"the read after a label that was there already": {"vikunja_update_task", update,
			map[string]string{"POST /tasks/7/labels": `400 {"code":8001}`, "later GET /tasks/7": "500"},
			[]string{`"failed_step":"read"`, `"write":"not_sent"`}},
		"a refusal in other words": {"vikunja_manage_labels", map[string]any{"action": "delete", "labels": []string{"docs"}, "confirm": true},
			map[string]string{"DELETE /labels/1": "403"}, []string{`"code":"refused"`, `"write":"refused"`}},
		"a lane that was refused before the read": {"vikunja_file_bug", bug,
			map[string]string{"PUT /projects/2/views/4/buckets/5/tasks": "412", "later GET /tasks/7": "500"},
			[]string{`"failed_step":"read"`, nothing}},
		"a lane that may have been made": {"vikunja_file_bug", bug,
			map[string]string{"PUT /projects/2/views/4/buckets/5/tasks": "504", "later GET /tasks/7": "500"},
			[]string{`"failed_step":"read"`, unsure}},
		"a lane that may have been made, before a relation": {"vikunja_file_bug", linked,
			map[string]string{"PUT /projects/2/views/4/buckets/5/tasks": "504", "later GET /tasks/7": "500"},
			[]string{`"failed_step":"read"`, unsure}},

		// The label is there, and no field names it.
		"a new label that is refused": {"vikunja_manage_labels", map[string]any{"action": "attach", "task_id": 7, "labels": []string{"fresh"}},
			map[string]string{"POST /tasks/7/labels": "403"}, []string{"was created", unsure}},
		"a new label that an update cannot attach": {"vikunja_update_task", map[string]any{"task_id": 7, "labels": []string{"fresh"}},
			map[string]string{"POST /tasks/7/labels": "403"}, []string{"was created", unsure}},
		"a question whose new waiting label is refused": {"vikunja_comment", question,
			map[string]string{"POST /tasks/7/labels": "403"}, []string{"was created", unsure}},
		"a question whose existing waiting label is refused": {"vikunja_comment", question,
			map[string]string{"GET /labels": waiting, "POST /tasks/7/labels": "403"}, []string{refused}},
		"the comment after the waiting label": {"vikunja_comment", question,
			map[string]string{"GET /labels": waiting, "POST /tasks/7/comments": "403"},
			[]string{`"failed_step":"comment"`, `needs-answer`, refused}},
		"a proxy gives up on the comment after the waiting label": {"vikunja_comment", question,
			map[string]string{"GET /labels": waiting, "POST /tasks/7/comments": "504"},
			[]string{`"failed_step":"comment"`, `needs-answer`, unsure}},

		// An earlier request of the failed step succeeded.
		"the second person": {"vikunja_assign", map[string]any{"task_id": 7, "usernames": []string{"ann", "bob"}},
			map[string]string{"GET /projects/2/users/search": people, "2nd POST /tasks/7/assignees": "403"},
			[]string{`"failed_step":"assignees"`, unsure}},
		"the second relation": {"vikunja_create_task", map[string]any{"title": "x", "project": 2, "related_to": []int{8}, "blocked_by": []int{8}},
			map[string]string{"2nd POST /tasks/7/relations": "403"}, []string{`"failed_step":"relations"`, unsure}},

		// What the steps before it wrote does not count for the step that failed.
		"the first label of a new task": {"vikunja_create_task", map[string]any{"title": "x", "project": 2, "labels": []string{"docs"}},
			map[string]string{"POST /tasks/7/labels": "403"}, []string{`"failed_step":"labels"`, refused}},
		"the relation after a label": {"vikunja_create_task", map[string]any{"title": "x", "project": 2, "labels": []string{"docs"}, "related_to": []int{8}},
			map[string]string{"POST /tasks/7/relations": "403"}, []string{`"failed_step":"relations"`, refused}},
		"the task of a new project": {"vikunja_create_task", map[string]any{"title": "x", "project": "Garden", "create_project_if_missing": true},
			map[string]string{"GET /projects": none, "POST /projects": `201 {"id":3,"title":"Garden"}`, "POST /projects/3/tasks": "403"},
			[]string{`"failed_step":"task"`, refused}},
		"the team of a new project": {"vikunja_create_project", map[string]any{"title": "Garden", "share_with_team": "Builders"},
			map[string]string{"GET /teams": teams, "POST /projects": `201 {"id":3,"title":"Garden"}`, "POST /projects/3/teams": "403"},
			[]string{`"failed_step":"share"`, refused}},
		"the people after the fields": {"vikunja_update_task", map[string]any{"task_id": 7, "title": "x", "assignees": []string{"ann"}},
			map[string]string{"GET /projects/2/users/search": people, "PUT /tasks/7/assignees/bulk": "403"},
			[]string{`"failed_step":"assignees"`, refused}},
		"the lane after the fields": {"vikunja_update_task", map[string]any{"task_id": 7, "title": "x", "lane": "P1"},
			map[string]string{"GET /projects/2/views/4/buckets/tasks": list, "PUT /projects/2/views/4/buckets/5/tasks": "403"},
			[]string{`"failed_step":"lane"`, refused}},
		"the label after the fields": {"vikunja_update_task", update,
			map[string]string{"POST /tasks/7/labels": "403"}, []string{`"failed_step":"labels"`, refused}},
		"the priority after the lane": {"vikunja_move_task", move,
			map[string]string{"PATCH /tasks/7": "403"}, []string{`"failed_step":"priority"`, refused}},
		"the comment after the priority": {"vikunja_move_task", move,
			map[string]string{"POST /tasks/7/comments": "403"}, []string{`"failed_step":"comment"`, refused}},
		"the read after a move": {"vikunja_move_task", move,
			map[string]string{"later GET /tasks/7": "500"}, []string{`"failed_step":"read"`, nothing}},
		"closing after the comment": {"vikunja_complete_task", map[string]any{"task_id": 7, "comment": "x"},
			map[string]string{"PATCH /tasks/7": "403"}, []string{`"failed_step":"done"`, refused}},
		"the read after closing": {"vikunja_complete_task", map[string]any{"task_id": 7},
			map[string]string{"later GET /tasks/7": "500"}, []string{`"failed_step":"read"`, nothing}},
		"the comment after a relation": {"vikunja_resolve_bug", map[string]any{"task_id": 7, "resolution": "x", "resolution_kind": "duplicate", "duplicate_of": 8},
			map[string]string{"POST /tasks/7/comments": "403"}, []string{`"failed_step":"comment"`, refused}},
		"the read after a person": {"vikunja_assign", map[string]any{"task_id": 7, "usernames": []string{"ann"}},
			map[string]string{"GET /projects/2/users/search": people, "later GET /tasks/7": "500"},
			[]string{`"failed_step":"read"`, nothing}},
		"the read after a label": {"vikunja_update_task", update,
			map[string]string{"later GET /tasks/7": "500"}, []string{`"failed_step":"read"`, nothing}},
		"the read of a new task": {"vikunja_create_task", map[string]any{"title": "x", "project": 2, "related_to": []int{8}},
			map[string]string{"later GET /tasks/7": "500"}, []string{`"failed_step":"read"`, nothing}},
		"the read after a tick": {"vikunja_check_item", map[string]any{"task_id": 7, "item": 0},
			map[string]string{"GET /tasks/7": step, "later GET /tasks/7": "500"}, []string{`"failed_step":"read"`, nothing}},
		"a relation that cannot be looked at": {"vikunja_relate_tasks", map[string]any{"task_id": 7, "other_task_id": 8},
			map[string]string{"POST /tasks/7/relations": `409 {"code":4008}`, "later GET /tasks/7": "500"}, []string{`"write":"refused"`}},
	} {
		t.Run(name, func(t *testing.T) {
			var wrote atomic.Bool
			var lock sync.Mutex
			seen := map[string]int{}
			session := logged(t, nil, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
				request := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v2")
				lock.Lock()
				seen[request]++
				second := seen[request] == 2
				lock.Unlock()
				answer, special := one.answers["later "+request]
				special = special && wrote.Load()
				if !special && second {
					answer, special = one.answers["2nd "+request]
				}
				if !special {
					answer, special = one.answers[request]
				}
				if r.Method != "GET" {
					wrote.Store(true)
				}
				if special {
					var status int
					code, body, _ := strings.Cut(answer, " ")
					fmt.Sscan(code, &status)
					w.WriteHeader(status)
					fmt.Fprint(w, body)
					return
				}
				reply(w, request)
			}, func(s *config.Settings) { s.AdminTools = true })
			text := refusal(t, session, one.tool, one.arguments)
			for _, part := range one.want {
				if !strings.Contains(text, part) {
					t.Errorf("%s is missing in %s", part, text)
				}
			}
		})
	}
}

// reply answers as a board with the task 7 in the project 2, the label docs and the lane P1.
func reply(w http.ResponseWriter, request string) {
	const page = `{"items":[%s],"page":1,"per_page":50,"total":1,"total_pages":1}`
	switch request {
	case "GET /labels":
		fmt.Fprintf(w, page, `{"id":1,"title":"docs"}`)
	case "GET /projects/2/views":
		fmt.Fprintf(w, page, `{"id":4,"view_kind":"kanban"}`)
	case "GET /projects/2/views/4/buckets/tasks":
		fmt.Fprint(w, `{"items":[{"id":5,"title":"P1"}]}`)
	case "GET /projects/2/users/search":
		fmt.Fprintf(w, page, `{"id":1,"username":"ann"}`)
	case "GET /user":
		fmt.Fprint(w, `{"id":99,"username":"bot","bot_owner_id":1}`)
	case "GET /projects/2", "GET /tasks/8":
		fmt.Fprint(w, `{"id":`+request[len(request)-1:]+`,"title":"Demo"}`)
	default:
		fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1","project_id":2,"title":"bug"}`)
	}
}

// What was made before is named by the text at most, so the field must not say that nothing happened.
func TestAStepThatWasNotSentDoesNotHideTheOneBeforeIt(t *testing.T) {
	for name, one := range map[string]struct {
		tool      string
		arguments map[string]any
		slow      string // This request outlasts the deadline of the call.
		want      []string
	}{
		"a new label": {"vikunja_manage_labels", map[string]any{"action": "attach", "task_id": 7, "labels": []string{"fresh"}},
			"POST /labels", []string{"was created", "before POST /tasks/7/labels was sent"}},
		"the first of two people": {"vikunja_assign", map[string]any{"task_id": 7, "usernames": []string{"ann", "bob"}},
			"POST /tasks/7/assignees", []string{`"failed_step":"assignees"`, "before POST /tasks/7/assignees was sent"}},
	} {
		t.Run(name, func(t *testing.T) {
			session := logged(t, nil, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
				request := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v2")
				if request == one.slow {
					time.Sleep(700 * time.Millisecond)
				}
				if request == "GET /projects/2/users/search" {
					fmt.Fprint(w, `{"items":[{"id":1,"username":"ann"},{"id":2,"username":"bob"}],"page":1,"per_page":50,"total":2,"total_pages":1}`)
					return
				}
				reply(w, request)
			}, func(s *config.Settings) { s.Deadline = 500 * time.Millisecond })
			text := refusal(t, session, one.tool, one.arguments)
			for _, part := range append(one.want, `"write":"maybe_made"`) {
				if !strings.Contains(text, part) {
					t.Errorf("%s is missing in %s", part, text)
				}
			}
		})
	}
}

// Vikunja refuses a relation that is there already, which is what the call wants.
func TestARelationThatWasThereIsNoRefusal(t *testing.T) {
	var related, looked atomic.Bool
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch request := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v2"); {
		case request == "POST /tasks/7/relations":
			related.Store(true)
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"code":4008}`)
		case request == "GET /tasks/7" && related.Load() && looked.Swap(true):
			w.WriteHeader(http.StatusInternalServerError)
		case request == "GET /tasks/7":
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1","project_id":2,"related_tasks":{"related":[{"id":8}]}}`)
		default:
			reply(w, request)
		}
	})
	text := refusal(t, session, "vikunja_create_task", map[string]any{"title": "x", "project": 2, "related_to": []int{8}})
	for _, part := range []string{`"failed_step":"read"`, `"write":"not_sent"`} {
		if !strings.Contains(text, part) {
			t.Errorf("%s is missing in %s", part, text)
		}
	}
}

func TestAToolThatOnlyReadsHasNoOutcomeOfAWrite(t *testing.T) {
	text := refusal(t, connected(t, nil, http.NotFound), "vikunja_get_task", map[string]any{"task_id": 7})
	if strings.Contains(text, `"write"`) {
		t.Errorf("the error of a read is %s", text)
	}
}
