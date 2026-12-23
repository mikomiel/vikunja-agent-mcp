package tools

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"os"
	"reflect"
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
