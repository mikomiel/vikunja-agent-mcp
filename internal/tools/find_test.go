package tools_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

// Accounts can differ only in case. No call may then take one of them for the other.
func TestAUsernameIsTakenAsWritten(t *testing.T) {
	accounts := []string{"alex", "Alex", "sam", "Kim", "dana"}
	for _, one := range []struct {
		mode, name string
		assigned   []int // The ids of the accounts, which count from 1.
		writes     []string
		refused    string
	}{
		{"add", "alex", nil, []string{`POST /tasks/7/assignees {"user_id":1}`}, ""},
		{"add", "Alex", nil, []string{`POST /tasks/7/assignees {"user_id":2}`}, ""},
		{"add", "ALEX", nil, nil, `"ambiguous"`},
		{"add", "kim", nil, []string{`POST /tasks/7/assignees {"user_id":4}`}, ""},
		{"add", "Sam", nil, []string{`POST /tasks/7/assignees {"user_id":3}`}, ""},
		{"set", "ALEX", []int{1}, nil, `"ambiguous"`},
		{"add", "boss", nil, []string{`POST /tasks/7/assignees {"user_id":3}`}, ""}, // The display name of sam.
		{"remove", "alex", []int{1, 2}, []string{"DELETE /tasks/7/assignees/1 "}, ""},
		{"remove", "alex", []int{2}, nil, ""},
		{"remove", "ALEX", []int{2}, nil, `"ambiguous"`},
		{"remove", "kIM", []int{4}, []string{"DELETE /tasks/7/assignees/4 "}, ""},
		// The config file writes the username of the actor as `Dana`, which only `dana` can be.
		{"add", "Dana", nil, []string{`POST /tasks/7/assignees {"user_id":5}`}, ""},
		{"add", "chief", nil, []string{`POST /tasks/7/assignees {"user_id":5}`}, ""},
		{"remove", "Dana", []int{5}, []string{"DELETE /tasks/7/assignees/5 "}, ""},
	} {
		t.Run(one.mode+" "+one.name+fmt.Sprint(one.assigned), func(t *testing.T) {
			var lock sync.Mutex
			var writes []string
			account := func(id int) string { return fmt.Sprintf(`{"id":%d,"username":%q}`, id, accounts[id-1]) }
			table := map[string]config.Actor{
				"sam":   {Username: "sam", DisplayName: "boss", TokenEnv: "FIRST"},
				"chief": {Username: "Dana", TokenEnv: "FIRST"},
			}
			session := connected(t, table, func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/api/v2")
				switch {
				case r.Method != "GET":
					body, _ := io.ReadAll(r.Body)
					lock.Lock()
					defer lock.Unlock()
					writes = append(writes, r.Method+" "+path+" "+string(body))
					fmt.Fprint(w, `{}`)
				case path == "/projects/3/users/search":
					var rows []string
					for at, username := range accounts {
						if strings.Contains(strings.ToLower(username), strings.ToLower(r.URL.Query().Get("q"))) {
							rows = append(rows, account(at+1))
						}
					}
					fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, strings.Join(rows, ","), len(rows))
				default:
					var rows []string
					for _, id := range one.assigned {
						rows = append(rows, account(id))
					}
					fmt.Fprintf(w, `{"id":7,"project_id":3,"assignees":[%s]}`, strings.Join(rows, ","))
				}
			})
			arguments := map[string]any{"actor": "sam", "task_id": 7, "usernames": []string{one.name}, "mode": one.mode}
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_assign", Arguments: arguments})
			if err != nil {
				t.Fatal(err)
			}
			text := result.Content[0].(*mcp.TextContent).Text
			if result.IsError != (one.refused != "") || !strings.Contains(text, one.refused) {
				t.Errorf("got %s", text)
			}
			lock.Lock()
			defer lock.Unlock()
			if !slices.Equal(writes, one.writes) {
				t.Errorf("writes %q, want %q", writes, one.writes)
			}
		})
	}
}

// The search of Vikunja stands for a list of labels that is too long, and only an exact title counts.
func TestALabelOfALongList(t *testing.T) {
	var lock sync.Mutex
	var writes []string
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v2")
		switch {
		case r.Method != "GET":
			body, _ := io.ReadAll(r.Body)
			var sent map[string]any
			_ = json.Unmarshal(body, &sent)
			lock.Lock()
			defer lock.Unlock()
			writes = append(writes, fmt.Sprint(path, " ", sent["label_id"]))
			fmt.Fprint(w, `{}`)
		case path == "/labels" && r.URL.Query().Get("q") == "":
			number, _ := strconv.Atoi(r.URL.Query().Get("page"))
			var rows []string
			for id := 50*(number-1) + 1; id <= 50*number; id++ {
				rows = append(rows, fmt.Sprintf(`{"id":%d,"title":"other %d"}`, id, id))
			}
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":50,"total":1001,"total_pages":21}`, strings.Join(rows, ","), number)
		case path == "/labels": // Also labels that only contain the text.
			rows := `{"id":5000,"title":"docs old"}`
			if r.URL.Query().Get("q") == "docs" {
				rows += `,{"id":5001,"title":"docs"}`
			}
			fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, rows, strings.Count(rows, `"id"`))
		default:
			fmt.Fprint(w, `{"id":7,"project_id":3}`)
		}
	})
	call := func(title string) (string, bool) {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_manage_labels",
			Arguments: map[string]any{"action": "attach", "task_id": 7, "labels": []string{title}}})
		if err != nil {
			t.Fatal(err)
		}
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}
	if text, failed := call("docs"); failed {
		t.Errorf("got %s", text)
	}
	if text, failed := call("doc"); !failed || !strings.Contains(text, "too many labels") || !strings.Contains(text, "as it is stored") {
		t.Errorf("got %s", text)
	}
	for _, title := range []string{"2026", "docs,5"} { // Vikunja would search its label ids for these.
		if text, failed := call(title); !failed || !strings.Contains(text, "label id") || strings.Contains(text, "as it is stored") {
			t.Errorf("got %s", text)
		}
	}
	lock.Lock()
	defer lock.Unlock()
	if !slices.Equal(writes, []string{"/tasks/7/labels 5001"}) {
		t.Errorf("writes %q", writes)
	}
}
