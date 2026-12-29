package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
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
	Task           taskRow               `json:"task"`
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
		s.Settled()
		return nil
	}
	return refused
}

var createTask = tool[createTaskArgs, createTaskResult]{
	name:        "vikunja_create_task",
	description: `Create a task. checklist adds open items to the Markdown description. Without project, it goes to the pinned project or the person's Inbox. priority is 0 to 5 (most urgent), high, or P1. create_project_if_missing needs the full project name.`,
	effect:      adds,
	run:         runCreateTask,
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
		if s.Policy.Attribution.Enabled {
			description = richtext.WithActor(description, "", s.Actor.Name)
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
		s.Step()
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
	result.Labels, result.Relations, result.Task = finished.labels, wanted, confirm(s, finished.task)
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
	s.Step() // The task is there.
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
		s.Settled()
	}
	step = "relations"
	s.Step()
	for i := range wanted {
		wanted[i].TaskID = made.ID
		if err := relate(ctx, s, wanted[i]); err != nil {
			return done, err
		}
		finish(fmt.Sprintf("%s %d", wanted[i].Kind, wanted[i].OtherTaskID))
	}
	step = "read"
	s.Step()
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
	TaskID      args.Tasks `json:"task_id" arg:"required"`
	Title       *string    `json:"title"`
	Description *string    `json:"description"`
	StartDate   *string    `json:"start_date"`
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
	Task      taskRow               `json:"task,omitzero"`
	Tasks     []changedTask         `json:"tasks,omitempty"` // Instead of all others, for several tasks.
}

// maxTasks is how many tasks one call changes. Each takes three reads and its writes, and the call has
// one deadline for all of them.
const maxTasks = 25

var updateTask = tool[updateTaskArgs, updateTaskResult]{
	name: "vikunja_update_task",
	description: `Change a task, or up to 25 of one project alike (not title, description, project, remove_labels or if_unchanged_since). What you omit stays. description is Markdown and replaces the old one; over a checklist it needs replace_checklist=true.

"none" clears a date or repeat_every. A date alone gets 09:00 server time. project moves the task. assignees replaces the people; [] changes nobody: vikunja_assign removes them. reminders and remind_before_due together replace all. labels only adds. priority is 0 to 5 (most urgent), high, or P1. if_unchanged_since refuses a task changed since you read it, but can miss a lane move. Close with vikunja_complete_task.`,
	effect: replaces,
	run:    runUpdateTask,
}

func runUpdateTask(ctx context.Context, s *board.Session, in updateTaskArgs) (updateTaskResult, error) {
	none := updateTaskResult{}
	body, err := in.body(clockOf(s), s.Policy.Priorities())
	if err != nil {
		return none, err
	}
	in.Lane, in.Project = given(in.Lane), given(in.Project)
	if body == (changes{}) && in.Description == nil && in.Project == nil && in.Lane == nil &&
		len(list(in.Assignees))+len(list(in.Labels))+len(list(in.RemoveLabels)) == 0 {
		return none, errNothing
	}
	if in.several() {
		return updateSeveral(ctx, s, in, body)
	}
	return updateOne(ctx, s, in, body, in.TaskID[0], 0)
}

func (in updateTaskArgs) several() bool { return len(in.TaskID) > 1 }

// updateSeveral makes the same change to each task. All checks for all tasks come before the first
// write, and updateOne makes them again in the turn of its task.
func updateSeveral(ctx context.Context, s *board.Session, in updateTaskArgs, body changes) (updateTaskResult, error) {
	var result updateTaskResult
	if len(in.TaskID) > maxTasks {
		return result, fmt.Errorf("task_id has %d entries, and one call changes at most %d tasks", len(in.TaskID), maxTasks)
	}
	if in.Title != nil || in.Description != nil || in.Project != nil || bool(in.ReplaceChecklist) || in.Since != nil || len(list(in.RemoveLabels)) > 0 {
		return result, errOneTask
	}
	var tasks []vikunja.Task
	var within int64 // The project of all tasks: in another one, the name of a lane or a person can mean another.
	for _, ref := range in.TaskID {
		current, err := s.Task(ctx, ref)
		if err == nil && slices.ContainsFunc(tasks, func(one vikunja.Task) bool { return one.ID == current.ID }) {
			continue
		}
		if err == nil {
			within = cmp.Or(within, current.ProjectID)
			_, err = planUpdate(ctx, s, in, body, current, within)
		}
		if err != nil {
			return result, fmt.Errorf("no task was changed, because of %s: %w", ref, err)
		}
		tasks = append(tasks, current)
	}
	for i, one := range tasks {
		// One turn at a time: two calls that each keep turns could wait for each other for ever.
		changed, err := updateOne(ctx, s, in, body, args.Ref(strconv.FormatInt(one.ID, 10)), within)
		if err != nil {
			return result, stoppedAt(tasks, i, err)
		}
		result.Tasks = append(result.Tasks, changedRow(changed.Task))
	}
	return result, nil
}

// stoppedAt explains an error at one of several tasks, and names those before and after it. It has a
// task_id only when a part of the call is done, as every error.
func stoppedAt(tasks []vikunja.Task, at int, err error) error {
	names := func(some []vikunja.Task) (refs []taskName, text string) {
		refs, words := []taskName{}, []string{}
		for _, one := range some {
			refs, words = append(refs, taskName{one.ID, one.Identifier}), append(words, one.Identifier)
		}
		return refs, strings.Join(words, ", ")
	}
	finished, before := names(tasks[:at])
	missing, after := names(tasks[at+1:])
	fields := map[string]any{"identifier": tasks[at].Identifier, "finished": finished, "not_reached": missing}
	if half, ok := errors.AsType[*partialError](err); ok {
		maps.Copy(fields, half.fields)
	} else if at > 0 {
		maps.Copy(fields, partial(tasks[at], "task", err).fields)
	}
	err = fmt.Errorf("stopped at %s: %w", tasks[at].Identifier, err)
	if before != "" {
		err = fmt.Errorf("%w. Finished before it: %s", err, before)
	}
	if after != "" {
		err = fmt.Errorf("%w. Not reached: %s. Call again for these", err, after)
	}
	return &partialError{err, fields}
}

func updateOne(ctx context.Context, s *board.Session, in updateTaskArgs, body changes, ref args.Ref, within int64) (updateTaskResult, error) {
	current, done, err := s.TaskInTurn(ctx, ref)
	if err != nil {
		return updateTaskResult{}, err
	}
	defer done()
	if err := unchangedSince(current, in.Since); err != nil {
		return updateTaskResult{}, err
	}
	plan, err := planUpdate(ctx, s, in, body, current, within)
	if err != nil {
		return updateTaskResult{}, err
	}
	return plan.write(ctx, s, in)
}

// taskUpdate is what a call is going to write to one task.
type taskUpdate struct {
	current vikunja.Task
	body    changes
	people  []vikunja.User
	lane    *board.Lane
	leaving []vikunja.Label
	labels  []vikunja.Label
}

// planUpdate makes every check that needs the task, and writes nothing. The task has to be in the
// project within, unless that is 0.
func planUpdate(ctx context.Context, s *board.Session, in updateTaskArgs, body changes, current vikunja.Task, within int64) (taskUpdate, error) {
	plan := taskUpdate{current: current, body: body}
	if within != 0 && current.ProjectID != within {
		return plan, errProjects
	}
	projectID := current.ProjectID
	if in.Project != nil {
		target, err := s.OpenProject(ctx, *in.Project)
		if err != nil {
			return plan, err
		}
		projectID, plan.body.ProjectID = target.ID, &target.ID
	}
	if in.Description != nil {
		if err := s.CheckDescription(current); err != nil {
			return plan, err
		}
		if !in.ReplaceChecklist && len(richtext.Checklist(current.Description)) > 0 {
			return plan, errTaskList
		}
		description := richtext.WriteOver(current.Description, *in.Description)
		if s.Policy.Attribution.Enabled {
			description = richtext.WithActor(description, current.Description, s.Actor.Name)
		}
		plan.body.Description = &description
	}
	added, removed := list(in.Labels), list(in.RemoveLabels)
	leaving := map[int64]bool{}
	for _, title := range removed {
		for _, one := range board.LabelsLike(current.Labels, title) {
			leaving[one.ID] = true
		}
	}
	var kept []string
	for _, one := range current.Labels {
		if leaving[one.ID] {
			plan.leaving = append(plan.leaving, one)
		} else {
			kept = append(kept, one.Title)
		}
	}
	// A label that the task has is no guess, also when another label has the same title.
	missing := slices.DeleteFunc(slices.Clone(added), func(title string) bool { return slices.Contains(kept, title) })
	var err error
	if plan.labels, err = s.Labels(ctx, projectID, missing); err != nil {
		return plan, err
	}
	plan.people, plan.lane, err = peopleAndLane(ctx, s, projectID, in.Assignees, in.Lane, board.HasLabel(append(kept, added...), s.Policy.Labels.Bug))
	if err != nil || plan.lane == nil {
		return plan, err
	}
	if err := checkClosing(ctx, s, current, *plan.lane); err != nil {
		return plan, err
	}
	if plan.lane.Closes && !current.Done && plan.body.Description != nil {
		next := current
		next.Description = *plan.body.Description
		if err := checkChecklist(s, next, fmt.Sprintf("The lane %s closes the task: remove or tick the open items first", plan.lane.Title)); err != nil {
			return plan, err
		}
	}
	if in.several() && plan.lane.Closes && !current.Done && repeats(current, plan.body) {
		return plan, errRepeats
	}
	if priority := s.LanePriority(*plan.lane); priority != 0 {
		plan.body.Priority = &priority
	}
	return plan, nil
}

// repeats reports whether a task starts over instead of closing, once body is written.
func repeats(current vikunja.Task, body changes) bool {
	after, mode := cmp.Or(body.RepeatAfter, &current.RepeatAfter), cmp.Or(body.RepeatMode, &current.RepeatMode)
	return *after > 0 || *mode == repeatModes["monthly"]
}

// write makes the planned change. The caller has the turn of the task.
func (p taskUpdate) write(ctx context.Context, s *board.Session, in updateTaskArgs) (result updateTaskResult, err error) {
	id := p.current.ID
	var made []string
	step := "fields"
	defer func() { err = stopped(p.current, step, made, err) }()
	if p.body != (changes{}) {
		if err := s.Write(ctx, vikunja.PatchTask.With(id), p.body, nil); err != nil {
			return result, err
		}
		made = append(made, step)
	}
	if p.people != nil {
		step = "assignees"
		s.Step()
		if err := s.Write(ctx, vikunja.SetAssignees.With(id), map[string]any{"assignees": idsOf(p.people)}, nil); err != nil {
			return result, err
		}
		result.Assignees = &assigneeChange{"set", board.Usernames(p.people)}
		made = append(made, step)
	}
	if p.lane != nil {
		step = "lane"
		s.Step()
		if err := s.Move(ctx, id, *p.lane); err != nil {
			return result, err
		}
		made = append(made, step)
	}
	step = "labels"
	s.Step()
	if len(list(in.RemoveLabels)) > 0 {
		result.Detached = &[]string{}
	}
	for _, one := range p.leaving {
		if err := s.Write(ctx, vikunja.DetachLabel.With(id, one.ID), nil, nil); err != nil {
			return result, err
		}
		*result.Detached = append(*result.Detached, one.Title)
		made = append(made, "without the label "+one.Title)
	}
	if len(list(in.Labels)) > 0 {
		result.Labels, err = s.Attach(ctx, id, p.labels)
		for _, one := range result.Labels {
			made = append(made, "with the label "+one.Title)
		}
		if err != nil {
			return result, err
		}
	}
	step = "read"
	s.Step()
	changed, err := s.TaskByID(ctx, id)
	result.Task = confirm(s, changed)
	if p.lane != nil {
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
