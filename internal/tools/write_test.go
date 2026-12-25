package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Calls that use a new label at the same time make it once.
func TestANewLabelIsMadeOnce(t *testing.T) {
	var made atomic.Int32
	var seen atomic.Bool // Vikunja shows a new label to other accounts when it is on a task.
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v2/labels":
			time.Sleep(20 * time.Millisecond)
			fmt.Fprintf(w, `{"id":%d,"title":"docs"}`, 4+made.Add(1))
		case r.Method == "POST":
			time.Sleep(20 * time.Millisecond)
			seen.Store(true)
			fmt.Fprint(w, `{}`)
		case strings.Contains(r.URL.Path, "/tasks/"):
			fmt.Fprintf(w, `{"id":%s,"project_id":3,"identifier":"DEMO-1"}`, path.Base(r.URL.Path))
		case r.Method == "GET" && seen.Load():
			fmt.Fprint(w, `{"items":[{"id":5,"title":"docs"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		default:
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		}
	})
	docs := func(id int) call {
		return call{"vikunja_update_task", map[string]any{"task_id": id, "labels": []string{"docs"}}}
	}
	together(t, session, docs(7), docs(8), docs(9)) // Calls for one task wait for each other anyway.
	if made.Load() != 1 {
		t.Errorf("the label was made %d times", made.Load())
	}
}

// Each call starts from the labels that the call before it left.
func TestLabelsAreDecidedInTheTurn(t *testing.T) {
	var lock sync.Mutex
	var held atomic.Bool
	held.Store(true)
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			time.Sleep(20 * time.Millisecond)
		}
		lock.Lock()
		defer lock.Unlock()
		const docs = `{"id":5,"title":"docs"}`
		switch {
		case r.Method == "DELETE" && !held.Swap(false):
			w.WriteHeader(http.StatusForbidden) // So does Vikunja for a label that is not on the task.
		case r.Method == "DELETE":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "POST":
			held.Store(true)
			fmt.Fprint(w, `{}`)
		case r.URL.Path == "/api/v2/labels":
			fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":1,"total_pages":1}`, docs)
		case held.Load():
			fmt.Fprintf(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[%s]}`, docs)
		default:
			fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1"}`)
		}
	})
	without := call{"vikunja_update_task", map[string]any{"task_id": 7, "remove_labels": []string{"docs"}}}
	with := call{"vikunja_update_task", map[string]any{"task_id": 7, "labels": []string{"docs"}}}
	together(t, session, without, without)
	held.Store(true)
	together(t, session, without, with)
	if !held.Load() {
		t.Error("the last call added the label, and the task does not have it")
	}
}

// Everybody sees a new label, so a call that could not attach it says that it is there.
func TestALabelThatIsNotAttachedIsNamed(t *testing.T) {
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/tasks/7/labels"):
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == "POST":
			fmt.Fprint(w, `{"id":5,"title":"docs"}`)
		case r.URL.Path == "/api/v2/labels":
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		default:
			fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1"}`)
		}
	})
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "vikunja_update_task", Arguments: map[string]any{"task_id": 7, "labels": []string{"docs"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(result.StructuredContent)
	if err != nil || !strings.Contains(string(got), `the label \"docs\" (id 5) was created`) || !strings.Contains(string(got), `"code":"http_500"`) {
		t.Errorf("got %s and %v", got, err)
	}
}

// The task is there when a later step fails, so a second call would make it twice. The error says so
// when it matters, and the descriptions of the tools do not.
func TestAFailedFinishSaysNotToRepeat(t *testing.T) {
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/labels"):
			w.WriteHeader(http.StatusInternalServerError)
		case r.URL.Path == "/api/v2/labels":
			fmt.Fprint(w, `{"items":[{"id":5,"title":"bug"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case r.URL.Path == "/api/v2/projects/3":
			fmt.Fprint(w, `{"id":3,"title":"Demo"}`)
		case r.Method == "POST" || r.URL.Path == "/api/v2/tasks/7":
			fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1"}`)
		default:
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		}
	})
	for tool, arguments := range map[string]map[string]any{
		"vikunja_create_task": {"project": 3, "title": "Water", "labels": []string{"bug"}},
		"vikunja_file_bug": {"project": 3, "component": "pump", "summary": "it leaks", "severity": "P2",
			"evidence": "A puddle.", "impact": "Wet floor.", "fix": "A new seal.", "found_while": "Watering."},
	} {
		text := refusal(t, session, tool, arguments)
		for _, part := range []string{`"task_id":7`, "Do not create it again"} {
			if !strings.Contains(text, part) {
				t.Errorf("%s: %q is missing in %s", tool, part, text)
			}
		}
	}
}

func TestAMissingProjectIsMadeOnce(t *testing.T) {
	var made atomic.Int32
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v2/projects":
			time.Sleep(20 * time.Millisecond)
			fmt.Fprintf(w, `{"id":%d,"title":"Garden"}`, 4+made.Add(1))
		case r.URL.Path == "/api/v2/projects" && made.Load() > 0:
			fmt.Fprint(w, `{"items":[{"id":5,"title":"Garden"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case r.URL.Path == "/api/v2/projects":
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		default:
			fmt.Fprint(w, `{"id":7,"project_id":5,"identifier":"GARDEN-1"}`)
		}
	})
	water := call{"vikunja_create_task", map[string]any{"title": "Water", "project": "Garden", "create_project_if_missing": true}}
	together(t, session, water, water, water)
	if made.Load() != 1 {
		t.Errorf("the project was made %d times", made.Load())
	}
}

// A name that became a part of another title during the call is no name for a new project.
func TestAMissingProjectIsNoPartOfANewOne(t *testing.T) {
	var made atomic.Int32
	making := make(chan struct{}, 2)
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v2/projects":
			making <- struct{}{}
			time.Sleep(40 * time.Millisecond)
			made.Add(1)
			fmt.Fprint(w, `{"id":5,"title":"Garden north"}`)
		case r.URL.Path == "/api/v2/projects" && made.Load() > 0:
			fmt.Fprint(w, `{"items":[{"id":5,"title":"Garden north"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case r.URL.Path == "/api/v2/projects":
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		default:
			fmt.Fprint(w, `{"id":7,"project_id":5,"identifier":"GARDEN-1"}`)
		}
	})
	water := func(project string) (*mcp.CallToolResult, error) {
		return session.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "vikunja_create_task", Arguments: map[string]any{"title": "Water", "project": project, "create_project_if_missing": true},
		})
	}
	var running sync.WaitGroup
	running.Go(func() {
		if result, err := water("Garden north"); err != nil || result.IsError {
			t.Errorf("got %+v and %v", result, err)
		}
	})
	<-making
	if result, err := water("Garden"); err != nil || !result.IsError {
		t.Errorf("got %+v and %v, want a refusal", result, err)
	}
	running.Wait()
	if made.Load() != 1 {
		t.Errorf("%d projects were made", made.Load())
	}
}

// oneTask is a Vikunja with one task and the lanes P1 and P2. A write lands some time after its
// request, and one whose body contains late lands last.
type oneTask struct {
	lock   sync.Mutex
	fields map[string]any
	late   string
}

func (o *oneTask) field(name string) any {
	o.lock.Lock()
	defer o.lock.Unlock()
	return o.fields[name]
}

func (o *oneTask) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	content, _ := io.ReadAll(r.Body)
	switch strings.TrimPrefix(r.URL.Path, "/api/v2") {
	case "/projects/3/views":
		fmt.Fprint(w, `{"items":[{"id":9,"view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		return
	case "/projects/3/views/9/buckets/tasks":
		fmt.Fprint(w, `{"items":[{"id":1,"title":"P1"},{"id":2,"title":"P2"}]}`)
		return
	}
	if r.Method != "GET" {
		time.Sleep(30 * time.Millisecond)
		if strings.Contains(string(content), o.late) {
			time.Sleep(60 * time.Millisecond)
		}
	}
	o.lock.Lock()
	defer o.lock.Unlock()
	if r.Method != "GET" {
		_ = json.Unmarshal(content, &o.fields) // The test then misses the change.
	}
	_ = json.MarshalWrite(w, o.fields)
}

// A lane is two writes, and nobody asked for the lane of one call with the priority of another one.
func TestALaneKeepsItsPriority(t *testing.T) {
	stored := &oneTask{late: `"bucket_id":1`, fields: map[string]any{
		"id": 7, "project_id": 3, "identifier": "DEMO-1", "labels": []any{map[string]any{"id": 4, "title": "bug"}},
	}}
	session := connected(t, nil, stored.ServeHTTP)
	together(t, session,
		call{"vikunja_update_task", map[string]any{"task_id": 7, "lane": "P1"}},
		call{"vikunja_update_task", map[string]any{"task_id": 7, "lane": "P2"}})
	if got := fmt.Sprint(stored.field("bucket_id"), stored.field("priority")); got != "1 3" && got != "2 2" {
		t.Errorf("the lane and the priority are %s", got)
	}
}

type call struct {
	tool      string
	arguments map[string]any
}

// together makes calls that overlap, and all have to succeed. A call starts when the one before it has
// sent something, and with the id of a task it has the turn of the task then.
func together(t *testing.T, session *mcp.ClientSession, calls ...call) {
	t.Helper()
	var running sync.WaitGroup
	for _, one := range calls {
		before := requests.Load()
		var ended atomic.Bool
		running.Go(func() {
			defer ended.Store(true)
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: one.tool, Arguments: one.arguments})
			if err != nil || result.IsError {
				t.Errorf("got %+v and %v", result, err)
			}
		})
		for requests.Load() == before && !ended.Load() {
			time.Sleep(time.Millisecond)
		}
	}
	running.Wait()
}

// Another caller can find a new bug before it is in its lane, and the lane that this caller wants counts.
func TestAMoveWaitsForTheLaneOfANewBug(t *testing.T) {
	var lock sync.Mutex
	var lanes []string
	filed := make(chan struct{})
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		const list = `{"items":[%s],"page":1,"per_page":50,"total":1,"total_pages":1}`
		switch route := strings.TrimPrefix(r.URL.Path, "/api/v2"); {
		case route == "/tasks/9/labels":
			close(filed)
			time.Sleep(50 * time.Millisecond)
			fmt.Fprint(w, `{}`)
		case r.Method == "PUT":
			lock.Lock()
			defer lock.Unlock()
			lanes = append(lanes, path.Base(path.Dir(route)))
			fmt.Fprint(w, `{}`)
		case route == "/labels":
			fmt.Fprintf(w, list, `{"id":5,"title":"bug"}`)
		case route == "/projects":
			fmt.Fprintf(w, list, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
		case route == "/projects/3":
			fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
		case route == "/projects/3/views":
			fmt.Fprintf(w, list, `{"id":8,"view_kind":"kanban"}`)
		case route == "/projects/3/views/8/buckets/tasks":
			fmt.Fprint(w, `{"items":[{"id":1,"title":"P1"},{"id":2,"title":"Doing"}]}`)
		case route == "/projects/3/tasks" && r.Method == "GET":
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		default:
			fmt.Fprint(w, `{"id":9,"project_id":3,"identifier":"DEMO-9"}`)
		}
	})
	var filing sync.WaitGroup
	filing.Go(func() {
		together(t, session, call{"vikunja_file_bug", map[string]any{
			"project": 3, "component": "importer", "summary": "fails", "severity": "P1", "evidence": "e", "impact": "i", "fix": "f", "found_while": "w",
		}})
	})
	<-filed
	together(t, session, call{"vikunja_move_task", map[string]any{"task_id": 9, "project": 3, "lane": "Doing"}})
	filing.Wait()
	if got := strings.Join(lanes, " "); got != "1 2" {
		t.Errorf("the lanes of the task were %s", got)
	}
}
