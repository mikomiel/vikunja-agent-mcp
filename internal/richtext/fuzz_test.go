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
	"**`a|b`**`c` | d",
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

func TestNestedEmptyListsRoundTrip(t *testing.T) {
	cases := []struct {
		name     string
		stored   string
		wantMD   string
		wantHTML string
	}{
		{
			name:   "three levels with text",
			stored: "<ul><li><ul><li><ul><li></li></ul>text</li></ul></li></ul>",
			wantMD: "- * - \n    text",
		},
		{
			name:   "three levels empty",
			stored: "<ul><li><ul><li><ul><li></li></ul></li></ul></li></ul>",
			wantMD: "- * - ",
		},
		{
			name:   "fuzz input with bang text",
			stored: richtext.ToHTML("*  *\n\t\t*\n\t !0000"),
			wantMD: "- * - \n    !0000",
		},
		{
			name:   "four levels with text at third",
			stored: "<ul><li><ul><li><ul><li><ul><li></li></ul>text</li></ul></li></ul></li></ul>",
		},
		{
			name:   "nine levels at maxIndent with text at eighth",
			stored: strings.Repeat("<ul><li>", 9) + "</li></ul>text" + strings.Repeat("</li></ul>", 8),
		},
		{
			name:   "mixed ul and ol",
			stored: "<ul><li><ol><li><ul><li><ul><li></li></ul></li></ul></li></ol></li></ul>",
		},
		{
			name:   "three ordered levels with text",
			stored: "<ol><li><ol><li><ol><li></li></ol>text</li></ol></li></ol>",
		},
		{
			name:   "sibling nested empty lists",
			stored: "<ul><li><ul><li><ul><li></li></ul></li></ul><ul><li><ul><li></li></ul></li></ul></li></ul>",
		},
		{
			name:     "empty paragraph before nested empty lists",
			stored:   "<ul><li><p></p><ul><li><ul><li></li></ul>text</li></ul></li></ul>",
			wantMD:   "- * - \n    text",
			wantHTML: "<ul><li><ul><li><ul><li></li></ul>text</li></ul></li></ul>",
		},
		{
			name:     "div wrapper before nested empty lists",
			stored:   "<ul><li><div><ul><li><ul><li></li></ul>text</li></ul></div></li></ul>",
			wantMD:   "- * - \n    text",
			wantHTML: "<ul><li><ul><li><ul><li></li></ul>text</li></ul></li></ul>",
		},
		{
			name:   "preceding sibling list",
			stored: "<ul><li>a</li></ul><ul><li><ul><li><ul><li></li></ul>text</li></ul></li></ul>",
		},
		{
			name:   "normal nested list stays compact",
			stored: "<ul><li>one<ul><li>two</li></ul></li></ul>",
			wantMD: "- one\n  - two",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			md := richtext.ToMarkdown(c.stored)
			if c.wantMD != "" && md != c.wantMD {
				t.Errorf("markdown\n got %q\nwant %q", md, c.wantMD)
			}
			again := richtext.ToHTML(md)
			if strings.Contains(again, "<hr>") || strings.Contains(again, "<pre>") {
				t.Errorf("corrupted HTML for %q: markdown=%q html=%q", c.stored, md, again)
			}
			want := c.stored
			if c.wantHTML != "" {
				want = c.wantHTML
			}
			if canon(t, again) != canon(t, want) {
				t.Errorf("round trip mismatch for %q\n  markdown %q\n  got      %q", c.stored, md, again)
			}
		})
	}

	// Deeper than maxIndent: tidy flattens inner lists to div; words stay intact without <hr> or <pre>.
	deep := strings.Repeat("<ul><li>", 12) + "</li></ul>text" + strings.Repeat("</li></ul>", 11)
	md := richtext.ToMarkdown(deep)
	again := richtext.ToHTML(md)
	if strings.Contains(again, "<hr>") || strings.Contains(again, "<pre>") || words(t, again) != "text" {
		t.Errorf("deep nested empty lists corrupted: markdown=%q html=%q", md, again)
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
