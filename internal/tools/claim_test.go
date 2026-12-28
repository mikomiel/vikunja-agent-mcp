package tools_test

import (
	"cmp"
	json "encoding/json/v2"
	"fmt"
	"net/http"
	"strconv"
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
				perPage := cmp.Or(query.Get("per_page"), "50")
				var items string
				switch {
				case !strings.HasSuffix(r.URL.Path, "/comments"):
					fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":%d,"comments":[%s]}`, total, rows(1, 1, 50))
					return
				case perPage == "1":
					fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":1,"total":%d,"total_pages":%d}`, rows(1, 1, 1), total, total)
					return
				case perPage != "50":
					size, _ := strconv.Atoi(perPage)
					at, _ := strconv.Atoi(page)
					start := (at-1)*size + 1
					end := min(at*size, total)
					var picked []int
					for id := start; id <= end; id++ {
						if one.newest < total && id == claimed {
							picked = append(picked, 1) // Still repeats 1 (never on the last page) instead of 60.
						} else {
							picked = append(picked, id)
						}
					}
					var all []string
					for _, id := range picked {
						body := "<p>note</p>"
						if id == claimed {
							body = fmt.Sprintf(claimForm, "demo-agent")
						}
						all = append(all, fmt.Sprintf(`{"id":%d,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`,
							id, body, time.Now().UTC().Format(time.RFC3339)))
					}
					fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
						strings.Join(all, ","), at, size, total, (total+size-1)/size)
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

// TestAllCommentsRecoversUnstableTies covers staggered page recovery under PostgreSQL-style tie
// shuffling, the 2*MaxRows fast-fail, concurrent deletion retry, and fail-closed incomplete reads.
func TestAllCommentsRecoversUnstableTies(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339)
	format := func(ids []int, claimed int) string {
		all := make([]string, len(ids))
		for i, id := range ids {
			body := "<p>note</p>"
			if id == claimed {
				body = fmt.Sprintf(claimForm, "demo-agent")
			}
			all[i] = fmt.Sprintf(`{"id":%d,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`, id, body, now)
		}
		return strings.Join(all, ",")
	}
	t.Run("staggered page sizes recover rows dropped at 50", func(t *testing.T) {
		const total = 104
		var sawStaggered atomic.Bool
		code, worker, said := tryClaim(t, func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/comments") {
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":%d,"comments":[]}`, total)
				return
			}
			q := r.URL.Query()
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			desc := q.Get("order_by") == "desc"
			if size == 1 {
				fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":1,"total":%d,"total_pages":%d}`, format([]int{1}, 1), total, total)
				return
			}
			if size != 50 {
				sawStaggered.Store(true)
			}
			ids := make([]int, total)
			for i := range ids {
				if desc {
					ids[i] = total - i
				} else {
					ids[i] = i + 1
				}
			}
			if size == 50 {
				// Simulate PG top-N heapsort vs quicksort dropping 51 and 52 from both ASC and DESC 50.
				filtered := ids[:0]
				for _, id := range ids {
					if id == 51 || id == 52 {
						continue
					}
					filtered = append(filtered, id)
				}
				if desc {
					ids = append(filtered, 104, 103)
				} else {
					ids = append(filtered, 1, 2)
				}
			}
			start := (page - 1) * size
			end := min(start+size, total)
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				format(ids[start:end], 51), page, size, total, (total+size-1)/size)
		})
		if !sawStaggered.Load() || code != "conflict" || worker != "demo-agent" {
			t.Fatalf("sawStaggered=%t code=%q worker=%q said=%q", sawStaggered.Load(), code, worker, said)
		}
	})
	t.Run("total above 2*MaxRows fast-fails without desc", func(t *testing.T) {
		const total = 2001
		var sawDesc atomic.Bool
		var countCalls atomic.Int64
		code, _, said := tryClaim(t, func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/comments") {
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":%d,"comments":[]}`, total)
				return
			}
			q := r.URL.Query()
			if q.Get("order_by") == "desc" {
				sawDesc.Store(true)
			}
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			if size == 1 {
				countCalls.Add(1)
			}
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			start := (page - 1) * size
			end := min(start+size, total)
			ids := make([]int, 0, end-start)
			for id := start + 1; id <= end; id++ {
				ids = append(ids, id)
			}
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				format(ids, 0), page, size, total, (total+size-1)/size)
		})
		if sawDesc.Load() || countCalls.Load() != 0 || code != "incomplete" || !strings.Contains(said, "2001") {
			t.Fatalf("sawDesc=%t countCalls=%d code=%q said=%q", sawDesc.Load(), countCalls.Load(), code, said)
		}
	})
	formatClaim := func(ids []int, deletedID, liveID int) string {
		all := make([]string, len(ids))
		for i, id := range ids {
			body := "<p>note</p>"
			switch id {
			case deletedID:
				body = fmt.Sprintf(claimForm, "deleted-agent")
			case liveID:
				body = fmt.Sprintf(claimForm, "live-agent")
			}
			all[i] = fmt.Sprintf(`{"id":%d,"comment":%q,"created":%q,"author":{"id":1,"username":"alex"}}`, id, body, now)
		}
		return strings.Join(all, ",")
	}
	t.Run("concurrent deletion triggers retry to live set", func(t *testing.T) {
		var countCalls, ascFirstCalls atomic.Int64
		code, worker, said := tryClaim(t, func(w http.ResponseWriter, r *http.Request) {
			deleted := countCalls.Load() >= 1
			total := 104
			if deleted {
				total = 103
			}
			if !strings.HasSuffix(r.URL.Path, "/comments") {
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":%d,"comments":[]}`, total)
				return
			}
			q := r.URL.Query()
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			desc := q.Get("order_by") == "desc"
			if size == 50 && !desc && page == 1 {
				ascFirstCalls.Add(1)
			}
			if size == 1 {
				if countCalls.Add(1) == 1 {
					total = 103 // Deleted between start and end of attempt 1.
				}
				fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":1,"total":%d,"total_pages":%d}`, formatClaim([]int{1}, 55, 60), total, total)
				return
			}
			ids := make([]int, 0, total)
			for id := 1; id <= 104; id++ {
				if deleted && id == 55 {
					continue
				}
				ids = append(ids, id)
			}
			if !deleted && size == 50 && !desc {
				// Drop 104 on Attempt 1 ASC 50 so fromBothEnds runs, sees 104 != 103 at after, and retries cleanly.
				ids[len(ids)-1] = 1
			}
			if desc {
				for i, j := 0, len(ids)-1; i < j; i, j = i+1, j-1 {
					ids[i], ids[j] = ids[j], ids[i]
				}
			}
			start := (page - 1) * size
			end := min(start+size, len(ids))
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				formatClaim(ids[start:end], 55, 60), page, size, len(ids), (len(ids)+size-1)/size)
		})
		if countCalls.Load() != 1 || ascFirstCalls.Load() != 2 || code != "conflict" || worker != "live-agent" {
			t.Fatalf("countCalls=%d ascFirstCalls=%d code=%q worker=%q said=%q", countCalls.Load(), ascFirstCalls.Load(), code, worker, said)
		}
	})
	t.Run("concurrent deletion offsetting missing id triggers retry", func(t *testing.T) {
		var sawStaggered atomic.Bool
		var countCalls, ascFirstCalls atomic.Int64
		code, worker, said := tryClaim(t, func(w http.ResponseWriter, r *http.Request) {
			deleted := countCalls.Load() >= 1
			total := 104
			if deleted {
				total = 103
			}
			if !strings.HasSuffix(r.URL.Path, "/comments") {
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":%d,"comments":[]}`, total)
				return
			}
			q := r.URL.Query()
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			desc := q.Get("order_by") == "desc"
			if size == 50 && !desc && page == 1 {
				ascFirstCalls.Add(1)
			}
			if size == 1 {
				if countCalls.Add(1) == 1 {
					total = 103 // Deleting 55 makes after.Total match len(seen)==103 while 60 is missing.
				}
				fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":1,"total":%d,"total_pages":%d}`, formatClaim([]int{1}, 55, 60), total, total)
				return
			}
			if size != 50 {
				sawStaggered.Store(true)
			}
			ids := make([]int, 0, total)
			for id := 1; id <= 104; id++ {
				if deleted && id == 55 {
					continue
				}
				if !deleted && id == 60 {
					ids = append(ids, 1) // Drop live claim 60 on every page size during attempt 1.
					continue
				}
				ids = append(ids, id)
			}
			if desc {
				for i, j := 0, len(ids)-1; i < j; i, j = i+1, j-1 {
					ids[i], ids[j] = ids[j], ids[i]
				}
			}
			start := (page - 1) * size
			end := min(start+size, len(ids))
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				formatClaim(ids[start:end], 55, 60), page, size, len(ids), (len(ids)+size-1)/size)
		})
		if !sawStaggered.Load() || countCalls.Load() != 1 || ascFirstCalls.Load() != 2 || code != "conflict" || worker != "live-agent" {
			t.Fatalf("sawStaggered=%t countCalls=%d ascFirstCalls=%d code=%q worker=%q said=%q",
				sawStaggered.Load(), countCalls.Load(), ascFirstCalls.Load(), code, worker, said)
		}
	})
	t.Run("equal-count delete and insert churn triggers retry", func(t *testing.T) {
		var countCalls, ascFirstCalls atomic.Int64
		code, worker, said := tryClaim(t, func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/comments") {
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":104,"comments":[]}`)
				return
			}
			q := r.URL.Query()
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			desc := q.Get("order_by") == "desc"
			if size == 50 && !desc && page == 1 {
				ascFirstCalls.Add(1)
			}
			if size == 1 {
				countCalls.Add(1)
				fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":1,"total":104,"total_pages":104}`, formatClaim([]int{1}, 55, 105))
				return
			}
			secondPass := countCalls.Load() >= 1
			var ids []int
			if !secondPass && !desc && size == 50 {
				// Attempt 1 ASC 50 serves 1..104 with 104 replaced by 1 so whole=false, total=104.
				for id := 1; id <= 104; id++ {
					if id == 104 {
						ids = append(ids, 1)
					} else {
						ids = append(ids, id)
					}
				}
			} else {
				// Attempt 1 DESC 50 (and all of Attempt 2) serve 1..105 minus 55 (still total=104).
				for id := 1; id <= 105; id++ {
					if id == 55 {
						continue
					}
					ids = append(ids, id)
				}
				if desc {
					for i, j := 0, len(ids)-1; i < j; i, j = i+1, j-1 {
						ids[i], ids[j] = ids[j], ids[i]
					}
				}
			}
			start := (page - 1) * size
			end := min(start+size, len(ids))
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				formatClaim(ids[start:end], 55, 105), page, size, len(ids), (len(ids)+size-1)/size)
		})
		if countCalls.Load() != 1 || ascFirstCalls.Load() != 2 || code != "conflict" || worker != "live-agent" {
			t.Fatalf("countCalls=%d ascFirstCalls=%d code=%q worker=%q said=%q", countCalls.Load(), ascFirstCalls.Load(), code, worker, said)
		}
	})
	t.Run("intra-pass shrink then grow triggers retry to live set", func(t *testing.T) {
		var ascFirstCalls atomic.Int64
		code, worker, said := tryClaim(t, func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/comments") {
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":104,"comments":[]}`)
				return
			}
			q := r.URL.Query()
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			desc := q.Get("order_by") == "desc"
			attempt := ascFirstCalls.Load()
			if size == 50 && !desc && page == 1 {
				attempt = ascFirstCalls.Add(1)
			}
			if attempt == 1 && !desc && size == 50 {
				// Page 1 sees 1..50 (total=104); delete 1 before page 2 (total=103, live 51 skipped);
				// insert 105 before page 3 (total=104).
				var ids []int
				total := 104
				switch page {
				case 1:
					for id := 1; id <= 50; id++ {
						ids = append(ids, id)
					}
				case 2:
					total = 103
					for id := 52; id <= 101; id++ {
						ids = append(ids, id)
					}
				default:
					for id := 102; id <= 105; id++ {
						ids = append(ids, id)
					}
				}
				fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
					formatClaim(ids, 1, 51), page, size, total, (total+size-1)/size)
				return
			}
			// Attempt 2 serves the live set {2..105} (104 rows, containing live claim 51).
			ids := make([]int, 0, 104)
			for id := 2; id <= 105; id++ {
				ids = append(ids, id)
			}
			if desc {
				for i, j := 0, len(ids)-1; i < j; i, j = i+1, j-1 {
					ids[i], ids[j] = ids[j], ids[i]
				}
			}
			start := (page - 1) * size
			end := min(start+size, len(ids))
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				formatClaim(ids[start:end], 1, 51), page, size, len(ids), (len(ids)+size-1)/size)
		})
		if ascFirstCalls.Load() != 2 || code != "conflict" || worker != "live-agent" {
			t.Fatalf("ascFirstCalls=%d code=%q worker=%q said=%q", ascFirstCalls.Load(), code, worker, said)
		}
	})
	t.Run("permanently missing rows still fail closed without extra retries", func(t *testing.T) {
		const total = 104
		var countCalls, ascFirstCalls atomic.Int64
		code, _, said := tryClaim(t, func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/comments") {
				fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","comment_count":%d,"comments":[]}`, total)
				return
			}
			q := r.URL.Query()
			size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
			page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
			desc := q.Get("order_by") == "desc"
			if size == 50 && !desc && page == 1 {
				ascFirstCalls.Add(1)
			}
			if size == 1 {
				countCalls.Add(1)
				fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":1,"total":%d,"total_pages":%d}`, format([]int{1}, 0), total, total)
				return
			}
			ids := make([]int, 0, total)
			for id := 1; id <= total; id++ {
				if id == 51 || id == 52 {
					continue
				}
				ids = append(ids, id)
			}
			if desc {
				for i, j := 0, len(ids)-1; i < j; i, j = i+1, j-1 {
					ids[i], ids[j] = ids[j], ids[i]
				}
			}
			// Always omit 51 and 52 across every page size without duplicating within a single page.
			ids = append(ids, ids[0], ids[1])
			start := (page - 1) * size
			end := min(start+size, total)
			fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
				format(ids[start:end], 0), page, size, total, (total+size-1)/size)
		})
		if countCalls.Load() != 1 || ascFirstCalls.Load() != 1 || code != "incomplete" || !strings.Contains(said, "only 102 of the 104 comments") {
			t.Fatalf("countCalls=%d ascFirstCalls=%d code=%q said=%q", countCalls.Load(), ascFirstCalls.Load(), code, said)
		}
	})
}
