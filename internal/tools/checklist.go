package tools

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type checkItemArgs struct {
	TaskID  args.Ref  `json:"task_id" arg:"required"`
	Item    args.Ref  `json:"item" arg:"required"`
	Checked args.Bool `json:"checked"`
	Since   *string   `json:"if_unchanged_since"`
}

type checkItemResult struct {
	TaskID    int64           `json:"task_id"`
	Task      taskRef         `json:"task"`
	Item      richtext.Item   `json:"item"`
	Changed   bool            `json:"changed"`
	Checklist []richtext.Item `json:"checklist"`
	Progress  string          `json:"checklist_progress"`
	Updated   string          `json:"updated"`
}

var checkItem = tool[checkItemArgs, checkItemResult]{
	name: "vikunja_check_item",
	description: `Tick one item of the checklist of a task, or open it again with checked=false. The rest of the description stays as it is.

item is the index that vikunja_get_task shows, or the text of the item or a part of it that only one item has. if_unchanged_since takes the updated of an earlier answer: a task that changed since then is refused.`,
	defaults: checkItemArgs{Checked: true},
	run:      runCheckItem,
}

// maxTicks is how often one call writes an item that somebody else opens again.
const maxTicks = 3

// runCheckItem reads the task again after each write: another server or a person can replace the
// description at the same moment, and a tick that is gone must not be reported as made.
func runCheckItem(ctx context.Context, s *board.Session, in checkItemArgs) (checkItemResult, error) {
	var none checkItemResult
	task, err := s.Task(ctx, in.TaskID)
	if err != nil {
		return none, err
	}
	// unchanged refuses a newer version than the one that the caller knows.
	unchanged := func(updated string) error {
		if in.Since == nil || strings.TrimSpace(*in.Since) == updated {
			return nil
		}
		return board.Fail(board.Conflict, "%s changed since %s: it was updated at %s. Nothing was written: "+
			"read its checklist again", task.Identifier, strings.TrimSpace(*in.Since), updated)
	}
	if err := unchanged(task.Updated); err != nil {
		return none, err
	}
	if err := s.CheckDescription(task); err != nil {
		return none, err
	}
	_, item, err := richtext.SetChecklistItem(task.Description, string(in.Item), bool(in.Checked))
	if err != nil {
		return none, fmt.Errorf("%s: %w", task.Identifier, err)
	}
	done, err := s.Turn(ctx, task.ID)
	if err != nil {
		return none, err
	}
	defer done()
	limit, advice := maxTicks, "The call can be repeated"
	if in.Since != nil {
		limit = 1 // The caller allows a change of the version that they know, and of no newer one.
		advice = "Read the checklist; repeat the call only without if_unchanged_since"
	}
	replaced := partial(task, "item", board.Fail(board.Conflict, "the item %q of %s was written, but somebody else replaced the description "+
		"at the same time. Read the checklist again", item.Text, task.Identifier))
	var made []string
	for written := 0; ; written++ {
		stored, err := s.TaskByID(ctx, task.ID)
		if err != nil {
			if written > 0 {
				err = partial(task, "read", fmt.Errorf("the item of %s was written, but not read back: %w. %s", task.Identifier, err, advice))
			}
			return none, err
		}
		if written == 0 {
			if err := unchanged(stored.Updated); err != nil {
				return none, err
			}
		}
		items := richtext.Checklist(stored.Description)
		same := item.Index < len(items) && items[item.Index].Text == item.Text
		switch {
		case !same && written == 0:
			return none, fmt.Errorf("%s: %w", task.Identifier, errChanged)
		case same && items[item.Index].Checked == bool(in.Checked):
			return checkItemResult{
				TaskID: task.ID, Task: refTo(task), Item: items[item.Index], Changed: written > 0,
				Checklist: items, Progress: richtext.Progress(items), Updated: stored.Updated,
			}, nil
		case !same || written == limit:
			return none, replaced
		}
		edited, _, err := richtext.SetChecklistItem(stored.Description, strconv.Itoa(item.Index), bool(in.Checked))
		if err == nil {
			err = s.Write(ctx, vikunja.PatchTask.With(task.ID), changes{Description: &edited}, nil)
		}
		if err != nil {
			return none, stopped(task, "item", made, fmt.Errorf("%s: %w", task.Identifier, err))
		}
		made = []string{fmt.Sprintf("item %q", item.Text)}
	}
}
