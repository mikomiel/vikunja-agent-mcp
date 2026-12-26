package search_test

import (
	"slices"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/search"
)

func TestBest(t *testing.T) {
	texts := []string{
		"The importer drops the last row",
		"The exporter is slow",
		"The report of the importer is empty, and nobody knows why it happens on a Monday",
		"Zażółć gęślą jaźń na ŁÓDCE",
		"",
		"ที่นี่ พัง",
		"Отчёт не открывается",
	}
	for _, one := range []struct {
		name, query string
		want        []int
	}{
		{"a rare word before a common one", "the slow importer", []int{1, 0, 2}},
		{"a short text before a long one", "importer", []int{0, 2}},
		{"neither case nor accents matter", "JAZN lodce zazolc", []int{3}},
		{"the order does not matter", "row last", []int{0}},
		{"a part of a word is no word", "import", nil},
		{"a part of a word with marks is no word", "ที่", nil},
		{"the same whole run is found", "ที่นี่", []int{5}},
		{"a mark that can be left out does not matter", "отчет", []int{6}},
		{"no common word", "backup", nil},
		{"no word at all", "?!", nil},
	} {
		t.Run(one.name, func(t *testing.T) {
			index := search.New(slices.Values(texts), []string{"another query", one.query})
			if got := search.Best(index.Scores(one.query), 3); !slices.Equal(got, one.want) {
				t.Errorf("got %v, want %v", got, one.want)
			}
		})
	}
	index := search.New(slices.Values(texts), []string{"last row"})
	if once, twice := index.Scores("last row"), index.Scores("last row last row"); !slices.Equal(once, twice) {
		t.Errorf("a repeated word changes %v to %v", once, twice)
	}
	index = search.New(slices.Values(texts), []string{"last importer", "?!"})
	if got := index.Shares("last importer"); got[0] != 1 || got[1] != 0 || got[2] <= 0 || got[2] >= 0.5 {
		t.Errorf("the shares are %v", got)
	}
	if got := index.Shares("?!"); slices.Max(got) != 0 {
		t.Errorf("a query without a word has the shares %v", got)
	}
	if got := search.Best([]float64{1, 3, 1, 2}, 3); !slices.Equal(got, []int{1, 3, 0}) {
		t.Errorf("got %v", got)
	}
	if got := search.Best([]float64{1, 2, 0, 2, 3, 2}, 3); !slices.Equal(got, []int{4, 1, 3}) {
		t.Errorf("of equal scores the first ones do not stay: got %v", got)
	}
	if got := search.New(slices.Values([]string{}), []string{"a"}).Scores("a"); len(got) != 0 {
		t.Errorf("no texts have the scores %v", got)
	}
}
