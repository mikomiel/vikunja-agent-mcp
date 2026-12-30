package tools_test

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/plugin"
)

// Agents find the skill through the instructions and read its files as resources. Skill loaders read
// the frontmatter of SKILL.md as YAML, so both fields have to be plain.
func TestTheSkillIsServedAsResources(t *testing.T) {
	const root = "skill://vikunja-issues/"
	session := connected(t, nil, http.NotFound)
	start := session.InitializeResult()
	if got := start.Capabilities.Resources; got == nil || got.ListChanged {
		t.Errorf("the resources capability is %+v, want one without listChanged", got)
	}
	if !strings.Contains(start.Instructions, root+"SKILL.md") {
		t.Errorf("the instructions %q do not name the skill", start.Instructions)
	}
	listed, err := session.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Resources) != len(plugin.Skill) {
		t.Errorf("%d resources, want one for each of the %d files", len(listed.Resources), len(plugin.Skill))
	}
	plain := regexp.MustCompile(`^[A-Z][^:#]*\.$`)
	for _, one := range listed.Resources {
		path := strings.TrimPrefix(one.URI, root)
		text, ok := plugin.Skill[path]
		if !ok || one.MIMEType != "text/markdown" || one.Size != int64(len(text)) {
			t.Errorf("the resource %+v is not a file of the skill with %d bytes", one, len(text))
		}
		read, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: one.URI})
		if err != nil {
			t.Fatal(err)
		}
		if len(read.Contents) != 1 || read.Contents[0].Text != text || read.Contents[0].URI != one.URI {
			t.Errorf("the resource %s is not the file", one.URI)
		}
		name, head := path, fmt.Sprintf("\n\n%s\n", one.Description)
		if path == "SKILL.md" {
			name, head = "vikunja-issues", fmt.Sprintf("---\nname: vikunja-issues\ndescription: %s\n---\n", one.Description)
		}
		if one.Name != name || !strings.Contains(text, head) || !plain.MatchString(one.Description) {
			t.Errorf("%s has the name %q and the description %q, want plain text of the file", path, one.Name, one.Description)
		}
	}
}

// Agents follow the skill to the letter, so a tool that it names has to exist without admin tools.
func TestTheSkillNamesOnlyToolsThatExist(t *testing.T) {
	listed, err := connected(t, nil, http.NotFound).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, tool := range listed.Tools {
		known[tool.Name] = true
	}
	for path, text := range plugin.Skill {
		named := regexp.MustCompile(`vikunja_[a-z_]+`).FindAllString(text, -1)
		if len(named) == 0 {
			t.Errorf("%s names no tool", path)
		}
		for _, name := range named {
			if !known[name] {
				t.Errorf("%s names %s, which the server does not offer", path, name)
			}
		}
		if lines := strings.Count(text, "\n"); lines > 120 {
			t.Errorf("%s has %d lines, want at most 120", path, lines)
		}
	}
}

// An agent that follows the skill must not file a defect twice, also after a lost reply, or make a
// task where nobody on the board sees it. An agent can stop after SKILL.md, so the rules stand there.
func TestTheSkillKeepsTasksFromGettingLost(t *testing.T) {
	// A dot matches no line break, so both words of a pair stand in one rule.
	for _, rule := range []string{
		"maybe_made.*vikunja_list_tasks", "vikunja_create_task.*`project`", "Search with `vikunja_find_duplicates`",
	} {
		if !regexp.MustCompile(rule).MatchString(plugin.Skill["SKILL.md"]) {
			t.Errorf("no line of SKILL.md matches %q", rule)
		}
	}
}
