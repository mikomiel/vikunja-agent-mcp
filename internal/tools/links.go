package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type commentArgs struct {
	TaskID  args.Ref `json:"task_id" arg:"required"`
	Comment string   `json:"comment" arg:"required"`
	// These make a handoff.
	Kind       *string `json:"kind"`
	Next       *string `json:"next"`
	NotChecked *string `json:"not_checked"`
	Where      *string `json:"where"`
	// These make a question.
	Options     *args.Choices `json:"options"`
	Recommended *args.Int     `json:"recommended"`
	Person      *string       `json:"person"`
}

type commentResult struct {
	TaskID    int64                `json:"task_id"`
	Task      taskRef              `json:"task"`
	CommentID int64                `json:"comment_id"`
	Label     *board.AttachedLabel `json:"label,omitempty"`
	Mentioned string               `json:"mentioned,omitempty"`
	Note      string               `json:"note,omitempty"`
}

var addComment = tool[commentArgs, commentResult]{
	name:        "vikunja_comment",
	description: `Add a comment in Markdown. kind=handoff hands work over: comment is done, next required. kind=question asks a person (default: actor): options (2-4) and recommended (number).`,
	effect:      adds,
	run:         runAddComment,
}

func runAddComment(ctx context.Context, s *board.Session, in commentArgs) (commentResult, error) {
	if strings.EqualFold(strings.TrimSpace(text(in.Kind)), "question") {
		return askQuestion(ctx, s, in)
	}
	body, err := in.html()
	if err != nil {
		return commentResult{}, err
	}
	task, err := s.Task(ctx, in.TaskID)
	if err != nil {
		return commentResult{}, err
	}
	id, err := s.CommentHTML(ctx, task.ID, body)
	return commentResult{TaskID: task.ID, Task: refTo(task), CommentID: id}, err
}

type relateTasksArgs struct {
	TaskID      args.Ref  `json:"task_id" arg:"required"`
	OtherTaskID args.Ref  `json:"other_task_id" arg:"required"`
	Kind        string    `json:"kind"`
	Remove      args.Bool `json:"remove"`
}

type relateTasksResult struct {
	Related   *relation `json:"related,omitzero"`
	Removed   *relation `json:"removed,omitzero"`
	Task      taskRef   `json:"task"`
	OtherTask taskRef   `json:"other_task"`
}

var relateTasks = tool[relateTasksArgs, relateTasksResult]{
	name: "vikunja_relate_tasks",
	description: `Link two tasks, or unlink them with remove=true.
kind is related, blocking, blocked, duplicateof, subtask or parenttask. blocking, blocked and duplicateof read left to right: task_id is blocking other_task_id. subtask makes other_task_id a subtask of task_id, and parenttask makes other_task_id the parent of task_id. Except for related, swapping the ids adds the opposite link.`,
	effect:   replacesOnce,
	defaults: relateTasksArgs{Kind: "related"},
	run:      runRelateTasks,
}

func runRelateTasks(ctx context.Context, s *board.Session, in relateTasksArgs) (relateTasksResult, error) {
	none := relateTasksResult{}
	kind, inverse, err := values.RelationKind(in.Kind)
	if err != nil {
		return none, err
	}
	task, err := s.Task(ctx, in.TaskID)
	if err != nil {
		return none, err
	}
	other, err := s.Task(ctx, in.OtherTaskID)
	if err != nil {
		return none, err
	}
	if task.ID == other.ID {
		return none, fmt.Errorf("task %d cannot be related to itself", task.ID)
	}
	result := relateTasksResult{Task: refTo(task), OtherTask: refTo(other)}
	link := &relation{TaskID: task.ID, OtherTaskID: other.ID, Kind: kind, Inverse: inverse}
	if in.Remove {
		result.Removed = link
		return result, s.Write(ctx, vikunja.DeleteRelation.ForRelation(task.ID, kind, other.ID), nil, nil)
	}
	result.Related = link
	return result, relate(ctx, s, *link)
}
