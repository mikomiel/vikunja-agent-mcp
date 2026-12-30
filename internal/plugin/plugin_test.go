package plugin

import (
	"path"
	"regexp"
	"strings"
	"testing"
)

// The server reads the head of each file when it starts, so a build from a checkout with the line
// ends of Windows has to hold the same text.
func TestTheSkillIsTheSameFromACheckoutOnWindows(t *testing.T) {
	for name, text := range Skill {
		if got := unixLines(strings.ReplaceAll(text, "\n", "\r\n")); got != text || strings.Contains(got, "\r") {
			t.Errorf("%s begins with %q, want %q", name, got[:40], text[:40])
		}
	}
}

// The Claude Code plugin gives these files to users. There, a skill can run commands: from a line
// with "!`", from a block that opens with "```!", or from keys such as hooks and allowed-tools in
// the head of SKILL.md.
func TestTheSkillRunsNoCommand(t *testing.T) {
	main := Skill["SKILL.md"]
	head, _, ok := strings.Cut(strings.TrimPrefix(main, "---\n"), "\n---\n")
	if !strings.HasPrefix(main, "---\n") || !ok {
		t.Fatal("SKILL.md has to begin with a head between two lines of ---")
	}
	for _, line := range strings.Split(head, "\n") {
		if !strings.HasPrefix(line, "name: ") && !strings.HasPrefix(line, "description: ") {
			t.Errorf("the head may hold only name and description, got %q", line)
		}
	}
	for name, text := range Skill {
		for _, mark := range []string{"!`", "```!"} {
			if strings.Contains(text, mark) {
				t.Errorf("%s holds %q, which Claude Code can run as a command", name, mark)
			}
		}
	}
}

// An agent reads SKILL.md first and gets only these files, so every link has to lead to one of them,
// and SKILL.md has to name each one. A client that shows no list of files has no other way to them.
func TestTheLinksOfTheSkillLeadToItsFiles(t *testing.T) {
	link := regexp.MustCompile(`\]\(([^)#]*)(#[^)]*)?\)`)
	named := map[string]bool{"SKILL.md": true}
	for name, text := range Skill {
		for _, found := range link.FindAllStringSubmatch(text, -1) {
			target := name
			if found[1] != "" {
				target = path.Join(path.Dir(name), found[1])
			}
			linked, ok := Skill[target]
			if !ok {
				t.Errorf("%s links to %s, which is not a file of the skill", name, found[1])
			}
			if found[2] != "" && !strings.Contains(anchors(linked), found[2]+"\n") {
				t.Errorf("%s links to %s, which has no heading %s", name, target, found[2])
			}
			if name == "SKILL.md" {
				named[target] = true
			}
		}
	}
	for name := range Skill {
		if !named[name] {
			t.Errorf("SKILL.md does not link to %s", name)
		}
	}
}

// anchors gives the links to the headings of a text, one on a line. The headings hold only letters
// and spaces.
func anchors(text string) string {
	var found strings.Builder
	for _, one := range regexp.MustCompile(`(?m)^#+ (.+)$`).FindAllStringSubmatch(text, -1) {
		found.WriteString("#" + strings.ReplaceAll(strings.ToLower(one[1]), " ", "-") + "\n")
	}
	return found.String()
}
