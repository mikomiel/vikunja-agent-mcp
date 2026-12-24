package tools

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type completeTaskArgs struct {
	TaskID  args.Ref  `json:"task_id" arg:"required"`
	Done    args.Bool `json:"done"`
	Comment *string   `json:"comment"`
	PR      *string   `json:"pr"`
	Force   args.Bool `json:"force"`
}

type completeTaskResult struct {
	CommentID int64  `json:"comment_id,omitzero"`
	PR        string `json:"pr,omitempty"`
	Task      task   `json:"task"`
}

var completeTask = tool[completeTaskArgs, completeTaskResult]{
	name: "vikunja_complete_task",
	description: `Close a task, or open it again with done=false.

comment and pr record the evidence in a comment, before the task closes. pr is owner/repository#7 or the address of the pull request. A task with open subtasks is refused unless force is true. A task that repeats stays open and gets its next dates, so do not repeat a call that succeeded.`,
	defaults: completeTaskArgs{Done: true},
	run:      runCompleteTask,
}

func runCompleteTask(ctx context.Context, s *board.Session, in completeTaskArgs) (completeTaskResult, error) {
	var result completeTaskResult
	var evidence []string
	if note := strings.TrimSpace(text(in.Comment)); note != "" {
		evidence = append(evidence, note)
	}
	if in.PR != nil {
		pr, err := pullRequest(*in.PR, s.Policy.PullRequests.Repositories)
		if err != nil {
			return result, err
		}
		result.PR, evidence = pr, append(evidence, "PR: "+pr)
	}
	current, leave, err := s.TaskInTurn(ctx, in.TaskID)
	if err != nil {
		return result, err
	}
	defer leave()
	if in.Done && !in.Force {
		if err := checkSubtasks(ctx, s, current, "Finish or unlink them first, or pass force=true"); err != nil {
			return result, err
		}
	}
	result.CommentID, result.Task, err = setDone(ctx, s, current, bool(in.Done), strings.Join(evidence, "\n\n"))
	return result, err
}

// setDone closes a task or opens it again, after it wrote the reason as a comment. The caller has the
// turn of the task. An error also names what the call has made before.
func setDone(ctx context.Context, s *board.Session, current vikunja.Task, done bool, reason string, made ...string,
) (commentID int64, shown task, err error) {
	step := "comment"
	defer func() { err = withComment(commentID, stopped(current, step, made, err)) }()
	if reason != "" {
		if commentID, err = s.Comment(ctx, current.ID, reason); err != nil {
			return 0, task{}, err
		}
		made = append(made, step)
	}
	step = "done"
	if err := s.Write(ctx, vikunja.PatchTask.With(current.ID), changes{Done: &done}, nil); err != nil {
		return commentID, task{}, err
	}
	made = append(made, fmt.Sprintf("done=%t", done))
	step = "read"
	changed, err := s.TaskByID(ctx, current.ID)
	return commentID, showTask(s, changed), err
}

// checkClosing refuses a lane that would close a task before the tasks below it.
func checkClosing(ctx context.Context, s *board.Session, current vikunja.Task, lane board.Lane) error {
	if !lane.Closes || current.Done {
		return nil
	}
	return checkSubtasks(ctx, s, current, fmt.Sprintf("The lane %s closes the task: finish or unlink them first, "+
		"or use vikunja_complete_task with force=true", lane.Title))
}

// checkSubtasks refuses to close a task before the tasks below it. The refusal ends with advice.
func checkSubtasks(ctx context.Context, s *board.Session, current vikunja.Task, advice string) error {
	pinned, err := s.Pinned(ctx)
	if err != nil {
		return err
	}
	open, all := openTasks(current, "subtask", pinned)
	if all == 0 {
		return nil
	}
	return board.Fail(board.Refused, "EPIC_OPEN_SUBTASKS: %s has %d open subtasks: %s. %s",
		current.Identifier, all, strings.Join(open, ", "), advice)
}

var (
	pullRequestRef = regexp.MustCompile(`^([\w.-]+/[\w.-]+)#(\d+)$`)
	pullRequestURL = regexp.MustCompile(`^https?://[^/\s]+/([\w.-]+/[\w.-]+)/pulls?/(\d+)/?$`)
)

// pullRequest reads a reference to a pull request and returns it as owner/repository#7.
func pullRequest(given string, repositories []string) (string, error) {
	given = strings.TrimSpace(given)
	parts := pullRequestRef.FindStringSubmatch(given)
	if parts == nil {
		parts = pullRequestURL.FindStringSubmatch(given)
	}
	if parts == nil {
		return "", fmt.Errorf("PR_REF_INVALID: %q is no pull request: use owner/repository#7 or its address", given)
	}
	if len(repositories) > 0 && !slices.Contains(repositories, parts[1]) {
		return "", board.Fail(board.Refused, "PR_REF_INVALID: %s is not one of the repositories of this board: %s", parts[1], strings.Join(repositories, ", "))
	}
	return parts[1] + "#" + parts[2], nil
}

type deleteTaskArgs struct {
	TaskID  args.Ref  `json:"task_id" arg:"required"`
	Confirm args.Bool `json:"confirm"`
}

type deleteTaskResult struct {
	Deleted taskRef `json:"deleted"`
}

var deleteTask = tool[deleteTaskArgs, deleteTaskResult]{
	name: "vikunja_delete_task",
	description: `Move a task to the trash of Vikunja, where a person can restore it for a while. Needs confirm=true.

This is for a task that should never have been there. To close finished work, use vikunja_complete_task.`,
	run: func(ctx context.Context, s *board.Session, in deleteTaskArgs) (deleteTaskResult, error) {
		if !in.Confirm {
			return deleteTaskResult{}, errConfirm
		}
		current, err := s.Task(ctx, in.TaskID)
		if err != nil {
			return deleteTaskResult{}, err
		}
		return deleteTaskResult{refTo(current)}, s.Write(ctx, vikunja.DeleteTask.With(current.ID), nil, nil)
	},
}

type assignArgs struct {
	TaskID    args.Ref   `json:"task_id" arg:"required"`
	Usernames args.Names `json:"usernames" arg:"required"`
	Mode      string     `json:"mode"`
}

type assignResult struct {
	RequestedMode string   `json:"requested_mode"`
	Changed       []string `json:"changed"`
	Task          task     `json:"task"`
}

var assign = tool[assignArgs, assignResult]{
	name: "vikunja_assign",
	description: `Change the people of a task. mode is add, remove or set, and set replaces all of them.

Several usernames go in an array, or in one text with commas. A new person needs access to the project of the task first. remove leaves out who does not have the task.`,
	defaults: assignArgs{Mode: "add"},
	run:      runAssign,
}

func runAssign(ctx context.Context, s *board.Session, in assignArgs) (result assignResult, err error) {
	result.RequestedMode = in.Mode
	if !slices.Contains([]string{"add", "remove", "set"}, in.Mode) {
		return result, fmt.Errorf("unknown mode %q: use add, remove or set", in.Mode)
	}
	current, leave, err := s.TaskInTurn(ctx, in.TaskID)
	if err != nil {
		return result, err
	}
	defer leave()
	var people []vikunja.User
	if in.Mode == "remove" { // Somebody can have the task and not see its project any more.
		for _, one := range current.Assignees {
			if slices.ContainsFunc(in.Usernames, func(name string) bool { return strings.EqualFold(s.Actors.Username(name), one.Username) }) {
				people = append(people, one)
			}
		}
	} else if people, err = s.People(ctx, current.ProjectID, in.Usernames); err != nil {
		return result, err
	}
	var made []string
	step := "assignees"
	defer func() { err = stopped(current, step, made, err) }()
	if in.Mode == "set" {
		err := s.Write(ctx, vikunja.SetAssignees.With(current.ID), map[string]any{"assignees": idsOf(people)}, nil)
		if err != nil {
			return result, err
		}
		made = append(made, step)
	} else {
		for _, one := range people {
			held := slices.ContainsFunc(current.Assignees, func(other vikunja.User) bool { return other.ID == one.ID })
			if held == (in.Mode == "add") {
				continue
			}
			if in.Mode == "add" {
				err = s.Write(ctx, vikunja.AddAssignee.With(current.ID), map[string]int64{"user_id": one.ID}, nil)
			} else {
				err = s.Write(ctx, vikunja.RemoveAssignee.With(current.ID, one.ID), nil, nil)
			}
			if err != nil {
				return result, err
			}
			made = append(made, in.Mode+" "+one.Username)
		}
	}
	step = "read"
	result.Changed = board.Usernames(people)
	changed, err := s.TaskByID(ctx, current.ID)
	result.Task = showTask(s, changed)
	return result, err
}
