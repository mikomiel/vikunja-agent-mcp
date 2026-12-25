package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

// Vikunja keeps the description of a project and of a team as HTML.
func TestAdminDescriptionsAreWrittenAsHTML(t *testing.T) {
	const typed = "Use <sample> here\n\n- a\n- b"
	const stored = "<p>Use &lt;sample&gt; here</p><ul><li>a</li><li>b</li></ul>"
	for tool, arguments := range map[string]map[string]any{
		"vikunja_create_project": {"title": "Demo", "description": typed},
		"vikunja_manage_team":    {"action": "create", "team": "Builders", "description": typed},
	} {
		t.Run(tool, func(t *testing.T) {
			sent := make(chan string, 1)
			session := logged(t, nil, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
				var written struct {
					Description string `json:"description"`
				}
				if err := json.UnmarshalRead(r.Body, &written); err != nil {
					t.Error(err)
				}
				sent <- written.Description
				reply := map[string]any{"id": 4, "title": "Demo", "name": "Builders", "description": written.Description}
				if err := json.MarshalWrite(w, reply); err != nil {
					t.Error(err)
				}
			}, func(s *config.Settings) { s.AdminTools = true })
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: arguments})
			if err != nil || result.IsError {
				t.Fatalf("got %+v and %v", result, err)
			}
			if got := <-sent; got != stored {
				t.Errorf("sent %q, want %q", got, stored)
			}
			// The reply shows Markdown, as a read does.
			reply := result.Content[0].(*mcp.TextContent).Text
			if strings.Contains(reply, "<ul>") || tool == "vikunja_create_project" && !strings.Contains(reply, "- a") {
				t.Errorf("got %s", reply)
			}
		})
	}
}

// A call cannot pass the white space at the end of a name, so it cannot tell two such teams apart.
func TestATeamThatANameCannotTellApartIsNotChanged(t *testing.T) {
	var writes atomic.Int32
	session := logged(t, nil, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			writes.Add(1)
		}
		fmt.Fprint(w, `{"items":[{"id":1,"name":"Design"},{"id":2,"name":"Design "}],`+
			`"page":1,"per_page":50,"total":2,"total_pages":1}`)
	}, func(s *config.Settings) { s.AdminTools = true })
	for _, action := range []string{"add_member", "remove_member"} {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_manage_team",
			Arguments: map[string]any{"action": action, "team": "Design ", "username": "sam"}})
		if err != nil || !result.IsError {
			t.Fatalf("%s: got %+v and %v", action, result, err)
		}
		if reply := result.Content[0].(*mcp.TextContent).Text; !strings.Contains(reply, "2 teams") {
			t.Errorf("%s: got %s", action, reply)
		}
	}
	if got := writes.Load(); got != 0 {
		t.Errorf("%d writes, want none", got)
	}
}

// A display name of an actor can be the username of another person, so it does not stand for one.
func TestAccessGoesToTheUsernameAsItIsWritten(t *testing.T) {
	sent := make(chan string, 1)
	session := logged(t, map[string]config.Actor{"first": {Username: "alice", DisplayName: "sam", TokenEnv: "FIRST"}},
		slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/projects"):
				fmt.Fprint(w, `{"items":[{"id":4,"title":"Demo"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == "GET":
				fmt.Fprint(w, `{"items":[{"id":1,"name":"Design"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == "DELETE":
				sent <- path.Base(r.URL.Path)
			default:
				var written struct {
					Username string `json:"username"`
				}
				if err := json.UnmarshalRead(r.Body, &written); err != nil {
					t.Error(err)
				}
				sent <- written.Username
				fmt.Fprint(w, `{}`)
			}
		}, func(s *config.Settings) { s.AdminTools = true })
	for _, one := range []struct {
		tool      string
		arguments map[string]any
	}{
		{"vikunja_share_project", map[string]any{"project": "Demo", "username": "sam"}},
		{"vikunja_manage_team", map[string]any{"action": "add_member", "team": "Design", "username": "sam"}},
		{"vikunja_manage_team", map[string]any{"action": "remove_member", "team": "Design", "username": "sam"}},
	} {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: one.tool, Arguments: one.arguments})
		if err != nil || result.IsError {
			t.Fatalf("%v: got %+v and %v", one.arguments, result, err)
		}
		if got := <-sent; got != "sam" {
			t.Errorf("%v reached %q, want sam", one.arguments, got)
		}
	}
}

// A caller that passes an actor or a display name has to learn what is wanted.
func TestAnUnknownUsernameSaysWhatIsWanted(t *testing.T) {
	session := logged(t, nil, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/projects"):
			fmt.Fprint(w, `{"items":[{"id":4,"title":"Demo"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case r.Method == "GET":
			fmt.Fprint(w, `{"items":[{"id":1,"name":"Design"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"code":1005,"message":"The user does not exist."}`)
		}
	}, func(s *config.Settings) { s.AdminTools = true })
	for _, one := range []struct {
		tool      string
		arguments map[string]any
	}{
		{"vikunja_share_project", map[string]any{"project": "Demo", "username": "Alex A."}},
		{"vikunja_manage_team", map[string]any{"action": "add_member", "team": "Design", "username": "Alex A."}},
		{"vikunja_manage_team", map[string]any{"action": "remove_member", "team": "Design", "username": "Alex A."}},
	} {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: one.tool, Arguments: one.arguments})
		if err != nil || !result.IsError {
			t.Fatalf("%v: got %+v and %v", one.arguments, result, err)
		}
		reply := result.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(reply, "http_404") || !strings.Contains(reply, "is the Vikunja username") {
			t.Errorf("%v: got %s", one.arguments, reply)
		}
	}
}

// The id of a project that this account cannot see can be the title of another one.
func TestANumberNamesOnlyTheProjectWithThatID(t *testing.T) {
	var writes atomic.Int32
	session := logged(t, nil, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			writes.Add(1)
		}
		fmt.Fprint(w, `{"items":[{"id":4,"title":"42","identifier":"43"},{"id":5,"title":"9223372036854775808"}],`+
			`"page":1,"per_page":50,"total":2,"total_pages":1}`)
	}, func(s *config.Settings) { s.AdminTools = true })
	for _, project := range []any{42, "42", 43, "9223372036854775808"} { // The last is too large for an id.
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_share_project",
			Arguments: map[string]any{"project": project, "username": "sam"}})
		if err != nil || !result.IsError {
			t.Fatalf("%#v: got %+v and %v", project, result, err)
		}
	}
	if got := writes.Load(); got != 0 {
		t.Errorf("%d writes, want none", got)
	}
}

// A server error or a redirect can come after Vikunja has shared the project, so only a refusal says that
// it did not.
func TestAFailedShareSaysOnlyWhatIsKnown(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusForbidden:  "it is not shared",
		http.StatusBadGateway: "it may or may not be shared",
		http.StatusSeeOther:   "it may or may not be shared",
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			session := logged(t, nil, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "GET":
					fmt.Fprint(w, `{"items":[{"id":1,"name":"Design"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case strings.HasSuffix(r.URL.Path, "/teams"):
					w.WriteHeader(status)
				default:
					fmt.Fprint(w, `{"id":4,"title":"Demo"}`)
				}
			}, func(s *config.Settings) { s.AdminTools = true })
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_create_project",
				Arguments: map[string]any{"title": "Demo", "share_with_team": "Design"}})
			if err != nil || !result.IsError {
				t.Fatalf("got %+v and %v", result, err)
			}
			if reply := result.Content[0].(*mcp.TextContent).Text; !strings.Contains(reply, want) {
				t.Errorf("got %s, want %q", reply, want)
			}
		})
	}
}

// A task that would create the project that another call is creating waits for it, and finds it.
func TestAProjectThatIsBeingCreatedIsNotCreatedTwice(t *testing.T) {
	var creates, tasks atomic.Int32
	var exists atomic.Bool
	started, release := make(chan struct{}), make(chan struct{})
	session := logged(t, nil, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/projects") && r.Method == "POST":
			if creates.Add(1) == 1 {
				close(started)
				<-release
			}
			exists.Store(true)
			fmt.Fprint(w, `{"id":4,"title":"Demo"}`)
		case strings.HasSuffix(r.URL.Path, "/projects") && exists.Load():
			fmt.Fprint(w, `{"items":[{"id":4,"title":"Demo"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case strings.HasSuffix(r.URL.Path, "/projects/4/tasks"):
			tasks.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		}
	}, func(s *config.Settings) { s.AdminTools = true })
	called := make(chan error, 2)
	call := func(tool string, arguments map[string]any) {
		_, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: arguments})
		called <- err
	}
	go call("vikunja_create_project", map[string]any{"title": "Demo"})
	<-started
	go call("vikunja_create_task", map[string]any{"title": "Work", "project": "Demo", "create_project_if_missing": true})
	time.Sleep(200 * time.Millisecond) // Long enough for a second create, if nothing holds it back.
	close(release)
	for range 2 {
		if err := <-called; err != nil {
			t.Fatal(err)
		}
	}
	if creates.Load() != 1 || tasks.Load() != 1 {
		t.Errorf("%d projects were created and %d tasks sent to the first, want one of each", creates.Load(), tasks.Load())
	}
}
