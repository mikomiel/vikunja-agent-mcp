package richtext

import (
	"cmp"
	"iter"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// piece is a part of the Markdown of one block: syntax that the reader wrote,
// or text of the document, which must stay text. In the pieces of a block a
// line break is the first byte of its piece.
type piece struct {
	s       string
	literal bool
	// mark is set on the two pieces that open and close one formatting.
	mark *html.Node
	// code is the content of a code span, kept to join spans that touch.
	code string
}

type block struct {
	pieces []piece
	// interrupts says that the block may follow a paragraph line directly.
	interrupts bool
	// open says that the block ends in a list item without content.
	open bool
	// Two neighbours of one kind need a blank line between them, and two lists
	// also two different markers, or they read as one.
	kind   string
	marker byte
}

func syntax(s string) piece  { return piece{s: s} }
func literal(s string) piece { return piece{s: s, literal: true} }

func joined(pieces []piece) string {
	var b strings.Builder
	for _, p := range pieces {
		b.WriteString(p.s)
	}
	return b.String()
}

// reader turns the tree of a stored description into Markdown.
type reader struct {
	// stored has the attachment images of the description: the Markdown is
	// judged as WriteOver will read it.
	stored map[string]string
	// Formatting and backslashes have a limit each: losing a mark is worse
	// than one backslash too many.
	marks, slashes work
	// lead is the marker in front of the next paragraph, which decides what its
	// first signs mean: "[x] a" in an item is a task box, and "1. a" after a box is text.
	lead string
}

// ToMarkdown reads stored HTML, from the web editor too. Formatting that
// Markdown cannot say is lost and the text is not. Of a document beyond the limits
// only the words and lines are read.
func ToMarkdown(document string) string {
	if len(document) > maxText {
		if text := Plain(document); len(text) > maxText || len(document) > maxHTML {
			return text
		}
	}
	steps := newWork(readSteps(document))
	r := &reader{stored: storedImages(document), marks: steps, slashes: steps}
	var whole []piece
	for i, b := range r.blocks(nil, parse(document).ChildNodes()) {
		if i > 0 {
			whole = append(whole, syntax("\n"), syntax("\n"))
		}
		whole = append(whole, b.pieces...)
	}
	// A definition in one block makes a link of a text in another one.
	// Without steps of its own this look would put back every backslash.
	r.slashes = steps
	return joined(r.escape("", whole, ""))
}

// plainMarks are the elements beyond marks that only format words.
var plainMarks = map[string]bool{"a": true, "code": true, "span": true, "u": true}

// formats reports whether an element only formats words.
func formats(name string) bool { return marks[name] != "" || plainMarks[name] }

// FirstHeading returns the words of the heading that a stored text starts with. It returns nothing for a
// text that starts in another way, or whose heading holds more than formatted words, such as a mention or
// an image. Empty paragraphs and headings before it do not count, as in ToMarkdown.
func FirstHeading(document string) string {
	z := html.NewTokenizer(strings.NewReader(document))
	var b strings.Builder
	var hidden hiding
	inside := false
	for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
		token := z.Token()
		if hidden.hides(z, kind, token) {
			continue
		}
		heading := slices.Contains(headings, token.Data)
		opens := kind == html.StartTagToken || kind == html.SelfClosingTagToken
		switch {
		case kind == html.TextToken && inside:
			b.WriteString(token.Data)
		case kind == html.TextToken && strings.TrimSpace(token.Data) != "":
			return ""
		case opens && !inside:
			switch {
			case heading:
				inside = true
			case token.Data != "p" && token.Data != "div" && token.Data != "br" && !formats(token.Data):
				return ""
			}
		case inside && (heading && (kind == html.EndTagToken || opens)):
			if title := strings.TrimSpace(b.String()); title != "" {
				return title
			}
			inside = opens
			b.Reset()
		case inside && (blockTags[token.Data] || token.Data == "br"):
			b.WriteByte(' ')
		case inside && opens && !formats(token.Data):
			return ""
		}
	}
	return strings.TrimSpace(b.String())
}

// HeadedParagraphs returns the words of a stored text that is a heading and then paragraphs, one string for
// each. It returns nothing for a text with anything else: a quotation, a list, a code block, a mention or an
// image. Empty blocks do not count.
func HeadedParagraphs(document string) []string {
	var found []string
	for block := range parse(document).ChildNodes() {
		words, only := formatted(block)
		switch name := tag(block); {
		case block.Type == html.CommentNode || only && words == "" && name != "br":
		case only && len(found) == 0 && slices.Contains(headings, name), only && len(found) > 0 && name == "p":
			found = append(found, words)
		default:
			return nil
		}
	}
	return found
}

// formatted returns the words of a node, and whether it holds only words that are at most formatted.
func formatted(n *html.Node) (string, bool) {
	var b strings.Builder
	only := true
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			b.WriteString(n.Data)
		case n.Type == html.CommentNode:
		case n.Data == "br":
			b.WriteByte('\n')
		case !formats(n.Data):
			only = false
		}
		for child := range n.ChildNodes() {
			walk(child)
		}
	}
	if n.Type == html.ElementNode && (n.Data == "p" || slices.Contains(headings, n.Data)) {
		for child := range n.ChildNodes() {
			walk(child)
		}
	} else {
		walk(n)
	}
	return strings.TrimSpace(b.String()), only
}

// Plain returns the text of a document, with a line break at the edge of each
// block. Mentions and the names of images are text too.
func Plain(document string) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(document))
	var hidden hiding
	for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
		token := z.Token()
		switch {
		case hidden.hides(z, kind, token):
		case kind == html.TextToken:
			b.WriteString(token.Data)
		case blockTags[token.Data], token.Data == "br":
			b.WriteByte('\n')
		case token.Data == "mention-user" && kind != html.EndTagToken:
			b.WriteString("@" + attr(&html.Node{Attr: token.Attr}, "data-id"))
		case token.Data == "img":
			b.WriteString(attr(&html.Node{Attr: token.Attr}, "alt"))
		}
	}
	return strings.TrimLeft(strings.TrimSpace("x" + emptyLines.ReplaceAllString(b.String(), "\n\n"))[1:], "\n")
}

var emptyLines = regexp.MustCompile(`[^\S\n]*\n(?:[^\S\n]*\n)+`)

// same reports that two texts give the same HTML, and false when no work is left to prove it.
func (r *reader) same(a, b string) bool {
	one, ok := render(a, writer{}, &r.marks)
	other, also := render(b, writer{}, &r.marks)
	return ok && also && one == other
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

// tag is the name of an element, and empty for a text that is the same word.
func tag(n *html.Node) string {
	if n.Type != html.ElementNode {
		return ""
	}
	return n.Data
}

var blockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "caption": true,
	"center": true, "dd": true, "details": true, "dialog": true, "dir": true, "div": true,
	"dl": true, "dt": true, "fieldset": true, "figcaption": true, "figure": true,
	"footer": true, "form": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "header": true, "hr": true, "li": true, "main": true,
	"menu": true, "nav": true, "ol": true, "p": true, "pre": true, "section": true,
	"summary": true, "table": true, "tbody": true, "td": true, "tfoot": true, "th": true,
	"thead": true, "tr": true, "ul": true,
}

// dropped elements hold no text of the document.
var dropped = map[string]bool{
	"script": true, "style": true, "template": true, "iframe": true, "object": true,
	"noscript": true, "input": true, "head": true, "title": true,
}

// hiding follows the tokens of a document through its dropped elements.
type hiding struct {
	// The dropped element that is open, and how many of its name are.
	name  string
	depth int
	// How many <svg> and <math> are open. Only there does "<x/>" close x.
	foreign int
}

// hides reports whether the token belongs to a dropped element. z is the
// tokenizer that gave the token.
func (h *hiding) hides(z *html.Tokenizer, kind html.TokenType, token html.Token) bool {
	opens := kind == html.StartTagToken || kind == html.SelfClosingTagToken
	foreign := token.Data == "svg" || token.Data == "math"
	if kind == html.SelfClosingTagToken && (foreign || h.foreign > 0) {
		// Closed where it stands, so no raw text follows either.
		z.NextIsNotRawText()
		opens = false
	}
	switch {
	case foreign && opens:
		h.foreign++
	case foreign && kind == html.EndTagToken && h.foreign > 0:
		h.foreign--
	}
	switch {
	case h.depth > 0:
		if token.Data == h.name && opens {
			h.depth++
		} else if token.Data == h.name && kind == html.EndTagToken {
			h.depth--
		}
		return true
	// An input has no content, and a browser ignores a head in a body.
	case opens && dropped[token.Data] && token.Data != "input" && token.Data != "head":
		h.name, h.depth = token.Data, 1
		return true
	}
	return false
}

func only(n *html.Node) iter.Seq[*html.Node] { return slices.Values([]*html.Node{n}) }

func isBlock(n *html.Node) bool { return n.Type == html.ElementNode && blockTags[n.Data] }

// blocks reads nodes and adds them to out. Inline neighbours make one paragraph.
func (r *reader) blocks(out []block, nodes iter.Seq[*html.Node]) []block {
	var run []piece
	flush := func() {
		text := trimmed(run)
		run = nil
		if len(text) == 0 {
			return
		}
		lead := r.lead
		r.lead = ""
		if p := r.run(lead, text, ""); len(p) > 0 {
			out = append(out, block{pieces: lines(p), kind: "p"})
		}
	}
	for c := range nodes {
		if !isBlock(c) {
			run = r.inline(run, c)
			continue
		}
		flush()
		switch c.Data {
		case "h1", "h2", "h3", "h4", "h5", "h6":
			title := oneLine(r.flat(nil, c))
			if len(title) == 0 {
				continue
			}
			level := strings.Repeat("#", int(c.Data[1]-'0')) + " "
			title = append([]piece{syntax(level)}, r.run(level, title, "")...)
			out = append(out, block{pieces: title, interrupts: true})
		case "ul", "ol", "li":
			avoid := byte(0)
			if len(out) > 0 {
				avoid = out[len(out)-1].marker
			} else if len(r.lead) >= 2 && r.lead[len(r.lead)-1] == ' ' {
				// Avoid the parent marker on the same line, or three empty
				// nested items ("- - - ") read as a thematic break.
				avoid = r.lead[len(r.lead)-2]
			}
			items := c.ChildNodes()
			if c.Data == "li" {
				items = only(c)
			}
			if list := r.list(c, items, avoid); len(list.pieces) > 0 {
				out = append(out, list)
			}
		case "blockquote":
			// The line break that indented needs before the first line is cut again.
			quoted := indented(slices.Insert(join(r.blocks(nil, c.ChildNodes())), 0, syntax("\n")), "> ")
			quoted[0].s = quoted[0].s[1:]
			out = append(out, block{pieces: quoted, interrupts: true, kind: "quote"})
		case "pre":
			out = append(out, code(c))
		case "hr":
			out = append(out, block{pieces: []piece{syntax("---")}})
		case "table":
			out = r.table(out, c)
		default:
			out = r.blocks(out, c.ChildNodes())
		}
	}
	flush()
	return out
}

// join puts a blank line between blocks, or only a line break before a block
// that may interrupt a paragraph, which keeps a list item tight.
func join(bs []block) []piece {
	if len(bs) == 1 {
		return bs[0].pieces
	}
	var out []piece
	for i, b := range bs {
		if i > 0 {
			sep := "\n\n"
			if b.interrupts && (b.kind == "" || b.kind != bs[i-1].kind) {
				sep = "\n"
			}
			switch {
			case b.kind == "list" && len(strings.Fields(firstLine(b.pieces))) == 1:
				// An empty first item would read as the underline of a heading.
				sep = "\n\n"
			case bs[i-1].open:
				// Goldmark ends the list around an empty item at a blank line.
				sep = "\n"
			}
			for range sep {
				out = append(out, syntax("\n"))
			}
		}
		out = append(out, b.pieces...)
	}
	return out
}

func firstLine(pieces []piece) string {
	end := slices.IndexFunc(pieces, func(p piece) bool { return strings.HasPrefix(p.s, "\n") })
	if end < 0 {
		end = len(pieces)
	}
	return joined(pieces[:end])
}

// lines cuts pieces so that each line break starts one.
func lines(pieces []piece) []piece {
	var out []piece
	for _, p := range pieces {
		for p.s != "" {
			end := strings.IndexByte(p.s[1:], '\n') + 1
			if end == 0 {
				break
			}
			out = append(out, piece{s: p.s[:end], literal: p.literal})
			p.s = p.s[end:]
		}
		out = append(out, p)
	}
	return out
}

// indented puts prefix before every line but the first, in place: a copy for
// each level of a list would cost too much. An empty line gets no space at its end.
func indented(pieces []piece, prefix string) []piece {
	for i, p := range pieces {
		switch {
		case p.literal || !strings.HasPrefix(p.s, "\n"):
		case p.s == "\n" && (i+1 == len(pieces) || strings.HasPrefix(pieces[i+1].s, "\n")):
			pieces[i].s += strings.TrimRight(prefix, " ")
		default:
			pieces[i].s = "\n" + prefix + p.s[1:]
		}
	}
	return pieces
}

// maxNumber is the last number that starts a list item in CommonMark.
const maxNumber = 999999999

func startOf(n *html.Node) int {
	if start, err := strconv.Atoi(attr(n, "start")); err == nil && start >= 0 && start <= maxNumber {
		return start
	}
	return 1
}

// list writes a list with another marker than avoid, the one just used.
func (r *reader) list(n *html.Node, items iter.Seq[*html.Node], avoid byte) block {
	var out []piece
	number := startOf(n)
	interrupts := n.Data != "ol" || number == 1
	mark, other := byte('-'), byte('*')
	if n.Data == "ol" {
		mark, other = '.', ')'
	}
	if mark == avoid {
		mark = other
	}
	open := false
	for c := range items {
		if c.Type != html.ElementNode && strings.TrimSpace(c.Data) == "" {
			continue
		}
		marker := string(mark) + " "
		if n.Data == "ol" {
			marker = strconv.Itoa(number) + marker
			number = min(number+1, maxNumber)
		}
		content := only(c)
		if tag(c) == "li" {
			content = c.ChildNodes()
		}
		task := strings.EqualFold(attr(c, "data-type"), "taskItem")
		r.lead = marker
		if task {
			r.lead += "[ ] "
		}
		parts := r.blocks(nil, content)
		r.lead = ""
		pieces := join(parts)
		if task {
			box := []piece{syntax("[ ]"), syntax(" ")}
			if strings.EqualFold(attr(c, "data-checked"), "true") {
				box[0].s = "[x]"
			}
			// Only a paragraph may stand on the line of the box.
			if len(parts) > 0 && parts[0].kind != "p" {
				box[1].s = "\n"
			}
			pieces = append(box, pieces...)
		}
		open = len(pieces) == 0 || len(parts) > 0 && parts[len(parts)-1].open
		pieces = slices.Insert(indented(pieces, strings.Repeat(" ", len(marker))), 0, syntax(marker))
		if out == nil {
			out = pieces // most of the text of a deep list, which is not copied again
		} else {
			out = append(append(out, syntax("\n")), pieces...)
		}
	}
	return block{pieces: out, interrupts: interrupts, open: open, kind: "list", marker: mark}
}

// textContent is the text of code, where a break and the edges of a block are line breaks.
func textContent(n *html.Node) string {
	var b strings.Builder
	edge := false
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode && n.Data != "":
			if edge && b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") && n.Data[0] != '\n' {
				b.WriteByte('\n')
			}
			edge = false
			b.WriteString(n.Data)
		case n.Data == "br":
			b.WriteByte('\n')
		default:
			edge = edge || isBlock(n)
			for c := range n.ChildNodes() {
				walk(c)
			}
			edge = edge || isBlock(n)
		}
	}
	walk(n)
	return b.String()
}

func longestRun(s string, c rune) int {
	longest, run := 0, 0
	for _, r := range s {
		if r == c {
			run++
		} else {
			run = 0
		}
		longest = max(longest, run)
	}
	return longest
}

// languageOf returns the language that the class of an element names.
func languageOf(n *html.Node) string {
	for word := range strings.FieldsSeq(attr(n, "class")) {
		if name, ok := strings.CutPrefix(word, "language-"); ok {
			return name
		}
	}
	return ""
}

func code(n *html.Node) block {
	language := languageOf(n)
	// A mark around the block stands between the pre and its code. A part of
	// the code can have a language of its own, which is not the one of the block.
	for c := n.FirstChild; c != nil; c = c.FirstChild {
		if tag(c) == "code" || c.DataAtom == atom.Code {
			language = cmp.Or(languageOf(c), language)
			break
		}
	}
	content := strings.TrimSuffix(textContent(n), "\n")
	mark := '`'
	if strings.ContainsRune(language, '`') {
		mark = '~'
	}
	fence := strings.Repeat(string(mark), max(3, longestRun(content, mark)+1))
	if content != "" {
		content += "\n"
	}
	return block{pieces: lines([]piece{syntax(fence + language + "\n" + content + fence)}), interrupts: true}
}

// flat adds the content of n to one run of inline pieces, blocks inside it
// parted by a space.
func (r *reader) flat(out []piece, n *html.Node) []piece {
	for c := range n.ChildNodes() {
		if isBlock(c) {
			out = append(r.flat(append(out, syntax(" ")), c), syntax(" "))
		} else {
			out = r.inline(out, c)
		}
	}
	return out
}

// oneLine turns line breaks into spaces.
func oneLine(pieces []piece) []piece {
	for i := range pieces {
		pieces[i].s = strings.ReplaceAll(pieces[i].s, "\n", " ")
	}
	return trimmed(pieces)
}

var rowGroups = map[string]bool{"thead": true, "tbody": true, "tfoot": true}

// table adds a table to out, and before it as paragraphs its captions and what
// stands between the cells. The first row is the header: Markdown has no table
// without one. A short row stays short, as filling it could cost more memory
// than there is.
func (r *reader) table(out []block, n *html.Node) []block {
	var rows [][][]piece
	width := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		var cells [][]piece
		for c := range n.ChildNodes() {
			switch name := tag(c); {
			case rowGroups[name], name == "colgroup", name == "tr":
				walk(c)
			case n.Data == "tr" && (name == "td" || name == "th"):
				cells = append(cells, r.cell(c))
			case name == "caption":
				out = r.blocks(out, c.ChildNodes())
			default:
				out = r.blocks(out, only(c))
			}
		}
		if n.Data == "tr" {
			width = max(width, len(cells))
			rows = append(rows, cells)
		}
	}
	walk(n)
	if width == 0 {
		return out
	}
	var pieces []piece
	for i, cells := range rows {
		pieces = append(pieces, syntax("|"))
		for _, cell := range cells {
			pieces = append(append(append(pieces, syntax(" ")), cell...), syntax(" |"))
		}
		if i == 0 {
			pieces = append(pieces, syntax(strings.Repeat("  |", width-len(cells))), syntax("\n|"+strings.Repeat(" --- |", width)))
		}
		if i < len(rows)-1 {
			pieces = append(pieces, syntax("\n"))
		}
	}
	return append(out, block{pieces: pieces})
}

func (r *reader) cell(n *html.Node) []piece {
	content := oneLine(r.flat(nil, n))
	for i := range content {
		// A pipe in syntax, a code span, would end the cell.
		if !content[i].literal {
			content[i].s = strings.ReplaceAll(content[i].s, "|", `\|`)
			content[i].code = strings.ReplaceAll(content[i].code, "|", `\|`)
		}
	}
	after := " |"
	if strings.Contains(joined(content), "|") {
		after += "\n| --- |" // only a table reads it in another way than a paragraph
	}
	return r.run("| ", content, after)
}

// trimmed drops the white space around the pieces and around line breaks, in place.
func trimmed(pieces []piece) []piece {
	out := pieces[:0]
	atStart := true
	for _, p := range pieces {
		if atStart {
			p.s = strings.TrimLeft(p.s, " \n")
		}
		if p.s == "" {
			continue
		}
		if strings.HasPrefix(p.s, "\n") {
			out = trimRight(out, " ")
		}
		atStart = strings.HasSuffix(p.s, "\n")
		out = append(out, p)
	}
	return trimRight(out, " \n")
}

func trimRight(pieces []piece, cut string) []piece {
	for len(pieces) > 0 {
		last := &pieces[len(pieces)-1]
		if last.s = strings.TrimRight(last.s, cut); last.s != "" {
			break
		}
		pieces = pieces[:len(pieces)-1]
	}
	return pieces
}

// breaks is white space with a line break in it.
var breaks = regexp.MustCompile(` *[\n\r\t\f][ \n\r\t\f]*`)

// collapse turns white space with a line break in it into one space.
func collapse(s string) string { return breaks.ReplaceAllString(s, " ") }

// inline adds an inline node to out.
func (r *reader) inline(out []piece, n *html.Node) []piece {
	switch {
	case n.Type == html.TextNode:
		return append(out, literal(collapse(n.Data)))
	case n.Data == "br":
		return append(out, syntax("\n"))
	case n.Data == "code":
		return append(out, codeSpan(textContent(n))...)
	case n.Data == "img":
		return append(out, image(n)...)
	case n.Data == "mention-user":
		return append(out, literal("@"+attr(n, "data-id")))
	}
	start := len(out)
	for c := range n.ChildNodes() {
		out = r.inline(out, c)
	}
	switch {
	case n.Data == "a":
		return append(out[:start], r.link(n, slices.Clone(out[start:]))...)
	case marks[n.Data] != "":
		return append(out[:start], marked(n, marks[n.Data], slices.Clone(out[start:]))...)
	}
	return out
}

// marked puts mark around inner, with the white space outside. Whether
// CommonMark reads it as formatting is checked for the whole block.
func marked(n *html.Node, mark string, inner []piece) []piece {
	all := joined(inner)
	body := strings.TrimSpace(all)
	if body == "" {
		return inner
	}
	lead := all[:strings.Index(all, body)]
	tail := all[len(lead)+len(body):]
	out := make([]piece, 0, len(inner)+4)
	if lead != "" {
		out = append(out, syntax(lead))
	}
	out = append(out, piece{s: mark, mark: n})
	out = append(append(out, trimmed(inner)...), piece{s: mark, mark: n})
	if tail != "" {
		out = append(out, syntax(tail))
	}
	return out
}

func codeSpan(content string) []piece {
	content = strings.ReplaceAll(content, "\n", " ")
	if content == "" {
		return nil
	}
	return []piece{codePiece(content)}
}

// codePiece writes content between a number of backticks that it does not hold.
func codePiece(content string) piece {
	code := content
	runs := map[int]bool{}
	for _, r := range strings.FieldsFunc(content, func(r rune) bool { return r != '`' }) {
		runs[len(r)] = true
	}
	n := 1
	for runs[n] {
		n++
	}
	fence := strings.Repeat("`", n)
	padded := strings.HasPrefix(content, " ") && strings.HasSuffix(content, " ") &&
		strings.Trim(content, " ") != ""
	if padded || strings.HasPrefix(content, "`") || strings.HasSuffix(content, "`") {
		content = " " + content + " "
	}
	return piece{s: fence + content + fence, code: code}
}

// fuse makes one code span of spans that touch: side by side their backticks
// would read as the inside of a single span.
func fuse(pieces []piece) []piece {
	out := make([]piece, 0, len(pieces))
	for i := 0; i < len(pieces); i++ {
		if pieces[i].code == "" {
			out = append(out, pieces[i])
			continue
		}
		var code strings.Builder
		for ; i < len(pieces) && (pieces[i].code != "" || pieces[i].s == ""); i++ {
			code.WriteString(pieces[i].code)
		}
		i--
		out = append(out, codePiece(code.String()))
	}
	return out
}

type addressKind int

const (
	linked  addressKind = iota // Markdown may link it
	hidden                     // only the text is left
	spelled                    // the address follows the text
)

// kindOf judges an address as a browser reads it: without tabs, line breaks
// and surrounding control characters.
func kindOf(address string, allowed func(string) bool) (string, addressKind) {
	address = clean(address)
	switch {
	case allowed(address):
		return address, linked
	case address == "" || hasScheme(address, "javascript:", "vbscript:", "data:"):
		return address, hidden
	}
	return address, spelled
}

// clean drops what a browser drops from an address.
func clean(address string) string {
	address = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(address)
	return strings.TrimFunc(address, func(r rune) bool { return r <= ' ' })
}

// markdownURL writes a destination, in angle brackets when it needs them.
func markdownURL(address string) string {
	address = strings.ReplaceAll(address, `\`, `\\`)
	depth := 0
	for _, r := range address {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth < 0 {
			break
		}
	}
	if depth == 0 && !strings.ContainsFunc(address, func(r rune) bool { return r <= ' ' || r == '<' || r == '>' }) {
		return address
	}
	return "<" + strings.NewReplacer("<", `\<`, ">", `\>`).Replace(address) + ">"
}

func (r *reader) link(n *html.Node, inner []piece) []piece {
	address, kind := kindOf(attr(n, "href"), linkAllowed)
	switch kind {
	case hidden:
		return inner
	case spelled:
		return append(inner, literal(" ("+address+")"))
	}
	title := attr(n, "title")
	// An address that is its own text is written once, as an autolink.
	if label := joined(inner); title == "" {
		auto := "<" + label + ">"
		if (label == address || "mailto:"+label == address) &&
			r.same(auto, "["+label+"]("+markdownURL(address)+")") {
			return []piece{syntax(auto)}
		}
	}
	out := append([]piece{syntax("[")}, inner...)
	return append(out, syntax("]("+target(address, title)+")"))
}

// target writes a destination and its title.
func target(address, title string) string {
	if title == "" {
		return markdownURL(address)
	}
	return markdownURL(address) + ` "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(title) + `"`
}

// dataSourceAllowed is what an attachment image of the web editor may hold in
// its data-src: a full address, or a path on the server of the editor.
func dataSourceAllowed(address string) bool {
	return imageAllowed(address) ||
		len(address) > 1 && address[0] == '/' && address[1] != '/' && address[1] != '\\'
}

// storedImages maps the addresses of the attachment images of a stored
// description, as the writer emits them, to what their data-src holds.
func storedImages(document string) map[string]string {
	found := map[string]string{}
	z := html.NewTokenizer(strings.NewReader(document))
	for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		token := z.Token()
		i := slices.IndexFunc(token.Attr, func(a html.Attribute) bool { return a.Key == "data-src" })
		if token.Data != "img" || i < 0 {
			continue
		}
		if address := clean(token.Attr[i].Val); dataSourceAllowed(address) {
			found[encodeURL(address)] = token.Attr[i].Val
		}
	}
	return found
}

func image(n *html.Node) []piece {
	source, allowed := attr(n, "data-src"), dataSourceAllowed
	if source == "" {
		source, allowed = attr(n, "src"), imageAllowed
	}
	alt := literal(collapse(attr(n, "alt")))
	address, kind := kindOf(source, allowed)
	switch kind {
	case hidden:
		return []piece{alt}
	case spelled:
		return []piece{alt, literal(" (" + address + ")")}
	}
	return []piece{syntax("!["), alt, syntax("](" + target(address, attr(n, "title")) + ")")}
}
