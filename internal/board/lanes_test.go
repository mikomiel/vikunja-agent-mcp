package board

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// A caller can name a lane by its id or by a part of its title. The policy names it by its title.
func TestALaneOfThePolicyIsATitle(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/views/8/") {
			fmt.Fprint(w, `{"items":[{"id":1,"title":"To-Do"},{"id":2,"title":"1"},{"id":3,"title":"P1 Archive"},{"id":4,"title":"Next up"},{"id":5,"title":"next-up"}]}`)
			return
		}
		fmt.Fprint(w, `{"items":[{"id":8,"view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
	}))
	defer upstream.Close()
	s := &Session{Call: vikunja.NewClient(upstream.URL, 20*time.Second).Call(func() (vikunja.Token, error) { return vikunja.Token{}, nil })}
	for _, one := range []struct {
		name               string
		ofCaller, ofPolicy int64 // 0 means an error.
	}{
		{"1", 1, 2},
		{"to do", 1, 1},
		{"P1", 3, 0},
		{"next-up", 5, 5},
		{"NEXT UP", 0, 0},
		{"5", 5, 0},
	} {
		lane, err := s.Lane(t.Context(), 7, args.Ref(one.name))
		if lane.ID != one.ofCaller || (err != nil) != (one.ofCaller == 0) {
			t.Errorf("a caller gets %d and %v for %q, want %d", lane.ID, err, one.name, one.ofCaller)
		}
		lane, err = s.PolicyLane(t.Context(), 7, one.name)
		if lane.ID != one.ofPolicy || (err != nil) != (one.ofPolicy == 0) {
			t.Errorf("the policy gets %d and %v for %q, want %d", lane.ID, err, one.name, one.ofPolicy)
		}
	}
}
