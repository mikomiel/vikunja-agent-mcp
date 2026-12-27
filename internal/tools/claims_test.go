package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"html"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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
		// A continuation and the claim that replaced it are both given up.
		"a b+a c>b ~b ~c": "a",
		"a b+a c>b ~c ~b": "a",
	} {
		t.Run(history, func(t *testing.T) {
			var newestFirst []string
			for short := range strings.FieldsSeq(history) {
				var body string
				if name, old, cont := strings.Cut(short, "+"); cont {
					body = fmt.Sprintf("<h3>Claim</h3><p>%s takes this task. Reference: abcdefgh234%s</p><p>It continues the claim with the reference abcdefgh234%s</p>",
						name, name, old)
				} else {
					body = record(short)
				}
				newestFirst = append([]string{body}, newestFirst...)
			}
			if got := claimant(t, newestFirst...); got != want {
				t.Errorf("%q has the task, want %q", got, want)
			}
		})
	}
}

// A continuation followed by a replacing claim that are both given up must restore A as releasable.
func TestFoldClaimsContinuationRollbackAllowsRelease(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339)
	rows := []string{
		fmt.Sprintf(`{"id":1,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
			"<h3>Claim</h3><p>a takes this task. Reference: abcdefgh234a</p>", now),
		fmt.Sprintf(`{"id":2,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
			"<h3>Claim</h3><p>a takes this task. Reference: abcdefgh234b</p><p>It continues the claim with the reference abcdefgh234a</p>", now),
		fmt.Sprintf(`{"id":3,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
			"<h3>Claim</h3><p>c takes this task. Reference: abcdefgh234c</p><p>It replaces a claim that a left over. Reference: abcdefgh234b</p>", now),
		fmt.Sprintf(`{"id":4,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
			"<h3>Release</h3><p>This gives up the claim with the reference abcdefgh234b</p>", now),
		fmt.Sprintf(`{"id":5,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
			"<h3>Release</h3><p>This gives up the claim with the reference abcdefgh234c</p>", now),
	}
	var ended atomic.Bool
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/user"):
			fmt.Fprint(w, `{"id":1,"username":"alex"}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments"):
			var body struct {
				Comment string `json:"comment"`
			}
			if err := json.UnmarshalRead(r.Body, &body); err != nil {
				t.Error(err)
			}
			if strings.Contains(body.Comment, "This ends the claim with the reference abcdefgh234a") {
				ended.Store(true)
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":6}`)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":3,"assignees":[{"id":1,"username":"alex"}],"comment_count":%d,"comments":[%s]}`,
				len(rows), strings.Join(rows, ","))
		}
	})
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task",
		Arguments: map[string]any{"task_id": 7, "claim_id": "abcdefgh234a", "release": true}})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError || !ended.Load() {
		t.Fatalf("got %s, ended=%t, want released claim a", result.Content[0].(*mcp.TextContent).Text, ended.Load())
	}
}

// A lane move from Doing to a ready lane between the first read and the takeover comment aborts the takeover.
func TestTakeoverGivenUpOnInterveningLaneMove(t *testing.T) {
	old := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	var mu sync.Mutex
	var reads int
	var comments []string
	var moved, gaveUp bool
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/user"):
			fmt.Fprint(w, `{"id":2,"username":"bot"}`)
		case strings.HasSuffix(r.URL.Path, "/views"):
			fmt.Fprint(w, `{"items":[{"id":10,"view_kind":"kanban","default_bucket_id":1,"done_bucket_id":3}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case strings.HasSuffix(r.URL.Path, "/buckets/tasks"):
			fmt.Fprint(w, `{"items":[{"id":1,"title":"To-Do","project_view_id":10,"tasks":[]},{"id":2,"title":"Doing","project_view_id":10,"tasks":[]}]}`)
		case r.Method == http.MethodPut:
			moved = true
			fmt.Fprint(w, `{"task_id":7,"bucket_id":2}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments"):
			var body struct {
				Comment string `json:"comment"`
			}
			if err := json.UnmarshalRead(r.Body, &body); err != nil {
				t.Error(err)
			}
			if strings.Contains(body.Comment, "This gives up") {
				gaveUp = true
			}
			comments = append(comments, body.Comment)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"id":%d}`, len(comments)+1)
		default:
			reads++
			bucket := `{"id":2,"title":"Doing","project_view_id":10,"count":1}`
			if reads >= 3 { // After the takeover comment: somebody moved the task back to To-Do.
				bucket = `{"id":1,"title":"To-Do","project_view_id":10,"count":1}`
			}
			all := []string{fmt.Sprintf(`{"id":1,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`, fmt.Sprintf(claimForm, "demo-agent"), old)}
			for i, c := range comments {
				all = append(all, fmt.Sprintf(`{"id":%d,"comment":%q,"created":%q,"author":{"id":2,"username":"bot"}}`, i+2, c, time.Now().UTC().Format(time.RFC3339)))
			}
			fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":3,"updated":%q,"buckets":[%s],"assignees":[{"id":1,"username":"alex"}],"comment_count":%d,"comments":[%s]}`,
				old, bucket, len(all), strings.Join(all, ","))
		}
	})
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task",
		Arguments: map[string]any{"task_id": 7, "worker": "second-agent", "take_over": true}})
	if err != nil {
		t.Fatal(err)
	}
	said := result.Content[0].(*mcp.TextContent).Text
	mu.Lock()
	defer mu.Unlock()
	if !result.IsError || !strings.Contains(said, "meanwhile") || !gaveUp || moved {
		t.Fatalf("got %s, gaveUp=%t, moved=%t", said, gaveUp, moved)
	}
}

// An edit to a related task must not abort a takeover, and an unparseable updated time must not print 0001-01-01.
func TestTakeoverIgnoresRelatedUpdateAndBadTimestamp(t *testing.T) {
	old := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	t.Run("related task updated", func(t *testing.T) {
		var mu sync.Mutex
		var reads int
		var comments []string
		session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.HasSuffix(r.URL.Path, "/user"):
				fmt.Fprint(w, `{"id":1,"username":"alex"}`)
			case strings.HasSuffix(r.URL.Path, "/views"):
				fmt.Fprint(w, `{"items":[{"id":10,"view_kind":"kanban","default_bucket_id":1,"done_bucket_id":3}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case strings.HasSuffix(r.URL.Path, "/buckets/tasks"):
				fmt.Fprint(w, `{"items":[{"id":1,"title":"To-Do","project_view_id":10,"tasks":[]},{"id":2,"title":"Doing","project_view_id":10,"tasks":[]}]}`)
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments"):
				var body struct {
					Comment string `json:"comment"`
				}
				if err := json.UnmarshalRead(r.Body, &body); err != nil {
					t.Error(err)
				}
				comments = append(comments, body.Comment)
				w.WriteHeader(http.StatusCreated)
				fmt.Fprintf(w, `{"id":%d}`, len(comments)+1)
			default:
				reads++
				relUpdated := old
				if reads >= 3 {
					relUpdated = time.Now().UTC().Format(time.RFC3339)
				}
				all := []string{fmt.Sprintf(`{"id":1,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`, fmt.Sprintf(claimForm, "demo-agent"), old)}
				for i, c := range comments {
					all = append(all, fmt.Sprintf(`{"id":%d,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`, i+2, c, time.Now().UTC().Format(time.RFC3339)))
				}
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":3,"updated":%q,"buckets":[{"id":2,"title":"Doing","project_view_id":10,"count":%d}],"assignees":[{"id":1,"username":"alex"}],"related_tasks":{"parenttask":[{"id":9,"updated":%q}]},"comment_count":%d,"comments":[%s]}`,
					old, reads, relUpdated, len(all), strings.Join(all, ","))
			}
		})
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task",
			Arguments: map[string]any{"task_id": 7, "worker": "second-agent", "take_over": true}})
		if err != nil {
			t.Fatal(err)
		}
		if result.IsError {
			t.Fatalf("unexpected error: %s", result.Content[0].(*mcp.TextContent).Text)
		}
	})
	t.Run("unparseable updated", func(t *testing.T) {
		session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/user"):
				fmt.Fprint(w, `{"id":1,"username":"alex"}`)
			case strings.HasSuffix(r.URL.Path, "/views"):
				fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			default:
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":3,"updated":"not-a-date","assignees":[{"id":1,"username":"alex"}],"comment_count":1,"comments":[{"id":1,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}]}`,
					fmt.Sprintf(claimForm, "demo-agent"), old)
			}
		})
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task",
			Arguments: map[string]any{"task_id": 7, "worker": "second-agent", "take_over": true}})
		if err != nil {
			t.Fatal(err)
		}
		said := result.Content[0].(*mcp.TextContent).Text
		if !result.IsError || strings.Contains(said, "0001-01-01") || !strings.Contains(said, "did not state when") {
			t.Fatalf("got %s", said)
		}
	})
}
