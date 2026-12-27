package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

// The comments sharedSecond and the one after it of a thread have the same time.
const sharedSecond = 81

// thread answers for a task with the comments 1 to total. The task brings the oldest 50 of them, and
// the list the newest 50. The comment with the id handoffAt is a handoff.
func thread(total, handoffAt int, listStatus int) http.HandlerFunc {
	rows := func(from, to int) string {
		var all []string
		for id := from; id <= to; id++ {
			body := "<p>note</p>"
			if id == handoffAt {
				body = "<h3>Handoff</h3><h3>Next</h3><p>ship it</p>"
			}
			second := id
			if id == sharedSecond+1 {
				second = sharedSecond
			}
			all = append(all, fmt.Sprintf(`{"id":%d,"comment":%q,"created":"2026-01-01T10:%02d:%02dZ","author":{"id":1,"username":"alex"}}`,
				id, body, second/60, second%60))
		}
		return strings.Join(all, ",")
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/comments") {
			if listStatus != 0 {
				w.WriteHeader(listStatus)
				return
			}
			count := min(total, 50)
			fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":%d}`,
				rows(total-count+1, total), total, (total+49)/50)
			return
		}
		fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":%d,"comments":[%s]}`, total, rows(1, min(total, 50)))
	}
}

func commentsOf(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	result, err := connected(t, nil, handler).CallTool(t.Context(),
		&mcp.CallToolParams{Name: "vikunja_get_task", Arguments: map[string]any{"task_id": 7}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Comments map[string]any `json:"comments"`
	}
	content, err := json.Marshal(result.StructuredContent)
	if err == nil {
		err = json.Unmarshal(content, &got)
	}
	if err != nil || result.IsError {
		t.Fatalf("got %s and %v", content, err)
	}
	if one, ok := got.Comments["handoff"].(map[string]any); ok {
		got.Comments["handoff"] = one["id"]
	}
	short, err := json.Marshal(got.Comments, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return string(short)
}

func TestGetTaskFindsTheNewestHandoff(t *testing.T) {
	for name, one := range map[string]struct {
		total, handoffAt, listStatus int
		want                         string
	}{
		"no comment":                       {0, 0, 0, `{"total":0}`},
		"no handoff":                       {3, 0, 0, `{"total":3}`},
		"all came with the task":           {3, 2, http.StatusTeapot, `{"handoff":2,"newer":1,"total":3}`},
		"newer than the oldest ones":       {70, 65, 0, `{"handoff":65,"newer":5,"total":70}`},
		"both reads together have all":     {70, 3, 0, `{"handoff":3,"newer":67,"total":70}`},
		"a gap, and the handoff after it":  {130, 100, 0, `{"handoff":100,"newer":30,"partial":true,"total":130}`},
		"a gap, and the handoff before it": {130, 3, 0, `{"partial":true,"total":130}`},
		// A newer one of the same second can be missing from the page, so none of that second counts.
		"a gap, and a shared first second": {130, sharedSecond, 0, `{"partial":true,"total":130}`},
		"a gap, and the second after it":   {130, sharedSecond + 2, 0, `{"handoff":83,"newer":47,"partial":true,"total":130}`},
		"the newest ones cannot be read":   {70, 3, http.StatusTeapot, `{"partial":true,"total":70,"unread":"reading the comments failed: http_418"}`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := commentsOf(t, thread(one.total, one.handoffAt, one.listStatus)); got != one.want {
				t.Errorf("got %s, want %s", got, one.want)
			}
		})
	}
}

// A history that is too large to come with the task can still be read from its newest end.
func TestGetTaskReadsTheNewestWhenTheyDoNotComeWithTheTask(t *testing.T) {
	list := thread(60, 58, 0)
	got := commentsOf(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/comments"):
			list(w, r)
		case strings.Contains(r.URL.RawQuery, "comment"):
			w.WriteHeader(http.StatusInternalServerError)
		default:
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1"}`)
		}
	})
	if want := `{"handoff":58,"newer":2,"partial":true,"total":60}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// The task has to come also when its comments cannot.
func TestGetTaskWithoutItsComments(t *testing.T) {
	for name, one := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"no permission": {http.StatusUnauthorized, "",
			`{"partial":true,"unread":"the API token lacks the permission tasks_comments.read_all"}`},
		"forbidden": {http.StatusForbidden, "", `{"partial":true,"unread":"reading the comments failed: http_403"}`},
		"a proxy that gives up": {http.StatusGatewayTimeout, "",
			`{"partial":true,"unread":"reading the comments failed: http_504"}`},
		"unreadable": {http.StatusOK, `{"comments":5}`, `{"partial":true,"unread":"reading the comments failed: decode"}`},
		"no count":   {http.StatusOK, `{"id":7}`, `{"partial":true,"unread":"reading the comments failed: incomplete"}`},
	} {
		t.Run(name, func(t *testing.T) {
			got := commentsOf(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/token/test"):
					fmt.Fprint(w, `{"permissions":{"tasks":["read_one"]}}`)
				case strings.Contains(r.URL.RawQuery, "comment"):
					w.WriteHeader(one.status)
					fmt.Fprint(w, one.body)
				default:
					fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1"}`)
				}
			})
			if got != one.want {
				t.Errorf("got %s, want %s", got, one.want)
			}
		})
	}
}

func TestGetTaskCutsALongHandoff(t *testing.T) {
	session := connected(t, nil, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"id":7,"comment_count":1,"comments":[{"id":1,"comment":"<h2>Handoff</h2><p>%s</p>"}]}`,
			strings.Repeat("ä", 5000))
	})
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_get_task", Arguments: map[string]any{"task_id": 7}})
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(result.StructuredContent)
	// The heading "## Handoff" and the empty line after it are 12 of the 4000 runes.
	if err != nil || !strings.Contains(string(content), `"truncated":true`) ||
		strings.Count(string(content), "ä") != 4000-12 {
		t.Errorf("got %d runes of the text and %v", strings.Count(string(content), "ä"), err)
	}
}

func TestCommentWritesAHandoffWithTheNextStepFirst(t *testing.T) {
	var stored string
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			body, _ := io.ReadAll(r.Body)
			var sent struct {
				Comment string `json:"comment"`
			}
			if err := json.Unmarshal(body, &sent); err != nil {
				t.Error(err)
			}
			stored = sent.Comment
		}
		fmt.Fprint(w, `{"id":7}`)
	})
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_comment", Arguments: map[string]any{
		"task_id": 7, "kind": "handoff", "comment": "Wrote the *parser*", "next": "# Test it", "not_checked": " ", "where": "branch demo",
	}})
	if err != nil || result.IsError {
		t.Fatalf("got %v and %v", result, err)
	}
	want := "<h3>Handoff</h3><h3>Next</h3><h4>Test it</h4><h3>Where</h3><p>branch demo</p><h3>Done</h3><p>Wrote the <em>parser</em></p>"
	if stored != want {
		t.Errorf("stored %s, want %s", stored, want)
	}
}

func TestCommentRefusesHalfAHandoff(t *testing.T) {
	session := connected(t, nil, func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the call reached Vikunja: %s %s", r.Method, r.URL.Path)
	})
	for want, arguments := range map[string]map[string]any{
		"next must not be blank": {"kind": "handoff", "next": "#"},
		"unknown kind":           {"kind": "question"},
		"pass kind=handoff":      {"where": "branch demo"},
	} {
		arguments["task_id"], arguments["comment"] = 7, "Done"
		if text := refusal(t, session, "vikunja_comment", arguments); !strings.Contains(text, want) {
			t.Errorf("%q is missing in %s", want, text)
		}
	}
}

// Only a heading "Handoff" and nothing more in it starts a handoff, as the reader sees the comment.
func TestGetTaskRecognisesAHandoff(t *testing.T) {
	for comment, found := range map[string]bool{
		"<h3>Handoff</h3><p>x</p>":                                      true,
		"<p></p><p><br></p><h3>Handoff</h3>":                            true,
		"<h1> Handoff </h1>":                                            true,
		"<h3><strong>Handoff</strong></h3>":                             true,
		"<h3><em>Hand</em><u>off</u></h3>":                              true,
		`<h3><a href="https://example.com">Handoff</a></h3>`:            true,
		"<h3><strong>Handoff</strong> notes</h3>":                       false,
		"<h3>Handoff notes</h3>":                                        false,
		`<h3>Handoff <mention-user data-id="alex"></mention-user></h3>`: false,
		`<h3>Handoff <img src="a.png" alt="a"></h3>`:                    false,
		"<h3>Handoff<br></h3><p>x</p>":                                  true,
		"<h3></h3><h3>Handoff</h3>":                                     true,
		"<p><strong></strong></p><h3>Handoff</h3>":                      true,
		"<h3>Handoff<br>notes</h3>":                                     false,
		"<h3>Handoff<p>notes</p></h3>":                                  false,
		"<p><em>Note</em></p><h3>Handoff</h3>":                          false,
		`<h3><img src="a.png" alt="Handoff"></h3>`:                      false,
		`<h3>Handoff <img src="a.png" alt=""></h3>`:                     false,
		`<img src="a.png"/><h3>Handoff</h3>`:                            false,
		"<h3><script>Handoff</script></h3><p>x</p>":                     false,
		"<p>Handoff</p>":                                                false,
		"<p>### Handoff</p>":                                            false,
		"<p>Note</p><h3>Handoff</h3>":                                   false,
		"<blockquote><h3>Handoff</h3></blockquote>":                     false,
	} {
		got := commentsOf(t, func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"id":7,"comment_count":1,"comments":[{"id":1,"comment":%q}]}`, comment)
		})
		if strings.Contains(got, `"handoff"`) != found {
			t.Errorf("%s: got %s", comment, got)
		}
	}
}

// An imported comment has a new id and keeps its old time, so the time says which handoff is the newest.
func TestGetTaskTakesTheNewestHandoffByItsTime(t *testing.T) {
	got := commentsOf(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"id":7,"comment_count":3,"comments":[
			{"id":12,"comment":"<h3>Handoff</h3><p>old</p>","created":"2026-01-01T10:00:00Z"},
			{"id":10,"comment":"<h3>Handoff</h3><p>new</p>","created":"2026-03-01T10:00:00+01:00"},
			{"id":11,"comment":"<p>note</p>","created":"2026-02-01T10:00:00Z"}]}`)
	})
	if !strings.Contains(got, `"newer":0`) || !strings.Contains(got, `"handoff":10`) {
		t.Errorf("got %s", got)
	}
}

// The comments must not take the task with them when they are slow or break off.
func TestGetTaskReadsTheTaskWhenTheCommentsDoNotArrive(t *testing.T) {
	for name, expanded := range map[string]http.HandlerFunc{
		"slow": func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		},
		"broken off": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, "{")
		},
	} {
		t.Run(name, func(t *testing.T) {
			session := logged(t, nil, slog.DiscardHandler, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/comments"):
					fmt.Fprint(w, `{"items":[{"id":1,"comment":"<h3>Handoff</h3>"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
				case strings.Contains(r.URL.RawQuery, "comment"):
					expanded(w, r)
				default:
					fmt.Fprint(w, `{"id":7,"identifier":"DEMO-1"}`)
				}
			}, func(s *config.Settings) { s.Deadline = 2 * time.Second })
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_get_task", Arguments: map[string]any{"task_id": 7}})
			if err != nil || result.IsError {
				t.Fatalf("the task was not read: %v %v", err, result)
			}
			got, _ := json.Marshal(result.StructuredContent)
			for _, want := range []string{`"DEMO-1"`, `"handoff":{`} {
				if !strings.Contains(string(got), want) {
					t.Errorf("%s is missing in %s", want, got)
				}
			}
		})
	}
}
