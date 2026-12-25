package tools

import (
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/search"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const (
	maxCandidates = 10
	maxHints      = 3 // In the answer to a filed bug, where nobody asked for them.
	maxNeighbours = 3 // For each bug, so that many reports of one kind do not fill the list of pairs.
	maxPairs      = 60
	maxText       = 10_000 // Bytes of a description that are searched.
	// checkTime is how long the filing of a bug waits for the search, or a quarter of what the call has left.
	checkTime = 2 * time.Second
)

type findDuplicatesArgs struct {
	Title    *string   `json:"title"`
	Project  *args.Ref `json:"project"`
	Offset   args.Int  `json:"offset"`
	MaxPairs args.Int  `json:"max_pairs"`
	Label    *string   `json:"label"`
	// Callers use these names for the title too.
	Summary *string `json:"summary" arg:"hidden"`
	Query   *string `json:"query" arg:"hidden"`
	Text    *string `json:"text" arg:"hidden"`
}

// duplicates is the answer for one title. The status is ok, no_candidates or unavailable.
type duplicates struct {
	Status     string      `json:"status"`
	Candidates []candidate `json:"candidates,omitzero"`
	Partial    bool        `json:"duplicates_partial"`
}

type findDuplicatesResult struct {
	duplicates
	Pairs      []pair `json:"pairs,omitzero"`
	TotalPairs *int   `json:"total_pairs,omitempty"`
	NextOffset int    `json:"next_offset,omitzero"`
}

type candidate struct {
	taskRef
	Lane  string  `json:"lane,omitempty"`
	Score float64 `json:"score"`
}

type pair struct {
	A     taskRef `json:"a"`
	B     taskRef `json:"b"`
	Score float64 `json:"score"`
}

var findDuplicates = tool[findDuplicatesArgs, findDuplicatesResult]{
	name: "vikunja_find_duplicates",
	description: `Find open bugs that may be the same as yours. Pass title before you file a bug: the answer is up to 10 open bugs that share words with it in their title or description, the closest first.

Without title, it lists the pairs of bugs on the board that are most alike, max_pairs (1 to 60) at a time; next_offset is there while there are more. label looks at the tasks with another label.

These are leads and no verdict: read a bug before you call it a duplicate. Even the first one can be unrelated. score only serves to compare the entries of one answer. duplicates_partial says that not all bugs were read.`,
	readOnly: true,
	defaults: findDuplicatesArgs{MaxPairs: 30},
	run:      runFindDuplicates,
}

func runFindDuplicates(ctx context.Context, s *board.Session, in findDuplicatesArgs) (findDuplicatesResult, error) {
	var none findDuplicatesResult
	title, err := in.title()
	if err != nil {
		return none, err
	}
	if in.Offset < 0 || in.MaxPairs < 1 || in.MaxPairs > maxPairs {
		return none, fmt.Errorf("offset must not be negative, and max_pairs goes from 1 to %d", maxPairs)
	}
	project, err := s.ProjectOrBoard(ctx, given(in.Project))
	if err != nil {
		return none, err
	}
	bugs, whole, err := openBugs(ctx, s, project.ID, strings.TrimSpace(text(in.Label)))
	if err != nil {
		return none, err
	}
	if title != "" {
		return findDuplicatesResult{duplicates: similarTo(title, bugs, whole, maxCandidates)}, nil
	}
	pairs := similarPairs(bugs)
	total, start := len(pairs), min(int(in.Offset), len(pairs))
	end := min(start+int(in.MaxPairs), total)
	result := findDuplicatesResult{Status: "ok", Partial: !whole, Pairs: pairs[start:end], TotalPairs: &total}
	if total == 0 {
		result.Status = "no_candidates"
	}
	if end < total {
		result.NextOffset = end
	}
	return result, nil
}

func (in findDuplicatesArgs) title() (string, error) {
	title := ""
	for _, given := range []*string{in.Title, in.Summary, in.Query, in.Text} {
		switch {
		case given == nil:
		case strings.TrimSpace(*given) == "":
			return "", errors.New("title must not be blank; leave it out for the pairs of the whole board")
		case title != "":
			return "", errors.New("pass only title: summary, query and text are other names for it")
		default:
			title = *given
		}
	}
	return title, nil
}

// openBug is all that is kept of a task here, so that a long board does not fill the memory.
type openBug struct {
	ID          int64            `json:"id"`
	Identifier  string           `json:"identifier"`
	Title       string           `json:"title"`
	Description plainText        `json:"description"`
	Buckets     []vikunja.Bucket `json:"buckets"`
	lane        string
}

func (b openBug) RowID() int64 { return b.ID }

func (b openBug) ref() taskRef { return taskRef{ID: b.ID, Identifier: b.Identifier, Title: b.Title} }

// plainText is the start of a description without its markup.
type plainText string

// insideWords are the elements that can stand in the middle of a word. All others end it.
var insideWords = map[string]bool{
	"a": true, "b": true, "code": true, "del": true, "em": true, "i": true, "ins": true, "mark": true,
	"s": true, "span": true, "strike": true, "strong": true, "sub": true, "sup": true, "u": true,
}

func (p *plainText) UnmarshalJSON(raw []byte) error {
	var document string
	if err := json.Unmarshal(raw, &document); err != nil {
		return err
	}
	var text strings.Builder
	for reader := html.NewTokenizer(strings.NewReader(document)); text.Len() < maxText; {
		kind := reader.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind == html.TextToken {
			text.Write(reader.Text())
		} else if name, _ := reader.TagName(); len(name) > 0 && !insideWords[string(name)] {
			text.WriteByte(' ')
		}
	}
	*p = plainText(strings.Clone(text.String()[:min(text.Len(), maxText)]))
	return nil
}

// openBugs also reports whether these are all. What was read before a failure is still an answer.
// Without a label it reads those of the policy. A board where that label does not exist has no bugs yet.
func openBugs(ctx context.Context, s *board.Session, projectID int64, label string) ([]openBug, bool, error) {
	query, err := withLabel(ctx, s, cmp.Or(label, s.Policy.Labels.Bug), false)
	if missing, ok := errors.AsType[*board.Error](err); ok && missing.Code() == board.NotFound && label == "" {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	query.Set("expand", "buckets")
	query.Set("sort_by", "id") // The newest first: when the read is cut short, those are the likely ones.
	rows, whole, err := vikunja.ReadMost[openBug](ctx, s.Call, vikunja.ListTasksIn.With(projectID), query)
	if err != nil && len(rows) == 0 {
		return nil, false, err
	}
	// Without its lane a bug is still a lead.
	if kanban, err := s.Kanban(ctx, projectID); err == nil {
		for i, one := range rows {
			rows[i].lane = laneOf(vikunja.Task{Buckets: one.Buckets}, kanban.ID)
		}
	}
	return rows, whole, nil
}

// possibleDuplicates looks for the bug that is about to be filed. It never fails: the report counts
// more than the hint.
func possibleDuplicates(ctx context.Context, s *board.Session, projectID int64, title string) duplicates {
	own := *s // A search that is left behind must not write into the session that the call still uses.
	return inTime(ctx, s.Log, func(ctx context.Context) duplicates {
		bugs, whole, err := openBugs(ctx, &own, projectID, "")
		if err != nil || ctx.Err() != nil {
			return duplicates{Status: "unavailable", Partial: true}
		}
		return similarTo(title, bugs, whole, maxHints)
	})
}

// inTime does not wait longer than the limit, whatever the search is doing then: a request, reading a
// page or ranking. A search that is left behind ends with that step. It must change nothing that the
// call still uses.
func inTime(ctx context.Context, log *slog.Logger, find func(context.Context) duplicates) duplicates {
	ctx, stop := aQuarter(ctx)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, checkTime)
	defer cancel()
	unavailable := duplicates{Status: "unavailable", Partial: true}
	found := make(chan duplicates, 1)
	go func() {
		// The recover of call does not reach this goroutine, and a panic here would end the server.
		defer func() {
			if cause := recover(); cause != nil {
				log.Error("tool failed", "cause", cause, "stack", string(debug.Stack()))
				found <- unavailable
			}
		}()
		found <- find(ctx)
	}()
	select {
	case result := <-found:
		return result
	case <-ctx.Done():
		return unavailable
	}
}

func similarTo(title string, bugs []openBug, whole bool, limit int) duplicates {
	scores := search.New(texts(bugs), []string{title}).Scores(title)
	result := duplicates{Status: "no_candidates", Candidates: []candidate{}, Partial: !whole}
	for _, at := range search.Best(scores, limit) {
		result.Status = "ok"
		result.Candidates = append(result.Candidates, candidate{bugs[at].ref(), bugs[at].lane, rounded(scores[at])})
	}
	return result
}

func texts(bugs []openBug) []string {
	var all []string
	for _, one := range bugs {
		all = append(all, one.Title+"\n"+string(one.Description))
	}
	return all
}

// similarPairs searches the board with the title of each bug, and returns each pair once, the most
// alike first. A score is the mean of two shares: how much of each title the other bug has. One share is
// not enough, because a long description has all words of many short titles. The order does not depend on
// the order of the board, so that the pages of two calls fit together.
func similarPairs(bugs []openBug) []pair {
	slices.SortFunc(bugs, func(a, b openBug) int { return cmp.Compare(a.ID, b.ID) })
	var titles []string
	for _, one := range bugs {
		titles = append(titles, one.Title)
	}
	index := search.New(texts(bugs), titles)
	var shares [][]float64
	for _, title := range titles {
		shares = append(shares, index.Shares(title))
	}
	found := map[[2]int]float64{}
	for i := range bugs {
		scores := make([]float64, len(bugs))
		for at := range bugs {
			if at != i {
				scores[at] = (shares[i][at] + shares[at][i]) / 2
			}
		}
		for _, at := range search.Best(scores, maxNeighbours) {
			found[[2]int{min(i, at), max(i, at)}] = scores[at]
		}
	}
	pairs := []pair{}
	for key, score := range found {
		pairs = append(pairs, pair{bugs[key[0]].ref(), bugs[key[1]].ref(), rounded(score)})
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.A.ID, b.A.ID), cmp.Compare(a.B.ID, b.B.ID))
	})
	return pairs
}

func rounded(score float64) float64 { return math.Round(score*100) / 100 }

// aQuarter gives a step that a report can do without a quarter of the time that is left, so that the
// report itself is still written.
func aQuarter(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, has := ctx.Deadline()
	if !has {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Until(deadline)/4)
}
