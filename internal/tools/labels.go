package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type manageLabelsArgs struct {
	Action  string       `json:"action"`
	TaskID  *args.Ref    `json:"task_id"`
	Labels  *args.Titles `json:"labels"`
	Confirm args.Bool    `json:"confirm"`
}

// Each action fills its own fields. An empty list that an action states is kept.
type manageLabelsResult struct {
	Labels        []vikunja.Label       `json:"labels,omitzero"`
	TaskID        int64                 `json:"task_id,omitzero"`
	Task          *taskRef              `json:"task,omitzero"`
	Attached      []board.AttachedLabel `json:"attached,omitzero"`
	Detached      []string              `json:"detached,omitzero"`
	Deleted       []vikunja.Label       `json:"deleted,omitzero"`
	AlreadyAbsent []string              `json:"already_absent,omitzero"`
}

var manageLabels = tool[manageLabelsArgs, manageLabelsResult]{
	name: "vikunja_manage_labels",
	description: `List the labels, attach them to a task or detach them from it, or delete them.

action is list, attach, detach or delete. attach creates a label that does not exist yet. detach takes labels off one task and keeps the labels. delete removes a label from every task that carries it, so it needs confirm=true, labels as a JSON list and the whole title of each label, as list shows it.`,
	defaults: manageLabelsArgs{Action: "list"},
	run:      runManageLabels,
}

func runManageLabels(ctx context.Context, s *board.Session, in manageLabelsArgs) (manageLabelsResult, error) {
	none := manageLabelsResult{}
	var titles []string
	if in.Labels != nil {
		titles = in.Labels.Names
	}
	switch in.Action {
	case "list":
		known, err := knownLabels(ctx, s)
		return manageLabelsResult{Labels: known}, err
	case "delete":
		// A delete cannot be taken back, so no title of it may come out of a string that is split or
		// decoded.
		if in.Labels != nil && !in.Labels.Listed {
			return none, errors.New(`delete needs labels as a JSON list of whole titles, such as ["docs"]`)
		}
		return deleteLabels(ctx, s, titles, bool(in.Confirm))
	case "attach", "detach":
	default:
		return none, fmt.Errorf("unknown action %q: use list, attach, detach or delete", in.Action)
	}
	if in.TaskID = given(in.TaskID); in.TaskID == nil || len(titles) == 0 {
		return none, fmt.Errorf("action %q needs task_id and labels", in.Action)
	}
	task, done, err := s.TaskInTurn(ctx, *in.TaskID)
	if err != nil {
		return none, err
	}
	defer done()
	ref := refTo(task)
	result := manageLabelsResult{TaskID: task.ID, Task: &ref}
	if in.Action == "attach" {
		// A label that the task has is no guess, also when another label has the same title.
		held := board.Titles(task.Labels)
		missing := slices.DeleteFunc(slices.Clone(titles), func(title string) bool { return slices.Contains(held, title) })
		labels, err := s.Labels(ctx, task.ProjectID, missing)
		if err != nil {
			return none, err
		}
		result.Attached, err = s.Attach(ctx, task.ID, labels)
		return result, attachedSoFar(task, result.Attached, err)
	}
	found, err := resolveLabels(ctx, s, titles, task.Labels, false)
	if err != nil {
		return none, err
	}
	result.Detached = []string{}
	for _, one := range found {
		if one.label.ID == 0 {
			continue
		}
		// Vikunja refuses a label that is not on the task.
		if err := s.Write(ctx, vikunja.DetachLabel.With(task.ID, one.label.ID), nil, nil); err != nil {
			err = fmt.Errorf("cannot detach %q from %s: %w", one.label.Title, task.Identifier, err)
			return none, detachedSoFar(task, result.Detached, err)
		}
		result.Detached = append(result.Detached, one.label.Title)
	}
	return result, nil
}

func attachedSoFar(task vikunja.Task, done []board.AttachedLabel, err error) error {
	if err == nil || len(done) == 0 {
		return err
	}
	titles := make([]string, len(done))
	for i, one := range done {
		titles[i] = one.Title
	}
	return &partialError{
		cause:  fmt.Errorf("%s were attached to %s before this failed: %w", strings.Join(titles, ", "), task.Identifier, err),
		fields: map[string]any{"task_id": task.ID, "attached": done},
	}
}

func detachedSoFar(task vikunja.Task, done []string, err error) error {
	if len(done) == 0 {
		return err
	}
	return &partialError{
		cause:  fmt.Errorf("%s were detached from %s before this failed: %w", strings.Join(done, ", "), task.Identifier, err),
		fields: map[string]any{"task_id": task.ID, "detached": done},
	}
}

func knownLabels(ctx context.Context, s *board.Session) ([]vikunja.Label, error) {
	return vikunja.ReadAll[vikunja.Label](ctx, s.Call, vikunja.ListLabels, nil)
}

type askedLabel struct {
	asked string
	label vikunja.Label // The id is 0 when there is no label of this title.
}

// resolveLabels finds every title before the first write, so that one ambiguous title changes
// nothing. A title is looked for among the labels in first, and among all labels when none of those
// has it. A label that two of the titles name counts once, and so does a missing one in two
// spellings. forDelete also refuses a title that does not say beyond doubt which label it means.
func resolveLabels(ctx context.Context, s *board.Session, titles []string, first []vikunja.Label, forDelete bool,
) ([]askedLabel, error) {
	known, err := knownLabels(ctx, s)
	if err != nil {
		return nil, err
	}
	var found []askedLabel
	for _, title := range titles {
		among := known
		if len(board.LabelsLike(first, title)) > 0 {
			among = first
		}
		label, err := board.FindLabel(among, title)
		if err != nil {
			return nil, err
		}
		if forDelete && label.ID != 0 {
			if err := deletable(known, label, title); err != nil {
				return nil, err
			}
		}
		if !slices.ContainsFunc(found, func(other askedLabel) bool {
			return other.label.ID == label.ID && (label.ID != 0 || values.FoldLabel(other.asked) == values.FoldLabel(title))
		}) {
			found = append(found, askedLabel{title, label})
		}
	}
	return found, nil
}

// deletable refuses the delete of a label that title only resembles, because a delete cannot be taken
// back: a repeated delete of `docs` must not reach `Docs`. The titles of a call come trimmed, so a
// call cannot say that it means a title with white space at an end.
func deletable(known []vikunja.Label, label vikunja.Label, title string) error {
	for _, one := range known {
		if one.Title != title && strings.TrimSpace(one.Title) == title {
			return board.Fail(board.Refused, "the label %q (id %d) has white space at an end of its title, which a call "+
				"cannot pass, so nothing was deleted. Rename or delete that label in Vikunja", one.Title, one.ID)
		}
	}
	if label.Title != title {
		return board.Fail(board.NotFound, "no label is titled %q, so nothing was deleted. %q (id %d) is spelled "+
			"differently: pass that title if you mean it", title, label.Title, label.ID)
	}
	return nil
}

func deleteLabels(ctx context.Context, s *board.Session, titles []string, confirm bool) (manageLabelsResult, error) {
	none := manageLabelsResult{}
	switch {
	case s.Settings.PinnedProject != "":
		return none, board.Fail(board.OutOfScope, "PROJECT_OUT_OF_SCOPE: this server is limited to one project, and "+
			"a deleted label is removed from every task that carries it, also outside that project. "+
			"Delete the label in Vikunja, or take it off one task with action='detach'")
	case len(titles) == 0:
		return none, errors.New("delete needs labels")
	case !confirm:
		return none, fmt.Errorf("refusing to delete %s without confirm=true: deleting a label removes it from "+
			"every task that carries it. To take a label off one task, use action='detach' with its task_id",
			strings.Join(titles, ", "))
	}
	found, err := resolveLabels(ctx, s, titles, nil, true)
	if err != nil {
		return none, err
	}
	result := manageLabelsResult{Deleted: []vikunja.Label{}}
	for _, one := range found {
		if one.label.ID == 0 {
			result.AlreadyAbsent = append(result.AlreadyAbsent, one.asked)
			continue
		}
		if err := s.Write(ctx, vikunja.DeleteLabel.With(one.label.ID), nil, nil); err != nil {
			return none, deletedSoFar(s, result.Deleted, one.asked, err)
		}
		result.Deleted = append(result.Deleted, one.label)
	}
	return result, nil
}

// deletedSoFar explains a refused delete, and names what is gone already.
func deletedSoFar(s *board.Session, done []vikunja.Label, title string, err error) error {
	var failed *vikunja.Error
	if errors.As(err, &failed) && failed.Status == http.StatusForbidden {
		err = board.Fail(board.Refused, "the label %q belongs to another account and %s cannot delete it: only the "+
			"account that made a label can delete it. Ask its owner, or detach it from the task with action='detach'",
			title, s.Actor.Name)
	}
	if len(done) == 0 {
		return err
	}
	return &partialError{
		cause:  fmt.Errorf("%s were deleted before this failed: %w", strings.Join(board.Titles(done), ", "), err),
		fields: map[string]any{"deleted": done},
	}
}
