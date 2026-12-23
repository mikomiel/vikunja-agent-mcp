package vikunja

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"strconv"
)

const (
	// PerPage is the default page limit of Vikunja. A server may allow fewer rows.
	PerPage = 50
	// maxPages is how much of one list a tool call reads.
	maxPages = 20
)

// Row is a stored object with an id.
type Row interface{ RowID() int64 }

// Page is one page of a list, checked against the counts that came with it.
type Page[T Row] struct {
	Rows []T
	Meta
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
	asked := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)}}
	maps.Copy(asked, query)
	var reply struct {
		Items      *[]T `json:"items"`
		Page       *int `json:"page"`
		PerPage    *int `json:"per_page"`
		Total      *int `json:"total"`
		TotalPages *int `json:"total_pages"`
	}
	if err := call.Get(ctx, route, asked, &reply); err != nil {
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
	return Page[T]{Rows: rows, Meta: Meta{page, size, total, pages, page < pages}}, nil
}

// ReadAll reads every row of a list, once each. Anything less is an error.
func ReadAll[T Row](ctx context.Context, call *Call, route Route, query url.Values) ([]T, error) {
	rows, whole, err := ReadMost[T](ctx, call, route, query)
	if err != nil {
		return nil, err
	}
	if !whole {
		return nil, &Error{Kind: Incomplete, Message: fmt.Sprintf(
			"only %d rows of the list %s were read: it has more than %d pages, or it changed meanwhile. Try again", len(rows), route, maxPages)}
	}
	return rows, nil
}

// ReadMost reads a list like ReadAll, but a list that is too long or that changes meanwhile is no
// error. It reports whether the rows are the whole list. With an error it returns the rows read before it.
func ReadMost[T Row](ctx context.Context, call *Call, route Route, query url.Values) (rows []T, whole bool, err error) {
	rows, seen := []T{}, map[int64]bool{}
	size, total := PerPage, 0
	for number := 1; number <= maxPages; number++ {
		page, err := ReadPage[T](ctx, call, route, query, number, size)
		if err != nil {
			return rows, false, err
		}
		for _, row := range page.Rows {
			if !seen[row.RowID()] {
				seen[row.RowID()] = true
				rows = append(rows, row)
			}
		}
		total = max(total, page.Total)
		if !page.Truncated {
			break
		}
		size = page.PerPage
	}
	return rows, len(rows) >= total, nil
}
