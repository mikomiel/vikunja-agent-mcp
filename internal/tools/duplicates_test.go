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
	"testing"
	"time"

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
		`""`:                                    "",
		`"` + strings.Repeat("ab ", 5000) + `"`: strings.Repeat("ab ", 5000)[:maxText],
	} {
		var got plainText
		if err := json.Unmarshal([]byte(document), &got); err != nil || string(got) != want {
			t.Errorf("got %.40q and %v, want %.40q", got, err, want)
		}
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
	session := &board.Session{Call: vikunja.NewClient(upstream.URL, 5*time.Second).Call(vikunja.Token{}), Policy: policy,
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
	pairs := similarPairs([]openBug{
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
	pairs := similarPairs(bugs)
	if len(pairs) != 2 || pairs[0].A.ID != 3 || pairs[0].B.ID != 4 || pairs[0].Score != 1 || pairs[1].Score >= 1 {
		t.Errorf("got %+v", pairs)
	}
}

// A long description has the words of many short titles.
func TestLongTextsDoNotHideTheSameTitle(t *testing.T) {
	evidence := plainText("The importer runs each night. After the crash nobody restarts it.")
	pairs := similarPairs([]openBug{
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
	first := similarPairs(bugs)
	for range 50 {
		if again := similarPairs(bugs); !slices.Equal(again, first) {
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
	pairs := similarPairs(bugs)
	if all := time.Since(started) - one; one > 5*time.Second || all > 20*time.Second {
		t.Errorf("one title took %s and the pairs took %s", one, all)
	}
	if len(pairs) == 0 || len(pairs) > maxNeighbours*len(bugs) {
		t.Errorf("got %d pairs", len(pairs))
	}
}
