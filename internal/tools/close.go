package tools

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/v2/extension"
	"github.com/yuin/goldmark/v2/parser"
	gohtml "github.com/yuin/goldmark/v2/renderer/html"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// CloseConfigError reports a configuration or input validation error returned by CloseFromCI
// before any Vikunja API request is made.
type CloseConfigError struct {
	cause error
}

func (e *CloseConfigError) Error() string { return e.cause.Error() }
func (e *CloseConfigError) Unwrap() error { return e.cause }

// CloseOptions configures CloseFromCI.
type CloseOptions struct {
	Tasks   []string
	PR      string
	Comment string
	Actor   string
	Force   bool
}

// CloseReport summarizes the result of closing tasks referenced by a merged pull request.
type CloseReport struct {
	OK    bool               `json:"ok"`
	PR    string             `json:"pr"`
	Tasks []CloseTaskOutcome `json:"tasks"`
	Note  string             `json:"note,omitempty"`
}

// CloseTaskOutcome records the outcome for one task reference passed to CloseFromCI.
type CloseTaskOutcome struct {
	Ref        string `json:"ref"`
	Identifier string `json:"identifier,omitempty"`
	TaskID     int64  `json:"task_id,omitzero"`
	Kind       string `json:"kind,omitempty"`
	Status     string `json:"status"`
	Changed    bool   `json:"changed"`
	Done       bool   `json:"done"`
	CommentID  int64  `json:"comment_id,omitzero"`
	Message    string `json:"message,omitempty"`
	Note       string `json:"note,omitempty"`
	Error      string `json:"error,omitempty"`
}

var (
	closingKeywordPattern = regexp.MustCompile(`^[ \t]*(?i:closes|close|closed|fixes|fix|fixed)(?::[ \t]*|[ \t]+)`)
	closingTaskRefPattern = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]*-[0-9]{1,18})`)
)

// MaxClosingRefs is how many tasks one pull request body may close. A stranger may have written it.
const MaxClosingRefs = 20

// deepLine is a line that opens more than 100 lists or quotations. The parser goes through all of them
// again for each line that follows.
var deepLine = regexp.MustCompile(`(?m)^(?:[ \t]*(?:>|\[\^[^\]\n]+\]:|(?:[-*+]|[0-9]{1,9}[.)])[ \t])){101}`)

// The Markdown of a forge, without tables: the parser fills short rows with cells, so a small body
// could take gigabytes of memory. Raw HTML stays HTML, because a browser decides what it hides.
var (
	bodyParser = parser.New(parser.WithExtensions(
		extension.NewStrikethroughParser(), extension.NewTaskListItemParser(), extension.NewFootnoteParser(),
	))
	bodyHTML = gohtml.New(gohtml.WithUnsafe(), gohtml.WithHardWraps(), gohtml.WithExtensions(
		extension.NewStrikethroughHTMLRenderer(), extension.NewTaskListItemHTMLRenderer(), extension.NewFootnoteHTMLRenderer(),
	))
)

// ParseClosingTaskRefs extracts deduplicated prefixed Vikunja task references (such as DEMO-12)
// from the closing lines that a reader of a pull request body sees. It ignores bare issue numbers
// such as #12, and multi-hyphen identifiers such as CVE-2026-1234 or foo-bar-12.
// The error is for a body that is nested too deeply to read.
func ParseClosingTaskRefs(body string) ([]string, error) {
	text, err := shownText(body)
	if err != nil {
		return nil, err
	}
	var refs []string
	for line := range strings.SplitSeq(text, "\n") {
		refs = append(refs, parseClosingLine(line)...)
	}
	return dedupeTaskRefs(refs), nil
}

var errDeepBody = errors.New("the pull request body has too many lists, quotations or HTML elements inside each other")

// maxPage is the size of the HTML of a body: 8 times the longest body. Ordinary text grows less, but
// each reference to a link repeats its address, so a small body could fill the memory.
const maxPage = 2 << 20

var errLargePage = errors.New("the pull request body repeats too many links or footnotes")

type pageBuffer struct{ bytes.Buffer }

func (b *pageBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxPage {
		return 0, errLargePage
	}
	return b.Buffer.Write(p)
}

// shownText is the plain text of the paragraphs, headings and bulleted items of a body, one line for
// each that a reader sees. A forge breaks a line at each line end of a pull request body.
func shownText(body string) (string, error) {
	src := []byte(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body))
	if deepLine.Match(src) {
		return "", errDeepBody
	}
	var page pageBuffer
	if err := bodyHTML.Render(&page, src, bodyParser.Parse(src)); err != nil {
		return "", err
	}
	nodes, err := html.ParseFragment(&page, &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return "", errDeepBody // html has no other error for a text in memory
	}
	var b strings.Builder
	for _, n := range nodes {
		writeShown(&b, n)
	}
	// A comment without an end is text, but its author did not mean to show the rest.
	shown, _, _ := strings.Cut(b.String(), "<!--")
	return shown, nil
}

func writeShown(b *strings.Builder, n *html.Node) {
	switch {
	case n.Type == html.TextNode:
		b.WriteString(strings.ReplaceAll(n.Data, "\n", " ")) // HTML breaks a line with a tag only
	case n.Type != html.ElementNode:
	case n.DataAtom == atom.Br:
		b.WriteByte('\n')
	case len(n.Attr) == 0 && slices.Contains(shownBlocks, n.DataAtom):
		b.WriteByte('\n')
		for c := range n.ChildNodes() {
			writeShown(b, c)
		}
		b.WriteByte('\n')
	case slices.Contains(otherBlocks, n.DataAtom):
		b.WriteString("\n\uFFFD\n") // What stands in it does not count, and the text after it is a new line.
	default:
		b.WriteRune(utf8.RuneError) // no closing line goes on across code, a link or a quotation
	}
}

var shownBlocks = []atom.Atom{atom.P, atom.Ul, atom.Li, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6}

// otherBlocks are the elements that a browser also puts on lines of their own.
var otherBlocks = slices.Concat(shownBlocks, []atom.Atom{atom.Div, atom.Details, atom.Blockquote, atom.Pre, atom.Table, atom.Hr, atom.Ol})

func parseClosingLine(line string) []string {
	loc := closingKeywordPattern.FindStringIndex(line)
	if loc == nil {
		return nil
	}
	rest := line[loc[1]:]
	var refs []string
	for {
		match := closingTaskRefPattern.FindString(rest)
		if match == "" {
			return refs
		}
		after := rest[len(match):]
		if !validClosingRefEnd(after) {
			return refs
		}
		refs = append(refs, match)
		if after == "" {
			return refs
		}
		next, ok := consumeClosingSep(after)
		if !ok {
			return refs
		}
		rest = next
	}
}

func validClosingRefEnd(after string) bool {
	if after == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(after)
	switch {
	case r == ',' || r == ' ' || r == '\t':
		return true
	case r == '.':
		// Accept a sentence-ending period only at the end of the line.
		return strings.Trim(after[1:], " \t") == ""
	default:
		return false
	}
}

func consumeClosingSep(after string) (string, bool) {
	i := 0
	for i < len(after) && (after[i] == ' ' || after[i] == '\t' || after[i] == ',') {
		i++
	}
	if i == 0 {
		return "", false
	}
	rest := after[i:]
	if len(rest) >= 4 && strings.EqualFold(rest[:3], "and") {
		r, _ := utf8.DecodeRuneInString(rest[3:])
		if r == ' ' || r == '\t' {
			j := 3
			for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t') {
				j++
			}
			return rest[j:], true
		}
	}
	return rest, true
}

func dedupeTaskRefs(raw []string) []string {
	var (
		out  []string
		seen = map[string]bool{}
	)
	for _, ref := range raw {
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	return out
}

func tokenScrubber(actors *config.Actors, settings config.Settings) func(string) string {
	seen := map[string]bool{}
	var values []string
	add := func(v string) {
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		values = append(values, v)
	}
	if actors != nil {
		for _, tok := range actors.Tokens() {
			add(tok.Value)
		}
	}
	add(settings.AuthToken)
	for _, header := range settings.Headers {
		for _, form := range header.Forms() {
			add(form)
		}
	}
	slices.SortFunc(values, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b))
	})
	return func(text string) string {
		for _, secret := range values {
			text = strings.ReplaceAll(text, secret, "[token]")
		}
		return text
	}
}

func closeConfigErr(scrub func(string) string, err error) error {
	return &CloseConfigError{cause: errors.New(scrub(err.Error()))}
}

// isTaskNotVisible reports whether err proves the referenced task is not visible to this account.
// HTTP 404/403 only counts on task-read routes so misconfigured base URLs (e.g., /projects 404)
// and write refusals still fail loudly. So does a 403 that a proxy in front of Vikunja can have sent.
func isTaskNotVisible(err error) bool {
	if code := codeOf(err); code == board.NotFound || code == board.OutOfScope {
		return true
	}
	failed, ok := errors.AsType[*vikunja.Error](err)
	if !ok || failed.Foreign || (failed.Status != http.StatusNotFound && failed.Status != http.StatusForbidden) {
		return false
	}
	return failed.Route.Method == http.MethodGet &&
		(failed.Route.Permission == vikunja.ReadTask.Permission || failed.Route.Permission == vikunja.ReadTaskIndex.Permission)
}

// commentHasPR reports whether plain comment text contains "PR: <pr>" (or a pull request URL
// normalizing to pr) with strict token boundaries.
func commentHasPR(plain, pr string) bool {
	const prefix = "PR: "
	offset := 0
	for offset <= len(plain)-len(prefix) {
		idx := strings.Index(plain[offset:], prefix)
		if idx < 0 {
			return false
		}
		start := offset + idx
		leftOK := true
		if start > 0 {
			prev, _ := utf8.DecodeLastRuneInString(plain[:start])
			leftOK = !(unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '_' || prev == '-')
		}
		rest := plain[start+len(prefix):]
		if leftOK {
			if strings.HasPrefix(rest, pr) {
				if rightOKForPRRef(rest[len(pr):]) {
					return true
				}
			} else if strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") {
				token := prURLToken(rest)
				if parts := pullRequestURL.FindStringSubmatch(token); parts != nil && parts[1]+"#"+parts[2] == pr {
					return true
				}
			}
		}
		offset = start + len(prefix)
	}
	return false
}

func rightOKForPRRef(after string) bool {
	if after == "" {
		return true
	}
	next, _ := utf8.DecodeRuneInString(after)
	return !(unicode.IsLetter(next) || unicode.IsDigit(next) || next == '_' || next == '#' || next == '-')
}

func prURLToken(s string) string {
	end := len(s)
	for i, r := range s {
		if unicode.IsSpace(r) || strings.ContainsRune(")]>,;\"'", r) {
			end = i
			break
		}
	}
	return strings.TrimRight(s[:end], ".")
}

// CloseFromCI closes tasks referenced by a merged pull request while preserving idempotency,
// repeating-task safety, and board closing rules.
func CloseFromCI(ctx context.Context, backend Backend, opts CloseOptions) (CloseReport, error) {
	scrub := tokenScrubber(backend.Actors, backend.Settings)
	if backend.Settings.ReadOnlyTools {
		return CloseReport{}, closeConfigErr(scrub, errors.New("VIKUNJA_MCP_READ_ONLY is enabled; close requires write access"))
	}
	pr, err := pullRequest(opts.PR, backend.Policy.PullRequests.Repositories)
	if err != nil {
		return CloseReport{}, closeConfigErr(scrub, err)
	}
	trimmedComment := strings.TrimSpace(opts.Comment)
	if trimmedComment != "" {
		if err := notARecord(trimmedComment); err != nil {
			return CloseReport{}, closeConfigErr(scrub, err)
		}
	}
	if backend.Actors == nil {
		return CloseReport{}, closeConfigErr(scrub, errors.New("actors are not configured"))
	}
	actor, err := backend.Actors.Choose(opts.Actor)
	if err != nil {
		return CloseReport{}, closeConfigErr(scrub, err)
	}
	token, err := backend.Actors.Token(actor)
	if err != nil {
		if actor.TokenFile != "" {
			prefix := "VIKUNJA_TOKEN_FILE: "
			if backend.Policy.Actors != nil {
				prefix = "actors." + actor.Name + ".token_file: "
			}
			for _, problem := range backend.Actors.Unusable() {
				if strings.HasPrefix(problem.Error(), prefix) {
					return CloseReport{}, closeConfigErr(scrub, problem)
				}
			}
		}
		return CloseReport{}, closeConfigErr(scrub, err)
	}
	unique := dedupeTaskRefs(opts.Tasks)
	if len(unique) == 0 {
		return CloseReport{
			OK:    true,
			PR:    pr,
			Tasks: []CloseTaskOutcome{},
			Note:  "no closing task references found",
		}, nil
	}
	if backend.Client == nil {
		return CloseReport{}, closeConfigErr(scrub, errors.New("vikunja client is not configured"))
	}

	log := backend.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	turns := backend.turns
	if turns == nil {
		turns = board.NewTurns()
	}
	session := &board.Session{
		Call:     backend.Client.Call(token),
		Settings: backend.Settings,
		Policy:   backend.Policy,
		Actors:   backend.Actors,
		Actor:    actor,
		Turns:    turns,
		Log:      log.With("command", "close"),
	}

	report := CloseReport{
		OK:    true,
		PR:    pr,
		Tasks: make([]CloseTaskOutcome, 0, len(unique)),
	}
	for _, ref := range unique {
		outcome := closeOneTask(ctx, session, opts, trimmedComment, pr, ref, scrub)
		if outcome.Status == "error" {
			report.OK = false
		}
		report.Tasks = append(report.Tasks, outcome)
	}
	return report, nil
}

func closeOneTask(
	ctx context.Context,
	s *board.Session,
	opts CloseOptions,
	trimmedComment string,
	pr string,
	ref string,
	scrub func(string) string,
) CloseTaskOutcome {
	outcome := CloseTaskOutcome{Ref: scrub(ref)}
	if s.Settings.Deadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.Settings.Deadline)
		defer cancel()
	}

	current, leave, err := s.TaskInTurn(ctx, args.Ref(ref))
	if err != nil {
		if isTaskNotVisible(err) {
			outcome.Status = "not_visible"
			outcome.Message = scrub(ref + " is not visible to this account; nothing changed")
			return outcome
		}
		outcome.Status = "error"
		outcome.Error = scrub(err.Error())
		return outcome
	}
	defer leave()

	isBug := board.HasLabel(board.Titles(current.Labels), s.Policy.Labels.Bug)
	if isBug {
		outcome.Kind = "bug"
	} else {
		outcome.Kind = "task"
	}
	outcome.Identifier = scrub(current.Identifier)
	outcome.TaskID = current.ID
	outcome.Done = current.Done
	if current.Done {
		outcome.Status = "already_closed"
		outcome.Message = scrub(current.Identifier + " is already closed; nothing changed")
		return outcome
	}

	comments, err := allComments(ctx, s, current.ID)
	if err != nil {
		outcome.Status = "error"
		outcome.Error = scrub(fmt.Errorf("cannot verify existing pull request comments: %w", err).Error())
		return outcome
	}
	alreadyRecorded := false
	for _, c := range comments {
		if commentHasPR(richtext.Plain(c.Comment), pr) {
			alreadyRecorded = true
			break
		}
	}

	reviewLane, err := reviewLaneFor(ctx, s, current.ProjectID)
	if err != nil {
		outcome.Status = "error"
		outcome.Error = scrub(err.Error())
		return outcome
	}

	if alreadyRecorded {
		if repeats(current, changes{}) {
			outcome.Status = "already_recorded"
			outcome.Message = scrub("pull request already recorded on repeating task; not moving it on again")
			return outcome
		}
		if reviewLane != nil && bucketID(current) == reviewLane.ID {
			outcome.Status = "already_recorded"
			outcome.Message = scrub(current.Identifier + " already records " + pr + " and is in " + reviewLane.Title + "; nothing changed")
			return outcome
		}
	}

	if err := checkChecklist(s, current, "Tick them with vikunja_check_item first"); err != nil {
		outcome.Status = "error"
		outcome.Error = scrub(err.Error())
		return outcome
	}
	if isBug {
		if err := checkSubtasks(ctx, s, current, "Finish or unlink them first"); err != nil {
			outcome.Status = "error"
			outcome.Error = scrub(err.Error())
			return outcome
		}
	} else if !opts.Force {
		if err := checkSubtasks(ctx, s, current, "Finish or unlink them first, or pass --force"); err != nil {
			outcome.Status = "error"
			outcome.Error = scrub(err.Error())
			return outcome
		}
	}

	commentHTML := ""
	if !alreadyRecorded {
		if isBug {
			reason := trimmedComment
			if reason == "" {
				reason = "Closed by merged pull request."
			}
			space, inline := " ", true
			if strings.ContainsAny(reason, "\r\n") {
				space, inline = "\n\n", false
			}
			commentHTML = commentWithPRHTML("Resolved (fixed):"+space+reason, pr, inline)
		} else {
			commentHTML = commentWithPRHTML(trimmedComment, pr, false)
		}
	}

	commentID, shown, note, err := setDoneOrReview(ctx, s, current, true, reviewLane, commentHTML)
	if commentID != 0 {
		outcome.CommentID = commentID
		outcome.Changed = true
	}
	if err != nil {
		outcome.Status = "error"
		outcome.Error = scrub(err.Error())
		return outcome
	}
	outcome.Changed = true
	outcome.Done = shown.Done
	outcome.Note = scrub(note)
	if reviewLane != nil {
		outcome.Status = "moved_to_review"
	} else {
		outcome.Status = "closed"
	}
	return outcome
}
