package tools

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// fields are the arguments that create and update share.
type fields struct {
	DueDate         *string     `json:"due_date"`
	Priority        *args.Ref   `json:"priority"`
	Reminders       *args.Names `json:"reminders"`
	RemindBeforeDue *string     `json:"remind_before_due"`
	RepeatEvery     *string     `json:"repeat_every"`
	RepeatMode      *string     `json:"repeat_mode"`
}

// changes is the body of a write. It has only the fields that the caller stated, because Vikunja
// keeps every field that a patch leaves out.
type changes struct {
	Title       *string     `json:"title,omitzero"`
	Description *string     `json:"description,omitzero"`
	DueDate     *string     `json:"due_date,omitzero"`
	StartDate   *string     `json:"start_date,omitzero"`
	Priority    *int        `json:"priority,omitzero"`
	PercentDone *float64    `json:"percent_done,omitzero"`
	Reminders   *[]reminder `json:"reminders,omitzero"`
	RepeatAfter *int64      `json:"repeat_after,omitzero"`
	RepeatMode  *int        `json:"repeat_mode,omitzero"`
	ProjectID   *int64      `json:"project_id,omitzero"`
	Done        *bool       `json:"done,omitzero"`
}

type idRef struct {
	ID int64 `json:"id"`
}

func idsOf(people []vikunja.User) []idRef {
	ids := make([]idRef, len(people))
	for i, one := range people {
		ids[i].ID = one.ID
	}
	return ids
}

type reminder struct {
	Reminder       string `json:"reminder,omitempty"`
	RelativeTo     string `json:"relative_to,omitempty"`
	RelativePeriod int64  `json:"relative_period,omitzero"`
}

var repeatModes = map[string]int{"default": 0, "monthly": 1, "from_current_date": 2}

// clock reads the dates of a call in the time zone of the settings.
type clock struct {
	now  time.Time
	zone *time.Location
}

func clockOf(s *board.Session) clock { return clock{time.Now(), s.Settings.Timezone} }

func (c clock) date(value *string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	out := vikunja.NoDate
	if !clears(*value) {
		moment, err := values.ParseDateTime(*value, c.now, c.zone)
		if err != nil {
			return nil, err
		}
		out = values.FormatDateTime(moment)
	}
	return &out, nil
}

// clears reports whether a text says that a field is to be emptied.
func clears(value string) bool {
	word := strings.ToLower(strings.TrimSpace(value))
	return word == "" || word == "none" || word == "null"
}

// changes reads the values of the fields. Every value that cannot be read is an error here, before
// anything is written.
func (f fields) changes(c clock, severities map[string]int) (changes, error) {
	var out changes
	var err error
	if out.DueDate, err = c.date(f.DueDate); err != nil {
		return out, fmt.Errorf("due_date: %w", err)
	}
	if f.Priority != nil {
		priority, err := values.ParsePriority(string(*f.Priority), severities)
		if err != nil {
			return out, err
		}
		out.Priority = &priority
	}
	var reminders []reminder
	for _, one := range list(f.Reminders) {
		if clears(one) {
			return out, errReminder
		}
		moment, err := c.date(&one)
		if err != nil {
			return out, fmt.Errorf("reminders: %w", err)
		}
		reminders = append(reminders, reminder{Reminder: *moment})
	}
	if text(f.RemindBeforeDue) != "" {
		seconds, err := values.ParseDuration(*f.RemindBeforeDue)
		if err != nil {
			return out, fmt.Errorf("remind_before_due: %w", err)
		}
		reminders = append(reminders, reminder{RelativeTo: "due_date", RelativePeriod: -seconds})
	}
	if reminders != nil {
		out.Reminders = &reminders
	}
	if f.RepeatEvery != nil {
		var seconds int64
		if !clears(*f.RepeatEvery) {
			if seconds, err = values.ParseDuration(*f.RepeatEvery); err != nil {
				return out, fmt.Errorf("repeat_every: %w", err)
			}
		}
		out.RepeatAfter = &seconds
	}
	if f.RepeatMode != nil {
		mode, known := repeatModes[strings.ToLower(strings.TrimSpace(*f.RepeatMode))]
		if !known {
			return out, fmt.Errorf("unknown repeat_mode %q: use default, monthly or from_current_date", *f.RepeatMode)
		}
		out.RepeatMode = &mode
	}
	return out, nil
}

var (
	errNothing  = errors.New("nothing to update: pass at least one field")
	errConfirm  = errors.New("deleting a task needs confirm=true. To close finished work, use vikunja_complete_task")
	errNoTitle  = errors.New("title is required and cannot be empty")
	errReminder = errors.New("reminders takes dates. To remove the reminders of a task, use vikunja_update_task with clear_reminders=true")
	errPercent  = errors.New("percent_done must be between 0 and 100")
	errOneTask  = errors.New("title, description, project, remove_labels, replace_checklist and if_unchanged_since are for one task: leave them out, or make one call for each task")
	errRepeats  = board.Fail(board.Refused, "the task repeats, so this lane gives it its next dates instead of closing it, and a repeated call would do that again. "+
		"Close it with vikunja_complete_task")
	errProjects = board.Fail(board.Refused, "this task is in another project than the first one: one call changes the tasks of one project, so make a call for each project")
	errVersion  = errors.New("if_unchanged_since is blank: pass the updated that vikunja_get_task returned")
	errTaskList = board.Fail(board.Refused, "CHECKLIST_OVERWRITE_REFUSED: this task has a checklist, which a new description would replace. "+
		"Tick single items with vikunja_check_item, or pass replace_checklist=true to replace it")
)
