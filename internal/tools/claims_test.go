package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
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
		"a name of 80 characters":    {form(strings.Repeat("é", 80)), strings.Repeat("é", 80)},
		"a name of 81 characters":    {form(strings.Repeat("é", 81)), ""},
		"a carriage return":          {fmt.Sprintf(claimForm, "A&#13;B"), ""},
		"the words of the form":      {form("x takes this task. Reference: y"), "x takes this task. Reference: y"},
		"a replacing one": {form("demo-agent") + "<p>It replaces a claim that old left over. Reference: abcdefgh2346</p>",
			"demo-agent"},
		"takes over":                             {form("demo-agent") + "<p>It takes over from old. Reference: abcdefgh2346</p>", "demo-agent"},
		"takes over with assignees":              {form("demo-agent") + "<p>It takes over from old. Reference: abcdefgh2346. Assignees: 1, 2</p>", "demo-agent"},
		"takes over no claim":                    {form("demo-agent") + "<p>It takes over a task that nobody had claimed</p>", "demo-agent"},
		"takes over no claim with assignees":     {form("demo-agent") + "<p>It takes over a task that nobody had claimed. Assignees: 1, 2</p>", "demo-agent"},
		"takes over no claim with zero assignee": {form("demo-agent") + "<p>It takes over a task that nobody had claimed. Assignees: 0</p>", ""},
		"takes over no claim with leading zero":  {form("demo-agent") + "<p>It takes over a task that nobody had claimed. Assignees: 01</p>", ""},
		"takes over no claim with overflow":      {form("demo-agent") + "<p>It takes over a task that nobody had claimed. Assignees: 999999999999999999999</p>", ""},
		"takes over no claim with mixed zero":    {form("demo-agent") + "<p>It takes over a task that nobody had claimed. Assignees: 1, 0</p>", ""},
		"replaces with assignees rejected":       {form("demo-agent") + "<p>It replaces a claim that old left over. Reference: abcdefgh2346. Assignees: 1</p>", ""},
		"continues with assignees rejected":      {form("demo-agent") + "<p>It continues the claim with the reference abcdefgh2346. Assignees: 1</p>", ""},
		"without a reference":                    {form("demo-agent") + "<p>It takes over from old.</p>", ""},
		"quoted":                                 {strings.Replace(form("demo-agent"), "<p>", "<blockquote><p>", 1) + "</blockquote>", ""},
		"as code":                                {"<pre><code>" + form("demo-agent") + "</code></pre>", ""},
		"in a list":                              {"<ul><li>" + form("demo-agent") + "</li></ul>", ""},
		"text after it":                          {form("demo-agent") + "<p>But not today.</p>", ""},
		"another heading":                        {strings.ReplaceAll(form("demo-agent"), "Claim", "Claims"), ""},
		"no reference":                           {"<h3>Claim</h3><p>demo-agent takes this task.</p>", ""},
		"an ordinary comment":                    {"<h3>Claim</h3><p>The customer wants a refund.</p>", ""},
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
		case strings.HasSuffix(r.URL.Path, "/views"): // No kanban view: a release needs no lane.
			fmt.Fprint(w, `{"items":[],"total":0,"page":1,"per_page":50,"total_pages":1}`)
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

// When filters fill the lanes, Vikunja shows an old lane or none, so whatever it shows, a release writes nothing.
func TestReleaseRefusedBeforeAnyWriteWhenFiltersFillTheLanes(t *testing.T) {
	claim := fmt.Sprintf(`{"id":1,"comment":"<h3>Claim</h3><p>a takes this task. Reference: abcdefgh234a</p>","created":%q,"author":{"id":1,"username":"alex"}}`,
		time.Now().UTC().Format(time.RFC3339))
	// The takeover came too early, and its call stopped before it could give the claim up.
	takeover := fmt.Sprintf(`{"id":1,"comment":"<h3>Claim</h3><p>b takes this task. Reference: abcdefgh2345</p>","created":%q,"author":{"id":2,"username":"sam"}},`+
		`{"id":2,"comment":"<h3>Claim</h3><p>a takes this task. Reference: abcdefgh234a</p><p>It takes over from b. Reference: abcdefgh2345. Assignees: 2</p>","created":%q,"author":{"id":1,"username":"alex"}}`,
		time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339))
	for name, task := range map[string]struct{ buckets, comments string }{
		"no lane":          {`[]`, claim},
		"ready lane":       {`[{"id":1,"title":"To-Do","project_view_id":9}]`, claim},
		"in progress":      {`[{"id":2,"title":"Doing","project_view_id":9}]`, claim},
		"stopped takeover": {`[{"id":2,"title":"Doing","project_view_id":9}]`, takeover},
	} {
		t.Run(name, func(t *testing.T) {
			var writes atomic.Int32
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes.Add(1)
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/user"):
					fmt.Fprint(w, `{"id":1,"username":"alex"}`)
				case strings.HasSuffix(r.URL.Path, "/views"):
					fmt.Fprint(w, `{"items":[{"id":9,"title":"Kanban","view_kind":"kanban","bucket_configuration_mode":"filter"}],"total":1,"page":1,"per_page":50,"total_pages":1}`)
				default:
					fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":3,"buckets":%s,"assignees":[{"id":1,"username":"alex"},{"id":2,"username":"sam"}],"comment_count":%d,"comments":[%s]}`,
						task.buckets, strings.Count(task.comments, `"comment":`), task.comments)
				}
			})
			for range 2 { // A repeat must not find a half released task either.
				result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task",
					Arguments: map[string]any{"task_id": 7, "claim_id": "abcdefgh234a", "release": true}})
				if err != nil {
					t.Fatal(err)
				}
				if got := result.Content[0].(*mcp.TextContent).Text; !result.IsError || !strings.Contains(got, "LANES_BY_FILTER") || writes.Load() != 0 {
					t.Fatalf("got %s after %d writes, want LANES_BY_FILTER after none", got, writes.Load())
				}
			}
		})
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
	for _, tc := range []struct {
		name, updated string
		takeOver      bool
		want          string
		forbid        string
	}{
		{"zero updated", "0001-01-01T00:00:00Z", true, "did not state when", "0001-01-01"},
		{"non-UTC zero updated", "0001-01-01T00:00:00+02:00", true, "did not state when", "0001-01-01"},
		{"zero updated without take_over", "0001-01-01T00:00:00Z", false, "pass the claim_id", "take_over=true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusTeapot)
					return
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/user"):
					fmt.Fprint(w, `{"id":1,"username":"alex"}`)
				case strings.HasSuffix(r.URL.Path, "/views"):
					fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
				default:
					fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":3,"updated":%q,"assignees":[{"id":1,"username":"alex"}],"comment_count":1,"comments":[{"id":1,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}]}`,
						tc.updated, fmt.Sprintf(claimForm, "demo-agent"), old)
				}
			})
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task",
				Arguments: map[string]any{"task_id": 7, "worker": "second-agent", "take_over": tc.takeOver}})
			if err != nil {
				t.Fatal(err)
			}
			content, ok := result.Content[0].(*mcp.TextContent)
			if !ok {
				t.Fatalf("unexpected content type %T", result.Content[0])
			}
			said := content.Text
			if !result.IsError || strings.Contains(said, tc.forbid) || strings.Contains(said, "0001-01-01") || !strings.Contains(said, tc.want) {
				t.Fatalf("got %s", said)
			}
		})
	}
}

// TestEdited verifies which Vikunja 2.9.1 single-task fields abort a takeover when changed between the
// two reads and which volatile, formatting, or ordering-only differences are ignored.
func TestEdited(t *testing.T) {
	old := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	now := time.Now().UTC().Format(time.RFC3339)
	base := fmt.Sprintf(`"updated":%q,"buckets":[{"id":2,"title":"Doing","project_view_id":10,"count":1}],"assignees":[{"id":1,"username":"alex"}]`, old)
	for _, tc := range []struct {
		name, before, after string
		wantEdited          bool
	}{
		{"identical", base, base, false},
		{"updated ignored", base, fmt.Sprintf(`"updated":%q,"buckets":[{"id":2,"title":"Doing","project_view_id":10,"count":1}],"assignees":[{"id":1,"username":"alex"}]`, now), false},
		{"bucket count ignored", base, fmt.Sprintf(`"updated":%q,"buckets":[{"id":2,"title":"Doing","project_view_id":10,"count":9}],"assignees":[{"id":1,"username":"alex"}]`, old), false},
		{"attachments null vs empty", base + `,"attachments":null`, base + `,"attachments":[]`, false},
		{"attachments reordered and uploader renamed",
			base + `,"attachments":[{"id":1,"created_by":{"id":1,"name":"A"}},{"id":2,"created_by":{"id":2,"name":"B"}}]`,
			base + `,"attachments":[{"id":2,"created_by":{"id":2,"name":"B2"}},{"id":1,"created_by":{"id":1,"name":"A2"}}]`, false},
		{"assignees reordered and renamed",
			fmt.Sprintf(`"updated":%q,"buckets":[{"id":2,"title":"Doing","project_view_id":10,"count":1}],"assignees":[{"id":1,"username":"alex","name":"A"},{"id":2,"username":"sam","name":"S"}]`, old),
			fmt.Sprintf(`"updated":%q,"buckets":[{"id":2,"title":"Doing","project_view_id":10,"count":1}],"assignees":[{"id":2,"username":"sam","name":"S2"},{"id":1,"username":"alex","name":"A2"}]`, old), false},
		{"labels reordered",
			base + `,"labels":[{"id":1,"title":"a"},{"id":2,"title":"b"}]`,
			base + `,"labels":[{"id":2,"title":"b"},{"id":1,"title":"a"}]`, false},
		{"reminders null vs empty", base + `,"reminders":null`, base + `,"reminders":[]`, false},
		{"reminders reordered and reformatted",
			base + `,"reminders":[{"reminder":"2027-01-01T00:00:00Z","relative_period":0},{"reminder":"2027-01-02T00:00:00Z","relative_period":60}]`,
			base + `,"reminders":[{ "relative_period": 60, "reminder": "2027-01-02T00:00:00Z" },{"relative_period":0,"reminder":"2027-01-01T00:00:00Z"}]`, false},
		{"end_date changed", base + `,"end_date":"0001-01-01T00:00:00Z"`, base + `,"end_date":"2027-01-02T00:00:00Z"`, true},
		{"hex_color changed", base + `,"hex_color":""`, base + `,"hex_color":"ff0000"`, true},
		{"done_at changed", base + `,"done_at":"0001-01-01T00:00:00Z"`, base + `,"done_at":"2027-01-02T00:00:00Z"`, true},
		{"cover_image_attachment_id changed", base + `,"cover_image_attachment_id":0`, base + `,"cover_image_attachment_id":5`, true},
		{"attachment added", base + `,"attachments":[]`, base + `,"attachments":[{"id":1}]`, true},
		{"attachment removed", base + `,"attachments":[{"id":1}]`, base + `,"attachments":[]`, true},
		{"reminder changed",
			base + `,"reminders":[{"reminder":"2027-01-01T00:00:00Z","relative_period":0}]`,
			base + `,"reminders":[{"reminder":"2027-01-03T00:00:00Z","relative_period":0}]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var sawAfter, gaveUp bool
			var comments []string
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch {
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/user"):
					fmt.Fprint(w, `{"id":1,"username":"alex"}`)
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/views"):
					fmt.Fprint(w, `{"items":[{"id":10,"view_kind":"kanban","default_bucket_id":1,"done_bucket_id":3}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/buckets/tasks"):
					fmt.Fprint(w, `{"items":[{"id":1,"title":"To-Do","project_view_id":10,"tasks":[]},{"id":2,"title":"Doing","project_view_id":10,"tasks":[]}]}`)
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
				case r.Method == http.MethodGet:
					extra := tc.before
					if len(comments) > 0 {
						extra = tc.after
						sawAfter = true
					}
					all := []string{fmt.Sprintf(`{"id":1,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`, fmt.Sprintf(claimForm, "demo-agent"), old)}
					for i, c := range comments {
						all = append(all, fmt.Sprintf(`{"id":%d,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`, i+2, c, now))
					}
					fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":3,%s,"comment_count":%d,"comments":[%s]}`,
						extra, len(all), strings.Join(all, ","))
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusTeapot)
				}
			})
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task",
				Arguments: map[string]any{"task_id": 7, "worker": "second-agent", "take_over": true}})
			if err != nil {
				t.Fatal(err)
			}
			content, ok := result.Content[0].(*mcp.TextContent)
			if !ok {
				t.Fatalf("unexpected content type %T", result.Content[0])
			}
			said := content.Text
			mu.Lock()
			defer mu.Unlock()
			if !sawAfter {
				t.Fatalf("mock never served post-comment read (said=%s)", said)
			}
			if tc.wantEdited {
				if !result.IsError || !strings.Contains(said, "meanwhile") || !gaveUp {
					t.Fatalf("want meanwhile give-up, got isError=%t gaveUp=%t said=%s", result.IsError, gaveUp, said)
				}
				return
			}
			if result.IsError || gaveUp {
				t.Fatalf("want success, got isError=%t gaveUp=%t said=%s", result.IsError, gaveUp, said)
			}
		})
	}
}

// TestTakeoverRepeatRefusesReassignedTask verifies that repeating a stopped takeover cannot proceed
// after the task left work in progress or its assignees changed from what the takeover recorded.
func TestTakeoverRepeatRefusesReassignedTask(t *testing.T) {
	old := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	taken := time.Now().UTC().Add(-10 * time.Hour).Format(time.RFC3339)
	prior := fmt.Sprintf(`{"id":1,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
		fmt.Sprintf(claimForm, "demo-agent"), old)
	priorSelf := fmt.Sprintf(`{"id":1,"comment":%q,"created":%q,"author":{"id":3,"username":"bot-example"}}`,
		fmt.Sprintf(claimForm, "demo-agent"), old)
	takeFromAlex := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over from demo-agent. Reference: abcdefgh2345. Assignees: 1</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	takeFromAlexLegacy := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over from demo-agent. Reference: abcdefgh2345</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	takeFromAlexAndBot := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over from demo-agent. Reference: abcdefgh2345. Assignees: 1, 3</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	takeSelf := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over from demo-agent. Reference: abcdefgh2345. Assignees: 3</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	takeUnclaimed := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over a task that nobody had claimed</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	takeUnclaimedAlex := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over a task that nobody had claimed. Assignees: 1</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	takeUnclaimedBot := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over a task that nobody had claimed. Assignees: 3</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	takeUnclaimedAlexBot := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over a task that nobody had claimed. Assignees: 1, 3</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	for _, tc := range []struct {
		name        string
		kanban      bool
		withoutFlag bool
		lane        string
		assignees   string
		comments    string
		count       int
		want        string
	}{
		{
			name:      "moved to To-Do still assigned to earlier holder",
			kanban:    true,
			lane:      `[{"id":1,"title":"To-Do","project_view_id":10,"count":1}]`,
			assignees: `[{"id":1,"username":"alex"}]`,
			comments:  prior + "," + takeFromAlex,
			count:     2,
			want:      "To-Do",
		},
		{
			name:      "claimed takeover moved to To-Do with both assigned",
			kanban:    true,
			lane:      `[{"id":1,"title":"To-Do","project_view_id":10,"count":1}]`,
			assignees: `[{"id":1,"username":"alex"},{"id":3,"username":"bot-example"}]`,
			comments:  prior + "," + takeFromAlex,
			count:     2,
			want:      "To-Do",
		},
		{
			name:      "claimed takeover extra assignee added in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":1,"username":"alex"},{"id":2,"username":"sam"},{"id":3,"username":"bot-example"}]`,
			comments:  prior + "," + takeFromAlex,
			count:     2,
			want:      "sam",
		},
		{
			name:      "unclaimed takeover moved to To-Do and assigned to sam",
			kanban:    true,
			lane:      `[{"id":1,"title":"To-Do","project_view_id":10,"count":1}]`,
			assignees: `[{"id":2,"username":"sam"}]`,
			comments:  takeUnclaimed,
			count:     1,
			want:      "To-Do",
		},
		{
			name:      "unclaimed takeover all recorded assignees removed in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[]`,
			comments:  takeUnclaimedAlex,
			count:     1,
			want:      "nobody is assigned",
		},
		{
			name:      "unclaimed takeover reassigned in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":2,"username":"sam"}]`,
			comments:  takeUnclaimedAlex,
			count:     1,
			want:      "sam",
		},
		{
			name:      "unclaimed takeover extra assignee added in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":1,"username":"alex"},{"id":2,"username":"sam"}]`,
			comments:  takeUnclaimedAlex,
			count:     1,
			want:      "sam",
		},
		{
			name:      "unclaimed takeover without recorded assignees fails closed in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":2,"username":"sam"}]`,
			comments:  takeUnclaimed,
			count:     1,
			want:      "sam",
		},
		{
			name:        "claimed takeover moved to To-Do with both assigned without take_over",
			kanban:      true,
			withoutFlag: true,
			lane:        `[{"id":1,"title":"To-Do","project_view_id":10,"count":1}]`,
			assignees:   `[{"id":1,"username":"alex"},{"id":3,"username":"bot-example"}]`,
			comments:    prior + "," + takeFromAlex,
			count:       2,
			want:        "To-Do",
		},
		{
			name:        "claimed takeover assignees cleared in Doing without take_over",
			kanban:      true,
			withoutFlag: true,
			lane:        `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees:   `[]`,
			comments:    prior + "," + takeFromAlex,
			count:       2,
			want:        "nobody is assigned",
		},
		{
			name:      "claimed takeover with bot recorded and removed in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":1,"username":"alex"}]`,
			comments:  prior + "," + takeFromAlexAndBot,
			count:     2,
			want:      "changed since the takeover began",
		},
		{
			name:      "self takeover bot removed in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[]`,
			comments:  priorSelf + "," + takeSelf,
			count:     2,
			want:      "nobody is assigned",
		},
		{
			name:      "unclaimed takeover only bot recorded and removed in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[]`,
			comments:  takeUnclaimedBot,
			count:     1,
			want:      "nobody is assigned",
		},
		{
			name:      "unclaimed takeover alex and bot recorded and bot removed in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":1,"username":"alex"}]`,
			comments:  takeUnclaimedAlexBot,
			count:     1,
			want:      "changed since the takeover began",
		},
		{
			name:      "legacy claimed takeover without recorded assignees fails closed",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":1,"username":"alex"}]`,
			comments:  prior + "," + takeFromAlexLegacy,
			count:     2,
			want:      "alex",
		},
		{
			name:      "kanban task with empty buckets refused",
			kanban:    true,
			lane:      `[]`,
			assignees: `[{"id":1,"username":"alex"}]`,
			comments:  prior + "," + takeFromAlex,
			count:     2,
			want:      "is not in the lane Doing",
		},
		{
			name:      "unclaimed takeover bot assigned and sam added in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":1,"username":"alex"},{"id":2,"username":"sam"},{"id":3,"username":"bot-example"}]`,
			comments:  takeUnclaimedAlex,
			count:     1,
			want:      "sam",
		},
		{
			name:        "unclaimed takeover bot assigned and sam added in Doing without take_over",
			kanban:      true,
			withoutFlag: true,
			lane:        `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees:   `[{"id":1,"username":"alex"},{"id":2,"username":"sam"},{"id":3,"username":"bot-example"}]`,
			comments:    takeUnclaimedAlex,
			count:       1,
			want:        "sam",
		},
		{
			name:      "unclaimed takeover bot assigned and alex removed in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":3,"username":"bot-example"}]`,
			comments:  takeUnclaimedAlex,
			count:     1,
			want:      "changed since the takeover began",
		},
		{
			name:        "unclaimed takeover bot assigned and alex removed in Doing without take_over",
			kanban:      true,
			withoutFlag: true,
			lane:        `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees:   `[{"id":3,"username":"bot-example"}]`,
			comments:    takeUnclaimedAlex,
			count:       1,
			want:        "changed since the takeover began",
		},
		{
			name:      "claimed takeover completed and sam added in Doing",
			kanban:    true,
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":2,"username":"sam"},{"id":3,"username":"bot-example"}]`,
			comments:  prior + "," + takeFromAlex,
			count:     2,
			want:      "sam",
		},
		{
			name:        "claimed takeover completed and sam added in Doing without take_over",
			kanban:      true,
			withoutFlag: true,
			lane:        `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees:   `[{"id":2,"username":"sam"},{"id":3,"username":"bot-example"}]`,
			comments:    prior + "," + takeFromAlex,
			count:       2,
			want:        "sam",
		},
		{
			name:      "no kanban view reassigned exclusively to sam",
			kanban:    false,
			lane:      `[]`,
			assignees: `[{"id":2,"username":"sam"}]`,
			comments:  prior + "," + takeFromAlex,
			count:     2,
			want:      "sam",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusTeapot)
					return
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/comments"):
					t.Errorf("unexpected comments read %s", r.URL.Path)
					w.WriteHeader(http.StatusTeapot)
				case strings.HasSuffix(r.URL.Path, "/user"):
					fmt.Fprint(w, `{"id":3,"username":"bot-example","bot_owner_id":1}`)
				case strings.HasSuffix(r.URL.Path, "/views"):
					if tc.kanban {
						fmt.Fprint(w, `{"items":[{"id":10,"view_kind":"kanban","default_bucket_id":1,"done_bucket_id":3}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
						return
					}
					fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
				case strings.HasSuffix(r.URL.Path, "/buckets/tasks"):
					fmt.Fprint(w, `{"items":[{"id":1,"title":"To-Do","project_view_id":10,"tasks":[]},{"id":2,"title":"Doing","project_view_id":10,"tasks":[]}]}`)
				default:
					fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":3,"updated":%q,"buckets":%s,"assignees":%s,"comment_count":%d,"comments":[%s]}`,
						taken, tc.lane, tc.assignees, tc.count, tc.comments)
				}
			})
			args := map[string]any{"task_id": 7, "claim_id": "abcdefgh2346", "take_over": !tc.withoutFlag}
			if tc.withoutFlag {
				delete(args, "take_over")
			}
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task", Arguments: args})
			if err != nil {
				t.Fatal(err)
			}
			content, ok := result.Content[0].(*mcp.TextContent)
			if !ok {
				t.Fatalf("unexpected content type %T", result.Content[0])
			}
			said := content.Text
			if !result.IsError || !strings.Contains(said, `"code":"conflict"`) || !strings.Contains(said, tc.want) {
				t.Fatalf("want conflict naming %s, got isError=%t said=%s", tc.want, result.IsError, said)
			}
		})
	}
}

// TestTakeoverRepeatCompletedAndBlockingLane verifies that a takeover moved to a configured
// blocking lane is refused (with or without take_over), while a completed claimed takeover in
// lanes.in_progress stays idempotent both alone and when another recorded assignee remains.
func TestTakeoverRepeatCompletedAndBlockingLane(t *testing.T) {
	old := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	taken := time.Now().UTC().Add(-10 * time.Hour).Format(time.RFC3339)
	prior := fmt.Sprintf(`{"id":1,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
		fmt.Sprintf(claimForm, "demo-agent"), old)
	takeFromAlex := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over from demo-agent. Reference: abcdefgh2345. Assignees: 1</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	takeFromAlexAndBot := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over from demo-agent. Reference: abcdefgh2345. Assignees: 1, 3</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	takeFromAlexAndSam := fmt.Sprintf(`{"id":2,"comment":"<h3>Claim</h3><p>second-agent takes this task. Reference: abcdefgh2346</p><p>It takes over from demo-agent. Reference: abcdefgh2345. Assignees: 1, 2</p>","created":%q,"author":{"id":3,"username":"bot-example"}}`,
		taken)
	policyPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(policyPath, []byte("[lanes]\nblocking = [\"Review\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	policy, err := config.LoadPolicy(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		withoutFlag bool
		lane        string
		assignees   string
		comments    string
		wantErr     string
	}{
		{
			name:      "blocking lane refused with take_over",
			lane:      `[{"id":4,"title":"Review","project_view_id":10,"count":1}]`,
			assignees: `[{"id":1,"username":"alex"},{"id":3,"username":"bot-example"}]`,
			comments:  prior + "," + takeFromAlex,
			wantErr:   "Review",
		},
		{
			name:        "blocking lane refused without take_over",
			withoutFlag: true,
			lane:        `[{"id":4,"title":"Review","project_view_id":10,"count":1}]`,
			assignees:   `[{"id":1,"username":"alex"},{"id":3,"username":"bot-example"}]`,
			comments:    prior + "," + takeFromAlex,
			wantErr:     "Review",
		},
		{
			name:      "completed takeover alone in Doing with take_over",
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":3,"username":"bot-example"}]`,
			comments:  prior + "," + takeFromAlex,
		},
		{
			name:        "completed takeover alone in Doing without take_over",
			withoutFlag: true,
			lane:        `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees:   `[{"id":3,"username":"bot-example"}]`,
			comments:    prior + "," + takeFromAlex,
		},
		{
			name:      "completed takeover keeping sam in Doing with take_over",
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":2,"username":"sam"},{"id":3,"username":"bot-example"}]`,
			comments:  prior + "," + takeFromAlexAndSam,
		},
		{
			name:        "completed takeover keeping sam in Doing without take_over",
			withoutFlag: true,
			lane:        `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees:   `[{"id":2,"username":"sam"},{"id":3,"username":"bot-example"}]`,
			comments:    prior + "," + takeFromAlexAndSam,
		},
		{
			name:      "completed takeover with pre-assigned bot in Doing",
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":3,"username":"bot-example"}]`,
			comments:  prior + "," + takeFromAlexAndBot,
		},
		{
			name:      "claimed takeover with co-assignee sam dropped in Doing",
			lane:      `[{"id":2,"title":"Doing","project_view_id":10,"count":1}]`,
			assignees: `[{"id":3,"username":"bot-example"}]`,
			comments:  prior + "," + takeFromAlexAndSam,
			wantErr:   "changed since the takeover began",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusTeapot)
					return
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/user"):
					fmt.Fprint(w, `{"id":3,"username":"bot-example","bot_owner_id":1}`)
				case strings.HasSuffix(r.URL.Path, "/views"):
					fmt.Fprint(w, `{"items":[{"id":10,"view_kind":"kanban","default_bucket_id":1,"done_bucket_id":3}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case strings.HasSuffix(r.URL.Path, "/buckets/tasks"):
					fmt.Fprint(w, `{"items":[{"id":1,"title":"To-Do","project_view_id":10,"tasks":[]},{"id":2,"title":"Doing","project_view_id":10,"tasks":[]},{"id":4,"title":"Review","project_view_id":10,"tasks":[]}]}`)
				default:
					fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","project_id":3,"updated":%q,"buckets":%s,"assignees":%s,"comment_count":2,"comments":[%s]}`,
						taken, tc.lane, tc.assignees, tc.comments)
				}
			}))
			t.Cleanup(upstream.Close)
			actors, err := config.NewActors(nil, "", func(name string) string {
				if strings.HasSuffix(name, "_FILE") {
					return ""
				}
				return "synthetic-secret"
			})
			if err != nil {
				t.Fatal(err)
			}
			settings := config.Settings{URL: upstream.URL, Timezone: time.UTC, Timeout: 20 * time.Second, Deadline: 20 * time.Second}
			server, err := tools.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, tools.Backend{
				Settings: settings,
				Policy:   policy,
				Actors:   actors,
				Client:   vikunja.NewClient(upstream.URL, settings.Timeout, nil),
				Log:      slog.New(slog.DiscardHandler),
			})
			if err != nil {
				t.Fatal(err)
			}
			here, there := mcp.NewInMemoryTransports()
			if _, err := server.Connect(t.Context(), there, nil); err != nil {
				t.Fatal(err)
			}
			session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), here, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := session.Close(); err != nil {
					t.Error(err)
				}
			})
			args := map[string]any{"task_id": 7, "claim_id": "abcdefgh2346", "take_over": !tc.withoutFlag}
			if tc.withoutFlag {
				delete(args, "take_over")
			}
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task", Arguments: args})
			if err != nil {
				t.Fatal(err)
			}
			content, ok := result.Content[0].(*mcp.TextContent)
			if !ok {
				t.Fatalf("unexpected content type %T", result.Content[0])
			}
			said := content.Text
			if tc.wantErr != "" {
				if !result.IsError || !strings.Contains(said, `"code":"conflict"`) || !strings.Contains(said, tc.wantErr) {
					t.Fatalf("want conflict naming %s, got isError=%t said=%s", tc.wantErr, result.IsError, said)
				}
				return
			}
			if result.IsError {
				t.Fatalf("want success, got %s", said)
			}
		})
	}
}
