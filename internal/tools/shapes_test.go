package tools

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type payloadGroup struct {
	Op    string `json:"op"`
	Cases []struct {
		Name  string                    `json:"name"`
		In    map[string]jsontext.Value `json:"in"`
		Out   map[string]any            `json:"out"`
		Error bool                      `json:"error"`
	} `json:"cases"`
}

func payloads(t *testing.T) []payloadGroup {
	t.Helper()
	content, err := os.ReadFile("../../tests/cases/payloads.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Groups []payloadGroup `json:"groups"`
	}
	if err := json.Unmarshal(content, &table); err != nil {
		t.Fatal(err)
	}
	return table.Groups
}

// The table holds what a caller sees of a task, a comment and a project.
func TestShapes(t *testing.T) {
	type input struct {
		Task        vikunja.Task    `json:"task"`
		Comment     vikunja.Comment `json:"comment"`
		Project     vikunja.Project `json:"project"`
		BaseURL     string          `json:"base_url"`
		Description bool            `json:"include_description"`
		Pinned      *int64          `json:"pinned_project"`
	}
	full := func(in input) task {
		shown := showTask(&board.Session{Settings: config.Settings{URL: in.BaseURL}}, in.Task)
		if in.Description {
			shown.Description = (*stated)(&in.Task.Description)
		}
		return shown
	}
	shapes := map[string]func(input) any{
		"task_summary":    func(in input) any { return full(in) },
		"task_row":        func(in input) any { return taskRow(full(in)) },
		"comment_summary": func(in input) any { return showComment(in.Comment) },
		"project_summary": func(in input) any { return showProject(in.Project) },
		"relations": func(in input) any {
			if in.Pinned == nil {
				return related(in.Task, nil)
			}
			return related(in.Task, &vikunja.Project{ID: *in.Pinned})
		},
	}
	for _, group := range payloads(t) {
		shape := shapes[group.Op]
		if shape == nil {
			continue
		}
		delete(shapes, group.Op)
		for _, one := range group.Cases {
			t.Run(group.Op+"/"+one.Name, func(t *testing.T) {
				var in input
				var got map[string]any
				convert(t, one.In, &in)
				convert(t, shape(in), &got)
				if !reflect.DeepEqual(got, one.Out) {
					t.Errorf("got %v, want %v", got, one.Out)
				}
			})
		}
	}
	if len(shapes) > 0 {
		t.Errorf("the table lacks %v", shapes)
	}
}

func convert(t *testing.T, from, to any) {
	t.Helper()
	content, err := json.Marshal(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, to); err != nil {
		t.Fatal(err)
	}
}

func TestPullRequest(t *testing.T) {
	for _, one := range []struct {
		name, given, want string
		allowed           []string
	}{
		{"a reference", " example/widget#7 ", "example/widget#7", nil},
		{"an address with pulls", "https://git.example.com/example/widget/pulls/7", "example/widget#7", nil},
		{"an address with pull", "https://git.example.com/example/widget/pull/7/", "example/widget#7", nil},
		{"a listed repository", "example/widget#7", "example/widget#7", []string{"example/widget"}},
		{"another repository", "example/other#7", "", []string{"example/widget"}},
		{"a number alone", "#7", "", nil},
		{"an issue", "https://git.example.com/example/widget/issues/7", "", nil},
		{"text after it", "example/widget#7 and more", "", nil},
		{"nothing", "", "", nil},
	} {
		t.Run(one.name, func(t *testing.T) {
			got, err := pullRequest(one.given, one.allowed)
			if got != one.want || (err != nil) != (one.want == "") {
				t.Errorf("got %q and %v, want %q", got, err, one.want)
			}
		})
	}
}

// The time that many long comments take must not go past the end of the call.
func TestCommentsAreNotConvertedAfterTheCall(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	rows := []vikunja.Comment{{ID: 1, Comment: "<p>First</p>"}}
	if shown, err := listed(ctx, vikunja.Task{ID: 7}, rows, vikunja.Meta{}, false, "", false); err != nil || len(shown.Comments) != 1 {
		t.Errorf("got %+v and %v, want one comment", shown, err)
	}
	cancel()
	_, err := listed(ctx, vikunja.Task{ID: 7}, rows, vikunja.Meta{}, false, "", false)
	if err == nil || codeOf(err) != "timeout" || !strings.Contains(err.Error(), "ask for fewer") {
		t.Errorf("got %v, want a timeout", err)
	}
}
