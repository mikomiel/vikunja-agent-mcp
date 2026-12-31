package vikunja_test

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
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

func TestAnUnreadableRowDoesNotShowTheToken(t *testing.T) {
	call := served(t, 5*time.Second, func(w http.ResponseWriter, r *http.Request) {
		answer(w, 200, fmt.Sprintf(`{"items":[{"id":1,"related_tasks":{%q:5}}]}`, r.Header.Get("Authorization")))
	})
	_, err := vikunja.ReadPage[vikunja.Task](t.Context(), call, vikunja.ListTasks, nil, 1, 50)
	if err == nil || !strings.Contains(err.Error(), "/Bearer [token]") || strings.Contains(err.Error(), "secret-value") {
		t.Errorf("got %v", err)
	}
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

func TestReadMostOf(t *testing.T) {
	for _, tc := range []struct {
		name           string
		total, perPage int
		most           int
		wantSize       int
		wantRows       int
		wantWhole      bool
	}{
		{"custom 37", 104, 37, 50, 37, 104, true},
		{"custom 29", 104, 29, 50, 29, 104, true},
		{"zero clamped to PerPage", 60, 0, 50, vikunja.PerPage, 60, true},
		{"negative clamped to PerPage", 60, -5, 50, vikunja.PerPage, 60, true},
		{"above PerPage clamped", 60, 100, 50, vikunja.PerPage, 60, true},
		{"too large shrinks odd page size", 80, 37, 10, 37, 80, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tooLarge := strings.Repeat(" ", 5<<20+1)
			var mu sync.Mutex
			var firstSize int
			var sizes []int
			call := served(t, 20*time.Second, func(w http.ResponseWriter, r *http.Request) {
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
				mu.Lock()
				if firstSize == 0 {
					firstSize = size
				}
				sizes = append(sizes, size)
				mu.Unlock()
				if size > tc.most && (tc.perPage != 37 || page > 1) {
					answer(w, 200, tooLarge)
					return
				}
				answer(w, 200, listPage(page, size, tc.total))
			})
			rows, total, changed, whole, err := vikunja.ReadMostOf[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil, tc.perPage)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || total != tc.total || changed || whole != tc.wantWhole || len(rows) != tc.wantRows || firstSize != tc.wantSize {
				t.Fatalf("got len=%d total=%d changed=%t whole=%t firstSize=%d err=%v (sizes=%v)", len(rows), total, changed, whole, firstSize, err, sizes)
			}
			if tc.most < tc.wantSize && !slices.Contains(sizes, 1) {
				t.Fatalf("expected shrink to 1 for odd page size, got sizes=%v", sizes)
			}
		})
	}
	t.Run("shrink then grow reports changed and not whole", func(t *testing.T) {
		call := served(t, 20*time.Second, func(w http.ResponseWriter, r *http.Request) {
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
			switch page {
			case 1:
				answer(w, 200, listPage(page, size, 104))
			case 2:
				// Delete id 1 (total drops to 103, live ids shift so 51 is skipped).
				var rows []string
				for id := 52; id <= 101; id++ {
					rows = append(rows, fmt.Sprintf(`{"id":%d}`, id))
				}
				answer(w, 200, fmt.Sprintf(`{"items":[%s],"page":2,"per_page":%d,"total":103,"total_pages":3}`, strings.Join(rows, ","), size))
			default:
				// Insert id 105 (total returns to 104).
				var rows []string
				for id := 102; id <= 105; id++ {
					rows = append(rows, fmt.Sprintf(`{"id":%d}`, id))
				}
				answer(w, 200, fmt.Sprintf(`{"items":[%s],"page":3,"per_page":%d,"total":104,"total_pages":3}`, strings.Join(rows, ","), size))
			}
		})
		rows, total, changed, whole, err := vikunja.ReadMostOf[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil, vikunja.PerPage)
		if err != nil || total != 104 || !changed || whole || len(rows) != 104 {
			t.Fatalf("got len=%d total=%d changed=%t whole=%t err=%v", len(rows), total, changed, whole, err)
		}
	})
}
