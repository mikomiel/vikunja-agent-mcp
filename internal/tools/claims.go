package tools

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// claimGrace is how long a claim counts before its task has to be assigned and in the lane for work in progress.
const claimGrace = time.Minute

// A claim and its end are ordinary comments. Only this whole form counts, as the reader sees it.
var (
	claimText = regexp.MustCompile(`^Claim\n+(.+) takes this task\. Reference: ([a-z2-7]{12})` +
		`(?:\n+(?:(?:(It takes over a task that nobody had claimed)|` +
		`(It takes over from) .+\. Reference: ([a-z2-7]{12}))(?:\. Assignees: ([1-9][0-9]*(?:, [1-9][0-9]*)*))?|` +
		`(?:(It continues the claim with the reference)|It replaces a claim that .+ left over\. Reference:) ([a-z2-7]{12})))?$`)
	releaseText = regexp.MustCompile(`^Release\n+This (ends|gives up) the claim with the reference ([a-z2-7]{12})\.?$`)
)

// How a claim ended.
const (
	claimLost     = "lost, because another claim was first"
	claimReplaced = "replaced"
	claimReleased = "released"
	claimGivenUp  = "given up"
)

// claim is a comment that takes a task. A worker who repeats a call can add a comment that continues it,
// with a reference of its own. All of them are one claim: the claim_id is the reference of the first, and
// what counts is its latest comment. The reference guards against mistakes and is no secret.
type claim struct {
	worker, ref, replaces string
	continues, takesOver  bool
	assigned              []int64 // Positive account ids recorded by a takeover.
	comment               vikunja.Comment
	before                time.Time // When the newest comment before it was written, as it was then.
	ended                 string    // Why it does not hold, or nothing.
	over                  *claim    // The one that it replaced.
	first                 *claim    // Of the same claim.
	now                   *claim    // On the first only: the latest that was not given up.
}

// parseIDs parses a comma-space list of positive account ids into a sorted, deduplicated slice.
func parseIDs(raw string) ([]int64, bool) {
	if raw == "" {
		return nil, true
	}
	parts := strings.Split(raw, ", ")
	ids := make([]int64, len(parts))
	for i, part := range parts {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			return nil, false
		}
		ids[i] = id
	}
	slices.Sort(ids)
	return slices.Compact(ids), true
}

// readRecord reads a comment as a claim, or as the end of the claim with the reference ref.
func readRecord(stored string) (made *claim, ref, ended string) {
	if title := richtext.FirstHeading(stored); title != "Claim" && title != "Release" {
		return nil, "", ""
	}
	shown := strings.Join(richtext.HeadedParagraphs(stored), "\n")
	if parts := claimText.FindStringSubmatch(shown); parts != nil {
		assigned, ok := parseIDs(parts[6])
		if !ok || !fitsWorker(parts[1]) {
			return nil, "", ""
		}
		return &claim{worker: parts[1], ref: parts[2], replaces: parts[5] + parts[8], continues: parts[7] != "",
			takesOver: parts[3]+parts[4] != "", assigned: assigned}, "", ""
	}
	if parts := releaseText.FindStringSubmatch(shown); parts != nil {
		return nil, parts[2], map[string]string{"ends": claimReleased, "gives up": claimGivenUp}[parts[1]]
	}
	return nil, "", ""
}

// claims is what the comments of a task say: every claim by its reference, and the one that nobody ended.
type claims struct {
	holder *claim
	byRef  map[string]*claim
	newest time.Time // When the last comment was written or changed.
}

// foldClaims goes through the comments by their id. Vikunja locks the task for each new comment, so an id
// that is lower was there before. That is how it works since 2.8.0, and no promise of its API.
func foldClaims(comments []vikunja.Comment) claims {
	found := claims{byRef: map[string]*claim{}}
	byID := slices.SortedFunc(slices.Values(comments), func(a, b vikunja.Comment) int { return cmp.Compare(a.ID, b.ID) })
	for at, comment := range byID {
		for _, stamp := range []string{comment.Created, comment.Updated} {
			if at, _ := time.Parse(time.RFC3339, stamp); at.After(found.newest) {
				found.newest = at
			}
		}
		made, ref, ended := readRecord(comment.Comment)
		if made != nil && found.byRef[made.ref] == nil {
			made.comment, made.before, found.byRef[made.ref] = comment, newestUntil(byID[:at], comment.Created), made
			found.add(made)
		} else if one := found.byRef[ref]; one != nil {
			if ended == claimReleased {
				one = one.first.now // Any reference of a claim releases all of it.
			}
			if one.ended != "" && one.ended != claimReplaced {
				continue
			}
			one.ended = ended
			if ended == claimGivenUp && one == one.first.now {
				prev := one.over
				for prev != nil && prev.ended == claimGivenUp {
					prev = prev.over
				}
				if prev != nil && prev.first == one.first {
					one.first.now = prev
				}
			}
			if one == found.holder {
				found.holder = nil
				// A claim that did not go through leaves things as they were before it.
				old := one.over
				for old != nil && old.ended == claimGivenUp { // It was given up after this one had replaced it.
					old = old.over
				}
				if ended == claimGivenUp && old != nil && old.ended == claimReplaced {
					old.ended, found.holder, old.first.now = "", old, old
				}
			}
		}
	}
	return found
}

// newestUntil is when the last of these comments was written or changed. A lower id was committed before
// until, so its created time always counts; updated leaves out edits that came later than until.
func newestUntil(comments []vikunja.Comment, until string) (newest time.Time) {
	end, _ := time.Parse(time.RFC3339, until)
	for _, comment := range comments {
		if at, _ := time.Parse(time.RFC3339, comment.Created); at.After(newest) {
			newest = at
		}
		if at, _ := time.Parse(time.RFC3339, comment.Updated); at.After(newest) && !at.After(end) {
			newest = at
		}
	}
	return newest
}

// early reports that a claim was written less than quiet after another comment, too early to take over.
func (c *claim) early(quiet time.Duration) bool {
	made, err := time.Parse(time.RFC3339, c.comment.Created)
	return err == nil && !c.before.IsZero() && made.Sub(c.before) < quiet
}

func (c *claims) add(made *claim) {
	made.first, made.now = made, made
	if old := c.holder; old != nil {
		// Only a claim that names the holder replaces it, so a wrong reference takes nothing from anybody.
		if old.ref != made.replaces {
			made.ended = claimLost
			return
		}
		old.ended, made.over = claimReplaced, old
		if made.continues && made.account().ID == old.account().ID {
			made.first, old.first.now = old.first, made
		}
	}
	c.holder = made
}

// inForce reports whether somebody still works under a claim that nobody ended. Otherwise it is left over.
func (c *claim) inForce(s *board.Session, task vikunja.Task) bool {
	if task.Done {
		return false
	}
	if made, _ := time.Parse(time.RFC3339, c.comment.Created); s.Now().Sub(made) < claimGrace {
		return true
	}
	lane := laneTitle(task)
	return has(task, c.account().ID) && (lane == "" || s.InProgress(lane))
}

func (c *claim) account() vikunja.User { return *cmp.Or(c.comment.Author, new(vikunja.User)) }

func has(task vikunja.Task, account int64) bool {
	return slices.ContainsFunc(task.Assignees, func(one vikunja.User) bool { return one.ID == account })
}

// laneTitle is the lane of a task that was read alone, or nothing when it is not known.
func laneTitle(task vikunja.Task) string {
	if len(task.Buckets) == 0 {
		return ""
	}
	return task.Buckets[0].Title
}

// shownClaim says who has a task. It leaves the reference out, so that nobody takes it for their own.
type shownClaim struct {
	Worker  string  `json:"worker"`
	Account string  `json:"account"`
	Created *string `json:"created"`
}

func (c *claim) show() *shownClaim {
	return &shownClaim{c.worker, c.account().Username, date(c.comment.Created)}
}
