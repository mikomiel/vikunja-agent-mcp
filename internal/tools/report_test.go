package tools

import (
	"strings"
	"testing"
)

func TestBugTitle(t *testing.T) {
	for _, one := range []struct{ name, component, summary, want, err string }{
		{"a sentence", "importer", "drops the last row.", "importer: drops the last row", ""},
		{"an ellipsis stays", "importer", "waits...", "importer: waits...", ""},
		{"any case", " Importer ", "Drops rows", "importer: Drops rows", ""},
		{"a path", "web/api_v2", "fails", "web/api_v2: fails", ""},
		{"the longest title", "importer", strings.Repeat("ż", 110), "importer: " + strings.Repeat("ż", 110), ""},
		{"a title that is too long", "importer", strings.Repeat("ż", 111), "", "121 characters"},
		{"a component with spaces", "the importer", "fails", "", "component"},
		{"no component", "", "fails", "", "component"},
		{"no summary", "importer", " ", "", "summary"},
		{"only a full stop", "importer", ".", "", "summary"},
		{"the component twice", "importer", "Importer: fails", "", "repeat"},
	} {
		t.Run(one.name, func(t *testing.T) {
			got, err := bugTitle(one.component, one.summary)
			if got != one.want || (err != nil) != (one.err != "") || err != nil && !strings.Contains(err.Error(), one.err) {
				t.Errorf("got %q and %v, want %q and %q", got, err, one.want, one.err)
			}
		})
	}
}

func TestComponentOf(t *testing.T) {
	for title, want := range map[string]string{
		"importer: fails":            "importer",
		"web/api: fails: twice":      "web/api",
		"Invoice: the wrong address": "",
		"no colon":                   "",
		"two words: fails":           "",
		": fails":                    "",
	} {
		if got := componentOf(title); got != want {
			t.Errorf("%q: got %q, want %q", title, got, want)
		}
	}
}
