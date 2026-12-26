package board

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
)

// #21 is the task with the number 21 of one project, and never the task with the id 21.
func TestATaskNamedByItsNumberInItsProject(t *testing.T) {
	const (
		one  = `{"id":3,"title":"Garden"}`
		two  = one + `,{"id":4,"title":"Old","is_archived":true}`
		read = "/projects/3/tasks/by-index/21"
	)
	for _, c := range []struct {
		name, pin, projects, ref string
		want                     int64  // 0 is an error.
		code                     string // Of the error.
		paths                    []string
	}{
		{"the only project", "", one, "#21", 70, "", []string{"/projects", read}},
		{"the pinned project", "3", two, "#21", 70, "", []string{"/projects/3", read}},
		{"a moved task", "", one, "#5", 71, "", []string{"/projects", "/projects/3/tasks/by-index/5", "/projects/9/tasks/by-index/1"}},
		{"a task that moved out of the pin", "3", one, "#5", 0, OutOfScope, []string{"/projects/3", "/projects/3/tasks/by-index/5"}},
		{"several projects, one of them archived", "", two, "#21", 0, Ambiguous, []string{"/projects"}},
		{"no project", "", "", "#21", 0, Ambiguous, []string{"/projects"}},
		{"a number that no task has", "", one, "#22", 0, NotFound, []string{"/projects", "/projects/3/tasks/by-index/22"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, paths := found(t, func(w http.ResponseWriter, r *http.Request) {
				switch strings.TrimPrefix(r.URL.Path, "/api/v2") {
				case "/projects":
					listed := c.projects
					if r.URL.Query().Get("is_archived") != "true" { // Vikunja leaves the archived ones out.
						listed, _, _ = strings.Cut(listed, `,{"id":4,`)
					}
					count := strings.Count(listed, `"id"`)
					_, _ = fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, listed, count)
				case "/projects/3":
					_, _ = fmt.Fprint(w, one)
				case read:
					_, _ = fmt.Fprint(w, `{"id":70,"project_id":3}`)
				case "/projects/3/tasks/by-index/5":
					w.Header().Set("Location", "/api/v2/projects/9/tasks/by-index/1")
					w.WriteHeader(http.StatusPermanentRedirect)
				case "/projects/9/tasks/by-index/1":
					_, _ = fmt.Fprint(w, `{"id":71,"project_id":9}`)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})
			s.Settings.PinnedProject = c.pin
			task, err := s.Task(context.Background(), args.Ref(c.ref))
			code := ""
			if failed, ok := errors.AsType[*Error](err); ok {
				code = failed.Code()
			}
			if task.ID != c.want || code != c.code || (err == nil) != (c.want != 0) {
				t.Errorf("%s is task %d, %v", c.ref, task.ID, err)
			}
			if !slices.Equal(*paths, c.paths) {
				t.Errorf("requests %v, want %v", *paths, c.paths)
			}
		})
	}
}
