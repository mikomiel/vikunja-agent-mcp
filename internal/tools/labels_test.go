package tools_test

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// labelled serves a task and the labels "Backend", "backend" and two of the title "ops". The task has
// the labels in onTask. It returns the DELETE requests that it has seen.
func labelled(t *testing.T, onTask ...string) (*mcp.ClientSession, func() []string) {
	t.Helper()
	var lock sync.Mutex
	var deleted []string
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "DELETE":
			lock.Lock()
			defer lock.Unlock()
			deleted = append(deleted, r.URL.Path[strings.Index(r.URL.Path, "/api/v2")+len("/api/v2"):])
		case strings.HasSuffix(r.URL.Path, "/labels"):
			fmt.Fprint(w, `{"items":[{"id":1,"title":"Backend"},{"id":2,"title":"backend"},{"id":3,"title":"ops"},
				{"id":4,"title":"ops"}],"page":1,"per_page":50,"total":4,"total_pages":1}`)
		default:
			fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":2,"labels":[%s]}`, strings.Join(onTask, ","))
		}
	})
	return session, func() []string {
		lock.Lock()
		defer lock.Unlock()
		return slices.Clone(deleted)
	}
}

// Two spellings can be two labels, and each one that a call names is taken off or deleted.
func TestEveryNamedLabelIsTaken(t *testing.T) {
	for action, want := range map[string][]string{
		"detach": {"/tasks/7/labels/1", "/tasks/7/labels/2"},
		"delete": {"/labels/1", "/labels/2"},
	} {
		t.Run(action, func(t *testing.T) {
			session, deleted := labelled(t, `{"id":1,"title":"Backend"}`, `{"id":2,"title":"backend"}`)
			arguments := map[string]any{"action": action, "labels": []string{"Backend", "backend", "Backend"}}
			if action == "detach" {
				arguments["task_id"] = 7
			} else {
				arguments["confirm"] = true
			}
			reply, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_manage_labels", Arguments: arguments})
			if err != nil || reply.IsError {
				t.Fatalf("the call failed: %v %v", err, reply)
			}
			if got := deleted(); !slices.Equal(got, want) {
				t.Errorf("DELETE %q, want %q", got, want)
			}
		})
	}
}

// A write to one of two labels with the same title would be a guess, so nothing is written.
func TestAnAmbiguousLabelChangesNothing(t *testing.T) {
	for action, arguments := range map[string]map[string]any{
		"detach": {"task_id": 7},
		"delete": {"confirm": true},
	} {
		t.Run(action, func(t *testing.T) {
			session, deleted := labelled(t, `{"id":1,"title":"Backend"}`, `{"id":3,"title":"ops"}`, `{"id":4,"title":"ops"}`)
			arguments["action"], arguments["labels"] = action, []string{"Backend", "ops"}
			text := refusal(t, session, "vikunja_manage_labels", arguments)
			for _, part := range []string{`"code":"ambiguous"`, "id 3", "id 4"} {
				if !strings.Contains(text, part) {
					t.Errorf("%s is missing in %s", part, text)
				}
			}
			if got := deleted(); len(got) != 0 {
				t.Errorf("DELETE %q before the refusal", got)
			}
		})
	}
}

// A label that the task has is no guess, also when another label has the same title.
func TestALabelOfTheTaskIsNoGuess(t *testing.T) {
	for action, one := range map[string]struct {
		want    string
		deleted []string
	}{
		"attach": {`"attached":[]`, nil},
		"detach": {`"detached":["ops"]`, []string{"/tasks/7/labels/3"}},
	} {
		t.Run(action, func(t *testing.T) {
			session, deleted := labelled(t, `{"id":3,"title":"ops"}`)
			reply, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_manage_labels",
				Arguments: map[string]any{"action": action, "task_id": 7, "labels": []string{"ops"}}})
			if err != nil {
				t.Fatal(err)
			}
			if text := reply.Content[0].(*mcp.TextContent).Text; reply.IsError || !strings.Contains(text, one.want) {
				t.Errorf("%s is missing in %s", one.want, text)
			}
			if got := deleted(); !slices.Equal(got, one.deleted) {
				t.Errorf("DELETE %q, want %q", got, one.deleted)
			}
		})
	}
}

// Two labels have the title, but the task has neither, so there is nothing to choose between.
func TestLabelsThatATaskDoesNotHaveAreNoGuess(t *testing.T) {
	session, deleted := labelled(t, `{"id":1,"title":"Backend"}`)
	reply, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_manage_labels",
		Arguments: map[string]any{"action": "detach", "task_id": 7, "labels": []string{"Backend", "ops"}}})
	if err != nil || reply.IsError {
		t.Fatalf("the call failed: %v %v", err, reply)
	}
	if got, want := deleted(), []string{"/tasks/7/labels/1"}; !slices.Equal(got, want) {
		t.Errorf("DELETE %q, want %q", got, want)
	}
}

// The task has both labels of the title, so a detach would be a guess between them.
func TestTwoLabelsOfOneTitleOnATaskStay(t *testing.T) {
	session, deleted := labelled(t, `{"id":3,"title":"ops"}`, `{"id":4,"title":"ops"}`)
	text := refusal(t, session, "vikunja_manage_labels",
		map[string]any{"action": "detach", "task_id": 7, "labels": []string{"ops"}})
	if !strings.Contains(text, `"code":"ambiguous"`) || len(deleted()) != 0 {
		t.Errorf("DELETE %q, and the answer is %s", deleted(), text)
	}
}

// unattachable serves a board with the labels a and b, where "fresh" is new and Vikunja fails to
// attach the label of this id.
func unattachable(t *testing.T, id string) *mcp.ClientSession {
	return connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/tasks/7/labels"):
			if body, err := io.ReadAll(r.Body); err != nil || strings.Contains(string(body), `"label_id":`+id) {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			fmt.Fprint(w, `{}`)
		case r.Method == "POST":
			fmt.Fprint(w, `{"id":3,"title":"fresh"}`)
		case strings.HasSuffix(r.URL.Path, "/labels"):
			fmt.Fprint(w, `{"items":[{"id":1,"title":"a"},{"id":2,"title":"b"}],"page":1,"per_page":50,"total":2,"total_pages":1}`)
		default:
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1","project_id":2}`)
		}
	})
}

// The caller is told what is on the task already, and which label is new.
func TestAttachSaysWhatIsAttached(t *testing.T) {
	text := refusal(t, unattachable(t, "2"), "vikunja_manage_labels",
		map[string]any{"action": "attach", "task_id": 7, "labels": []string{"a", "fresh", "b"}})
	for _, part := range []string{"a, fresh were attached to DEMO-1", `"task_id":7`,
		`{"id":1,"title":"a","created":false}`, `{"id":3,"title":"fresh","created":true}`} {
		if !strings.Contains(text, part) {
			t.Errorf("%s is missing in %s", part, text)
		}
	}
}

// The label exists for everybody now, also when it did not get onto the task.
func TestAttachSaysWhichNewLabelIsLeftOver(t *testing.T) {
	text := refusal(t, unattachable(t, "3"), "vikunja_manage_labels",
		map[string]any{"action": "attach", "task_id": 7, "labels": []string{"a", "fresh"}})
	for _, part := range []string{"a were attached to DEMO-1", `the label \"fresh\" (id 3) was created, but attaching it failed`,
		`"attached":[{"id":1,"title":"a","created":false}]`} {
		if !strings.Contains(text, part) {
			t.Errorf("%s is missing in %s", part, text)
		}
	}
}

// attach and detach start from the labels that the call before them left.
func TestManageLabelsDecidesInTheTurn(t *testing.T) {
	var held atomic.Bool
	held.Store(true)
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "DELETE":
			time.Sleep(20 * time.Millisecond)
			held.Store(false)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "POST":
			held.Store(true)
			fmt.Fprint(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/api/v2/labels"):
			fmt.Fprint(w, `{"items":[{"id":5,"title":"docs"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case held.Load():
			fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[{"id":5,"title":"docs"}]}`)
		default:
			fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1"}`)
		}
	})
	docs := func(action string) call {
		return call{"vikunja_manage_labels", map[string]any{"action": action, "task_id": 7, "labels": []string{"docs"}}}
	}
	together(t, session, docs("detach"), docs("attach"))
	if !held.Load() {
		t.Error("the last call attached the label, and the task does not have it")
	}
}
