package richtext

import (
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// renders bounds the work on one block. What is left escaped then stays so,
// which costs backslashes and never the meaning.
const renders = 200

// words is the text of a document without white space.
func words(document string) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(document))
	for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
		if kind == html.TextToken {
			b.Write(z.Text())
		}
	}
	return strings.Join(strings.Fields(b.String()), "")
}

// escapeAll returns the pieces with every punctuation mark of their text escaped.
func escapeAll(pieces []piece) string {
	var b strings.Builder
	for _, p := range fuse(pieces) {
		for i := range len(p.s) {
			if p.literal && strings.IndexByte(punctuation, p.s[i]) >= 0 {
				b.WriteByte('\\')
			}
			b.WriteByte(p.s[i])
		}
	}
	return b.String()
}

// sound drops formatting that CommonMark would not read, last first, as its
// marks would show up as text. Formatting is lost then, and no text.
func sound(pieces []piece, render func(string) string) []piece {
	isMark := func(p piece) bool { return p.mark != nil }
	if !slices.ContainsFunc(pieces, isMark) {
		return pieces
	}
	bare := slices.DeleteFunc(slices.Clone(pieces), isMark)
	want := words(render(escapeAll(bare)))
	for range 20 {
		if words(render(escapeAll(pieces))) == want {
			return pieces
		}
		i := len(pieces) - 1
		for i >= 0 && pieces[i].mark == nil {
			i--
		}
		if i < 0 {
			break
		}
		last := pieces[i].mark
		pieces = slices.DeleteFunc(slices.Clone(pieces), func(p piece) bool { return p.mark == last })
	}
	return bare
}

// escape returns the Markdown of one block with few backslashes. The parser is
// the judge: the block with every punctuation mark of its text escaped is
// literal by the rules of CommonMark, and a backslash may go only while the
// HTML stays the same.
func escape(pieces []piece, render func(string) string) string {
	pieces = fuse(sound(pieces, render))
	plain := joined(pieces)
	var at []int // positions in plain that may need a backslash
	offset := 0
	for _, p := range pieces {
		if p.literal {
			for i := range len(p.s) {
				if strings.IndexByte(punctuation, p.s[i]) >= 0 {
					at = append(at, offset+i)
				}
			}
		}
		offset += len(p.s)
	}
	dropped := make([]bool, len(at))
	build := func() string {
		var b strings.Builder
		done := 0
		for i, pos := range at {
			if !dropped[i] {
				b.WriteString(plain[done:pos])
				b.WriteByte('\\')
				done = pos
			}
		}
		b.WriteString(plain[done:])
		return b.String()
	}
	want := render(build())
	left := renders
	var try func(lo, hi int)
	try = func(lo, hi int) {
		if lo >= hi || left == 0 {
			return
		}
		left--
		for i := lo; i < hi; i++ {
			dropped[i] = true
		}
		if render(build()) == want {
			return
		}
		for i := lo; i < hi; i++ {
			dropped[i] = false
		}
		if hi-lo > 1 {
			mid := (lo + hi) / 2
			try(lo, mid)
			try(mid, hi)
		}
	}
	try(0, len(at))
	return build()
}
