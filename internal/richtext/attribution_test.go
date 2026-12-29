package richtext_test

import (
	"strings"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
)

func TestWithActor(t *testing.T) {
	huge := "<p>" + strings.Repeat("a", 4*(256<<10)+10) + "</p>"
	for _, tc := range []struct {
		name     string
		newHTML  string
		prevHTML string
		actor    string
		want     string
	}{
		{"new body", "<p>Hello</p>", "", "alex", "<p>Hello</p><p>Actor: alex</p>"},
		{"empty body", "", "", "alex", ""},
		{"whitespace body", "   \n  ", "<p>Old</p><p>Actor: alex</p>", "sam", "   \n  "},
		{"blank actor", "<p>Hello</p>", "", "   ", "<p>Hello</p>"},
		{"collapses whitespace and escapes html", "<p>Hello</p>", "", "  bot\n<one>&two  ", "<p>Hello</p><p>Actor: bot &lt;one&gt;&amp;two</p>"},
		{"keeps existing actor in new html", "<p>Updated</p><p>Actor: alex</p>", "<p>Old</p><p>Actor: alex</p>", "sam", "<p>Updated</p><p>Actor: alex</p>"},
		{"keeps caller actor line without duplicate", "<p>Updated</p><p>Actor: sam</p>", "", "alex", "<p>Updated</p><p>Actor: sam</p>"},
		{"keeps formatted actor line without duplicate", "<p>Updated</p><p><em>Actor: alex</em></p>", "", "sam", "<p>Updated</p><p><em>Actor: alex</em></p>"},
		{"preserves earlier actor when edit drops footer", "<p>Updated</p>", "<p>Old</p><p>Actor: alex</p>", "sam", "<p>Updated</p><p>Actor: alex</p>"},
		{"preserves earlier actor in middle of html", "<p>Updated</p>", "<p>Actor: alex</p><p>Notes added in web UI</p>", "sam", "<p>Updated</p><p>Actor: alex</p>"},
		{"preserves earlier actor with split emphasis", "<p>Updated</p>", "<p>Old</p><p><em>Actor:</em> alex</p>", "sam", "<p>Updated</p><p>Actor: alex</p>"},
		{"ignores quoted actor", "<p>Reply</p><blockquote><p>Actor: bob</p></blockquote>", "", "alex", "<p>Reply</p><blockquote><p>Actor: bob</p></blockquote><p>Actor: alex</p>"},
		{"ignores preformatted actor", "<p>Log</p><pre><code>Actor: bob</code></pre>", "", "alex", "<p>Log</p><pre><code>Actor: bob</code></pre><p>Actor: alex</p>"},
		{"ignores inline code actor paragraph", "<p><code>Actor: bob</code></p>", "", "alex", "<p><code>Actor: bob</code></p><p>Actor: alex</p>"},
		{"ignores inline prose mention", "<p>Reported by Actor: bob</p>", "", "alex", "<p>Reported by Actor: bob</p><p>Actor: alex</p>"},
		{"ignores multiline paragraph", "<p>Actor: bob<br>more text</p>", "", "alex", "<p>Actor: bob<br>more text</p><p>Actor: alex</p>"},
		{"ignores raw newline paragraph", "<p>Actor: bob\nmore text</p>", "", "alex", "<p>Actor: bob\nmore text</p><p>Actor: alex</p>"},
		{"ignores heading", "<h3>Actor: bob</h3><p>Body</p>", "", "alex", "<h3>Actor: bob</h3><p>Body</p><p>Actor: alex</p>"},
		{"ignores blank actor line", "<p>Actor:   </p>", "", "alex", "<p>Actor:   </p><p>Actor: alex</p>"},
		{"skips oversized new html", huge, "", "alex", huge},
		{"skips oversized previous html", "<p>Updated</p>", huge + "<p>Actor: alex</p>", "sam", "<p>Updated</p><p>Actor: sam</p>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := richtext.WithActor(tc.newHTML, tc.prevHTML, tc.actor); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWithActorRoundTrip(t *testing.T) {
	first := richtext.WithActor(richtext.ToHTML("Initial task"), "", "bot_alex")
	markdown := richtext.ToMarkdown(first)
	edited := richtext.WriteOver(first, markdown+"\n\nMore details")
	second := richtext.WithActor(edited, first, "bot_sam")
	if count := strings.Count(second, "Actor: "); count != 1 {
		t.Fatalf("expected 1 attribution line, got %d in %q", count, second)
	}
	if !strings.Contains(second, "<p>Actor: bot_alex</p>") {
		t.Fatalf("expected original actor to remain, got %q", second)
	}
}

func TestStripActor(t *testing.T) {
	huge := "<p>Body</p><p>Actor: alex</p>" + strings.Repeat("x", 4*(256<<10)+10)
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"no attribution untouched", "<p>Row &amp; column</p>", "<p>Row &amp; column</p>"},
		{"trailing attribution", "<p>Importer crashes</p><p>Actor: alex</p>", "<p>Importer crashes</p>"},
		{"multiple attributions", "<p>Actor: alex</p><p>Body</p><p><em>Actor: sam</em></p>", "<p>Body</p>"},
		{"only attribution", "<p>Actor: alex</p>", ""},
		{"split emphasis", "<p>Body</p><p><em>Actor:</em> alex</p>", "<p>Body</p>"},
		{"keeps quoted actor", "<p>Body</p><blockquote><p>Actor: alex</p></blockquote>", "<p>Body</p><blockquote><p>Actor: alex</p></blockquote>"},
		{"keeps code block actor", "<p>Body</p><pre><code>Actor: alex</code></pre>", "<p>Body</p><pre><code>Actor: alex</code></pre>"},
		{"keeps inline code actor", "<p><code>Actor: alex</code></p>", "<p><code>Actor: alex</code></p>"},
		{"keeps inline prose", "<p>Reported by Actor: alex today</p>", "<p>Reported by Actor: alex today</p>"},
		{"keeps multiline paragraph", "<p>Actor: alex<br>second line</p>", "<p>Actor: alex<br>second line</p>"},
		{"skips oversized html", huge, huge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := richtext.StripActor(tc.in); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
