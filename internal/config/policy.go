package config

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
)

// Policy is the rules of an issue board. Labels.Allowed and Lanes.SeverityNeedsBug bind the writes in
// Project only; the other rules are the same in every project.
type Policy struct {
	// Project is the board of the board and bug tools when a call names none. Without it, the
	// pinned project is the board.
	Project string `toml:"project"`
	// Instructions come near the start of the ones that the server gives to clients, before most of its rules.
	Instructions string              `toml:"instructions"`
	Labels       Labels              `toml:"labels"`
	Lanes        Lanes               `toml:"lanes"`
	Claims       Claims              `toml:"claims"`
	Closing      Closing             `toml:"closing"`
	Attribution  Attribution         `toml:"attribution"`
	PullRequests PullRequests        `toml:"pull_requests"`
	Severities   map[string]Severity `toml:"severities"`
	Actors       map[string]Actor    `toml:"actors"`
}

type Labels struct {
	Bug      string `toml:"bug"`      // Marks a defect.
	Epic     string `toml:"epic"`     // Marks a container of other tasks, which is never ready work itself.
	Deferred string `toml:"deferred"` // Marks work that someone decided to defer.
	// Assessment marks, together with Bug, a finding that nobody has confirmed, which is not ready work.
	Assessment string `toml:"assessment"`
	// Waiting marks a task waiting for a person to answer a question.
	Waiting string `toml:"waiting"`
	// Allowed is the closed vocabulary of the board. Empty allows any label.
	Allowed []string `toml:"allowed"`
	// Immutable labels keep the description of a task, so its checklist is read-only. Such a label can
	// still be removed.
	Immutable []string `toml:"immutable"`
}

type Lanes struct {
	InProgress string   `toml:"in_progress"` // Where work happens. A task in it is not ready to be taken.
	Blocking   []string `toml:"blocking"`    // Other lanes whose tasks are not ready to be taken.
	// SeverityNeedsBug refuses a task without the bug label in the lane of a severity.
	SeverityNeedsBug bool `toml:"severity_needs_bug"`
}

type Claims struct {
	// QuietAfter is how long nothing has to happen to a task before a claim of it can be taken over.
	QuietAfter time.Duration `toml:"quiet_after"`
}

// Closing holds optional rules checked before closing a task. All are off by default.
type Closing struct {
	// RequireEvidence refuses to close a task without a comment or pull request.
	RequireEvidence bool `toml:"require_evidence"`
	// RequireChecklist refuses to close a task while any checklist item remains unchecked.
	// Bugs resolved as duplicate, notabug, wontfix or obsolete are exempt.
	RequireChecklist bool `toml:"require_checklist"`
	// ReviewLane moves completed tasks and resolved bugs into this lane instead of setting done,
	// and refuses direct moves into the closing lane.
	ReviewLane string `toml:"review_lane"`
}

// Attribution controls whether new comments and task descriptions include one line naming the actor.
// It is off by default.
type Attribution struct {
	// Enabled appends "Actor: <name>" to new comments (not claims or releases) and new task descriptions.
	Enabled bool `toml:"enabled"`
}

type Severity struct {
	Priority int    `toml:"priority"` // Vikunja's own priority, 1 to 5.
	Lane     string `toml:"lane"`     // The lane for a bug of this severity, if it has one.
}

type PullRequests struct {
	// Repositories that evidence may come from. Empty allows any repository.
	Repositories []string `toml:"repositories"`
}

// LoadPolicy reads the TOML file at path. Without a path, it returns the defaults.
func LoadPolicy(path string) (Policy, error) {
	policy := Policy{
		Labels: Labels{Bug: "bug", Epic: "epic", Deferred: "backlog", Assessment: "assessment", Waiting: "needs-answer"},
		Lanes:  Lanes{InProgress: "Doing"},
		Claims: Claims{QuietAfter: 24 * time.Hour},
	}
	if path == "" {
		return policy, policy.finish()
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return Policy{}, fmt.Errorf("read the config file: %w", err)
	}
	meta, err := toml.Decode(string(content), &policy)
	if err != nil {
		return Policy{}, fmt.Errorf("read the config file %s: %w", path, err)
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return Policy{}, fmt.Errorf("unknown key in the config file: %s", unknown[0])
	}
	var stated map[string]any
	if _, err := toml.Decode(string(content), &stated); err != nil {
		return Policy{}, fmt.Errorf("read the config file %s: %w", path, err)
	}
	name := blank("", stated)
	switch {
	case meta.IsDefined("severities") && len(policy.Severities) == 0:
		name = "severities"
	case meta.IsDefined("actors") && len(policy.Actors) == 0:
		name = "actors"
	}
	if name != "" {
		return Policy{}, fmt.Errorf("%s in the config file must not be empty", name)
	}
	return policy, policy.finish()
}

// blank names a text that the file states and leaves empty, which would switch a rule off unseen.
func blank(name string, value any) string {
	switch value := value.(type) {
	case string:
		if strings.TrimSpace(value) == "" {
			return name
		}
	case []any:
		for _, one := range value {
			if blank(name, one) != "" {
				return name
			}
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(value)) {
			if found := blank(strings.TrimPrefix(name+"."+key, "."), value[key]); found != "" {
				return found
			}
		}
	}
	return ""
}

func (p *Policy) finish() error {
	if p.Claims.QuietAfter < time.Minute { // A new claim needs a moment to assign and move its task.
		return fmt.Errorf("claims.quiet_after must be a time of at least one minute, such as '90m' or '24h'")
	}
	if p.Severities == nil {
		p.Severities = map[string]Severity{"P0": {Priority: 4}, "P1": {Priority: 3}, "P2": {Priority: 2}, "P3": {Priority: 1}}
	}
	named, taken := map[string]Severity{}, map[int]string{}
	for _, name := range slices.Sorted(maps.Keys(p.Severities)) {
		severity := p.Severities[name]
		if _, err := strconv.Atoi(strings.TrimSpace(name)); err == nil {
			return fmt.Errorf("the severity %s must not be a number: a number is a priority of Vikunja", name)
		}
		if severity.Priority < 1 || severity.Priority > 5 {
			return fmt.Errorf("severities.%s.priority must be a number from 1 to 5", name)
		}
		if other, used := taken[severity.Priority]; used {
			return fmt.Errorf("the severities %s and %s have the same priority", other, name)
		}
		taken[severity.Priority] = name
		if _, twice := named[strings.ToUpper(name)]; twice {
			return fmt.Errorf("the severity %s is there twice", strings.ToUpper(name))
		}
		named[strings.ToUpper(name)] = severity
	}
	p.Severities = named
	// With the title of one of these, ready_only would leave out every bug or list every assessment, and a
	// new bug cannot be deferred.
	for _, one := range []struct{ key, title string }{{"labels.bug", p.Labels.Bug}, {"labels.epic", p.Labels.Epic}, {"labels.deferred", p.Labels.Deferred}} {
		if values.FoldLabel(one.title) == values.FoldLabel(p.Labels.Assessment) {
			return fmt.Errorf("labels.assessment and %s must not have the same title, %q", one.key, one.title)
		}
	}
	// Then ready_only would leave out every bug as a container of other tasks.
	if values.FoldLabel(p.Labels.Bug) == values.FoldLabel(p.Labels.Epic) {
		return fmt.Errorf("labels.bug and labels.epic must not have the same title, %q", p.Labels.Bug)
	}
	for _, one := range []struct{ key, title string }{
		{"labels.bug", p.Labels.Bug},
		{"labels.epic", p.Labels.Epic},
		{"labels.deferred", p.Labels.Deferred},
		{"labels.assessment", p.Labels.Assessment},
	} {
		if values.FoldLabel(one.title) == values.FoldLabel(p.Labels.Waiting) {
			return fmt.Errorf("labels.waiting and %s must not have the same title, %q", one.key, one.title)
		}
	}
	if p.Closing.ReviewLane != "" {
		reviewKey := values.LaneKey(p.Closing.ReviewLane)
		if reviewKey == values.LaneKey(p.Lanes.InProgress) {
			return fmt.Errorf("closing.review_lane and lanes.in_progress must not match the same lane, %q", p.Closing.ReviewLane)
		}
		for _, name := range slices.Sorted(maps.Keys(p.Severities)) {
			if reviewKey == values.LaneKey(name) {
				return fmt.Errorf("closing.review_lane and severities.%s must not match the same lane, %q", name, p.Closing.ReviewLane)
			}
			if lane := p.Severities[name].Lane; lane != "" && reviewKey == values.LaneKey(lane) {
				return fmt.Errorf("closing.review_lane and severities.%s.lane must not match the same lane, %q", name, p.Closing.ReviewLane)
			}
		}
	}
	return nil
}

// LabelVocabularyWarning says which labels that the server attaches itself are missing in
// labels.allowed, so the calls that need them are refused, or "". A server without a board, or in
// read-only mode, has no such call.
func (p *Policy) LabelVocabularyWarning(s Settings) string {
	if len(p.Labels.Allowed) == 0 || s.ReadOnlyTools || p.Project == "" && s.PinnedProject == "" {
		return ""
	}
	var missing []string
	for _, one := range []struct{ key, title, refused string }{
		{"labels.bug", p.Labels.Bug, "vikunja_file_bug"},
		{"labels.assessment", p.Labels.Assessment, "vikunja_file_bug with assessment=true"},
		{"labels.waiting", p.Labels.Waiting, "vikunja_comment with kind=question, on a task without that label"},
	} {
		if !slices.ContainsFunc(p.Labels.Allowed, func(allowed string) bool {
			return values.FoldLabel(allowed) == values.FoldLabel(one.title)
		}) {
			missing = append(missing, fmt.Sprintf("%s (%q), so the board refuses %s", one.key, one.title, one.refused))
		}
	}
	if missing == nil {
		return ""
	}
	return "labels.allowed in the config file lacks " + strings.Join(missing, "; ")
}

// Priorities maps the name of each severity to its priority.
func (p *Policy) Priorities() map[string]int {
	priorities := map[string]int{}
	for name, severity := range p.Severities {
		priorities[name] = severity.Priority
	}
	return priorities
}
