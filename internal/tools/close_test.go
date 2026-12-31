package tools_test

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

func TestParseClosingTaskRefs(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "empty_body",
			body: "",
			want: nil,
		},
		{
			name: "single_closes",
			body: "Summary\n\nCloses DEMO-12\n",
			want: []string{"DEMO-12"},
		},
		{
			name: "all_keywords_and_colon_and_bullets",
			body: strings.Join([]string{
				"Close APP-1",
				"Closed: APP-2",
				"  - fixes: APP-3, APP-4 and APP-5",
				"* Fix APP-6",
				"FIXED APP-7.",
				"Closes:APP-8, and APP-9",
			}, "\n"),
			want: []string{"APP-1", "APP-2", "APP-3", "APP-4", "APP-5", "APP-6", "APP-7", "APP-8", "APP-9"},
		},
		{
			name: "multiple_whitespace_and_dedup_case_insensitive",
			body: "Closes DEMO-12 demo-12 DEMO-13, Demo-13, APP2-99\nFixes app2-99\n",
			want: []string{"DEMO-12", "DEMO-13", "APP2-99"},
		},
		{
			name: "crlf_line_endings",
			body: "Intro\r\nCloses DEMO-4\r\nFixes DEMO-5\r\n",
			want: []string{"DEMO-4", "DEMO-5"},
		},
		{
			name: "rejects_bare_github_issue",
			body: "Closes #12\nFixes #34, #56\n",
			want: nil,
		},
		{
			name: "rejects_multi_hyphen_and_bad_boundaries",
			body: strings.Join([]string{
				"Closes CVE-2026-1234",
				"Fixes foo-bar-12",
				"Closes DEMO-12a",
				"Closes DEMO-12-extra",
				"Closes DEMO-12_bar",
				"Closes DEMO-12.5",
				"Closes 123-45",
				"ClosesDEMO-12",
				"Fixes the crash in parser-2",
				"Closes DEMO-12and DEMO-13",
			}, "\n"),
			want: nil,
		},
		{
			name: "valid_ref_before_invalid_ref_stops_cleanly",
			body: "Closes DEMO-12, CVE-2026-1234\nFixes APP-3, foo-bar-12\n",
			want: []string{"DEMO-12", "APP-3"},
		},
		{
			name: "ignores_fenced_backtick_and_tilde_blocks",
			body: strings.Join([]string{
				"```markdown",
				"Closes DEMO-1",
				"~~~",
				"Closes DEMO-2",
				"```",
				"Closes DEMO-3",
				"````text",
				"```",
				"Closes DEMO-4",
				"````",
				"~~~",
				"Closes DEMO-5",
				"~~~",
				"Closes DEMO-6",
			}, "\n"),
			want: []string{"DEMO-3", "DEMO-6"},
		},
		{
			name: "inline_backticks_do_not_open_fence",
			body: "```inline```\nCloses DEMO-10\n",
			want: []string{"DEMO-10"},
		},
		{
			name: "ignores_html_comments_including_multiline",
			body: strings.Join([]string{
				"<!-- Closes DEMO-1 -->",
				"<!--",
				"```",
				"Closes DEMO-2",
				"-->",
				"Closes <!-- DEMO-3 --> DEMO-4",
				"<!-- note --> Closes DEMO-5 <!-- tail -->",
				"Closes DEMO-6",
			}, "\n"),
			want: []string{"DEMO-4", "DEMO-5", "DEMO-6"},
		},
		{
			name: "comment_markers_inside_fence_ignored",
			body: strings.Join([]string{
				"```html",
				"<!--",
				"```",
				"Closes DEMO-7",
			}, "\n"),
			want: []string{"DEMO-7"},
		},
		{
			name: "rejects_over_18_digit_ref",
			body: "Fixes BUILD-2026122901020304050\n",
			want: nil,
		},
		{
			name: "accepts_18_digit_ref",
			body: "Fixes BUILD-123456789012345678\n",
			want: []string{"BUILD-123456789012345678"},
		},
		{
			name: "unclosed_html_comment_inside_inline_code",
			body: "Fix `<!--` parsing\nCloses DEMO-12\n",
			want: []string{"DEMO-12"},
		},
		{
			name: "double_backtick_inline_code_with_comment_marker",
			body: "Fix ``<!-- foo `` bar\nCloses DEMO-12\n",
			want: []string{"DEMO-12"},
		},
		{
			name: "unmatched_backtick_does_not_hide_html_comment",
			body: "Note ` <!--\nCloses DEMO-1\n-->\nCloses DEMO-2\n",
			want: []string{"DEMO-2"},
		},
		{
			name: "android_ref_not_swallowed_as_and",
			body: "Closes DEMO-1, android-5\n",
			want: []string{"DEMO-1", "android-5"},
		},
		{
			name: "linear_time_long_single_backtick_run",
			body: strings.Repeat("``", 130000) + "<!--\nCloses DEMO-12\n",
			want: nil,
		},
		{
			name: "linear_time_repeated_paired_backticks",
			body: strings.Repeat("`` `", 20000) + "<!--\nCloses DEMO-12\n",
			want: nil,
		},
		{
			name: "linear_time_paired_backticks_then_comment_in_code_span",
			// Trailing space keeps length-2 and length-1 runs separate; 501 is divisible by 3 pairs.
			body: strings.Repeat("`` ` ", 501) + "`<!--`\nCloses DEMO-12\n",
			want: []string{"DEMO-12"},
		},
		{
			name: "linear_time_even_double_backticks_then_comment",
			body: strings.Repeat("`` ", 5000) + "<!--\nCloses DEMO-12\n",
			want: nil,
		},
		{
			name: "linear_time_even_double_backticks_then_comment_in_code_span",
			body: strings.Repeat("`` ", 5000) + "``<!--``\nCloses DEMO-12\n",
			want: []string{"DEMO-12"},
		},
		{
			name: "linear_time_increasing_unmatched_backtick_runs",
			body: func() string {
				var b strings.Builder
				for n := 1; n <= 200; n++ {
					b.WriteString(strings.Repeat("`", n))
					b.WriteByte(' ')
				}
				b.WriteString("<!--\nCloses DEMO-12\n")
				return b.String()
			}(),
			want: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tools.ParseClosingTaskRefs(tc.body)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("got %v (%v), want %v", got, err, tc.want)
			}
		})
	}
}

// A stranger may write the body, so only a line that a reader sees closes a task.
func TestParseClosingTaskRefsTakesOnlyShownLines(t *testing.T) {
	deep := func(levels int) string { return strings.Repeat("- ", levels) + "a\n\nCloses DEMO-1\n" }
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"definition_title", "[x]: https://example.com \"\nCloses DEMO-1\n\"\n\nCloses DEMO-2", []string{"DEMO-2"}},
		{"link_title", "[x](https://example.com \"\nCloses DEMO-1\n\")\nCloses DEMO-2", []string{"DEMO-2"}},
		{"image_alt", "![\nCloses DEMO-1\n](https://example.com/a.png)\nCloses DEMO-2", []string{"DEMO-2"}},
		{"image_title", "![a](https://example.com/a.png '\nCloses DEMO-1\n')\nCloses DEMO-2", []string{"DEMO-2"}},
		{"attribute", "<a title=\"\nCloses DEMO-1\n\"></a>\nCloses DEMO-2", []string{"DEMO-2"}},
		{"attribute_over_paragraphs", "<div title=\"\n\nCloses DEMO-1\n\n<div>\"></div>\n\nCloses DEMO-2", []string{"DEMO-2"}},
		{"script", "<script>\nCloses DEMO-1\n</script>\n\nCloses DEMO-2", []string{"DEMO-2"}},
		{"collapsed", "<details>\n\nCloses DEMO-1\n\n</details>\n\nCloses DEMO-2", []string{"DEMO-2"}},
		{"raw_html_has_no_line_breaks", "<p>a\nCloses DEMO-1\nb</p>\n\nCloses DEMO-2", []string{"DEMO-2"}},
		{"unused_footnote", "[^1]: a\nCloses DEMO-1\n\n    Closes DEMO-3\n\nCloses DEMO-2", []string{"DEMO-2"}},
		{"code_over_lines", "`a\nCloses DEMO-1\nb`\n\n    Closes DEMO-3\n\nCloses DEMO-2", []string{"DEMO-2"}},
		{"quotation", "> a\nCloses DEMO-1\n\nCloses DEMO-2", []string{"DEMO-2"}},
		{"struck", "~~a\nCloses DEMO-1\nb~~\nCloses DEMO-2", []string{"DEMO-2"}},
		{"task_box", "- [ ] Closes DEMO-1\n- [x] Closes DEMO-2", nil},
		{"line_goes_on_in_a_link", "Closes [DEMO-1](https://example.com)\nCloses DEMO-2 [x](https://example.com)", []string{"DEMO-2"}},
		{"line_breaks", "a\nCloses DEMO-1  \nb\\\nCloses DEMO-2\\\nc<br>Closes DEMO-3", []string{"DEMO-1", "DEMO-2", "DEMO-3"}},
		{"line_after_an_element", "<details>\n<summary>a</summary>\nCloses DEMO-1\n</details>\nCloses DEMO-2", []string{"DEMO-2"}},
		{"line_after_an_aligned_image", "<p align=\"center\"><img src=\"a.png\"></p>\nCloses DEMO-1\n\n<hr>\nCloses DEMO-2", []string{"DEMO-1", "DEMO-2"}},
		{"numbered_list", "1. a\n   Closes DEMO-1\n2. Closes DEMO-3\n\nCloses DEMO-2", []string{"DEMO-2"}},
		{"headings", "# Closes DEMO-1\n\nCloses DEMO-2\n---\na", []string{"DEMO-1", "DEMO-2"}},
		{"items", "- a\n\n  Closes DEMO-1\n  * Closes DEMO-2", []string{"DEMO-1", "DEMO-2"}},
		{"table_row", "Closes DEMO-2 | b\n--|--\nCloses DEMO-1 | c", []string{"DEMO-2", "DEMO-1"}},
		{"many_levels", deep(100), []string{"DEMO-1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := tools.ParseClosingTaskRefs(tc.body); err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("got %v (%v), want %v", got, err, tc.want)
			}
		})
	}
	for name, body := range map[string]string{
		"lists":         deep(101),
		"html_elements": strings.Repeat("<ul><li>", 300) + "\n\nCloses DEMO-1\n",
	} {
		if got, err := tools.ParseClosingTaskRefs(body); err == nil || got != nil {
			t.Errorf("%s: got %v (%v), want an error", name, got, err)
		}
	}
}

var validClosingRefRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-[0-9]{1,18}$`)

func FuzzParseClosingTaskRefs(f *testing.F) {
	for _, seed := range []string{
		"",
		"Closes DEMO-12",
		"  - fixes: APP-1, APP-2 and app-1.\n",
		"```md\nCloses DEMO-9\n```\nCloses DEMO-10",
		"<!--\nCloses DEMO-1\n-->\nFix `<!--` here\nCloses DEMO-2",
		"Closes #12, CVE-2026-1234, BUILD-2026122901020304050",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		refs, _ := tools.ParseClosingTaskRefs(body)
		seen := make(map[string]bool, len(refs))
		for _, ref := range refs {
			if !validClosingRefRe.MatchString(ref) {
				t.Fatalf("invalid ref %q from %q", ref, body)
			}
			key := strings.ToLower(ref)
			if seen[key] {
				t.Fatalf("duplicate ref %q from %q", ref, body)
			}
			seen[key] = true
		}
		if len(refs) > 0 {
			again, err := tools.ParseClosingTaskRefs("Closes " + strings.Join(refs, ", "))
			if err != nil || !slices.Equal(again, refs) {
				t.Fatalf("round-trip mismatch: got %v, want %v", again, refs)
			}
		}
	})
}

type closeFakeTask struct {
	id          int64
	index       int64
	projectID   int64
	identifier  string
	title       string
	description string
	done        bool
	repeatAfter int64
	repeatMode  int
	dueDate     string
	labels      []vikunja.Label
	buckets     []vikunja.Bucket
	related     map[string][]vikunja.Task
	comments    []vikunja.Comment
}

type closeFakeBoard struct {
	mu                sync.Mutex
	projects          []vikunja.Project
	tasks             map[int64]*closeFakeTask
	lanes             []vikunja.Bucket
	doneBucket        int64
	noKanban          bool
	writes            []string
	nextComment       int64
	partialComment    bool
	failMove          bool
	echoSecret        string
	projectsStatus    int
	byIndexRedirectTo string
	byIndexStatus     map[string]int
	taskGetStatus     map[int64]int
	commentPostStatus int
}

func newCloseFakeBoard(tasks ...*closeFakeTask) *closeFakeBoard {
	b := &closeFakeBoard{
		projects: []vikunja.Project{{ID: 3, Title: "Demo", Identifier: "DEMO"}},
		tasks:    map[int64]*closeFakeTask{},
		lanes: []vikunja.Bucket{
			{ID: 1, Title: "To-Do", ProjectViewID: 9},
			{ID: 2, Title: "Doing", ProjectViewID: 9},
			{ID: 3, Title: "Review", ProjectViewID: 9},
			{ID: 4, Title: "Done", ProjectViewID: 9},
		},
		doneBucket:  4,
		nextComment: 100,
	}
	for _, task := range tasks {
		if task.projectID == 0 {
			task.projectID = 3
		}
		if task.index == 0 {
			task.index = task.id
		}
		if task.identifier == "" {
			task.identifier = fmt.Sprintf("DEMO-%d", task.index)
		}
		if task.title == "" {
			task.title = "Task " + task.identifier
		}
		b.tasks[task.id] = task
	}
	return b
}

func (b *closeFakeBoard) toAPI(task *closeFakeTask) map[string]any {
	labels := task.labels
	if labels == nil {
		labels = []vikunja.Label{}
	}
	buckets := task.buckets
	if buckets == nil {
		buckets = []vikunja.Bucket{}
	}
	out := map[string]any{
		"id":           task.id,
		"index":        task.index,
		"project_id":   task.projectID,
		"identifier":   task.identifier,
		"title":        task.title,
		"description":  task.description,
		"done":         task.done,
		"repeat_after": task.repeatAfter,
		"repeat_mode":  task.repeatMode,
		"due_date":     task.dueDate,
		"labels":       labels,
		"buckets":      buckets,
	}
	if task.related != nil {
		out["related_tasks"] = task.related
	}
	return out
}

func (b *closeFakeBoard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	route := strings.TrimPrefix(r.URL.Path, "/api/v2")
	b.mu.Lock()
	defer b.mu.Unlock()

	if r.Method != http.MethodGet {
		b.writes = append(b.writes, r.Method+" "+route)
	}
	if b.echoSecret != "" && strings.HasPrefix(route, "/tasks/") && r.Method == http.MethodGet {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintf(w, `{"detail":"boom %s"}`, b.echoSecret)
		return
	}

	switch {
	case route == "/projects" && r.Method == http.MethodGet:
		if b.projectsStatus != 0 {
			w.WriteHeader(b.projectsStatus)
			fmt.Fprint(w, `{"detail":"projects error"}`)
			return
		}
		_ = json.MarshalWrite(w, map[string]any{
			"items": b.projects, "page": 1, "per_page": 50, "total": len(b.projects), "total_pages": 1,
		})
	case route == "/projects/3/views" && r.Method == http.MethodGet:
		if b.noKanban {
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			return
		}
		_ = json.MarshalWrite(w, map[string]any{
			"items":       []map[string]any{{"id": 9, "view_kind": "kanban", "done_bucket_id": b.doneBucket}},
			"page":        1,
			"per_page":    50,
			"total":       1,
			"total_pages": 1,
		})
	case route == "/projects/3/views/9/buckets/tasks" && r.Method == http.MethodGet:
		_ = json.MarshalWrite(w, map[string]any{"items": b.lanes})
	case r.Method == http.MethodPut && strings.HasPrefix(route, "/projects/3/views/9/buckets/") && strings.HasSuffix(route, "/tasks"):
		if b.failMove {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"detail":"move failed"}`)
			return
		}
		bucketID, _ := strconv.ParseInt(path.Base(path.Dir(route)), 10, 64)
		var payload struct {
			TaskID int64 `json:"task_id"`
		}
		_ = json.Unmarshal(body, &payload)
		task := b.tasks[payload.TaskID]
		for _, lane := range b.lanes {
			if lane.ID == bucketID {
				task.buckets = []vikunja.Bucket{lane}
				break
			}
		}
		if bucketID == b.doneBucket {
			if task.repeatAfter > 0 || task.repeatMode == 1 {
				task.dueDate = "2031-05-02T09:00:00Z"
			} else {
				task.done = true
			}
		} else {
			task.done = false
		}
		fmt.Fprint(w, `{}`)
	case r.Method == http.MethodGet && strings.HasPrefix(route, "/projects/3/tasks/by-index/"):
		if b.byIndexRedirectTo != "" {
			http.Redirect(w, r, b.byIndexRedirectTo, http.StatusTemporaryRedirect)
			return
		}
		idx, _ := strconv.ParseInt(path.Base(route), 10, 64)
		for _, task := range b.tasks {
			if task.projectID == 3 && task.index == idx {
				_ = json.MarshalWrite(w, b.toAPI(task))
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"detail":"not found"}`)
	case r.Method == http.MethodGet && strings.Contains(route, "/tasks/by-index/"):
		if status := b.byIndexStatus[route]; status != 0 {
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"title":"Forbidden","status":%d,"code":1}`, status)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"detail":"not found"}`)
	case r.Method == http.MethodGet && strings.HasPrefix(route, "/tasks/") && strings.HasSuffix(route, "/comments"):
		idStr := path.Base(path.Dir(route))
		id, _ := strconv.ParseInt(idStr, 10, 64)
		task, ok := b.tasks[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if b.partialComment {
			_ = json.MarshalWrite(w, map[string]any{
				"items":       []vikunja.Comment{},
				"page":        1,
				"per_page":    50,
				"total":       2,
				"total_pages": 1,
			})
			return
		}
		items := task.comments
		if items == nil {
			items = []vikunja.Comment{}
		}
		_ = json.MarshalWrite(w, map[string]any{
			"items":       items,
			"page":        1,
			"per_page":    50,
			"total":       len(items),
			"total_pages": 1,
		})
	case r.Method == http.MethodPost && strings.HasPrefix(route, "/tasks/") && strings.HasSuffix(route, "/comments"):
		if b.commentPostStatus != 0 {
			w.WriteHeader(b.commentPostStatus)
			fmt.Fprint(w, `{"detail":"comment refused"}`)
			return
		}
		id, _ := strconv.ParseInt(path.Base(path.Dir(route)), 10, 64)
		task := b.tasks[id]
		var payload struct {
			Comment string `json:"comment"`
		}
		_ = json.Unmarshal(body, &payload)
		b.nextComment++
		comment := vikunja.Comment{ID: b.nextComment, Comment: payload.Comment}
		task.comments = append(task.comments, comment)
		_ = json.MarshalWrite(w, comment)
	case r.Method == http.MethodPatch && strings.HasPrefix(route, "/tasks/"):
		id, _ := strconv.ParseInt(path.Base(route), 10, 64)
		task := b.tasks[id]
		var patch struct {
			Done *bool `json:"done"`
		}
		_ = json.Unmarshal(body, &patch)
		if patch.Done != nil {
			if *patch.Done && (task.repeatAfter > 0 || task.repeatMode == 1) {
				task.dueDate = "2031-05-02T09:00:00Z"
			} else {
				task.done = *patch.Done
			}
		}
		_ = json.MarshalWrite(w, b.toAPI(task))
	case r.Method == http.MethodGet && strings.HasPrefix(route, "/tasks/"):
		id, _ := strconv.ParseInt(path.Base(route), 10, 64)
		if status := b.taskGetStatus[id]; status != 0 {
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"title":"task read error","status":%d,"code":1}`, status)
			return
		}
		task, ok := b.tasks[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"detail":"not found"}`)
			return
		}
		_ = json.MarshalWrite(w, b.toAPI(task))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func closeBackend(t *testing.T, serverURL string, policy config.Policy, change ...func(*config.Settings)) tools.Backend {
	t.Helper()
	actors, err := config.NewActors(policy.Actors, "", func(name string) string {
		if strings.HasSuffix(name, "_FILE") {
			return ""
		}
		return "ci-test-token-one"
	})
	if err != nil {
		t.Fatal(err)
	}
	settings := config.Settings{
		URL:      serverURL,
		Timezone: time.UTC,
		Timeout:  10 * time.Second,
		Deadline: 10 * time.Second,
	}
	for _, fn := range change {
		fn(&settings)
	}
	return tools.Backend{
		Settings: settings,
		Policy:   policy,
		Actors:   actors,
		Client:   vikunja.NewClient(serverURL, settings.Timeout, nil),
		Log:      slog.New(slog.DiscardHandler),
	}
}

func TestCloseFromCITaskAndBugAndIdempotency(t *testing.T) {
	board := newCloseFakeBoard(
		&closeFakeTask{id: 1, index: 12, title: "Regular task"},
		&closeFakeTask{id: 2, index: 13, title: "Bug task", labels: []vikunja.Label{{ID: 1, Title: "bug"}}},
	)
	srv := httptest.NewServer(board)
	t.Cleanup(srv.Close)
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	backend := closeBackend(t, srv.URL, policy)

	first, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
		Tasks:   []string{"DEMO-12", "demo-12", "DEMO-13"},
		PR:      "https://github.com/example/widget/pull/7",
		Comment: "Shipped fix\r\nDetails",
	})
	if err != nil {
		t.Fatalf("first CloseFromCI failed: %v", err)
	}
	if !first.OK || first.PR != "example/widget#7" || len(first.Tasks) != 2 {
		t.Fatalf("unexpected first report: %+v", first)
	}
	if first.Tasks[0].Status != "closed" || !first.Tasks[0].Changed || !first.Tasks[0].Done || first.Tasks[0].Kind != "task" {
		t.Errorf("unexpected task outcome: %+v", first.Tasks[0])
	}
	if first.Tasks[1].Status != "closed" || !first.Tasks[1].Changed || !first.Tasks[1].Done || first.Tasks[1].Kind != "bug" {
		t.Errorf("unexpected bug outcome: %+v", first.Tasks[1])
	}

	second, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
		Tasks: []string{"DEMO-12", "DEMO-13"},
		PR:    "example/widget#7",
	})
	srv.Close()
	if err != nil {
		t.Fatalf("second CloseFromCI failed: %v", err)
	}
	if !second.OK || len(second.Tasks) != 2 {
		t.Fatalf("unexpected second report: %+v", second)
	}
	for i, outcome := range second.Tasks {
		wantKind := "task"
		if i == 1 {
			wantKind = "bug"
		}
		if outcome.Status != "already_closed" || outcome.Changed || !outcome.Done || outcome.Kind != wantKind {
			t.Errorf("unexpected rerun outcome %d: %+v", i, outcome)
		}
	}
	if len(board.tasks[1].comments) != 1 || !strings.Contains(board.tasks[1].comments[0].Comment, "PR: example/widget#7") {
		t.Errorf("unexpected task comments: %+v", board.tasks[1].comments)
	}
	if len(board.tasks[2].comments) != 1 ||
		!strings.Contains(board.tasks[2].comments[0].Comment, "Resolved (fixed):</p><p>Shipped fix") ||
		!strings.Contains(board.tasks[2].comments[0].Comment, "<p>PR: example/widget#7</p>") {
		t.Errorf("unexpected bug comments: %+v", board.tasks[2].comments)
	}
	if len(board.writes) != 4 {
		t.Errorf("expected exactly 4 writes across both runs, got %d: %v", len(board.writes), board.writes)
	}
}

func TestCloseFromCIRecoversWithoutDuplicateComment(t *testing.T) {
	board := newCloseFakeBoard(&closeFakeTask{
		id:       1,
		index:    12,
		comments: []vikunja.Comment{{ID: 55, Comment: "<p>PR: example/widget#7</p>"}},
	})
	srv := httptest.NewServer(board)
	t.Cleanup(srv.Close)
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	backend := closeBackend(t, srv.URL, policy)

	report, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
		Tasks: []string{"DEMO-12"},
		PR:    "example/widget#7",
	})
	srv.Close()
	if err != nil || !report.OK || report.Tasks[0].Status != "closed" || !report.Tasks[0].Changed || !report.Tasks[0].Done {
		t.Fatalf("expected recovery close without duplicate comment, got report=%+v err=%v", report, err)
	}
	if len(board.tasks[1].comments) != 1 {
		t.Errorf("expected no second comment, got %+v", board.tasks[1].comments)
	}
	if !slices.Equal(board.writes, []string{"PATCH /tasks/1"}) {
		t.Errorf("expected only PATCH /tasks/1, got %v", board.writes)
	}
}

func TestCloseFromCIRepeatingTaskAndBoundary(t *testing.T) {
	board := newCloseFakeBoard(
		&closeFakeTask{
			id:          1,
			index:       1,
			repeatAfter: 86400,
			dueDate:     "2031-05-01T09:00:00Z",
			comments:    []vikunja.Comment{{ID: 1, Comment: "<p>PR: example/widget#70</p>"}},
		},
	)
	srv := httptest.NewServer(board)
	t.Cleanup(srv.Close)
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	backend := closeBackend(t, srv.URL, policy)

	first, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
		Tasks: []string{"DEMO-1"},
		PR:    "example/widget#7",
	})
	if err != nil || !first.OK || first.Tasks[0].Status != "closed" || !first.Tasks[0].Changed {
		srv.Close()
		t.Fatalf("first run failed (PR #70 must not match #7): report=%+v err=%v", first, err)
	}

	board.mu.Lock()
	writesAfterFirst := len(board.writes)
	board.mu.Unlock()

	second, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
		Tasks: []string{"DEMO-1"},
		PR:    "example/widget#7",
	})
	srv.Close()
	if err != nil || !second.OK || second.Tasks[0].Status != "already_recorded" || second.Tasks[0].Changed {
		t.Fatalf("second run failed: report=%+v err=%v", second, err)
	}
	if len(board.writes) != writesAfterFirst {
		t.Errorf("second run wrote unexpectedly: %v", board.writes[writesAfterFirst:])
	}
	if len(board.tasks[1].comments) != 2 {
		t.Errorf("expected exactly 2 comments (existing #70 + new #7), got %+v", board.tasks[1].comments)
	}
}

func TestCloseFromCIPRCommentMatchingAndUnderscores(t *testing.T) {
	cases := []struct {
		name      string
		html      string
		pr        string
		wantMatch bool
	}{
		{"strong_wrapped", "<strong>PR: example/widget#7</strong>", "example/widget#7", true},
		{"strong_label", "<strong>PR:</strong> example/widget#7", "example/widget#7", true},
		{"anchor_ref", `<p>PR: <a href="https://github.com/example/widget/pull/7">example/widget#7</a></p>`, "example/widget#7", true},
		{"code_ref", `<p>PR: <code>example/widget#7</code></p>`, "example/widget#7", true},
		{"anchor_url", `<p>PR: <a href="https://github.com/example/widget/pull/7">https://github.com/example/widget/pull/7</a></p>`, "example/widget#7", true},
		{"url_trailing_period", `<p>PR: https://github.com/example/widget/pull/7.</p>`, "example/widget#7", true},
		{"url_in_parens", `<p>(PR: https://github.com/example/widget/pull/7)</p>`, "example/widget#7", true},
		{"trailing_period", `<p>PR: example/widget#7.</p>`, "example/widget#7", true},
		{"in_parens", `<p>(PR: example/widget#7)</p>`, "example/widget#7", true},
		{"trailing_dash_rejected", `<p>PR: example/widget#7-extra</p>`, "example/widget#7", false},
		{"longer_number_rejected", `<p>PR: example/widget#70</p>`, "example/widget#7", false},
		{"prefixed_label_rejected", `<p>notPR: example/widget#7</p>`, "example/widget#7", false},
		{"url_longer_number_rejected", `<p>PR: https://github.com/example/widget/pull/70</p>`, "example/widget#7", false},
		{"url_trailing_dash_rejected", `<p>PR: https://github.com/example/widget/pull/7-extra</p>`, "example/widget#7", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			board := newCloseFakeBoard(&closeFakeTask{
				id:          1,
				index:       1,
				repeatAfter: 86400,
				comments:    []vikunja.Comment{{ID: 1, Comment: tc.html}},
			})
			srv := httptest.NewServer(board)
			t.Cleanup(srv.Close)
			policy, err := config.LoadPolicy("")
			if err != nil {
				t.Fatal(err)
			}
			report, err := tools.CloseFromCI(t.Context(), closeBackend(t, srv.URL, policy), tools.CloseOptions{
				Tasks: []string{"DEMO-1"},
				PR:    tc.pr,
			})
			srv.Close()
			if err != nil || !report.OK {
				t.Fatalf("unexpected error: report=%+v err=%v", report, err)
			}
			wantStatus := "closed"
			if tc.wantMatch {
				wantStatus = "already_recorded"
			}
			if report.Tasks[0].Status != wantStatus {
				t.Errorf("got status %q, want %q (writes=%v)", report.Tasks[0].Status, wantStatus, board.writes)
			}
		})
	}

	t.Run("underscore_repo_name_round_trips_without_emphasis", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{id: 1, index: 1, repeatAfter: 86400})
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		backend := closeBackend(t, srv.URL, policy)

		first, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/_widget_#7",
		})
		if err != nil || !first.OK || first.Tasks[0].Status != "closed" {
			srv.Close()
			t.Fatalf("first run failed: report=%+v err=%v", first, err)
		}
		board.mu.Lock()
		writesAfterFirst := len(board.writes)
		storedComment := board.tasks[1].comments[0].Comment
		board.mu.Unlock()
		if strings.Contains(storedComment, "<em>") || !strings.Contains(storedComment, "PR: example/_widget_#7") {
			srv.Close()
			t.Fatalf("underscore repo corrupted in HTML: %q", storedComment)
		}

		second, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/_widget_#7",
		})
		srv.Close()
		if err != nil || !second.OK || second.Tasks[0].Status != "already_recorded" || second.Tasks[0].Changed {
			t.Fatalf("second run failed: report=%+v err=%v", second, err)
		}
		if len(board.writes) != writesAfterFirst {
			t.Errorf("expected no writes on rerun, got %v", board.writes[writesAfterFirst:])
		}
	})
}

func TestPRCommentUnderscoresAcrossTools(t *testing.T) {
	const prRef = "example/_widget_#7"
	oversized := strings.Repeat("a", (256<<10)+1)
	cases := []struct {
		name        string
		taskID      int64
		ref         string
		isBug       bool
		attribution bool
		tool        string
		args        map[string]any
		closeBody   string
		wantHTML    string
		wantPlain   string
	}{
		{
			name:      "complete_task",
			taskID:    1,
			ref:       "DEMO-1",
			tool:      "vikunja_complete_task",
			args:      map[string]any{"task_id": 1, "comment": "Shipped", "pr": prRef},
			wantHTML:  "<p>Shipped</p><p>PR: example/_widget_#7</p>",
			wantPlain: "Shipped\n\nPR: example/_widget_#7",
		},
		{
			name:        "complete_task_with_attribution",
			taskID:      2,
			ref:         "DEMO-2",
			attribution: true,
			tool:        "vikunja_complete_task",
			args:        map[string]any{"task_id": 2, "comment": "Shipped", "pr": prRef},
			wantHTML:    "<p>Shipped</p><p>PR: example/_widget_#7</p><p>Actor: alex</p>",
			wantPlain:   "Shipped\n\nPR: example/_widget_#7\n\nActor: alex",
		},
		{
			name:      "resolve_bug_single_line",
			taskID:    3,
			ref:       "DEMO-3",
			isBug:     true,
			tool:      "vikunja_resolve_bug",
			args:      map[string]any{"task_id": 3, "resolution": "Fixed root cause", "pr": prRef},
			wantHTML:  "<p>Resolved (fixed): Fixed root cause<br>PR: example/_widget_#7</p>",
			wantPlain: "Resolved (fixed): Fixed root cause\nPR: example/_widget_#7",
		},
		{
			name:      "resolve_bug_multi_line",
			taskID:    4,
			ref:       "DEMO-4",
			isBug:     true,
			tool:      "vikunja_resolve_bug",
			args:      map[string]any{"task_id": 4, "resolution": "Fixed root cause.\nVerified locally.", "pr": prRef},
			wantHTML:  "<p>Resolved (fixed):</p><p>Fixed root cause.<br>Verified locally.</p><p>PR: example/_widget_#7</p>",
			wantPlain: "Resolved (fixed):\n\nFixed root cause.\nVerified locally.\n\nPR: example/_widget_#7",
		},
		{
			name:      "complete_task_unclosed_fence",
			taskID:    5,
			ref:       "DEMO-5",
			tool:      "vikunja_complete_task",
			args:      map[string]any{"task_id": 5, "comment": "```", "pr": prRef},
			wantHTML:  "<pre><code></code></pre><p>PR: example/_widget_#7</p>",
			wantPlain: "PR: example/_widget_#7",
		},
		{
			name:      "resolve_bug_single_line_unclosed_fence",
			taskID:    6,
			ref:       "DEMO-6",
			isBug:     true,
			tool:      "vikunja_resolve_bug",
			args:      map[string]any{"task_id": 6, "resolution": "```fix", "pr": prRef},
			wantHTML:  "<p>Resolved (fixed): ```fix<br>PR: example/_widget_#7</p>",
			wantPlain: "Resolved (fixed): ```fix\nPR: example/_widget_#7",
		},
		{
			name:      "resolve_bug_multi_line_unclosed_fence",
			taskID:    7,
			ref:       "DEMO-7",
			isBug:     true,
			tool:      "vikunja_resolve_bug",
			args:      map[string]any{"task_id": 7, "resolution": "```fix\ncode", "pr": prRef},
			wantHTML:  "<p>Resolved (fixed):</p><pre><code class=\"language-fix\">code\n</code></pre><p>PR: example/_widget_#7</p>",
			wantPlain: "Resolved (fixed):\n\ncode\n\nPR: example/_widget_#7",
		},
		{
			name:      "complete_task_oversized_fallback",
			taskID:    8,
			ref:       "DEMO-8",
			tool:      "vikunja_complete_task",
			args:      map[string]any{"task_id": 8, "comment": oversized, "pr": prRef},
			wantHTML:  "<p>" + oversized + "</p><p>PR: example/_widget_#7</p>",
			wantPlain: oversized + "\n\nPR: example/_widget_#7",
		},
		{
			name:      "close_task_unclosed_fence",
			taskID:    9,
			ref:       "DEMO-9",
			closeBody: "```",
			wantHTML:  "<pre><code></code></pre><p>PR: example/_widget_#7</p>",
			wantPlain: "PR: example/_widget_#7",
		},
		{
			name:      "close_bug_unclosed_fence",
			taskID:    10,
			ref:       "DEMO-10",
			isBug:     true,
			closeBody: "```fix\ncode",
			wantHTML:  "<p>Resolved (fixed):</p><pre><code class=\"language-fix\">code\n</code></pre><p>PR: example/_widget_#7</p>",
			wantPlain: "Resolved (fixed):\n\ncode\n\nPR: example/_widget_#7",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := closingPolicy(t, config.Closing{ReviewLane: "Review"})
			policy.Attribution.Enabled = tc.attribution
			task := &closeFakeTask{id: tc.taskID, index: tc.taskID, title: "Task " + tc.ref}
			if tc.isBug {
				task.labels = []vikunja.Label{{ID: 1, Title: "bug"}}
			}
			board := newCloseFakeBoard(task)
			srv := httptest.NewServer(board)
			t.Cleanup(srv.Close)

			actors, err := config.NewActors(policy.Actors, "", func(name string) string {
				if name == "VIKUNJA_USERNAME" {
					return "alex"
				}
				if strings.HasSuffix(name, "_FILE") {
					return ""
				}
				return "ci-test-token-one"
			})
			if err != nil {
				t.Fatal(err)
			}
			settings := config.Settings{URL: srv.URL, Timezone: time.UTC, Timeout: 10 * time.Second, Deadline: 10 * time.Second}
			backend := tools.Backend{
				Settings: settings,
				Policy:   policy,
				Actors:   actors,
				Client:   vikunja.NewClient(srv.URL, settings.Timeout, nil),
				Log:      slog.New(slog.DiscardHandler),
			}
			if tc.tool != "" {
				mcpServer, err := tools.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, backend)
				if err != nil {
					t.Fatal(err)
				}
				here, there := mcp.NewInMemoryTransports()
				if _, err := mcpServer.Connect(t.Context(), there, nil); err != nil {
					t.Fatal(err)
				}
				session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), here, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = session.Close() })

				res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
				if err != nil || res.IsError {
					t.Fatalf("%s failed: res=%+v err=%v", tc.tool, res, err)
				}
				var payload struct {
					PR string `json:"pr"`
				}
				if err := json.Unmarshal([]byte(textOf(t, res)), &payload); err != nil {
					t.Fatalf("decode tool result: %v", err)
				}
				if payload.PR != prRef {
					t.Errorf("JSON pr = %q, want %q", payload.PR, prRef)
				}
			} else {
				first, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
					Tasks:   []string{tc.ref},
					PR:      prRef,
					Comment: tc.closeBody,
				})
				if err != nil || !first.OK || first.Tasks[0].Status != "moved_to_review" || !first.Tasks[0].Changed {
					t.Fatalf("first CloseFromCI failed: report=%+v err=%v", first, err)
				}
				if first.PR != prRef {
					t.Errorf("first close report pr = %q, want %q", first.PR, prRef)
				}
			}

			board.mu.Lock()
			writesAfterTool := len(board.writes)
			commentsAfterTool := len(board.tasks[tc.taskID].comments)
			storedHTML := board.tasks[tc.taskID].comments[0].Comment
			board.mu.Unlock()
			if commentsAfterTool != 1 {
				t.Fatalf("comments after first write = %d, want 1", commentsAfterTool)
			}
			if strings.Contains(storedHTML, "<em>") || strings.Contains(storedHTML, `\_`) {
				t.Errorf("stored HTML corrupted (len=%d)", len(storedHTML))
			}
			if storedHTML != tc.wantHTML {
				if len(storedHTML) > 512 || len(tc.wantHTML) > 512 {
					t.Errorf("stored HTML mismatch (got len=%d, want len=%d, got tail=%q, want tail=%q)",
						len(storedHTML), len(tc.wantHTML), storedHTML[max(0, len(storedHTML)-64):], tc.wantHTML[max(0, len(tc.wantHTML)-64):])
				} else {
					t.Errorf("stored HTML = %q, want %q", storedHTML, tc.wantHTML)
				}
			}
			if gotPlain := richtext.Plain(storedHTML); gotPlain != tc.wantPlain {
				if len(gotPlain) > 512 || len(tc.wantPlain) > 512 {
					t.Errorf("plain text mismatch (got len=%d, want len=%d, got tail=%q, want tail=%q)",
						len(gotPlain), len(tc.wantPlain), gotPlain[max(0, len(gotPlain)-64):], tc.wantPlain[max(0, len(tc.wantPlain)-64):])
				} else {
					t.Errorf("plain text = %q, want %q", gotPlain, tc.wantPlain)
				}
			}

			report, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
				Tasks: []string{tc.ref},
				PR:    prRef,
			})
			if err != nil {
				t.Fatalf("CloseFromCI failed: %v", err)
			}
			if !report.OK || len(report.Tasks) != 1 {
				t.Fatalf("unexpected report: %+v", report)
			}
			if report.PR != prRef {
				t.Errorf("close report pr = %q, want %q", report.PR, prRef)
			}
			if report.Tasks[0].Status != "already_recorded" || report.Tasks[0].Changed {
				t.Errorf("close outcome = %+v, want status=already_recorded changed=false", report.Tasks[0])
			}
			board.mu.Lock()
			writesAfterClose := slices.Clone(board.writes[writesAfterTool:])
			commentCount := len(board.tasks[tc.taskID].comments)
			board.mu.Unlock()
			if len(writesAfterClose) != 0 {
				t.Errorf("expected no writes on close, got %v", writesAfterClose)
			}
			if commentCount != 1 {
				t.Errorf("comment count after close = %d, want 1", commentCount)
			}
		})
	}
}

func TestCloseFromCIPartialCommentReadFailsClosed(t *testing.T) {
	board := newCloseFakeBoard(&closeFakeTask{id: 1, index: 1})
	board.partialComment = true
	srv := httptest.NewServer(board)
	t.Cleanup(srv.Close)
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	backend := closeBackend(t, srv.URL, policy)

	report, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
		Tasks: []string{"DEMO-1"},
		PR:    "example/widget#7",
	})
	srv.Close()
	if err != nil {
		t.Fatalf("expected report error, got returned err: %v", err)
	}
	if report.OK || report.Tasks[0].Status != "error" || report.Tasks[0].Changed {
		t.Fatalf("expected fail-closed error report, got %+v", report)
	}
	if !strings.Contains(report.Tasks[0].Error, "cannot verify existing pull request comments:") {
		t.Errorf("expected wrapped comment-read context, got %q", report.Tasks[0].Error)
	}
	if len(board.writes) != 0 {
		t.Errorf("expected 0 writes on partial comment read, got %v", board.writes)
	}
}

func TestCloseFromCINotVisibleAndAlreadyClosed(t *testing.T) {
	board := newCloseFakeBoard(
		&closeFakeTask{id: 1, index: 1, done: true},
		&closeFakeTask{id: 2, index: 2, projectID: 99},
	)
	board.taskGetStatus = map[int64]int{555: http.StatusForbidden}
	srv := httptest.NewServer(board)
	t.Cleanup(srv.Close)
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	backend := closeBackend(t, srv.URL, policy, func(s *config.Settings) {
		s.PinnedProject = "DEMO"
	})

	report, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
		Tasks: []string{"DEMO-1", "DEMO-999", "999", "555", "2"},
		PR:    "example/widget#7",
	})
	srv.Close()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected OK=true, got %+v", report)
	}
	want := []string{"already_closed", "not_visible", "not_visible", "not_visible", "not_visible"}
	for i, status := range want {
		if report.Tasks[i].Status != status || report.Tasks[i].Changed {
			t.Errorf("task %d (%s): got %+v, want status %s", i, report.Tasks[i].Ref, report.Tasks[i], status)
		}
	}
	if len(board.writes) != 0 {
		t.Errorf("expected 0 writes, got %v", board.writes)
	}
}

func TestCloseFromCIVisibilityClassification(t *testing.T) {
	t.Run("projects_404_fails_loudly", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{id: 1, index: 1})
		board.projectsStatus = http.StatusNotFound
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		report, err := tools.CloseFromCI(t.Context(), closeBackend(t, srv.URL, policy), tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		srv.Close()
		if err != nil || report.OK || report.Tasks[0].Status != "error" {
			t.Fatalf("expected error on /projects 404, got report=%+v err=%v", report, err)
		}
	})

	t.Run("a_403_of_a_proxy_fails_loudly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "<html>Forbidden", http.StatusForbidden)
		}))
		t.Cleanup(srv.Close)
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		report, err := tools.CloseFromCI(t.Context(), closeBackend(t, srv.URL, policy), tools.CloseOptions{
			Tasks: []string{"21"},
			PR:    "example/widget#7",
		})
		if err != nil || report.OK || !strings.Contains(report.Tasks[0].Error, "VIKUNJA_HEADERS_FILE") {
			t.Fatalf("expected an error that names the proxy, got report=%+v err=%v", report, err)
		}
	})

	t.Run("redirected_by_index_403_is_not_visible", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{id: 1, index: 1})
		board.byIndexRedirectTo = "/api/v2/projects/99/tasks/by-index/4"
		board.byIndexStatus = map[string]int{"/projects/99/tasks/by-index/4": http.StatusForbidden}
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		report, err := tools.CloseFromCI(t.Context(), closeBackend(t, srv.URL, policy), tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		srv.Close()
		if err != nil || !report.OK || report.Tasks[0].Status != "not_visible" {
			t.Fatalf("expected not_visible on redirected by-index 403, got report=%+v err=%v", report, err)
		}
	})

	t.Run("write_403_fails_loudly", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{id: 1, index: 1})
		board.commentPostStatus = http.StatusForbidden
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		report, err := tools.CloseFromCI(t.Context(), closeBackend(t, srv.URL, policy), tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		srv.Close()
		if err != nil || report.OK || report.Tasks[0].Status != "error" {
			t.Fatalf("expected error on write 403, got report=%+v err=%v", report, err)
		}
	})
}

func TestCloseFromCIClosingRulesAndSubtasks(t *testing.T) {
	t.Run("require_checklist_refuses_even_with_force", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{id: 1, index: 1, description: checklistOpenOne})
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy := closingPolicy(t, config.Closing{RequireChecklist: true})
		backend := closeBackend(t, srv.URL, policy)

		report, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
			Force: true,
		})
		srv.Close()
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if report.OK || !strings.Contains(report.Tasks[0].Error, "CLOSING_CHECKLIST_OPEN") {
			t.Fatalf("expected CLOSING_CHECKLIST_OPEN refusal, got %+v", report)
		}
		if len(board.writes) != 0 {
			t.Errorf("expected 0 writes, got %v", board.writes)
		}
	})

	t.Run("review_lane_and_idempotent_rerun", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{id: 1, index: 1})
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy := closingPolicy(t, config.Closing{ReviewLane: "Review"})
		backend := closeBackend(t, srv.URL, policy)

		first, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
			Force: true,
		})
		if err != nil || !first.OK || first.Tasks[0].Status != "moved_to_review" || first.Tasks[0].Done {
			srv.Close()
			t.Fatalf("first run failed: report=%+v err=%v", first, err)
		}

		board.mu.Lock()
		writesAfterFirst := len(board.writes)
		board.mu.Unlock()

		second, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		srv.Close()
		if err != nil || !second.OK || second.Tasks[0].Status != "already_recorded" || second.Tasks[0].Changed {
			t.Fatalf("second run failed: report=%+v err=%v", second, err)
		}
		if len(board.writes) != writesAfterFirst {
			t.Errorf("expected no writes on rerun in review lane, got %v", board.writes[writesAfterFirst:])
		}
		if slices.ContainsFunc(board.writes, func(w string) bool { return strings.HasPrefix(w, "PATCH /tasks/") }) {
			t.Errorf("must not PATCH done when review_lane is set: %v", board.writes)
		}
	})

	t.Run("recovery_enforces_require_checklist", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{
			id:          1,
			index:       1,
			description: checklistOpenOne,
			comments:    []vikunja.Comment{{ID: 1, Comment: "<p>PR: example/widget#7</p>"}},
		})
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy := closingPolicy(t, config.Closing{RequireChecklist: true})
		report, err := tools.CloseFromCI(t.Context(), closeBackend(t, srv.URL, policy), tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		srv.Close()
		if err != nil || report.OK || !strings.Contains(report.Tasks[0].Error, "CLOSING_CHECKLIST_OPEN") {
			t.Fatalf("expected CLOSING_CHECKLIST_OPEN on recovery, got report=%+v err=%v", report, err)
		}
		if len(board.writes) != 0 {
			t.Errorf("expected 0 writes on checklist refusal, got %v", board.writes)
		}
	})

	t.Run("review_lane_recovery_skips_second_comment", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{id: 1, index: 1})
		board.failMove = true
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy := closingPolicy(t, config.Closing{ReviewLane: "Review"})
		backend := closeBackend(t, srv.URL, policy)

		first, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		if err != nil || first.OK || first.Tasks[0].Status != "error" || first.Tasks[0].CommentID == 0 || !first.Tasks[0].Changed {
			srv.Close()
			t.Fatalf("expected partial failure with Changed=true after comment on failed move, got report=%+v err=%v", first, err)
		}

		board.mu.Lock()
		board.failMove = false
		writesAfterFirst := len(board.writes)
		board.mu.Unlock()

		second, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		srv.Close()
		if err != nil || !second.OK || second.Tasks[0].Status != "moved_to_review" || !second.Tasks[0].Changed || second.Tasks[0].Done {
			t.Fatalf("expected recovery move to review lane, got report=%+v err=%v", second, err)
		}
		if len(board.tasks[1].comments) != 1 {
			t.Errorf("expected 1 comment after recovery, got %+v", board.tasks[1].comments)
		}
		newWrites := board.writes[writesAfterFirst:]
		if slices.ContainsFunc(newWrites, func(w string) bool { return strings.HasPrefix(w, "POST ") }) {
			t.Errorf("recovery must not post a second comment: %v", newWrites)
		}
	})

	t.Run("monthly_repeating_task_rerun_idempotent", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{
			id:          1,
			index:       1,
			repeatAfter: 0,
			repeatMode:  1,
			dueDate:     "2031-05-01T09:00:00Z",
		})
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		backend := closeBackend(t, srv.URL, policy)

		first, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		if err != nil || !first.OK || first.Tasks[0].Status != "closed" {
			srv.Close()
			t.Fatalf("first run failed: report=%+v err=%v", first, err)
		}
		board.mu.Lock()
		writesAfterFirst := len(board.writes)
		board.mu.Unlock()

		second, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		srv.Close()
		if err != nil || !second.OK || second.Tasks[0].Status != "already_recorded" || second.Tasks[0].Changed {
			t.Fatalf("second run failed: report=%+v err=%v", second, err)
		}
		if len(board.writes) != writesAfterFirst {
			t.Errorf("expected 0 writes on monthly repeating task rerun, got %v", board.writes[writesAfterFirst:])
		}
	})

	t.Run("missing_review_lane_no_kanban_and_require_evidence", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{id: 1, index: 1})
		board.noKanban = true
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy := closingPolicy(t, config.Closing{ReviewLane: "Review"})
		report, err := tools.CloseFromCI(t.Context(), closeBackend(t, srv.URL, policy), tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		if err != nil || report.OK || !strings.Contains(report.Tasks[0].Error, "CLOSING_REVIEW_LANE_MISSING") {
			srv.Close()
			t.Fatalf("expected CLOSING_REVIEW_LANE_MISSING, got report=%+v err=%v", report, err)
		}
		board.mu.Lock()
		noKanbanWrites := len(board.writes)
		board.mu.Unlock()
		if noKanbanWrites != 0 {
			srv.Close()
			t.Fatalf("expected 0 writes when review lane is missing, got %v", board.writes)
		}

		evidencePolicy := closingPolicy(t, config.Closing{RequireEvidence: true})
		evReport, err := tools.CloseFromCI(t.Context(), closeBackend(t, srv.URL, evidencePolicy), tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		srv.Close()
		if err != nil || !evReport.OK || evReport.Tasks[0].Status != "closed" || !evReport.Tasks[0].Changed {
			t.Fatalf("expected require_evidence to pass with PR evidence, got report=%+v err=%v", evReport, err)
		}
	})

	t.Run("pull_requests_repositories_refuses_unlisted_repo", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		policy.PullRequests.Repositories = []string{"example/allowed"}
		backend := closeBackend(t, "http://127.0.0.1:1", policy)

		_, err = tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/other#7",
		})
		if _, ok := errors.AsType[*tools.CloseConfigError](err); !ok || !strings.Contains(err.Error(), "PR_REF_INVALID") {
			t.Fatalf("expected CloseConfigError with PR_REF_INVALID, got %v", err)
		}
	})

	t.Run("open_subtasks_refused_unless_force_for_non_bug", func(t *testing.T) {
		board := newCloseFakeBoard(
			&closeFakeTask{
				id:      1,
				index:   1,
				related: map[string][]vikunja.Task{"subtask": {{ID: 90, Index: 90, ProjectID: 3, Done: false}}},
			},
			&closeFakeTask{
				id:      2,
				index:   2,
				labels:  []vikunja.Label{{ID: 1, Title: "bug"}},
				related: map[string][]vikunja.Task{"subtask": {{ID: 91, Index: 91, ProjectID: 3, Done: false}}},
			},
		)
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		backend := closeBackend(t, srv.URL, policy)

		refused, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		if err != nil || refused.OK || !strings.Contains(refused.Tasks[0].Error, "EPIC_OPEN_SUBTASKS") {
			srv.Close()
			t.Fatalf("expected EPIC_OPEN_SUBTASKS refusal, got %+v err=%v", refused, err)
		}

		forced, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1", "DEMO-2"},
			PR:    "example/widget#7",
			Force: true,
		})
		srv.Close()
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if forced.Tasks[0].Status != "closed" || !forced.Tasks[0].Changed {
			t.Errorf("expected forced non-bug task to close, got %+v", forced.Tasks[0])
		}
		if forced.Tasks[1].Status != "error" || !strings.Contains(forced.Tasks[1].Error, "EPIC_OPEN_SUBTASKS") {
			t.Errorf("expected bug with open subtask to stay refused even with force, got %+v", forced.Tasks[1])
		}
	})
}

func TestCloseFromCIRedactsTokensAndConfigGuards(t *testing.T) {
	const (
		secretOne = "ci-test-secret-alpha"
		secretTwo = "ci-test-secret-alpha-extended"
		authToken = "auth-test-secret-value"
	)

	t.Run("redacts_tokens_longest_first", func(t *testing.T) {
		board := newCloseFakeBoard(&closeFakeTask{id: 1, index: 1})
		board.echoSecret = secretTwo + " and " + secretOne + " and " + authToken
		srv := httptest.NewServer(board)
		t.Cleanup(srv.Close)

		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		actors, err := config.NewActors(map[string]config.Actor{
			"ci":    {TokenEnv: "CI_TOKEN_A"},
			"other": {TokenEnv: "CI_TOKEN_B"},
		}, "", func(name string) string {
			switch name {
			case "CI_TOKEN_A":
				return secretOne
			case "CI_TOKEN_B":
				return secretTwo
			default:
				return ""
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		backend := tools.Backend{
			Settings: config.Settings{URL: srv.URL, Timezone: time.UTC, Timeout: 5 * time.Second, Deadline: 5 * time.Second, AuthToken: authToken},
			Policy:   policy,
			Actors:   actors,
			Client:   vikunja.NewClient(srv.URL, 5*time.Second, nil),
			Log:      slog.New(slog.DiscardHandler),
		}

		report, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"1"},
			PR:    "example/widget#7",
			Actor: "ci",
		})
		srv.Close()
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		raw, err := json.Marshal(report, json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{secretOne, secretTwo, authToken} {
			if strings.Contains(string(raw), secret) {
				t.Errorf("secret %q leaked in %s", secret, string(raw))
			}
		}
		if !strings.Contains(string(raw), "[token]") {
			t.Errorf("expected [token] placeholder in %s", string(raw))
		}
	})

	t.Run("empty_tasks_zero_calls_and_unusable_token_file", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		backend := closeBackend(t, "http://127.0.0.1:1", policy)
		report, err := tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			PR: "example/widget#7",
		})
		if err != nil || !report.OK || len(report.Tasks) != 0 || report.Note == "" {
			t.Fatalf("unexpected empty-task report: %+v err=%v", report, err)
		}

		missing := filepath.Join(t.TempDir(), "missing-token")
		policy.Actors = map[string]config.Actor{"ci": {TokenFile: missing}}
		actors, err := config.NewActors(policy.Actors, "", func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		backend.Policy = policy
		backend.Actors = actors
		_, err = tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		if _, ok := errors.AsType[*tools.CloseConfigError](err); !ok || !strings.Contains(err.Error(), "actors.ci.token_file:") {
			t.Fatalf("expected CloseConfigError with actors.ci.token_file:, got %v", err)
		}

		// Ensure read-only mode refuses.
		backend = closeBackend(t, "http://127.0.0.1:1", config.Policy{}, func(s *config.Settings) {
			s.ReadOnlyTools = true
		})
		_, err = tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		if _, ok := errors.AsType[*tools.CloseConfigError](err); !ok || !strings.Contains(err.Error(), "VIKUNJA_MCP_READ_ONLY") {
			t.Fatalf("expected read-only CloseConfigError, got %v", err)
		}

		// Ensure VIKUNJA_TOKEN_FILE unusable error matches exact prefix.
		unusableActors, err := config.NewActors(nil, "", func(name string) string {
			if name == "VIKUNJA_TOKEN_FILE" {
				return missing
			}
			return ""
		})
		if err != nil {
			t.Fatal(err)
		}
		backend = tools.Backend{Actors: unusableActors}
		_, err = tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks: []string{"DEMO-1"},
			PR:    "example/widget#7",
		})
		if _, ok := errors.AsType[*tools.CloseConfigError](err); !ok || !strings.Contains(err.Error(), "VIKUNJA_TOKEN_FILE:") {
			t.Fatalf("expected VIKUNJA_TOKEN_FILE CloseConfigError, got %v", err)
		}

		// Ensure valid token file passes and temp file cleanup works cleanly.
		tokFile := filepath.Join(t.TempDir(), "tok")
		if err := os.WriteFile(tokFile, []byte("ci-file-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		goodActors, err := config.NewActors(nil, "", func(name string) string {
			if name == "VIKUNJA_TOKEN_FILE" {
				return tokFile
			}
			return ""
		})
		if err != nil {
			t.Fatal(err)
		}
		report, err = tools.CloseFromCI(t.Context(), tools.Backend{Actors: goodActors}, tools.CloseOptions{
			PR: "example/widget#7",
		})
		if err != nil || !report.OK {
			t.Fatalf("expected OK with empty tasks and valid token file, got %+v err=%v", report, err)
		}
	})

	t.Run("record_shaped_comment_refused_before_network", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		backend := closeBackend(t, "http://127.0.0.1:1", policy)
		_, err = tools.CloseFromCI(t.Context(), backend, tools.CloseOptions{
			Tasks:   []string{"DEMO-1"},
			PR:      "example/widget#7",
			Comment: "### Claim\n\nagent takes this task. Reference: abcdefabcdef",
		})
		if _, ok := errors.AsType[*tools.CloseConfigError](err); !ok {
			t.Fatalf("expected CloseConfigError for claim-shaped comment, got %v", err)
		}
	})
}
