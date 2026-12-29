package tools

import (
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// task is one task in full, for vikunja_get_task. It states every field, so that a caller sees what
// is not set.
type task struct {
	ID          int64            `json:"id"`
	Identifier  string           `json:"identifier"`
	Title       string           `json:"title"`
	Done        bool             `json:"done"`
	ProjectID   int64            `json:"project_id"`
	Priority    int              `json:"priority"`
	PercentDone float64          `json:"percent_done"`
	RepeatAfter int64            `json:"repeat_after"`
	DueDate     *string          `json:"due_date"`
	StartDate   *string          `json:"start_date"`
	Labels      []vikunja.Label  `json:"labels"`
	Assignees   []person         `json:"assignees"`
	Reminders   []jsontext.Value `json:"reminders"`
	URL         string           `json:"url"`
	Description *stated          `json:"description,omitzero"`
	Lane        *stated          `json:"lane,omitzero"`
}

// taskOutput writes either a full task or a compact task without boxing into any.
type taskOutput struct {
	full    *task
	compact *compactTask
}

func (t taskOutput) MarshalJSON() ([]byte, error) {
	if t.compact != nil {
		return json.Marshal(t.compact)
	}
	return json.Marshal(t.full)
}

// compactTask omits fields that rarely change how a caller acts on a task and caps the description.
type compactTask struct {
	ID                   int64    `json:"id"`
	Identifier           string   `json:"identifier"`
	Title                string   `json:"title"`
	Done                 bool     `json:"done"`
	Priority             int      `json:"priority,omitzero"`
	Lane                 *stated  `json:"lane,omitzero"`
	Labels               []string `json:"labels,omitzero"`
	Assignees            []string `json:"assignees,omitzero"`
	DueDate              *string  `json:"due_date,omitempty"`
	StartDate            *string  `json:"start_date,omitempty"`
	Description          string   `json:"description,omitempty"`
	DescriptionTruncated bool     `json:"description_truncated,omitzero"`
}

func compactTaskOf(from task, markdown string) compactTask {
	out := compactTask{
		ID:         from.ID,
		Identifier: from.Identifier,
		Title:      from.Title,
		Done:       from.Done,
		Priority:   from.Priority,
		DueDate:    from.DueDate,
		StartDate:  from.StartDate,
	}
	if from.Lane != nil && *from.Lane != "" {
		out.Lane = from.Lane
	}
	if len(from.Labels) > 0 {
		out.Labels = board.Titles(from.Labels)
	}
	for _, one := range from.Assignees {
		out.Assignees = append(out.Assignees, one.Username)
	}
	out.Description, out.DescriptionTruncated = cutRunes(markdown, compactTextRunes)
	return out
}

// taskRow is a task in a list and in the answer to a write. It leaves out what is empty, because what
// each answer repeats fills the context of the caller.
type taskRow struct {
	ID          int64            `json:"id"`
	Identifier  string           `json:"identifier"`
	Title       string           `json:"title"`
	Done        bool             `json:"done"`
	ProjectID   int64            `json:"project_id"`
	Priority    int              `json:"priority"`
	PercentDone float64          `json:"percent_done,omitzero"`
	RepeatAfter int64            `json:"repeat_after,omitzero"`
	DueDate     *string          `json:"due_date,omitempty"`
	StartDate   *string          `json:"start_date,omitempty"`
	Labels      []vikunja.Label  `json:"labels,omitempty"`
	Assignees   []person         `json:"assignees,omitempty"`
	Reminders   []jsontext.Value `json:"reminders,omitempty"`
	URL         string           `json:"url"`
	Description *stated          `json:"description,omitempty"`
	Lane        *stated          `json:"lane,omitempty"`
}

type taskName struct {
	ID         int64  `json:"id"`
	Identifier string `json:"identifier"`
}

// changedTask is one of several tasks after the same change: what a change of several can set, and only
// what is there.
type changedTask struct {
	taskName
	Done        bool             `json:"done,omitzero"`
	Priority    int              `json:"priority,omitzero"`
	PercentDone float64          `json:"percent_done,omitzero"`
	RepeatAfter int64            `json:"repeat_after,omitzero"`
	DueDate     *string          `json:"due_date,omitempty"`
	StartDate   *string          `json:"start_date,omitempty"`
	Labels      []string         `json:"labels,omitempty"`
	Assignees   []string         `json:"assignees,omitempty"`
	Reminders   []jsontext.Value `json:"reminders,omitempty"`
	Lane        *stated          `json:"lane,omitempty"`
}

func changedRow(from taskRow) changedTask {
	row := changedTask{
		taskName: taskName{from.ID, from.Identifier}, Done: from.Done, Priority: from.Priority, PercentDone: from.PercentDone,
		RepeatAfter: from.RepeatAfter, DueDate: from.DueDate, StartDate: from.StartDate, Labels: board.Titles(from.Labels),
		Reminders: from.Reminders, Lane: from.Lane,
	}
	for _, one := range from.Assignees {
		row.Assignees = append(row.Assignees, one.Username)
	}
	return row
}

// stated is a text that is null when it is empty. A field without one was not read.
type stated string

func (s stated) MarshalJSON() ([]byte, error) {
	if s == "" {
		return []byte("null"), nil
	}
	return json.Marshal(string(s))
}

type person struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type taskRef struct {
	ID         int64  `json:"id"`
	Identifier string `json:"identifier"`
	Title      string `json:"title"`
	Done       *bool  `json:"done,omitempty"`
}

func refTo(from vikunja.Task) taskRef {
	return taskRef{ID: from.ID, Identifier: from.Identifier, Title: from.Title}
}

// showTask leaves the description out. The tools that return it set it.
func showTask(s *board.Session, from vikunja.Task) task {
	shown := task{
		ID: from.ID, Identifier: from.Identifier, Title: from.Title, Done: from.Done, ProjectID: from.ProjectID,
		Priority: from.Priority, PercentDone: from.PercentDone, RepeatAfter: from.RepeatAfter,
		DueDate: date(from.DueDate), StartDate: date(from.StartDate), Labels: from.Labels,
		Reminders: from.Reminders, URL: fmt.Sprintf("%s/tasks/%d", s.Settings.URL, from.ID),
	}
	for _, one := range from.Assignees {
		shown.Assignees = append(shown.Assignees, person{one.ID, one.Username})
	}
	if from.Buckets != nil {
		shown.Lane = new(stated)
		for _, one := range from.Buckets {
			*shown.Lane = cmp.Or(*shown.Lane, stated(one.Title))
		}
	}
	return shown
}

// confirm is the task in the answer to a write: what it has now, as in a list, without its description.
func confirm(s *board.Session, from vikunja.Task) taskRow { return taskRow(showTask(s, from)) }

func date(stored string) *string {
	if stored = values.RenderDate(stored); stored == "" {
		return nil
	}
	return &stored
}

// related returns the tasks that a task has relations to, by kind. Vikunja sends them without their
// identifiers. Under a pin, the tasks of other projects are left out.
func related(from vikunja.Task, pinned *vikunja.Project) map[string][]taskRef {
	prefix := from.Identifier[:max(0, strings.LastIndex(from.Identifier, "-"))] // Empty for "#12", of a project without one.
	kinds := map[string][]taskRef{}
	for kind, others := range from.Related {
		for _, one := range others {
			if pinned != nil && one.ProjectID != pinned.ID {
				continue
			}
			ref := taskRef{ID: one.ID, Identifier: one.Identifier, Title: one.Title, Done: &one.Done}
			if ref.Identifier == "" && one.ProjectID == from.ProjectID && prefix != "" {
				ref.Identifier = fmt.Sprintf("%s-%d", prefix, one.Index)
			}
			kinds[kind] = append(kinds[kind], ref)
		}
	}
	return kinds
}

// openTasks names the open tasks of one kind of relation, and counts them all. The pin hides the tasks of
// other projects, but not that they are open.
func openTasks(from vikunja.Task, kind string, pinned *vikunja.Project) (names []string, all int) {
	for _, one := range related(from, pinned)[kind] {
		if !*one.Done {
			names = append(names, cmp.Or(one.Identifier, fmt.Sprint(one.ID)))
		}
	}
	for _, one := range from.Related[kind] {
		if !one.Done {
			all++
		}
	}
	if hidden := all - len(names); hidden > 0 {
		names = append(names, fmt.Sprintf("%d outside of the project of this server", hidden))
	}
	return names, all
}
