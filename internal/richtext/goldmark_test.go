package richtext

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
)

// outline is the tree that goldmark builds, with the facts the writer reads.
func outline(src []byte) string {
	var b strings.Builder
	steps := newWork(writeSteps)
	_ = ast.Walk(steps.parse(src), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			b.WriteByte(')')
			return ast.WalkContinue, nil
		}
		fmt.Fprintf(&b, "(%s", n.Kind())
		switch n := n.(type) {
		case *ast.Text:
			fmt.Fprintf(&b, " %q", n.Value.Bytes(src))
			if n.SoftLineBreak() {
				b.WriteString(" soft")
			}
			if n.HardLineBreak() {
				b.WriteString(" hard")
			}
		case *ast.CodeSpan:
			fmt.Fprintf(&b, " %q", n.Value.Value(src))
		case *ast.CodeBlock:
			fmt.Fprintf(&b, " %q %q", n.Info.Bytes(src), n.Value.Bytes(src))
		case *ast.Heading:
			fmt.Fprintf(&b, " %d", n.Level)
		case *ast.List:
			fmt.Fprintf(&b, " ordered=%v start=%d tight=%v", n.IsOrdered(), n.Start, n.IsTight)
		case *ast.ListItem:
			if status, task := extension.TaskStatusOf(n); task {
				fmt.Fprintf(&b, " done=%v", status == extension.TaskStatusCompleted)
			}
		case *ast.Link:
			fmt.Fprintf(&b, " at=%d %q %q", n.Pos(), n.Destination.Bytes(src), n.Title.Bytes(src))
		case *ast.Image:
			fmt.Fprintf(&b, " at=%d %q %q", n.Pos(), n.Destination.Bytes(src), n.Title.Bytes(src))
		case *ast.LinkReferenceDefinition:
			fmt.Fprintf(&b, " at=%d %q", n.Pos(), n.Destination.Bytes(src))
		case *ast.AutoLink:
			fmt.Fprintf(&b, " %q %q", n.Destination.Bytes(src), n.Label.Bytes(src))
			if !n.Destination.IsOwned() {
				fmt.Fprintf(&b, " from=%d", n.Destination.Index().Start)
			}
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

// Each case is a behaviour of goldmark that the writer relies on. When an
// upgrade changes one, read the writer before you change the expected tree.
func TestGoldmarkBehaviour(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"raw HTML is text",
			"a <b>x</b>\n\n<div>\ny\n</div>",
			`(Document(Paragraph(Text "a <b>x</b>"))(Paragraph(Text "<div>" soft)(Text "y" soft)(Text "</div>")))`},
		{"entity names and backslashes stay as written",
			`a &amp; &#35; \* b`,
			`(Document(Paragraph(Text "a &amp; &#35; \\* b")))`},
		{"a code span keeps what it holds",
			"`&amp; \\*`",
			`(Document(Paragraph(CodeSpan "&amp; \\*")))`},
		{"a line end is a flag on the text before it",
			"a\nb  \nc\\\nd",
			`(Document(Paragraph(Text "a" soft)(Text "b" hard)(Text "c" hard)(Text "d")))`},
		{"fenced and indented code are one kind, info as written",
			"```go x\\y\n&amp;\n```\n\n    b",
			`(Document(CodeBlock "go x\\y" "&amp;\n")(CodeBlock "" "b\n"))`},
		{"both heading styles",
			"# h\n\nh2\n---",
			`(Document(Heading 1(Text "h"))(Heading 2(Text "h2")))`},
		{"link and image keep address and title as written",
			`x [a](u\_v&amp; "t\"") ![i](<w w> 't')`,
			`(Document(Paragraph(Text "x ")(Link at=2 "u\\_v&amp;" "t\\\""(Text "a"))(Text " ")(Image at=23 "w w" "t"(Text "i"))))`},
		{"a reference link has the position of its bracket, its definition stays in the tree",
			"x [r]\n\n[r]: javascript:1",
			`(Document(Paragraph(Text "x ")(Link at=2 "javascript:1" ""(Text "r")))(LinkReferenceDefinition at=7 "javascript:1"))`},
		{"an address autolink points into the source, an email one is owned",
			`a <https://e.example> <alex@e.example>`,
			`(Document(Paragraph(Text "a ")(AutoLink "https://e.example" "https://e.example" from=3)(Text " ")(AutoLink "mailto:alex@e.example" "alex@e.example")))`},
		{"list start and tightness, items hold paragraphs",
			"- a\n- b\n\n3. c\n\n4. d",
			`(Document(List ordered=false start=0 tight=true(ListItem(Paragraph(Text "a")))(ListItem(Paragraph(Text "b"))))(List ordered=true start=3 tight=false(ListItem(Paragraph(Text "c")))(ListItem(Paragraph(Text "d")))))`},
		{"task boxes, also an empty one",
			"- [x] a\n- [ ] b\n- c\n- [ ]",
			`(Document(List ordered=false start=0 tight=true(ListItem done=true(Paragraph(Text "a")))(ListItem done=false(Paragraph(Text "b")))(ListItem(Paragraph(Text "c")))(ListItem done=false(Paragraph))))`},
		{"table header holds cells, body holds rows, a short row is filled",
			"| a | b |\n| - | - |\n| c |",
			`(Document(Table(TableHeader(TableCell(Text "a"))(TableCell(Text "b")))(TableBody(TableRow(TableCell(Text "c"))(TableCell)))))`},
		{"inline and block kinds",
			"*a* **b** ~~c~~\n\n> q\n\n---",
			`(Document(Paragraph(Emphasis(Text "a"))(Text " ")(Strong(Text "b"))(Text " ")(Strikethrough(Text "c")))(Blockquote(Paragraph(Text "q")))(ThematicBreak))`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := outline([]byte(c.in)); got != c.want {
				t.Errorf("%q\n got %s\nwant %s", c.in, got, c.want)
			}
		})
	}
}

// The writer shares one parser between calls. The race detector judges this.
func TestConcurrentUse(t *testing.T) {
	in := "# h\n\n- [x] a\n- b\n\n| a |\n| - |\n| c |\n\n[r]\n\n[r]: https://e.example <alex@e.example> ~~s~~"
	want := ToHTML(in)
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			for range 50 {
				if got := ToHTML(in); got != want {
					t.Errorf("got %q", got)
				}
			}
		})
	}
	wait.Wait()
}
