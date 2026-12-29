package tools

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

func TestFindsABugByItsDescription(t *testing.T) {
	bugs := []openBug{
		{ID: 1, Title: "web: menu is too narrow", Description: "Long names are cut."},
		{ID: 2, Title: "importer: data is missing", Description: "The last row of the file never arrives."},
		{ID: 3, Title: "mailer: wiadomości giną", Description: "Załącznik większy niż limit przerywa wysyłkę."},
		{ID: 4, Title: "backup: starts late", Description: "The clock is wrong."},
	}
	for title, want := range map[string]int64{
		"importer drops last row":                   2,
		"parser: skips the final row in files":      2,
		"poczta: duzy zalacznik nie wychodzi":       3,
		"wysyłka staje, gdy załącznik jest za duży": 3,
	} {
		got := similarTo(title, bugs, true, maxHints)
		if got.Status != "ok" || got.Candidates[0].ID != want {
			t.Errorf("%q: got %+v, want %d first", title, got, want)
		}
	}
	if got := similarTo("exporter: crashes", bugs, true, maxHints); got.Status != "no_candidates" || got.Candidates == nil || len(got.Candidates) > 0 {
		t.Errorf("got %+v, want an empty list", got)
	}
}

func TestPlainText(t *testing.T) {
	for document, want := range map[string]string{
		`"<p>Row &amp; column</p><img src=\"http://x.test/a.png\"><p>lost</p>"`: " Row & column   lost ",
		`"<p>Import<strong>er</strong> <em>cra</em>shes</p><p>on<br>start</p>"`: " Importer crashes  on start ",
		`"<p>Importer crashes</p><p>Actor: alex</p>"`:                           " Importer crashes ",
		`"<p>Importer crashes</p><p><em>Actor: sam</em></p>"`:                   " Importer crashes ",
		`"<p>Body</p><blockquote><p>Actor: alex</p></blockquote>"`:              " Body   Actor: alex  ",
		`"<p>Body</p><pre><code>Actor: alex</code></pre>"`:                      " Body  Actor: alex ",
		`"<p>Seen by Actor: alex</p>"`:                                          " Seen by Actor: alex ",
		`""`:                                                                    "",
		`"` + strings.Repeat("ab ", 5000) + `"`:                                 strings.Repeat("ab ", 5000)[:maxText],
	} {
		var got plainText
		if err := json.Unmarshal([]byte(document), &got); err != nil || string(got) != want {
			t.Errorf("got %.40q and %v, want %.40q", got, err, want)
		}
	}
}

func TestDuplicatesIgnoreActorAttributionLine(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list := `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/views"):
			fmt.Fprintf(w, list, `{"id":9,"view_kind":"kanban"}`, 1)
		case strings.HasSuffix(path, "/buckets/tasks"):
			fmt.Fprint(w, `{"items":[{"id":1,"title":"To-Do"}]}`)
		case strings.HasSuffix(path, "/labels"):
			fmt.Fprintf(w, list, `{"id":5,"title":"bug"}`, 1)
		case strings.HasSuffix(path, "/tasks"):
			fmt.Fprintf(w, list,
				`{"id":1,"identifier":"DEMO-1","title":"backup: starts late","description":"<p>Clock drifts overnight.</p><p>Actor: alex</p>"},`+
					`{"id":2,"identifier":"DEMO-2","title":"menu: too narrow","description":"<p>Long names get clipped.</p><p>Actor: alex</p>"}`,
				2)
		default:
			fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
		}
	}))
	defer upstream.Close()
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	session := &board.Session{
		Call:   vikunja.NewClient(upstream.URL, 5*time.Second, nil).Call(vikunja.Token{}),
		Policy: policy,
		Log:    slog.New(slog.DiscardHandler),
	}
	project, actorQuery := args.Ref("3"), "alex"
	got, err := runFindDuplicates(t.Context(), session, findDuplicatesArgs{Title: &actorQuery, Project: &project, MaxPairs: 30})
	if err != nil || got.Status != "no_candidates" || len(got.Candidates) != 0 {
		t.Errorf("title search for actor name: got %+v and %v, want no_candidates", got, err)
	}
	pairs, err := runFindDuplicates(t.Context(), session, findDuplicatesArgs{Project: &project, MaxPairs: 30})
	if err != nil || pairs.Status != "no_candidates" || len(pairs.Pairs) != 0 {
		t.Errorf("pairs search with shared actor line: got %+v and %v, want no_candidates", pairs, err)
	}
	hints := possibleDuplicates(t.Context(), session, 3, "alex")
	if hints.Status != "no_candidates" || len(hints.Candidates) != 0 {
		t.Errorf("file_bug hints for actor name: got %+v, want no_candidates", hints)
	}
}

// The report is filed in time also when the search does not look at its deadline, as when it reads a
// large page or ranks a long board.
func TestASearchThatTakesTooLong(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	got := inTime(ctx, slog.New(slog.DiscardHandler), func(context.Context) duplicates { <-release; return duplicates{Status: "ok"} })
	if got.Status != "unavailable" || !got.Partial || ctx.Err() != nil {
		t.Errorf("got %+v, and the call ended with %v", got, ctx.Err())
	}
}

// The hint does not say that there is no such bug when the search for the bug label does not find it.
func TestNoHintWithoutTheBugLabelOfALongList(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "" {
			fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			return
		}
		number, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var rows []string
		for id := 50*(number-1) + 1; id <= 50*number; id++ {
			rows = append(rows, fmt.Sprintf(`{"id":%d,"title":"other"}`, id))
		}
		fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":50,"total":1001,"total_pages":21}`, strings.Join(rows, ","), number)
	}))
	defer upstream.Close()
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	session := &board.Session{Call: vikunja.NewClient(upstream.URL, 5*time.Second, nil).Call(vikunja.Token{}), Policy: policy,
		Log: slog.New(slog.DiscardHandler)}
	if got := possibleDuplicates(t.Context(), session, 3, "Broken"); got.Status != "unavailable" || !got.Partial {
		t.Errorf("got %+v", got)
	}
}

// A panic of the search must not end the server.
func TestASearchThatPanics(t *testing.T) {
	var lines bytes.Buffer
	got := inTime(t.Context(), slog.New(slog.NewTextHandler(&lines, nil)), func(context.Context) duplicates { panic("broken index") })
	if got.Status != "unavailable" || !got.Partial {
		t.Errorf("got %+v", got)
	}
	for _, want := range []string{"level=ERROR", `msg="tool failed"`, `cause="broken index"`, "stack="} {
		if !strings.Contains(lines.String(), want) {
			t.Errorf("the log has no %s: %s", want, lines.String())
		}
	}
}

func TestSimilarPairs(t *testing.T) {
	pairs, _ := similarPairs(t.Context(), []openBug{
		{ID: 9, Title: "backup never starts"}, {ID: 2, Title: "importer: crash on an empty file"},
		{ID: 5, Title: "Backup: never starts"}, {ID: 4, Title: "reader fails", Description: "An empty file is a crash."}, {ID: 7, Title: "..."},
	})
	var got []string
	for _, one := range pairs {
		got = append(got, fmt.Sprintf("%d-%d", one.A.ID, one.B.ID))
	}
	if strings.Join(got, " ") != "5-9 2-4" || pairs[0].Score != 1 {
		t.Errorf("got %+v", pairs)
	}
}

// A shared component is no likeness, also when one of the two descriptions is long.
func TestTheSameTitleIsMoreAlikeThanALongText(t *testing.T) {
	bugs := []openBug{
		{ID: 1, Title: "importer: crash", Description: plainText(strings.Repeat("The process stops and leaves a trace. ", 60))},
		{ID: 2, Title: "importer: wrong date", Description: "Off by a day."},
		{ID: 3, Title: "backup never starts"}, {ID: 4, Title: "backup never starts"},
	}
	for id := range int64(20) {
		bugs = append(bugs, openBug{ID: 10 + id, Title: fmt.Sprintf("part%d: fault%d", id, id)})
	}
	pairs, _ := similarPairs(t.Context(), bugs)
	if len(pairs) != 2 || pairs[0].A.ID != 3 || pairs[0].B.ID != 4 || pairs[0].Score != 1 || pairs[1].Score >= 1 {
		t.Errorf("got %+v", pairs)
	}
}

// A long description has the words of many short titles.
func TestLongTextsDoNotHideTheSameTitle(t *testing.T) {
	evidence := plainText("The importer runs each night. After the crash nobody restarts it.")
	pairs, _ := similarPairs(t.Context(), []openBug{
		{ID: 1, Title: "report is empty", Description: evidence}, {ID: 2, Title: "slow export", Description: evidence},
		{ID: 3, Title: "backup never starts", Description: evidence},
		{ID: 50, Title: "importer: crash"}, {ID: 51, Title: "importer: crash"},
	})
	if len(pairs) != 7 || pairs[0].A.ID != 50 || pairs[0].B.ID != 51 || pairs[0].Score != 1 || pairs[1].Score != 0.5 {
		t.Errorf("got %+v", pairs)
	}
}

// The pages of the list come from separate calls. Here eight bugs are equally close to the first one, each
// through other words, and only three of them stay.
func TestTheSameBoardHasTheSamePairs(t *testing.T) {
	bugs := []openBug{{ID: 1, Title: "one two three w0 w1 w2 w3 w4 w5 w6 w7"}}
	for i := range 8 {
		text := "one two three"
		for word := range 8 {
			if word != i {
				text += fmt.Sprintf(" w%d", word)
			}
		}
		bugs = append(bugs, openBug{ID: int64(10 + i), Title: fmt.Sprintf("other%d", i), Description: plainText(text)})
	}
	for i, title := range []string{"one", "one two", "one two four", "five"} {
		bugs = append(bugs, openBug{ID: int64(30 + i), Title: title + fmt.Sprintf(" more%d", i)})
	}
	first, _ := similarPairs(t.Context(), bugs)
	for range 50 {
		if again, _ := similarPairs(t.Context(), bugs); !slices.Equal(again, first) {
			t.Fatalf("got %+v and then %+v", first, again)
		}
	}
}

// The longest board that is read, with long descriptions, must not take the time of a call.
func TestALongBoard(t *testing.T) {
	var bugs []openBug
	for i := range 1000 {
		var text strings.Builder
		for n := i; text.Len() < 4000; n++ {
			fmt.Fprintf(&text, "the word%d of ", n*n%7919)
		}
		bugs = append(bugs, openBug{ID: int64(1000 - i), Title: fmt.Sprintf("importer: the import of word%d stops after a while", i), Description: plainText(text.String())})
	}
	started := time.Now()
	if got := similarTo(bugs[0].Title, bugs, true, maxCandidates); len(got.Candidates) != maxCandidates {
		t.Errorf("got %d candidates", len(got.Candidates))
	}
	one := time.Since(started)
	pairs, _ := similarPairs(t.Context(), bugs)
	if all := time.Since(started) - one; one > 5*time.Second || all > 20*time.Second {
		t.Errorf("one title took %s and the pairs took %s", one, all)
	}
	if len(pairs) == 0 || len(pairs) > maxNeighbours*len(bugs) {
		t.Errorf("got %d pairs", len(pairs))
	}
}

// watched counts how often a comparison looks at its deadline.
type watched struct {
	context.Context
	looked int
	look   func(int) error
}

func (w *watched) Err() error { w.looked++; return w.look(w.looked) }

// endsAfter is a context whose time ends after it was looked at this many times.
func endsAfter(t *testing.T, looks int) *watched {
	return &watched{Context: t.Context(), look: func(count int) error {
		if count > looks {
			return context.DeadlineExceeded
		}
		return nil
	}}
}

func TestPairsStopAtTheDeadline(t *testing.T) {
	ctx := endsAfter(t, 50)
	pairs, whole := similarPairs(ctx, syntheticBugs(200))
	if whole || len(pairs) == 0 || len(pairs) > 50*maxNeighbours || ctx.looked != 51 {
		t.Errorf("got %d pairs, whole=%t after %d looks", len(pairs), whole, ctx.looked)
	}
}

// twoAlike is project 3 with two bugs of one title. Its views never answer, and lanesAsked counts the
// requests for them and for the lanes of the bugs.
func twoAlike(t *testing.T) (session *board.Session, lanesAsked *atomic.Int32) {
	t.Helper()
	lanesAsked = &atomic.Int32{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list := `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/views"):
			lanesAsked.Add(1)
			<-r.Context().Done()
		case strings.HasSuffix(path, "/labels"):
			fmt.Fprintf(w, list, `{"id":5,"title":"bug"}`, 1)
		case strings.HasSuffix(path, "/tasks"):
			if r.URL.Query().Has("expand") {
				lanesAsked.Add(1)
			}
			fmt.Fprintf(w, list, `{"id":1,"title":"importer: fails"},{"id":2,"title":"importer: fails"}`, 2)
		default:
			fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
		}
	}))
	t.Cleanup(upstream.Close)
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	return &board.Session{Call: vikunja.NewClient(upstream.URL, 20*time.Second, nil).Call(vikunja.Token{}), Policy: policy,
		Log: slog.New(slog.DiscardHandler)}, lanesAsked
}

// No pairs is no answer when the time ended before the first bug was compared. Later the pairs are a
// part of the answer.
func TestPairsAfterTheDeadline(t *testing.T) {
	session, _ := twoAlike(t)
	project := args.Ref("3")
	for looks, status := range []string{"unavailable", "ok"} {
		got, err := runFindDuplicates(endsAfter(t, looks), session, findDuplicatesArgs{Project: &project, MaxPairs: 30})
		if err != nil || got.Status != status || !got.Partial || len(got.Pairs) != looks {
			t.Errorf("after %d bugs: got %+v and %v", looks, got, err)
		}
	}
}

// The views only name the lanes. When they do not answer, the bugs that were read are still compared.
func TestHangingViewsDoNotHideTheBugs(t *testing.T) {
	session, lanesAsked := twoAlike(t)
	project, title := args.Ref("3"), "importer: fails"
	find := func(title *string) findDuplicatesResult {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		got, err := runFindDuplicates(ctx, session, findDuplicatesArgs{Title: title, Project: &project, MaxPairs: 30})
		if err != nil || got.Status != "ok" || got.Partial {
			t.Errorf("got %+v and %v", got, err)
		}
		return got
	}
	if got := find(nil); len(got.Pairs) != 1 || lanesAsked.Load() != 0 { // Pairs show no lane.
		t.Errorf("got %d pairs after %d requests for lanes", len(got.Pairs), lanesAsked.Load())
	}
	if got := find(&title); len(got.Candidates) != 2 {
		t.Errorf("got %+v", got)
	}
	// The filing of a bug stops waiting when its own time ends, so the views must not take all of it.
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if got := possibleDuplicates(ctx, session, 3, title); got.Status != "ok" || len(got.Candidates) != 2 {
		t.Errorf("got %+v", got)
	}
}

func TestFindDuplicatesCompact(t *testing.T) {
	items := make([]string, 12)
	for i := range items {
		items[i] = fmt.Sprintf(`{"id":%d,"identifier":"DEMO-%d","title":"importer: fails on batch %d"}`, i+1, i+1, i+1)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/views"):
			fmt.Fprint(w, `{"items":[{"id":8,"view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case strings.HasSuffix(path, "/labels"):
			fmt.Fprint(w, `{"items":[{"id":5,"title":"bug"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
		case strings.HasSuffix(path, "/tasks"):
			fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, strings.Join(items, ","), len(items))
		default:
			fmt.Fprint(w, `{"id":3,"title":"Demo","identifier":"DEMO"}`)
		}
	}))
	t.Cleanup(upstream.Close)
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	session := &board.Session{
		Call:   vikunja.NewClient(upstream.URL, 5*time.Second, nil).Call(vikunja.Token{}),
		Policy: policy,
		Log:    slog.New(slog.DiscardHandler),
	}
	project := args.Ref("3")
	title := "importer fails on batch"

	for _, tc := range []struct {
		name           string
		title          *string
		maxPairs       args.Int
		compact        args.Bool
		wantCandidates int
		wantPairs      int
		wantNextOffset int
	}{
		{"title full", &title, 30, false, 10, 0, 0},
		{"title compact", &title, 30, true, 5, 0, 0},
		{"pairs full default", nil, 30, false, 0, 30, 0},
		{"pairs compact default", nil, 30, true, 0, 10, 10},
		{"pairs compact smaller max_pairs", nil, 4, true, 0, 4, 4},
		{"pairs compact large max_pairs", nil, 60, true, 0, 10, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runFindDuplicates(t.Context(), session, findDuplicatesArgs{
				Title:    tc.title,
				Project:  &project,
				MaxPairs: tc.maxPairs,
				Compact:  tc.compact,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != "ok" || len(got.Candidates) != tc.wantCandidates || len(got.Pairs) != tc.wantPairs || got.NextOffset != tc.wantNextOffset {
				t.Errorf("got status=%s candidates=%d pairs=%d next_offset=%d, want candidates=%d pairs=%d next_offset=%d",
					got.Status, len(got.Candidates), len(got.Pairs), got.NextOffset, tc.wantCandidates, tc.wantPairs, tc.wantNextOffset)
			}
		})
	}

	fullTitle, err := runFindDuplicates(t.Context(), session, findDuplicatesArgs{Title: &title, Project: &project, MaxPairs: 30})
	if err != nil {
		t.Fatal(err)
	}
	compactTitle, err := runFindDuplicates(t.Context(), session, findDuplicatesArgs{Title: &title, Project: &project, MaxPairs: 30, Compact: true})
	if err != nil {
		t.Fatal(err)
	}
	ftb, _ := json.Marshal(fullTitle)
	ctb, _ := json.Marshal(compactTitle)
	if len(ctb) >= len(ftb) {
		t.Errorf("title mode: compact (%d B) not smaller than full (%d B)", len(ctb), len(ftb))
	}

	fullPairs, err := runFindDuplicates(t.Context(), session, findDuplicatesArgs{Project: &project, MaxPairs: 30})
	if err != nil {
		t.Fatal(err)
	}
	compactPairsRes, err := runFindDuplicates(t.Context(), session, findDuplicatesArgs{Project: &project, MaxPairs: 30, Compact: true})
	if err != nil {
		t.Fatal(err)
	}
	fpb, _ := json.Marshal(fullPairs)
	cpb, _ := json.Marshal(compactPairsRes)
	if len(cpb) >= len(fpb) {
		t.Errorf("pairs mode: compact (%d B) not smaller than full (%d B)", len(cpb), len(fpb))
	}
	t.Logf("vikunja_find_duplicates bytes: title full=%d compact=%d; pairs full=%d compact=%d", len(ftb), len(ctb), len(fpb), len(cpb))
}

// syntheticBugs returns bugs with descriptions of about 250 words.
func syntheticBugs(count int) []openBug {
	bugs := make([]openBug, count)
	for i := range bugs {
		var text strings.Builder
		for n := i; text.Len() < 2000; n++ {
			fmt.Fprintf(&text, "word%d ", n*n%997)
		}
		bugs[i] = openBug{ID: int64(i + 1), Title: fmt.Sprintf("part%d: word%d fails after word%d", i%40, i*31%997, i*17%997), Description: plainText(text.String())}
	}
	return bugs
}

func BenchmarkDuplicates(b *testing.B) {
	for _, count := range []int{500, 1000} {
		bugs := syntheticBugs(count)
		b.Run(fmt.Sprintf("title/%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				similarTo(bugs[0].Title, bugs, true, maxCandidates)
			}
		})
		b.Run(fmt.Sprintf("pairs/%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				similarPairs(b.Context(), bugs)
			}
		})
	}
}
