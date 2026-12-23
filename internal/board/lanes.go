package board

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// Lane is a column of the kanban board of a project.
type Lane struct {
	vikunja.Bucket
	projectID int64
}

// Kanban returns the kanban view of a project.
func (s *Session) Kanban(ctx context.Context, projectID int64) (vikunja.View, error) {
	views, err := vikunja.ReadAll[vikunja.View](ctx, s.Call, vikunja.ListViews.With(projectID), nil)
	if err != nil {
		return vikunja.View{}, err
	}
	for _, one := range views {
		if one.ViewKind == "kanban" {
			return one, nil
		}
	}
	return vikunja.View{}, Fail(NotFound, "project %d has no kanban view, so it has no lanes", projectID)
}

// Lane finds a lane by id or by title: "to do" is "To-Do".
func (s *Session) Lane(ctx context.Context, projectID int64, ref args.Ref) (Lane, error) {
	view, err := s.Kanban(ctx, projectID)
	if err != nil {
		return Lane{}, err
	}
	// This list has no pages and no counts. One task per lane is the least that it returns.
	var board struct {
		Items []vikunja.Bucket `json:"items"`
	}
	if err := s.Get(ctx, vikunja.ListBuckets.With(projectID, view.ID), url.Values{"per_page": {"1"}}, &board); err != nil {
		return Lane{}, err
	}
	found := match(ref, board.Items, laneKey, func(one vikunja.Bucket) (int64, []string) {
		return one.ID, []string{one.Title}
	})
	if exact := slices.DeleteFunc(slices.Clone(found), func(one vikunja.Bucket) bool { return one.Title != string(ref) }); len(exact) == 1 {
		found = exact
	}
	switch len(found) {
	case 0:
		return Lane{}, Fail(NotFound, "no lane %q (lanes: %s)", ref, listedLanes(board.Items))
	case 1:
		found[0].ProjectViewID = view.ID
		return Lane{found[0], projectID}, nil
	}
	return Lane{}, Fail(Ambiguous, "the lane %q is ambiguous: %s", ref, listedLanes(found))
}

// PolicyLane finds the lane that the policy names. A lane whose title only contains that name is
// another lane.
func (s *Session) PolicyLane(ctx context.Context, projectID int64, title string) (Lane, error) {
	lane, err := s.Lane(ctx, projectID, args.Ref(title))
	if err == nil && laneKey(lane.Title) != laneKey(title) {
		return Lane{}, Fail(NotFound, "no lane %q: %s only resembles it", title, listedLanes([]vikunja.Bucket{lane.Bucket}))
	}
	return lane, err
}

func listedLanes(lanes []vikunja.Bucket) string {
	var names []string
	for _, one := range lanes {
		names = append(names, fmt.Sprintf("%s (id %d)", one.Title, one.ID))
	}
	return strings.Join(names, ", ")
}

// laneKey is a title without its punctuation, or the whole title when it has nothing else.
func laneKey(title string) string {
	folded := values.FoldLabel(title)
	return cmp.Or(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, folded), folded)
}

// InProgress reports whether this is the lane where work happens.
func (s *Session) InProgress(lane string) bool {
	return lane != "" && laneKey(lane) == laneKey(s.Policy.Lanes.InProgress)
}

// NotReady reports whether work in this lane is not there to be taken.
func (s *Session) NotReady(lane string) bool {
	return s.InProgress(lane) || slices.ContainsFunc(s.Policy.Lanes.Blocking, func(one string) bool {
		return lane != "" && laneKey(one) == laneKey(lane)
	})
}
