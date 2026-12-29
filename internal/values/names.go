package values

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const maxPriority = 5

var priorityNames = map[string]int{
	"unset": 0, "low": 1, "medium": 2, "high": 3, "urgent": 4, "now": maxPriority,
}

// Each relation kind and the kind that Vikunja files on the other task.
var relationKinds = map[string]string{
	"related":     "related",
	"blocking":    "blocked",
	"blocked":     "blocking",
	"duplicateof": "duplicates",
	"subtask":     "parenttask",
	"parenttask":  "subtask",
}

// ParsePriority reads a severity name of the board, a priority name, or a number
// from 0 to 5, in any case. The board can give a name such as "high" a priority
// of its own.
func ParsePriority(text string, severities map[string]int) (int, error) {
	key := strings.ToLower(strings.TrimSpace(text))
	for name, p := range severities {
		if strings.EqualFold(name, key) {
			return p, nil
		}
	}
	if p, ok := priorityNames[key]; ok {
		return p, nil
	}
	if n, err := strconv.Atoi(key); err == nil && n >= 0 && n <= maxPriority {
		return n, nil
	}
	names := append(slices.Sorted(maps.Keys(priorityNames)), slices.Sorted(maps.Keys(severities))...)
	return 0, fmt.Errorf("unknown priority %q: use 0-5 or one of %s", text, strings.Join(names, ", "))
}

// RelationKind returns the kind that text names and its inverse.
func RelationKind(text string) (kind, inverse string, err error) {
	kind = strings.ToLower(strings.TrimSpace(text))
	inverse, ok := relationKinds[kind]
	if !ok {
		return "", "", fmt.Errorf("unknown relation kind %q: use one of %s",
			text, strings.Join(slices.Sorted(maps.Keys(relationKinds)), ", "))
	}
	return kind, inverse, nil
}

// FoldLabel is the key of a label title: two titles with one key are one label.
// Case, compatibility forms and optional marks make no difference.
func FoldLabel(title string) string {
	if !strings.ContainsFunc(title, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return strings.ToLower(strings.TrimSpace(title)) // The steps below give ASCII the same key, but slowly.
	}
	var b strings.Builder
	var marked rune
	for _, r := range norm.NFKD.String(strings.TrimSpace(title)) {
		if !unicode.Is(unicode.Mn, r) {
			marked = r
		} else if optional(marked, r) {
			continue
		}
		b.WriteRune(r)
	}
	return norm.NFC.String(cases.Fold().String(b.String()))
}

// LaneKey is a lane title without its punctuation, or the whole folded title when it has nothing else.
func LaneKey(title string) string {
	folded := FoldLabel(title)
	return cmp.Or(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.In(r, unicode.Mn, unicode.Mc) {
			return r
		}
		return -1
	}, folded), folded)
}

// optional reports whether people leave this mark of a letter out, as an accent or a vowel sign.
// Any other mark makes another letter, such as "ポ" from "ホ" or "й" from "и".
func optional(letter, mark rune) bool {
	switch {
	case unicode.Is(unicode.Variation_Selector, mark):
		return true
	case unicode.Is(unicode.Arabic, letter):
		// Madda and hamza make another letter, but on alef they are often left out.
		return letter == 'ا' || mark < 0x0653 || mark > 0x0655
	case letter == 'е' || letter == 'Е': // Cyrillic: "ё" is often written without its dots.
		return mark == 0x0308
	}
	return unicode.In(letter, unicode.Latin, unicode.Greek, unicode.Hebrew, unicode.Common) // Common has the emoji.
}
