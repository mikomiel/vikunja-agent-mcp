package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

func connectedWithPolicy(t *testing.T, policy config.Policy, handler http.HandlerFunc) *mcp.ClientSession {
	t.Helper()
	upstream := httptest.NewServer(handler)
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
	return session
}

func getCommentsJSON(t *testing.T, session *mcp.ClientSession) map[string]any {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "vikunja_get_task",
		Arguments: map[string]any{"task_id": 7},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content[0].(*mcp.TextContent).Text)
	}
	var got struct {
		Comments map[string]any `json:"comments"`
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err == nil {
		err = json.Unmarshal(raw, &got)
	}
	if err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return got.Comments
}

func TestGetTaskOpenQuestion(t *testing.T) {
	t.Run("shown only with waiting label and picks newest question", func(t *testing.T) {
		comments := `[
			{"id":1,"comment":"<h3>Question</h3><p>Old?</p>","created":"2026-01-01T10:00:01Z","author":{"id":1,"username":"alex"}},
			{"id":2,"comment":"<p>Ignore old</p>","created":"2026-01-01T10:00:02Z","author":{"id":2,"username":"sam"}},
			{"id":3,"comment":"<h3>Claim</h3><p>demo-agent takes this task. Reference: abcdefgh2345</p>","created":"2026-01-01T10:00:03Z","author":{"id":1,"username":"alex"}},
			{"id":4,"comment":"<h3>Handoff</h3><h3>Next</h3><p>Wait</p>","created":"2026-01-01T10:00:04Z","author":{"id":1,"username":"alex"}},
			{"id":5,"comment":"<h3>Question</h3><p>New?</p>","created":"2026-01-01T10:00:05Z","author":{"id":1,"username":"alex"}},
			{"id":6,"comment":"<p>Pick A</p>","created":"2026-01-01T10:00:06Z","author":{"id":2,"username":"sam"}}
		]`
		for _, waiting := range []bool{false, true} {
			labels := `[]`
			if waiting {
				labels = `[{"id":9,"title":"needs-answer"}]`
			}
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/views") {
					fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
					return
				}
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","labels":%s,"assignees":[{"id":1,"username":"alex"}],"comment_count":6,"comments":%s}`,
					labels, comments)
			})
			got := getCommentsJSON(t, session)
			_, hasQuestion := got["question"]
			if hasQuestion != waiting {
				t.Fatalf("waiting=%t: got comments=%v", waiting, got)
			}
			if got["handoff"] == nil || got["claim"] == nil {
				t.Fatalf("waiting=%t: expected handoff and claim to coexist, got %v", waiting, got)
			}
			if !waiting {
				continue
			}
			q := got["question"].(map[string]any)
			if q["id"].(float64) != 5 || !strings.Contains(q["text"].(string), "New?") || q["truncated"].(bool) {
				t.Fatalf("unexpected question: %v", q)
			}
			after := q["after"].([]any)
			if len(after) != 1 {
				t.Fatalf("expected 1 comment after newest question, got %v", after)
			}
			reply := after[0].(map[string]any)
			if reply["text"].(string) != "Pick A" || reply["author"].(map[string]any)["username"].(string) != "sam" {
				t.Fatalf("unexpected reply: %v", reply)
			}
		}
	})

	t.Run("shared 4000-rune budget reserves space for replies", func(t *testing.T) {
		head := "### Question\n\n"
		headRunes := utf8.RuneCountInString(head)
		cases := []struct {
			name          string
			qBodyRunes    int
			replies       []int
			wantQRunes    int
			wantReplies   []int
			wantTruncated bool
		}{
			{"long question with no replies", 5000, nil, 4000, []int{}, true},
			{"long question with 100-rune reply", 5000, []int{100}, 3900, []int{100}, true},
			{"long question with 3000-rune reply", 5000, []int{3000}, 2000, []int{2000}, true},
			{"short question with replies exceeding limit", 100 - headRunes, []int{2000, 1900, 100}, 100, []int{2000, 1900}, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var items []string
				items = append(items, fmt.Sprintf(`{"id":1,"comment":"<h3>Question</h3><p>%s</p>","created":"2026-01-01T10:00:01Z","author":{"id":1,"username":"alex"}}`,
					strings.Repeat("ä", tc.qBodyRunes)))
				for i, n := range tc.replies {
					items = append(items, fmt.Sprintf(`{"id":%d,"comment":"<p>%s</p>","created":"2026-01-01T10:00:%02dZ","author":{"id":2,"username":"sam"}}`,
						i+2, strings.Repeat("ö", n), i+2))
				}
				session := connected(t, nil, func(w http.ResponseWriter, _ *http.Request) {
					fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","labels":[{"id":9,"title":"needs-answer"}],"comment_count":%d,"comments":[%s]}`,
						len(items), strings.Join(items, ","))
				})
				q := getCommentsJSON(t, session)["question"].(map[string]any)
				if gotQ := utf8.RuneCountInString(q["text"].(string)); gotQ != tc.wantQRunes {
					t.Errorf("question runes: got %d, want %d", gotQ, tc.wantQRunes)
				}
				if gotT := q["truncated"].(bool); gotT != tc.wantTruncated {
					t.Errorf("truncated: got %t, want %t", gotT, tc.wantTruncated)
				}
				after := q["after"].([]any)
				if len(after) != len(tc.wantReplies) {
					t.Fatalf("after len: got %d, want %d", len(after), len(tc.wantReplies))
				}
				for i, want := range tc.wantReplies {
					if got := utf8.RuneCountInString(after[i].(map[string]any)["text"].(string)); got != want {
						t.Errorf("reply %d runes: got %d, want %d", i, got, want)
					}
				}
			})
		}
	})

	t.Run("partial comment history and unread errors", func(t *testing.T) {
		buildRows := func(from, to, questionAt int) string {
			var all []string
			for id := from; id <= to; id++ {
				body := "<p>note</p>"
				if id == questionAt {
					body = "<h3>Question</h3><p>Which?</p>"
				}
				all = append(all, fmt.Sprintf(`{"id":%d,"comment":%q,"created":"2026-01-01T10:%02d:%02dZ","author":{"id":1,"username":"alex"}}`,
					id, body, id/60, id%60))
			}
			return strings.Join(all, ",")
		}
		for name, tc := range map[string]struct {
			questionAt  int
			wantPartial bool
			wantQ       bool
		}{
			"question in newest 50":    {100, true, true},
			"question older than gap":  {3, true, false},
			"no question in newest 50": {0, true, false},
		} {
			t.Run(name, func(t *testing.T) {
				session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, "/comments") {
						fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":130,"total_pages":3}`,
							buildRows(81, 130, tc.questionAt))
						return
					}
					fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","labels":[{"id":9,"title":"needs-answer"}],"comment_count":130,"comments":[%s]}`,
						buildRows(1, 50, tc.questionAt))
				})
				got := getCommentsJSON(t, session)
				if partial, _ := got["partial"].(bool); partial != tc.wantPartial {
					t.Errorf("partial: got %t, want %t", partial, tc.wantPartial)
				}
				if _, hasQ := got["question"]; hasQ != tc.wantQ {
					t.Errorf("hasQuestion: got %t, want %t (%v)", hasQ, tc.wantQ, got)
				}
			})
		}

		t.Run("unread comments omit question", func(t *testing.T) {
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/token/test"):
					fmt.Fprint(w, `{"permissions":{"tasks":["read_one"]}}`)
				case strings.Contains(r.URL.RawQuery, "comment"):
					w.WriteHeader(http.StatusUnauthorized)
				default:
					fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1","labels":[{"id":9,"title":"needs-answer"}]}`)
				}
			})
			got := getCommentsJSON(t, session)
			if partial, _ := got["partial"].(bool); !partial || got["unread"] == nil || got["question"] != nil {
				t.Fatalf("unexpected unread comments result: %v", got)
			}
		})
	})
}

func TestWaitingReadyOnlyPrecedence(t *testing.T) {
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	policy.Labels.Waiting = "ask-human"
	policy.Lanes.Blocking = []string{"On hold"}
	session := connectedWithPolicy(t, policy, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/projects/3/views"):
			fmt.Fprint(w, `{"items":[{"id":1,"title":"Kanban","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case strings.HasSuffix(r.URL.Path, "/projects/3"):
			fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
		case strings.HasSuffix(r.URL.Path, "/labels"):
			fmt.Fprint(w, `{"items":[{"id":1,"title":"bug"},{"id":2,"title":"ask-human"}],"page":1,"per_page":50,"total":2,"total_pages":1}`)
		case strings.HasSuffix(r.URL.Path, "/tasks"):
			if strings.Contains(r.URL.Query().Get("filter"), "labels in 1") {
				fmt.Fprint(w, `{"items":[
					{"id":10,"identifier":"DEMO-10","title":"Bug wait","labels":[{"id":1,"title":"bug"},{"id":2,"title":"ask-human"}],"buckets":[{"project_view_id":1,"title":"Doing"}],"related_tasks":{"blocked":[{"id":99,"index":99,"project_id":3,"done":false}]}}
				],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				return
			}
			fmt.Fprint(w, `{"items":[
				{"id":10,"identifier":"DEMO-10","title":"In doing","labels":[{"id":2,"title":"ask-human"}],"buckets":[{"project_view_id":1,"title":"Doing"}]},
				{"id":11,"identifier":"DEMO-11","title":"On hold","labels":[{"id":2,"title":"ask-human"}],"buckets":[{"project_view_id":1,"title":"On hold"}]},
				{"id":12,"identifier":"DEMO-12","title":"Blocked","labels":[{"id":2,"title":"ask-human"}],"related_tasks":{"blocked":[{"id":99,"index":99,"project_id":3,"done":false}]}}
			],"page":1,"per_page":50,"total":3,"total_pages":1}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	for _, args := range []map[string]any{
		{"project": 3, "ready_only": true},
		{"project": 3, "label": "ask-human", "ready_only": true},
	} {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_list_tasks", Arguments: args})
		if err != nil || result.IsError {
			t.Fatalf("list_tasks %v failed: %v %v", args, err, result)
		}
		raw := result.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(raw, `"count":0`) || strings.Count(raw, `waits for a person: read the question with vikunja_get_task, and remove the label \"ask-human\" once answered`) != 3 {
			t.Fatalf("list_tasks %v: unexpected %s", args, raw)
		}
	}

	bugRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_list_bugs", Arguments: map[string]any{"project": 3}})
	if err != nil || bugRes.IsError {
		t.Fatalf("list_bugs failed: %v %v", err, bugRes)
	}
	bugRaw := bugRes.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(bugRaw, `"count":0`) || !strings.Contains(bugRaw, `"skipped_total":1`) || !strings.Contains(bugRaw, `waits for a person`) || !strings.Contains(bugRaw, `ask-human`) {
		t.Fatalf("list_bugs: unexpected %s", bugRaw)
	}
}

func TestClaimOnWaitingTask(t *testing.T) {
	oldUpdated := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	recentUpdated := time.Now().UTC().Add(-10 * time.Second).Format(time.RFC3339)
	claimComment := fmt.Sprintf(`[{"id":1,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}]`,
		fmt.Sprintf(claimForm, "demo-agent"), oldUpdated)
	cases := []struct {
		name       string
		lane       string
		assignees  string
		comments   string
		updated    string
		takeOver   bool
		wantCode   string
		wantSub    string
		wantAbsent string
		wantHeldBy string
	}{
		{"ready lane refused", "To-Do", `[]`, `[]`, recentUpdated, false, "refused", "waits for a person", "take_over=true", ""},
		{"doing unclaimed recent refused", "Doing", `[]`, `[]`, recentUpdated, false, "refused", "waits for a person", "take_over=true", ""},
		{"doing unclaimed quiet refused", "Doing", `[]`, `[]`, oldUpdated, false, "refused", "waits for a person", "take_over=true", ""},
		{"doing unclaimed quiet takeover refused", "Doing", `[]`, `[]`, oldUpdated, true, "refused", "waits for a person", "", ""},
		{"doing held recent conflict without takeover hint", "Doing", `[{"id":1,"username":"alex"}]`, claimComment, recentUpdated, false, "conflict", "demo-agent", "take_over=true", "demo-agent"},
		{"doing held quiet conflict without takeover hint", "Doing", `[{"id":1,"username":"alex"}]`, claimComment, oldUpdated, false, "conflict", "demo-agent", "take_over=true", "demo-agent"},
		{"doing held recent takeover refused with held_by", "Doing", `[{"id":1,"username":"alex"}]`, claimComment, recentUpdated, true, "refused", "waits for a person", "", "demo-agent"},
		{"doing held quiet takeover refused with held_by", "Doing", `[{"id":1,"username":"alex"}]`, claimComment, oldUpdated, true, "refused", "waits for a person", "", "demo-agent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method != http.MethodGet:
					t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusTeapot)
				case strings.HasSuffix(r.URL.Path, "/user"):
					fmt.Fprint(w, `{"id":1,"username":"alex"}`)
				case strings.HasSuffix(r.URL.Path, "/views"):
					fmt.Fprint(w, `{"items":[{"id":1,"title":"Kanban","view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case strings.HasSuffix(r.URL.Path, "/buckets/tasks"):
					fmt.Fprint(w, `{"items":[{"id":10,"title":"To-Do","position":1},{"id":11,"title":"Doing","position":2}],"page":1,"per_page":50,"total":2,"total_pages":1}`)
				default:
					count := 0
					if tc.comments != "[]" {
						count = 1
					}
					fmt.Fprintf(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","updated":%q,"labels":[{"id":9,"title":"needs-answer"}],"buckets":[{"id":11,"project_view_id":1,"title":%q}],"assignees":%s,"comment_count":%d,"comments":%s}`,
						tc.updated, tc.lane, tc.assignees, count, tc.comments)
				}
			})
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
				Name:      "vikunja_claim_task",
				Arguments: map[string]any{"task_id": 7, "worker": "second-agent", "take_over": tc.takeOver},
			})
			if err != nil {
				t.Fatal(err)
			}
			raw := result.Content[0].(*mcp.TextContent).Text
			var got struct {
				Code   string `json:"code"`
				Error  string `json:"error"`
				HeldBy struct {
					Worker string `json:"worker"`
				} `json:"held_by"`
			}
			if err := json.Unmarshal([]byte(raw), &got); err != nil || !result.IsError {
				t.Fatalf("expected error JSON, got %s (%v)", raw, err)
			}
			if got.Code != tc.wantCode || !strings.Contains(got.Error, tc.wantSub) {
				t.Errorf("got code=%q error=%q, want code=%q containing %q", got.Code, got.Error, tc.wantCode, tc.wantSub)
			}
			if tc.wantAbsent != "" && strings.Contains(got.Error, tc.wantAbsent) {
				t.Errorf("error must not contain %q: %q", tc.wantAbsent, got.Error)
			}
			if got.HeldBy.Worker != tc.wantHeldBy {
				t.Errorf("held_by.worker=%q, want %q", got.HeldBy.Worker, tc.wantHeldBy)
			}
		})
	}
}
