package richtext

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/text/cases"
)

// Item is one box of a checklist.
type Item struct {
	Index   int    `json:"index"`
	Text    string `json:"text"`
	Checked bool   `json:"checked"`
}

// taskItem is an Item and where its start tag stands in the document.
type taskItem struct {
	Item
	start, end int
	id         string
}

var (
	// One attribute of a start tag: its name, then its value when it has one.
	attribute = regexp.MustCompile("^\\s*([^\\s\"'<>/=]+)(?:\\s*=\\s*(\"[^\"]*\"|'[^']*'|[^\\s\"'=<>`]+))?")
	itemTags  = []string{"p", "div", "br", "ul", "ol", "li", "blockquote", "pre", "h1", "h2", "h3", "h4", "h5", "h6"}
	digits    = regexp.MustCompile(`^[0-9]+$`)
	// A box that is only text, as a program leaves it that stores Markdown without rendering it.
	typedBox = regexp.MustCompile(`(?m)^[ \t]*[-*+] \[[ xX]\] `)
	codeTags = regexp.MustCompile(`(?is)<(?:pre|code)\b.*?</(?:pre|code)>`)
)

// scan collects the task items in document order. A tokenizer and not a tree,
// so that an edit can change the bytes of one tag and no other.
func scan(document string) []taskItem {
	var found []taskItem
	var texts []*strings.Builder
	var open []int // per open <li>, the innermost task item around it, or -1
	innermost := func() int {
		if len(open) == 0 {
			return -1
		}
		return open[len(open)-1]
	}
	z := html.NewTokenizer(strings.NewReader(document))
	offset := 0
	var hidden hiding
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		start := offset
		offset += len(z.Raw())
		token := z.Token()
		if hidden.hides(z, kind, token) {
			continue
		}
		if i := innermost(); i >= 0 {
			if kind == html.TextToken {
				texts[i].WriteString(token.Data)
			} else if kind != html.TextToken && slices.Contains(itemTags, token.Data) {
				texts[i].WriteByte(' ')
			}
		}
		if token.Data != "li" {
			continue
		}
		switch kind {
		case html.StartTagToken:
			values := map[string]string{}
			for _, a := range slices.Backward(token.Attr) {
				values[a.Key] = a.Val // the first of two attributes wins
			}
			if !strings.EqualFold(values["data-type"], "taskItem") {
				open = append(open, innermost())
				continue
			}
			open = append(open, len(found))
			found = append(found, taskItem{
				Index: len(found), Checked: strings.EqualFold(values["data-checked"], "true"),
				start: start, end: offset, id: values["data-task-id"],
			})
			texts = append(texts, &strings.Builder{})
		case html.EndTagToken:
			if len(open) > 0 {
				open = open[:len(open)-1]
			}
		}
	}
	for i := range found {
		found[i].Text = strings.Join(strings.Fields(texts[i].String()), " ")
	}
	return found
}

// ChecklistHTML renders a new checklist with every box open.
func ChecklistHTML(items []string) (string, error) {
	if len(items) == 0 {
		return "", errors.New("a checklist needs a non-empty list of items")
	}
	var b strings.Builder
	b.WriteString(`<ul data-type="taskList">`)
	escape := strings.NewReplacer("&", "&amp;", "<", "&lt;")
	for _, item := range items {
		words := strings.Join(strings.Fields(item), " ")
		if words == "" {
			return "", errors.New("a checklist item must not be blank")
		}
		b.WriteString(`<li data-type="taskItem" data-checked="false"><p>` + escape.Replace(words) + `</p></li>`)
	}
	return b.String() + "</ul>", nil
}

// Checklist returns every checklist item of a description.
func Checklist(document string) []Item {
	items := []Item{}
	for _, t := range scan(document) {
		items = append(items, t.Item)
	}
	return items
}

// Progress is "done/total" of the items.
func Progress(items []Item) string {
	done := 0
	for _, item := range items {
		if item.Checked {
			done++
		}
	}
	return fmt.Sprintf("%d/%d", done, len(items))
}

func listing(items []taskItem) string {
	var shown []string
	for _, item := range items[:min(12, len(items))] {
		shown = append(shown, fmt.Sprintf("[%d] %.60q", item.Index, item.Text))
	}
	if len(items) > 12 {
		shown = append(shown, fmt.Sprintf("and %d more", len(items)-12))
	}
	return strings.Join(shown, ", ")
}

// pick returns the one item that name names: a 0-based index, or the text of
// an item, exact first, else a part of it in any case.
func pick(found []taskItem, name string) (taskItem, error) {
	none := taskItem{}
	wanted := strings.Join(strings.Fields(name), " ")
	if wanted == "" {
		return none, errors.New("item must not be blank")
	}
	// Digits are always an index: a client that sends every argument as a
	// string must not tick another box by accident.
	if digits.MatchString(wanted) {
		i, err := strconv.Atoi(wanted)
		if err != nil || i >= len(found) {
			return none, fmt.Errorf("no checklist item at index %s; the checklist has %d: %s",
				wanted, len(found), listing(found))
		}
		return found[i], nil
	}
	fold := cases.Fold()
	matches := slices.DeleteFunc(slices.Clone(found), func(t taskItem) bool { return t.Text != wanted })
	if len(matches) == 0 {
		part := fold.String(wanted)
		matches = slices.DeleteFunc(slices.Clone(found), func(t taskItem) bool {
			return !strings.Contains(fold.String(t.Text), part)
		})
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return none, fmt.Errorf("no checklist item matches %q; items: %s", wanted, listing(found))
	}
	return none, fmt.Errorf("checklist item %q is ambiguous, it matches %s; pass the 0-based index",
		wanted, listing(matches))
}

// withChecked sets data-checked in an <li> start tag and changes nothing else.
func withChecked(tag string, checked bool) string {
	word := strconv.FormatBool(checked)
	for position := len("<li"); ; {
		m := attribute.FindStringSubmatchIndex(tag[position:])
		if m == nil {
			return tag[:len("<li")] + ` data-checked="` + word + `"` + tag[len("<li"):]
		}
		if strings.EqualFold(tag[position+m[2]:position+m[3]], "data-checked") {
			if m[4] < 0 {
				return tag[:position+m[3]] + `="` + word + `"` + tag[position+m[3]:]
			}
			return tag[:position+m[4]] + `"` + word + `"` + tag[position+m[5]:]
		}
		position += m[1]
	}
}

// SetChecklistItem ticks or opens one item and leaves every other byte as it
// was. An item in the wanted state returns the document unchanged. The Item is
// the one that was picked, as it stands after the call.
func SetChecklistItem(document, item string, checked bool) (string, Item, error) {
	found := scan(document)
	if len(found) == 0 {
		if typedBox.MatchString(plain(codeTags.ReplaceAllString(document, "code"))) {
			return document, Item{}, errors.New(`this task has no checklist: lines such as "- [ ] step" are stored as plain text. ` +
				"To make items of them, write the whole description again with vikunja_update_task, without backslashes before the signs")
		}
		return document, Item{}, errors.New("this task has no checklist")
	}
	target, err := pick(found, item)
	if err != nil {
		return document, Item{}, err
	}
	if target.Checked == checked {
		return document, target.Item, nil
	}
	out := document[:target.start] + withChecked(document[target.start:target.end], checked) + document[target.end:]
	// Prove the edit: a markup that the scan misreads must fail here and
	// never report a tick that did not happen.
	after := scan(out)
	if len(after) != len(found) || after[target.Index].Checked != checked {
		return document, Item{}, fmt.Errorf("could not set checklist item %d in this markup", target.Index)
	}
	return out, after[target.Index].Item, nil
}

// WriteOver renders markdownText over a stored description and keeps what
// Markdown cannot say. An attachment image keeps its data-src form. A task item
// with the same text keeps its data-task-id, equal texts in document order.
func WriteOver(previousHTML, markdownText string) string {
	ids := map[string][]string{}
	for _, t := range scan(previousHTML) {
		ids[t.Text] = append(ids[t.Text], t.id)
	}
	out := readable(markdownText, writer{stored: storedImages(previousHTML)})
	items := scan(out)
	kept := make([]string, len(items))
	for i, t := range items {
		if queue := ids[t.Text]; len(queue) > 0 {
			kept[i], ids[t.Text] = queue[0], queue[1:]
		}
	}
	var b strings.Builder
	done := 0
	for i, t := range items {
		if kept[i] != "" {
			b.WriteString(out[done:t.end-1] + ` data-task-id="` + html.EscapeString(kept[i]) + `"`)
			done = t.end - 1
		}
	}
	return b.String() + out[done:]
}
