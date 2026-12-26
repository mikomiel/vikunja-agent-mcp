package vikunja_test

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// load counts the requests that a server got, and the most that it had at the same time.
type load struct {
	mu              sync.Mutex
	all, open, most int
}

func (l *load) count() (all, most int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.all, l.most
}

// counted serves a list with serve, and counts its requests. A request is open until serve returns or
// calls leave.
func counted(t *testing.T, serve func(w http.ResponseWriter, r *http.Request, page, size int, leave func())) (*vikunja.Call, *load) {
	got := &load{}
	return served(t, 20*time.Second, func(w http.ResponseWriter, r *http.Request) {
		got.mu.Lock()
		got.all, got.open = got.all+1, got.open+1
		got.most = max(got.most, got.open)
		got.mu.Unlock()
		leave := sync.OnceFunc(func() {
			got.mu.Lock()
			got.open--
			got.mu.Unlock()
		})
		defer leave()
		page, _ := strconv.Atoi(r.URL.Query().Get("page")) // The client checks the page that it gets.
		size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		serve(w, r, page, size, leave)
	}), got
}

// alone waits until a request is the only open one. A server can see late that a client ended a request.
func (l *load) alone() bool {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		l.mu.Lock()
		open := l.open
		l.mu.Unlock()
		if open == 1 {
			return true
		}
	}
	return false
}

func wantRows(t *testing.T, rows []vikunja.Label, count int) {
	t.Helper()
	if len(rows) != count {
		t.Fatalf("got %d rows, want %d", len(rows), count)
	}
	for i, row := range rows {
		if row.ID != int64(i+1) {
			t.Fatalf("row %d has the id %d", i, row.ID)
		}
	}
}

func TestPagesAreReadAhead(t *testing.T) {
	for _, one := range []struct {
		name                   string
		total, allows, padding int
		requests, mostAtOnce   int
	}{
		{"four at a time", 480, 50, 0, 10, 4},
		{"a server that allows fewer rows", 200, 20, 0, 10, 4},
		{"two pages of 2 MiB at a time", 480, 50, 2 << 20, 10, 2},
	} {
		t.Run(one.name, func(t *testing.T) {
			call, got := counted(t, func(w http.ResponseWriter, _ *http.Request, page, size int, _ func()) {
				time.Sleep(50 * time.Millisecond) // So that requests sent together are here together.
				body := listPage(page, min(size, one.allows), one.total)
				answer(w, 200, `{"padding":"`+strings.Repeat("x", one.padding)+`",`+body[1:])
			})
			rows, whole, err := vikunja.ReadMost[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil)
			if err != nil || !whole {
				t.Fatalf("whole=%t and %v", whole, err)
			}
			wantRows(t, rows, one.total)
			if all, most := got.count(); all != one.requests || most != one.mostAtOnce {
				t.Errorf("%d requests, %d at once", all, most)
			}
		})
	}
}

// Each page of a window waits and asks again on its own.
func TestPagesOverTheRateLimitAreAskedForAgain(t *testing.T) {
	var refused sync.Map
	call, got := counted(t, func(w http.ResponseWriter, _ *http.Request, page, size int, _ func()) {
		if _, again := refused.LoadOrStore(page, true); page > 1 && !again {
			answer(w, 429, "")
			return
		}
		answer(w, 200, listPage(page, size, 250))
	})
	rows, err := vikunja.ReadAll[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantRows(t, rows, 250)
	if all, _ := got.count(); all != 9 {
		t.Errorf("%d requests for 5 pages of which 4 were refused once", all)
	}
}

// Page 2 is slow and sees that the list grew. The pages after it were answered before that.
func TestAListThatGrowsIsReadToItsEnd(t *testing.T) {
	var grown atomic.Bool
	call, _ := counted(t, func(w http.ResponseWriter, _ *http.Request, page, size int, _ func()) {
		if page == 2 {
			time.Sleep(100 * time.Millisecond)
			grown.Store(true)
		}
		total := 200
		if grown.Load() {
			total = 230
		}
		answer(w, 200, listPage(page, size, total))
	})
	rows, whole, err := vikunja.ReadMost[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil)
	if err != nil || !whole {
		t.Fatalf("whole=%t and %v", whole, err)
	}
	wantRows(t, rows, 230)
}

// Page 2 is slow and sees that a row of page 3 is gone. Page 3 was answered before that.
func TestARowThatIsGoneDoesNotCompleteAList(t *testing.T) {
	var gone atomic.Bool
	call, _ := counted(t, func(w http.ResponseWriter, _ *http.Request, page, size int, _ func()) {
		if page == 2 {
			time.Sleep(100 * time.Millisecond)
			gone.Store(true)
		}
		total := 150
		if gone.Load() {
			total = 149
		}
		answer(w, 200, listPage(page, size, total))
	})
	rows, whole, err := vikunja.ReadMost[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil)
	if err != nil || whole { // Not whole, as when the pages are read one by one.
		t.Errorf("whole=%t and %v", whole, err)
	}
	wantRows(t, rows, 149)
}

// The pages after the end of a list that shrank were asked for before anyone knew. Once a page says
// how short the list is now, no page after that end is asked for.
func TestPagesAfterTheEndOfAShrunkListAreIgnored(t *testing.T) {
	call, _ := counted(t, func(w http.ResponseWriter, _ *http.Request, page, size int, _ func()) {
		switch {
		case page == 1:
			answer(w, 200, listPage(page, size, 500))
		case page <= 3:
			time.Sleep(20 * time.Millisecond)
			answer(w, 200, listPage(page, size, 120))
		default:
			if page > 5 { // The first pages ahead are 2 to 5.
				t.Errorf("page %d is asked for after the list shrank", page)
			}
			answer(w, 500, "")
		}
	})
	rows, whole, err := vikunja.ReadMost[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil)
	if err != nil || whole {
		t.Errorf("whole=%t and %v", whole, err)
	}
	wantRows(t, rows, 120)
}

func TestATooLargePageEndsTheRequestsAhead(t *testing.T) {
	var call *vikunja.Call
	var got *load
	call, got = counted(t, func(w http.ResponseWriter, r *http.Request, page, size int, leave func()) {
		switch {
		case size == 50 && page == 2:
			time.Sleep(100 * time.Millisecond) // Until the pages after it are asked for.
			// The client stops reading at the limit and can ask again before this handler returns.
			leave()
			answer(w, 200, strings.Repeat(" ", 5<<20+1))
			return
		case size == 50 && page > 2:
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Second): // Longer than alone waits.
			}
		case size == 10:
			time.Sleep(20 * time.Millisecond) // So that smaller pages sent together are here together.
			// Page 6 is the first smaller one. It is asked for alone, after 5 requests.
			if all, _ := got.count(); page == 6 && all != 6 {
				t.Errorf("%d requests while the first smaller page is read, want 6", all)
			}
			if page == 6 && !got.alone() {
				t.Error("the requests ahead did not end")
			}
		}
		answer(w, 200, listPage(page, size, 250))
	})
	rows, whole, err := vikunja.ReadMost[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil)
	if err != nil || !whole {
		t.Fatalf("whole=%t and %v", whole, err)
	}
	wantRows(t, rows, 250)
	if _, most := got.count(); most > 4 {
		t.Errorf("%d requests at once", most)
	}
}

type panics struct{ vikunja.Label }

func (*panics) UnmarshalJSON([]byte) error { panic("cannot read this row") }

// A panic ends the server when it happens in a goroutine that asks for a page.
func TestAPanicWhileAPageIsReadReachesTheCaller(t *testing.T) {
	call := rowsOf(t, 1, func(int) int { return 50 })
	defer func() {
		if recover() == nil {
			t.Error("the panic is gone")
		}
	}()
	_, _, _ = vikunja.ReadMost[panics](t.Context(), call, vikunja.ListLabels, nil)
}
