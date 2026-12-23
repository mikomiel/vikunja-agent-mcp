package richtext

import (
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// piece is a part of the Markdown of one block: syntax that the reader wrote,
// or text of the document, which must stay text.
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

// ToMarkdown reads stored HTML, from the web editor too. Formatting that
// Markdown cannot say is lost and the text is not.
func ToMarkdown(document string) string {
	// The Markdown is judged as WriteOver will read it.
	stored := storedImages(document)
	check := func(m string) string { return render(m, writer{stored: stored}) }
	var out []string
	for _, b := range blocks(parse(document)) {
		out = append(out, escape(b.pieces, check))
	}
	return strings.Join(out, "\n\n")
}

func parse(document string) *html.Node {
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := fragment(document)
	if err != nil {
		// The parser refuses very deep nesting. The text must not get lost, or
		// a caller would write an empty description back.
		nodes = paragraphs(document)
	}
	for _, n := range nodes {
		body.AppendChild(n)
	}
	mergeMarks(body)
	return body
}

// fragment parses a description as the content of a body.
func fragment(document string) ([]*html.Node, error) {
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	return html.ParseFragment(strings.NewReader(document), body)
}

// paragraphs reads the text of a document without its structure.
func paragraphs(document string) []*html.Node {
	var text strings.Builder
	z := html.NewTokenizer(strings.NewReader(document))
	var hidden hiding
	for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
		token := z.Token()
		switch {
		case hidden.hides(z, kind, token):
		case kind == html.TextToken:
			text.WriteString(token.Data)
		case blockTags[token.Data] || token.Data == "br":
			text.WriteByte('\n')
		}
	}
	var out []*html.Node
	for line := range strings.SplitSeq(text.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		p := &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P}
		p.AppendChild(&html.Node{Type: html.TextNode, Data: line})
		out = append(out, p)
	}
	return out
}

var marks = map[string]string{
	"strong": "**", "b": "**", "em": "*", "i": "*", "s": "~~", "del": "~~", "strike": "~~",
}

// mergeMarks joins neighbours of one mark: "**a****b**" means something else.
func mergeMarks(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		mark := ""
		if c.Type == html.ElementNode {
			mark = marks[c.Data]
		}
		for next := c.NextSibling; mark != "" && next != nil &&
			next.Type == html.ElementNode && marks[next.Data] == mark; next = c.NextSibling {
			for child := next.FirstChild; child != nil; child = next.FirstChild {
				next.RemoveChild(child)
				c.AppendChild(child)
			}
			n.RemoveChild(next)
		}
		mergeMarks(c)
	}
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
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

// holdsBlock reports a block inside n. What a dropped element holds is no part
// of the document.
func holdsBlock(n *html.Node) bool {
	if dropped[n.Data] {
		return false
	}
	for c := range n.ChildNodes() {
		if c.Type == html.ElementNode && (blockTags[c.Data] || holdsBlock(c)) {
			return true
		}
	}
	return false
}

// blocks reads the children of n. Inline neighbours make one paragraph.
func blocks(n *html.Node) []block {
	var out []block
	var run []piece
	flush := func() {
		if p := trimmed(run); len(p) > 0 {
			out = append(out, block{pieces: p, kind: "p"})
		}
		run = nil
	}
	for c := range n.ChildNodes() {
		if c.Type != html.ElementNode || !(blockTags[c.Data] || holdsBlock(c)) {
			run = append(run, inline(c)...)
			continue
		}
		flush()
		switch c.Data {
		case "h1", "h2", "h3", "h4", "h5", "h6":
			title := oneLine(flat(c))
			if len(title) == 0 {
				continue
			}
			level := int(c.Data[1] - '0')
			title = append([]piece{syntax(strings.Repeat("#", level) + " ")}, title...)
			out = append(out, block{pieces: title, interrupts: true})
		case "ul", "ol", "li":
			avoid := byte(0)
			if len(out) > 0 {
				avoid = out[len(out)-1].marker
			}
			if c.Data == "li" {
				out = append(out, list(&html.Node{Data: "ul", FirstChild: c, LastChild: c}, avoid))
			} else {
				out = append(out, list(c, avoid))
			}
		case "blockquote":
			quoted := prefixed(join(blocks(c)), "> ", "> ")
			out = append(out, block{pieces: quoted, interrupts: true, kind: "quote"})
		case "pre":
			out = append(out, code(c))
		case "hr":
			out = append(out, block{pieces: []piece{syntax("---")}})
		case "table":
			out = append(out, table(c)...)
		default:
			out = append(out, blocks(c)...)
		}
	}
	flush()
	return out
}

// join puts a blank line between blocks, or only a line break before a block
// that may interrupt a paragraph, which keeps a list item tight.
func join(bs []block) []piece {
	var out []piece
	for i, b := range bs {
		if i > 0 {
			sep := "\n\n"
			if b.interrupts && (b.kind == "" || b.kind != bs[i-1].kind) {
				sep = "\n"
			}
			// An empty first item would read as the underline of a heading.
			first, _, _ := strings.Cut(joined(b.pieces), "\n")
			if b.kind == "list" && len(strings.Fields(first)) == 1 {
				sep = "\n\n"
			}
			out = append(out, syntax(sep))
		}
		out = append(out, b.pieces...)
	}
	return out
}

// prefixed puts first before the first line and rest before every other one.
func prefixed(pieces []piece, first, rest string) []piece {
	out := []piece{syntax(first)}
	for _, p := range pieces {
		for i, line := range strings.Split(p.s, "\n") {
			if i > 0 {
				out = append(out, syntax("\n"), syntax(rest))
			}
			if line != "" {
				q := p
				q.s = line
				out = append(out, q)
			}
		}
	}
	// An empty line keeps no trailing space.
	for i := range out {
		if !out[i].literal && out[i].s == rest && (i+1 == len(out) || out[i+1].s == "\n") {
			out[i].s = strings.TrimRight(rest, " ")
		}
	}
	return out
}

// list writes a list with another marker than avoid, the one just used.
func list(n *html.Node, avoid byte) block {
	var out []piece
	number := 1
	if start, err := strconv.Atoi(attr(n, "start")); err == nil && start >= 0 {
		number = start
	}
	interrupts := n.Data != "ol" || number == 1
	mark, other := byte('-'), byte('*')
	if n.Data == "ol" {
		mark, other = '.', ')'
	}
	if mark == avoid {
		mark = other
	}
	for c := range n.ChildNodes() {
		if c.Type != html.ElementNode {
			continue
		}
		marker := string(mark) + " "
		if n.Data == "ol" {
			marker = strconv.Itoa(number) + marker
			number++
		}
		var parts []block
		if c.Data == "li" {
			parts = blocks(c)
		} else {
			parts = blocks(&html.Node{FirstChild: c, LastChild: c})
		}
		content := join(parts)
		lead := marker
		if strings.EqualFold(attr(c, "data-type"), "taskItem") {
			box := "[ ] "
			if strings.EqualFold(attr(c, "data-checked"), "true") {
				box = "[x] "
			}
			// Only a paragraph may stand on the line of the box.
			if len(parts) > 0 && parts[0].kind != "p" {
				box = strings.TrimRight(box, " ") + "\n"
			}
			content = append([]piece{syntax(box)}, content...)
		}
		if out != nil {
			out = append(out, syntax("\n"))
		}
		out = append(out, prefixed(content, lead, strings.Repeat(" ", len(marker)))...)
	}
	return block{pieces: out, interrupts: interrupts, kind: "list", marker: mark}
}

func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			b.WriteString(n.Data)
		case !dropped[n.Data]:
			for c := range n.ChildNodes() {
				walk(c)
			}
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

func code(n *html.Node) block {
	class := attr(n, "class")
	if c := n.FirstChild; c != nil && c.Data == "code" {
		class += " " + attr(c, "class")
	}
	language := ""
	for word := range strings.FieldsSeq(class) {
		if name, ok := strings.CutPrefix(word, "language-"); ok {
			language = name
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
	return block{pieces: []piece{syntax(fence + language + "\n" + content + fence)}, interrupts: true}
}

// flat is the content of n on one run of inline pieces, blocks inside it
// parted by a space.
func flat(n *html.Node) []piece {
	var out []piece
	for c := range n.ChildNodes() {
		if c.Type == html.ElementNode && (blockTags[c.Data] || holdsBlock(c)) {
			out = append(append(append(out, syntax(" ")), flat(c)...), syntax(" "))
			continue
		}
		out = append(out, inline(c)...)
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

// table returns the captions of a table as paragraphs, then the table. The
// first row is the header: Markdown has no table without one.
func table(n *html.Node) []block {
	var captions []block
	var rows [][][]piece
	width := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := range n.ChildNodes() {
			switch {
			case c.Type != html.ElementNode || dropped[c.Data]:
			case c.Data == "caption":
				captions = append(captions, blocks(c)...)
			case c.Data == "tr":
				var cells [][]piece
				for cell := range c.ChildNodes() {
					if cell.Data != "td" && cell.Data != "th" {
						continue
					}
					content := oneLine(flat(cell))
					for i := range content {
						// A pipe in syntax, a code span, would end the cell.
						if !content[i].literal {
							content[i].s = strings.ReplaceAll(content[i].s, "|", `\|`)
							content[i].code = strings.ReplaceAll(content[i].code, "|", `\|`)
						}
					}
					cells = append(cells, content)
				}
				width = max(width, len(cells))
				rows = append(rows, cells)
			default:
				walk(c)
			}
		}
	}
	walk(n)
	if width == 0 {
		return blocks(n)
	}
	var out []piece
	for i, cells := range rows {
		if i > 0 {
			out = append(out, syntax("\n"))
		}
		out = append(out, syntax("|"))
		for j := range width {
			out = append(out, syntax(" "))
			if j < len(cells) {
				out = append(out, cells[j]...)
			}
			out = append(out, syntax(" |"))
		}
		if i == 0 {
			out = append(out, syntax("\n|"+strings.Repeat(" --- |", width)))
		}
	}
	return append(captions, block{pieces: out})
}

// trimmed drops the white space around the pieces and around line breaks.
func trimmed(pieces []piece) []piece {
	var out []piece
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

// collapse turns white space with a line break in it into one space.
func collapse(s string) string {
	if !strings.ContainsAny(s, "\n\r\t\f") {
		return s
	}
	var b strings.Builder
	space := ""
	for _, r := range s {
		if strings.ContainsRune(" \n\r\t\f", r) {
			space += string(r)
			continue
		}
		flushSpace(&b, space)
		space = ""
		b.WriteRune(r)
	}
	flushSpace(&b, space)
	return b.String()
}

func flushSpace(b *strings.Builder, space string) {
	if strings.ContainsAny(space, "\n\r\t\f") {
		space = " "
	}
	b.WriteString(space)
}

func inline(n *html.Node) []piece {
	switch {
	case n.Type == html.TextNode:
		return []piece{literal(collapse(n.Data))}
	case n.Type != html.ElementNode || dropped[n.Data]:
		return nil
	}
	switch n.Data {
	case "br":
		return []piece{syntax("\n")}
	case "code":
		return codeSpan(textContent(n))
	case "a":
		return link(n)
	case "img":
		return image(n)
	case "mention-user":
		return []piece{literal("@" + attr(n, "data-id"))}
	}
	var inner []piece
	for c := range n.ChildNodes() {
		inner = append(inner, inline(c)...)
	}
	if mark := marks[n.Data]; mark != "" {
		return marked(n, mark, inner)
	}
	return inner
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
	out := []piece{syntax(lead), {s: mark, mark: n}}
	out = append(out, trimmed(slices.Clone(inner))...)
	return append(out, piece{s: mark, mark: n}, syntax(tail))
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
	open := -1 // the code span that has only empty pieces after it
	for _, p := range pieces {
		switch {
		case p.code != "" && open >= 0:
			out[open] = codePiece(out[open].code + p.code)
			continue
		case p.code != "":
			open = len(out)
		case p.s != "":
			open = -1
		}
		out = append(out, p)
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

func link(n *html.Node) []piece {
	var inner []piece
	for c := range n.ChildNodes() {
		inner = append(inner, inline(c)...)
	}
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
			ToHTML(auto) == ToHTML("["+label+"]("+markdownURL(address)+")") {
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
