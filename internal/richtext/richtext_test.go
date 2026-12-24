package richtext_test

import (
	"encoding/json"
	"math/rand"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
)

type testCase struct {
	Name string `json:"name"`
	In   struct {
		Markdown     string          `json:"markdown"`
		HTML         string          `json:"html"`
		PreviousHTML string          `json:"previous_html"`
		Items        json.RawMessage `json:"items"`
		Item         json.RawMessage `json:"item"`
		Checked      bool            `json:"checked"`
	} `json:"in"`
	Out   json.RawMessage `json:"out"`
	Error bool            `json:"error"`
}

func run(t *testing.T, file string, handlers map[string]func(*testing.T, testCase)) {
	t.Helper()
	raw, err := os.ReadFile("../../tests/cases/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Groups []struct {
			Op    string     `json:"op"`
			Cases []testCase `json:"cases"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	for _, group := range table.Groups {
		check, ok := handlers[group.Op]
		if !ok {
			t.Fatalf("%s: no handler for %q", file, group.Op)
		}
		for _, c := range group.Cases {
			t.Run(group.Op+"/"+c.Name, func(t *testing.T) { check(t, c) })
		}
	}
}

func decode[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

var block = map[string]bool{
	"p": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"ul": true, "ol": true, "li": true, "blockquote": true, "pre": true, "hr": true,
	"table": true, "thead": true, "tbody": true, "tr": true, "th": true, "td": true, "div": true,
}

var alias = map[string]string{"b": "strong", "i": "em", "del": "s"}

func tree(t *testing.T, document string) []*html.Node {
	t.Helper()
	nodes, err := html.ParseFragment(strings.NewReader(document),
		&html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		t.Fatal(err)
	}
	return nodes
}

// canon writes a tree in one form: no white space next to block elements and
// after <br> outside <pre>, sorted attributes, one name per mark.
func canon(t *testing.T, document string) string {
	t.Helper()
	var b strings.Builder
	var walk func(n *html.Node, pre bool)
	walk = func(n *html.Node, pre bool) {
		if n.Type == html.TextNode {
			text := n.Data
			if !pre {
				edge := func(s *html.Node) bool {
					if s == nil {
						return n.Parent == nil || block[n.Parent.Data]
					}
					return block[s.Data]
				}
				if edge(n.PrevSibling) || n.PrevSibling != nil && n.PrevSibling.Data == "br" {
					text = strings.TrimLeft(text, " \n\t")
				}
				if edge(n.NextSibling) {
					text = strings.TrimRight(text, " \n\t")
				}
			}
			if text != "" {
				b.WriteString(strconv.Quote(text))
			}
			return
		}
		name := n.Data
		if a := alias[name]; a != "" {
			name = a
		}
		var attrs []string
		for _, a := range n.Attr {
			attrs = append(attrs, a.Key+"="+strconv.Quote(a.Val))
		}
		slices.Sort(attrs)
		b.WriteString("<" + name + " " + strings.Join(attrs, " ") + ">")
		for c := range n.ChildNodes() {
			walk(c, pre || name == "pre")
		}
		b.WriteString("</" + name + ">")
	}
	for _, n := range tree(t, document) {
		walk(n, false)
	}
	return b.String()
}

func sameHTML(t *testing.T, got, want string) {
	t.Helper()
	if g, w := canon(t, got), canon(t, want); g != w {
		t.Errorf("html\n got %s\nwant %s", got, want)
	}
}

var (
	linkAddress  = regexp.MustCompile(`(?i)^(https?|mailto):`)
	imageAddress = regexp.MustCompile(`(?i)^https?:`)
)

// safe holds for every output of the writer, whatever the input.
func safe(t *testing.T, document string) {
	t.Helper()
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		stored := slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "data-src" })
		for _, a := range n.Attr {
			if strings.HasPrefix(strings.ToLower(a.Key), "on") ||
				a.Key == "href" && !linkAddress.MatchString(a.Val) ||
				a.Key == "src" && !(stored && a.Val == "#") && !imageAddress.MatchString(a.Val) ||
				a.Key == "data-src" && !imageAddress.MatchString(a.Val) && !strings.HasPrefix(a.Val, "/") {
				t.Errorf("unsafe attribute %s=%q in %s", a.Key, a.Val, document)
			}
		}
		if n.Data == "script" || n.Data == "style" || n.Data == "iframe" {
			t.Errorf("element %s in %s", n.Data, document)
		}
		for c := range n.ChildNodes() {
			walk(c)
		}
	}
	for _, n := range tree(t, document) {
		walk(n)
	}
}

func written(t *testing.T, markdown string) string {
	t.Helper()
	out := richtext.ToHTML(markdown)
	safe(t, out)
	return out
}

var tags = regexp.MustCompile(`</?(p|u|sub|sup|mark|span|table|tbody|tr|th|td|div|blockquote)\b[^>]*>`)

// Markdown beyond the depth limit is stored as typed, not as HTML that reads
// back as bare text.
func TestTooDeepMarkdownStaysAsTyped(t *testing.T) {
	for name, markdown := range map[string]string{
		"emphasis": strings.Repeat("**", 600) + "a" + strings.Repeat("**", 600),
		"quotes":   strings.Repeat(">", 600) + " a",
		"lists":    strings.Repeat("- ", 600) + "a",
		"lines":    strings.Repeat(">", 600) + " a\r\n<b> & c",
	} {
		t.Run(name, func(t *testing.T) {
			typed := strings.Join(strings.Fields(markdown), "")
			for _, out := range []string{written(t, markdown), richtext.WriteOver("<p>x</p>", markdown)} {
				safe(t, out)
				if got := words(t, out); got != typed {
					t.Errorf("stored %.60q, want the typed text %.60q", got, typed)
				}
				again := richtext.ToHTML(richtext.ToMarkdown(out))
				if got := words(t, again); got != typed {
					t.Errorf("read and written again %.60q, want %.60q", got, typed)
				}
			}
		})
	}
}

func TestRichTextTables(t *testing.T) {
	run(t, "richtext.json", map[string]func(*testing.T, testCase){
		"write_then_read": func(t *testing.T, c testCase) {
			want := decode[struct{ HTML, Markdown string }](t, c.Out)
			got := written(t, c.In.Markdown)
			sameHTML(t, got, want.HTML)
			if back := richtext.ToMarkdown(got); back != want.Markdown {
				t.Errorf("markdown\n got %q\nwant %q", back, want.Markdown)
			}
		},
		"write": func(t *testing.T, c testCase) {
			sameHTML(t, written(t, c.In.Markdown), decode[struct{ HTML string }](t, c.Out).HTML)
		},
		"read": func(t *testing.T, c testCase) {
			want := decode[string](t, c.Out)
			got := richtext.ToMarkdown(c.In.HTML)
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
			safe(t, richtext.ToHTML(got))
		},
		"read_keeps_text": func(t *testing.T, c testCase) {
			got := richtext.ToMarkdown(c.In.HTML)
			rest := got
			for _, fragment := range decode[[]string](t, c.Out) {
				_, after, found := strings.Cut(rest, fragment)
				if !found {
					t.Errorf("%q is not after the earlier fragments in %q", fragment, got)
				}
				rest = after
			}
			if tags.MatchString(got) {
				t.Errorf("HTML in %q", got)
			}
		},
		"write_over": func(t *testing.T, c testCase) {
			got := richtext.WriteOver(c.In.PreviousHTML, c.In.Markdown)
			safe(t, got)
			sameHTML(t, got, decode[struct{ HTML string }](t, c.Out).HTML)
		},
		"read_then_write_over": func(t *testing.T, c testCase) {
			markdown := richtext.ToMarkdown(c.In.HTML)
			got := richtext.WriteOver(c.In.HTML, markdown)
			safe(t, got)
			sameHTML(t, got, decode[string](t, c.Out))
			if t.Failed() {
				t.Logf("markdown %q", markdown)
			}
		},
		"read_then_write": func(t *testing.T, c testCase) {
			markdown := richtext.ToMarkdown(c.In.HTML)
			got := written(t, markdown)
			sameHTML(t, got, decode[string](t, c.Out))
			if t.Failed() {
				t.Logf("markdown %q", markdown)
			}
		},
	})
}

// A caller reports the picked item also when nothing changed.
// A box in ordinary text was meant as one, and a box in code was not.
func TestOnlyABoxInTextGetsTheRepair(t *testing.T) {
	for document, want := range map[string]bool{
		"<p>- [ ] step</p>":                        true,
		"<p>a<br>* [x] step</p>":                   true,
		"- [ ] step":                               true,
		"<p>write <strong>- [ ] step</strong></p>": false,
		"<p>write - [ ] step</p>":                  false,
		"<p>write <code>- [ ] step</code></p>":     false,
		"<pre><code>a\n- [ ] step\n</code></pre>":  false,
	} {
		_, _, err := richtext.SetChecklistItem(document, "step", true)
		if err == nil || strings.Contains(err.Error(), "vikunja_update_task") != want {
			t.Errorf("%s: got %v, want the repair: %v", document, err, want)
		}
	}
}

func TestSetChecklistItemReturnsTheItem(t *testing.T) {
	document, err := richtext.ChecklistHTML([]string{"build", "ship it"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		checked bool
		want    richtext.Item
	}{
		{false, richtext.Item{Index: 1, Text: "ship it", Checked: false}},
		{true, richtext.Item{Index: 1, Text: "ship it", Checked: true}},
	} {
		_, got, err := richtext.SetChecklistItem(document, "ship", c.checked)
		if err != nil || got != c.want {
			t.Errorf("checked=%v: got %+v, error %v", c.checked, got, err)
		}
	}
}

func TestChecklistTables(t *testing.T) {
	run(t, "checklists.json", map[string]func(*testing.T, testCase){
		"checklist_html": func(t *testing.T, c testCase) {
			var items []string
			// A list that is not all text is refused when the argument is read.
			err := json.Unmarshal(c.In.Items, &items)
			var got string
			if err == nil {
				got, err = richtext.ChecklistHTML(items)
			}
			if c.Error != (err != nil) {
				t.Fatalf("error %v", err)
			}
			if !c.Error && got != decode[string](t, c.Out) {
				t.Errorf("got %s", got)
			}
		},
		"parse_checklist": func(t *testing.T, c testCase) {
			want := decode[[]richtext.Item](t, c.Out)
			if got := richtext.Checklist(c.In.HTML); !slices.Equal(got, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		},
		"checklist_progress": func(t *testing.T, c testCase) {
			if got := richtext.Progress(richtext.Checklist(c.In.HTML)); got != decode[string](t, c.Out) {
				t.Errorf("got %s", got)
			}
		},
		"set_checklist_item": func(t *testing.T, c testCase) {
			item := string(c.In.Item)
			var s string
			if json.Unmarshal(c.In.Item, &s) == nil {
				item = s
			}
			got, picked, err := richtext.SetChecklistItem(c.In.HTML, item, c.In.Checked)
			if c.Error != (err != nil) {
				t.Fatalf("error %v", err)
			}
			if c.Error {
				return
			}
			if got != decode[string](t, c.Out) {
				t.Errorf("got %s", got)
			}
			if items := richtext.Checklist(got); picked.Checked != c.In.Checked || !slices.Contains(items, picked) {
				t.Errorf("picked %+v of %+v", picked, items)
			}
		},
		"write_over": func(t *testing.T, c testCase) {
			got := richtext.WriteOver(c.In.PreviousHTML, c.In.Markdown)
			safe(t, got)
			sameHTML(t, got, decode[struct{ HTML string }](t, c.Out).HTML)
		},
	})
}

func TestDeepNestingKeepsTheText(t *testing.T) {
	document := strings.Repeat("<div>", 600) + "<p>deep words</p>" + strings.Repeat("</div>", 600)
	if got := richtext.ToMarkdown(document); got != "deep words" {
		t.Errorf("got %q", got)
	}
}

// Tags without a partner part the words as they do in a browser: two lines never
// become one word.
func TestReadPartsWordsLikeABrowser(t *testing.T) {
	names := strings.Fields("p div ul ol li h2 h3 blockquote pre strong em s br hr")
	random := rand.New(rand.NewSource(1))
	signs := strings.NewReplacer("*", "", "~", "")
	for range 20000 {
		var b strings.Builder
		for i := range 2 + random.Intn(7) {
			name := names[random.Intn(len(names))]
			b.WriteString([]string{"<" + name + ">", "</" + name + ">", ""}[random.Intn(3)] + "w" + strconv.Itoa(i))
		}
		var browser strings.Builder
		for _, n := range tree(t, b.String()) {
			if err := html.Render(&browser, n); err != nil {
				t.Fatal(err)
			}
		}
		got, want := signs.Replace(richtext.ToMarkdown(b.String())), signs.Replace(richtext.ToMarkdown(browser.String()))
		for i := range strings.Count(b.String(), "w") {
			word := "w" + strconv.Itoa(i)
			if !strings.Contains(got, word) {
				t.Fatalf("%s\nis read as %q without %s", b.String(), got, word)
			}
			if pair := word + "w" + strconv.Itoa(i+1); strings.Contains(got, pair) && !strings.Contains(want, pair) {
				t.Fatalf("%s\nis read as %q, want %q", b.String(), got, want)
			}
		}
	}
}

func TestTableKeepsEveryWord(t *testing.T) {
	const row = "<tr><td>x</td></tr>"
	for name, document := range map[string]string{
		"caption":                 "<table><caption>kept</caption>" + row + "</table>",
		"caption after the rows":  "<table>" + row + "<caption>kept</caption></table>",
		"caption with blocks":     "<table><caption><p>kept</p></caption>" + row + "</table>",
		"second caption":          "<table><caption>a</caption><caption>kept</caption>" + row + "</table>",
		"caption without rows":    "<table><caption>kept</caption></table>",
		"caption of an inner one": "<table><tr><td><table><caption>kept</caption>" + row + "</table></td></tr></table>",
		"text in the table":       "<table>kept" + row + "</table>",
		"text in the body":        "<table><tbody>kept" + row + "</tbody></table>",
		"text in a row":           "<table><tr>kept<td>x</td></tr></table>",
		"text in a column group":  "<table><colgroup>kept</colgroup>" + row + "</table>",
		"block in the table":      "<table><div>kept</div>" + row + "</table>",
		"drawing in the table":    "<table><svg><text>kept</text></svg>" + row + "</table>",
	} {
		t.Run(name, func(t *testing.T) {
			read := richtext.ToMarkdown(document)
			if !strings.Contains(read, "kept") {
				t.Fatalf("read %q", read)
			}
			if out := richtext.WriteOver(document, read); !strings.Contains(out, "kept") {
				t.Errorf("written %q", out)
			}
		})
	}
}

func TestDroppedElementsStayDropped(t *testing.T) {
	deep := func(s string) string { return strings.Repeat("<div>", 600) + s + strings.Repeat("</div>", 600) }
	for name, element := range map[string]string{
		"template":        "<template><p>hidden</p></template>",
		"nested template": "<template><template></template><p>hidden</p></template>",
		"object":          "<object><p>hidden</p></object>",
		"script":          "<script>hidden</script>",
		"in a list item":  "<ul><li><template><p>hidden</p></template></li></ul>",
		"in a heading":    "<h2><template><p>hidden</p></template></h2>",
		"in a table cell": "<table><tr><td><template><p>hidden</p></template></td></tr></table>",
		"rows of a table": "<table><template><tr><td>hidden</td></tr></template></table>",
		"in a code span":  "<p><code>a<template>hidden</template></code></p>",
		"in a code block": "<pre><code>a<template>hidden</template></code></pre>",
		"void element":    "<input type=checkbox>",
		"ignored tag":     "<head>",
		// HTML opens "<x/>" all the same; inside <svg> and <math> it is closed.
		"self-closed template":   "<template/><p>hidden</p></template>",
		"self-closed object":     "<object/><p>hidden</p></object>",
		"self-closed script":     "<script/>hidden</script>",
		"self-closed in another": "<template><template/></template><p>hidden</p></template>",
		"closed in an svg":       "<svg><template/></svg>",
		"closed script in math":  "<math><script/></math>",
		"closed svg":             "<svg/><template/>hidden</template>",
		"closed in a hidden svg": "<template><svg><template/></svg></template>",
	} {
		document := element + "<p>kept</p>"
		for depth, in := range map[string]string{"shallow": document, "deep": deep(document)} {
			t.Run(name+"/"+depth, func(t *testing.T) {
				got := richtext.ToMarkdown(in)
				if !strings.Contains(got, "kept") || strings.Contains(got, "hidden") || strings.Contains(got, "<") {
					t.Errorf("got %q", got)
				}
			})
		}
	}
}

func TestSectionHTML(t *testing.T) {
	for markdown, want := range map[string]string{
		"# One\n\n### Fix\n\n###### Deep":   "<h4>One</h4><h6>Fix</h6><h6>Deep</h6>",
		"Impact\n---":                       "<h5>Impact</h5>",
		"- [ ] open\n- [X] done\n- plain":   "<ul><li>[ ] open</li><li>[x] done</li><li>plain</li></ul>",
		"1. [ ] first\n   - [x] **second**": "<ol><li>[ ] first<ul><li>[x] <strong>second</strong></li></ul></li></ol>",
		"</p><h3>Fix</h3>":                  "<p>&lt;/p&gt;&lt;h3&gt;Fix&lt;/h3&gt;</p>",
	} {
		got := richtext.SectionHTML(markdown)
		safe(t, got)
		sameHTML(t, got, want)
		if items := richtext.Checklist(got); len(items) > 0 {
			t.Errorf("%q has the checklist %v", markdown, items)
		}
		again := richtext.WriteOver(got, richtext.ToMarkdown(got))
		if len(richtext.Checklist(again)) > 0 || words(t, again) != words(t, got) {
			t.Errorf("%q is %q after it was read and written", markdown, again)
		}
	}
}
