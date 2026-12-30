package tools

import (
	"context"
	"regexp"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mikomiel/vikunja-agent-mcp/internal/plugin"
)

const (
	skillRoot = "skill://vikunja-issues/"
	skillURI  = skillRoot + "SKILL.md"
)

// skillHead reads the frontmatter of SKILL.md, and referenceHead the heading and the first line of
// every other file. Tests keep the values plain, so that YAML reads those of SKILL.md as they stand.
var (
	skillHead     = regexp.MustCompile(`^---\nname: (.+)\ndescription: (.+)\n---\n`)
	referenceHead = regexp.MustCompile(`^# .+\n\n(.+)\n`)
)

// addSkill serves each file of the skill as a resource, which needs no token and nothing from Vikunja.
// The order of the map does not matter: the SDK lists resources sorted by URI.
func addSkill(server *mcp.Server) {
	for path, text := range plugin.Skill {
		one := mcp.Resource{URI: skillRoot + path, Name: path, MIMEType: "text/markdown", Size: int64(len(text))}
		if one.URI == skillURI {
			head := skillHead.FindStringSubmatch(text)
			one.Name, one.Description = head[1], head[2]
		} else {
			one.Description = referenceHead.FindStringSubmatch(text)[1]
		}
		server.AddResource(&one, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{
				{URI: one.URI, MIMEType: one.MIMEType, Text: text},
			}}, nil
		})
	}
}
