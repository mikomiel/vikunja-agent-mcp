package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type createTaskArgs struct {
	Title       string    `json:"title" arg:"required"`
	Project     *args.Ref `json:"project"`
	Description *string   `json:"description"`
	fields
	Labels                 *args.Names     `json:"labels"`
	Assignees              *args.Names     `json:"assignees"`
	Lane                   *args.Ref       `json:"lane"`
	CreateProjectIfMissing args.Bool       `json:"create_project_if_missing"`
	Checklist              *args.Sentences `json:"checklist"`
	Parent                 *args.Ref       `json:"parent"`
	RelatedTo              *args.Refs      `json:"related_to"`
	BlockedBy              *args.Refs      `json:"blocked_by"`
}

type createTaskResult struct {
	CreatedProject *project              `json:"created_project,omitempty"`
	Labels         []board.AttachedLabel `json:"labels,omitempty"`
	Assignees      *assigneeChange       `json:"assignees,omitempty"`
	Lane           *stated               `json:"lane,omitzero"`
	Relations      []relation            `json:"relations,omitempty"`
	Task           task                  `json:"task"`
}

// newTask is the body that creates a task. The lane and the people are part of it, so a task is
// never there without them.
type newTask struct {
	changes
	BucketID  *int64  `json:"bucket_id,omitzero"`
	Assignees []idRef `json:"assignees,omitempty"`
}

type assigneeChange struct {
	Mode      string   `json:"mode"`
	Usernames []string `json:"usernames"`
}

type relation struct {
	TaskID      int64  `json:"task_id"`
	OtherTaskID int64  `json:"other_task_id"`
	Kind        string `json:"kind"`
	Inverse     string `json:"inverse_on_other_task"`
}

// The error number of Vikunja for a relation that is already there.
const relationAlreadyExists = 4008

// relate makes a relation. One that is already there is what the caller asked for.
func relate(ctx context.Context, s *board.Session, link relation) error {
	refused := s.Write(ctx, vikunja.CreateRelation.With(link.TaskID),
		map[string]any{"task_id": link.TaskID, "other_task_id": link.OtherTaskID, "relation_kind": link.Kind}, nil)
	if failed, ok := errors.AsType[*vikunja.Error](refused); !ok || failed.Number != relationAlreadyExists {
		return refused
	}
	// The error does not say which relation is in the way, so it may be another one.
	task, err := s.TaskByID(ctx, link.TaskID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(task.Related[link.Kind], func(one vikunja.Task) bool { return one.ID == link.OtherTaskID }) {
		return nil
	}
	return refused
}

var createTask = tool[createTaskArgs, createTaskResult]{
	name: "vikunja_create_task",
	description: `Create a task, with its dates, people, labels, lane and relations in one call. The description is Markdown: "- [ ] step" makes an item that vikunja_check_item can tick.

Without project, the task goes to the pinned project or to the Inbox of the person. due_date takes a date, today, tomorrow or +3d; "none" means no date. remind_before_due and repeat_every take a duration such as 30m or 1d. priority is 0 to 5, a name such as high, or a severity such as P1. Several labels or assignees go in an array, or in one text with commas. checklist adds open items. parent makes it a subtask. create_project_if_missing needs the full name of the project, and makes it when there is none.

An error with task_id means that the task exists: do not create it again, but read the task and do only what is missing.`,
	run: runCreateTask,
}

func runCreateTask(ctx context.Context, s *board.Session, in createTaskArgs) (createTaskResult, error) {
	var result createTaskResult
	if strings.TrimSpace(in.Title) == "" {
		return result, errNoTitle
	}
	in.Lane, in.Project, in.Parent = given(in.Lane), given(in.Project), given(in.Parent)
	asked, err := in.changes(clockOf(s), s.Policy.Priorities())
	if err != nil {
		return result, err
	}
	body := newTask{changes: asked}
	body.Title = &in.Title
	if description := richtext.ToHTML(text(in.Description)); description != "" || in.Checklist != nil {
		if in.Checklist != nil && len(*in.Checklist) > 0 {
			checklist, err := richtext.ChecklistHTML(*in.Checklist)
			if err != nil {
				return result, err
			}
			description += checklist
		}
		body.Description = &description
	}
	wanted, err := relationsTo(ctx, s,
		others{"parenttask", list1(in.Parent)}, others{"related", list(in.RelatedTo)}, others{"blocked", list(in.BlockedBy)})
	if err != nil {
		return result, err
	}
	project, missing, err := projectForTask(ctx, s, in)
	if err != nil {
		return result, err
	}
	if missing && strings.EqualFold(project.Title, s.Policy.Project) { // Then it will be the board.
		if err := s.CheckVocabulary(list(in.Labels)); err != nil {
			return result, err
		}
	}
	labels, err := s.Labels(ctx, project.ID, list(in.Labels))
	if err != nil {
		return result, err
	}
	if missing {
		if project, missing, err = s.NewProject(ctx, project.Title); err != nil {
			return result, err
		}
	}
	if missing { // Still true: this call made it.
		created := showProject(project)
		result.CreatedProject = &created
	}
	people, lane, err := peopleAndLane(ctx, s, project.ID, in.Assignees, in.Lane,
		board.HasLabel(list(in.Labels), s.Policy.Labels.Bug))
	if err != nil {
		if missing {
			err = inNewProject(project, err)
		}
		return result, err
	}

	if lane != nil {
		body.BucketID = &lane.ID
		if priority := s.LanePriority(*lane); priority != 0 {
			body.Priority = &priority
		}
	}
	if people != nil {
		body.Assignees, result.Assignees = idsOf(people), &assigneeChange{"add", board.Usernames(people)}
	}
	var made vikunja.Task
	if err := s.Write(ctx, vikunja.CreateTask.With(project.ID), body, &made); err != nil {
		if missing {
			err = inNewProject(project, err)
		}
		return result, err
	}
	finished, err := finishTask(ctx, s, made, labels, nil, wanted)
	if err != nil {
		return result, err
	}
	result.Labels, result.Relations, result.Task = finished.labels, wanted, showTask(s, finished.task)
	if lane != nil {
		result.Lane = cmp.Or(result.Task.Lane, new(stated)) // Vikunja decides where a task that repeats goes.
	}
	return result, nil
}

// others are the tasks that a call wants one kind of relation to.
type others struct {
	kind string
	refs args.Refs
}

// relationsTo finds the other tasks of relations that are to be made.
func relationsTo(ctx context.Context, s *board.Session, wanted ...others) ([]relation, error) {
	found := []relation{}
	for _, one := range wanted {
		kind, inverse, err := values.RelationKind(one.kind)
		if err != nil {
			return nil, err
		}
		for _, ref := range one.refs {
			other, err := s.Task(ctx, ref)
			if err != nil {
				return nil, err
			}
			found = append(found, relation{OtherTaskID: other.ID, Kind: kind, Inverse: inverse})
		}
	}
	return found, nil
}

// finishedTask is a new task with everything that belongs to it.
type finishedTask struct {
	labels []board.AttachedLabel
	// noLane says why the task is not in its lane. That alone is no failure.
	noLane error
	task   vikunja.Task
}

// finishTask gives a new task its labels, its lane if it still needs one, and its relations, and reads
// it. The task is there now, so an error names it, what it surely has and what is still to do.
func finishTask(ctx context.Context, s *board.Session, made vikunja.Task, labels []vikunja.Label, lane *board.Lane, wanted []relation,
) (done finishedTask, err error) {
	step, has, missing := "labels", []string{}, []string{}
	for _, one := range labels {
		missing = append(missing, "the label "+one.Title)
	}
	if lane != nil {
		missing = append(missing, "the lane "+lane.Title)
	}
	for _, one := range wanted {
		missing = append(missing, fmt.Sprintf("%s %d", one.Kind, one.OtherTaskID))
	}
	finish := func(name string) {
		has = append(has, name)
		missing = slices.DeleteFunc(missing, func(one string) bool { return one == name })
	}
	defer func() {
		if err != nil {
			exists := fmt.Sprintf("the task %s (id %d) exists", made.Identifier, made.ID)
			if len(has) > 0 {
				exists += " and has " + strings.Join(has, ", ")
			}
			advice := "Do not create it again"
			if len(missing) > 0 {
				advice += ": read the task, and then do only what is missing of " + strings.Join(missing, ", ")
			}
			if done.noLane != nil {
				advice += fmt.Sprintf(". Check whether the task is in the lane %s: %v", lane.Title, done.noLane)
			}
			err = partial(made, step, fmt.Errorf("%s, but the step %q failed: %w. %s", exists, step, err, advice))
		}
	}()
	// Others see the task already, and what they change after this call must stay.
	leave, err := s.Turn(ctx, made.ID)
	if err != nil {
		return done, err
	}
	defer leave()
	done.labels, err = s.Attach(ctx, made.ID, labels)
	for _, one := range done.labels {
		finish("the label " + one.Title)
	}
	if err != nil {
		return done, err
	}
	if lane != nil { // The lane can be for bugs only, so the labels come first.
		if done.noLane = s.Move(ctx, made.ID, *lane); done.noLane == nil {
			finish("the lane " + lane.Title)
		}
	}
	step = "relations"
	for i := range wanted {
		wanted[i].TaskID = made.ID
		if err := relate(ctx, s, wanted[i]); err != nil {
			return done, err
		}
		finish(fmt.Sprintf("%s %d", wanted[i].Kind, wanted[i].OtherTaskID))
	}
	step = "read"
	done.task, err = s.TaskByID(ctx, made.ID)
	return done, err
}

// inNewProject says that the call made a project before it failed.
func inNewProject(project vikunja.Project, err error) error {
	return &partialError{
		cause:  fmt.Errorf("the project %s (id %d) was created, but the step \"task\" failed: %w", project.Title, project.ID, err),
		fields: map[string]any{"project_id": project.ID, "failed_step": "task"},
	}
}

// projectForTask returns the project of a new task, and whether it still has to be made.
func projectForTask(ctx context.Context, s *board.Session, in createTaskArgs) (project vikunja.Project, missing bool, err error) {
	switch {
	case in.Project == nil:
		project, err = s.HomeProject(ctx)
	case bool(in.CreateProjectIfMissing) && !in.Project.IsNumber():
		return s.NamedProject(ctx, string(*in.Project))
	default:
		project, err = s.OpenProject(ctx, *in.Project)
	}
	return project, false, err
}

func peopleAndLane(ctx context.Context, s *board.Session, projectID int64, names *args.Names, ref *args.Ref, isBug bool,
) ([]vikunja.User, *board.Lane, error) {
	people, err := s.People(ctx, projectID, list(names))
	if err != nil || ref == nil {
		return people, nil, err
	}
	lane, err := s.Lane(ctx, projectID, *ref)
	if err != nil {
		return nil, nil, err
	}
	return people, &lane, s.CheckLane(ctx, lane, isBug)
}

type updateTaskArgs struct {
	TaskID      args.Ref `json:"task_id" arg:"required"`
	Title       *string  `json:"title"`
	Description *string  `json:"description"`
	StartDate   *string  `json:"start_date"`
	fields
	PercentDone      *args.Int   `json:"percent_done"`
	ClearReminders   args.Bool   `json:"clear_reminders"`
	Project          *args.Ref   `json:"project"`
	Assignees        *args.Names `json:"assignees"`
	Labels           *args.Names `json:"labels"`
	RemoveLabels     *args.Names `json:"remove_labels"`
	Lane             *args.Ref   `json:"lane"`
	ReplaceChecklist args.Bool   `json:"replace_checklist"`
	Since            *string     `json:"if_unchanged_since"`
}

type updateTaskResult struct {
	Assignees *assigneeChange       `json:"assignees,omitempty"`
	Detached  *[]string             `json:"detached,omitzero"`
	Labels    []board.AttachedLabel `json:"labels,omitzero"`
	Lane      *stated               `json:"lane,omitzero"`
	Task      task                  `json:"task"`
}

var updateTask = tool[updateTaskArgs, updateTaskResult]{
	name: "vikunja_update_task",
	description: `Change fields, people, labels and lane of a task in one call. What you do not pass stays as it is. The description is Markdown: "- [ ] step" makes an item that vikunja_check_item can tick.

"none" clears due_date, start_date or repeat_every. project moves the task and keeps its id, comments and relations. assignees replaces the people, and an empty list changes nobody: vikunja_assign with mode set and an empty list removes all. reminders and remind_before_due together replace all reminders. labels adds and remove_labels removes; several names go in an array, or in one text with commas. priority is 0 to 5, a name such as high, or a severity such as P1. A new description for a task with a checklist is refused unless replace_checklist is true. if_unchanged_since takes updated and refuses a changed task; a lane move can go unnoticed. To finish a task, use vikunja_complete_task.`,
	run: runUpdateTask,
}

func runUpdateTask(ctx context.Context, s *board.Session, in updateTaskArgs) (result updateTaskResult, err error) {
	body, err := in.body(clockOf(s), s.Policy.Priorities())
	if err != nil {
		return result, err
	}
	in.Lane, in.Project = given(in.Lane), given(in.Project)
	names, added, removed := list(in.Assignees), list(in.Labels), list(in.RemoveLabels)
	if body == (changes{}) && in.Description == nil && in.Project == nil && len(names)+len(added)+len(removed) == 0 && in.Lane == nil {
		return result, errNothing
	}
	current, done, err := s.TaskInTurn(ctx, in.TaskID)
	if err != nil {
		return result, err
	}
	defer done()
	if err := unchangedSince(current, in.Since); err != nil {
		return result, err
	}
	projectID := current.ProjectID
	if in.Project != nil {
		target, err := s.OpenProject(ctx, *in.Project)
		if err != nil {
			return result, err
		}
		projectID, body.ProjectID = target.ID, &target.ID
	}
	if in.Description != nil {
		if err := s.CheckDescription(current); err != nil {
			return result, err
		}
		if !in.ReplaceChecklist && len(richtext.Checklist(current.Description)) > 0 {
			return result, errTaskList
		}
		description := richtext.WriteOver(current.Description, *in.Description)
		body.Description = &description
	}
	leaving := map[int64]bool{}
	for _, title := range removed {
		for _, one := range board.LabelsLike(current.Labels, title) {
			leaving[one.ID] = true
		}
	}
	var kept []string
	for _, one := range current.Labels {
		if !leaving[one.ID] {
			kept = append(kept, one.Title)
		}
	}
	// A label that the task has is no guess, also when another label has the same title.
	missing := slices.DeleteFunc(slices.Clone(added), func(title string) bool { return slices.Contains(kept, title) })
	labels, err := s.Labels(ctx, projectID, missing)
	if err != nil {
		return result, err
	}
	people, lane, err := peopleAndLane(ctx, s, projectID, in.Assignees, in.Lane, board.HasLabel(append(kept, added...), s.Policy.Labels.Bug))
	if err != nil {
		return result, err
	}

	if lane != nil {
		if err := checkClosing(ctx, s, current, *lane); err != nil {
			return result, err
		}
		if priority := s.LanePriority(*lane); priority != 0 {
			body.Priority = &priority
		}
	}
	var made []string
	step := "fields"
	defer func() { err = stopped(current, step, made, err) }()
	if body != (changes{}) {
		if err := s.Write(ctx, vikunja.PatchTask.With(current.ID), body, nil); err != nil {
			return result, err
		}
		made = append(made, step)
	}
	if people != nil {
		step = "assignees"
		if err := s.Write(ctx, vikunja.SetAssignees.With(current.ID), map[string]any{"assignees": idsOf(people)}, nil); err != nil {
			return result, err
		}
		result.Assignees = &assigneeChange{"set", board.Usernames(people)}
		made = append(made, step)
	}
	if lane != nil {
		step = "lane"
		if err := s.Move(ctx, current.ID, *lane); err != nil {
			return result, err
		}
		made = append(made, step)
	}
	step = "labels"
	if len(removed) > 0 {
		result.Detached = &[]string{}
	}
	for _, one := range current.Labels {
		if !leaving[one.ID] {
			continue
		}
		if err := s.Write(ctx, vikunja.DetachLabel.With(current.ID, one.ID), nil, nil); err != nil {
			return result, err
		}
		*result.Detached = append(*result.Detached, one.Title)
		made = append(made, "without the label "+one.Title)
	}
	if len(added) > 0 {
		result.Labels, err = s.Attach(ctx, current.ID, labels)
		for _, one := range result.Labels {
			made = append(made, "with the label "+one.Title)
		}
		if err != nil {
			return result, err
		}
	}
	step = "read"
	changed, err := s.TaskByID(ctx, current.ID)
	result.Task = showTask(s, changed)
	if lane != nil {
		result.Lane = cmp.Or(result.Task.Lane, new(stated))
	}
	return result, err
}

// body returns the changed fields that can be read without asking Vikunja.
func (in updateTaskArgs) body(c clock, severities map[string]int) (changes, error) {
	out, err := in.changes(c, severities)
	if err != nil {
		return out, err
	}
	if out.StartDate, err = c.date(in.StartDate); err != nil {
		return out, fmt.Errorf("start_date: %w", err)
	}
	if out.Title = in.Title; in.Title != nil && strings.TrimSpace(*in.Title) == "" {
		return out, errNoTitle
	}
	if in.PercentDone != nil {
		if *in.PercentDone < 0 || *in.PercentDone > 100 {
			return out, errPercent
		}
		share := float64(*in.PercentDone) / 100
		out.PercentDone = &share
	}
	if in.ClearReminders && out.Reminders == nil {
		out.Reminders = &[]reminder{}
	}
	return out, nil
}

// list returns a list argument, or nothing for one that was not passed.
func list[L ~[]E, E any](value *L) L {
	if value == nil {
		return nil
	}
	return *value
}

func list1(value *args.Ref) args.Refs {
	if value == nil {
		return nil
	}
	return args.Refs{*value}
}
