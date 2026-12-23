package board

import (
	"slices"
	"strings"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

func TestReferences(t *testing.T) {
	projects := []vikunja.Project{
		{ID: 3, Title: "Demo", Identifier: "DEMO"}, {ID: 4, Title: "P0 archive", Identifier: "OLD"}, {ID: 5, Title: "Plan-1"},
		{ID: 6, Title: "0"}, {ID: 7, Title: "2026"}, {ID: 8, Title: "3"},
	}
	names := func(one vikunja.Project) (int64, []string) { return one.ID, []string{one.Title, one.Identifier} }
	for _, one := range []struct {
		ref            string
		guessed, exact []int64
	}{
		{"3", []int64{3}, []int64{3}},
		{"DEMO", []int64{3}, []int64{3}},
		{"P0 ARCHIVE", []int64{4}, []int64{4}},
		{"P0", []int64{4}, nil},
		{"0", []int64{6}, []int64{6}},
		{"-1", nil, nil},
		{"2026", []int64{7}, []int64{7}},
		{"202", nil, nil},
		{"", nil, nil},
	} {
		if got := match(args.Ref(one.ref), projects, strings.ToLower, names); !slices.Equal(ids(got), one.guessed) {
			t.Errorf("%q names %v, want %v", one.ref, ids(got), one.guessed)
		}
		if got := named(projects, one.ref); !slices.Equal(ids(got), one.exact) {
			t.Errorf("%q names exactly %v, want %v", one.ref, ids(got), one.exact)
		}
	}
}

func ids(projects []vikunja.Project) []int64 {
	var out []int64
	for _, one := range projects {
		out = append(out, one.ID)
	}
	return out
}
