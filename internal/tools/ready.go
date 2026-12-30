package tools

import (
	"context"
	"fmt"
	"net/url"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// ReadyOptions configures ListReady.
type ReadyOptions struct {
	Project  *args.Ref
	BugsOnly bool
}

// ReadyItem identifies one ready task or bug in list-tool order.
type ReadyItem struct {
	ID         int64  `json:"id"`
	Identifier string `json:"identifier"`
	Title      string `json:"title"`
	Priority   int    `json:"priority"`
	Lane       string `json:"lane,omitempty"`
}

// ReadyResult reports how many ready items were found and whether the scan was complete.
// When Complete is false, callers must not treat Count == 0 as proof that nothing is ready.
type ReadyResult struct {
	Count     int        `json:"count"`
	First     *ReadyItem `json:"first,omitempty"`
	Complete  bool       `json:"complete"`
	Truncated bool       `json:"truncated"`
	Scanned   int        `json:"scanned"`
	Total     *int       `json:"total,omitempty"`
	Note      string     `json:"note,omitempty"`
}

// ListReady scans open tasks or bugs using the exact same project resolution, query filters,
// lane lookup, and notReady predicate as vikunja_list_tasks and vikunja_list_bugs with
// ready_only=true. It makes only read requests.
//
// When setup or pagination fails, ListReady returns a partial ReadyResult with Complete=false,
// Truncated=true, and a non-empty Note alongside the error.
func ListReady(ctx context.Context, s *board.Session, opts ReadyOptions) (ReadyResult, error) {
	incomplete := func(err error) (ReadyResult, error) {
		return ReadyResult{Complete: false, Truncated: true, Note: err.Error()}, err
	}
	ref := given(opts.Project)
	pinned, err := s.Pinned(ctx)
	if err != nil {
		return incomplete(err)
	}

	var (
		project *vikunja.Project
		query   url.Values
		asked   string
	)
	if opts.BugsOnly {
		found, err := s.ProjectOrBoard(ctx, ref)
		if err != nil {
			return incomplete(err)
		}
		project = &found
		if query, err = withLabel(ctx, s, s.Policy.Labels.Bug, false); err != nil {
			return incomplete(err)
		}
		// Match runListBugs: a bug that also carries the epic label stays ready.
		asked = s.Policy.Labels.Epic
	} else {
		if project, err = resolveTaskProject(ctx, s, ref, pinned); err != nil {
			return incomplete(err)
		}
		query = url.Values{"sort_by": {listTasks.defaults.SortBy}, "filter": {"done = false"}}
	}

	route, kanban, err := readyScope(ctx, s, project, query, true)
	if err != nil {
		return incomplete(err)
	}

	var result ReadyResult
	total, changed, whole, err := vikunja.ReadEachOf(ctx, s.Call, route, query, func(one vikunja.Task) {
		result.Scanned++
		if one.Done {
			return
		}
		lane := laneOf(one, kanban.ID)
		if notReady(s, one, lane, asked, pinned) != nil {
			return
		}
		result.Count++
		if result.First == nil {
			result.First = &ReadyItem{
				ID:         one.ID,
				Identifier: one.Identifier,
				Title:      one.Title,
				Priority:   one.Priority,
				Lane:       lane,
			}
		}
	})
	if err != nil {
		result.Complete = false
		result.Truncated = true
		result.Note = fmt.Sprintf("incomplete read after %d items: %v", result.Scanned, err)
		return result, err
	}
	result.Total = &total
	result.Complete = whole && !changed
	result.Truncated = !result.Complete
	if !result.Complete {
		result.Note = incompleteNote(result.Scanned, total, changed, result.Count > 0)
	}
	return result, nil
}

func incompleteNote(scanned, total int, changed, hasReady bool) string {
	detail := fmt.Sprintf("read %d of %d items", scanned, total)
	if changed {
		detail += " (the list changed while reading)"
	} else if scanned >= vikunja.MaxRows && total > scanned {
		detail += fmt.Sprintf(" (stopped at the %d-item limit)", vikunja.MaxRows)
	}
	if hasReady {
		return detail + "; readiness is incomplete and more ready items may exist"
	}
	return detail + "; cannot confirm that nothing is ready"
}
