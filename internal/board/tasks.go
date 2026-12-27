package board

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

var (
	identifier = regexp.MustCompile(`^(.+)-([0-9]{1,18})$`) // The project may have a hyphen of its own.
	numbered   = regexp.MustCompile(`^#([0-9]{1,18})$`)     // As Vikunja shows a task of a project without an identifier.
	moved      = regexp.MustCompile(`/projects/([0-9]{1,18})/tasks/by-index/([0-9]{1,18})(?:\?|$)`)
)

// Task reads a task by id, by an identifier such as DEMO-12 or, where only one project counts, by its
// number in it such as #21, with its lane and its relations.
func (s *Session) Task(ctx context.Context, ref args.Ref, expand ...string) (vikunja.Task, error) {
	if id, stated := ref.ID(); stated {
		return s.read(ctx, vikunja.ReadTask.With(id), expand...)
	}
	if parts := numbered.FindStringSubmatch(string(ref)); parts != nil {
		project, err := s.onlyProject(ctx, ref)
		if err != nil {
			return vikunja.Task{}, err
		}
		return s.taskAt(ctx, project, number(parts[1]), ref, expand...)
	}
	parts := identifier.FindStringSubmatch(string(ref))
	if parts == nil {
		return vikunja.Task{}, fmt.Errorf("invalid task reference %q: use an id or an identifier such as DEMO-12", ref)
	}
	project, err := s.projectOf(ctx, parts[1], ref)
	if err != nil {
		return vikunja.Task{}, err
	}
	return s.taskAt(ctx, project, number(parts[2]), ref, expand...)
}

// onlyProject returns the project that a reference such as #21 counts in: the pinned one, or else the
// only one that this account can see. An archived one counts too, because its tasks are read by id and
// shown with such a number.
func (s *Session) onlyProject(ctx context.Context, ref args.Ref) (vikunja.Project, error) {
	none := vikunja.Project{}
	var projects []vikunja.Project
	var err error
	if s.Settings.PinnedProject != "" {
		projects, err = s.Projects(ctx)
	} else {
		var whole bool
		projects, whole, err = vikunja.ReadMost[vikunja.Project](ctx, s.Call, vikunja.ListProjects, url.Values{"is_archived": {"true"}})
		if err == nil && !whole {
			err = s.tooMany()
		}
	}
	if err != nil {
		return none, err
	}
	if len(projects) != 1 {
		return none, Fail(Ambiguous, "TASK_NUMBER_AMBIGUOUS: %s counts within one project, and this call may see %d. "+
			"Use the id of the task, which is another number", ref, len(projects))
	}
	return projects[0], nil
}

// projectOf returns the project with the identifier that the reference starts with.
func (s *Session) projectOf(ctx context.Context, prefix string, ref args.Ref) (vikunja.Project, error) {
	none := vikunja.Project{}
	projects, err := s.Projects(ctx)
	if err != nil {
		return none, err
	}
	var in []vikunja.Project
	for _, one := range projects {
		if strings.EqualFold(one.Identifier, prefix) {
			in = append(in, one)
		}
	}
	switch len(in) {
	case 0:
		return none, Fail(NotFound, "TASK_IDENTIFIER_UNRESOLVED: no project that this call may see has the identifier %s of %s. "+
			"A task of an archived project is read by its id (visible projects: %s)", prefix, ref, listed(projects))
	case 1:
		return in[0], nil
	default:
		return none, Fail(Ambiguous, "TASK_IDENTIFIER_AMBIGUOUS: several projects have the identifier %s of %s: %s", prefix, ref, listed(in))
	}
}

// taskAt reads the task with this number in the project, or the one that had it and moved away.
func (s *Session) taskAt(ctx context.Context, project vikunja.Project, index int64, ref args.Ref, expand ...string) (vikunja.Task, error) {
	none := vikunja.Task{}
	task, err := s.read(ctx, vikunja.ReadTaskIndex.With(project.ID, index), expand...)
	var failed *vikunja.Error
	if errors.As(err, &failed) && failed.Kind == vikunja.Redirect {
		// The task has another project now. Vikunja remembers its old identifiers, and says where it is.
		if at := moved.FindStringSubmatch(failed.Location); at != nil {
			if err := s.inPin(ctx, number(at[1]), string(ref)); err != nil {
				return none, err
			}
			return s.read(ctx, vikunja.ReadTaskIndex.With(number(at[1]), number(at[2])), expand...)
		}
	}
	if failed != nil && failed.Status == http.StatusNotFound {
		return none, Fail(NotFound, "TASK_IDENTIFIER_UNRESOLVED: the project %s has no task %s", listed([]vikunja.Project{project}), ref)
	}
	return task, err
}

// number reads digits, of which the expressions above take no more than fit.
func number(digits string) int64 {
	value, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0 // No project and no task has this number.
	}
	return value
}

// TaskByID reads a task with its lane and its relations.
func (s *Session) TaskByID(ctx context.Context, id int64) (vikunja.Task, error) {
	return s.read(ctx, vikunja.ReadTask.With(id))
}

// read gets a task with its lane, and with what else expand names.
func (s *Session) read(ctx context.Context, route vikunja.Route, expand ...string) (vikunja.Task, error) {
	var task vikunja.Task
	if err := s.Get(ctx, route, url.Values{"expand": append([]string{"buckets"}, expand...)}, &task); err != nil {
		return vikunja.Task{}, err
	}
	if err := s.inPin(ctx, task.ProjectID, strconv.FormatInt(task.ID, 10)); err != nil {
		return vikunja.Task{}, err
	}
	if len(task.Buckets) > 1 {
		// Each kanban view of a project has its own lanes. The first one counts, as in Lane.
		view, err := s.Kanban(ctx, task.ProjectID)
		if _, none := errors.AsType[*Error](err); err != nil && !none {
			return vikunja.Task{}, err
		}
		task.Buckets = slices.DeleteFunc(task.Buckets, func(one vikunja.Bucket) bool { return one.ProjectViewID != view.ID })
	}
	return task, nil
}

// inPin refuses a task in another project than the pinned one.
func (s *Session) inPin(ctx context.Context, projectID int64, task string) error {
	pinned, err := s.Pinned(ctx)
	if err != nil || pinned == nil || projectID == pinned.ID {
		return err
	}
	return Fail(OutOfScope, "PROJECT_OUT_OF_SCOPE: this server is limited to the project %s; task %s is outside of it",
		listed([]vikunja.Project{*pinned}), task)
}
