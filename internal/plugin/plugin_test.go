package plugin

import (
	"strings"
	"testing"
)

// The server reads the head of the skill when it starts, so a build from a checkout with the line
// ends of Windows has to hold the same text.
func TestTheSkillIsTheSameFromACheckoutOnWindows(t *testing.T) {
	if got := unixLines(strings.ReplaceAll(Skill, "\n", "\r\n")); got != Skill || strings.Contains(got, "\r") {
		t.Errorf("the text begins with %q, want %q", got[:40], Skill[:40])
	}
}

// The Claude Code plugin gives this file to users. There, a skill can run commands: from a line with
// "!`", from a block that opens with "```!", or from keys such as hooks and allowed-tools in its head.
func TestTheSkillRunsNoCommand(t *testing.T) {
	head, body, ok := strings.Cut(strings.TrimPrefix(Skill, "---\n"), "\n---\n")
	if !strings.HasPrefix(Skill, "---\n") || !ok || strings.Contains(Skill, "\r") {
		t.Fatal("the skill has to begin with a head between two lines of ---, with plain line ends")
	}
	for _, line := range strings.Split(head, "\n") {
		if !strings.HasPrefix(line, "name: ") && !strings.HasPrefix(line, "description: ") {
			t.Errorf("the head may hold only name and description, got %q", line)
		}
	}
	for _, mark := range []string{"!`", "```!"} {
		if strings.Contains(head, mark) || strings.Contains(body, mark) {
			t.Errorf("the skill holds %q, which Claude Code can run as a command", mark)
		}
	}
}
