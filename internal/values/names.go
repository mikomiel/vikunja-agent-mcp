package values

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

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

// ParsePriority reads a priority name, a number from 0 to 5, or a severity name
// of the board, in any case.
func ParsePriority(text string, severities map[string]int) (int, error) {
	key := strings.ToLower(strings.TrimSpace(text))
	if p, ok := priorityNames[key]; ok {
		return p, nil
	}
	for name, p := range severities {
		if strings.EqualFold(name, key) {
			return p, nil
		}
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
// Compatibility decomposition, no combining marks, case folded, trimmed.
func FoldLabel(title string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(strings.TrimSpace(title)) {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	return cases.Fold().String(b.String())
}
