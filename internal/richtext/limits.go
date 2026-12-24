package richtext

import (
	"bytes"
	"time"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
)

// Any person who can write to a project decides what a conversion reads. These
// limits keep its time and memory in proportion to the size of the text. Past
// a limit the text loses formatting and never words.
const (
	// A longer text is not parsed at all: some costs of a parser grow with the
	// square of a text.
	maxText = 256 << 10
	// The same for stored HTML, which is mostly tags.
	maxHTML = 4 * maxText
	// The cells of all tables with those that the parser adds to short rows, as
	// each costs memory.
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
	// A byte of an address that links repeat, as it costs memory in the output.
	repeatSteps = 32
	// All parses of a text that a caller writes: more than a read uses for one
	// parse, so that what was read can be written.
	writeSteps = 1 << 30
)

// maxTime is the time of one conversion, for the costs that the steps do not
// know. Only a test changes it.
var maxTime = 3 * time.Second

// readSteps bounds a search for a short form of a stored text. An ordinary
// document needs a few parses of each of its parts, which is linear in its size.
func readSteps(document string) int {
	return 800 * (len(document) + 4<<10)
}

// work is what one conversion may still do.
type work struct {
	left int
	end  time.Time
	// What the last parse found.
	cells       int
	definitions []definition
}

func newWork(steps int) work { return work{left: steps, end: time.Now().Add(maxTime)} }

var workKey = parser.NewContextKey()

func workOf(pc parser.Context) *work { return pc.Get(workKey).(*work) }

func (w *work) done() bool { return w.left < 0 || time.Now().After(w.end) }

// spend ends the conversion when no steps or no time is left. A parser has no
// other way to stop, and render recovers.
func (w *work) spend(steps int) {
	if w.left -= steps; w.done() {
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
	w.cells, w.definitions = 0, nil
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

// container stops at the level that would be refused, and looks at the time for
// each line that a list or quote reads again.
type container struct{ parser.BlockParser }

func (c container) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if len(pc.OpenedBlocks()) > maxDepth {
		panic("too many levels")
	}
	workOf(pc).spend(0)
	return c.BlockParser.Open(parent, reader, pc)
}

func (c container) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	workOf(pc).spend(0)
	return c.BlockParser.Continue(node, reader, pc)
}

// paragraph counts the cells that the transformer of tables will make: each row
// gets as many as the delimiter row has. It must run before it.
type paragraph struct{}

func (paragraph) Transform(node *ast.Paragraph, reader text.Reader, pc parser.Context) {
	w := workOf(pc)
	w.spend(0)
	lines := node.Source()
	columns := 0
	for _, line := range lines {
		if row := bytes.TrimSpace(line.Bytes(reader.Source())); len(bytes.Trim(row, "|:- \t")) == 0 {
			columns = max(columns, bytes.Count(row, []byte("|"))+1)
		}
	}
	if w.cells += len(lines) * columns; columns > 1 && w.cells > maxCells {
		panic("too many cells")
	}
}

// span looks at the time for each sign: a link reads back to its "[", and a code
// span without an end reads the whole rest of the block.
type span struct{ parser.InlineParser }

func (s span) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	workOf(pc).spend(0)
	return s.InlineParser.Parse(parent, block, pc)
}

func (s span) CloseBlock(parent ast.Node, block text.Reader, pc parser.Context) {
	if c, ok := s.InlineParser.(parser.CloseBlocker); ok {
		c.CloseBlock(parent, block, pc)
	}
}
