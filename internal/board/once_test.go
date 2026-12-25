package board

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// The id 0 is that of no view that was read, so it is asked for like any other.
func TestAKanbanViewIsReadOnceForEachProject(t *testing.T) {
	s, paths := found(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"items":[{"id":7,"view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
	})
	for _, project := range []int64{0, 3, 3, 4} {
		if view, err := s.Kanban(t.Context(), project); err != nil || view.ID != 7 {
			t.Errorf("project %d: got view %d and %v", project, view.ID, err)
		}
	}
	if want := []string{"/projects/0/views", "/projects/3/views", "/projects/4/views"}; !slices.Equal(*paths, want) {
		t.Errorf("requests %q, want %q", *paths, want)
	}
}

// What the search of a long list finds is not all labels, so the next title is looked for again.
func TestALongListOfLabelsIsNotKept(t *testing.T) {
	s, _ := found(t, func(w http.ResponseWriter, r *http.Request) {
		if title := r.URL.Query().Get("q"); title != "" {
			fmt.Fprintf(w, `{"items":[{"id":1,"title":%q}],"page":1,"per_page":50,"total":1,"total_pages":1}`, title)
			return
		}
		page := r.URL.Query().Get("page")
		rows := make([]string, 50)
		for i := range rows {
			rows[i] = fmt.Sprintf(`{"id":%s%02d,"title":"other"}`, page, i)
		}
		fmt.Fprintf(w, `{"items":[%s],"page":%s,"per_page":50,"total":1001,"total_pages":21}`, strings.Join(rows, ","), page)
	})
	for _, title := range []string{"api", "docs"} {
		known, err := s.KnownLabels(t.Context(), title)
		if err != nil || !slices.ContainsFunc(known, func(one vikunja.Label) bool { return one.Title == title }) {
			t.Errorf("%s: got %v and %v", title, known, err)
		}
	}
}
