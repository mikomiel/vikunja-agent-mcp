package richtext_test

import (
	"fmt"
	"html"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	xhtml "golang.org/x/net/html"

	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
)

// maxText is the size of the longest text that is parsed.
const maxText = 256 << 10

// Each text costs a parser far more than its size, up to minutes, when nothing limits it. The
// bounds leave much room for a busy computer. A longer text is cut to maxText.
func TestCostlyTextStaysCheap(t *testing.T) {
	repeat := strings.Repeat
	table := func(n int) string { return "|" + repeat("a|", n) + "\n|" + repeat("-|", n) + "\n" + repeat("|\n", n) }
	wide := table(6666)
	refused := repeat("[", 100) + "a" + repeat("](x)", 100) // each parse finds one more
	var attributes, spaces strings.Builder
	for i := range 400 {
		fmt.Fprintf(&attributes, "<b a%d>", i)
	}
	for i := range 6000 {
		fmt.Fprintf(&spaces, "<html a%d>", i)
	}
	stored := func(markdown string) string {
		return "<p>" + strings.ReplaceAll(html.EscapeString(markdown), "\n", "<br>") + "</p>"
	}
	convert := map[string]func(string) string{
		"write": richtext.ToHTML,
		"read":  richtext.ToMarkdown,
		"write over": func(s string) string {
			return richtext.WriteOver(s, repeat("- [ ] a\n", 20000))
		},
	}
	for _, c := range []struct{ how, name, in string }{
		{"write", "table with short rows", wide},
		{"write", "table with short rows below the limit", table(500)},
		{"write", "many tables with short rows", repeat(table(500)+"\n", 8)},
		{"write", "links that are refused one after another", repeat("*a", 40000) + repeat("\\", 170000) + "\n" + refused},
		{"write", "marks of two kinds and refused links", repeat("_a ", 50000) + "\n" + repeat(repeat("a*", 16)+"a\n", 3000) + refused},
		{"write", "quotes", repeat("> ", 1000000)},
		{"write", "lists and empty lines", repeat("+ ", 60000) + repeat("\n", 60000)},
		{"write", "code spans without an end", repeat("\\```\n", 100000)},
		{"write", "brackets", repeat("[a]\n", 100000)},
		{"write", "brackets over many lines", repeat("[a\n", 43000) + repeat("b]\n", 43000)},
		{"write", "links to one definition", "[a]: b\n" + repeat("x [a]\n", 500000)},
		{"write", "definitions", repeat("[a]:\n", 100000)},
		{"write", "definitions over two lines", repeat("[a\n]: b\n", 100000)},
		{"write", "titles without an end", repeat("[a](b \"", 100000)},
		{"write", "marks without an end", repeat("*a_", 200000)},
		{"write", "marks of two kinds", repeat("_a\n", 43000) + repeat("a*b\n", 32000)},
		{"write", "one long address for many links", "[a]: http://" + repeat("x", 100000) + "\n\n" + repeat("[a] ", 100000)},
		{"read", "table with short rows as text", stored(wide)},
		{"read", "quotes as text", stored(repeat(">", 1050000))},
		{"read", "table with short rows", "<table><tr>" + repeat("<td>", 11000) + repeat("<tr><td>", 5500) + "</table>"},
		{"read", "marks of two kinds as text", stored(repeat("a_ ", 38000) + repeat("a~~b\n", 16000))},
		{"read", "backslashes as text", stored(repeat("*a ", 40000) + repeat("\\", 110000) + "\n" + repeat("[a](http:b) ", 1600))},
		{"read", "nested lists", repeat("<ul><li>", 250) + repeat("a<br>", 20000)},
		{"read", "nested items without a list", repeat("<table><caption><li>", 33) + repeat("a<br>", 50000)},
		{"read", "nested numbered lists", repeat("<ol start=999999999><li>", 250) + repeat("a<br>", 20000)},
		{"read", "nested quotes", repeat("<blockquote>", 450) + repeat("a<br>", 20000)},
		{"read", "white space between blocks", repeat("<hr>\n", 50000)},
		{"read", "nested blocks", repeat("<div>", 1000000)},
		{"read", "nested marks", repeat("<b>", 200000) + repeat("a<br>", 200000)},
		{"read", "nested spans", repeat("<span>", 450) + repeat("a<i>b</i>", 60000)},
		{"read", "marks that stay open", "<p>" + attributes.String() + "</p>" + repeat("<p>x</p>", 20000)},
		{"read", "marks around many paragraphs", "<b><i><s>" + repeat("<p>a", 65000)},
		{"read", "attributes of the page", spaces.String()},
		{"read", "white space", "<p>" + repeat("\n", 400000) + "a</p>"},
		{"read", "signs", "<p>" + repeat("*_`~[](", 40000) + "</p>"},
		{"read", "one sign that needs a backslash", "<p>" + repeat("\\> ", 50000) + "</p>"},
		{"read", "marks", "<p>" + repeat("<b>a:</b>b", 40000) + "</p>"},
		{"write over", "checklist", repeat("<ul data-type=taskList><li data-type=taskItem data-task-id=q>a", 20000)},
	} {
		t.Run(c.how+"/"+c.name, func(t *testing.T) {
			t.Parallel() // Many of them take the whole time that a conversion has.
			c.in = c.in[:min(len(c.in), maxText)]
			start := time.Now()
			out := convert[c.how](c.in)
			took := time.Since(start)
			if len(out) > 4*len(c.in)+3<<20 {
				t.Errorf("%d bytes became %d", len(c.in), len(out))
			}
			// Far over the limit of a conversion: the race detector makes all of this many times slower.
			if took > 40*time.Second {
				t.Errorf("%d bytes took %v", len(c.in), took)
			}
		})
	}
}

// The limits are for texts that cost far more than their size. A long document
// that somebody writes comes back as typed, with each mark and no backslash.
func TestLargeDocumentsKeepTheirForm(t *testing.T) {
	richtext.NoTimeLimit(t)
	lines := func(n int, line string) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(strings.ReplaceAll(line, "$", strconv.Itoa(i)) + "\n")
		}
		return strings.TrimSpace(b.String())
	}
	deep := func(levels int, marker string) string {
		var b strings.Builder
		for i := range levels {
			b.WriteString(strings.Repeat(" ", i*len(marker)) + marker + "step\n")
		}
		return strings.TrimSpace(b.String())
	}
	const head = "| a | b | c |\n| --- | --- | --- |\n"
	for name, markdown := range map[string]string{
		"short table":          head + lines(50, "| **item $** | ~~old $~~ | *x* and `a_$` |"),
		"long table":           head + lines(1500, "| **item $** | ~~old $~~ | *x* and `a_$` |"),
		"table of files":       head + lines(2000, "| src/file_$.go | 2026-01-02 | 0.5 (+$%) - ok |"),
		"list":                 lines(2600, "- src/file_$.go changed on 2026-01-02, **kept** and ~~gone~~"),
		"checklist":            lines(5000, "- [ ] $. move file-$.go before 2026-01-02"),
		"list with 9 levels":   deep(9, "- "),
		"checklist, 9 levels":  strings.ReplaceAll(deep(9, "- "), "- ", "- [x] "),
		"list with 6 numbers":  deep(6, "1. "),
		"nested list":          lines(2200, "- a-$.go\n  - **b** x.y\n    - c_$ d"),
		"log":                  lines(2500, "2026-01-02T00:00:00.000Z INFO [worker-$] request_id=abc-$ path=/api/v1/x took 0.5 ms (ok)"),
		"link definitions":     lines(5000, "[error-$]: https://example.com/$"),
		"paragraphs and marks": strings.ReplaceAll(lines(3000, "Step $ is **bold** - and *so* on, 3 * 4."), "\n", "\n\n"),
	} {
		t.Run(name, func(t *testing.T) {
			// The web editor stores the text of a cell in a paragraph.
			stored := strings.NewReplacer("<td>", "<td><p>", "</td>", "</p></td>").Replace(richtext.ToHTML(markdown))
			if len(markdown) > maxText || len(stored) > 4*maxText {
				t.Fatal("the document is too long to be converted")
			}
			got := strings.Split(richtext.ToMarkdown(stored), "\n")
			want := strings.Split(markdown, "\n")
			for i := range min(len(got), len(want)) {
				if got[i] != want[i] {
					t.Fatalf("line %d of %d is %q, want %q", i, len(want), got[i], want[i])
				}
			}
			if len(got) != len(want) {
				t.Errorf("%d lines, want %d", len(got), len(want))
			}
		})
	}
}

// Some signs or marks of each line cannot stay as they are. Most of the other ones do, also near the limit.
func TestOneSignOfALineDoesNotSpoilTheOthers(t *testing.T) {
	richtext.NoTimeLimit(t)
	for _, c := range []struct {
		stored, kept string
		slashes      int // at most, for each line
	}{
		{"2026-01-02 [INFO] job_1 count(*) took 0.5 ms", "2026-01-02 [INFO] job_1 count(", 2},
		{"<strong>Status:</strong>open and <s>old</s> file_1.go", "Status:open and ~~old~~ file_1.go", 0},
	} {
		for _, n := range []int{20, 100, 2500} {
			got := richtext.ToMarkdown("<p>" + strings.Repeat(c.stored+"<br>", n-1) + c.stored + "</p>")
			if kept := strings.Count(got, c.kept); kept < n*3/4 || strings.Count(got, "\\") > c.slashes*n {
				t.Errorf("%d of %d lines have %q, with %d backslashes: %.120s", kept, n, c.kept, strings.Count(got, "\\"), got)
			}
		}
	}
}

// What passes a limit keeps its words: a write stores the text as typed, a
// read has all of it without formatting.
func TestCostlyTextKeepsItsWords(t *testing.T) {
	table := "|" + strings.Repeat("a|", 3000) + "\n|" + strings.Repeat("-|", 3000) + "\n" + strings.Repeat("|\n", 3000)
	if got, want := words(t, richtext.ToHTML(table)), strings.Join(strings.Fields(table), ""); got != want {
		t.Errorf("stored %.80q, want %.80q", got, want)
	}
	document := strings.Repeat("<ul><li>a<blockquote>b", 40) + strings.Repeat("<p>*c* <b>d:</b>e", 5000)
	if got, want := words(t, richtext.ToHTML(richtext.ToMarkdown(document))), words(t, document); got != want {
		t.Errorf("read %.80q, want %.80q", got, want)
	}
}

// A text beyond maxText is not parsed: a write stores it as typed, and a read has its words and lines.
func TestATextBeyondTheLimitKeepsItsLines(t *testing.T) {
	markdown := strings.Repeat("**a** <b>\n", maxText/10+1)
	if got, want := richtext.ToHTML(markdown), "<p>"+strings.Repeat("**a** &lt;b&gt;<br>", maxText/10+1)+"</p>"; got != want {
		t.Errorf("stored %.80q, want %.80q", got, want)
	}
	stored := "<h3>Log</h3>\n\n<script>x</script>" + "<pre>if a:\n\n  b</pre>" + strings.Repeat("<p>a <s>1 &lt; 2</s><br>b</p>", maxText/10)
	if got, want := richtext.ToMarkdown(stored), "Log\n\nif a:\n\n  b\n\n"+strings.TrimSpace(strings.Repeat("a 1 < 2\nb\n\n", maxText/10)); got != want {
		t.Errorf("read %.80q, want %.80q", got, want)
	}
}

// Some words of a document are the name of a tag, stand in an attribute or follow an empty list.
func TestWordsInUnusualPlacesStay(t *testing.T) {
	for _, c := range []struct{ stored, want string }{
		{"<ul>li<li>keep</li></ul>", "- li\n- keep"},
		{`<b><a href="https://example.com">Read <strong>this</strong> first</a></b>`, "**[Read this first](https://example.com)**"},
		{`<pre><code class="language-go"><div>a</div><div>b</div></code></pre>`, "```go\na\nb\n```"},
		{`<em><pre><code class="language-go">a</code></pre></em>`, "```go\na\n```"},
		{`<pre class="language-x"><code class="language-html"><span class="language-js">a</span></code></pre>`, "```html\na\n```"},
		{`<pre class="language-html"><code><span class="language-js"><div>a</div></span></code></pre>`, "```html\na\n```"},
		{`<pre><code><span class="language-js">a</span></code></pre>`, "```\na\n```"},
		{`<b><pre><code class="language-go"><div>a</div></code></pre></b>`, "```go\na\n```"},
		{"<strong><code>a <b>b</b> c</code></strong> d", "**`a b c`** d"},
		{"<ul><li>a<blockquote>b<li>c</li></blockquote></li></ul>", "- a\n  > b\n  > - c"},
		{"<ol><li><ul></ul><p>a</p></li><li>b</li></ol>", "1. a\n2. b"},
		{"<table>caption<tr>td<td>keep</td></tr>tr</table>", "caption\n\ntd\n\ntr\n\n| keep |\n| --- |"},
	} {
		if got := richtext.ToMarkdown(c.stored); got != c.want {
			t.Errorf("%s: got %q, want %q", c.stored, got, c.want)
		}
	}
	const one = `<p>ask <mention-user data-id="alex"></mention-user><img src="https://example.com/a.png" alt="plan"></p>`
	for name, filler := range map[string]string{
		"much text":   strings.Repeat("a", maxText+1),
		"much markup": strings.Repeat("<span></span>", 4*maxText/13+1),
	} {
		if got := richtext.ToMarkdown(one + filler); !strings.HasPrefix(got, "ask @alexplan") {
			t.Errorf("%s: got %.40q", name, got)
		}
	}
}

// character is one character of a document and the formatting it stands in.
type character struct {
	r     rune
	marks string
}

func characters(t *testing.T, document string) []character {
	var out []character
	var walk func(n *xhtml.Node, marks string)
	walk = func(n *xhtml.Node, marks string) {
		if n.Type == xhtml.TextNode {
			for _, r := range strings.Join(strings.Fields(n.Data), "") {
				out = append(out, character{r, marks})
			}
		}
		name := n.Data
		if a := alias[name]; a != "" {
			name = a
		}
		if n.Type == xhtml.ElementNode && slices.Contains([]string{"strong", "em", "s", "code"}, name) {
			marks += name + " "
		}
		for c := range n.ChildNodes() {
			walk(c, marks)
		}
	}
	for _, n := range tree(t, document) {
		walk(n, "")
	}
	return out
}

// A read may lose formatting that Markdown cannot say. It never adds any: the
// text between two struck words does not become struck.
func TestReadAddsNoFormatting(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	parts := []string{"a", "b ", " ", "(1)", "*", "**", "~", "~~", ".", ":", "`", "\\", "é", "<br>"}
	names := []string{"strong", "em", "s", "b", "i", "del", "code", "span"}
	var inline func(depth int) string
	inline = func(depth int) string {
		var b strings.Builder
		for range 1 + random.Intn(5) {
			if name := names[random.Intn(len(names))]; depth < 3 && random.Intn(2) == 0 {
				b.WriteString("<" + name + ">" + inline(depth+1) + "</" + name + ">")
			} else {
				b.WriteString(parts[random.Intn(len(parts))])
			}
		}
		return b.String()
	}
	kept := 0
	for range 5000 {
		document := "<p>" + inline(0) + "</p>"
		markdown := richtext.ToMarkdown(document)
		before, after := characters(t, document), characters(t, richtext.ToHTML(markdown))
		if len(before) != len(after) {
			t.Fatalf("%s\nis read as %q, which has other text", document, markdown)
		}
		for i := range after {
			for mark := range strings.FieldsSeq(after[i].marks) {
				if !strings.Contains(before[i].marks, mark) || before[i].r != after[i].r {
					t.Fatalf("%s\nis read as %q, where %q has %q", document, markdown, after[i].r, mark)
				}
				kept++
			}
		}
	}
	if kept < 10000 {
		t.Errorf("only %d characters keep a mark", kept)
	}
}
