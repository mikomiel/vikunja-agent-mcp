package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const (
	maxBugTitle        = 120
	minSteps, maxSteps = 2, 12
)

type fileBugArgs struct {
	Component   string          `json:"component" arg:"required"`
	Summary     string          `json:"summary" arg:"required"`
	Severity    string          `json:"severity" arg:"required"`
	Evidence    string          `json:"evidence" arg:"required"`
	Impact      string          `json:"impact" arg:"required"`
	Fix         string          `json:"fix" arg:"required"`
	FoundWhile  string          `json:"found_while" arg:"required"`
	Labels      *args.Names     `json:"labels"`
	RelatedTo   *args.Refs      `json:"related_to"`
	DuplicateOf *args.Ref       `json:"duplicate_of"`
	Project     *args.Ref       `json:"project"`
	DoneWhen    *args.Sentences `json:"done_when"`
	Parent      *args.Ref       `json:"parent"`
	Assessment  args.Bool       `json:"assessment"`
}

type fileBugResult struct {
	Severity string                `json:"severity"`
	Priority int                   `json:"priority"`
	Labels   []board.AttachedLabel `json:"labels_attached"`
	// LaneMove is null when the config file names no lane for the severity and no lane has its name.
	LaneMove           *laneMove  `json:"lane_move"`
	Relations          []relation `json:"relations"`
	PossibleDuplicates duplicates `json:"possible_duplicates"`
	Task               taskRow    `json:"task"`
}

type laneMove struct {
	Title    string `json:"title,omitempty"`
	BucketID int64  `json:"bucket_id,omitzero"`
	// Error says why the bug is not in the lane.
	Error string `json:"error,omitempty"`
}

var fileBug = tool[fileBugArgs, fileBugResult]{
	name: "vikunja_file_bug",
	description: fmt.Sprintf(`File one defect that you found and do not fix now.

The title is "component: summary", at most %d characters. component is the broken part, a short lowercase name. evidence, impact and fix are Markdown. done_when: %d-%d steps to tick off. assessment=true: unconfirmed. severity, such as P1, sets priority and lane.`, maxBugTitle, minSteps, maxSteps),
	effect: adds,
	run:    runFileBug,
}

func runFileBug(ctx context.Context, s *board.Session, in fileBugArgs) (fileBugResult, error) {
	var none fileBugResult
	name, severity, err := severityOf(s, in.Severity)
	if err != nil {
		return none, err
	}
	in.Project, in.Parent, in.DuplicateOf = given(in.Project), given(in.Parent), given(in.DuplicateOf)
	title, err := bugTitle(in.Component, in.Summary)
	if err != nil {
		return none, err
	}
	description, err := bugDescription(in)
	if err != nil {
		return none, err
	}
	if s.Policy.Attribution.Enabled {
		description = richtext.WithActor(description, "", s.Actor.Name)
	}
	var project vikunja.Project
	if in.Project == nil {
		project, err = s.Board(ctx)
	} else {
		project, err = s.OpenProject(ctx, *in.Project)
	}
	if err != nil {
		return none, err
	}
	wanted, err := relationsTo(ctx, s,
		others{"parenttask", list1(in.Parent)}, others{"related", list(in.RelatedTo)}, others{"duplicateof", list1(in.DuplicateOf)})
	if err != nil {
		return none, err
	}
	labels, err := bugLabels(ctx, s, project.ID, list(in.Labels), bool(in.Assessment))
	if err != nil {
		return none, err
	}
	body := newTask{Title: &title, Description: &description, Priority: &severity.Priority}
	result := fileBugResult{Severity: name, Priority: severity.Priority, Relations: wanted}
	var place *board.Lane
	brief, cancel := aQuarter(ctx)
	defer cancel()
	wantedLane := cmp.Or(severity.Lane, name)
	lane, err := s.PolicyLane(brief, project.ID, wantedLane)
	switch {
	case err == nil:
		place, result.LaneMove = &lane, &laneMove{Title: lane.Title, BucketID: lane.ID}
	case severity.Lane != "" || codeOf(err) != board.NotFound:
		// The bug counts more than its lane, so a board without this lane still gets it.
		result.LaneMove = &laneMove{Error: err.Error()}
	}
	result.PossibleDuplicates = possibleDuplicates(ctx, s, project.ID, title)
	var made vikunja.Task
	if err := s.Write(ctx, vikunja.CreateTask.With(project.ID), body, &made); err != nil {
		return none, err
	}
	finished, err := finishTask(ctx, s, made, labels, place, wanted)
	if err != nil {
		if result.LaneMove != nil && result.LaneMove.Error != "" {
			err = fmt.Errorf("%w. Check whether it is in the lane %s: %s", err, wantedLane, result.LaneMove.Error)
		}
		return none, err
	}
	if finished.noLane != nil {
		result.LaneMove = &laneMove{Error: finished.noLane.Error()}
	}
	result.Labels, result.Task = finished.labels, confirm(s, finished.task)
	return result, nil
}

func bugTitle(component, summary string) (string, error) {
	component, summary = strings.ToLower(strings.TrimSpace(component)), strings.TrimSpace(summary)
	if !strings.HasSuffix(summary, "..") {
		summary = strings.TrimSpace(strings.TrimSuffix(summary, "."))
	}
	switch {
	case !componentName.MatchString(component):
		return "", fmt.Errorf("component %q must be a short name such as importer: at most 40 letters, digits and . _ / -", component)
	case summary == "":
		return "", errors.New("summary must not be blank: say in one line what is wrong")
	case strings.HasPrefix(strings.ToLower(summary), component+":"):
		return "", errors.New("summary must not repeat the component: the title starts with it already")
	}
	title := component + ": " + summary
	if size := utf8.RuneCountInString(title); size > maxBugTitle {
		return "", fmt.Errorf("the title has %d characters and at most %d are allowed: shorten summary, and move the details to evidence", size, maxBugTitle)
	}
	return title, nil
}

// bugDescription is the fixed template of a report, in HTML.
func bugDescription(in fileBugArgs) (string, error) {
	var b strings.Builder
	for _, one := range []struct{ heading, argument, text string }{
		{"Found while", "found_while", in.FoundWhile},
		{"Evidence", "evidence", in.Evidence},
		{"Impact", "impact", in.Impact},
		{"Fix", "fix", in.Fix},
	} {
		if strings.TrimSpace(one.text) == "" {
			return "", fmt.Errorf("%s must not be blank", one.argument)
		}
		b.WriteString("<h3>" + one.heading + "</h3>" + richtext.SectionHTML(one.text))
	}
	steps := list(in.DoneWhen)
	if len(steps) == 0 {
		return b.String(), nil
	}
	if len(steps) < minSteps || len(steps) > maxSteps {
		return "", fmt.Errorf("done_when takes %d to %d steps, not %d", minSteps, maxSteps, len(steps))
	}
	checklist, err := richtext.ChecklistHTML(steps)
	return b.String() + "<h3>Done when</h3>" + checklist, err
}

// bugLabels finds the labels of a new bug. Only the labels of the server, which are the bug label and
// that of an assessment, and, on the board, the labels of its allowed list are made when they are not
// there, so a name that a caller invents does not become a label.
func bugLabels(ctx context.Context, s *board.Session, projectID int64, extra []string, assessment bool) ([]vikunja.Label, error) {
	rules := s.Policy.Labels
	for _, title := range extra {
		switch values.FoldLabel(title) {
		case values.FoldLabel(rules.Deferred):
			return nil, board.Fail(board.Refused, "the label %q is for work that somebody decided to defer, so a new bug cannot have it", title)
		case values.FoldLabel(rules.Epic):
			return nil, board.Fail(board.Refused, "the label %q is for a container of other tasks. File the bug without it, and pass parent", title)
		}
	}
	own := []string{rules.Bug}
	// Naming the label in extra says the same as assessment=true. It is attached before the bug label,
	// so that no list of bugs shows the bug as confirmed meanwhile, and once: a second label that differs
	// only in spelling would stay when somebody confirms the bug and removes the first.
	if assessment || board.HasLabel(extra, rules.Assessment) {
		own = []string{rules.Assessment, rules.Bug}
		extra = slices.DeleteFunc(slices.Clone(extra), func(title string) bool { return board.HasLabel(own[:1], title) })
	}
	labels, err := s.Labels(ctx, projectID, append(own, extra...))
	if err != nil {
		return nil, err
	}
	onBoard, err := s.IsBoard(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, one := range labels {
		known := one.ID != 0 || onBoard && len(rules.Allowed) > 0
		if !known && !board.HasLabel(own, one.Title) {
			return nil, board.Fail(board.NotFound, "no label %q, and a bug report makes no new ones. Leave it out, or add it afterwards", one.Title)
		}
	}
	return labels, nil
}

var resolutionKinds = []string{"fixed", "wontfix", "duplicate", "notabug", "obsolete"}

type resolveBugArgs struct {
	TaskID         args.Ref  `json:"task_id" arg:"required"`
	Resolution     string    `json:"resolution" arg:"required"`
	ResolutionKind string    `json:"resolution_kind"`
	DuplicateOf    *args.Ref `json:"duplicate_of"`
	Reopen         args.Bool `json:"reopen"`
	PR             *string   `json:"pr"`
}

type resolveBugResult struct {
	ResolutionKind string     `json:"resolution_kind"`
	CommentID      int64      `json:"comment_id"`
	Relations      []relation `json:"relations"`
	PR             stated     `json:"pr"`
	Note           string     `json:"note,omitempty"`
	Task           taskRow    `json:"task"`
}

var resolveBug = tool[resolveBugArgs, resolveBugResult]{
	name:        "vikunja_resolve_bug",
	description: `Close a bug with a reason, or reopen it with reopen=true. resolution_kind is fixed, wontfix, duplicate (with duplicate_of), notabug or obsolete.`,
	effect:      replaces,
	defaults:    resolveBugArgs{ResolutionKind: "fixed"},
	run:         runResolveBug,
}

func runResolveBug(ctx context.Context, s *board.Session, in resolveBugArgs) (resolveBugResult, error) {
	var none resolveBugResult
	in.DuplicateOf = given(in.DuplicateOf)
	reason, kind := strings.TrimSpace(in.Resolution), strings.ToLower(strings.TrimSpace(in.ResolutionKind))
	switch {
	case reason == "" && !bool(in.Reopen) && s.Policy.Closing.RequireEvidence:
		return none, board.Fail(board.Refused, "CLOSING_EVIDENCE_REQUIRED: resolution must not be blank because closing.require_evidence is enabled")
	case reason == "":
		return none, errors.New("resolution must not be blank: say what was done, or why nothing is done")
	case !slices.Contains(resolutionKinds, kind):
		return none, fmt.Errorf("unknown resolution_kind %q: use one of %s", in.ResolutionKind, strings.Join(resolutionKinds, ", "))
	case kind == "duplicate" && in.DuplicateOf == nil:
		return none, errors.New("resolution_kind=duplicate needs duplicate_of, the bug that stays")
	}
	comment, space, inline := fmt.Sprintf("Resolved (%s):", kind), " ", true
	if in.Reopen {
		comment = "Reopened:"
	}
	if strings.Contains(reason, "\n") { // A list or a code block needs its own lines.
		space, inline = "\n\n", false
	}
	comment += space + reason
	result := resolveBugResult{ResolutionKind: kind}
	if in.Reopen {
		result.ResolutionKind = ""
	}
	var pr string
	if in.PR != nil {
		var err error
		if pr, err = pullRequest(*in.PR, s.Policy.PullRequests.Repositories); err != nil {
			return none, err
		}
		result.PR = stated(pr)
	}
	current, leave, err := s.TaskInTurn(ctx, in.TaskID)
	if err != nil {
		return none, err
	}
	defer leave()
	result.Relations, err = relationsTo(ctx, s, others{"duplicateof", list1(in.DuplicateOf)})
	if err != nil {
		return none, err
	}
	for i := range result.Relations {
		if result.Relations[i].OtherTaskID == current.ID {
			return none, board.Fail(board.Refused, "%s cannot be a duplicate of itself", current.Identifier)
		}
		result.Relations[i].TaskID = current.ID
	}
	var reviewLane *board.Lane
	if !in.Reopen {
		if review := s.Policy.Closing.ReviewLane; review != "" && current.Done {
			return none, board.Fail(board.Refused, "CLOSING_ALREADY_DONE: %s is already done; moving it to closing.review_lane %q would reopen it. Pass reopen=true to reopen it",
				current.Identifier, review)
		}
		if kind == "fixed" {
			if err := checkChecklist(s, current, "Tick them with vikunja_check_item first"); err != nil {
				return none, err
			}
		}
		if err := checkSubtasks(ctx, s, current, "Finish or unlink them first"); err != nil {
			return none, err
		}
		if reviewLane, err = reviewLaneFor(ctx, s, current.ProjectID); err != nil {
			return none, err
		}
	}
	// The relation comes first: a call that fails here can be repeated, and a comment is written once.
	var made []string
	for _, one := range result.Relations {
		if slices.ContainsFunc(current.Related[one.Kind], func(other vikunja.Task) bool { return other.ID == one.OtherTaskID }) {
			continue
		}
		if err := relate(ctx, s, one); err != nil {
			return none, err
		}
		made = append(made, fmt.Sprintf("%s %d", one.Kind, one.OtherTaskID))
	}
	result.CommentID, result.Task, result.Note, err = setDoneOrReview(ctx, s, current, !bool(in.Reopen), reviewLane, commentWithPRHTML(comment, pr, inline), made...)
	return result, err
}
