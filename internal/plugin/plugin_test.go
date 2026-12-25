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
