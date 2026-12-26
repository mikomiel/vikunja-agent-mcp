package tools_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Two calls that name the same tasks in another order would wait for each other for ever if one of them
// kept the turn of a task while it waits for the next one.
func TestCallsForSeveralTasksDoNotBlockEachOther(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Millisecond)
		fmt.Fprintf(w, `{"id":%s,"project_id":3,"identifier":"DEMO-%[1]s"}`, path.Base(r.URL.Path))
	})
	var running sync.WaitGroup
	for _, tasks := range [][]int{{1, 2, 3}, {3, 2, 1}, {2, 3, 1}} {
		running.Go(func() {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{
				Name: "vikunja_update_task", Arguments: map[string]any{"task_id": tasks, "priority": 2},
			})
			if err != nil || result.IsError {
				t.Errorf("got %+v and %v", result, err)
			}
		})
	}
	running.Wait()
}

// Every task is read before the first write, and the tasks change one after the other, in the order of
// the call.
func TestSeveralTasksAreCheckedBeforeTheFirstWrite(t *testing.T) {
	var lock sync.Mutex
	var made []string
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		id := path.Base(r.URL.Path)
		lock.Lock()
		defer lock.Unlock()
		made = append(made, r.Method+" "+id)
		fmt.Fprintf(w, `{"id":%s,"project_id":3,"identifier":"DEMO-%[1]s"}`, id)
	})
	together(t, session, call{"vikunja_update_task", map[string]any{"task_id": "3, 1, 2", "priority": 2}})
	want := strings.Fields("GET 3 GET 1 GET 2 GET 3 PATCH 3 GET 3 GET 1 PATCH 1 GET 1 GET 2 PATCH 2 GET 2")
	if got := strings.Fields(strings.Join(made, " ")); !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// A task that repeats every month has no interval, and the lane for closed tasks gives it its next dates.
func TestSeveralTasksThatRepeatMonthlyAreNotClosedByALane(t *testing.T) {
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch route := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
		case r.Method != "GET":
			t.Errorf("wrote %s %s", r.Method, route)
		case route == "/projects/3/views":
			fmt.Fprint(w, `{"items":[{"id":9,"view_kind":"kanban","done_bucket_id":1}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case route == "/projects/3/views/9/buckets/tasks":
			fmt.Fprint(w, `{"items":[{"id":1,"title":"Done"}]}`)
		case route == "/tasks/8":
			fmt.Fprint(w, `{"id":8,"project_id":3,"identifier":"DEMO-8","repeat_mode":1}`)
		default:
			fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-7"}`)
		}
	})
	text := refusal(t, session, "vikunja_update_task", map[string]any{"task_id": []int{7, 8}, "lane": "Done"})
	if !strings.Contains(text, "because of 8") || !strings.Contains(text, "repeats") {
		t.Errorf("got %s", text)
	}
}
