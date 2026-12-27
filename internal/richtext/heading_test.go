package richtext_test

import (
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
)

func TestFirstHeading(t *testing.T) {
	for document, want := range map[string]string{
		"<h3>Handoff</h3><p>x</p>":                  "Handoff",
		"\n <h1> <strong>Hand</strong>off </h1>":    "Handoff",
		"<h3>Handoff":                               "Handoff",
		"<p></p><p><br></p><h3>Handoff</h3>":        "Handoff",
		"<div><h3>Handoff</h3></div>":               "Handoff",
		"<h3><script>Handoff</script></h3>":         "",
		"<h3>Handoff notes</h3>":                    "Handoff notes",
		"<p>Handoff</p>":                            "",
		"Note<h3>Handoff</h3>":                      "",
		"<blockquote><h3>Handoff</h3></blockquote>": "",
		"": "",
	} {
		if got := richtext.FirstHeading(document); got != want {
			t.Errorf("FirstHeading(%q) = %q, want %q", document, got, want)
		}
	}
}
