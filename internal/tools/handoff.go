package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const (
	// handoffTitle is the heading that a handoff starts with, and by which it is found again.
	handoffTitle = "Handoff"
	// maxHandoff is how many runes of a handoff vikunja_get_task shows.
	maxHandoff = 4000
)

func (in commentArgs) hasHandoffFields() bool {
	return strings.TrimSpace(text(in.Next)+text(in.NotChecked)+text(in.Where)) != ""
}

func (in commentArgs) hasQuestionFields() bool {
	return in.Options != nil || in.Recommended != nil || strings.TrimSpace(text(in.Person)) != ""
}

// html is the comment that the call stores. A handoff is an ordinary comment in a fixed form, with the
// next step first and what is done last, so that a cut takes the history and nothing that leads on.
func (in commentArgs) html() (string, error) {
	next, notChecked, where := text(in.Next), text(in.NotChecked), text(in.Where)
	switch kind := strings.TrimSpace(text(in.Kind)); {
	case kind == "" && in.hasHandoffFields():
		return "", errors.New("next, not_checked and where are parts of a handoff: pass kind=handoff, or put it all into comment")
	case kind == "" && in.hasQuestionFields():
		return "", errors.New("options, recommended and person are parts of a question: pass kind=question, or put it all into comment")
	case kind == "":
		return richtext.ToHTML(in.Comment), notARecord(in.Comment)
	case !strings.EqualFold(kind, "handoff"):
		return "", fmt.Errorf("unknown kind %q: use handoff or question, or leave it out", kind)
	case in.hasQuestionFields():
		return "", errors.New("options, recommended and person are for kind=question, not kind=handoff")
	case section(next) == "":
		return "", errors.New("next must not be blank: a handoff says what to do next")
	}
	var b strings.Builder
	b.WriteString("<h3>" + handoffTitle + "</h3>")
	for _, one := range []struct{ heading, text string }{
		{"Next", next}, {"Where", where}, {"Not checked", notChecked}, {"Done", in.Comment},
	} {
		if body := section(one.text); body != "" {
			b.WriteString("<h3>" + one.heading + "</h3>" + body)
		}
	}
	return b.String(), nil
}

// section is a part of a handoff as it is stored, and nothing for a part that would show nothing.
func section(markdown string) string {
	stored := richtext.SectionHTML(markdown)
	if strings.TrimSpace(richtext.ToMarkdown(stored)) == "" {
		return ""
	}
	return stored
}

// notARecord refuses an ordinary comment that would decide who has its task.
func notARecord(markdown string) error {
	if made, ref, _ := readRecord(richtext.ToHTML(markdown)); made != nil || ref != "" {
		return errors.New("this comment has the form of a claim or its release, use vikunja_claim_task")
	}
	return nil
}

// commentSummary is what vikunja_get_task says about the comments. Without Partial, it has seen all.
type commentSummary struct {
	Total   *int   `json:"total,omitzero"` // Nil when it is not known.
	Partial bool   `json:"partial,omitzero"`
	Unread  string `json:"unread,omitempty"`
	// Claim is only there when all comments were read and somebody has the task.
	Claim *shownClaim `json:"claim,omitempty"`
	// These two are only there when a handoff was found.
	Newer   *int     `json:"newer,omitzero"`
	Handoff *handoff `json:"handoff,omitzero"`
	// Question is only there when the waiting label is on the task and a question comment was found.
	Question *question `json:"question,omitempty"`
}

type handoff struct {
	ID        int64   `json:"id"`
	Author    *author `json:"author,omitempty"`
	Created   *string `json:"created,omitempty"`
	Text      string  `json:"text"`
	Truncated bool    `json:"truncated"`
}

// halfTime gives a read of comments half of the time that the call has left, so that what follows a slow
// one still has time.
func halfTime(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		return context.WithTimeout(ctx, time.Until(deadline)/2)
	}
	return context.WithCancel(ctx)
}

// readWithComments reads a task, and in the same request its comments. When that fails in a way that
// the comments can cause, it reads the task alone and returns why they did not come with it.
func readWithComments(ctx context.Context, s *board.Session, ref args.Ref) (task vikunja.Task, unread, err error) {
	limited, cancel := halfTime(ctx)
	defer cancel()
	task, err = s.Task(limited, ref, "comments", "comment_count")
	failed, ok := errors.AsType[*vikunja.Error](err)
	// A larger answer is also what a proxy or a slow server gives up on.
	if !ok || ctx.Err() != nil || !(failed.Status == http.StatusUnauthorized && failed.Reason != vikunja.TokenInvalid ||
		failed.Status == http.StatusForbidden || failed.Status >= http.StatusInternalServerError ||
		failed.Kind == vikunja.TooLarge || failed.Kind == vikunja.Unreadable || failed.Kind == vikunja.Timeout ||
		failed.Kind == vikunja.Network) {
		return task, nil, err
	}
	task, err = s.Task(ctx, ref)
	return task, failed, err
}

func unreadReason(err error) string {
	if permissionMissing(err) {
		return "the API token lacks the permission " + vikunja.ListComments.Permission
	}
	return "reading the comments failed: " + codeOf(err)
}

func permissionMissing(err error) bool {
	failed, ok := errors.AsType[*vikunja.Error](err)
	return ok && failed.Reason == vikunja.PermissionMissing
}

// summarize counts the comments and finds the newest handoff and the present claim. The task brought the oldest ones, so for
// a longer history, or when none came with it, one more request reads the newest ones.
func summarize(ctx context.Context, s *board.Session, task vikunja.Task, unread error, compact bool) commentSummary {
	if permissionMissing(unread) {
		return commentSummary{Partial: true, Unread: unreadReason(unread)}
	}
	var result commentSummary
	rows, total, counted := task.Comments, 0, task.CommentCount != nil
	if counted {
		total = max(*task.CommentCount, len(rows))
		result.Total = &total
	}
	if !counted || len(rows) < total {
		limited, cancel := halfTime(ctx)
		defer cancel()
		newest, err := vikunja.ReadPage[vikunja.Comment](limited, s.Call, vikunja.ListComments.With(task.ID),
			url.Values{"order_by": {"desc"}}, 1, vikunja.PerPage)
		if err != nil { // A handoff among the oldest ones may not be the newest.
			result.Partial, result.Unread = true, unreadReason(cmp.Or(unread, err))
			return result
		}
		total = max(total, newest.Total, len(newest.Rows))
		result.Total = &total
		both := slices.Concat(newest.Rows, rows)
		slices.SortFunc(both, byAge)
		both = slices.CompactFunc(both, func(a, b vikunja.Comment) bool { return a.ID == b.ID })
		// With a gap between the two, only the newest ones say which handoff is the last.
		if rows = both; len(both) < total {
			rows, result.Partial = wholeSeconds(newest.Rows), true
		}
	}
	if holder := foldClaims(rows).holder; !result.Partial && holder != nil && holder.inForce(s, task) {
		result.Claim = holder.show()
	}
	slices.SortFunc(rows, byAge)
	for i, one := range slices.Backward(rows) {
		if richtext.FirstHeading(one.Comment) != handoffTitle {
			continue
		}
		shown, newer := showComment(one), len(rows)-1-i
		result.Newer = &newer
		handoffLimit := maxHandoff
		if compact {
			handoffLimit = compactTextRunes
		}
		capped, cut := cutRunes(shown.Comment, handoffLimit)
		result.Handoff = &handoff{ID: shown.ID, Author: shown.Author, Created: shown.Created, Text: capped, Truncated: cut}
		break
	}
	if board.HasLabel(board.Titles(task.Labels), s.Policy.Labels.Waiting) {
		result.Question = openQuestion(rows)
	}
	return result
}

// wholeSeconds drops from the newest page its oldest second. Vikunja sorts by the second only, so the
// page can have one comment of it and miss a newer one.
func wholeSeconds(page []vikunja.Comment) []vikunja.Comment {
	if len(page) == 0 {
		return page
	}
	first := second(slices.MinFunc(page, byAge))
	return slices.DeleteFunc(slices.Clone(page), func(one vikunja.Comment) bool { return second(one) == first })
}

// second compares by time and not by text: one second can be written with another offset or a fraction.
func second(of vikunja.Comment) int64 {
	at, _ := time.Parse(time.RFC3339, of.Created)
	return at.Unix()
}

// byAge orders comments by their time, as Vikunja does, and by id within one time. The id alone is not
// enough: an imported comment keeps its old time and gets a new id.
func byAge(a, b vikunja.Comment) int {
	one, _ := time.Parse(time.RFC3339, a.Created)
	other, _ := time.Parse(time.RFC3339, b.Created)
	return cmp.Or(one.Compare(other), cmp.Compare(a.ID, b.ID))
}
