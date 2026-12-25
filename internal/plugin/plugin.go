// Package plugin holds the skill that the server serves. Its directory is laid out as the root of a
// Claude Code plugin.
package plugin

import _ "embed"

// Skill is the SKILL.md that explains how to work on issues with the tools.
//
//go:embed skills/vikunja-issues/SKILL.md
var Skill string
