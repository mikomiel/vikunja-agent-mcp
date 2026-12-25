package vikunja_test

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// rowsOf serves a list with this many rows, where a page of more than most rows is too large to read.
func rowsOf(t *testing.T, total int, most func(page int) int) *vikunja.Call {
	tooLarge := strings.Repeat(" ", 5<<20+1)
	return served(t, 20*time.Second, func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page")) // The client checks the page that it gets.
		size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		if size > most(page) {
			answer(w, 200, tooLarge)
			return
		}
		answer(w, 200, listPage(page, size, total))
	})
}

// listPage is one page of a list with the ids 1 to total.
func listPage(page, size, total int) string {
	var rows []string
	for id := size*(page-1) + 1; id <= min(size*page, total); id++ {
		rows = append(rows, fmt.Sprintf(`{"id":%d}`, id))
	}
	return fmt.Sprintf(`{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
		strings.Join(rows, ","), page, size, total, (total+size-1)/size)
}

// A row holds a copy of every related task, so a page can be too large although each row can be read.
func TestSmallerPagesWhenOneIsTooLarge(t *testing.T) {
	always := func(most int) func(int) int { return func(int) int { return most } }
	for _, one := range []struct {
		name        string
		total       int
		most        func(page int) int
		rows        int
		whole, fail bool
	}{
		{"a page of 50", 120, always(50), 120, true, false},
		{"a page of 10", 120, always(10), 120, true, false},
		{"one row at a time", 120, always(1), 120, true, false},
		{"only a later page is too large", 120, func(page int) int { return 50 - 40*min(1, max(0, page-1)) }, 120, true, false},
		{"the limit is one of rows", 1001, always(10), 1000, false, false},
		{"one row is too large", 120, always(0), 0, false, true},
	} {
		t.Run(one.name, func(t *testing.T) {
			call := rowsOf(t, one.total, one.most)
			rows, whole, err := vikunja.ReadMost[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil)
			if len(rows) != one.rows || whole != one.whole || (err != nil) != one.fail {
				t.Errorf("got %d rows, whole=%t and %v", len(rows), whole, err)
			}
			for i, row := range rows {
				if row.ID != int64(i+1) {
					t.Fatalf("row %d has the id %d", i, row.ID)
				}
			}
			if _, err := vikunja.ReadAll[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil); (err == nil) != one.whole {
				t.Errorf("reading all of it gives %v", err)
			}
		})
	}
}
