package tools_test

import (
	"cmp"
	json "encoding/json/v2"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// tryClaim claims the task 7 as somebody new, and returns the error and who has the task.
// Every answer of Vikunja comes from handler, but for the account and a project without a kanban view.
func tryClaim(t *testing.T, handler http.HandlerFunc) (code, worker, said string) {
	t.Helper()
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method != http.MethodGet:
			t.Errorf("%s %s was sent", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		case strings.HasSuffix(r.URL.Path, "/user"):
			fmt.Fprint(w, `{"id":1,"username":"alex"}`)
		case strings.HasSuffix(r.URL.Path, "/views"):
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		default:
			handler(w, r)
		}
	})
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task",
		Arguments: map[string]any{"task_id": 7, "worker": "second-agent"}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Code   string `json:"code"`
		Error  string `json:"error"`
		HeldBy struct {
			Worker string `json:"worker"`
		} `json:"held_by"`
	}
	content := result.Content[0].(*mcp.TextContent).Text
	if err := json.Unmarshal([]byte(content), &got); err != nil || !result.IsError {
		t.Fatalf("got %s and %v", content, err)
	}
	return got.Code, got.HeldBy.Worker, got.Error
}

// Vikunja sorts comments by the second only, so its pages can repeat one comment and miss another.
func TestClaimReadsCommentsFromBothEnds(t *testing.T) {
	const total, claimed = 60, 60
	for name, one := range map[string]struct {
		newest             int // The id where the list from the newest end starts.
		code, worker, says string
	}{
		"the other end has the claim":        {60, "conflict", "demo-agent", "pass the claim_id"},
		"a comment is missing from both too": {59, "incomplete", "", "only 59 of the 60 comments"},
	} {
		t.Run(name, func(t *testing.T) {
			code, worker, said := tryClaim(t, func(w http.ResponseWriter, r *http.Request) {
				rows := func(from, step, count int) string {
					var all []string
					for id := from; len(all) < count; id += step {
						body := "<p>note</p>"
						if id == claimed {
							body = fmt.Sprintf(claimForm, "demo-agent")
						}
						all = append(all, fmt.Sprintf(`{"id":%d,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
							id, body, time.Now().UTC().Format(time.RFC3339)))
					}
					return strings.Join(all, ",")
				}
				query := r.URL.Query()
				page := cmp.Or(query.Get("page"), "1")
				var items string
				switch {
				case !strings.HasSuffix(r.URL.Path, "/comments"):
					fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":%d,"comments":[%s]}`, total, rows(1, 1, 50))
					return
				case query.Get("per_page") == "1":
					fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":1,"total":%d,"total_pages":%d}`, rows(1, 1, 1), total, total)
					return
				case query.Get("order_by") == "desc" && page == "1":
					items = rows(one.newest, -1, 50)
				case query.Get("order_by") == "desc":
					items = rows(10, -1, 10)
				case page == "1":
					items = rows(1, 1, 50)
				default:
					items = rows(50, 1, 10) // Has 50 again, and not 60.
				}
				fmt.Fprintf(w, `{"items":[%s],"page":%s,"per_page":50,"total":%d,"total_pages":2}`, items, page, total)
			})
			if code != one.code || worker != one.worker || !strings.Contains(said, one.says) {
				t.Errorf("got %q held by %q (%s), want %q held by %q (%s)", code, worker, said, one.code, one.worker, one.says)
			}
		})
	}
}

// Somebody else writes a comment while the list is read, so its total is one ahead of its rows once.
func TestClaimReadsAgainWhenACommentArrivesDuringTheRead(t *testing.T) {
	var lists atomic.Int64
	code, worker, said := tryClaim(t, func(w http.ResponseWriter, r *http.Request) {
		claimed := fmt.Sprintf(`{"id":1,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
			fmt.Sprintf(claimForm, "demo-agent"), time.Now().UTC().Format(time.RFC3339))
		if !strings.HasSuffix(r.URL.Path, "/comments") {
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1","comment_count":2,"comments":[]}`)
			return
		}
		total := 1
		if lists.Add(1) == 1 {
			total = 2
		}
		fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, claimed, total)
	})
	if code != "conflict" || worker != "demo-agent" {
		t.Errorf("got %q held by %q (%s)", code, worker, said)
	}
}

// Somebody can release a claim while its call is still assigning. The call then undoes what it did.
func TestClaimReleasedMidwayIsUndone(t *testing.T) {
	var mu sync.Mutex
	var written []string
	var assigned, removed bool
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/user"):
			fmt.Fprint(w, `{"id":1,"username":"alex"}`)
		case strings.HasSuffix(r.URL.Path, "/views"):
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments"):
			var sent struct {
				Comment string `json:"comment"`
			}
			if err := json.UnmarshalRead(r.Body, &sent); err != nil {
				t.Error(err)
			}
			written = append(written, sent.Comment)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":1}`)
		case r.Method == http.MethodPost:
			assigned = true
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"user_id":1}`)
		case r.Method == http.MethodDelete:
			removed = true
			w.WriteHeader(http.StatusNoContent)
		default:
			rows := []string{}
			for _, body := range written {
				rows = append(rows, body)
				if assigned { // Released while the account was being assigned.
					ref := body[strings.LastIndex(body, "Reference: ")+len("Reference: "):][:12]
					rows = append(rows, "<h3>Release</h3><p>This ends the claim with the reference "+ref+"</p>")
				}
			}
			for at, body := range rows {
				rows[at] = fmt.Sprintf(`{"id":%d,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
					at+1, body, time.Now().UTC().Format(time.RFC3339))
			}
			assignees := ""
			if assigned && !removed {
				assignees = `{"id":1,"username":"alex"}`
			}
			fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":%d,"comments":[%s],"assignees":[%s]}`,
				len(rows), strings.Join(rows, ","), assignees)
		}
	})
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_claim_task",
		Arguments: map[string]any{"task_id": 7, "worker": "demo-agent"}})
	if err != nil {
		t.Fatal(err)
	}
	said := result.Content[0].(*mcp.TextContent).Text
	mu.Lock()
	defer mu.Unlock()
	if !result.IsError || !strings.Contains(said, "does not hold any more: it was released") || !removed {
		t.Errorf("got %s, and removed=%t", said, removed)
	}
}
