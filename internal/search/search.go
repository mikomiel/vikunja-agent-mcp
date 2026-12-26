// Package search ranks texts by the words that they share with a query (BM25): a rare word counts
// more than a common one, and a word in a short text more than in a long one. Case and accents
// make no difference. A word is a run of letters with their marks and digits, so in a script that puts no spaces between
// words only the same whole run is found.
package search

import (
	"iter"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
)

// The usual values: how soon a repeated word stops to count more, and how much the length matters.
const (
	saturation = 1.2
	byLength   = 0.75
)

// Index knows which texts have the words of the queries that it was made for.
type Index struct {
	texts int
	words map[string]found
}

type found struct {
	rarity float64
	places []place
}

type place struct {
	text   int
	weight float64
}

// New reads the texts once, one at a time. It keeps only the words of queries, with their places.
func New(texts iter.Seq[string], queries []string) *Index {
	index := &Index{words: map[string]found{}}
	for _, query := range queries {
		for word := range words(query) {
			index.words[word] = found{}
		}
	}
	var lengths []float64
	total := 0.0
	for text := range texts {
		i, length, counts := len(lengths), 0.0, map[string]float64{}
		for word := range words(text) {
			length++
			if _, asked := index.words[word]; asked {
				counts[word]++
			}
		}
		lengths, total = append(lengths, length), total+length
		for word, count := range counts {
			index.words[word] = found{places: append(index.words[word].places, place{i, count})}
		}
	}
	index.texts = len(lengths)
	average := total / float64(max(index.texts, 1))
	for word, one := range index.words {
		places, having := one.places, float64(len(one.places))
		rarity := math.Log(1 + (float64(index.texts)-having+0.5)/(having+0.5))
		for i, one := range places {
			length := 1 - byLength + byLength*lengths[one.text]/average
			places[i].weight = rarity * one.weight * (saturation + 1) / (one.weight + saturation*length)
		}
		index.words[word] = found{rarity, places}
	}
	return index
}

// Scores returns the score of each text, 0 for a text without any word of the query.
func (x *Index) Scores(query string) []float64 {
	scores := make([]float64, x.texts)
	for _, word := range once(query) {
		for _, one := range x.words[word].places {
			scores[one.text] += one.weight
		}
	}
	return scores
}

// Shares returns how much of the query each text has, from 0 to 1. A rare word counts more, and the
// length of the text makes no difference.
func (x *Index) Shares(query string) []float64 {
	shares, all := make([]float64, x.texts), 0.0
	for _, word := range once(query) {
		all += x.words[word].rarity
		for _, one := range x.words[word].places {
			shares[one.text] += x.words[word].rarity
		}
	}
	for i := range shares {
		if shares[i] > 0 {
			shares[i] /= all
		}
	}
	return shares
}

// Best returns the places of the highest scores, without those that are 0. Of equal ones the first comes
// first. It does not sort all scores, because the limit is small and a board is compared once for each bug.
func Best(scores []float64, limit int) []int {
	var found []int
	for i, score := range scores {
		at := len(found)
		for at > 0 && scores[found[at-1]] < score {
			at--
		}
		if score > 0 && at < limit {
			found = slices.Insert(found[:min(len(found), limit-1)], at, i)
		}
	}
	return found
}

// Letters that Unicode does not take apart into a letter and an accent.
var plainLetters = strings.NewReplacer("ł", "l", "Ł", "l", "ø", "o", "Ø", "o", "đ", "d", "Đ", "d")

// once gives the words of a query, each one time. They keep their order, because the last digit of a sum
// depends on it, and the same search has to give the same scores.
func once(query string) []string {
	var all []string
	seen := map[string]bool{}
	for word := range words(query) {
		if !seen[word] {
			seen[word] = true
			all = append(all, word)
		}
	}
	return all
}

func words(text string) iter.Seq[string] {
	return strings.FieldsFuncSeq(plainLetters.Replace(values.FoldLabel(text)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
}
