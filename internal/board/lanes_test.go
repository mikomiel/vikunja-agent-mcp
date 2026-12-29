package board

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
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
	s := &Session{Call: vikunja.NewClient(upstream.URL, 20*time.Second, nil).Call(vikunja.Token{})}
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

func TestLaneKey(t *testing.T) {
	for _, same := range [][2]string{{"To-Do", "to do"}, {"\u26a0\ufe0f Bloqué", "bloque"}, {"\u3299\ufe0f", "\u3299"}, {"Отчёты", "отчеты"}, {"!?", "!?"}} {
		if values.LaneKey(same[0]) != values.LaneKey(same[1]) {
			t.Errorf("%q and %q are two lanes", same[0], same[1])
		}
	}
	for _, other := range [][2]string{{"ホスト", "ポスト"}, {"กิ", "กี"}, {"कि", "का"}, {"май", "маи"}} {
		if values.LaneKey(other[0]) == values.LaneKey(other[1]) {
			t.Errorf("%q and %q are one lane", other[0], other[1])
		}
	}
}
