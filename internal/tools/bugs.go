package tools

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const (
	// staleDays is how long a bug can be in progress without a change before it counts as forgotten.
	staleDays = 14
	untriaged = "untriaged"
	// shownSkipped keeps the bugs that are not ready from filling the answer.
	shownSkipped = 10
)

type listBugsArgs struct {
	Severity           *string   `json:"severity"`
	Component          *string   `json:"component"`
	IncludeDone        args.Bool `json:"include_done"`
	IncludeDescription args.Bool `json:"include_description"`
	Project            *args.Ref `json:"project"`
	Page               args.Int  `json:"page"`
	Limit              args.Int  `json:"limit"`
	ReadyOnly          args.Bool `json:"ready_only"`
	Search             *string   `json:"search"`
}

type listBugsResult struct {
	ProjectID int64 `json:"project_id"`
	Count     int   `json:"count"`
	vikunja.Meta
	BySeverity        map[string]int `json:"by_severity"`
	BySeverityPartial bool           `json:"by_severity_partial"`
	StaleInProgress   int            `json:"stale_in_progress"`
	Bugs              []bug          `json:"bugs"`
	// These two are only there for ready_only.
	SkippedBlocked *[]skipped `json:"skipped_blocked,omitzero"`
	SkippedTotal   *int       `json:"skipped_total,omitzero"`
}

// bug is a row of the list. Like taskRow, it leaves out what is empty.
type bug struct {
	ID               int64    `json:"id"`
	Identifier       string   `json:"identifier"`
	Title            string   `json:"title"`
	Component        string   `json:"component,omitempty"`
	Severity         string   `json:"severity,omitempty"`
	Done             bool     `json:"done"`
	Labels           []string `json:"labels"`
	URL              string   `json:"url"`
	Lane             string   `json:"lane,omitempty"`
	BlockedBy        []string `json:"blocked_by,omitempty"`
	AgeDays          int      `json:"age_days"`
	LastActivityDays int      `json:"last_activity_days"`
	Description      string   `json:"description,omitempty"`
}

var listBugs = tool[listBugsArgs, listBugsResult]{
	name: "vikunja_list_bugs",
	description: `List the open bugs that can be worked on now, worst first. Blocked ones, those in progress and assessments are left out: skipped_blocked names the worst 10, skipped_total counts them. ready_only=false lists them too.

severity, component and search (a text in the title) narrow the list. by_severity counts every bug that was read; by_severity_partial says that the board has more.`,
	readOnly: true,
	defaults: listBugsArgs{Page: 1, Limit: vikunja.PerPage, ReadyOnly: true},
	run:      runListBugs,
}

func runListBugs(ctx context.Context, s *board.Session, in listBugsArgs) (listBugsResult, error) {
	var none listBugsResult
	page, limit, err := limits(in.Page, in.Limit)
	if err != nil {
		return none, err
	}
	severity := strings.TrimSpace(text(in.Severity))
	if severity != "" {
		if severity, _, err = severityOf(s, severity); err != nil {
			return none, err
		}
	}
	component := strings.ToLower(strings.TrimSpace(text(in.Component)))
	search := strings.ToLower(strings.TrimSpace(text(in.Search)))
	project, err := s.ProjectOrBoard(ctx, given(in.Project))
	if err != nil {
		return none, err
	}
	query, err := withLabel(ctx, s, s.Policy.Labels.Bug, bool(in.IncludeDone))
	if err != nil {
		return none, err
	}
	query.Set("expand", "buckets")
	pinned, err := s.Pinned(ctx)
	if err != nil {
		return none, err
	}
	kanban, err := s.Kanban(ctx, project.ID)
	if err != nil && codeOf(err) != board.NotFound {
		return none, err
	}

	result := listBugsResult{ProjectID: project.ID, BySeverity: map[string]int{untriaged: 0}}
	for name := range s.Policy.Severities {
		result.BySeverity[name] = 0
	}
	// The filters apply to the whole board and not to a page of it, so the page is cut here.
	now, found, left, start := time.Now(), []bug{}, []skipped{}, (page-1)*limit
	whole, err := vikunja.ReadEach(ctx, s.Call, vikunja.ListTasksIn.With(project.ID), query, func(one vikunja.Task) {
		row := showBug(s, one, laneOf(one, kanban.ID), now)
		result.BySeverity[cmp.Or(row.Severity, untriaged)]++
		if !row.Done && s.InProgress(row.Lane) && row.LastActivityDays > staleDays {
			result.StaleInProgress++
		}
		if severity != "" && row.Severity != severity || component != "" && row.Component != component ||
			!strings.Contains(strings.ToLower(row.Title), search) {
			return
		}
		if bool(in.ReadyOnly) && !row.Done {
			// Only the lane and the blockers count here: a bug that is also an epic stays in the list.
			if why := notReady(s, one, row.Lane, s.Policy.Labels.Epic, pinned); why != nil {
				left = append(left, *why)
				return
			}
		}
		if in.IncludeDescription && len(found) >= start && len(found) < start+limit { // No other one is shown.
			row.Description = richtext.ToMarkdown(one.Description)
		}
		row.BlockedBy, _ = openTasks(one, "blocked", pinned)
		found = append(found, row)
	})
	if err != nil {
		return none, err
	}
	result.BySeverityPartial = !whole
	if in.ReadyOnly {
		skippedTotal := len(left)
		left = left[:min(shownSkipped, skippedTotal)]
		result.SkippedBlocked, result.SkippedTotal = &left, &skippedTotal
	}
	total := len(found)
	pages := max(1, (total+limit-1)/limit)
	result.Meta = vikunja.Meta{Page: page, PerPage: limit, Total: total, TotalPages: pages, Truncated: page < pages || !whole}
	result.Bugs = found[min(start, total):min(start+limit, total)]
	result.Count = len(result.Bugs)
	return result, nil
}

// withLabel is the query for the tasks with a label, the highest priority first.
func withLabel(ctx context.Context, s *board.Session, title string, done bool) (url.Values, error) {
	known, err := s.KnownLabels(ctx, title)
	if err != nil {
		return nil, err
	}
	filter, err := board.LabelFilter(known, title)
	if err != nil {
		return nil, err
	}
	if filter == "" {
		return nil, board.Fail(board.NotFound, "no label %q on any task that this account can see. "+
			"vikunja_file_bug makes the label for bugs with the first one", title)
	}
	if !done {
		filter = "done = false && " + filter
	}
	return url.Values{"filter": {filter}, "sort_by": {"priority"}, "order_by": {"desc"}}, nil
}

func showBug(s *board.Session, from vikunja.Task, lane string, now time.Time) bug {
	row := bug{
		ID: from.ID, Identifier: from.Identifier, Title: from.Title, Component: componentOf(from.Title), Done: from.Done,
		Labels: board.Titles(from.Labels), URL: showTask(s, from).URL, Lane: lane,
		AgeDays: values.DaysSince(from.Created, now), LastActivityDays: values.DaysSince(from.Updated, now),
	}
	for name, severity := range s.Policy.Severities {
		if severity.Priority == from.Priority {
			row.Severity = name
		}
	}
	return row
}

var componentName = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,39}$`)

// componentOf reads the component from the title of a bug. A sentence that only starts with a word
// and a colon has a capital letter there.
func componentOf(title string) string {
	name, _, ok := strings.Cut(title, ":")
	if name = strings.TrimSpace(name); !ok || !componentName.MatchString(name) {
		return ""
	}
	return name
}

func severityOf(s *board.Session, given string) (string, config.Severity, error) {
	name := strings.ToUpper(strings.TrimSpace(given))
	severity, ok := s.Policy.Severities[name]
	if !ok {
		return "", severity, fmt.Errorf("unknown severity %q: use one of %s", given, strings.Join(slices.Sorted(maps.Keys(s.Policy.Severities)), ", "))
	}
	return name, severity, nil
}
