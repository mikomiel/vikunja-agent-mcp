// Package plugin holds the skill that the server serves. Its directory is laid out as the root of a
// Claude Code plugin.
package plugin

import (
	_ "embed"
	"strings"
)

//go:embed skills/vikunja-issues/SKILL.md
var file string

// Skill is the SKILL.md that explains how to work on issues with the tools. Its lines end with a line
// feed, also when Git wrote the file with the line ends of Windows before the build.
var Skill = unixLines(file)

func unixLines(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }
