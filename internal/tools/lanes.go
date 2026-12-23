package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type listLanesArgs struct {
	Project *args.Ref `json:"project"`
}

type listLanesResult struct {
	ProjectID int64     `json:"project_id"`
	View      viewRef   `json:"view"`
	Lanes     []laneRow `json:"lanes"`
}

type viewRef struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

type laneRow struct {
	ID       int64   `json:"id"`
	Title    string  `json:"title"`
	Count    int     `json:"count"`
	Position float64 `json:"position"`
}

var listLanes = tool[listLanesArgs, listLanesResult]{
	name:        "vikunja_list_lanes",
	description: "List the lanes of the kanban board of a project, in board order, each with the number of its tasks.",
	readOnly:    true,
	run:         runListLanes,
}

func runListLanes(ctx context.Context, s *board.Session, in listLanesArgs) (listLanesResult, error) {
	none := listLanesResult{}
	project, err := s.ProjectOrBoard(ctx, given(in.Project))
	if err != nil {
		return none, err
	}
	view, err := s.Kanban(ctx, project.ID)
	if err != nil {
		return none, err
	}
	// This list has no pages. It counts the tasks of each lane only when it also sends one of them.
	var reply struct {
		Items *[]laneRow `json:"items"`
	}
	if err := s.Get(ctx, vikunja.ListBuckets.With(project.ID, view.ID), url.Values{"per_page": {"1"}}, &reply); err != nil {
		return none, err
	}
	if reply.Items == nil {
		return none, errors.New("cannot read the lanes: the reply of Vikunja holds no list")
	}
	return listLanesResult{ProjectID: project.ID, View: viewRef{view.ID, view.Title}, Lanes: *reply.Items}, nil
}

type moveTaskArgs struct {
	TaskID  args.Ref  `json:"task_id" arg:"required"`
	Lane    args.Ref  `json:"lane" arg:"required"`
	Project *args.Ref `json:"project"`
	Comment *string   `json:"comment"`
}

type moveTaskResult struct {
	CommentID int64  `json:"comment_id,omitzero"`
	Lane      stated `json:"lane"`
	Priority  int    `json:"priority"`
	Task      task   `json:"task"`
}

var moveTask = tool[moveTaskArgs, moveTaskResult]{
	name: "vikunja_move_task",
	description: `Move a task into a kanban lane, and add a comment if one is passed.

lane is the id or the name of a lane of project, which is the board if the call names none. The task has to be in that project. A lane that is unknown or ambiguous is refused. The board can keep the lanes of severities for bugs, and such a lane then sets the priority of the task.`,
	run: runMoveTask,
}

func runMoveTask(ctx context.Context, s *board.Session, in moveTaskArgs) (moveTaskResult, error) {
	none := moveTaskResult{}
	// The project and the labels of the task decide about the lane, and the lane and its priority are
	// two writes that belong together. So no other call of this server changes the task meanwhile.
	current, done, err := s.TaskInTurn(ctx, in.TaskID)
	if err != nil {
		return none, err
	}
	defer done()
	projectID, err := projectOfMove(ctx, s, given(in.Project), current)
	if err != nil {
		return none, err
	}
	lane, err := s.Lane(ctx, projectID, in.Lane)
	if err != nil {
		return none, err
	}
	if err := s.CheckLane(ctx, lane, board.HasLabel(board.Titles(current.Labels), s.Policy.Labels.Bug)); err != nil {
		return none, err
	}
	priority := s.LanePriority(lane)
	if err := s.Move(ctx, current.ID, lane); err != nil {
		return none, err
	}
	var result moveTaskResult
	made := []string{"lane"}
	half := func(step string, err error) error {
		return withComment(result.CommentID, stopped(current, step, made, err))
	}
	if priority != 0 {
		if err := s.Write(ctx, vikunja.PatchTask.With(current.ID), changes{Priority: &priority}, nil); err != nil {
			return none, half("priority", err)
		}
		made = append(made, "priority")
	}
	if note := strings.TrimSpace(text(in.Comment)); note != "" {
		if result.CommentID, err = s.Comment(ctx, current.ID, note); err != nil {
			return none, half("comment", err)
		}
		made = append(made, "comment")
	}
	moved, err := s.TaskByID(ctx, current.ID)
	if err != nil {
		return none, half("read", err)
	}
	result.Task = showTask(s, moved)
	result.Lane, result.Priority = *cmp.Or(result.Task.Lane, new(stated)), result.Task.Priority
	return result, nil
}

// projectOfMove returns the project whose lanes a move names: the one of the call, else the board,
// else the one that the task is in. A lane takes only a task of its own project.
func projectOfMove(ctx context.Context, s *board.Session, ref *args.Ref, moved vikunja.Task) (int64, error) {
	if ref == nil && s.Policy.Project == "" {
		return moved.ProjectID, nil
	}
	named, err := s.ProjectOrBoard(ctx, ref)
	if err != nil || named.ID == moved.ProjectID {
		return named.ID, err
	}
	own, err := s.Project(ctx, args.Ref(strconv.FormatInt(moved.ProjectID, 10)))
	if err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("the task %s is in the project %q, and the lanes are those of the project %q. "+
		"Name project %q, or move the task there first with vikunja_update_task", moved.Identifier, own.Title, named.Title, own.Title)
}
