package tools_test

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// commented serves a task with these comments, oldest first, and counts the reads of comments.
func commented(t *testing.T, rows []commentRow, most int) (*mcp.ClientSession, *atomic.Int64) {
	t.Helper()
	var reads atomic.Int64
	return connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimPrefix(r.URL.Path, "/api/v2") != "/tasks/7/comments" {
			fmt.Fprint(w, `{"id":7,"identifier":"DEMO-7","title":"Long"}`)
			return
		}
		reads.Add(1)
		q := r.URL.Query()
		page, _ := strconv.Atoi(cmp.Or(q.Get("page"), "1"))
		size, _ := strconv.Atoi(cmp.Or(q.Get("per_page"), "50"))
		size = min(size, most)
		shown := slices.Clone(rows)
		if q.Get("order_by") == "desc" {
			slices.Reverse(shown)
		}
		start := min((page-1)*size, len(shown))
		end := min(start+size, len(shown))
		fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
			formatComments(shown[start:end]), page, size, len(shown), (len(shown)+size-1)/size)
	}), &reads
}

func TestNewestComments(t *testing.T) {
	const total = 120
	apart, together, spelled := make([]commentRow, total), make([]commentRow, total), make([]commentRow, total)
	spellings := []string{"2026-01-01T10:00:00Z", "2026-01-01T11:00:00+01:00", "2026-01-01T10:00:00.000Z"}
	start := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	for i := range total {
		// The ids run against the time, as they can after an import.
		apart[i] = commentRow{int64(total - i), start.Add(time.Duration(i) * time.Second).Format(time.RFC3339)}
		together[i] = commentRow{int64(i + 1), start.Format(time.RFC3339)}
		spelled[i] = commentRow{int64(i + 1), spellings[i%len(spellings)]}
	}
	for name, one := range map[string]struct {
		rows  []commentRow
		most  int
		count int
		want  []int64
		once  bool
	}{
		"one request is enough":           {apart, 50, 3, []int64{3, 2, 1}, true},
		"the largest number":              {apart, 50, 40, nil, true},
		"a server with short pages":       {apart, 5, 8, []int64{8, 7, 6, 5, 4, 3, 2, 1}, false},
		"all comments of the same second": {together, 50, 3, []int64{118, 119, 120}, false},
		"one second in several spellings": {spelled, 50, 3, []int64{118, 119, 120}, false},
		"fewer comments than asked for":   {apart[:2], 50, 3, []int64{120, 119}, true},
		"no comments":                     {nil, 50, 3, []int64{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			session, reads := commented(t, one.rows, one.most)
			reply, raw := callListComments(t, session, map[string]any{"task_id": 7, "newest": one.count})
			if one.want != nil && !slices.Equal(commentIDs(reply), one.want) {
				t.Errorf("ids = %v, want %v", commentIDs(reply), one.want)
			}
			if reply.Count != min(one.count, len(one.rows)) || reply.Total != len(one.rows) || reply.Truncated != (len(one.rows) > one.count) {
				t.Errorf("wrong counts: %s", raw)
			}
			if reply.Partial != nil || reply.Note != "" {
				t.Errorf("a complete answer is called partial: %s", raw)
			}
			if once := reads.Load() == 1; once != one.once {
				t.Errorf("%d reads of comments", reads.Load())
			}
		})
	}
}

func TestNewestCommentsSayWhenOneCanBeMissing(t *testing.T) {
	// More comments of one second than the server reads in full.
	rows := make([]commentRow, 2001)
	for i := range rows {
		rows[i] = commentRow{int64(i + 1), "2026-01-01T10:00:00Z"}
	}
	session, _ := commented(t, rows, 50)
	reply, raw := callListComments(t, session, map[string]any{"task_id": 7, "newest": 3})
	if reply.Partial == nil || !*reply.Partial || reply.Count != 3 || reply.Total != 2001 || !strings.Contains(reply.Note, "same second") {
		t.Fatalf("unexpected reply: %s", raw)
	}
}
