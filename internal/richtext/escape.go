package richtext

import (
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// isSign reports a character that can be syntax. The other punctuation has a
// meaning only next to one of these.
func isSign(c byte) bool { return strings.IndexByte("!#()*+-.:<=>[\\]_`|~", c) >= 0 }

// escapeAll returns the pieces with every sign of their text escaped.
func escapeAll(pieces []piece) string {
	var b strings.Builder
	for _, p := range fuse(pieces) {
		for i := range len(p.s) {
			if p.literal && isSign(p.s[i]) {
				b.WriteByte('\\')
			}
			b.WriteByte(p.s[i])
		}
	}
	return b.String()
}

// settle sets those of the changes on that may stand together, when all of them
// may not. It halves what fails, the large parts first, until no work is left.
func settle(on []bool, left *work, holds func() bool) {
	clear(on)
	stands := func(part []bool) bool {
		if fill(part, true); left.done() || !holds() {
			clear(part)
			return false
		}
		return true
	}
	for parts := [][]bool{on}; len(parts) > 0 && !left.done(); parts = parts[1:] {
		half := len(parts[0]) / 2
		if half == 0 {
			continue
		}
		first, second := parts[0][:half], parts[0][half:]
		stood := stands(first)
		if !stood {
			parts = append(parts, first)
		}
		// When the first half stands, the reason is in the second one.
		if stood || !stands(second) {
			parts = append(parts, second)
		}
	}
}

func fill(part []bool, value bool) {
	for i := range part {
		part[i] = value
	}
}

// byLine judges the marks of each line of a block alone, with a line before and
// after it as in the block: most marks have a meaning only in their own line,
// and to look for it there is cheap. Lines with a mark open between them stay
// together. It reports false for a block that it cannot cut.
func (r *reader) byLine(before string, pieces []piece, after string) ([]piece, bool) {
	var out []piece
	open := map[*html.Node]bool{}
	start := 0
	for i, p := range pieces {
		if i > 0 && len(open) == 0 && strings.HasPrefix(p.s, "\n") {
			out = append(out, r.sound(before, pieces[start:i], "\nx")...)
			before, start = "x", i
		}
		if open[p.mark] {
			delete(open, p.mark)
		} else if p.mark != nil {
			open[p.mark] = true
		}
	}
	if start == 0 {
		return nil, false
	}
	return append(out, r.sound(before, pieces[start:], after)...), true
}

// run finishes the text of a paragraph, heading or cell. before and after are
// the Markdown around it, which decides what its signs mean.
func (r *reader) run(before string, pieces []piece, after string) []piece {
	return r.escape(before, fuse(r.sound(before, pieces, after)), after)
}

// sound drops the formatting that CommonMark would read in another way: the
// marks in "**Note:**text" would show up as text, and in "~~(1)~~2~~3~~" they
// strike the 2. The parser is the judge: it reads the text with a character in
// place of each mark, which shows where the formatting belongs.
func (r *reader) sound(before string, run []piece, after string) []piece {
	const place = "\uFDD0" // no text has it, Unicode keeps it for such a use
	var signs []piece
	index := map[*html.Node]int{}
	marked := slices.Clone(run)
	for i, p := range run {
		if p.mark != nil {
			signs = append(signs, p)
			marked[i].s = place
			if _, seen := index[p.mark]; !seen {
				index[p.mark] = len(index)
			}
		}
	}
	if len(signs) == 0 {
		return run
	}
	keep := make([]bool, len(index))
	kept := func() []piece {
		return slices.DeleteFunc(slices.Clone(run), func(p piece) bool { return p.mark != nil && !keep[index[p.mark]] })
	}
	if r.marks.done() {
		return kept()
	}
	fill(keep, true)
	read := func(pieces []piece) (string, bool) {
		return render(before+escapeAll(pieces)+after, writer{stored: r.stored}, &r.marks)
	}
	out, ok := read(marked)
	parts := strings.Split(out, place)
	holds := func() bool {
		got, ok := read(kept())
		if !ok || len(parts) != len(signs)+1 {
			return false
		}
		var want strings.Builder
		open := map[*html.Node]bool{}
		for i, part := range parts {
			want.WriteString(part)
			if i < len(signs) && keep[index[signs[i].mark]] {
				n := signs[i].mark
				want.WriteString(tagOf[signs[i].s][open[n]])
				open[n] = true
			}
		}
		return spans(got) == spans(want.String())
	}
	if ok && holds() {
		return run
	}
	if lines, ok := r.byLine(before, run, after); ok {
		return lines
	}
	settle(keep, &r.marks, holds)
	return kept()
}

// tagOf has the tag that opens and the one that closes the formatting of a mark.
var tagOf = map[string]map[bool]string{
	"**": {false: "<strong>", true: "</strong>"},
	"*":  {false: "<em>", true: "</em>"},
	"~~": {false: "<s>", true: "</s>"},
}

// spans rewrites HTML of the writer so that it states the formatting of each
// character, and not how the tags are nested.
func spans(document string) string {
	var b strings.Builder
	var open, shown [3]int
	for document != "" {
		// A tag, or the text up to the next one.
		end := strings.IndexByte(document, '>') + 1
		if document[0] != '<' {
			if end = strings.IndexByte(document, '<'); end < 0 {
				end = len(document)
			}
		}
		part := document[:end]
		document = document[end:]
		switch part {
		case "<strong>":
			open[0]++
		case "</strong>":
			open[0]--
		case "<em>":
			open[1]++
		case "</em>":
			open[1]--
		case "<s>":
			open[2]++
		case "</s>":
			open[2]--
		default:
			if open != shown {
				b.WriteByte('<')
				for i, sign := range "*_~" {
					if open[i] > 0 {
						b.WriteRune(sign)
					}
				}
				b.WriteByte('>')
				shown = open
			}
			b.WriteString(part)
		}
	}
	// Code spans touch when the mark between them is dropped; written, they are one.
	return strings.ReplaceAll(b.String(), "</code><code>", "")
}

// escape puts a backslash before the text that Markdown would read as syntax.
// The parser is the judge: the pieces with every sign of their text escaped are
// literal by the rules of CommonMark, and a backslash may go only while the HTML
// stays the same. When no work is left, the other ones stay, which costs
// backslashes and never the meaning.
func (r *reader) escape(before string, pieces []piece, after string) []piece {
	order := byKind(pieces)
	if len(order) == 0 {
		return pieces
	}
	bare := make([]bool, len(order))
	if r.slashes.done() {
		return slashed(pieces, bare)
	}
	read := func() (string, bool) {
		return render(before+joined(slashed(pieces, bare))+after, writer{stored: r.stored}, &r.slashes)
	}
	want, ok := read()
	holds := func() bool {
		got, also := read()
		return ok && also && got == want
	}
	fill(bare, true)
	if holds() {
		return pieces
	}
	// What is left mostly has one kind of sign as its reason, as in the many
	// lines of a log with "count(*)": half of them ends it for all.
	on := make([]bool, len(order))
	apply := func() {
		for i, at := range order {
			bare[at] = on[i]
		}
	}
	settle(on, &r.slashes, func() bool {
		apply()
		return holds()
	})
	apply()
	return slashed(pieces, bare)
}

// byKind returns the numbers of the signs in the text of the pieces, the same signs together.
func byKind(pieces []piece) []int {
	var signs []byte
	for _, p := range pieces {
		for i := range len(p.s) {
			if p.literal && isSign(p.s[i]) {
				signs = append(signs, p.s[i])
			}
		}
	}
	order := make([]int, len(signs))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return int(signs[a]) - int(signs[b]) })
	return order
}

// slashed puts a backslash before each sign of the text that is not bare. Text
// with a backslash becomes syntax: a later look at the whole block decides only
// about the bare signs.
func slashed(pieces []piece, bare []bool) []piece {
	var out []piece
	n := 0
	for _, p := range pieces {
		if !p.literal {
			out = append(out, p)
			continue
		}
		var b strings.Builder
		var hasBare, hasSlash bool
		flush := func() {
			out = append(out, piece{s: b.String(), literal: !hasSlash})
			b.Reset()
			hasBare, hasSlash = false, false
		}
		for i := range len(p.s) {
			if isSign(p.s[i]) {
				if bare[n] && hasSlash || !bare[n] && hasBare {
					flush()
				}
				if bare[n] {
					hasBare = true
				} else {
					hasSlash = true
					b.WriteByte('\\')
				}
				n++
			}
			b.WriteByte(p.s[i])
		}
		flush()
	}
	return out
}
