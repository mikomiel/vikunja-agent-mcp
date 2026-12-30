// Package plugin holds the skill that the server serves. Its directory is laid out as the root of a
// Claude Code plugin.
package plugin

import (
	"embed"
	"io/fs"
	"strings"
)

const root = "skills/vikunja-issues"

//go:embed skills/vikunja-issues
var files embed.FS

// Skill holds the files of the skill that explains how to work on issues with the tools, by their
// path in its directory. SKILL.md is the one to read first, and it names the other ones. The lines
// end with a line feed, also when Git wrote the files with the line ends of Windows before the build.
var Skill = load()

func load() map[string]string {
	texts := map[string]string{}
	err := fs.WalkDir(files, root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		text, err := files.ReadFile(path)
		texts[strings.TrimPrefix(path, root+"/")] = unixLines(string(text))
		return err
	})
	if err != nil {
		panic(err) // The files are a part of the program, so no user can cause this.
	}
	return texts
}

func unixLines(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }
