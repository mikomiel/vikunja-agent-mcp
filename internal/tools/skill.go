package tools

import (
	"context"
	"regexp"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/plugin"
)

const skillURI = "skill://vikunja-issues/SKILL.md"

// skillHead reads the frontmatter of the skill. A test keeps both values plain, so that YAML reads
// them as they stand here.
var skillHead = regexp.MustCompile(`^---\nname: (.+)\ndescription: (.+)\n---\n`)

// addSkill serves the skill as a resource, which needs no token and nothing from Vikunja.
func addSkill(server *mcp.Server) {
	head := skillHead.FindStringSubmatch(plugin.Skill)
	server.AddResource(&mcp.Resource{
		URI: skillURI, Name: head[1], Description: head[2], MIMEType: "text/markdown", Size: int64(len(plugin.Skill)),
	}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{
			{URI: skillURI, MIMEType: "text/markdown", Text: plugin.Skill},
		}}, nil
	})
}
