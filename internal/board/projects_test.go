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
