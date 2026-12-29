package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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
	return connectedWithActor(t, "", policy, handler)
}

func connectedWithActor(t *testing.T, username string, policy config.Policy, handler http.HandlerFunc) *mcp.ClientSession {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	actors, err := config.NewActors(nil, "", func(name string) string {
		if strings.HasSuffix(name, "_FILE") {
			return ""
		}
		if name == "VIKUNJA_USERNAME" {
			return username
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

func callComment(t *testing.T, session *mcp.ClientSession, arguments map[string]any) (map[string]any, bool) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "vikunja_comment",
		Arguments: arguments,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := result.Content[0].(*mcp.TextContent).Text
	var got map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return got, result.IsError
}

func TestAskQuestionValidation(t *testing.T) {
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	session := connectedWithActor(t, "alex", policy, func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("validation failure reached Vikunja: %s %s", r.Method, r.URL.Path)
	})
	noActor := connectedWithActor(t, "", policy, func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("missing person reached Vikunja: %s %s", r.Method, r.URL.Path)
	})
	cases := []struct {
		name    string
		session *mcp.ClientSession
		args    map[string]any
		want    string
	}{
		{"missing options", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "recommended": 1}, "options is required"},
		{"empty options", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{}, "recommended": 1}, "options is required"},
		{"one option", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A"}, "recommended": 1}, "2 to 4 entries, not 1"},
		{"five options", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B", "C", "D", "E"}, "recommended": 1}, "2 to 4 entries, not 5"},
		{"blank option heading", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "#"}, "recommended": 1}, "each option must not be blank"},
		{"blank option leading spaces", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"   ", "Keep A", "Switch to B"}, "recommended": 2}, "each option must not be blank"},
		{"blank option empty string", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"Keep A", "", "Switch to B"}, "recommended": 3}, "each option must not be blank"},
		{"blank option trailing spaces", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"Keep A", "   "}, "recommended": 1}, "each option must not be blank"},
		{"blank option in json string", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": `["Keep A", "", "Switch to B"]`, "recommended": 2}, "each option must not be blank"},
		{"missing recommended", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}}, "recommended is required"},
		{"recommended zero", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 0}, "1 to 2, not 0"},
		{"recommended negative", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": -1}, "1 to 2, not -1"},
		{"recommended too high", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 3}, "1 to 2, not 3"},
		{"blank comment spaces", session, map[string]any{"task_id": 7, "kind": "question", "comment": "   ", "options": []string{"A", "B"}, "recommended": 1}, "comment must not be blank"},
		{"blank comment heading", session, map[string]any{"task_id": 7, "kind": "question", "comment": "#", "options": []string{"A", "B"}, "recommended": 1}, "comment must not be blank"},
		{"handoff next on question", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1, "next": "do it"}, "for kind=handoff, not kind=question"},
		{"handoff not_checked on question", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1, "not_checked": "x"}, "for kind=handoff, not kind=question"},
		{"handoff where on question", session, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1, "where": "branch"}, "for kind=handoff, not kind=question"},
		{"question options on handoff", session, map[string]any{"task_id": 7, "kind": "handoff", "comment": "Done", "next": "Ship", "options": []string{"A", "B"}}, "for kind=question, not kind=handoff"},
		{"question recommended on handoff", session, map[string]any{"task_id": 7, "kind": "handoff", "comment": "Done", "next": "Ship", "recommended": 1}, "for kind=question, not kind=handoff"},
		{"question person on handoff", session, map[string]any{"task_id": 7, "kind": "handoff", "comment": "Done", "next": "Ship", "person": "alex"}, "for kind=question, not kind=handoff"},
		{"question options on ordinary", session, map[string]any{"task_id": 7, "comment": "Note", "options": []string{"A", "B"}}, "pass kind=question"},
		{"question recommended on ordinary", session, map[string]any{"task_id": 7, "comment": "Note", "recommended": 1}, "pass kind=question"},
		{"question person on ordinary", session, map[string]any{"task_id": 7, "comment": "Note", "person": "alex"}, "pass kind=question"},
		{"unknown kind", session, map[string]any{"task_id": 7, "kind": "note", "comment": "Hi"}, `unknown kind "note"`},
		{"missing person without username", noActor, map[string]any{"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1}, "person is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, failed := callComment(t, tc.session, tc.args)
			if !failed {
				t.Fatalf("expected error, got %v", got)
			}
			if got["code"] != "invalid_argument" || got["write"] != "not_sent" || !strings.Contains(got["error"].(string), tc.want) {
				t.Errorf("got %v, want invalid_argument/not_sent containing %q", got, tc.want)
			}
		})
	}
}

func TestAskQuestionFlow(t *testing.T) {
	t.Run("bot defaults person to actor, creates label, shifts headings, and escapes html", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var order []string
		var storedComment string
		session := connectedWithActor(t, "alex", policy, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			mu.Lock()
			if r.Method != http.MethodGet {
				order = append(order, r.Method+" "+path)
			}
			mu.Unlock()
			switch {
			case r.Method == http.MethodGet && path == "/tasks/7":
				fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[]}`)
			case r.Method == http.MethodGet && path == "/projects/3/users/search":
				fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/labels":
				fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			case r.Method == http.MethodGet && path == "/user":
				fmt.Fprint(w, `{"id":99,"username":"bot-demo","bot_owner_id":1}`)
			case r.Method == http.MethodPost && path == "/labels":
				fmt.Fprint(w, `{"id":42,"title":"needs-answer"}`)
			case r.Method == http.MethodPost && path == "/tasks/7/labels":
				fmt.Fprint(w, `{"label_id":42}`)
			case r.Method == http.MethodPost && path == "/tasks/7/comments":
				raw, _ := io.ReadAll(r.Body)
				var payload struct {
					Comment string `json:"comment"`
				}
				if err := json.Unmarshal(raw, &payload); err != nil {
					t.Error(err)
				}
				mu.Lock()
				storedComment = payload.Comment
				mu.Unlock()
				fmt.Fprint(w, `{"id":101}`)
			default:
				t.Errorf("unexpected %s %s", r.Method, path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		got, failed := callComment(t, session, map[string]any{
			"task_id":     7,
			"kind":        "QUESTION",
			"comment":     "# Context\nPick one?",
			"options":     []string{"Keep `a < b`", "# Alt\nDrop it"},
			"recommended": 1,
		})
		if failed {
			t.Fatalf("unexpected error: %v", got)
		}
		if got["comment_id"].(float64) != 101 || got["mentioned"] != "alex" {
			t.Errorf("unexpected result: %v", got)
		}
		if _, hasNote := got["note"]; hasNote {
			t.Errorf("bot account must not emit self-mention note: %v", got)
		}
		lbl := got["label"].(map[string]any)
		if lbl["id"].(float64) != 42 || lbl["title"] != "needs-answer" || lbl["created"] != true {
			t.Errorf("unexpected label: %v", lbl)
		}
		mu.Lock()
		defer mu.Unlock()
		wantOrder := []string{"POST /labels", "POST /tasks/7/labels", "POST /tasks/7/comments"}
		if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
			t.Errorf("write order=%v, want %v", order, wantOrder)
		}
		wantHTML := `<h3>Question</h3><h4>Context</h4><p>Pick one?</p><ol><li><p>Keep <code>a &lt; b</code></p></li><li><h4>Alt</h4><p>Drop it</p></li></ol><p>Recommended: 1</p><p><mention-user data-id="alex" data-label="alex">@alex</mention-user></p>`
		if storedComment != wantHTML {
			t.Errorf("stored HTML:\ngot:  %s\nwant: %s", storedComment, wantHTML)
		}
	})

	t.Run("escapes special characters in username", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var stored string
		session := connectedWithActor(t, `a"b<c`, policy, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			switch {
			case r.Method == http.MethodGet && path == "/tasks/7":
				fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[{"id":9,"title":"needs-answer"}]}`)
			case r.Method == http.MethodGet && path == "/projects/3/users/search":
				fmt.Fprint(w, `{"items":[{"id":1,"username":"a\"b<c"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/user":
				w.WriteHeader(http.StatusUnauthorized)
			case r.Method == http.MethodGet && path == "/token/test":
				fmt.Fprint(w, `{"permissions":{"tasks":["read_one"]}}`)
			case r.Method == http.MethodPost && path == "/tasks/7/comments":
				raw, _ := io.ReadAll(r.Body)
				var payload struct {
					Comment string `json:"comment"`
				}
				_ = json.Unmarshal(raw, &payload)
				mu.Lock()
				stored = payload.Comment
				mu.Unlock()
				fmt.Fprint(w, `{"id":5}`)
			default:
				t.Errorf("unexpected %s %s", r.Method, path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		got, failed := callComment(t, session, map[string]any{
			"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 2,
		})
		if failed {
			t.Fatalf("unexpected error: %v", got)
		}
		if _, hasNote := got["note"]; hasNote {
			t.Errorf("unreadable /user must omit note: %v", got)
		}
		if _, hasLabel := got["label"]; hasLabel {
			t.Errorf("existing label must omit label field: %v", got)
		}
		mu.Lock()
		defer mu.Unlock()
		want := `<mention-user data-id="a&#34;b&lt;c" data-label="a&#34;b&lt;c">@a&#34;b&lt;c</mention-user>`
		if !strings.Contains(stored, want) {
			t.Errorf("missing escaped mention %s in %s", want, stored)
		}
	})

	t.Run("self-mention emits note, other user does not", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name     string
			person   string
			wantNote bool
		}{
			{"self", "alex", true},
			{"other", "sam", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				session := connectedWithActor(t, "alex", policy, func(w http.ResponseWriter, r *http.Request) {
					path := strings.TrimPrefix(r.URL.Path, "/api/v2")
					switch {
					case r.Method == http.MethodGet && path == "/tasks/7":
						fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[{"id":9,"title":"Needs-Answer"}]}`)
					case r.Method == http.MethodGet && path == "/projects/3/users/search":
						fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"},{"id":2,"username":"sam"}],"page":1,"per_page":50,"total":2,"total_pages":1}`)
					case r.Method == http.MethodGet && path == "/user":
						fmt.Fprint(w, `{"id":1,"username":"alex"}`)
					case r.Method == http.MethodPost && path == "/tasks/7/comments":
						fmt.Fprint(w, `{"id":77}`)
					default:
						t.Errorf("unexpected %s %s", r.Method, path)
						w.WriteHeader(http.StatusNotFound)
					}
				})
				got, failed := callComment(t, session, map[string]any{
					"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1, "person": tc.person,
				})
				if failed {
					t.Fatalf("unexpected error: %v", got)
				}
				if _, hasLabel := got["label"]; hasLabel {
					t.Errorf("case-variant existing label must not re-attach: %v", got)
				}
				note, hasNote := got["note"].(string)
				if hasNote != tc.wantNote || (tc.wantNote && !strings.Contains(note, "does not notify")) {
					t.Errorf("wantNote=%t, got note=%q (present=%t)", tc.wantNote, note, hasNote)
				}
			})
		}
	})

	t.Run("concurrent 8001 on label attach still writes comment cleanly", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		var postedComment atomic.Bool
		session := connectedWithActor(t, "alex", policy, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			switch {
			case r.Method == http.MethodGet && path == "/tasks/7":
				fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[]}`)
			case r.Method == http.MethodGet && path == "/projects/3/users/search":
				fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/labels":
				fmt.Fprint(w, `{"items":[{"id":9,"title":"needs-answer"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/user":
				fmt.Fprint(w, `{"id":99,"username":"bot","bot_owner_id":1}`)
			case r.Method == http.MethodPost && path == "/tasks/7/labels":
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"code":8001,"message":"already attached"}`)
			case r.Method == http.MethodPost && path == "/tasks/7/comments":
				postedComment.Store(true)
				fmt.Fprint(w, `{"id":88}`)
			default:
				t.Errorf("unexpected %s %s", r.Method, path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		got, failed := callComment(t, session, map[string]any{
			"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1,
		})
		if failed || !postedComment.Load() {
			t.Fatalf("failed=%t posted=%t got=%v", failed, postedComment.Load(), got)
		}
		if _, hasLabel := got["label"]; hasLabel {
			t.Errorf("8001 attach must omit label: %v", got)
		}
	})

	t.Run("comment failure with existing waiting label has no failed_step", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		session := connectedWithActor(t, "alex", policy, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			switch {
			case r.Method == http.MethodGet && path == "/tasks/7":
				fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[{"id":9,"title":"needs-answer"}]}`)
			case r.Method == http.MethodGet && path == "/projects/3/users/search":
				fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/user":
				fmt.Fprint(w, `{"id":99,"username":"bot","bot_owner_id":1}`)
			case r.Method == http.MethodPost && path == "/tasks/7/comments":
				w.WriteHeader(http.StatusForbidden)
			default:
				t.Errorf("unexpected %s %s", r.Method, path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		got, failed := callComment(t, session, map[string]any{
			"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1,
		})
		if !failed || got["write"] != "refused" || got["failed_step"] != nil {
			t.Fatalf("expected refused without failed_step, got %v", got)
		}
	})
}

func TestAskQuestionLabelsAndPeople(t *testing.T) {
	t.Run("labels.allowed refuses unlisted waiting label before writing", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		policy.Project = "Demo"
		policy.Labels.Allowed = []string{"bug", "docs"}
		session := connectedWithActor(t, "alex", policy, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			switch {
			case r.Method != http.MethodGet:
				t.Errorf("unexpected write %s %s", r.Method, path)
				w.WriteHeader(http.StatusTeapot)
			case path == "/tasks/7":
				fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[]}`)
			case path == "/projects/3/users/search":
				fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case path == "/projects/3":
				fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
			default:
				t.Errorf("unexpected %s %s", r.Method, path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		got, failed := callComment(t, session, map[string]any{
			"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1,
		})
		if !failed || got["code"] != "refused" || got["write"] != "not_sent" || !strings.Contains(got["error"].(string), "LABEL_NOT_IN_VOCABULARY") {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("custom allowed waiting label picks oldest id on duplicates", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		policy.Project = "Demo"
		policy.Labels.Waiting = "ask-human"
		policy.Labels.Allowed = []string{"ask-human"}
		var attachedID atomic.Int64
		session := connectedWithActor(t, "alex", policy, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			switch {
			case r.Method == http.MethodGet && path == "/tasks/7":
				fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[]}`)
			case r.Method == http.MethodGet && path == "/projects/3/users/search":
				fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/projects/3":
				fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
			case r.Method == http.MethodGet && path == "/labels":
				fmt.Fprint(w, `{"items":[{"id":55,"title":"Ask-Human"},{"id":12,"title":"Ask-Human"}],"page":1,"per_page":50,"total":2,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/user":
				fmt.Fprint(w, `{"id":99,"username":"bot","bot_owner_id":1}`)
			case r.Method == http.MethodPost && path == "/tasks/7/labels":
				raw, _ := io.ReadAll(r.Body)
				var payload struct {
					LabelID int64 `json:"label_id"`
				}
				_ = json.Unmarshal(raw, &payload)
				attachedID.Store(payload.LabelID)
				fmt.Fprint(w, `{"label_id":12}`)
			case r.Method == http.MethodPost && path == "/tasks/7/comments":
				fmt.Fprint(w, `{"id":9}`)
			default:
				t.Errorf("unexpected %s %s", r.Method, path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		got, failed := callComment(t, session, map[string]any{
			"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1,
		})
		if failed || attachedID.Load() != 12 {
			t.Fatalf("failed=%t attachedID=%d got=%v", failed, attachedID.Load(), got)
		}
		lbl := got["label"].(map[string]any)
		if lbl["id"].(float64) != 12 || lbl["title"] != "Ask-Human" || lbl["created"] != false {
			t.Errorf("unexpected label: %v", lbl)
		}
	})

	t.Run("string options split only on newlines and string recommended works", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var stored string
		session := connectedWithActor(t, "alex", policy, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			switch {
			case r.Method == http.MethodGet && path == "/tasks/7":
				fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[{"id":9,"title":"needs-answer"}]}`)
			case r.Method == http.MethodGet && path == "/projects/3/users/search":
				fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/user":
				fmt.Fprint(w, `{"id":99,"username":"bot","bot_owner_id":1}`)
			case r.Method == http.MethodPost && path == "/tasks/7/comments":
				raw, _ := io.ReadAll(r.Body)
				var payload struct {
					Comment string `json:"comment"`
				}
				_ = json.Unmarshal(raw, &payload)
				mu.Lock()
				stored = payload.Comment
				mu.Unlock()
				fmt.Fprint(w, `{"id":19}`)
			default:
				t.Errorf("unexpected %s %s", r.Method, path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		got, failed := callComment(t, session, map[string]any{
			"task_id": 7, "kind": "question", "comment": "Which?", "options": "Keep A, fast\nUse B, safe", "recommended": "2",
		})
		if failed {
			t.Fatalf("unexpected error: %v", got)
		}
		mu.Lock()
		defer mu.Unlock()
		want := `<ol><li><p>Keep A, fast</p></li><li><p>Use B, safe</p></li></ol><p>Recommended: 2</p>`
		if !strings.Contains(stored, want) {
			t.Errorf("missing %s in %s", want, stored)
		}
	})

	t.Run("non-board project allows waiting label outside labels.allowed", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		policy.Project = "Demo"
		policy.Labels.Allowed = []string{"bug", "docs"}
		session := connectedWithActor(t, "alex", policy, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			switch {
			case r.Method == http.MethodGet && path == "/tasks/7":
				fmt.Fprint(w, `{"id":7,"project_id":4,"identifier":"OTHER-1","labels":[]}`)
			case r.Method == http.MethodGet && path == "/projects/4/users/search":
				fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/projects/4":
				fmt.Fprint(w, `{"id":4,"title":"Other","identifier":"OTHER"}`)
			case r.Method == http.MethodGet && path == "/labels":
				fmt.Fprint(w, `{"items":[{"id":9,"title":"needs-answer"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/user":
				fmt.Fprint(w, `{"id":99,"username":"bot","bot_owner_id":1}`)
			case r.Method == http.MethodPost && path == "/tasks/7/labels":
				fmt.Fprint(w, `{"label_id":9}`)
			case r.Method == http.MethodPost && path == "/tasks/7/comments":
				fmt.Fprint(w, `{"id":21}`)
			default:
				t.Errorf("unexpected %s %s", r.Method, path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		got, failed := callComment(t, session, map[string]any{
			"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1,
		})
		if failed || got["mentioned"] != "alex" {
			t.Fatalf("failed=%t got=%v", failed, got)
		}
	})

	t.Run("deadline expiry after attach reports not_sent with failed_step comment", func(t *testing.T) {
		session := logged(t, map[string]config.Actor{"alex": {Username: "alex", TokenEnv: "VIKUNJA_TOKEN"}}, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			switch {
			case r.Method == http.MethodGet && path == "/tasks/7":
				fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[]}`)
			case r.Method == http.MethodGet && path == "/projects/3/users/search":
				fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/labels":
				fmt.Fprint(w, `{"items":[{"id":9,"title":"needs-answer"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodGet && path == "/user":
				fmt.Fprint(w, `{"id":99,"username":"bot","bot_owner_id":1}`)
			case r.Method == http.MethodPost && path == "/tasks/7/labels":
				time.Sleep(500 * time.Millisecond)
				fmt.Fprint(w, `{"label_id":9}`)
			default:
				t.Errorf("unexpected %s %s", r.Method, path)
				w.WriteHeader(http.StatusNotFound)
			}
		}, func(s *config.Settings) { s.Deadline = 300 * time.Millisecond })
		got, failed := callComment(t, session, map[string]any{
			"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1,
		})
		if !failed || got["failed_step"] != "comment" || got["write"] != "not_sent" || got["task_id"].(float64) != 7 || got["identifier"] != "DEMO-1" {
			t.Fatalf("expected failed_step=comment/not_sent, got %v", got)
		}
	})

	t.Run("slow /user does not block or fail question write", func(t *testing.T) {
		var mu sync.Mutex
		var order []string
		session := logged(t, map[string]config.Actor{"alex": {Username: "alex", TokenEnv: "VIKUNJA_TOKEN"}}, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v2")
			mu.Lock()
			order = append(order, r.Method+" "+path)
			mu.Unlock()
			switch {
			case r.Method == http.MethodGet && path == "/tasks/7":
				fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[{"id":9,"title":"needs-answer"}]}`)
			case r.Method == http.MethodGet && path == "/projects/3/users/search":
				fmt.Fprint(w, `{"items":[{"id":1,"username":"alex"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			case r.Method == http.MethodPost && path == "/tasks/7/comments":
				fmt.Fprint(w, `{"id":31}`)
			case r.Method == http.MethodGet && path == "/user":
				select {
				case <-r.Context().Done():
				case <-time.After(time.Second):
				}
			default:
				t.Errorf("unexpected %s %s", r.Method, path)
				w.WriteHeader(http.StatusNotFound)
			}
		}, func(s *config.Settings) { s.Deadline = 250 * time.Millisecond })
		got, failed := callComment(t, session, map[string]any{
			"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1,
		})
		if failed || got["comment_id"].(float64) != 31 || got["mentioned"] != "alex" {
			t.Fatalf("failed=%t got=%v", failed, got)
		}
		if _, hasNote := got["note"]; hasNote {
			t.Errorf("timed-out /user must omit note: %v", got)
		}
		mu.Lock()
		defer mu.Unlock()
		commentIdx, userIdx := -1, -1
		for i, req := range order {
			if req == "POST /tasks/7/comments" {
				commentIdx = i
			}
			if req == "GET /user" {
				userIdx = i
			}
		}
		if commentIdx < 0 || userIdx < 0 || userIdx < commentIdx {
			t.Errorf("expected GET /user after POST /tasks/7/comments, got order=%v", order)
		}
	})

	t.Run("unknown and ambiguous people fail before any write", func(t *testing.T) {
		policy, err := config.LoadPolicy("")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name     string
			users    string
			person   string
			wantCode string
		}{
			{"unknown", `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`, "ghost", "not_found"},
			{"ambiguous", `{"items":[{"id":1,"username":"Alex"},{"id":2,"username":"alex"}],"page":1,"per_page":50,"total":2,"total_pages":1}`, "ALEX", "ambiguous"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				session := connectedWithActor(t, "alex", policy, func(w http.ResponseWriter, r *http.Request) {
					path := strings.TrimPrefix(r.URL.Path, "/api/v2")
					switch {
					case r.Method != http.MethodGet:
						t.Errorf("unexpected write %s %s", r.Method, path)
						w.WriteHeader(http.StatusTeapot)
					case path == "/tasks/7":
						fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","labels":[]}`)
					case path == "/projects/3/users/search":
						fmt.Fprint(w, tc.users)
					case path == "/user":
						fmt.Fprint(w, `{"id":99,"username":"bot","bot_owner_id":1}`)
					default:
						t.Errorf("unexpected %s %s", r.Method, path)
						w.WriteHeader(http.StatusNotFound)
					}
				})
				got, failed := callComment(t, session, map[string]any{
					"task_id": 7, "kind": "question", "comment": "Which?", "options": []string{"A", "B"}, "recommended": 1, "person": tc.person,
				})
				if !failed || got["code"] != tc.wantCode || got["write"] != "not_sent" {
					t.Errorf("got %v, want %s/not_sent", got, tc.wantCode)
				}
			})
		}
	})
}
