package richtext

import (
	"bytes"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
)

// Any person who can write to a project decides what a conversion reads. These
// limits keep its time and memory in proportion to the size of the text. Past
// a limit the text loses formatting and never words.
const (
	// A longer text is not parsed at all: some costs of a parser grow with the
	// square of a text, and nobody can count all of them.
	maxText = 256 << 10
	// The cells of a table with those that the parser adds to short rows.
	maxCells = 256 << 10
	// The tree of a text: Go cannot recover from a stack overflow.
	maxDepth = 100
	// The columns that lists and quotes take before each line of a read: a small
	// text could fill the memory with them.
	maxIndent = 18
	// The marks that a read follows at a time, as each text looks at all of them.
	maxMarks = 16

	// A step is about one nanosecond. A parse costs parseSteps and byteSteps for
	// each byte, and signSteps more for one that ends a line or can make a node.
	parseSteps = 1000
	byteSteps  = 4
	signSteps  = 200
	// A cell costs memory, also one that the parser adds to a short row.
	cellSteps = 500
	// A byte of an address that links repeat, as it costs memory in the output.
	repeatSteps = 32
	// All parses of a text that a caller writes: more than a read uses for one
	// parse, so that what was read can be written.
	writeSteps = 1 << 30
)

// readSteps bounds a search for a short form of a stored text. An ordinary
// document needs a few parses of each of its parts, which is linear in its size.
func readSteps(document string) int {
	return 800 * (len(document) + 4<<10)
}

// work counts the steps of one conversion.
type work struct {
	left int
	// The block whose text is parsed, and the lines of its open brackets.
	block    ast.Node
	brackets []int
	// What the last parse found.
	definitions []definition
}

var workKey = parser.NewContextKey()

func workOf(pc parser.Context) *work { return pc.Get(workKey).(*work) }

func (w *work) done() bool { return w.left < 0 }

// spend ends the conversion when no steps are left. A parser has no other way
// to stop, and render recovers.
func (w *work) spend(steps int) {
	if w.left -= steps; w.left < 0 {
		panic("too much work for one text")
	}
}

// busy are the bytes that a parser stops at.
var busy = [256]bool{'\n': true, '*': true, '_': true, '~': true, '`': true, '[': true, ']': true, '<': true}

// parse reads Markdown. It panics like spend for a text nested too deeply.
func (w *work) parse(src []byte) ast.Node {
	signs := 0
	for _, c := range src {
		if busy[c] {
			signs++
		}
	}
	w.spend(parseSteps + byteSteps*len(src) + signSteps*signs)
	w.definitions = nil
	pc := parser.NewContext()
	pc.Set(workKey, w)
	doc := markdown.Parse(src, parser.WithContext(pc))
	if deep(doc) {
		panic("too many levels")
	}
	return doc
}

// deep reports a tree of more than maxDepth levels. It does not recurse.
func deep(doc ast.Node) bool {
	depth := 0
	for n := doc; n != nil; {
		if c := n.FirstChild(); c != nil {
			n = c
			if depth++; depth > maxDepth {
				return true
			}
			continue
		}
		for n != nil && n.NextSibling() == nil {
			n = n.Parent()
			depth--
		}
		if n != nil {
			n = n.NextSibling()
		}
	}
	return false
}

// container stops at the level that would be refused, and counts the lines that
// a list or quote reads again: each level looks at each line and its indent.
type container struct{ parser.BlockParser }

func indent(reader text.Reader) int {
	line, _ := reader.PeekLine()
	return len(line) - len(bytes.TrimLeft(line, " \t"))
}

func (c container) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if len(pc.OpenedBlocks()) > maxDepth {
		panic("too many levels")
	}
	workOf(pc).spend(300 + indent(reader))
	return c.BlockParser.Open(parent, reader, pc)
}

func (c container) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	workOf(pc).spend(50 + indent(reader))
	return c.BlockParser.Continue(node, reader, pc)
}

// paragraph counts what the transformers of tables and definitions do: a table
// has as many cells in each row as its delimiter row, and each definition moves
// the lines after it. It must run before them.
type paragraph struct{}

func (paragraph) Transform(node *ast.Paragraph, reader text.Reader, pc parser.Context) {
	lines := node.Source()
	columns, definitions := 0, 0
	for _, line := range lines {
		row := bytes.TrimSpace(line.Bytes(reader.Source()))
		if bytes.Contains(row, []byte("]:")) { // the label can start in a line before
			definitions++
		}
		if len(bytes.Trim(row, "|:- \t")) == 0 {
			columns = max(columns, bytes.Count(row, []byte("|"))+1)
		}
	}
	if len(lines)*columns > maxCells {
		panic("too many cells")
	}
	workOf(pc).spend(len(lines) * (columns*cellSteps + definitions/8))
}

// span counts the lines that the parsers of links and code spans read again. A
// bracket looks for its label from the start of the block, a "]" reads back to
// its "[", and a code span without an end reads the whole rest of the block.
type span struct{ parser.InlineParser }

func (s span) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	w := workOf(pc)
	if w.block != parent {
		w.block, w.brackets = parent, nil
	}
	source := parent.(ast.BlockNode).Source()
	lines := len(source)
	current, at := block.Position()
	line, _ := block.PeekLine()
	node := s.InlineParser.Parse(parent, block, pc)
	if line[0] == '`' {
		if _, unread := node.(*ast.Text); unread {
			w.spend(16*(lines-current) + (source[lines-1].Stop-at.Start)/4)
		}
		return node
	}
	open := len(w.brackets)
	w.spend((open + current) / 4)
	switch node.(type) {
	case nil, *ast.Link, *ast.Image:
	default: // an open bracket
		w.brackets = append(w.brackets, current)
	}
	if line[0] == ']' && open > 0 {
		w.spend(8 * (current - w.brackets[open-1]))
		w.brackets = w.brackets[:open-1]
	}
	return node
}

func (s span) CloseBlock(parent ast.Node, block text.Reader, pc parser.Context) {
	if c, ok := s.InlineParser.(parser.CloseBlocker); ok {
		c.CloseBlock(parent, block, pc)
	}
}
