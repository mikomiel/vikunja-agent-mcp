package vikunja

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strconv"
)

const (
	// PerPage is the default page limit of Vikunja. A server may allow fewer rows.
	PerPage = 50
	// MaxRows and maxBytes are how much of one list a tool call reads. Full pages of the largest size that
	// can be read reach both. The last page may go a little beyond them.
	MaxRows  = 1000
	maxBytes = MaxRows / PerPage * maxBody
	// maxAhead is how many pages of one list are asked for at the same time.
	maxAhead = 4
)

// Row is a stored object with an id.
type Row interface{ RowID() int64 }

// Page is one page of a list, checked against the counts that came with it.
type Page[T Row] struct {
	Rows []T
	Meta
	bytes int
}

// Meta is what a list tool says about its page, so that a caller can see what is missing.
type Meta struct {
	Page       int  `json:"page"`
	PerPage    int  `json:"per_page"`
	Total      int  `json:"total"`
	TotalPages int  `json:"total_pages"`
	Truncated  bool `json:"truncated"`
}

// ReadPage reads one page of a list. A reply that does not add up is an error and not a short list.
func ReadPage[T Row](ctx context.Context, call *Call, route Route, query url.Values, page, perPage int) (Page[T], error) {
	content, err := getPage(ctx, call, route, query, page, perPage)
	if err != nil {
		return Page[T]{}, err
	}
	return checkPage[T](call.secrets, route, content, page, perPage)
}

func getPage(ctx context.Context, call *Call, route Route, query url.Values, page, perPage int) (content jsontext.Value, err error) {
	asked := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)}}
	maps.Copy(asked, query)
	err = call.Get(ctx, route, asked, &content)
	return content, err
}

func checkPage[T Row](hidden secrets, route Route, content jsontext.Value, page, perPage int) (Page[T], error) {
	var reply struct {
		Items      *[]T `json:"items"`
		Page       *int `json:"page"`
		PerPage    *int `json:"per_page"`
		Total      *int `json:"total"`
		TotalPages *int `json:"total_pages"`
	}
	if err := decode(hidden, route, content, &reply); err != nil {
		return Page[T]{}, err
	}
	wrong := func(reason string, args ...any) (Page[T], error) {
		return Page[T]{}, &Error{Kind: Incomplete, Message: fmt.Sprintf("cannot read the list %s: ", route) + fmt.Sprintf(reason, args...)}
	}
	if reply.Items == nil {
		return wrong("the reply holds no list of rows")
	}
	for name, count := range map[string]*int{
		"page": reply.Page, "per_page": reply.PerPage, "total": reply.Total, "total_pages": reply.TotalPages,
	} {
		if count == nil || *count < 0 {
			return wrong("the reply states no usable %s", name)
		}
	}
	// Vikunja adds pseudo projects (favorites, saved filters) to a page and does not count them.
	rows, seen := []T{}, map[int64]bool{}
	for _, row := range *reply.Items {
		id := row.RowID()
		if id < 0 {
			continue
		}
		if id == 0 || seen[id] {
			return wrong("the reply holds a row without an id of its own")
		}
		seen[id] = true
		rows = append(rows, row)
	}
	size, total := *reply.PerPage, *reply.Total
	if *reply.Page != page || size > perPage || size == 0 && total > 0 {
		return wrong("the reply is not the page that was asked for (page %d of %d rows)", page, perPage)
	}
	pages := 0
	if size > 0 {
		pages = (total + size - 1) / size
	}
	due := min(size, max(0, total-size*(page-1)))
	// An empty list may state no page or one.
	if len(rows) != due || max(*reply.TotalPages, 1) != max(pages, 1) {
		return wrong("%d rows do not match the total of %d", len(rows), total)
	}
	return Page[T]{Rows: rows, Meta: Meta{page, size, total, pages, page < pages}, bytes: len(content)}, nil
}

// ReadAll reads every row of a list, once each. Anything less is an error.
func ReadAll[T Row](ctx context.Context, call *Call, route Route, query url.Values) ([]T, error) {
	rows, whole, err := ReadMost[T](ctx, call, route, query)
	if err != nil {
		return nil, err
	}
	if !whole {
		return nil, &Error{Kind: Incomplete, Message: fmt.Sprintf(
			"only %d rows of the list %s were read: it has more than %d rows or %d MiB, or it changed meanwhile. Try again",
			len(rows), route, MaxRows, maxBytes>>20)}
	}
	return rows, nil
}

// ReadMost reads a list like ReadAll, but a list that is too long or that changes meanwhile is no
// error. It reports whether the rows are the whole list. With an error it returns the rows read before it.
func ReadMost[T Row](ctx context.Context, call *Call, route Route, query url.Values) (rows []T, whole bool, err error) {
	rows, _, _, whole, err = ReadMostOf[T](ctx, call, route, query, PerPage)
	return rows, whole, err
}

// ReadMostOf reads a list like ReadMost, requesting perPage rows per page instead of PerPage.
// Values outside 1..PerPage fall back to PerPage. It also returns the highest total count stated
// by any page of the pass, and whether any page stated a different total than the page before it.
func ReadMostOf[T Row](ctx context.Context, call *Call, route Route, query url.Values, perPage int) (rows []T, total int, changed, whole bool, err error) {
	rows = []T{}
	total, changed, whole, err = readEach(ctx, call, route, query, perPage, func(row T) { rows = append(rows, row) })
	return rows, total, changed, whole, err
}

// ReadEach reads a list like ReadMost and gives each row to use, which keeps only what it needs.
// A row can be long, because Vikunja puts a copy of every related task into it. So when a page is too
// large, the rest is read in smaller ones.
//
// The first page is read alone and tells how many rows there are. Then a window of next pages is asked
// for at once, and they are used in page order. When one states another number of rows than the page
// before it, the pages after it are asked for again, because they can be older: they can end too soon,
// or still have rows that are gone.
func ReadEach[T Row](ctx context.Context, call *Call, route Route, query url.Values, use func(T)) (whole bool, err error) {
	_, _, whole, err = readEach(ctx, call, route, query, PerPage, use)
	return whole, err
}

// ReadEachOf reads a list like ReadEach and also returns the highest total count stated by any page
// and whether any page stated a different total than the page before it.
func ReadEachOf[T Row](ctx context.Context, call *Call, route Route, query url.Values, use func(T)) (total int, changed, whole bool, err error) {
	return readEach(ctx, call, route, query, PerPage, use)
}

func readEach[T Row](ctx context.Context, call *Call, route Route, query url.Values, perPage int, use func(T)) (total int, changed, whole bool, err error) {
	if perPage <= 0 || perPage > PerPage {
		perPage = PerPage
	}
	seen := map[int64]bool{}
	size, bytes, most := perPage, 0, 1
	last, shrank := 0, false  // What the last page stated, and whether any page stated less than total.
	var ahead []<-chan answer // The window: the answers for this page and the next ones.
	window, drop := context.WithCancel(ctx)
	defer func() { drop() }() // Ends the requests whose answer nobody needs.
	// restart ends the requests of the window. The pages that come next are asked for again, with the size to.
	restart := func(to int) {
		drop()
		window, drop = context.WithCancel(ctx)
		size, ahead = to, nil
	}
	for start := 0; start < MaxRows && bytes < maxBytes; {
		number := start/size + 1
		for next := number + len(ahead); len(ahead) == 0 || len(ahead) < most && (next-1)*size < min(last, MaxRows); next++ {
			ahead = append(ahead, ask(window, call, route, query, next, size))
		}
		got := <-ahead[0]
		ahead = ahead[1:]
		if tooLarge(got.err) && size > 1 {
			restart(smaller(size, start))
			most = 1 // Nothing says yet how large a page of this size is.
			continue
		}
		if got.err != nil {
			return 0, false, false, got.err
		}
		page, err := checkPage[T](call.secrets, route, got.content, number, size)
		if err != nil {
			return 0, false, false, err
		}
		for _, row := range page.Rows {
			if !seen[row.RowID()] {
				seen[row.RowID()] = true
				use(row)
			}
		}
		if start > 0 && page.Total != last { // The list grew or shrank.
			changed = true
			restart(size)
		}
		if page.Total < total {
			shrank = true
		}
		total, last, bytes = max(total, page.Total), page.Total, bytes+page.bytes
		if !page.Truncated {
			break
		}
		if page.PerPage != size { // The server allows fewer rows than were asked for.
			restart(page.PerPage)
		}
		start += size
		// An estimate from the last page: the pages of a window together stay near the limit of one
		// page. The next ones can be larger, so at worst a call holds maxAhead times maxBody.
		most = min(maxAhead, max(1, maxBody/max(page.bytes, 1)))
	}
	return total, changed, !shrank && len(seen) >= total, nil
}

type answer struct {
	content jsontext.Value
	err     error
}

// ask sends for a page and does not wait. It only moves bytes: what reads them can panic, and in this
// goroutine that would end the server.
func ask(ctx context.Context, call *Call, route Route, query url.Values, page, perPage int) <-chan answer {
	got := make(chan answer, 1) // So that it also ends when nobody takes the answer.
	go func() {
		content, err := getPage(ctx, call, route, query, page, perPage)
		got <- answer{content, err}
	}()
	return got
}

func tooLarge(err error) bool {
	failed, ok := errors.AsType[*Error](err)
	return ok && failed.Kind == TooLarge
}

// smaller returns the next size of a page, of which a whole number of pages ends at start.
func smaller(size, start int) int {
	if size > 10 && start%10 == 0 {
		return 10
	}
	return 1
}
