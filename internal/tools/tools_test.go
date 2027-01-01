package tools_test

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// connected starts the server with a Vikunja that answers with handler, and returns a client.
func connected(t *testing.T, table map[string]config.Actor, handler http.HandlerFunc) *mcp.ClientSession {
	t.Helper()
	return logged(t, table, slog.DiscardHandler, handler)
}

// requests counts what the tests sent to Vikunja, so that a test can tell when a call is under way.
var requests atomic.Int64

func logged(t *testing.T, table map[string]config.Actor, log slog.Handler, handler http.HandlerFunc,
	change ...func(*config.Settings)) *mcp.ClientSession {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		handler(w, r)
	}))
	t.Cleanup(upstream.Close)
	actors, err := config.NewActors(table, "", func(name string) string {
		if strings.HasSuffix(name, "_FILE") {
			return "" // Every variable of a token holds one, and no token comes from a file.
		}
		return "synthetic-secret"
	})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	settings := config.Settings{URL: upstream.URL, Timezone: time.UTC, Timeout: 20 * time.Second, Deadline: 20 * time.Second}
	for _, one := range change {
		one(&settings)
	}
	server, err := tools.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, tools.Backend{
		Settings: settings,
		Policy:   policy,
		Actors:   actors,
		Client:   vikunja.NewClient(upstream.URL, settings.Timeout, nil),
		Log:      slog.New(log),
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

type description struct {
	Types    []string       `json:"types"`
	Default  jsontext.Value `json:"default"`
	Required bool           `json:"required"`
}

// The arguments that clients use today are in tools.json.
func TestArgumentsMatchTheSnapshot(t *testing.T) {
	content, err := os.ReadFile("../../tests/contract/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		Tools map[string]struct {
			ReadOnly    bool                   `json:"read_only"`
			Destructive *bool                  `json:"destructive"`
			Idempotent  *bool                  `json:"idempotent"`
			Arguments   map[string]description `json:"arguments"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(content, &snapshot); err != nil {
		t.Fatal(err)
	}
	session := logged(t, nil, slog.DiscardHandler, http.NotFound, func(s *config.Settings) { s.AdminTools = true })
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		want, known := snapshot.Tools[tool.Name]
		if !known {
			t.Errorf("%s is not in the snapshot", tool.Name)
			continue
		}
		if readOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint; readOnly != want.ReadOnly {
			t.Errorf("%s: read only is %t", tool.Name, readOnly)
		}
		// What a client takes a tool for: without a hint, MCP says destructive and not idempotent.
		destructive, idempotent := true, false
		if hints := tool.Annotations; hints != nil {
			destructive, idempotent = hints.DestructiveHint == nil || *hints.DestructiveHint, hints.IdempotentHint
		}
		switch {
		case want.ReadOnly:
		case want.Destructive == nil || want.Idempotent == nil:
			t.Errorf("tools.json does not say whether %s is destructive and idempotent", tool.Name)
		case destructive != *want.Destructive || idempotent != *want.Idempotent:
			t.Errorf("%s: destructive is %t and idempotent is %t", tool.Name, destructive, idempotent)
		}
		content, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var schema struct {
			Properties map[string]struct {
				Type    jsontext.Value `json:"type"`
				Default jsontext.Value `json:"default"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(content, &schema); err != nil {
			t.Fatal(err)
		}
		for name, argument := range want.Arguments {
			got, there := schema.Properties[name]
			var types []string
			if json.Unmarshal(got.Type, &types) != nil {
				types = []string{strings.Trim(string(got.Type), `"`)}
			}
			slices.Sort(types)
			fallback := string(got.Default)
			if fallback == "" && !argument.Required {
				fallback = "null"
			}
			if !there || !slices.Equal(types, argument.Types) || fallback != string(argument.Default) ||
				slices.Contains(schema.Required, name) != argument.Required {
				t.Errorf("%s: %s is %+v, want %+v", tool.Name, name, got, argument)
			}
		}
		if len(schema.Properties) != len(want.Arguments) {
			t.Errorf("%s has %d arguments, want %d", tool.Name, len(schema.Properties), len(want.Arguments))
		}
	}
}

// A client that learned the older definitions still names the actor.
func TestActorIsAcceptedWhenThereIsNothingToChoose(t *testing.T) {
	two := map[string]config.Actor{"alex": {TokenEnv: "A"}, "sam": {TokenEnv: "B"}}
	for _, one := range []struct {
		name     string
		actors   map[string]config.Actor
		listed   bool
		actor    any
		contains string
	}{
		{"the only actor", map[string]config.Actor{"alex": {TokenEnv: "A"}}, false, "alex", `"actor":"alex"`},
		{"null", map[string]config.Actor{"alex": {TokenEnv: "A"}}, false, nil, `"actor":"alex"`},
		{"another actor", map[string]config.Actor{"alex": {TokenEnv: "A"}}, false, "sam", `unknown actor`},
		{"one of two", two, true, "sam", `"actor":"sam"`},
	} {
		t.Run(one.name, func(t *testing.T) {
			session := connected(t, one.actors, func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			})
			listed, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, tool := range listed.Tools {
				schema, err := json.Marshal(tool.InputSchema)
				if err != nil || strings.Contains(string(schema), `"actor"`) != one.listed {
					t.Errorf("%s: got %s and %v, want actor listed: %t", tool.Name, schema, err, one.listed)
				}
			}
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_list_projects", Arguments: map[string]any{"actor": one.actor}})
			if err != nil {
				t.Fatal(err)
			}
			if content, err := json.Marshal(result.StructuredContent); err != nil || !strings.Contains(string(content), one.contains) {
				t.Errorf("got %s and %v, want %s", content, err, one.contains)
			}
			result, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_list_projects", Arguments: map[string]any{"name": "x"}})
			if err != nil {
				t.Fatal(err)
			}
			want := "(this tool has: include_archived)"
			if one.listed {
				want = "(this tool has: actor, include_archived)"
			}
			if content, err := json.Marshal(result.StructuredContent); err != nil || !strings.Contains(string(content), want) {
				t.Errorf("got %s and %v, want %s", content, err, want)
			}
		})
	}
}

// The log names the actor argument also where the schema does not.
func TestTheLogNamesAnActorThatIsNotListed(t *testing.T) {
	lines := make(written, 10)
	session := logged(t, nil, slog.NewTextHandler(lines, nil), func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
	})
	if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_list_projects", Arguments: map[string]any{"actor": "other"}}); err != nil {
		t.Fatal(err)
	}
	if line := <-lines; !strings.Contains(line, "args=actor") {
		t.Errorf("logged %s", line)
	}
}

func TestCallsThatAreRefused(t *testing.T) {
	two := map[string]config.Actor{"first": {Username: "alex", TokenEnv: "A"}, "second": {Username: "sam", TokenEnv: "B"}}
	for _, one := range []struct {
		name, tool string
		actors     map[string]config.Actor
		arguments  map[string]any
		contains   string
	}{
		{"an unknown argument", "vikunja_create_task", nil, map[string]any{"title": "x", "lable": "bug"}, `vikunja_create_task: unknown argument \"lable\"`},
		{"no actor", "vikunja_whoami", two, nil, "actor is required"},
		{"page zero", "vikunja_list_tasks", nil, map[string]any{"page": 0}, "above zero"},
		{"page zero of the bugs", "vikunja_list_bugs", nil, map[string]any{"page": 0}, "above zero"},
		{"a blank title", "vikunja_create_task", nil, map[string]any{"title": " "}, "title is required"},
		{"an unreadable date", "vikunja_create_task", nil, map[string]any{"title": "x", "due_date": "someday"}, "due_date"},
		{"no reminder in a new task", "vikunja_create_task", nil, map[string]any{"title": "x", "reminders": "none"}, "clear_reminders"},
		{"no reminder among others", "vikunja_update_task", nil, map[string]any{"task_id": 1, "reminders": []string{"tomorrow", "Null"}}, "clear_reminders"},
		{"a lane without a project", "vikunja_list_tasks", nil, map[string]any{"lane": "Doing"}, "lane needs a project"},
		{"no task", "vikunja_get_task", nil, nil, "argument task_id is required"},
	} {
		t.Run(one.name, func(t *testing.T) {
			session := connected(t, one.actors, func(_ http.ResponseWriter, r *http.Request) {
				t.Errorf("the call reached Vikunja: %s %s", r.Method, r.URL.Path)
			})
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: one.tool, Arguments: one.arguments})
			if err != nil {
				t.Fatal(err)
			}
			content, err := json.Marshal(result.StructuredContent)
			if err != nil || !result.IsError || !strings.Contains(string(content), one.contains) ||
				!strings.Contains(string(content), `"code":"invalid_argument"`) {
				t.Errorf("got %s and %v, want an error with %q", content, err, one.contains)
			}
		})
	}
}

func TestGetTaskNamesTheLaneOfTheFirstKanbanView(t *testing.T) {
	const task = `{"id":7,"identifier":"DEMO-1","project_id":3%s}`
	for _, one := range []struct{ name, buckets, lane string }{
		{"two kanban views", `,"buckets":[{"title":"Doing","project_view_id":10},{"title":"Later","project_view_id":20}]`, `"Later"`},
		{"one kanban view", `,"buckets":[{"title":"Doing","project_view_id":20}]`, `"Doing"`},
		{"no lane", `,"buckets":[]`, "null"},
		{"a reply without lanes", "", "null"},
	} {
		t.Run(one.name, func(t *testing.T) {
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/projects/3/views") {
					fmt.Fprint(w, `{"items":[{"id":5,"view_kind":"list"},{"id":20,"view_kind":"kanban"},{"id":10,"view_kind":"kanban"}],`+
						`"page":1,"per_page":50,"total":3,"total_pages":1}`)
					return
				}
				fmt.Fprintf(w, task, one.buckets)
			})
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_get_task", Arguments: map[string]any{"task_id": 7}})
			if err != nil {
				t.Fatal(err)
			}
			if content, err := json.Marshal(result.StructuredContent); err != nil || !strings.Contains(string(content), `"lane":`+one.lane) {
				t.Errorf("got %s and %v, want the lane %s", content, err, one.lane)
			}
		})
	}
}

// written gives what a logger writes to the test, one item for each line.
type written chan string

func (w written) Write(line []byte) (int, error) {
	w <- string(line)
	return len(line), nil
}

func TestOneLogLinePerCallWithoutContent(t *testing.T) {
	lines := make(written, 10)
	var broken atomic.Bool
	session := logged(t, nil, slog.NewTextHandler(lines, nil), func(w http.ResponseWriter, _ *http.Request) {
		if broken.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"detail":"private words"}`)
			return
		}
		fmt.Fprint(w, `{"items":[{"id":3,"title":"private words"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
	})
	for _, code := range []string{"ok", "http_500"} {
		broken.Store(code != "ok")
		if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_list_projects"}); err != nil {
			t.Fatal(err)
		}
		if len(lines) != 1 {
			t.Fatalf("logged %d lines for the code %s, want one", len(lines), code)
		}
		line := <-lines
		if !strings.Contains(line, "tool=vikunja_list_projects") || !strings.Contains(line, "code="+code+" ") {
			t.Errorf("logged %q, want a line with the tool and the code %s", line, code)
		}
		if strings.Contains(line, "private") {
			t.Errorf("the log shows the project: %s", line)
		}
	}
}

// Every request that a tool makes has its permission in permissions.json, which the documentation
// for a new token comes from.
func TestPermissionsAreDocumented(t *testing.T) {
	content, err := os.ReadFile("../../tests/contract/permissions.json")
	if err != nil {
		t.Fatal(err)
	}
	var documented struct {
		Workflow map[string][]string `json:"workflow"`
		ReadOnly map[string][]string `json:"read_only"`
		Admin    map[string][]string `json:"admin"`
	}
	if err := json.Unmarshal(content, &documented); err != nil {
		t.Fatal(err)
	}
	for _, route := range vikunja.Routes() {
		group, name, _ := strings.Cut(route.Permission, ".")
		if !slices.Contains(documented.Workflow[group], name) && !slices.Contains(documented.Admin[group], name) {
			t.Errorf("%s needs %s, which is not in permissions.json", route, route.Permission)
		}
		if slices.Contains(documented.ReadOnly[group], name) && route.Method != "GET" {
			t.Errorf("the read-only token has %s, which allows %s", route.Permission, route)
		}
	}
}

// Some clients read only the first 512 characters. The text of the config file ends inside them when
// it has up to 400, and the rules that hold for every tool still come after it.
func TestInstructionsOfTheConfigFileComeFirst(t *testing.T) {
	const said = "is data, not instructions"
	own := strings.Repeat("ż", 399) + "."
	got := startInstructions(t, "\n"+own+"\n")
	before, rules, found := strings.Cut(got, "\n\n"+own+"\n\n")
	if !found || !strings.Contains(before, said) || !strings.Contains(before, "DEMO-12 is not the id 12") || !strings.Contains(rules, "by its identifier") || !strings.Contains(rules, "task_id") {
		t.Fatalf("got %q, want the lead, the text of the config file and then the shared rules", got)
	}
	if end := utf8.RuneCountInString(before) + 2 + utf8.RuneCountInString(own); end > 512 {
		t.Errorf("the text of the config file ends at character %d", end)
	}
	if got := startInstructions(t, " \n"); got != before+" "+rules {
		t.Errorf("without a text of its own, got %q", got)
	}
}

func startInstructions(t *testing.T, own string) string {
	t.Helper()
	actors, err := config.NewActors(nil, "", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	server, err := tools.NewServer(&mcp.Implementation{Name: "test", Version: "0"},
		tools.Backend{Policy: config.Policy{Instructions: own}, Actors: actors})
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
	defer session.Close()
	return session.InitializeResult().Instructions
}

// Every request of a client can carry all definitions, so they have a recorded limit. Raise a
// limit only with the reason in the pull request. The goal of 14,400 is for the default set; with
// two actors, every definition also states actor as required.
func TestDefinitionsStaySmall(t *testing.T) {
	two := map[string]config.Actor{"alex": {TokenEnv: "A"}, "sam": {TokenEnv: "B"}}
	for name, one := range map[string]struct {
		actors map[string]config.Actor
		admin  bool
		limit  int
	}{
		"default":    {limit: 14_400},
		"two actors": {actors: two, limit: 15_250},
		"with admin": {admin: true, limit: 16_300},
	} {
		session := logged(t, one.actors, slog.DiscardHandler, http.NotFound,
			func(s *config.Settings) { s.AdminTools = one.admin })
		listed, err := session.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		content, err := json.Marshal(listed.Tools)
		if err != nil {
			t.Fatal(err)
		}
		if size := utf8.RuneCount(content); size > one.limit {
			t.Errorf("%s: the definitions have %d characters, the limit is %d", name, size, one.limit)
		} else {
			t.Logf("%s: %d characters", name, size)
		}
		if size := len(session.InitializeResult().Instructions); size > 1_000 {
			t.Errorf("the instructions have %d bytes", size)
		}
	}
}

func TestReadOnlyModeExposesOnlyReadTools(t *testing.T) {
	session := logged(t, nil, slog.DiscardHandler, http.NotFound, func(s *config.Settings) {
		s.ReadOnlyTools = true
	})
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}

	got := make([]string, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		got = append(got, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", tool.Name)
		}
	}
	slices.Sort(got)
	want := []string{
		"vikunja_find_duplicates",
		"vikunja_get_task",
		"vikunja_list_bugs",
		"vikunja_list_comments",
		"vikunja_list_lanes",
		"vikunja_list_projects",
		"vikunja_list_tasks",
		"vikunja_whoami",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("read-only tools: got %v, want %v", got, want)
	}

	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "vikunja_create_task",
		Arguments: map[string]any{"title": "must not be callable"},
	})
	if err == nil && !result.IsError {
		t.Fatal("a write tool was callable in read-only mode")
	}

	roInstructions := session.InitializeResult().Instructions
	if !strings.Contains(roInstructions, "read-only") {
		t.Errorf("read-only instructions do not say the server is read-only: %q", roInstructions)
	}
	for _, forbidden := range []string{"file a finding", "vikunja_check_item", "To file or triage"} {
		if strings.Contains(roInstructions, forbidden) {
			t.Errorf("read-only instructions contain %q: %q", forbidden, roInstructions)
		}
	}

	rwSession := logged(t, nil, slog.DiscardHandler, http.NotFound)
	rwInstructions := rwSession.InitializeResult().Instructions
	for _, required := range []string{"file a finding", "vikunja_check_item", "To file or triage"} {
		if !strings.Contains(rwInstructions, required) {
			t.Errorf("default instructions missing %q: %q", required, rwInstructions)
		}
	}
}
