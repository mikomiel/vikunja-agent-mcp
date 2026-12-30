package board

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// Lane is a column of the kanban board of a project.
type Lane struct {
	vikunja.Bucket
	Closes    bool // Vikunja closes a task that gets here.
	projectID int64
}

// Kanban returns the kanban view of a project.
func (s *Session) Kanban(ctx context.Context, projectID int64) (vikunja.View, error) {
	if s.kanbanOf == projectID && s.kanban.ID != 0 {
		return s.kanban, nil
	}
	views, err := vikunja.ReadAll[vikunja.View](ctx, s.Call, vikunja.ListViews.With(projectID), nil)
	if err != nil {
		return vikunja.View{}, err
	}
	for _, one := range views {
		if one.ViewKind == "kanban" {
			s.kanban, s.kanbanOf, s.lanes = one, projectID, nil
			return one, nil
		}
	}
	return vikunja.View{}, Fail(NotFound, "project %d has no kanban view, so it has no lanes", projectID)
}

// TaskLanes returns the kanban view of a project if a task there has a lane that can be read and
// changed. With a filter for each lane, Vikunja answers with the lane from before, or with none.
func (s *Session) TaskLanes(ctx context.Context, projectID int64) (vikunja.View, error) {
	view, err := s.Kanban(ctx, projectID)
	if err == nil && view.BucketMode == "filter" {
		return vikunja.View{}, Fail(Refused, "LANES_BY_FILTER: filters fill the lanes of the kanban view %q (id %d) of project %d, "+
			"so the lane of a task can be neither read nor changed. A person can set the buckets of this view to manual in Vikunja",
			view.Title, view.ID, projectID)
	}
	return view, err
}

// Lanes returns the kanban view of a project and its lanes, in board order.
func (s *Session) Lanes(ctx context.Context, projectID int64) (vikunja.View, []vikunja.Bucket, error) {
	view, err := s.Kanban(ctx, projectID)
	if err != nil {
		return view, nil, err
	}
	if s.lanes != nil {
		return view, s.lanes, nil
	}
	// This list has no pages. It counts the tasks of each lane only when it also sends one of them.
	var reply struct {
		Items []vikunja.Bucket `json:"items"`
	}
	if err := s.Get(ctx, vikunja.ListBuckets.With(projectID, view.ID), url.Values{"per_page": {"1"}}, &reply); err != nil {
		return view, nil, err
	}
	if reply.Items == nil {
		return view, nil, &vikunja.Error{Kind: vikunja.Incomplete, Message: "cannot read the lanes: the reply of Vikunja holds no list"}
	}
	s.lanes = reply.Items
	return view, reply.Items, nil
}

// Lane finds a lane by id or by title: "to do" is "To-Do".
func (s *Session) Lane(ctx context.Context, projectID int64, ref args.Ref) (Lane, error) {
	return s.lane(ctx, projectID, string(ref), func(lanes []vikunja.Bucket) []vikunja.Bucket {
		return match(ref, lanes, values.LaneKey, func(one vikunja.Bucket) (int64, []string) { return one.ID, []string{one.Title} })
	})
}

// PolicyLane finds the lane with a title of the policy. A number is a title too, and a lane whose
// title only contains the text is another lane.
func (s *Session) PolicyLane(ctx context.Context, projectID int64, title string) (Lane, error) {
	return s.lane(ctx, projectID, title, func(lanes []vikunja.Bucket) []vikunja.Bucket {
		return slices.DeleteFunc(slices.Clone(lanes), func(one vikunja.Bucket) bool { return values.LaneKey(one.Title) != values.LaneKey(title) })
	})
}

// DefaultLane is the lane of a project where a new task goes.
func (s *Session) DefaultLane(ctx context.Context, projectID int64) (Lane, error) {
	view, lanes, err := s.Lanes(ctx, projectID)
	if err != nil {
		return Lane{}, err
	}
	return s.lane(ctx, projectID, "of new tasks", func([]vikunja.Bucket) []vikunja.Bucket {
		at := max(0, slices.IndexFunc(lanes, func(one vikunja.Bucket) bool { return one.ID == view.DefaultBucketID }))
		return slices.Clone(lanes[at:min(at+1, len(lanes))])
	})
}

func (s *Session) lane(ctx context.Context, projectID int64, wanted string, find func([]vikunja.Bucket) []vikunja.Bucket) (Lane, error) {
	if _, err := s.TaskLanes(ctx, projectID); err != nil {
		return Lane{}, err
	}
	view, lanes, err := s.Lanes(ctx, projectID)
	if err != nil {
		return Lane{}, err
	}
	found := find(lanes)
	if exact := slices.DeleteFunc(slices.Clone(found), func(one vikunja.Bucket) bool { return one.Title != wanted }); len(exact) == 1 {
		found = exact
	}
	switch len(found) {
	case 0:
		return Lane{}, Fail(NotFound, "no lane %q (lanes: %s)", wanted, listedLanes(lanes))
	case 1:
		found[0].ProjectViewID = view.ID
		return Lane{found[0], found[0].ID == view.DoneBucketID, projectID}, nil
	}
	return Lane{}, Fail(Ambiguous, "the lane %q is ambiguous: %s", wanted, listedLanes(found))
}

func listedLanes(lanes []vikunja.Bucket) string {
	var names []string
	for _, one := range lanes {
		names = append(names, fmt.Sprintf("%s (id %d)", one.Title, one.ID))
	}
	return strings.Join(names, ", ")
}

// InProgress reports whether this is the lane where work happens.
func (s *Session) InProgress(lane string) bool {
	return lane != "" && values.LaneKey(lane) == values.LaneKey(s.Policy.Lanes.InProgress)
}

// NotReady reports whether work in this lane is not there to be taken.
func (s *Session) NotReady(lane string) bool {
	return s.InProgress(lane) || slices.ContainsFunc(s.Policy.Lanes.Blocking, func(one string) bool {
		return lane != "" && values.LaneKey(one) == values.LaneKey(lane)
	})
}
