package tools

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"html"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const maxWorker = 80

// fitsWorker reports whether a claim can name this worker, also a claim that somebody else wrote: a new
// claim repeats the name, and has to be read back.
func fitsWorker(worker string) bool {
	return utf8.RuneCountInString(worker) <= maxWorker && !strings.ContainsFunc(worker, unicode.IsControl)
}

func assigneeSuffix(assignees []vikunja.User) string {
	ids := sortedIDs(assignees)
	if len(ids) == 0 {
		return ""
	}
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = strconv.FormatInt(id, 10)
	}
	return ". Assignees: " + strings.Join(names, ", ")
}

func claimHTML(worker, ref string, old, own *claim, takeOver bool, assignees []vikunja.User) string {
	body := fmt.Sprintf("<h3>Claim</h3><p>%s takes this task. Reference: %s</p>", html.EscapeString(worker), ref)
	switch {
	case own != nil:
		body += "<p>It continues the claim with the reference " + own.ref + "</p>"
	case takeOver && old != nil:
		body += fmt.Sprintf("<p>It takes over from %s. Reference: %s%s</p>", html.EscapeString(old.worker), old.ref, assigneeSuffix(assignees))
	case takeOver:
		body += "<p>It takes over a task that nobody had claimed" + assigneeSuffix(assignees) + "</p>"
	case old != nil:
		body += fmt.Sprintf("<p>It replaces a claim that %s left over. Reference: %s</p>", html.EscapeString(old.worker), old.ref)
	}
	return body
}

// endHTML says how a claim ended: it "ends", or it "gives up" and the claim that it replaced counts again.
func endHTML(how, ref string) string {
	return "<h3>Release</h3><p>This " + how + " the claim with the reference " + ref + "</p>"
}

// readClaims reads a task together with all of its comments. Fewer than all are an error.
func readClaims(ctx context.Context, s *board.Session, id int64) (vikunja.Task, claims, error) {
	task, unread, err := readWithComments(ctx, s, args.Ref(strconv.FormatInt(id, 10)))
	if err != nil {
		return task, claims{}, err
	}
	rows := task.Comments
	if unread != nil || task.CommentCount == nil || len(rows) < *task.CommentCount {
		rows, err = allComments(ctx, s, id)
	}
	return task, foldClaims(rows), err
}

// allComments reads every comment. A comment that is written during a read can make the total and the
// rows of a page differ, and agents that claim one task write just then. So an incomplete read is repeated.
func allComments(ctx context.Context, s *board.Session, id int64) (rows []vikunja.Comment, err error) {
	for try := 1; ; try++ {
		var retry bool
		if rows, retry, err = fromBothEnds(ctx, s, id); err == nil || !retry || codeOf(err) != string(vikunja.Incomplete) || try == 5 {
			return rows, err
		}
		select {
		case <-ctx.Done():
			return rows, err
		case <-time.After(time.Duration(try) * 100 * time.Millisecond):
		}
	}
}

type commentRead struct {
	rows      []vikunja.Comment
	total     int
	fromTotal int
	toTotal   int
	changed   bool
	churn     bool
	tooMany   bool
	partial   bool
	retry     bool
}

// readCommentsForList collects every comment for vikunja_list_comments, retrying while the count
// changes during the read. It returns the read result without turning a persistent short read or
// churn into an error so the caller can mark the response partial.
func readCommentsForList(ctx context.Context, s *board.Session, id int64) (commentRead, error) {
	for try := 1; ; try++ {
		got, err := collectComments(ctx, s, id)
		retryErr := err != nil && got.retry && codeOf(err) == string(vikunja.Incomplete)
		retryPartial := err == nil && got.partial && got.retry
		if (!retryErr && !retryPartial) || try == 5 {
			return got, err
		}
		select {
		case <-ctx.Done():
			if err != nil {
				return got, err
			}
			return commentRead{}, &vikunja.Error{Kind: vikunja.Timeout, Message: "the call ended while reading comments"}
		case <-time.After(time.Duration(try) * 100 * time.Millisecond):
		}
	}
}

// fromBothEnds reads the comments from both ends when one is not enough: Vikunja sorts them by the second
// only, and PostgreSQL can reorder ties differently across pages, so a page can repeat one comment and miss
// another. When ascending and descending 50-row passes still fall short, staggered smaller page sizes shift
// the page boundaries to pick up rows missed at tie boundaries, up to 2*vikunja.MaxRows comments.
// Any total change within a pass, across passes, or at the final count returns retry=true so the caller
// starts over with a fresh map. It reports retry=false when retrying the same pass cannot help (above
// 2*MaxRows or still short after all staggered passes with an unchanged total).
func fromBothEnds(ctx context.Context, s *board.Session, id int64) ([]vikunja.Comment, bool, error) {
	got, err := collectComments(ctx, s, id)
	if err != nil {
		return nil, got.retry, err
	}
	switch {
	case got.changed:
		if got.fromTotal == got.toTotal {
			return nil, got.retry, &vikunja.Error{Kind: vikunja.Incomplete, Message: "comment count changed while reading, " +
				"so it is not known who has the task"}
		}
		return nil, got.retry, &vikunja.Error{Kind: vikunja.Incomplete, Message: fmt.Sprintf("comment count changed from %d to %d while reading, "+
			"so it is not known who has the task", got.fromTotal, got.toTotal)}
	case got.tooMany, got.partial && !got.churn:
		return nil, false, &vikunja.Error{Kind: vikunja.Incomplete, Message: fmt.Sprintf("only %d of the %d comments could be read, "+
			"so it is not known who has the task", len(got.rows), got.total)}
	case got.churn:
		return nil, true, &vikunja.Error{Kind: vikunja.Incomplete, Message: fmt.Sprintf("read %d comments while %d exist (comments changed meanwhile), "+
			"so it is not known who has the task", len(got.rows), got.total)}
	default:
		return got.rows, false, nil
	}
}

func collectComments(ctx context.Context, s *board.Session, id int64) (commentRead, error) {
	route := vikunja.ListComments.With(id)
	rows, total, changed, whole, err := vikunja.ReadMostOf[vikunja.Comment](ctx, s.Call, route, nil, vikunja.PerPage)
	if err != nil {
		return commentRead{retry: true}, err
	}
	if changed {
		return commentRead{changed: true, partial: true, retry: true}, nil
	}
	if whole {
		return commentRead{rows: rows, total: total}, nil
	}
	if total > 2*vikunja.MaxRows {
		return commentRead{rows: rows, total: total, tooMany: true, partial: true}, nil
	}
	seen := map[int64]vikunja.Comment{}
	add := func(list []vikunja.Comment) {
		for _, one := range list {
			seen[one.ID] = one
		}
	}
	add(rows)
	newest, descTotal, changed, _, err := vikunja.ReadMostOf[vikunja.Comment](ctx, s.Call, route, url.Values{"order_by": {"desc"}}, vikunja.PerPage)
	if err != nil {
		return commentRead{retry: true}, err
	}
	if changed || descTotal != total {
		return commentRead{total: descTotal, fromTotal: total, toTotal: descTotal, changed: true, partial: true, retry: true}, nil
	}
	add(newest)
	if len(seen) < total {
		tried := map[int]bool{vikunja.PerPage: true}
		for _, size := range []int{min(vikunja.PerPage-1, max(1, (total+3)/4)), 37, 29} {
			if size <= 0 || size >= vikunja.PerPage || tried[size] {
				continue
			}
			tried[size] = true
			for _, query := range []url.Values{nil, {"order_by": {"desc"}}} {
				extra, passTotal, changed, _, err := vikunja.ReadMostOf[vikunja.Comment](ctx, s.Call, route, query, size)
				if err != nil {
					return commentRead{retry: true}, err
				}
				if changed || passTotal != total {
					return commentRead{total: passTotal, fromTotal: total, toTotal: passTotal, changed: true, partial: true, retry: true}, nil
				}
				add(extra)
				if len(seen) >= total {
					break
				}
			}
			if len(seen) >= total {
				break
			}
		}
	}
	after, err := vikunja.ReadPage[vikunja.Comment](ctx, s.Call, route, nil, 1, 1)
	if err != nil {
		return commentRead{retry: true}, err
	}
	if total != after.Total {
		return commentRead{total: after.Total, fromTotal: total, toTotal: after.Total, changed: true, partial: true, retry: true}, nil
	}
	if len(seen) < after.Total {
		return commentRead{rows: slices.Collect(maps.Values(seen)), total: after.Total, partial: true}, nil
	}
	if len(seen) > after.Total {
		return commentRead{rows: slices.Collect(maps.Values(seen)), total: after.Total, churn: true, partial: true, retry: true}, nil
	}
	return commentRead{rows: slices.Collect(maps.Values(seen)), total: after.Total}, nil
}

type claimTaskArgs struct {
	TaskID   args.Ref  `json:"task_id" arg:"required"`
	Worker   *string   `json:"worker"`
	ClaimID  *string   `json:"claim_id"`
	Release  args.Bool `json:"release"`
	TakeOver args.Bool `json:"take_over"`
}

type claimTaskResult struct {
	ClaimID  string      `json:"claim_id"`
	Claim    *shownClaim `json:"claim"`
	Replaced *shownClaim `json:"replaced,omitempty"`
	Released bool        `json:"released,omitzero"`
	Note     string      `json:"note,omitempty"`
	Task     taskRow     `json:"task"`
}

var claimTask = tool[claimTaskArgs, claimTaskResult]{
	name: "vikunja_claim_task",
	description: `Take a task before you work on it, or learn who has it: assigns it and moves it to the lane for work in progress. ` +
		`worker names you in one short line. Keep claim_id: pass it to repeat the call, or with release=true to give the task back. ` +
		`take_over=true takes a task that somebody left quiet: a refusal says when that is possible.`,
	effect: replaces,
	run:    runClaimTask,
}

func runClaimTask(ctx context.Context, s *board.Session, in claimTaskArgs) (claimTaskResult, error) {
	var none claimTaskResult
	worker, ref := strings.TrimSpace(text(in.Worker)), strings.ToLower(strings.TrimSpace(text(in.ClaimID)))
	switch {
	case bool(in.Release && in.TakeOver):
		return none, errors.New("release and take_over exclude each other")
	case ref == "" && bool(in.Release):
		return none, errors.New("release needs claim_id, which the claim returned")
	case ref != "":
	case worker == "":
		return none, errors.New("worker is required for a new claim: name yourself in one short line, so that others see who has the task")
	case !fitsWorker(worker):
		return none, fmt.Errorf("worker must be one line with at most %d characters", maxWorker)
	}
	current, leave, err := s.TaskInTurn(ctx, in.TaskID)
	if err != nil {
		return none, err
	}
	defer leave()
	c := claiming{Session: s, takeOver: bool(in.TakeOver)}
	if err := s.Get(ctx, vikunja.ReadUser, nil, &c.me); err != nil {
		return none, err
	}
	if c.me.ID == 0 {
		return none, &vikunja.Error{Kind: vikunja.Unreadable, Message: "Vikunja does not say which account this is"}
	}
	if !in.Release { // Before the comments, so that a wrong lane costs no more.
		if c.lane, err = workLane(ctx, s, current.ProjectID); err != nil {
			return none, err
		}
	}
	current, known, err := readClaims(ctx, s, current.ID)
	if err != nil {
		return none, err
	}
	if ref == "" {
		return c.take(ctx, current, known, nil, worker)
	}
	mine := known.byRef[ref]
	if mine != nil {
		mine = mine.first.now
		c.id, c.ref = mine.first.ref, mine.ref
	}
	if in.Release && mine != nil && mine.ended == "" && mine.account().ID == c.me.ID {
		// Before the first write, and also for a task that shows no lane: with filters that proves nothing.
		if _, err := c.TaskLanes(ctx, current.ProjectID); err != nil && codeOf(err) != board.NotFound {
			return none, err
		}
	}
	switch {
	case mine == nil:
		return none, board.Fail(board.NotFound, "%s has no claim with this claim_id. To claim it, leave claim_id out", current.Identifier)
	case mine.account().ID != c.me.ID:
		return none, board.Fail(board.Refused, "the account %s made this claim, and this call writes as %s", mine.account().Username, c.me.Username)
	case bool(in.Release) && (mine.ended == claimReleased || mine.ended == claimGivenUp):
	case mine.ended != "":
		err := board.Fail(board.Conflict, "this claim of %s does not hold: it was %s", current.Identifier, mine.ended)
		if known.holder == nil {
			err = fmt.Errorf("%w. To claim it again, leave claim_id out", err)
		}
		return none, heldBy(known.holder, err)
	case mine == mine.first && mine.first.takesOver && mine.first.early(c.Policy.Claims.QuietAfter):
		// The call that wrote it stopped before it could see this and give it up.
		return none, c.giveUp(ctx, current, meanwhile(current))
	case bool(in.Release):
		if current, err = c.release(ctx, current); err != nil {
			return none, err
		}
	default:
		return c.resume(ctx, current, known, mine)
	}
	return claimTaskResult{ClaimID: c.id, Claim: mine.show(), Released: true, Note: c.leftNote(current), Task: confirm(s, current)}, nil
}

// leftNote says what a release left behind: others who are assigned. In the lane for work in progress a
// person can have taken the task over, or a release stopped halfway; the two look the same, so it stays
// there. Elsewhere they keep anybody else from claiming it, as after a takeover that was released halfway.
func (c *claiming) leftNote(task vikunja.Task) string {
	if task.Done || has(task, c.me.ID) || len(task.Assignees) == 0 {
		return ""
	}
	names := strings.Join(board.Usernames(task.Assignees), ", ")
	if lane := laneTitle(task); c.InProgress(lane) {
		return fmt.Sprintf("Only others are assigned (%s), so the task stays in the lane %s. If nobody works on it, "+
			"move it with vikunja_move_task.", names, lane)
	}
	return fmt.Sprintf("Still assigned: %s, so no other account can claim the task. If nobody works on it, "+
		"take them off with vikunja_assign.", names)
}

// workLane is the lane for work in progress, or nothing for a project without a kanban view.
func workLane(ctx context.Context, s *board.Session, projectID int64) (*board.Lane, error) {
	if _, err := s.Kanban(ctx, projectID); err != nil {
		if codeOf(err) == board.NotFound {
			err = nil
		}
		return nil, err
	}
	lane, err := s.PolicyLane(ctx, projectID, s.Policy.Lanes.InProgress)
	switch {
	case err != nil:
	case lane.Closes:
		err = board.Fail(board.Misconfigured, "the lane %q closes its tasks", lane.Title)
	case s.LanePriority(lane) != 0: // A claim changes no priority, and the rules for such a lane are not for claims.
		err = board.Fail(board.Misconfigured, "the lane %q is the lane of a severity", lane.Title)
	}
	if err != nil {
		return nil, fmt.Errorf("a claim needs the lane of lanes.in_progress: %w", err)
	}
	return &lane, nil
}

// heldBy adds to an error who has the task, if somebody does.
func heldBy(holder *claim, err error) error {
	if holder == nil {
		return &partialError{err, nil}
	}
	return &partialError{err, map[string]any{"held_by": holder.show()}}
}

// claiming is one call that changes a claim. The caller has the turn of the task.
type claiming struct {
	*board.Session
	me     vikunja.User
	lane   *board.Lane // For work in progress. Nil without a kanban view.
	back   int64       // The lane that this call took the task from.
	id     string      // The claim_id.
	ref    string      // Of the comment of the claim that this call writes or releases.
	repeat bool
	// takeOver says that the caller asked for a takeover, and once take has checked it, that this is one.
	takeOver     bool
	fromTakeOver bool    // Whether this call repeats a takeover claim, with or without take_over=true.
	from         *claim  // The claim that this call takes over. Its account leaves the task.
	takenFrom    *claim  // Earlier claim replaced by a repeated takeover, even when take_over=true is omitted.
	assigned     []int64 // Original assignees recorded by a takeover.
	made         []string
	advice       string // What to do after a failure in the middle, when it is not to repeat the call.
}

// stopped is an error of a step, with what the call has done and how to go on.
func (c *claiming) stopped(task vikunja.Task, step string, err error) error {
	if err == nil || len(c.made) == 0 {
		return err
	}
	advice := cmp.Or(c.advice, "A call with this claim_id does what is missing, and with release=true it gives the task back")
	failed := partial(task, step, fmt.Errorf("%s was changed (%s), but the step %q failed: %w. %s",
		task.Identifier, strings.Join(c.made, ", "), step, err, advice))
	failed.fields["claim_id"] = c.id
	return failed
}

// obstacle says why this account cannot take a task that is in a lane.
func (c *claiming) obstacle(ctx context.Context, task vikunja.Task, lane string) error {
	if task.Done {
		return board.Fail(board.Refused, "%s is done", task.Identifier)
	}
	pinned, err := c.Pinned(ctx)
	if err != nil {
		return err
	}
	if why := notReady(c.Session, task, lane, "", pinned); why != nil {
		reason := why.Reason
		switch {
		case reason != "":
		case len(why.BlockedBy) > 0:
			reason = "open tasks block it: " + strings.Join(why.BlockedBy, ", ")
		case c.InProgress(lane):
			reason = fmt.Sprintf("it is in the lane %s, so somebody, such as a person without a claim, can be working on it", lane)
		default:
			reason = fmt.Sprintf("it is in the lane %s, which lanes.blocking names", lane)
		}
		return board.Fail(board.Refused, "%s is not ready: %s", task.Identifier, reason)
	}
	if !c.takeOver && len(task.Assignees) > 0 && !has(task, c.me.ID) {
		return board.Fail(board.Conflict, "%s is assigned to %s", task.Identifier, strings.Join(board.Usernames(task.Assignees), ", "))
	}
	if c.repeat && c.fromTakeOver {
		return c.takeoverRetryError(task)
	}
	return nil
}

// withoutID returns ids with drop removed, preserving order and without mutating ids.
func withoutID(ids []int64, drop int64) []int64 {
	var out []int64
	for _, id := range ids {
		if id != drop {
			out = append(out, id)
		}
	}
	return out
}

// validTakeoverAssignees reports whether task.Assignees matches one of the allowed takeover states:
// the initial recorded ids, those ids plus this account, or for a claimed takeover once this account
// is assigned, those ids with the earlier claim's account removed plus this account.
func (c *claiming) validTakeoverAssignees(task vikunja.Task) bool {
	current := sortedIDs(task.Assignees)
	if slices.Equal(current, c.assigned) {
		return true
	}
	if !has(task, c.me.ID) {
		return false
	}
	withoutMe := withoutID(current, c.me.ID)
	if slices.Equal(withoutMe, c.assigned) {
		return true
	}
	if c.takenFrom != nil {
		return slices.Equal(withoutMe, withoutID(withoutID(c.assigned, c.takenFrom.account().ID), c.me.ID))
	}
	return false
}

// takeoverRetryError says why repeating a stopped takeover cannot go on: the task must still be
// in lanes.in_progress (when the board has one) and everyone assigned must match one of the three
// allowed takeover states checked by validTakeoverAssignees.
func (c *claiming) takeoverRetryError(task vikunja.Task) error {
	if c.lane != nil && !c.InProgress(laneTitle(task)) {
		if lane := laneTitle(task); lane != "" {
			return board.Fail(board.Conflict, "%s is in the lane %s, not %s", task.Identifier, lane, c.lane.Title)
		}
		return board.Fail(board.Conflict, "%s is not in the lane %s", task.Identifier, c.lane.Title)
	}
	if !c.validTakeoverAssignees(task) {
		if len(task.Assignees) > 0 {
			return board.Fail(board.Conflict, "%s is assigned to %s, which changed since the takeover began",
				task.Identifier, strings.Join(board.Usernames(task.Assignees), ", "))
		}
		return board.Fail(board.Conflict, "nobody is assigned to %s, which changed since the takeover began", task.Identifier)
	}
	return nil
}

// laneToCheck is the lane that can keep this call from the task. Who repeats a claim is the one who can
// be working in the lane for work in progress, and a takeover is about just that lane.
func (c *claiming) laneToCheck(task vikunja.Task) string {
	if lane := laneTitle(task); !c.repeat && !c.takeOver || !c.InProgress(lane) {
		return lane
	}
	return ""
}

// mayTake says why this call cannot take a task. Work in progress of somebody else takes a request to
// take it over and a task that is quiet: nothing has happened to it for a time.
func (c *claiming) mayTake(ctx context.Context, task vikunja.Task, known claims) error {
	holder, asked, lane := known.holder, c.takeOver, laneTitle(task)
	held := !c.repeat && holder != nil && holder.inForce(c.Session, task)
	if !c.repeat {
		c.takeOver = held || c.InProgress(lane)
	}
	other := c.obstacle(ctx, task, c.laneToCheck(task)) // Than that somebody else can be working on it.
	if c.repeat || !c.takeOver {
		return other
	}
	waiting := board.HasLabel(board.Titles(task.Labels), c.Policy.Labels.Waiting)
	last, parseErr := time.Parse(time.RFC3339, task.Updated)
	knownUpdated := parseErr == nil && last.Year() > 1
	if knownUpdated && known.newest.After(last) {
		last = known.newest
	}
	quiet := !waiting && knownUpdated && c.Now().Sub(last) >= c.Policy.Claims.QuietAfter
	if asked && (quiet || other != nil) {
		if other != nil {
			if held {
				return heldBy(holder, other)
			}
			return other
		}
		c.from = holder
		return nil
	}
	var err error
	if c.takeOver = false; held {
		err = board.Fail(board.Conflict, "%s has %s since %s, with the account %s. If that is you, pass the claim_id of the claim",
			holder.worker, task.Identifier, holder.comment.Created, holder.account().Username)
	} else {
		err = c.obstacle(ctx, task, lane)
	}
	switch {
	case other != nil: // Then no takeover would help.
	case asked && !knownUpdated:
		err = fmt.Errorf("%w. It cannot be taken over yet: Vikunja did not state when the task was last changed", err)
	case asked:
		err = fmt.Errorf("%w. It cannot be taken over yet: that takes %s without a change or a comment, and the last was at %s",
			err, c.Policy.Claims.QuietAfter, last.Format(time.RFC3339))
	case quiet:
		err = fmt.Errorf("%w. Nothing has happened to it since %s, so the same call with take_over=true can take it over",
			err, last.Format(time.RFC3339))
	}
	if held {
		err = heldBy(holder, err)
	}
	return err
}

// take makes a new claim. own is the claim that this call repeats, if it does.
func (c *claiming) take(ctx context.Context, before vikunja.Task, known claims, own *claim, worker string) (claimTaskResult, error) {
	var none claimTaskResult
	c.repeat = own != nil
	if err := c.mayTake(ctx, before, known); err != nil {
		return none, err
	}
	if c.takeOver {
		c.advice = "A call with this claim_id and take_over=true does what is missing. One with this claim_id and " +
			"release=true ends the claim, and leaves others who are assigned on the task"
	}
	if c.takeOver && !c.repeat {
		for _, one := range before.Assignees {
			if one.ID <= 0 {
				return none, &vikunja.Error{Kind: vikunja.Unreadable, Message: "Vikunja does not state the id of an assignee"}
			}
		}
	}
	c.ref = strings.ToLower(rand.Text()[:12]) // Known before the write, so that a lost answer does not lose it.
	if !c.repeat {
		c.id = c.ref
	}
	if _, err := c.RecordCommentHTML(ctx, before.ID, claimHTML(worker, c.ref, known.holder, own, c.takeOver, before.Assignees)); err != nil {
		if step, _ := c.Outcome(); step == vikunja.MaybeMade {
			err = &partialError{fmt.Errorf("%w. If the claim was made, the same call with this claim_id goes on with it", err),
				map[string]any{"claim_id": c.id}}
		}
		return none, err
	}
	c.made = append(c.made, "claim")
	c.Step()
	current, known, err := readClaims(ctx, c.Session, before.ID)
	mine := known.byRef[c.ref]
	if err == nil && mine == nil {
		err = &vikunja.Error{Kind: vikunja.Incomplete, Message: "the comments do not show the new claim"}
	}
	if err != nil {
		return none, c.stopped(before, "read", err)
	}
	if mine.ended != "" {
		return none, c.lose(ctx, current, known.holder)
	}
	// The task came with the comments, so this also sees what changed since the first read.
	err = c.obstacle(ctx, current, c.laneToCheck(current))
	if err == nil && c.takeOver && !c.repeat && (mine.early(c.Policy.Claims.QuietAfter) || edited(before, current)) {
		err = meanwhile(current)
	}
	if err == nil {
		current, err = c.finish(ctx, current, before.Assignees)
	}
	if err == nil {
		err = c.obstacle(ctx, current, "") // Without the lane, which is the one for work in progress now.
	}
	if err == nil && c.earlierOn(current) { // Last, so that a takeover that is given up leaves the earlier claim whole.
		current, err = c.takeOff(ctx, current)
	}
	if _, unknown := err.(*partialError); err != nil && !unknown {
		return none, c.giveUp(ctx, current, err)
	}
	if err != nil {
		return none, err
	}
	return c.result(current, mine), nil
}

func meanwhile(task vikunja.Task) error {
	return board.Fail(board.Conflict, "somebody wrote a comment on %s or changed it meanwhile", task.Identifier)
}

// bucketID is the lane id of a task read alone, or 0 when none is known.
func bucketID(task vikunja.Task) int64 {
	if len(task.Buckets) == 0 {
		return 0
	}
	return task.Buckets[0].ID
}

// sortedIDs reduces rows to their sorted ids, so database order or embedded profile details do not
// look like an edit of the task.
func sortedIDs[T interface{ RowID() int64 }](rows []T) []int64 {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]int64, len(rows))
	for i, one := range rows {
		ids[i] = one.RowID()
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// reminderSet canonicalizes reminders into sorted JSON strings, so null vs empty, key order,
// whitespace, or tie ordering in PostgreSQL do not look like an edit of the task.
func reminderSet(rows []jsontext.Value) []string {
	if len(rows) == 0 {
		return nil
	}
	out := make([]string, len(rows))
	for i, one := range rows {
		cloned := one.Clone()
		_ = cloned.Canonicalize(jsontext.CanonicalizeRawInts(false))
		out[i] = string(cloned)
	}
	slices.Sort(out)
	return out
}

// relatedIDs reduces related tasks to their relation kinds and ids, so changes on other tasks do not look
// like an edit of this one.
func relatedIDs(related map[string][]vikunja.Task) map[string][]int64 {
	if len(related) == 0 {
		return nil
	}
	var out map[string][]int64
	for kind, tasks := range related {
		if len(tasks) == 0 {
			continue
		}
		if out == nil {
			out = make(map[string][]int64, len(related))
		}
		out[kind] = sortedIDs(tasks)
	}
	return out
}

// edited reports whether the task itself differs between two reads. A new comment changes `updated` too,
// so that says nothing.
func edited(before, after vikunja.Task) bool {
	if bucketID(before) != bucketID(after) {
		return true
	}
	if !maps.EqualFunc(relatedIDs(before.Related), relatedIDs(after.Related), slices.Equal) {
		return true
	}
	if !slices.Equal(sortedIDs(before.Attachments), sortedIDs(after.Attachments)) ||
		!slices.Equal(sortedIDs(before.Assignees), sortedIDs(after.Assignees)) ||
		!slices.Equal(sortedIDs(before.Labels), sortedIDs(after.Labels)) ||
		!slices.Equal(reminderSet(before.Reminders), reminderSet(after.Reminders)) {
		return true
	}
	for _, task := range []*vikunja.Task{&before, &after} {
		task.Updated, task.Comments, task.CommentCount, task.Buckets, task.Related, task.Attachments, task.Assignees, task.Labels, task.Reminders = "", nil, nil, nil, nil, nil, nil, nil, nil
	}
	return !reflect.DeepEqual(before, after)
}

// earlierOn reports whether the account of the claim that this call takes over is still on the task.
func (c *claiming) earlierOn(task vikunja.Task) bool {
	return c.from != nil && c.from.account().ID != c.me.ID && has(task, c.from.account().ID)
}

func (c *claiming) takeOff(ctx context.Context, task vikunja.Task) (vikunja.Task, error) {
	earlier := c.from.account()
	c.Step()
	if err := c.Write(ctx, vikunja.RemoveAssignee.With(task.ID, earlier.ID), nil, nil); err != nil {
		return task, c.denied(task, "earlier assignee", err)
	}
	task.Assignees = slices.DeleteFunc(slices.Clone(task.Assignees), func(one vikunja.User) bool { return one.ID == earlier.ID })
	return task, nil
}

// giveUp ends a new claim that does not stand, and undoes what the call changed.
func (c *claiming) giveUp(ctx context.Context, task vikunja.Task, why error) error {
	if len(c.made) == 0 {
		c.advice = "The claim is still there. To end it, call again with this claim_id and release=true"
	} else {
		c.advice = "The claim is still there. To end it, call again with this claim_id and release=true. That also moves " +
			"the task out of the lane for work in progress and takes the account off, so read the task first"
	}
	err := c.undo(ctx, task)
	if err == nil {
		c.Step()
		_, err = c.RecordCommentHTML(ctx, task.ID, endHTML("gives up", c.ref))
		if step, _ := c.Outcome(); err != nil && step == vikunja.MaybeMade {
			c.advice = "The claim may or may not have ended: call again with this claim_id and release=true, which ends " +
				"what is left of it"
		}
		if err != nil && len(c.made) == 0 {
			failed := partial(task, "release", fmt.Errorf("the step \"release\" failed: %w. %s", err, c.advice))
			failed.fields["claim_id"] = c.id
			err = failed
		} else {
			err = c.stopped(task, "release", err)
		}
	}
	if err != nil {
		return undoFailed(why, err)
	}
	c.Step()
	if c.repeat {
		return &partialError{fmt.Errorf("the repeat did not go through: %w. Your earlier claim still holds: repeat this call, "+
			"or give the task back with its claim_id and release=true", why), map[string]any{"claim_id": c.id}}
	}
	return &partialError{fmt.Errorf("the claim was given up again: %w", why), nil}
}

// undoFailed puts the reason why a call undid its changes before the error of doing so.
func undoFailed(why, err error) error {
	if failed, ok := errors.AsType[*partialError](err); ok {
		failed.cause = fmt.Errorf("the claim does not stand: %w. Undoing it failed too: %w", why, failed.cause)
	}
	return err
}

// lose ends a claim that came second. It changes nothing else.
func (c *claiming) lose(ctx context.Context, task vikunja.Task, winner *claim) error {
	name, left := "another claim, which has ended since", "This claim was given up"
	if winner != nil {
		name = fmt.Sprintf("%s, with the account %s", winner.worker, winner.account().Username)
	}
	if _, err := c.RecordCommentHTML(ctx, task.ID, endHTML("gives up", c.ref)); err != nil { // It does not hold without it either.
		left = fmt.Sprintf("This claim does not hold, but its release could not be written: %v", err)
		if step, _ := c.Outcome(); step == vikunja.MaybeMade {
			left = fmt.Sprintf("This claim does not hold. Its release may or may not be written: %v", err)
		}
	}
	c.Step()
	if c.repeat && winner != nil && winner.first.ref == c.id {
		return &partialError{board.Fail(board.Conflict, "another repeat of this claim of %s came first. The claim holds: "+
			"read the task, or repeat the call", task.Identifier), map[string]any{"claim_id": c.id}}
	}
	return heldBy(winner, board.Fail(board.Conflict, "%s was claimed first by %s. %s", task.Identifier, name, left))
}

// resume repeats a claim that holds. When the task has to change for it, that takes a new claim: somebody
// else can be replacing this one, and the order of the comments says which of the two was first.
func (c *claiming) resume(ctx context.Context, current vikunja.Task, known claims, mine *claim) (claimTaskResult, error) {
	lane := laneTitle(current)
	if mine.first.takesOver {
		c.fromTakeOver, c.takenFrom, c.assigned = true, mine.first.over, mine.first.assigned
	}
	// Only on request: a person can have given the task back to the earlier account.
	if c.takeOver = c.takeOver && mine.first.takesOver; c.takeOver {
		c.from = mine.first.over
	}
	if current.Done {
		return claimTaskResult{}, board.Fail(board.Refused, "%s is done", current.Identifier)
	}
	if mine.first.takesOver {
		if err := c.takeoverRetryError(current); err != nil {
			return claimTaskResult{}, err
		}
	} else if c.NotReady(lane) && !c.InProgress(lane) {
		result := c.result(current, mine)
		result.Note = fmt.Sprintf("The task has moved on to the lane %s, so nothing was changed.", lane)
		return result, nil
	}
	if has(current, c.me.ID) && !c.earlierOn(current) && (c.lane == nil || c.InProgress(lane)) {
		return c.result(current, mine), nil
	}
	return c.take(ctx, current, known, mine, mine.worker)
}

// finish assigns the account and moves the task, unless that is done, and reads what is there then. An
// error that is no partialError means that the claim cannot stand: Vikunja refused a step, or somebody
// else changed the task meanwhile. before has the people who were on it.
func (c *claiming) finish(ctx context.Context, task vikunja.Task, before []vikunja.User) (vikunja.Task, error) {
	assign, move := !has(task, c.me.ID), c.lane != nil && !c.InProgress(laneTitle(task))
	if !assign && !move {
		return task, nil
	}
	if assign {
		c.Step()
		err := c.Write(ctx, vikunja.AddAssignee.With(task.ID), map[string]int64{"user_id": c.me.ID}, nil)
		if refused, ok := errors.AsType[*vikunja.Error](err); ok && refused.Number == alreadyAssigned {
			c.Settled()
		} else if err != nil {
			return task, c.denied(task, "assignee", err)
		} else {
			c.made = append(c.made, "assignee")
		}
		task.Assignees = append(slices.Clone(task.Assignees), c.me)
	}
	if move {
		if len(task.Buckets) > 0 {
			c.back = task.Buckets[0].ID
		}
		c.Step()
		if err := c.Move(ctx, task.ID, *c.lane); err != nil {
			return task, c.denied(task, "lane", err)
		}
		c.made = append(c.made, "lane")
	}
	c.Step()
	after, known, err := readClaims(ctx, c.Session, task.ID)
	if err != nil {
		return task, c.stopped(task, "read", err)
	}
	if known.holder == nil || known.holder.ref != c.ref {
		return after, c.lost(ctx, after, known)
	}
	if !has(after, c.me.ID) || c.lane != nil && !c.InProgress(laneTitle(after)) {
		return after, board.Fail(board.Conflict, "somebody else changed the lane or the people of %s meanwhile", task.Identifier)
	}
	for _, one := range after.Assignees {
		if one.ID != c.me.ID && !slices.ContainsFunc(before, func(other vikunja.User) bool { return other.ID == one.ID }) {
			return after, board.Fail(board.Conflict, "somebody else assigned %s to %s meanwhile", task.Identifier, one.Username)
		}
	}
	return after, nil
}

// alreadyAssigned is Vikunja's number for an account that the task has already.
const alreadyAssigned = 4021

// denied leaves the error of a step that Vikunja refused as it is, because a repeat would not help.
func (c *claiming) denied(task vikunja.Task, step string, err error) error {
	if outcome, _ := c.Outcome(); outcome == vikunja.Denied {
		return err
	}
	return c.stopped(task, step, err)
}

// lost ends a call whose claim somebody else ended meanwhile. What the call changed is right for the one
// who holds the task now. If nobody does, or the claim that it took over holds again, it is undone.
func (c *claiming) lost(ctx context.Context, task vikunja.Task, known claims) error {
	why := "its comment is not there any more"
	if mine := known.byRef[c.ref]; mine != nil {
		why = "it was " + mine.ended
	}
	err := board.Fail(board.Conflict, "this claim of %s does not hold any more: %s", task.Identifier, why)
	if known.holder == nil || c.from != nil && known.holder.ref == c.from.ref {
		c.advice = "Read the task, and put back by hand what is left"
		if failed := c.undo(ctx, task); failed != nil {
			return undoFailed(err, failed)
		}
		c.Step()
	}
	return heldBy(known.holder, err)
}

// undo takes back the lane and the assignee, as far as this call changed them.
func (c *claiming) undo(ctx context.Context, task vikunja.Task) error {
	return c.putBack(ctx, task, slices.Contains(c.made, "lane"), slices.Contains(c.made, "assignee"))
}

// release puts a task back, and ends the claim last, so that a call that fails here can be repeated.
func (c *claiming) release(ctx context.Context, task vikunja.Task) (vikunja.Task, error) {
	c.advice = "Repeat the call with this claim_id and release=true"
	if err := c.putBack(ctx, task, true, true); err != nil {
		return task, err
	}
	c.Step()
	if _, err := c.RecordCommentHTML(ctx, task.ID, endHTML("ends", c.ref)); err != nil {
		return task, c.stopped(task, "release", err)
	}
	c.made = append(c.made, "release")
	c.advice = "The task is released: read it with vikunja_get_task"
	c.Step()
	after, err := c.TaskByID(ctx, task.ID)
	return after, c.stopped(task, "read", err)
}

// putBack takes the account off a task and then moves it out of the lane for work in progress, so that
// nobody can take it in between. A task stays
// where it is when it is closed or when somebody moved it. A release also leaves it there when only others
// are assigned to it, but a lane that this call changed is changed back.
func (c *claiming) putBack(ctx context.Context, task vikunja.Task, move, unassign bool) error {
	mine := has(task, c.me.ID)
	if task.Done || !mine && len(task.Assignees) > 0 && !slices.Contains(c.made, "lane") {
		return nil
	}
	if unassign && mine {
		c.Step()
		if err := c.Write(ctx, vikunja.RemoveAssignee.With(task.ID, c.me.ID), nil, nil); err != nil {
			return c.stopped(task, "assignee", err)
		}
		c.made = append(c.made, "without the assignee")
	}
	if move && c.InProgress(laneTitle(task)) {
		lane, err := c.readyLane(ctx, task)
		if err != nil {
			return c.stopped(task, "lane", err)
		}
		c.Step()
		if err := c.Move(ctx, task.ID, lane); err != nil {
			return c.stopped(task, "lane", err)
		}
		c.made = append(c.made, "lane "+lane.Title)
	}
	return nil
}

// readyLane is where a task waits for somebody: a bug in the lane of its severity, if the board has one,
// and any other task in the default lane. To undo a claim, it is the lane from before.
func (c *claiming) readyLane(ctx context.Context, task vikunja.Task) (lane board.Lane, err error) {
	if c.back != 0 {
		return c.Lane(ctx, task.ProjectID, args.Ref(strconv.FormatInt(c.back, 10)))
	}
	err = board.Fail(board.NotFound, "no severity")
	if board.HasLabel(board.Titles(task.Labels), c.Policy.Labels.Bug) {
		for name, severity := range c.Policy.Severities {
			if severity.Priority != task.Priority {
				continue
			}
			// The lane that the config names, or else one with the name of the severity.
			for _, title := range []string{cmp.Or(severity.Lane, name), name} {
				if lane, err = c.PolicyLane(ctx, task.ProjectID, title); codeOf(err) != board.NotFound {
					break
				}
			}
			if codeOf(err) != board.NotFound {
				break
			}
		}
	}
	if codeOf(err) == board.NotFound {
		lane, err = c.DefaultLane(ctx, task.ProjectID)
	}
	if err == nil && (lane.Closes || c.NotReady(lane.Title)) {
		err = board.Fail(board.Refused, "nobody takes work from the lane %s, where %s would go. "+
			"Move it with vikunja_move_task, and then release it", lane.Title, task.Identifier)
	}
	return lane, err
}

func (c *claiming) result(task vikunja.Task, mine *claim) claimTaskResult {
	result := claimTaskResult{ClaimID: mine.first.ref, Claim: mine.show(), Task: confirm(c.Session, task)}
	if mine.first.over != nil {
		result.Replaced = mine.first.over.show()
	}
	if c.lane == nil {
		result.Note = "This project has no kanban view, so there is no lane: only the comment and the assignee show the claim."
	}
	return result
}
