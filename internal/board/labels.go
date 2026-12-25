package board

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// KnownLabels returns the labels among which these titles are looked for: all of them, or what the
// search of Vikunja finds when they are too many to read. What that search does not find is not known
// to be missing, and it may leave out a label in another spelling, so only an exact title counts then.
func (s *Session) KnownLabels(ctx context.Context, titles ...string) ([]vikunja.Label, error) {
	if s.labels != nil {
		return s.labels, nil
	}
	all, whole, err := vikunja.ReadMost[vikunja.Label](ctx, s.Call, vikunja.ListLabels, nil)
	if err != nil {
		return nil, err
	}
	if whole {
		s.labels = all
		return all, nil
	}
	var known []vikunja.Label
	for _, title := range titles {
		// Vikunja returns the labels with those ids, and one with this title would look like the only one.
		if readAsIDs(title) {
			return nil, Fail(string(vikunja.Incomplete), "this account has too many labels to read them all, so nothing was done "+
				"with the label %q, which only the search of Vikunja could find. That search takes a number, also one between "+
				"commas, for a label id, so it cannot find this title", title)
		}
		found, err := vikunja.ReadAll[vikunja.Label](ctx, s.Call, vikunja.ListLabels, url.Values{"q": {strings.TrimSpace(title)}})
		if err != nil {
			return nil, err
		}
		found = slices.DeleteFunc(found, func(one vikunja.Label) bool { return one.Title != title })
		if len(found) == 0 {
			return nil, Fail(string(vikunja.Incomplete), "this account has too many labels to read them all, and the search of "+
				"Vikunja finds no label with exactly the title %q, so nothing was done with it. Give the title as it is stored, or make the label in Vikunja", title)
		}
		for _, one := range found {
			if !slices.Contains(known, one) {
				known = append(known, one)
			}
		}
	}
	return known, nil
}

// readAsIDs reports whether Vikunja 2.9.1 searches the ids of labels for this text, not their titles.
func readAsIDs(text string) bool {
	return slices.ContainsFunc(strings.Split(strings.TrimSpace(text), ","), func(part string) bool {
		_, err := strconv.ParseInt(part, 10, 64)
		return err == nil
	})
}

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

// oldestLabel is for the bug label and the assessment label of the policy when several labels have the
// title. The lists of bugs read them all, and a caller who files a bug cannot name another one.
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
