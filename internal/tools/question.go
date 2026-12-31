package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const (
	// questionTitle is the heading that a question starts with, and by which it is found again.
	questionTitle = "Question"
	// maxQuestion is the shared rune limit across an open question and the comments after it.
	maxQuestion = 4000
	minOptions  = 2
	maxOptions  = 4
)

type question struct {
	ID        int64          `json:"id"`
	Author    *author        `json:"author,omitempty"`
	Created   *string        `json:"created,omitempty"`
	Text      string         `json:"text"`
	After     []afterComment `json:"after"`
	Truncated bool           `json:"truncated"`
}

type afterComment struct {
	ID      int64   `json:"id"`
	Author  *author `json:"author,omitempty"`
	Created *string `json:"created,omitempty"`
	Text    string  `json:"text"`
}

// cutRunes caps text at limit runes and reports whether anything was cut.
func cutRunes(text string, limit int) (string, bool) {
	if limit <= 0 {
		return "", text != ""
	}
	if utf8.RuneCountInString(text) <= limit {
		return text, false
	}
	return string([]rune(text)[:limit]), true
}

// openQuestion returns the newest question comment and the comments that followed it, ordered as
// passed in rows (oldest first). The question text and following comments share maxQuestion runes,
// reserving up to half for following comments so a long question never hides replies behind an empty
// after list. The server never decides that a question is answered.
func openQuestion(rows []vikunja.Comment) *question {
	for i, one := range slices.Backward(rows) {
		if richtext.FirstHeading(one.Comment) != questionTitle {
			continue
		}
		shown := showComment(one)
		var later []comment
		afterRunes := 0
		for _, raw := range rows[i+1:] {
			if afterRunes >= maxQuestion { // There is no room for more, and to convert them takes time.
				break
			}
			entry := showComment(raw)
			later = append(later, entry)
			afterRunes += utf8.RuneCountInString(entry.Comment)
		}
		qLimit := maxQuestion - min(afterRunes, maxQuestion/2)
		qText, truncated := cutRunes(shown.Comment, qLimit)
		left := maxQuestion - utf8.RuneCountInString(qText)
		after := make([]afterComment, 0, len(later))
		for _, entry := range later {
			if left == 0 {
				truncated = true
				break
			}
			body, cut := cutRunes(entry.Comment, left)
			after = append(after, afterComment{ID: entry.ID, Author: entry.Author, Created: entry.Created, Text: body})
			left -= utf8.RuneCountInString(body)
			if cut {
				truncated = true
			}
		}
		return &question{
			ID: shown.ID, Author: shown.Author, Created: shown.Created,
			Text: qText, After: after, Truncated: truncated,
		}
	}
	return nil
}

// askQuestion validates a question, resolves the person and waiting label before writing, attaches
// the waiting label first, and then posts the formatted question comment mentioning the person.
func askQuestion(ctx context.Context, s *board.Session, in commentArgs) (commentResult, error) {
	var none commentResult
	if in.hasHandoffFields() {
		return none, errors.New("next, not_checked and where are for kind=handoff, not kind=question")
	}
	questionBody := section(in.Comment)
	if questionBody == "" {
		return none, errors.New("comment must not be blank: state the question")
	}
	options := list(in.Options)
	if len(options) == 0 {
		return none, fmt.Errorf("options is required for a question: pass %d to %d options", minOptions, maxOptions)
	}
	if len(options) < minOptions || len(options) > maxOptions {
		return none, fmt.Errorf("options must have %d to %d entries, not %d", minOptions, maxOptions, len(options))
	}
	optionHTML := make([]string, len(options))
	for i, opt := range options {
		body := section(opt)
		if body == "" {
			return none, errors.New("each option must not be blank")
		}
		optionHTML[i] = body
	}
	if in.Recommended == nil {
		return none, fmt.Errorf("recommended is required for a question: pass the number of the option you recommend (1 to %d)", len(options))
	}
	recommended := int(*in.Recommended)
	if recommended < 1 || recommended > len(options) {
		return none, fmt.Errorf("recommended must be a number from 1 to %d, not %d", len(options), recommended)
	}
	wantedPerson := cmp.Or(strings.TrimSpace(text(in.Person)), s.Actor.Username)
	if wantedPerson == "" {
		return none, errors.New("person is required: name who should answer, or set VIKUNJA_USERNAME to the person this server works for")
	}

	task, leave, err := s.TaskInTurn(ctx, in.TaskID)
	if err != nil {
		return none, err
	}
	defer leave()

	people, err := s.People(ctx, task.ProjectID, []string{wantedPerson})
	if err != nil {
		return none, err
	}
	target := people[0]

	var toAttach []vikunja.Label
	if len(board.LabelsLike(task.Labels, s.Policy.Labels.Waiting)) == 0 {
		toAttach, err = s.Labels(ctx, task.ProjectID, []string{s.Policy.Labels.Waiting})
		if err != nil {
			return none, err
		}
	}

	var label *board.AttachedLabel
	var made []string
	if len(toAttach) > 0 {
		attached, err := s.Attach(ctx, task.ID, toAttach)
		if err != nil {
			return none, err
		}
		if len(attached) > 0 {
			label = &attached[0]
			made = append(made, fmt.Sprintf("label %q", attached[0].Title))
		}
		s.Step()
	}

	body := questionHTML(questionBody, optionHTML, recommended, target.Username)
	id, err := s.CommentHTML(ctx, task.ID, body)
	if err != nil {
		if len(made) == 0 {
			return none, err
		}
		return none, partial(task, "comment", fmt.Errorf(
			"%s was marked with %s, but the step %q failed: %w. "+
				"Read the task: if the question is not there, repeat this call, or take the label off with vikunja_manage_labels",
			task.Identifier, strings.Join(made, ", "), "comment", err))
	}

	// Check self-mention only after the comment lands so a slow optional /user read cannot
	// exhaust the call deadline before the label or comment write runs.
	note := ""
	if me := readAccount(ctx, s); me.ID != nil && *me.ID == target.ID {
		note = fmt.Sprintf("The comment was written with the account %s, which is the person you asked, "+
			"so Vikunja does not notify them. Tell them directly, or use a bot account.", target.Username)
	}

	return commentResult{
		TaskID:    task.ID,
		Task:      refTo(task),
		CommentID: id,
		Label:     label,
		Mentioned: target.Username,
		Note:      note,
	}, nil
}

func questionHTML(questionBody string, optionHTML []string, recommended int, username string) string {
	var b strings.Builder
	b.WriteString("<h3>" + questionTitle + "</h3>")
	b.WriteString(questionBody)
	b.WriteString("<ol>")
	for _, opt := range optionHTML {
		b.WriteString("<li>" + opt + "</li>")
	}
	b.WriteString("</ol>")
	fmt.Fprintf(&b, "<p>Recommended: %d</p><p>%s</p>", recommended, mentionHTML(username))
	return b.String()
}

func mentionHTML(username string) string {
	safe := html.EscapeString(username)
	return fmt.Sprintf(`<mention-user data-id="%s" data-label="%s">@%s</mention-user>`, safe, safe, safe)
}
