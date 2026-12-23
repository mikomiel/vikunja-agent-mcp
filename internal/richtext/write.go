// Package richtext converts between the Markdown that a caller writes and reads
// and the HTML that Vikunja stores, and works on task lists in that HTML.
//
// Markdown is CommonMark with tables, struck text and task lists. Raw HTML is
// text, an entity name is text, and one line break is a line break. The writer
// emits a fixed set of tags and escapes every byte of input, so it does not rely
// on the server to clean HTML.
package richtext

import (
	"bytes"
	"html"
	"slices"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
	exast "github.com/yuin/goldmark/v2/extension/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

// The default parsers without the two for raw HTML. A parser is safe for
// concurrent use.
var markdown = parser.New(
	parser.WithDefaultParsers(false),
	parser.WithBlockParsers(
		util.Prioritized(parser.NewSetextHeadingParser(), 100),
		util.Prioritized(parser.NewThematicBreakParser(), 200),
		util.Prioritized(parser.NewListParser(), 300),
		util.Prioritized(parser.NewListItemParser(), 400),
		util.Prioritized(parser.NewCodeBlockParser(), 500),
		util.Prioritized(parser.NewATXHeadingParser(), 600),
		util.Prioritized(parser.NewFencedCodeBlockParser(), 700),
		util.Prioritized(parser.NewBlockquoteParser(), 800),
		util.Prioritized(parser.NewParagraphParser(), 1000),
	),
	parser.WithInlineParsers(
		util.Prioritized(parser.NewCodeSpanParser(), 100),
		util.Prioritized(parser.NewLinkParser(), 200),
		util.Prioritized(parser.NewAutoLinkParser(), 300),
		util.Prioritized(parser.NewEmphasisParser(), 500),
	),
	parser.WithParagraphTransformers(
		util.Prioritized(parser.LinkReferenceParagraphTransformer, 100),
	),
	parser.WithExtensions(
		extension.NewTableParser(),
		extension.NewStrikethroughParser(),
		extension.NewTaskListItemParser(),
	),
)

// punctuation is what a backslash can escape in CommonMark.
const punctuation = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"

// ToHTML renders the Markdown of a caller.
func ToHTML(markdownText string) string { return readable(markdownText, writer{}) }

// SectionHTML renders the Markdown of a caller as the body of a section under an h3 of this server.
// Its headings go below that heading, and its task items are plain items, because the boxes to tick
// belong to the checklist of the document.
func SectionHTML(markdownText string) string { return readable(markdownText, writer{section: true}) }

// lineEnds normalises the text of a caller before it is read.
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\x00", "\uFFFD")

// readable is render for a description to be stored. The HTML parser refuses a
// document nested too deeply, and what it refuses reads back as bare text, so
// such Markdown is stored as the caller typed it.
func readable(markdownText string, w writer) string {
	out := render(markdownText, w)
	if _, err := fragment(out); err == nil {
		return out
	}
	typed := html.EscapeString(lineEnds.Replace(markdownText))
	return "<p>" + strings.ReplaceAll(typed, "\n", "<br>") + "</p>"
}

// render writes with the settings of w.
func render(markdownText string, w writer) string {
	src := []byte(lineEnds.Replace(markdownText))
	doc := markdown.Parse(src)
	// A refused link stays the text the caller wrote: put a backslash before
	// it and parse again. The writer never emits a refused address, so the
	// bound only limits how far deeply nested input is kept literally.
	for range 8 {
		at := refused(doc, src, w.stored)
		if len(at) == 0 {
			break
		}
		src = escapeAt(src, at)
		doc = markdown.Parse(src)
	}
	w.src = src
	w.children(doc)
	return w.b.String()
}

// escapeAt puts a backslash before each of the positions, which are in order.
func escapeAt(src []byte, at []int) []byte {
	out := make([]byte, 0, len(src)+len(at))
	done := 0
	for _, i := range at {
		out = append(append(out, src[done:i]...), '\\')
		done = i
	}
	return append(out, src[done:]...)
}

// refused returns, in order, where to escape the links, images, autolinks and
// reference definitions whose address is not allowed.
func refused(doc ast.Node, src []byte, stored map[string]string) []int {
	var at []int
	// from marks the first c at or after start.
	from := func(start int, c byte) {
		if start < 0 || start >= len(src) {
			return
		}
		if i := bytes.IndexByte(src[start:], c); i >= 0 {
			at = append(at, start+i)
		}
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link:
			if !linkAllowed(destination(n.Destination, src)) {
				from(n.Pos(), '[')
			}
		case *ast.Image:
			address := destination(n.Destination, src)
			if !imageAllowed(address) && stored[encodeURL(address)] == "" {
				from(n.Pos(), '[')
			}
		case *ast.LinkReferenceDefinition:
			if !linkAllowed(destination(n.Destination, src)) {
				from(n.Pos(), '[')
			}
		case *ast.AutoLink:
			if !linkAllowed(destination(n.Destination, src)) && !n.Destination.IsOwned() {
				at = append(at, n.Destination.Index().Start-1)
			}
		}
		return ast.WalkContinue, nil
	})
	slices.Sort(at)
	return slices.Compact(at)
}

// unescape removes the backslashes of CommonMark. It decodes no entity name.
func unescape(b []byte) string {
	if bytes.IndexByte(b, '\\') < 0 {
		return string(b)
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '\\' && i+1 < len(b) && strings.IndexByte(punctuation, b[i+1]) >= 0 {
			i++
		}
		out = append(out, b[i])
	}
	return string(out)
}

func destination(v text.SingleLineValue, src []byte) string { return unescape(v.Bytes(src)) }

func hasScheme(address string, schemes ...string) bool {
	return slices.ContainsFunc(schemes, func(s string) bool {
		return len(address) > len(s) && strings.EqualFold(address[:len(s)], s)
	})
}

func linkAllowed(address string) bool  { return hasScheme(address, "http:", "https:", "mailto:") }
func imageAllowed(address string) bool { return hasScheme(address, "http:", "https:") }

// encodeURL percent-encodes what may not stand in an address and keeps the
// escapes that are already there.
func encodeURL(address string) string {
	const hex = "0123456789ABCDEF"
	isHex := func(c byte) bool { return strings.IndexByte(hex+"abcdef", c) >= 0 }
	var b strings.Builder
	for i := 0; i < len(address); i++ {
		c := address[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			strings.IndexByte("-._~:/?#[]@!$&'()*+,;=", c) >= 0,
			c == '%' && i+2 < len(address) && isHex(address[i+1]) && isHex(address[i+2]):
			b.WriteByte(c)
		default:
			b.Write([]byte{'%', hex[c>>4], hex[c&15]})
		}
	}
	return b.String()
}

type writer struct {
	src []byte
	// stored has the addresses of the images that keep the data-src form of the web editor.
	stored  map[string]string
	section bool
	b       strings.Builder
}

func (w *writer) text(s string) { w.b.WriteString(html.EscapeString(s)) }

func (w *writer) attribute(name, value string) {
	w.b.WriteString(" " + name + `="`)
	w.text(value)
	w.b.WriteByte('"')
}

func (w *writer) children(n ast.Node) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		w.node(c)
	}
}

func (w *writer) wrap(tag string, n ast.Node) {
	w.b.WriteString("<" + tag + ">")
	w.children(n)
	w.b.WriteString("</" + tag + ">")
}

// plain is the text of an inline subtree, for the alt of an image.
func (w *writer) plain(n ast.Node) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch c := c.(type) {
		case *ast.Text:
			b.WriteString(unescape(c.Value.Bytes(w.src)))
		case *ast.CodeSpan:
			b.WriteString(c.Value.Value(w.src))
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

func (w *writer) node(n ast.Node) {
	switch n := n.(type) {
	case *ast.Text:
		w.text(unescape(n.Value.Bytes(w.src)))
		if n.SoftLineBreak() || n.HardLineBreak() {
			w.b.WriteString("<br>")
		}
	case *ast.Paragraph:
		if w.inTightItem(n) {
			w.children(n)
		} else {
			w.wrap("p", n)
		}
	case *ast.Heading:
		level := n.Level
		if w.section {
			level = min(level+3, 6)
		}
		w.wrap("h"+strconv.Itoa(level), n)
	case *ast.Blockquote:
		w.wrap("blockquote", n)
	case *ast.Emphasis:
		w.wrap("em", n)
	case *ast.Strong:
		w.wrap("strong", n)
	case *exast.Strikethrough:
		w.wrap("s", n)
	case *ast.ThematicBreak:
		w.b.WriteString("<hr>")
	case *ast.CodeSpan:
		w.b.WriteString("<code>")
		w.text(n.Value.Value(w.src))
		w.b.WriteString("</code>")
	case *ast.CodeBlock:
		w.b.WriteString("<pre><code")
		if words := strings.Fields(unescape(n.Info.Bytes(w.src))); len(words) > 0 {
			w.attribute("class", "language-"+words[0])
		}
		w.b.WriteByte('>')
		w.text(string(n.Value.Bytes(w.src)))
		w.b.WriteString("</code></pre>")
	case *ast.List:
		w.list(n)
	case *ast.Link:
		w.link(destination(n.Destination, w.src), unescape(n.Title.Bytes(w.src)), n)
	case *ast.AutoLink:
		address := destination(n.Destination, w.src)
		label := string(n.Label.Bytes(w.src))
		if !linkAllowed(address) {
			w.text(label)
			return
		}
		w.b.WriteString("<a")
		w.attribute("href", encodeURL(address))
		w.b.WriteByte('>')
		w.text(label)
		w.b.WriteString("</a>")
	case *ast.Image:
		address := destination(n.Destination, w.src)
		data := w.stored[encodeURL(address)]
		if data == "" && !imageAllowed(address) {
			w.text(w.plain(n))
			return
		}
		w.b.WriteString("<img")
		if data != "" {
			// The web editor loads an attachment from data-src.
			w.attribute("data-src", data)
			w.attribute("src", "#")
		} else {
			w.attribute("src", encodeURL(address))
		}
		w.attribute("alt", w.plain(n))
		if title := unescape(n.Title.Bytes(w.src)); title != "" {
			w.attribute("title", title)
		}
		w.b.WriteByte('>')
	case *exast.Table:
		w.table(n)
	case *ast.LinkReferenceDefinition:
	default:
		w.children(n)
	}
}

func (w *writer) link(address, title string, n ast.Node) {
	if !linkAllowed(address) {
		w.children(n)
		return
	}
	w.b.WriteString("<a")
	w.attribute("href", encodeURL(address))
	if title != "" {
		w.attribute("title", title)
	}
	w.b.WriteByte('>')
	w.children(n)
	w.b.WriteString("</a>")
}

func (w *writer) inTightItem(n ast.Node) bool {
	item, ok := n.Parent().(*ast.ListItem)
	if !ok {
		return false
	}
	if _, task := extension.TaskStatusOf(item); task && !w.section {
		return false
	}
	list, ok := item.Parent().(*ast.List)
	return ok && list.IsTight
}

// list writes the items of one Markdown list. A task list of the editor holds
// task items only, so a mixed list becomes one HTML list per run of one kind.
func (w *writer) list(n *ast.List) {
	open := ""
	number := n.Start
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		status, task := extension.TaskStatusOf(c)
		box := ""
		if task && w.section {
			task, box = false, "[ ] "
			if status == extension.TaskStatusCompleted {
				box = "[x] "
			}
		}
		tag, start := "ul", "<ul>"
		switch {
		case task:
			start = `<ul data-type="taskList">`
		case n.IsOrdered():
			tag, start = "ol", "<ol>"
			if number != 1 {
				start = `<ol start="` + strconv.Itoa(number) + `">`
			}
		}
		if want := tag + strconv.FormatBool(task); want != open {
			w.closeList(open)
			w.b.WriteString(start)
			open = want
		}
		if !task {
			w.b.WriteString("<li>" + box)
			w.children(c)
			w.b.WriteString("</li>")
		} else {
			w.b.WriteString(`<li data-type="taskItem" data-checked="`)
			w.b.WriteString(strconv.FormatBool(status == extension.TaskStatusCompleted))
			w.b.WriteString(`">`)
			w.children(c)
			w.b.WriteString("</li>")
		}
		number++
	}
	w.closeList(open)
}

func (w *writer) closeList(open string) {
	if open != "" {
		w.b.WriteString("</" + open[:2] + ">")
	}
}

func (w *writer) table(n *exast.Table) {
	w.b.WriteString("<table>")
	body := false
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch c := c.(type) {
		case *exast.TableHeader:
			w.b.WriteString("<thead>")
			w.row("th", c)
			w.b.WriteString("</thead>")
		case *exast.TableBody:
			for r := c.FirstChild(); r != nil; r = r.NextSibling() {
				if !body {
					w.b.WriteString("<tbody>")
					body = true
				}
				w.row("td", r)
			}
		}
	}
	if body {
		w.b.WriteString("</tbody>")
	}
	w.b.WriteString("</table>")
}

func (w *writer) row(cell string, n ast.Node) {
	w.b.WriteString("<tr>")
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		w.wrap(cell, c)
	}
	w.b.WriteString("</tr>")
}
