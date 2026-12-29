package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

func TestAssignResolvesBotAccount(t *testing.T) {
	for _, tc := range []struct {
		name      string
		actors    map[string]config.Actor
		mode      string
		usernames []string
		wantIDs   []int64
		wantNames []string
		searchOut string // Optional JSON items returned by users/search (bots omitted by default).
		wantUsers int32
	}{
		{
			name:      "add exact bot username",
			mode:      "add",
			usernames: []string{"bot-example"},
			wantIDs:   []int64{4},
			wantNames: []string{"bot-example"},
			wantUsers: 1,
		},
		{
			name:      "set case-insensitive bot username",
			mode:      "set",
			usernames: []string{"Bot-Example"},
			wantIDs:   []int64{4},
			wantNames: []string{"bot-example"},
			wantUsers: 1,
		},
		{
			name:      "add via actor alias",
			actors:    map[string]config.Actor{"helper": {Username: "bot-example", TokenEnv: "VIKUNJA_TOKEN"}},
			mode:      "add",
			usernames: []string{"helper"},
			wantIDs:   []int64{4},
			wantNames: []string{"bot-example"},
			wantUsers: 1,
		},
		{
			name:      "exact bot beats different-case search result",
			mode:      "add",
			usernames: []string{"bot-example"},
			searchOut: `[{"id":9,"username":"Bot-Example"}]`,
			wantIDs:   []int64{4},
			wantNames: []string{"bot-example"},
			wantUsers: 1,
		},
		{
			name:      "search hit skips GET /user",
			mode:      "add",
			usernames: []string{"alex"},
			searchOut: `[{"id":1,"username":"alex"}]`,
			wantIDs:   []int64{1},
			wantNames: []string{"alex"},
			wantUsers: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var userCalls atomic.Int32
			assignees := []map[string]any{}
			var added []int64
			var setIDs []int64

			session := connected(t, tc.actors, func(w http.ResponseWriter, r *http.Request) {
				p := strings.TrimPrefix(r.URL.Path, "/api/v2")
				mu.Lock()
				defer mu.Unlock()
				switch {
				case p == "/projects/3/users/search":
					items, total, pages := "[]", 0, 0
					if tc.searchOut != "" {
						items, total, pages = tc.searchOut, 1, 1
					}
					fmt.Fprintf(w, `{"items":%s,"page":1,"per_page":50,"total":%d,"total_pages":%d}`, items, total, pages)
				case p == "/user":
					userCalls.Add(1)
					fmt.Fprint(w, `{"id":4,"username":"bot-example","name":"Bot","bot_owner_id":1}`)
				case r.Method == "POST" && p == "/tasks/7/assignees":
					var body struct {
						UserID int64 `json:"user_id"`
					}
					if err := json.UnmarshalRead(r.Body, &body); err != nil {
						t.Error(err)
					}
					added = append(added, body.UserID)
					assignees = append(assignees, map[string]any{"id": body.UserID, "username": userName(body.UserID)})
					_ = json.MarshalWrite(w, body)
				case r.Method == "PUT" && p == "/tasks/7/assignees/bulk":
					var body struct {
						Assignees []struct {
							ID int64 `json:"id"`
						} `json:"assignees"`
					}
					if err := json.UnmarshalRead(r.Body, &body); err != nil {
						t.Error(err)
					}
					setIDs = nil
					assignees = nil
					for _, one := range body.Assignees {
						setIDs = append(setIDs, one.ID)
						assignees = append(assignees, map[string]any{"id": one.ID, "username": userName(one.ID)})
					}
					_ = json.MarshalWrite(w, body)
				default:
					_ = json.MarshalWrite(w, map[string]any{"id": 7, "project_id": 3, "identifier": "DEMO-1", "assignees": assignees})
				}
			})

			args := map[string]any{"task_id": 7, "usernames": tc.usernames, "mode": tc.mode}
			if tc.actors != nil {
				args["actor"] = "helper"
			}
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_assign", Arguments: args})
			if err != nil || result.IsError {
				t.Fatalf("got %+v and %v", result, err)
			}
			if got := userCalls.Load(); got != tc.wantUsers {
				t.Errorf("GET /user called %d times, want %d", got, tc.wantUsers)
			}
			mu.Lock()
			gotIDs := slices.Clone(added)
			if tc.mode == "set" {
				gotIDs = slices.Clone(setIDs)
			}
			mu.Unlock()
			if !slices.Equal(gotIDs, tc.wantIDs) {
				t.Errorf("%s ids = %v, want %v", tc.mode, gotIDs, tc.wantIDs)
			}
			if len(result.Content) != 1 {
				t.Fatalf("got %d content blocks, want 1", len(result.Content))
			}
			part, ok := result.Content[0].(*mcp.TextContent)
			if !ok {
				t.Fatalf("got content type %T, want *mcp.TextContent", result.Content[0])
			}
			var body struct {
				Changed []string `json:"changed"`
			}
			if err := json.Unmarshal([]byte(part.Text), &body); err != nil {
				t.Fatalf("decode %s: %v", part.Text, err)
			}
			if !slices.Equal(body.Changed, tc.wantNames) {
				t.Errorf("changed = %v, want %v", body.Changed, tc.wantNames)
			}
		})
	}
}

func TestAssignBotFallbackNegativeAndCaching(t *testing.T) {
	for _, tc := range []struct {
		name         string
		usernames    []string
		searchStatus int
		userStatus   int
		tokenStatus  int
		userDrop     bool
		wantParts    []string
		absentParts  []string
		wantUsers    int32
	}{
		{
			name:         "unknown username returns not_found",
			usernames:    []string{"missing-one"},
			searchStatus: http.StatusOK,
			userStatus:   http.StatusOK,
			wantParts:    []string{`"code":"not_found"`, "missing-one"},
			wantUsers:    1,
		},
		{
			name:         "search 403 does not call GET /user",
			usernames:    []string{"bot-example"},
			searchStatus: http.StatusForbidden,
			userStatus:   http.StatusOK,
			wantParts:    []string{`"code":"http_403"`},
			wantUsers:    0,
		},
		{
			name:         "search 404 does not call GET /user",
			usernames:    []string{"bot-example"},
			searchStatus: http.StatusNotFound,
			userStatus:   http.StatusOK,
			wantParts:    []string{`"code":"http_404"`},
			wantUsers:    0,
		},
		{
			name:         "GET /user 403 still returns not_found",
			usernames:    []string{"missing-one"},
			searchStatus: http.StatusOK,
			userStatus:   http.StatusForbidden,
			wantParts:    []string{`"code":"not_found"`, "missing-one"},
			absentParts:  []string{"http_403", "forbidden-detail"},
			wantUsers:    1,
		},
		{
			name:         "GET /user 401 missing permission still returns not_found",
			usernames:    []string{"missing-one"},
			searchStatus: http.StatusOK,
			userStatus:   http.StatusUnauthorized,
			wantParts:    []string{`"code":"not_found"`, "missing-one"},
			absentParts:  []string{"http_401", "permission"},
			wantUsers:    1,
		},
		{
			name:         "bot found then missing calls GET /user once",
			usernames:    []string{"bot-example", "missing-two"},
			searchStatus: http.StatusOK,
			userStatus:   http.StatusOK,
			wantParts:    []string{`"code":"not_found"`, "missing-two"},
			wantUsers:    1,
		},
		{
			name:         "GET /user 500 propagates",
			usernames:    []string{"bot-example"},
			searchStatus: http.StatusOK,
			userStatus:   http.StatusInternalServerError,
			wantParts:    []string{`"code":"http_500"`},
			absentParts:  []string{`"code":"not_found"`},
			wantUsers:    1,
		},
		{
			name:         "GET /user 401 invalid token propagates",
			usernames:    []string{"bot-example"},
			searchStatus: http.StatusOK,
			userStatus:   http.StatusUnauthorized,
			tokenStatus:  http.StatusUnauthorized,
			wantParts:    []string{`"code":"http_401"`},
			absentParts:  []string{`"code":"not_found"`},
			wantUsers:    1,
		},
		{
			name:         "GET /user network error propagates",
			usernames:    []string{"bot-example"},
			searchStatus: http.StatusOK,
			userDrop:     true,
			wantParts:    []string{`"code":"network"`},
			wantUsers:    2, // Call.Get retries once on transient network failures.
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var userCalls atomic.Int32
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				p := strings.TrimPrefix(r.URL.Path, "/api/v2")
				switch {
				case p == "/projects/3/users/search":
					if tc.searchStatus != http.StatusOK {
						w.WriteHeader(tc.searchStatus)
						return
					}
					if tc.userDrop {
						w.Header().Set("Connection", "close")
					}
					fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
				case p == "/user":
					userCalls.Add(1)
					if tc.userDrop {
						if hj, ok := w.(http.Hijacker); ok {
							if conn, _, err := hj.Hijack(); err == nil {
								_ = conn.Close()
								return
							}
						}
						t.Error("response writer does not support hijacking")
						return
					}
					if tc.userStatus != http.StatusOK {
						w.WriteHeader(tc.userStatus)
						fmt.Fprint(w, `{"title":"forbidden-detail"}`)
						return
					}
					fmt.Fprint(w, `{"id":4,"username":"bot-example","name":"Bot","bot_owner_id":1}`)
				case p == "/token/test":
					if tc.tokenStatus != 0 {
						w.WriteHeader(tc.tokenStatus)
					}
					fmt.Fprint(w, `{"message":"ok","permissions":{}}`)
				default:
					if r.Method != http.MethodGet {
						t.Errorf("unexpected %s %s", r.Method, p)
						w.WriteHeader(http.StatusTeapot)
						return
					}
					fmt.Fprint(w, `{"id":7,"project_id":3,"identifier":"DEMO-1"}`)
				}
			})

			text := refusal(t, session, "vikunja_assign", map[string]any{"task_id": 7, "usernames": tc.usernames})
			for _, part := range tc.wantParts {
				if !strings.Contains(text, part) {
					t.Errorf("%q missing in %s", part, text)
				}
			}
			for _, part := range tc.absentParts {
				if strings.Contains(text, part) {
					t.Errorf("%q leaked in %s", part, text)
				}
			}
			if got := userCalls.Load(); got != tc.wantUsers {
				t.Errorf("GET /user called %d times, want %d", got, tc.wantUsers)
			}
		})
	}
}

func TestAssignRemoveDisambiguatesBotAccount(t *testing.T) {
	for _, tc := range []struct {
		name      string
		assignees string
		remove    []string
		wantErr   string
		wantUsers int32
	}{
		{
			name:      "exact bot leaves different-case assignee on task",
			assignees: `[{"id":9,"username":"Bot-Example"}]`,
			remove:    []string{"bot-example"},
			wantUsers: 1,
		},
		{
			name:      "other-case name is ambiguous with self bot",
			assignees: `[{"id":9,"username":"Bot-Example"}]`,
			remove:    []string{"BOT-EXAMPLE"},
			wantErr:   `"code":"ambiguous"`,
			wantUsers: 1,
		},
		{
			name:      "empty null assignees still checks /user consistently",
			assignees: `null`,
			remove:    []string{"bot-example"},
			wantUsers: 1,
		},
		{
			name:      "empty slice assignees still checks /user consistently",
			assignees: `[]`,
			remove:    []string{"bot-example"},
			wantUsers: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var userCalls atomic.Int32
			var deletes atomic.Int32
			session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
				p := strings.TrimPrefix(r.URL.Path, "/api/v2")
				switch {
				case r.Method == http.MethodDelete:
					deletes.Add(1)
					t.Errorf("unexpected %s %s", r.Method, p)
					w.WriteHeader(http.StatusTeapot)
				case p == "/projects/3/users/search":
					fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
				case p == "/user":
					userCalls.Add(1)
					fmt.Fprint(w, `{"id":4,"username":"bot-example","name":"Bot","bot_owner_id":1}`)
				default:
					if r.Method != http.MethodGet {
						t.Errorf("unexpected %s %s", r.Method, p)
						w.WriteHeader(http.StatusTeapot)
						return
					}
					fmt.Fprintf(w, `{"id":7,"project_id":3,"identifier":"DEMO-1","assignees":%s}`, tc.assignees)
				}
			})
			if tc.wantErr != "" {
				text := refusal(t, session, "vikunja_assign", map[string]any{"task_id": 7, "usernames": tc.remove, "mode": "remove"})
				if !strings.Contains(text, tc.wantErr) {
					t.Errorf("%q missing in %s", tc.wantErr, text)
				}
			} else {
				result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
					Name:      "vikunja_assign",
					Arguments: map[string]any{"task_id": 7, "usernames": tc.remove, "mode": "remove"},
				})
				if err != nil || result.IsError {
					t.Fatalf("got %+v and %v", result, err)
				}
			}
			if got := deletes.Load(); got != 0 {
				t.Errorf("DELETE called %d times, want 0", got)
			}
			if got := userCalls.Load(); got != tc.wantUsers {
				t.Errorf("GET /user called %d times, want %d", got, tc.wantUsers)
			}
		})
	}
}

func userName(id int64) string {
	switch id {
	case 1:
		return "alex"
	case 4:
		return "bot-example"
	default:
		return ""
	}
}
