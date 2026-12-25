package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Every tick replaces the whole description, so calls that tick at the same time must not write over
// each other.
func TestParallelTicksAreAllKept(t *testing.T) {
	var lock sync.Mutex
	stored, version := "<ul data-type=\"taskList\">", 1
	for i := range 4 {
		stored += fmt.Sprintf(`<li data-type="taskItem" data-checked="false"><p>Step %d</p></li>`, i)
	}
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PATCH" {
			var body struct{ Description string }
			if err := json.UnmarshalRead(r.Body, &body, json.MatchCaseInsensitiveNames(true)); err != nil {
				t.Error(err)
			}
			time.Sleep(20 * time.Millisecond)
			lock.Lock()
			stored = body.Description
			version++
			lock.Unlock()
		}
		lock.Lock()
		defer lock.Unlock()
		fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","updated":"v%d","description":%q}`, version, stored)
	})
	var calls sync.WaitGroup
	for i := range 4 {
		calls.Go(func() {
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_check_item", Arguments: map[string]any{"task_id": 7, "item": i}})
			if err != nil || result.IsError {
				t.Errorf("got %+v and %v", result, err)
			}
		})
	}
	calls.Wait()
	lock.Lock()
	defer lock.Unlock()
	if ticked := strings.Count(stored, `data-checked="true"`); ticked != 4 {
		t.Errorf("%d of 4 ticks are there: %s", ticked, stored)
	}
}

// A tick starts from the stored description, so a new one must not land in between and be lost.
func TestATickKeepsANewDescription(t *testing.T) {
	stored := &oneTask{late: `data-checked=\"true`, fields: map[string]any{
		"id": 7, "identifier": "DEMO-1", "description": `<ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p>One</p></li></ul>`,
	}}
	together(t, connected(t, nil, stored.ServeHTTP),
		call{"vikunja_check_item", map[string]any{"task_id": 7, "item": 0}},
		call{"vikunja_update_task", map[string]any{"task_id": 7, "description": "The new plan", "replace_checklist": true}})
	if got := fmt.Sprint(stored.field("description")); !strings.Contains(got, "The new plan") {
		t.Errorf("the description is %s", got)
	}
}

// Vikunja reads a task, changes the named fields and writes all of it, so completing takes a turn too.
func TestCompletingKeepsATick(t *testing.T) {
	const open = `<ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p>One</p></li></ul>`
	for _, late := range []string{`"done"`, "data-checked"} {
		var lock sync.Mutex
		stored := map[string]any{"id": 7, "identifier": "DEMO-1", "description": open, "done": false}
		session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
			content, _ := io.ReadAll(r.Body)
			lock.Lock()
			defer lock.Unlock()
			if r.Method == "PATCH" {
				merged := maps.Clone(stored)
				_ = json.Unmarshal(content, &merged) // The test then misses the change.
				lock.Unlock()
				time.Sleep(30 * time.Millisecond)
				if strings.Contains(string(content), late) {
					time.Sleep(60 * time.Millisecond)
				}
				lock.Lock()
				stored = merged
			}
			_ = json.MarshalWrite(w, stored)
		})
		together(t, session,
			call{"vikunja_check_item", map[string]any{"task_id": 7, "item": 0}},
			call{"vikunja_complete_task", map[string]any{"task_id": 7}})
		if stored["done"] != true || !strings.Contains(fmt.Sprint(stored["description"]), `data-checked="true"`) {
			t.Errorf("with a late %s the task is %v", late, stored)
		}
	}
}

// Adding looks at who has the task, so another call must not replace the people in between.
func TestAssigningTakesTurns(t *testing.T) {
	var lock sync.Mutex
	replaced, people := make(chan struct{}), map[int]bool{1: true}
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v2")
		switch {
		case path == "/projects/3/users/search":
			fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"},{"id":2,"username":"sam"},{"id":3,"username":"kim"}],"page":1,"per_page":50,"total":3,"total_pages":1}`)
			return
		case r.Method == "PUT":
			time.Sleep(20 * time.Millisecond)
			lock.Lock()
			people = map[int]bool{3: true}
			lock.Unlock()
			close(replaced)
		case r.Method == "POST":
			select { // Without turns the other call is faster.
			case <-replaced:
			case <-time.After(100 * time.Millisecond):
			}
			var body struct {
				ID int `json:"user_id"`
			}
			if err := json.UnmarshalRead(r.Body, &body); err != nil {
				t.Error(err)
			}
			lock.Lock()
			people[body.ID] = true
			lock.Unlock()
		}
		lock.Lock()
		defer lock.Unlock()
		held := []map[string]int{}
		for id := range people {
			held = append(held, map[string]int{"id": id})
		}
		_ = json.MarshalWrite(w, map[string]any{"id": 7, "project_id": 3, "identifier": "DEMO-1", "assignees": held})
	})
	together(t, session,
		call{"vikunja_assign", map[string]any{"task_id": 7, "usernames": []string{"alex", "sam"}}},
		call{"vikunja_assign", map[string]any{"task_id": 7, "usernames": []string{"kim"}, "mode": "set"}})
	if people[1] != people[2] {
		t.Errorf("one call added two people, and one of them is there: %v", people)
	}
}

// Adding skips a person who has the task, and that has to be true when it is the turn of the call.
func TestAddingLooksAgainInItsTurn(t *testing.T) {
	var lock sync.Mutex
	replacing, people := make(chan struct{}), map[int]bool{1: true}
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/users/search"):
			fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"},{"id":3,"username":"kim"}],"page":1,"per_page":50,"total":2,"total_pages":1}`)
			return
		case r.Method == "PUT":
			close(replacing)
			time.Sleep(40 * time.Millisecond) // Without turns the second call reads the task now.
			lock.Lock()
			people = map[int]bool{3: true}
			lock.Unlock()
		case r.Method == "POST":
			lock.Lock()
			people[1] = true
			lock.Unlock()
		}
		lock.Lock()
		defer lock.Unlock()
		held := []map[string]int{}
		for id := range people {
			held = append(held, map[string]int{"id": id})
		}
		_ = json.MarshalWrite(w, map[string]any{"id": 7, "project_id": 3, "identifier": "DEMO-1", "assignees": held})
	})
	var calls sync.WaitGroup
	calls.Go(func() {
		together(t, session, call{"vikunja_assign", map[string]any{"task_id": 7, "usernames": []string{"kim"}, "mode": "set"}})
	})
	select {
	case <-replacing:
	case <-time.After(5 * time.Second):
		t.Fatal("the first call has replaced nobody")
	}
	together(t, session, call{"vikunja_assign", map[string]any{"task_id": 7, "usernames": []string{"alex"}}})
	calls.Wait()
	if !people[1] || !people[3] {
		t.Errorf("the people are %v, want both", people)
	}
}

// A caller who repeats the call would write the comment twice, so the error says that it is there.
func TestCompleteSaysThatTheCommentIsWritten(t *testing.T) {
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PATCH" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1"}`)
	})
	text := refusal(t, session, "vikunja_complete_task", map[string]any{"task_id": 7, "comment": "Shipped"})
	for _, part := range []string{"DEMO-1 was changed (comment)", `"failed_step":"done"`, `"task_id":7`, `"comment_id":7`, "only what is missing"} {
		if !strings.Contains(text, part) {
			t.Errorf("%s is missing in %s", part, text)
		}
	}
}

// Somebody else opens the item again after the first write of a tick.
func TestATickSaysWhatIsWritten(t *testing.T) {
	const open = `<ul data-type=\"taskList\"><li data-type=\"taskItem\" data-checked=\"false\"><p>One</p></li></ul>`
	for _, one := range []struct {
		name   string
		writes int32 // Those that Vikunja accepts.
		parts  []string
	}{
		{"the first write is refused", 0, []string{`"code":"http_403"`, `"write":"refused"`}},
		{"the second write is refused", 1, []string{`"code":"http_403"`, "DEMO-1 was changed", `"task_id":7`, `"failed_step":"item"`, `"write":"maybe_made"`}},
		{"no write stays", 9, []string{`"code":"conflict"`, "was written", `"task_id":7`, `"failed_step":"item"`, `"write":"maybe_made"`}},
	} {
		t.Run(one.name, func(t *testing.T) {
			var writes atomic.Int32
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "PATCH" && writes.Add(1) > one.writes {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","description":"%s"}`, open)
			})
			text := refusal(t, session, "vikunja_check_item", map[string]any{"task_id": 7, "item": 0})
			for _, part := range one.parts {
				if !strings.Contains(text, part) {
					t.Errorf("%s is missing in %s", part, text)
				}
			}
			if one.writes == 0 && strings.Contains(text, "failed_step") {
				t.Errorf("nothing was written, but the error is %s", text)
			}
		})
	}
}

// Only the person with the other spelling can still see the project, so the search finds nobody else once
// the first call has removed the one that is meant. That is why the tool is not marked idempotent.
func TestARepeatedRemoveCanTakeAnotherSpelling(t *testing.T) {
	people := []string{`{"id":1,"username":"alex"}`, `{"id":2,"username":"Alex"}`}
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "DELETE":
			people = slices.DeleteFunc(people, func(one string) bool {
				return strings.HasPrefix(one, `{"id":`+path.Base(r.URL.Path)+`,`)
			})
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/users/search"):
			fmt.Fprint(w, `{"items":[{"id":2,"username":"Alex"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		default:
			fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":1,"assignees":[%s]}`, strings.Join(people, ","))
		}
	})
	for left := 1; left >= 0; left-- {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_assign",
			Arguments: map[string]any{"task_id": 7, "usernames": []string{"alex"}, "mode": "remove"}})
		if err != nil || result.IsError {
			t.Fatalf("got %+v and %v", result, err)
		}
		if len(people) != left {
			t.Fatalf("%v have the task, want %d", people, left)
		}
	}
}

func refusal(t *testing.T, session *mcp.ClientSession, tool string, arguments map[string]any) string {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("accepted: %+v", result)
	}
	var text strings.Builder
	for _, one := range result.Content {
		if part, ok := one.(*mcp.TextContent); ok {
			text.WriteString(part.Text)
		}
	}
	return text.String()
}
