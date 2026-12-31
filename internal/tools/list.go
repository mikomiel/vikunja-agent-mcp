package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type listTasksArgs struct {
	Project     *args.Ref `json:"project"`
	IncludeDone args.Bool `json:"include_done"`
	DueBefore   *string   `json:"due_before"`
	Filter      *string   `json:"filter"`
	SortBy      string    `json:"sort_by"`
	Page        args.Int  `json:"page"`
	Limit       args.Int  `json:"limit"`
	ReadyOnly   args.Bool `json:"ready_only"`
	Search      *string   `json:"search"`
	Label       *string   `json:"label"`
	Lane        *args.Ref `json:"lane"`
	Parent      *args.Ref `json:"parent"`
}

type listTasksResult struct {
	Count int `json:"count"`
	vikunja.Meta
	Filter string       `json:"filter,omitempty"`
	Tasks  []listedTask `json:"tasks"`
	// SkippedBlocked is only there for ready_only.
	SkippedBlocked *[]skipped `json:"skipped_blocked,omitzero"`
}

// listedTask is a row of the list, with the open tasks that block it.
type listedTask struct {
	taskRow
	BlockedBy []string `json:"blocked_by,omitempty"`
}

type skipped struct {
	Identifier string   `json:"identifier"`
	Title      string   `json:"title"`
	Lane       string   `json:"lane,omitempty"`
	BlockedBy  []string `json:"blocked_by"`
	Reason     string   `json:"reason,omitempty"`
}

var listTasks = tool[listTasksArgs, listTasksResult]{
	name: "vikunja_list_tasks",
	description: `List tasks of all projects or one. vikunja_get_task has the description, lane, checklist and other relations.

filter is Vikunja syntax, such as priority >= 3. parent lists subtasks, in any project. ready_only leaves out blocked, waiting and in-progress tasks, and epics and assessments unless label asks for them. Without project, parent or a pinned project, ready_only keeps tasks in progress. With parent, both lane and ready_only see only the project of the parent.`,
	readOnly: true,
	defaults: listTasksArgs{SortBy: "due_date", Page: 1, Limit: vikunja.PerPage},
	run:      runListTasks,
}

func runListTasks(ctx context.Context, s *board.Session, in listTasksArgs) (listTasksResult, error) {
	none := listTasksResult{Tasks: []listedTask{}}
	page, limit, err := limits(in.Page, in.Limit)
	if err != nil {
		return none, err
	}
	pinned, err := s.Pinned(ctx)
	if err != nil {
		return none, err
	}
	in.Project, in.Lane, in.Parent = given(in.Project), given(in.Lane), given(in.Parent)
	var parent vikunja.Task
	if in.Parent != nil {
		if parent, err = s.Task(ctx, *in.Parent); err != nil {
			return none, err
		}
	}
	project, err := resolveTaskProject(ctx, s, in.Project, pinned)
	if err != nil {
		return none, err
	}
	if project == nil && in.Parent != nil && (bool(in.ReadyOnly) || in.Lane != nil) {
		// Every project has its own lanes, so these two need one.
		project = &vikunja.Project{ID: parent.ProjectID}
	}
	route := vikunja.ListTasks
	if project != nil {
		route = vikunja.ListTasksIn.With(project.ID)
	}
	clauses, err := filters(ctx, s, in, project, pinned, parent)
	if err != nil {
		return none, err
	}
	query := url.Values{"sort_by": {in.SortBy}}
	if len(clauses) > 0 {
		query.Set("filter", strings.Join(clauses, " && "))
	}
	if search := strings.TrimSpace(text(in.Search)); search != "" {
		query.Set("q", search)
	}
	var kanban vikunja.View
	if bool(in.ReadyOnly) {
		if route, kanban, err = readyScope(ctx, s, project, query, true); err != nil {
			return none, err
		}
	}
	found, err := vikunja.ReadPage[vikunja.Task](ctx, s.Call, route, query, page, limit)
	if err != nil {
		return none, orFewer(err, "limit", limit)
	}
	result := listTasksResult{Meta: found.Meta, Filter: query.Get("filter"), Tasks: []listedTask{}}
	left := []skipped{}
	for _, one := range found.Rows {
		if bool(in.ReadyOnly) && !one.Done {
			if why := notReady(s, one, laneOf(one, kanban.ID), text(in.Label), pinned); why != nil {
				left = append(left, *why)
				continue
			}
		}
		one.Buckets = nil
		row := listedTask{taskRow: taskRow(showTask(s, one))}
		row.BlockedBy, _ = openTasks(one, "blocked", pinned)
		result.Tasks = append(result.Tasks, row)
	}
	if in.ReadyOnly {
		result.SkippedBlocked = &left
	}
	result.Count = len(result.Tasks)
	return result, nil
}

// filters returns the conditions of the list, which Vikunja applies together.
func filters(ctx context.Context, s *board.Session, in listTasksArgs, project, pinned *vikunja.Project, parent vikunja.Task) ([]string, error) {
	var clauses []string
	if !in.IncludeDone {
		clauses = append(clauses, "done = false")
	}
	if due := text(in.DueBefore); due != "" {
		bound, err := values.DueBeforeBound(due, time.Now(), s.Settings.Timezone)
		if err != nil {
			return nil, fmt.Errorf("due_before: %w", err)
		}
		clauses = append(clauses, fmt.Sprintf("due_date < '%s'", values.FormatDateTime(bound)))
	}
	if title := strings.TrimSpace(text(in.Label)); title != "" {
		known, err := s.KnownLabels(ctx, title)
		if err != nil {
			return nil, err
		}
		labelled, err := board.LabelFilter(known, title)
		if err != nil {
			return nil, err
		}
		if labelled == "" {
			return nil, board.Fail(board.NotFound, "no label %q on any task that this account can see", title)
		}
		clauses = append(clauses, labelled)
	}
	if in.Lane != nil {
		if project == nil {
			return nil, errors.New("lane needs a project: pass project or parent, or set VIKUNJA_MCP_PINNED_PROJECT")
		}
		lane, err := s.Lane(ctx, project.ID, *in.Lane)
		if err != nil {
			return nil, err
		}
		clauses = append(clauses, fmt.Sprintf("bucket_id = %d", lane.ID))
	}
	if in.Parent != nil {
		ids := []string{"id = 0"}                                // No task has this id, so a parent without subtasks lists nothing.
		for _, one := range related(parent, pinned)["subtask"] { // The answer repeats the filter.
			ids = append(ids, fmt.Sprintf("id = %d", one.ID))
		}
		clauses = append(clauses, "("+strings.Join(ids, " || ")+")")
	}
	if filter := strings.TrimSpace(text(in.Filter)); filter != "" {
		clauses = append(clauses, "("+filter+")")
	}
	return clauses, nil
}

// given returns nothing for an empty reference, which some clients send for an argument that they
// leave out.
func given(ref *args.Ref) *args.Ref {
	if ref != nil && *ref == "" {
		return nil
	}
	return ref
}

// resolveTaskProject picks the project specified by ref, or else pinned.
func resolveTaskProject(ctx context.Context, s *board.Session, ref *args.Ref, pinned *vikunja.Project) (*vikunja.Project, error) {
	if ref == nil {
		return pinned, nil
	}
	found, err := s.Project(ctx, *ref)
	if err != nil {
		return nil, err
	}
	return &found, nil
}

// readyScope selects the task-list route and kanban view for ready_only filtering. Without needLane,
// a list that only shows the lane goes on without it when the lane of a task cannot be read.
// Without a project, every project has its own lanes, so buckets are not expanded.
func readyScope(ctx context.Context, s *board.Session, project *vikunja.Project, query url.Values, needLane bool) (vikunja.Route, vikunja.View, error) {
	if project == nil {
		return vikunja.ListTasks, vikunja.View{}, nil
	}
	query.Set("expand", "buckets")
	kanban, err := s.TaskLanes(ctx, project.ID)
	// No kanban view means no lanes.
	if err != nil && codeOf(err) != board.NotFound && (needLane || codeOf(err) != board.Refused) {
		return vikunja.Route{}, vikunja.View{}, err
	}
	return vikunja.ListTasksIn.With(project.ID), kanban, nil
}

func laneOf(task vikunja.Task, kanban int64) string {
	for _, one := range task.Buckets {
		if one.ProjectViewID == kanban {
			return one.Title
		}
	}
	return ""
}

// notReady says why nobody can take a task now, or returns nil.
func notReady(s *board.Session, task vikunja.Task, lane, asked string, pinned *vikunja.Project) *skipped {
	blockers, _ := openTasks(task, "blocked", pinned)
	name := task.Identifier
	if strings.HasPrefix(name, "#") { // Of a project without an identifier: another one has the same, so it names no task for sure.
		name = fmt.Sprint(task.ID)
	}
	why := skipped{Identifier: name, Title: task.Title, Lane: lane, BlockedBy: append([]string{}, blockers...)}
	titles, rules := board.Titles(task.Labels), s.Policy.Labels
	epic, assessment := rules.Epic, rules.Assessment
	switch {
	case board.HasLabel(titles, rules.Waiting):
		why.Reason = fmt.Sprintf("waits for a person: read the question with vikunja_get_task, and remove the label %q once answered", rules.Waiting)
	case len(why.BlockedBy) > 0 || s.NotReady(lane):
	case board.HasLabel(titles, epic) && values.FoldLabel(asked) != values.FoldLabel(epic):
		why.Reason = fmt.Sprintf("EPIC_CONTAINER: the label %q marks a container of other tasks; list them with parent", epic)
	// Only a bug is an assessment: a board may use a label with this title for other work.
	case board.HasLabel(titles, assessment) && board.HasLabel(titles, rules.Bug) && values.FoldLabel(asked) != values.FoldLabel(assessment):
		why.Reason = fmt.Sprintf("ASSESSMENT: nobody has confirmed it. Once you have, say how in a comment and remove the label %q", assessment)
	default:
		return nil
	}
	return &why
}

// compactTextRunes caps task descriptions, handoffs, and comment bodies when compact=true.
const compactTextRunes = 400

type taskArgs struct {
	TaskID  args.Ref  `json:"task_id" arg:"required"`
	Compact args.Bool `json:"compact"`
}

type getTaskResult struct {
	Task              taskOutput           `json:"task"`
	Relations         map[string][]taskRef `json:"relations,omitzero"`
	SubtaskProgress   string               `json:"subtask_progress,omitempty"`
	Checklist         []richtext.Item      `json:"checklist,omitempty"`
	ChecklistProgress string               `json:"checklist_progress,omitempty"`
	Updated           string               `json:"updated,omitempty"`
	Comments          commentSummary       `json:"comments"`
}

var getTask = tool[taskArgs, getTaskResult]{
	name:        "vikunja_get_task",
	description: `Read one task: description, lane, relations, checklist, handoff, question. task_id: DEMO-12 or id. Pass updated as if_unchanged_since (comments change it). compact=true trims.`,
	readOnly:    true,
	run: func(ctx context.Context, s *board.Session, in taskArgs) (getTaskResult, error) {
		found, unread, err := readWithComments(ctx, s, in.TaskID)
		if err != nil {
			return getTaskResult{}, err
		}
		pinned, err := s.Pinned(ctx)
		if err != nil {
			return getTaskResult{}, err
		}
		shown := showTask(s, found)
		markdown := richtext.ToMarkdown(found.Description)
		rels := related(found, pinned)
		result := getTaskResult{Relations: rels, Updated: found.Updated}
		if in.Compact {
			small := compactTaskOf(shown, markdown)
			result.Task = taskOutput{compact: &small}
			if len(rels) == 0 {
				result.Relations = nil
			}
		} else {
			shown.Lane = cmp.Or(shown.Lane, new(stated)) // Null also when the reply does not speak of lanes.
			desc := stated(markdown)
			shown.Description = &desc
			result.Task = taskOutput{full: &shown}
		}
		if all := len(found.Related["subtask"]); all > 0 {
			_, open := openTasks(found, "subtask", pinned)
			result.SubtaskProgress = fmt.Sprintf("%d/%d", all-open, all)
		}
		if items := richtext.Checklist(found.Description); len(items) > 0 {
			result.Checklist, result.ChecklistProgress = items, richtext.Progress(items)
		}
		result.Comments = summarize(ctx, s, found, unread, bool(in.Compact))
		return result, nil
	},
}

type listCommentsArgs struct {
	TaskID  args.Ref  `json:"task_id" arg:"required"`
	Page    args.Int  `json:"page"`
	Limit   args.Int  `json:"limit"`
	Newest  *args.Int `json:"newest"`
	Compact args.Bool `json:"compact"`
}

type listCommentsResult struct {
	TaskID int64    `json:"task_id"`
	Task   *taskRef `json:"task,omitzero"`
	Count  int      `json:"count"`
	vikunja.Meta
	Partial  bool      `json:"partial,omitzero"`
	Note     string    `json:"note,omitempty"`
	Comments []comment `json:"comments"`
}

type comment struct {
	ID        int64   `json:"id"`
	Author    *author `json:"author,omitempty"`
	Comment   string  `json:"comment"`
	Truncated bool    `json:"truncated,omitzero"`
	Created   *string `json:"created,omitempty"`
	Updated   *string `json:"updated,omitempty"`
}

// author has the name that people read next to a comment.
type author struct {
	person
	Name string `json:"name,omitempty"`
}

var listComments = tool[listCommentsArgs, listCommentsResult]{
	name:        "vikunja_list_comments",
	description: `List task comments, oldest first. newest=5: the last 5. compact=true trims.`,
	readOnly:    true,
	defaults:    listCommentsArgs{Page: 1, Limit: vikunja.PerPage},
	run: func(ctx context.Context, s *board.Session, in listCommentsArgs) (listCommentsResult, error) {
		none := listCommentsResult{}
		page, limit, err := limits(in.Page, in.Limit)
		if err != nil {
			return none, err
		}
		if in.Newest != nil {
			if err := checkNewest(int(*in.Newest), page, limit); err != nil {
				return none, err
			}
		}
		task, err := s.Task(ctx, in.TaskID)
		if err != nil {
			return none, err
		}
		if in.Newest != nil {
			return newestComments(ctx, s, task, int(*in.Newest), bool(in.Compact))
		}
		found, err := vikunja.ReadPage[vikunja.Comment](ctx, s.Call, vikunja.ListComments.With(task.ID), nil, page, limit)
		if err != nil {
			return none, orFewer(err, "limit", limit)
		}
		rows, meta, partial, note := found.Rows, found.Meta, false, ""
		tooManyNote := func(total int) string {
			return fmt.Sprintf("this task has %d comments (more than %d), so ties across page borders could not be checked; some comments may repeat or be missing",
				total, 2*vikunja.MaxRows)
		}
		if found.TotalPages <= 1 {
			slices.SortFunc(rows, byAge)
		} else if found.Total > 2*vikunja.MaxRows {
			slices.SortFunc(rows, byAge)
			partial, note = true, tooManyNote(found.Total)
		} else {
			got, err := readCommentsForList(ctx, s, task.ID)
			if err != nil {
				return none, err
			}
			switch {
			case got.tooMany:
				slices.SortFunc(rows, byAge)
				partial, note = true, tooManyNote(got.total)
			case got.partial:
				// Keep Vikunja's page and metadata together instead of mixing len(got.rows) with got.total.
				slices.SortFunc(rows, byAge)
				partial = true
				if len(got.rows) == 0 {
					note = "comment count changed while reading; read again for a complete list"
				} else if got.changed || got.churn {
					note = fmt.Sprintf("comment count changed while reading (read %d of %d comments); read again for a complete list", len(got.rows), got.total)
				} else {
					note = fmt.Sprintf("only %d of %d comments could be read because Vikunja returned an unstable order for comments of the same second", len(got.rows), got.total)
				}
			default:
				all := got.rows
				slices.SortFunc(all, byAge)
				pageSize := limit
				if found.PerPage > 0 && found.PerPage < pageSize {
					pageSize = found.PerPage
				}
				start := min((page-1)*pageSize, len(all))
				end := min(start+pageSize, len(all))
				rows = all[start:end]
				pages := 0
				if len(all) > 0 {
					pages = (len(all) + pageSize - 1) / pageSize
				}
				meta = vikunja.Meta{Page: page, PerPage: pageSize, Total: got.total, TotalPages: pages, Truncated: page < pages}
			}
		}
		return listed(ctx, task, rows, meta, partial, note, bool(in.Compact))
	},
}

func listed(ctx context.Context, task vikunja.Task, rows []vikunja.Comment, meta vikunja.Meta, partial bool, note string,
	compact bool) (listCommentsResult, error) {
	result := listCommentsResult{
		TaskID:   task.ID,
		Count:    len(rows),
		Meta:     meta,
		Partial:  partial,
		Note:     note,
		Comments: []comment{},
	}
	if !compact {
		ref := refTo(task)
		result.Task = &ref
	}
	for _, one := range rows {
		if ctx.Err() != nil { // A long comment takes a while, and a page can have many of them.
			return listCommentsResult{}, &vikunja.Error{Kind: vikunja.Timeout,
				Message: "the call ended before all comments were converted: ask for fewer of them with newest or limit"}
		}
		if compact {
			result.Comments = append(result.Comments, compactComment(one))
		} else {
			result.Comments = append(result.Comments, showComment(one))
		}
	}
	return result, nil
}

// spareComments are read with the newest ones, so that comments of one second at the end of the page
// seldom make a read of all comments necessary.
const spareComments = 10

func checkNewest(count, page, limit int) error {
	if most := vikunja.PerPage - spareComments; count < 1 || count > most {
		return fmt.Errorf("newest must be from 1 to %d: read more comments with page and limit", most)
	}
	if page != 1 || limit != vikunja.PerPage {
		return errors.New("newest does not go with page and limit: leave them out")
	}
	return nil
}

// newestComments reads the last comments of a task, in most cases with one request.
func newestComments(ctx context.Context, s *board.Session, task vikunja.Task, count int, compact bool) (listCommentsResult, error) {
	found, err := vikunja.ReadPage[vikunja.Comment](ctx, s.Call, vikunja.ListComments.With(task.ID),
		url.Values{"order_by": {"desc"}}, 1, count+spareComments)
	if err != nil {
		return listCommentsResult{}, orFewer(err, "newest", count)
	}
	rows, total, partial, note := found.Rows, found.Total, false, ""
	if len(rows) < total {
		if sure := wholeSeconds(rows); len(sure) >= count {
			rows = sure
		} else {
			// Too many comments of one second, or a server that gives fewer rows.
			all, err := readCommentsForList(ctx, s, task.ID)
			if err != nil {
				return listCommentsResult{}, err
			}
			if all.partial {
				partial, note = true, "Vikunja gives comments of the same second in no fixed order, so one of the newest can be missing"
			} else {
				rows, total = all.rows, all.total
			}
		}
	}
	slices.SortFunc(rows, byAge)
	rows = rows[max(0, len(rows)-count):]
	pages := (total + count - 1) / count
	meta := vikunja.Meta{Page: 1, PerPage: count, Total: total, TotalPages: pages, Truncated: total > len(rows)}
	return listed(ctx, task, rows, meta, partial, note, compact)
}

func showComment(from vikunja.Comment) comment {
	shown := comment{ID: from.ID, Comment: richtext.ToMarkdown(from.Comment), Created: date(from.Created)}
	if updated := date(from.Updated); shown.Created == nil || updated == nil || *updated != *shown.Created {
		shown.Updated = updated // Only a comment that was edited.
	}
	if from.Author != nil {
		shown.Author = &author{person{from.Author.ID, from.Author.Username}, from.Author.Name}
	}
	return shown
}

func compactComment(from vikunja.Comment) comment {
	shown := showComment(from)
	shown.Comment, shown.Truncated = cutRunes(shown.Comment, compactTextRunes)
	if shown.Author != nil {
		shown.Author.Name = ""
	}
	return shown
}

// limits checks the page that a list tool was asked for.
func limits(page, limit args.Int) (int, int, error) {
	if page < 1 || limit < 1 {
		return 0, 0, errors.New("page and limit must be above zero")
	}
	return int(page), min(int(limit), vikunja.PerPage), nil
}

// orFewer says what helps when a page of this many rows is too large.
func orFewer(err error, argument string, limit int) error {
	if failed, ok := errors.AsType[*vikunja.Error](err); ok && failed.Kind == vikunja.TooLarge && limit > 1 {
		return fmt.Errorf("%w. Try again with a smaller %s than %d", err, argument, limit)
	}
	return err
}

func text(value *string) string { return *cmp.Or(value, new(string)) }
