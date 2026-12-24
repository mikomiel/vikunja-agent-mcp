package richtext

import (
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// tree builds the nodes of a stored description. It takes the few rules of HTML
// that such a text needs and not html.Parse, which repeats each open <b> in
// every later paragraph: a small text could fill the memory.
type tree struct {
	open []level // the body first
	// marks has the marks that go on. A mark ends at the edge of a block, and
	// starts again with the next text: Markdown has no mark around a block.
	marks []string
}

// level is an open element, the number of marks that were on at its start, and
// the signs of the marks that are open in it, such as "|**||~~|".
type level struct {
	*html.Node
	marks int
	signs string
}

func element(name string) *html.Node { return &html.Node{Type: html.ElementNode, Data: name} }

func parse(document string) *html.Node {
	body := element("body")
	t := tree{open: []level{{Node: body}}}
	z := html.NewTokenizer(strings.NewReader(document))
	var hidden hiding
	for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
		token := z.Token()
		if hidden.hides(z, kind, token) {
			continue
		}
		switch kind {
		case html.TextToken:
			t.text(token.Data)
		case html.StartTagToken, html.SelfClosingTagToken:
			t.start(token)
		case html.EndTagToken:
			t.end(token.Data)
		}
	}
	holdsBlock(body)
	tidy(body, 0)
	return body
}

func (t *tree) top() *html.Node { return t.open[len(t.open)-1].Node }

// cut closes the elements from the n-th on. The marks of a cell end with it.
func (t *tree) cut(n int) {
	for _, l := range slices.Backward(t.open[n:]) {
		if l.Data == "td" || l.Data == "th" || l.Data == "caption" {
			t.marks = t.marks[:min(l.marks, len(t.marks))]
		}
	}
	t.open = t.open[:n]
}

// resume opens the marks that go on and are not open.
func (t *tree) resume() {
	for _, name := range t.marks {
		sign := "|" + marks[name] + "|"
		if signs := t.open[len(t.open)-1].signs; !strings.Contains(signs, sign) {
			t.push(element(name))
			t.open[len(t.open)-1].signs = signs + sign
		}
	}
}

func (t *tree) text(s string) {
	if t.top().Data == "pre" && t.top().FirstChild == nil {
		s = strings.TrimPrefix(s, "\n") // it belongs to the tag
	}
	if strings.TrimSpace(s) != "" {
		t.resume()
	}
	t.top().AppendChild(&html.Node{Type: html.TextNode, Data: strings.ReplaceAll(s, "\x00", "")})
}

// empty elements have no content and no end tag.
var empty = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true,
	"input": true, "link": true, "meta": true, "param": true, "source": true, "track": true, "wbr": true,
}

// closes names the open elements that a start tag ends when they stand inside the last of within.
var closes = map[string]struct{ names, within []string }{
	"li": {[]string{"li", "p"}, []string{"ul", "ol", "blockquote", "table"}},
	"dt": {[]string{"dt", "dd", "p"}, []string{"dl", "blockquote", "table"}},
	"dd": {[]string{"dt", "dd", "p"}, []string{"dl", "blockquote", "table"}},
	"tr": {[]string{"caption", "colgroup", "tr"}, []string{"table"}},
	"td": {[]string{"caption", "colgroup", "td", "th"}, []string{"table"}},
	"th": {[]string{"caption", "colgroup", "td", "th"}, []string{"table"}},
	"a":  {[]string{"a"}, []string{"table"}},
}

var headings = []string{"h1", "h2", "h3", "h4", "h5", "h6"}

func (t *tree) start(token html.Token) {
	name := token.Data
	switch {
	case dropped[name]:
		return
	case marks[name] != "":
		if len(t.marks) < maxMarks {
			t.marks = append(t.marks, name)
		}
		return
	}
	rule, ok := closes[name]
	switch {
	case ok:
	case rowGroups[name], name == "caption", name == "colgroup":
		rule.names, rule.within = []string{"caption", "colgroup", "thead", "tbody", "tfoot", "tr"}, []string{"table"}
	case blockTags[name]:
		rule.names, rule.within = []string{"p"}, []string{"table"}
	}
	end := len(t.open)
	for i := end - 1; i > 0 && !slices.Contains(rule.within, t.open[i].Data); i-- {
		if slices.Contains(rule.names, t.open[i].Data) {
			end = i
		}
	}
	if blockTags[name] {
		for i := end - 1; i > 0 && !blockTags[t.open[i].Data]; i-- {
			if marks[t.open[i].Data] != "" {
				end = i
			}
		}
	}
	if slices.Contains(headings, name) && slices.Contains(headings, t.open[end-1].Data) {
		end--
	}
	// Below the limit an element stands next to the one it would be in.
	t.cut(min(end, maxDepth))
	if around := t.top().Data; (name == "td" || name == "th") && (around == "table" || rowGroups[around]) {
		t.push(element("tr"))
	}
	if !blockTags[name] {
		t.resume()
	}
	n := element(name)
	n.Attr = token.Attr
	if empty[name] {
		t.top().AppendChild(n)
		return
	}
	t.push(n)
}

func (t *tree) push(n *html.Node) {
	t.top().AppendChild(n)
	t.open = append(t.open, level{n, len(t.marks), t.open[len(t.open)-1].signs})
}

// end closes the last open element of a name. The end of an inline element ends
// no block, and nothing in a cell ends what is around the table. A lone "</br>"
// is a line break and a lone "</p>" an empty paragraph.
func (t *tree) end(name string) {
	mark := marks[name]
	if mark != "" {
		for i, open := range slices.Backward(t.marks) {
			if open == name {
				t.marks = slices.Delete(t.marks, i, i+1)
				break
			}
		}
		// The same mark around this one goes on, and so does its element.
		if slices.ContainsFunc(t.marks, func(open string) bool { return marks[open] == mark }) {
			return
		}
	}
	heading := slices.Contains(headings, name)
	for i := len(t.open) - 1; i > 0; i-- {
		around := t.open[i].Data
		if around == name || mark != "" && marks[around] == mark || heading && slices.Contains(headings, around) {
			t.cut(i)
			return
		}
		if around == "table" || blockTags[around] && !blockTags[name] {
			break
		}
	}
	switch name {
	case "br":
		t.start(html.Token{Data: name})
	case "p":
		t.start(html.Token{Data: name})
		t.cut(len(t.open) - 1)
	}
}

// holdsBlock reports a block inside n. An inline element that holds one is
// renamed to a block, so that nobody has to look below a node again. DataAtom
// keeps its name.
func holdsBlock(n *html.Node) bool {
	holds := false
	for c := range n.ChildNodes() {
		if c.Type != html.ElementNode {
			continue
		}
		if holdsBlock(c) && !blockTags[c.Data] {
			c.DataAtom, c.Data = atom.Lookup([]byte(c.Data)), "div"
		}
		holds = holds || blockTags[c.Data]
	}
	return holds
}

var marks = map[string]string{
	"strong": "**", "b": "**", "em": "*", "i": "*", "s": "~~", "del": "~~", "strike": "~~",
}

func markOf(n *html.Node) string {
	if n == nil || n.Type != html.ElementNode {
		return ""
	}
	return marks[n.Data]
}

func isText(n *html.Node) bool { return n != nil && n.Type == html.TextNode }

// tidy removes structure that Markdown cannot say: two of the same mark side by
// side, as "**a****b**" means something else, and lists and quotes beyond maxIndent.
// It joins the texts around a tag that was ignored.
func tidy(n *html.Node, indent int) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		inside := indent
		mark := markOf(c)
		switch {
		case c.Type != html.ElementNode:
			if isText(c.NextSibling) {
				var b strings.Builder
				for b.WriteString(c.Data); isText(c.NextSibling); n.RemoveChild(c.NextSibling) {
					b.WriteString(c.NextSibling.Data)
				}
				c.Data = b.String()
			}
			continue
		case mark != "":
			for next := c.NextSibling; markOf(next) == mark; next = c.NextSibling {
				for child := next.FirstChild; child != nil; child = next.FirstChild {
					next.RemoveChild(child)
					c.AppendChild(child)
				}
				n.RemoveChild(next)
			}
		case c.Data == "ol":
			inside += len(strconv.Itoa(startOf(c)))
			fallthrough
		case c.Data == "ul", c.Data == "blockquote",
			c.Data == "li" && n.Data != "ul" && n.Data != "ol": // it is read as a list of its own
			inside += len("- ")
			if inside > maxIndent {
				c.Data = "div"
			}
		}
		tidy(c, inside)
	}
}
