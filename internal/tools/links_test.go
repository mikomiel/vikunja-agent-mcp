package tools_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Vikunja refuses a relation also when another one of the two tasks is in the way.
func TestRelateDoesNotReportALinkThatIsNotThere(t *testing.T) {
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"code":4008,"message":"The task relation already exists."}`)
			return
		}
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		fmt.Fprintf(w, `{"id":%s,"identifier":"DEMO-%s","related_tasks":{"related":[{"id":8}]}}`, id, id)
	})
	text := refusal(t, session, "vikunja_relate_tasks",
		map[string]any{"task_id": 7, "other_task_id": 8, "kind": "blocking"})
	if !strings.Contains(text, `"code":"http_409"`) {
		t.Errorf("the refusal of Vikunja is missing in %s", text)
	}
}

// A caller who repeats the call would add the comment to a task that has moved already.
func TestMoveSaysWhatIsChanged(t *testing.T) {
	for name, one := range map[string]struct {
		commentFails bool
		want         []string
	}{
		"the comment fails": {true, []string{`was changed (lane, priority)`, `"failed_step":"comment"`, `"task_id":7`}},
		"the read fails": {false, []string{`was changed (lane, priority, comment)`, `"failed_step":"read"`,
			`"comment_id":99`, "do not repeat the call"}},
	} {
		t.Run(name, func(t *testing.T) {
			var commented atomic.Bool
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "POST" && one.commentFails:
					w.WriteHeader(http.StatusInternalServerError)
				case r.Method == "POST":
					commented.Store(true)
					fmt.Fprint(w, `{"id":99}`)
				case r.Method == "PUT", r.Method == "PATCH":
					fmt.Fprint(w, `{}`)
				case strings.HasSuffix(r.URL.Path, "/views"):
					fmt.Fprint(w, `{"items":[{"id":3,"view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case strings.HasSuffix(r.URL.Path, "/buckets/tasks"):
					fmt.Fprint(w, `{"items":[{"id":5,"title":"P1"}]}`)
				case commented.Load():
					w.WriteHeader(http.StatusInternalServerError)
				default:
					fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1","project_id":2}`)
				}
			})
			text := refusal(t, session, "vikunja_move_task",
				map[string]any{"task_id": 7, "lane": "P1", "comment": "Ready"})
			for _, part := range one.want {
				if !strings.Contains(text, part) {
					t.Errorf("%s is missing in %s", part, text)
				}
			}
			if one.commentFails && strings.Contains(text, "comment_id") {
				t.Errorf("there is no comment, but %s names one", text)
			}
		})
	}
}

// A lane takes only a task of its project, so a move starts from the project that the call before it left.
func TestMoveReadsTheTaskInItsTurn(t *testing.T) {
	var project, movedIn atomic.Value
	project.Store("2")
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v2/"), "/")
		switch {
		case r.Method == "PATCH":
			time.Sleep(20 * time.Millisecond)
			project.Store("3")
			fmt.Fprint(w, `{}`)
		case r.Method == "PUT":
			movedIn.Store(parts[1])
			fmt.Fprint(w, `{}`)
		case r.URL.Path == "/api/v2/projects/3":
			fmt.Fprint(w, `{"id":3,"title":"Other"}`)
		case r.URL.Path == "/api/v2/projects":
			fmt.Fprint(w, `{"items":[{"id":2,"title":"Demo"},{"id":3,"title":"Other"}],"page":1,"per_page":50,"total":2,"total_pages":1}`)
		case strings.HasSuffix(r.URL.Path, "/views"):
			fmt.Fprint(w, `{"items":[{"id":9,"view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case strings.HasSuffix(r.URL.Path, "/buckets/tasks"):
			fmt.Fprint(w, `{"items":[{"id":5,"title":"Ready"}]}`)
		default:
			fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":%s}`, project.Load())
		}
	})
	together(t, session,
		call{"vikunja_update_task", map[string]any{"task_id": 7, "project": 3}},
		call{"vikunja_move_task", map[string]any{"task_id": 7, "lane": "Ready"}})
	if movedIn.Load() != "3" {
		t.Errorf("the task is in project 3, and it was moved in project %v", movedIn.Load())
	}
}

// A caller who takes the texts for plain ones loses what looks like markup.
func TestTheToolsThatTakeMarkdownSaySo(t *testing.T) {
	list, err := connected(t, nil, http.NotFound).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	takes := []string{"vikunja_create_task", "vikunja_update_task", "vikunja_file_bug", "vikunja_comment"}
	for _, tool := range list.Tools {
		if slices.Contains(takes, tool.Name) && !strings.Contains(tool.Description, "Markdown") {
			t.Errorf("%s does not speak of Markdown", tool.Name)
		}
	}
}

// Read like the others, subtask and parenttask would turn the hierarchy round.
func TestRelateSaysWhichTaskIsTheSubtask(t *testing.T) {
	session := connected(t, nil, func(http.ResponseWriter, *http.Request) {})
	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Name != "vikunja_relate_tasks" {
			continue
		}
		for _, part := range []string{"subtask makes other_task_id a subtask of task_id", "parenttask makes other_task_id the parent of task_id"} {
			if !strings.Contains(tool.Description, part) {
				t.Errorf("%q is missing in %s", part, tool.Description)
			}
		}
		return
	}
	t.Error("the tool is missing")
}
