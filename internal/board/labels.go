package board

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// LabelsLike returns the labels with exactly this title, or else those with it in another spelling.
func LabelsLike(known []vikunja.Label, title string) []vikunja.Label {
	var same, similar []vikunja.Label
	for _, one := range known {
		if one.Title == title {
			same = append(same, one)
		} else if values.FoldLabel(one.Title) == values.FoldLabel(title) {
			similar = append(similar, one)
		}
	}
	if same != nil {
		return same
	}
	return similar
}

// FindLabel returns the only label with this title. A title that no label has gives a label without
// an id. Vikunja allows several labels with one title, and a write to one of them would be a guess.
func FindLabel(known []vikunja.Label, title string) (vikunja.Label, error) {
	found := LabelsLike(known, title)
	switch len(found) {
	case 0:
		return vikunja.Label{Title: title}, nil
	case 1:
		return found[0], nil
	}
	return vikunja.Label{}, severalLabels(title, found)
}

// oldestLabel is for the bug label of the policy when several labels have its title. The lists of bugs
// read them all, and a caller who files a bug cannot name another one.
func oldestLabel(known []vikunja.Label, title string) (vikunja.Label, error) {
	found := LabelsLike(known, title)
	oldest := slices.MinFunc(found, func(a, b vikunja.Label) int { return cmp.Compare(a.ID, b.ID) })
	if slices.ContainsFunc(found, func(one vikunja.Label) bool { return one.Title != oldest.Title }) {
		return vikunja.Label{}, severalLabels(title, found)
	}
	return oldest, nil
}

func severalLabels(title string, found []vikunja.Label) error {
	var names []string
	for _, one := range found {
		names = append(names, fmt.Sprintf("%q (id %d)", one.Title, one.ID))
	}
	return Fail(Ambiguous, "several labels match %q: %s. Use an exact title, and rename or delete one of two with the same title in Vikunja",
		title, strings.Join(names, ", "))
}

// LabelFilter returns the condition for the tasks with a label, or nothing when no label has the
// title. A list can take all the labels with one title.
func LabelFilter(known []vikunja.Label, title string) (string, error) {
	var ids []string
	found := LabelsLike(known, title)
	for _, one := range found {
		if one.Title != found[0].Title {
			return "", severalLabels(title, found)
		}
		ids = append(ids, fmt.Sprint(one.ID))
	}
	if ids == nil {
		return "", nil
	}
	return "labels in " + strings.Join(ids, ", "), nil
}

// HasLabel reports whether one of the titles is this label.
func HasLabel(titles []string, label string) bool {
	return slices.ContainsFunc(titles, func(one string) bool { return values.FoldLabel(one) == values.FoldLabel(label) })
}

// Titles returns the titles of the labels of a task.
func Titles(labels []vikunja.Label) []string {
	titles := make([]string, len(labels))
	for i, one := range labels {
		titles[i] = one.Title
	}
	return titles
}
