package tools

import (
	"slices"
	"unicode/utf8"

	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const (
	// questionTitle is the heading that a question starts with, and by which it is found again.
	questionTitle = "Question"
	// maxQuestion is the shared rune limit across an open question and the comments after it.
	maxQuestion = 4000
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
		later := make([]comment, len(rows)-1-i)
		afterRunes := 0
		for j, raw := range rows[i+1:] {
			entry := showComment(raw)
			later[j] = entry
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
