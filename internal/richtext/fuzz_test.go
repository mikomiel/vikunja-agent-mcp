package richtext_test

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
)

var seeds = []string{
	"plain", "a *b* **c** ~~d~~ `e`", "[x](https://example.com) <https://example.com> <alex@example.com>",
	"![a](https://example.com/a.png \"t\")", "- [ ] a\n- [x] b\n  - c", "1. one\n2) two", "> q\n> > r",
	"| a | b |\n|:--|--:|\n| `x|y` | \\| |", "```go\nx\n```\n\n    y", "## h #\n\nsetext\n===\n\n---",
	"[x](javascript:alert(1))\n\n[r]: data:x", "<b>x</b> &amp; \\< 2 < 3", "a  \nb\\\nc",
	"~`0`~`0`", "**`a|b`**`c` | d",
}

// The writer never emits an unsafe address, attribute or element.
func FuzzWriteIsSafe(f *testing.F) {
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, markdown string) {
		written(t, markdown)
	})
}

// What the writer wrote survives a read and a second write.
// Whole HTML survives the round trip for these inputs. It is no fuzz target:
// empty headings and formatting CommonMark cannot express are dropped on read.
func TestReadThenWriteSeeds(t *testing.T) {
	for _, markdown := range seeds {
		first := richtext.ToHTML(markdown)
		back := richtext.ToMarkdown(first)
		if second := richtext.ToHTML(back); canon(t, first) != canon(t, second) {
			t.Errorf("markdown %q\n  read as %q\n  html   %q\n  again  %q", markdown, back, first, second)
		}
	}
}

func TestEmptyNestedItemKeepsTheParagraph(t *testing.T) {
	stored := "<ul><li><p>text</p><ul><li></li></ul></li></ul>"
	if again := richtext.ToHTML(richtext.ToMarkdown(stored)); canon(t, again) != canon(t, stored) {
		t.Errorf("got %q", again)
	}
}

// Any stored HTML reads without a panic and writes back safely.
func FuzzReadAnyHTML(f *testing.F) {
	for _, s := range seeds {
		f.Add(richtext.ToHTML(s))
	}
	f.Fuzz(func(t *testing.T, document string) {
		markdown := richtext.ToMarkdown(document)
		written(t, markdown)
		// Over itself a description keeps paths as attachment images.
		safe(t, richtext.WriteOver(document, markdown))
		items := richtext.Checklist(document)
		if len(items) > 0 {
			out, _, err := richtext.SetChecklistItem(document, "0", !items[0].Checked)
			if err == nil && richtext.Checklist(out)[0].Checked == items[0].Checked {
				t.Errorf("not ticked: %q", document)
			}
		}
	})
}

// words is the text a reader of the HTML sees, without white space.
func words(t *testing.T, document string) string {
	var b strings.Builder
	for _, n := range tree(t, document) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := range n.Descendants() {
			if c.Type == html.TextNode {
				b.WriteString(c.Data)
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), "")
}

// A weaker property that must always hold: a read and a second write keep the
// words.
func FuzzReadThenWriteKeepsWords(f *testing.F) {
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, markdown string) {
		if !typed(markdown) {
			t.Skip()
		}
		first := richtext.ToHTML(markdown)
		back := richtext.ToMarkdown(first)
		if a, b := words(t, first), words(t, richtext.ToHTML(back)); a != b {
			t.Errorf("markdown %q\n  read as %q\n  words %q\n  again %q", markdown, back, a, b)
		}
	})
}

// typed reports whether a caller can have typed the text: control characters
// and broken UTF-8 are not part of the properties.
func typed(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return r != '\n' && r != '\t' && unicode.IsControl(r)
	})
}
