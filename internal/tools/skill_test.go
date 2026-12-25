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

// Agents find the skill through the instructions and read it as a resource. Skill loaders read its
// frontmatter as YAML, so both fields have to be plain.
func TestTheSkillIsAResource(t *testing.T) {
	const uri = "skill://vikunja-issues/SKILL.md"
	session := connected(t, nil, http.NotFound)
	start := session.InitializeResult()
	if got := start.Capabilities.Resources; got == nil || got.ListChanged {
		t.Errorf("the resources capability is %+v, want one without listChanged", got)
	}
	if !strings.Contains(start.Instructions, uri) {
		t.Errorf("the instructions %q do not name the skill", start.Instructions)
	}
	listed, err := session.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Resources) != 1 {
		t.Fatalf("%d resources, want one", len(listed.Resources))
	}
	one := listed.Resources[0]
	if one.URI != uri || one.MIMEType != "text/markdown" || one.Size != int64(len(plugin.Skill)) {
		t.Errorf("the resource is %+v, want %s with %d bytes", one, uri, len(plugin.Skill))
	}
	read, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Contents) != 1 || read.Contents[0].Text != plugin.Skill {
		t.Error("the resource is not the file")
	}
	head := fmt.Sprintf("---\nname: vikunja-issues\ndescription: %s\n---\n", one.Description)
	if one.Name != "vikunja-issues" || !strings.HasPrefix(plugin.Skill, head) ||
		!regexp.MustCompile(`^[A-Z][^:#]*\.$`).MatchString(one.Description) {
		t.Errorf("the name is %q and the description %q, want the two plain fields of the file", one.Name, one.Description)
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
	named := regexp.MustCompile(`vikunja_[a-z_]+`).FindAllString(plugin.Skill, -1)
	if len(named) == 0 {
		t.Error("the skill names no tool")
	}
	for _, name := range named {
		if !known[name] {
			t.Errorf("the skill names %s, which the server does not offer", name)
		}
	}
	if lines := strings.Count(plugin.Skill, "\n"); lines > 120 {
		t.Errorf("the skill has %d lines, want at most 120", lines)
	}
}

// An agent that follows the skill must not file a defect twice after a lost reply, or make a task
// where nobody on the board sees it.
func TestTheSkillKeepsTasksFromGettingLost(t *testing.T) {
	// A dot matches no line break, so both words of a pair stand in one rule.
	for _, rule := range []string{"maybe_made.*vikunja_list_tasks", "vikunja_create_task.*`project`"} {
		if !regexp.MustCompile(rule).MatchString(plugin.Skill) {
			t.Errorf("no line of the skill matches %q", rule)
		}
	}
}
