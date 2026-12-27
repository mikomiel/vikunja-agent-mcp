package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"html"
	"net/http"
	"strings"
	"testing"
	"time"
)

const claimForm = "<h3>Claim</h3><p>%s takes this task. Reference: abcdefgh2345</p>"

// claimant is the worker that get_task shows for a new task with these comments, from the newest to the oldest.
func claimant(t *testing.T, comments ...string) string {
	t.Helper()
	var rows []string
	for at, one := range comments {
		rows = append(rows, fmt.Sprintf(`{"id":%d,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
			len(comments)-at, one, time.Now().UTC().Format(time.RFC3339)))
	}
	got := commentsOf(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":%d,"comments":[%s]}`, len(rows), strings.Join(rows, ","))
	})
	var shown struct {
		Claim struct {
			Worker string `json:"worker"`
		} `json:"claim"`
	}
	if err := json.Unmarshal([]byte(got), &shown); err != nil {
		t.Fatal(err)
	}
	return shown.Claim.Worker
}

// People can edit a claim, and write about claims. Neither may take a task by accident.
func TestOnlyTheWholeFormIsAClaim(t *testing.T) {
	form := func(worker string) string { return fmt.Sprintf(claimForm, html.EscapeString(worker)) }
	for name, one := range map[string]struct{ comment, want string }{
		"plain":                      {form("demo-agent"), "demo-agent"},
		"signs of HTML and Markdown": {form(`<b>A&B</b> *x* "y"`), `<b>A&B</b> *x* "y"`},
		"the words of the form":      {form("x takes this task. Reference: y"), "x takes this task. Reference: y"},
		"a replacing one": {form("demo-agent") + "<p>It replaces a claim that old left over. Reference: abcdefgh2346</p>",
			"demo-agent"},
		"takes over":          {form("demo-agent") + "<p>It takes over from old. Reference: abcdefgh2346</p>", "demo-agent"},
		"takes over no claim": {form("demo-agent") + "<p>It takes over a task that nobody had claimed</p>", "demo-agent"},
		"without a reference": {form("demo-agent") + "<p>It takes over from old.</p>", ""},
		"quoted":              {strings.Replace(form("demo-agent"), "<p>", "<blockquote><p>", 1) + "</blockquote>", ""},
		"as code":             {"<pre><code>" + form("demo-agent") + "</code></pre>", ""},
		"in a list":           {"<ul><li>" + form("demo-agent") + "</li></ul>", ""},
		"text after it":       {form("demo-agent") + "<p>But not today.</p>", ""},
		"another heading":     {strings.ReplaceAll(form("demo-agent"), "Claim", "Claims"), ""},
		"no reference":        {"<h3>Claim</h3><p>demo-agent takes this task.</p>", ""},
		"an ordinary comment": {"<h3>Claim</h3><p>The customer wants a refund.</p>", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := claimant(t, one.comment); got != one.want {
				t.Errorf("got %q, want %q", got, one.want)
			}
		})
	}
}

// In a history, a is a claim, b>a one that replaces a, -b the release of b and ~b the comment that gives b up.
func TestWhichClaimHolds(t *testing.T) {
	record := func(short string) string {
		ref := func(name string) string { return "abcdefgh234" + name }
		switch name, old, replaces := strings.Cut(short, ">"); {
		case replaces:
			return fmt.Sprintf("<h3>Claim</h3><p>%s takes this task. Reference: %s</p><p>It replaces a claim that x left over. Reference: %s</p>",
				name, ref(name), ref(old))
		case short[0] == '-':
			return "<h3>Release</h3><p>This ends the claim with the reference " + ref(short[1:]) + "</p>"
		case short[0] == '~':
			return "<h3>Release</h3><p>This gives up the claim with the reference " + ref(short[1:]) + "</p>"
		default:
			return fmt.Sprintf("<h3>Claim</h3><p>%s takes this task. Reference: %s</p>", short, ref(short))
		}
	}
	for history, want := range map[string]string{
		"a b":         "a", // The second one is lost,
		"a b -a":      "",  // for good.
		"a b ~b":      "a",
		"a -b":        "a",
		"a -a b":      "b",
		"a a":         "a", // A copy of the comment.
		"a b>a":       "b",
		"a b>a c>a":   "b",
		"a b>a -b":    "",  // A release does not bring back what the claim replaced,
		"a b>a ~b":    "a", // but giving it up does,
		"a b>a -a ~b": "",  // unless that one was released too.
		"a b>a ~b -a": "",
		"a c>b":       "a", // A wrong reference takes nothing,
		"a -a c>b":    "c", // but a task that nobody has is free.
		"b>a c>a":     "b",
		// Both of two that replaced one another are given up.
		"a b>a c>b ~b ~c": "a",
	} {
		t.Run(history, func(t *testing.T) {
			var newestFirst []string
			for short := range strings.FieldsSeq(history) {
				newestFirst = append([]string{record(short)}, newestFirst...)
			}
			if got := claimant(t, newestFirst...); got != want {
				t.Errorf("%q has the task, want %q", got, want)
			}
		})
	}
}
