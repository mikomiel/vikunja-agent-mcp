package board

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// An id is meant before a title, also when the project with the id is archived.
func TestANumberIsAnIDBeforeATitle(t *testing.T) {
	refused := false // Whether a project can be read only in the list.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refused && r.URL.Path != "/api/v2/projects" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/v2/projects/1":
			fmt.Fprint(w, `{"id":1,"title":"42"}`)
			return
		case "/api/v2/projects/42":
			fmt.Fprint(w, `{"id":42,"title":"Garden","is_archived":true}`)
			return
		case "/api/v2/projects/43":
			w.WriteHeader(http.StatusNotFound)
			return
		}
		rows, total := `{"id":1,"title":"42"},{"id":2,"title":"43"}`, 2
		if r.URL.Query().Get("is_archived") == "true" {
			rows, total = rows+`,{"id":42,"title":"Garden","is_archived":true},{"id":5,"title":"43","is_archived":true}`, 4
		}
		fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, rows, total)
	}))
	defer upstream.Close()
	for _, refused = range []bool{false, true} {
		for ref, want := range map[args.Ref]int64{"1": 1, "42": 42, "43": 2} {
			s := &Session{Call: vikunja.NewClient(upstream.URL, 5*time.Second, nil).Call(vikunja.Token{})}
			if got, err := s.Project(t.Context(), ref); err != nil || got.ID != want {
				t.Errorf("%s, refused %t: got project %d and %v, want %d", ref, refused, got.ID, err, want)
			}
		}
	}
}

// The second list has the open projects too, so a project in it is not archived for that reason.
func TestAProjectMadeBetweenTwoListsIsNotArchived(t *testing.T) {
	made := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if made = made || r.URL.Query().Get("is_archived") == "true"; !made {
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			return
		}
		fmt.Fprint(w, `{"items":[{"id":5,"title":"Garden"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
	}))
	defer upstream.Close()
	s := &Session{Call: vikunja.NewClient(upstream.URL, 5*time.Second, nil).Call(vikunja.Token{})}
	if got, err := s.Project(t.Context(), "garden"); err != nil || got.ID != 5 {
		t.Errorf("got project %d and %v", got.ID, err)
	}
}
