package tools

import (
	json "encoding/json/v2"
	"fmt"
	"strings"
	"testing"
	"time"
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
		`"<p>Row &amp; column</p><img src=\"http://x.test/a.png\"><p>lost</p>"`: "Row & column lost ",
		`""`:                                    "",
		`"` + strings.Repeat("ab ", 5000) + `"`: strings.Repeat("ab ", 5000)[:maxText],
	} {
		var got plainText
		if err := json.Unmarshal([]byte(document), &got); err != nil || string(got) != want {
			t.Errorf("got %.40q and %v, want %.40q", got, err, want)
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
