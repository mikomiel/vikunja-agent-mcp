package tools

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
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
	CommentID int64   `json:"comment_id,omitzero"`
	PR        string  `json:"pr,omitempty"`
	Note      string  `json:"note,omitempty"`
	Task      taskRow `json:"task"`
}

var completeTask = tool[completeTaskArgs, completeTaskResult]{
	name:        "vikunja_complete_task",
	description: `Close a task, or reopen it with done=false. comment and pr (owner/repository#7 or URL) go into a comment. Open subtasks need force=true. A repeating task stays open with new dates, so do not repeat a successful call.`,
	effect:      replaces,
	defaults:    completeTaskArgs{Done: true},
	run:         runCompleteTask,
}

func runCompleteTask(ctx context.Context, s *board.Session, in completeTaskArgs) (completeTaskResult, error) {
	var result completeTaskResult
	var note, pr string
	if note = strings.TrimSpace(text(in.Comment)); note != "" {
		if err := notARecord(note); err != nil {
			return result, err
		}
	}
	if in.PR != nil {
		var err error
		if pr, err = pullRequest(*in.PR, s.Policy.PullRequests.Repositories); err != nil {
			return result, err
		}
		result.PR = pr
	}
	if bool(in.Done) && s.Policy.Closing.RequireEvidence && note == "" && pr == "" {
		return result, board.Fail(board.Refused, "CLOSING_EVIDENCE_REQUIRED: cannot close task because closing.require_evidence is enabled. "+
			"Provide a non-blank comment or pr")
	}
	current, leave, err := s.TaskInTurn(ctx, in.TaskID)
	if err != nil {
		return result, err
	}
	defer leave()
	var reviewLane *board.Lane
	if in.Done {
		if review := s.Policy.Closing.ReviewLane; review != "" && current.Done {
			return result, board.Fail(board.Refused, "CLOSING_ALREADY_DONE: %s is already done; moving it to closing.review_lane %q would reopen it. Pass done=false to reopen it",
				current.Identifier, review)
		}
		if err := checkChecklist(s, current, "Tick them with vikunja_check_item first"); err != nil {
			return result, err
		}
		if !in.Force {
			if err := checkSubtasks(ctx, s, current, "Finish or unlink them first, or pass force=true"); err != nil {
				return result, err
			}
		}
		if reviewLane, err = reviewLaneFor(ctx, s, current.ProjectID); err != nil {
			return result, err
		}
	}
	result.CommentID, result.Task, result.Note, err = setDoneOrReview(ctx, s, current, bool(in.Done), reviewLane, commentWithPRHTML(note, pr, false))
	return result, err
}

// setDoneOrReview closes a task, opens it again, or moves it to reviewLane instead of setting done,
// after writing commentHTML as a comment when non-empty. The caller has the turn of the task. An
// error also names what the call has made before.
func setDoneOrReview(ctx context.Context, s *board.Session, current vikunja.Task, done bool, reviewLane *board.Lane, commentHTML string, made ...string,
) (commentID int64, shown taskRow, note string, err error) {
	step := "comment"
	s.Step() // The caller can have made a relation.
	defer func() { err = withComment(commentID, stopped(current, step, made, err)) }()
	if commentHTML != "" {
		if commentID, err = s.CommentHTML(ctx, current.ID, commentHTML); err != nil {
			return 0, taskRow{}, "", err
		}
		made = append(made, step)
	}
	if reviewLane != nil {
		step = "lane"
		s.Step()
		if err = s.Move(ctx, current.ID, *reviewLane); err != nil {
			return commentID, taskRow{}, "", err
		}
		made = append(made, "lane "+reviewLane.Title)
		note = fmt.Sprintf("Moved to %s for a person to close; done was not set.", reviewLane.Title)
	} else {
		step = "done"
		s.Step()
		if err = s.Write(ctx, vikunja.PatchTask.With(current.ID), changes{Done: &done}, nil); err != nil {
			return commentID, taskRow{}, "", err
		}
		made = append(made, fmt.Sprintf("done=%t", done))
	}
	step = "read"
	s.Step()
	changed, err := s.TaskByID(ctx, current.ID)
	return commentID, confirm(s, changed), note, err
}

// checkClosing refuses a lane that would close a task before closing rules or open subtasks allow it.
func checkClosing(ctx context.Context, s *board.Session, current vikunja.Task, lane board.Lane) error {
	if !lane.Closes || current.Done {
		return nil
	}
	if review := s.Policy.Closing.ReviewLane; review != "" {
		return board.Fail(board.Refused, "CLOSING_REVIEW_REQUIRED: %s cannot be moved to %s because closing.review_lane is set to %q. "+
			"A person closes tasks: move finished work to %q, or use vikunja_complete_task or vikunja_resolve_bug",
			current.Identifier, lane.Title, review, review)
	}
	if s.Policy.Closing.RequireEvidence {
		return board.Fail(board.Refused, "CLOSING_EVIDENCE_REQUIRED: %s cannot be moved to %s because closing.require_evidence is enabled. "+
			"Use vikunja_complete_task or vikunja_resolve_bug with a comment or pull request",
			current.Identifier, lane.Title)
	}
	if err := checkChecklist(s, current, fmt.Sprintf("The lane %s closes the task: tick them with vikunja_check_item first", lane.Title)); err != nil {
		return err
	}
	return checkSubtasks(ctx, s, current, fmt.Sprintf("The lane %s closes the task: finish or unlink them first, "+
		"or use vikunja_complete_task with force=true", lane.Title))
}

// checkChecklist refuses to close a task whose description has unchecked checklist items when
// closing.require_checklist is enabled.
func checkChecklist(s *board.Session, current vikunja.Task, advice string) error {
	if !s.Policy.Closing.RequireChecklist {
		return nil
	}
	open := 0
	for _, item := range richtext.Checklist(current.Description) {
		if !item.Checked {
			open++
		}
	}
	if open == 0 {
		return nil
	}
	noun, verb := "items", "remain"
	if open == 1 {
		noun, verb = "item", "remains"
	}
	return board.Fail(board.Refused, "CLOSING_CHECKLIST_OPEN: %s cannot be closed because closing.require_checklist is enabled "+
		"and %d checklist %s %s open. %s", current.Identifier, open, noun, verb, advice)
}

// reviewLaneFor resolves closing.review_lane before the first write. It refuses if the project has
// no kanban view, lacks the lane, or maps it to the closing lane.
func reviewLaneFor(ctx context.Context, s *board.Session, projectID int64) (*board.Lane, error) {
	review := s.Policy.Closing.ReviewLane
	if review == "" {
		return nil, nil
	}
	lane, err := s.PolicyLane(ctx, projectID, review)
	if err != nil {
		switch codeOf(err) {
		case board.NotFound:
			return nil, board.Fail(board.Refused, "CLOSING_REVIEW_LANE_MISSING: closing.review_lane %q is not available on project %d: %s",
				review, projectID, err)
		case board.Ambiguous:
			return nil, board.Fail(board.Ambiguous, "CLOSING_REVIEW_LANE_AMBIGUOUS: closing.review_lane %q is ambiguous on project %d: %s",
				review, projectID, err)
		}
		return nil, err
	}
	if lane.Closes {
		return nil, board.Fail(board.Refused, "CLOSING_REVIEW_LANE_INVALID: closing.review_lane %q is the closing lane of project %d; choose a non-closing lane",
			review, projectID)
	}
	if s.LanePriority(lane) != 0 {
		return nil, board.Fail(board.Refused, "CLOSING_REVIEW_LANE_INVALID: closing.review_lane %q is a severity lane on project %d; choose a non-severity lane",
			review, projectID)
	}
	return &lane, nil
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

// commentWithPRHTML renders body as Markdown to HTML and appends the normalized PR reference
// literally so Markdown context (such as unclosed code fences or plain-text fallback) cannot
// corrupt or escape it. When inline is true and the rendered HTML ends with </p>, the PR line
// follows <br> inside that paragraph; otherwise it is appended as its own <p> element.
func commentWithPRHTML(body, pr string, inline bool) string {
	bodyHTML := ""
	if body != "" {
		bodyHTML = richtext.ToHTML(body)
	}
	if pr == "" {
		return bodyHTML
	}
	line := "PR: " + html.EscapeString(pr)
	if inline && strings.HasSuffix(bodyHTML, "</p>") {
		return strings.TrimSuffix(bodyHTML, "</p>") + "<br>" + line + "</p>"
	}
	return bodyHTML + "<p>" + line + "</p>"
}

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
	name:        "vikunja_delete_task",
	description: `Trash a task that should never have been there. Needs confirm=true. Close finished work with vikunja_complete_task.`,
	effect:      replacesOnce,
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
	Task          taskRow  `json:"task"`
}

var assign = tool[assignArgs, assignResult]{
	name:        "vikunja_assign",
	description: `Change the people of a task. mode is add, remove or set; set replaces all, so set with an empty list removes all.`,
	effect:      replaces, // A repeated remove can take a person whose username is spelled in another case.
	defaults:    assignArgs{Mode: "add"},
	run:         runAssign,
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
		people, err = s.Assigned(ctx, current, in.Usernames)
	} else {
		people, err = s.People(ctx, current.ProjectID, in.Usernames)
	}
	if err != nil {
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
	s.Step()
	result.Changed = board.Usernames(people)
	changed, err := s.TaskByID(ctx, current.ID)
	result.Task = confirm(s, changed)
	return result, err
}
