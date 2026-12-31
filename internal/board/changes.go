package board

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const (
	maxLabelTitle       = 250
	labelAlreadyOnATask = 8001
)

// HomeProject is where a task goes when the call names no project: the pinned project, or the
// Inbox of the person that the call serves. It is never the Inbox of somebody else.
func (s *Session) HomeProject(ctx context.Context) (vikunja.Project, error) {
	projects, err := s.Projects(ctx)
	if err != nil {
		return vikunja.Project{}, err
	}
	if s.Settings.PinnedProject != "" {
		return projects[0], nil
	}
	inboxes := map[string]vikunja.Project{} // The first one of each owner.
	for _, one := range projects {
		if strings.EqualFold(one.Title, "Inbox") && one.Owner != nil {
			if _, has := inboxes[one.Owner.Username]; !has {
				inboxes[one.Owner.Username] = one
			}
		}
	}
	meant := config.Spelled(s.Actor.Username, slices.Collect(maps.Keys(inboxes)))
	if len(meant) > 1 {
		return vikunja.Project{}, Fail(Ambiguous, "project is required: the Inbox of %q can be that of several accounts: %s. "+
			"Name a project, or write the username as Vikunja does", s.Actor.Username, strings.Join(meant, ", "))
	}
	if one, has := inboxes[meant[0]]; has {
		return one, nil
	}
	if s.Actor.Username == "" {
		return vikunja.Project{}, errors.New("project is required: name one, or set VIKUNJA_USERNAME to the person whose Inbox takes new tasks")
	}
	return vikunja.Project{}, fmt.Errorf("project is required: this account sees no Inbox of %s. "+
		"Name a project, or set VIKUNJA_MCP_PINNED_PROJECT", s.Actor.DisplayName)
}

// Board is the project that the rules of the policy apply to: the one that the policy names, or
// else the pinned one.
func (s *Session) Board(ctx context.Context) (vikunja.Project, error) {
	none := vikunja.Project{}
	if s.Policy.Project == "" {
		pinned, err := s.Pinned(ctx)
		if err != nil {
			return none, err
		}
		if pinned == nil {
			return none, errors.New("project is required: neither the config file nor VIKUNJA_MCP_PINNED_PROJECT names one")
		}
		return *pinned, nil
	}
	found, err := s.OfPolicy(ctx)
	if err != nil {
		return none, err
	}
	if len(found) != 1 { // Then the list was read.
		return none, Fail(Misconfigured, "the project %q of the config file names %d projects that this account can see, and has to name one: %s",
			s.Policy.Project, len(found), listed(s.projects))
	}
	return found[0], nil
}

// ProjectOrBoard is the project that a call names, or else the board.
func (s *Session) ProjectOrBoard(ctx context.Context, ref *args.Ref) (vikunja.Project, error) {
	if ref == nil {
		return s.Board(ctx)
	}
	return s.Project(ctx, *ref)
}

// IsBoard reports whether labels.allowed and lanes.severity_needs_bug apply to a project. An account
// that cannot see the board can still work in its other projects.
func (s *Session) IsBoard(ctx context.Context, id int64) (bool, error) {
	if s.Policy.Project == "" {
		pinned, err := s.Pinned(ctx)
		return pinned != nil && pinned.ID == id, err
	}
	// A name is compared with the project itself, so the rules hold without the list. The id 0 is a
	// project that is still to be made.
	if _, numbered := args.Ref(s.Policy.Project).ID(); !numbered && s.Settings.PinnedProject == "" && id != 0 {
		one, found, err := s.projectByID(ctx, id)
		if err != nil || found {
			return found && !one.IsArchived && len(configured([]vikunja.Project{one}, s.Policy.Project)) > 0, err
		}
		// A project that cannot be read can still be the board, which then only the list can tell.
	}
	found, err := s.OfPolicy(ctx)
	return slices.ContainsFunc(found, func(one vikunja.Project) bool { return one.ID == id }), err
}

// Labels finds the labels with these titles, in any spelling, and refuses what cannot be
// attached. A label that does not exist yet has the id 0. It writes nothing.
func (s *Session) Labels(ctx context.Context, projectID int64, titles []string) ([]vikunja.Label, error) {
	if len(titles) == 0 {
		return nil, nil
	}
	board, err := s.IsBoard(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if board {
		if err := s.CheckVocabulary(titles); err != nil {
			return nil, err
		}
	}
	known, err := s.KnownLabels(ctx, titles...)
	if err != nil {
		return nil, err
	}
	var labels []vikunja.Label
	for _, title := range titles {
		label, err := s.findLabel(known, title)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(labels, func(other vikunja.Label) bool { // Two spellings can be two labels.
			return other.ID == label.ID && (label.ID != 0 || values.FoldLabel(other.Title) == values.FoldLabel(title))
		}) {
			continue
		}
		if label.ID == 0 && utf8.RuneCountInString(title) > maxLabelTitle {
			return nil, fmt.Errorf("a label title has at most %d characters", maxLabelTitle)
		}
		labels = append(labels, label)
	}
	return labels, nil
}

// CheckVocabulary refuses a label that is not one of the board.
func (s *Session) CheckVocabulary(titles []string) error {
	allowed := s.Policy.Labels.Allowed
	for _, title := range titles {
		if len(allowed) > 0 && !HasLabel(allowed, title) {
			return Fail(Refused, "LABEL_NOT_IN_VOCABULARY: the label %q is not one of this board: %s", title, strings.Join(allowed, ", "))
		}
	}
	return nil
}

// CheckDescription refuses a change of the description of a task with an immutable label, in any
// project.
func (s *Session) CheckDescription(task vikunja.Task) error {
	for _, one := range s.Policy.Labels.Immutable {
		if HasLabel(Titles(task.Labels), one) {
			return Fail(Refused, "%s has the label %q, and labels.immutable keeps its description. Record progress in a comment",
				task.Identifier, one)
		}
	}
	return nil
}

// AttachedLabel is what a tool says about a label that it attached.
type AttachedLabel struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Created bool   `json:"created"`
}

// Attach puts labels on a task, and creates the ones that are new. It returns the labels that the
// task did not have before.
func (s *Session) Attach(ctx context.Context, taskID int64, labels []vikunja.Label) ([]AttachedLabel, error) {
	attached := []AttachedLabel{}
	for _, one := range labels {
		one, created, err := s.attach(ctx, taskID, one)
		if failed, ok := errors.AsType[*vikunja.Error](err); ok && failed.Number == labelAlreadyOnATask {
			s.Settled()
			continue
		}
		if err != nil && created {
			err = fmt.Errorf("the label %q (id %d) was created, but attaching it failed: %w", one.Title, one.ID, err)
		}
		if err != nil {
			return attached, err
		}
		attached = append(attached, AttachedLabel{one.ID, one.Title, created})
	}
	return attached, nil
}

// attach keeps the turn of a new label until the label is on the task, because other accounts do not
// see it before.
func (s *Session) attach(ctx context.Context, taskID int64, label vikunja.Label) (_ vikunja.Label, created bool, err error) {
	if label.ID == 0 {
		done, err := s.Turn(ctx, newTitles)
		if err != nil {
			return label, false, err
		}
		defer done()
		if label, created, err = s.newLabel(ctx, label.Title); err != nil {
			return label, false, err
		}
	}
	return label, created, s.Write(ctx, vikunja.AttachLabel.With(taskID), map[string]int64{"label_id": label.ID}, nil)
}

// findLabel returns the label with title, taking the oldest id when a policy label has duplicate titles.
func (s *Session) findLabel(known []vikunja.Label, title string) (vikunja.Label, error) {
	label, err := FindLabel(known, title)
	if err != nil && HasLabel([]string{s.Policy.Labels.Bug, s.Policy.Labels.Assessment, s.Policy.Labels.Waiting}, title) {
		return oldestLabel(known, title)
	}
	return label, err
}

// newLabel makes a label, unless another call made it a moment ago: two labels with one title are
// hard to tell apart. The caller has the turn for that.
func (s *Session) newLabel(ctx context.Context, title string) (label vikunja.Label, created bool, err error) {
	s.labels = nil // Another call can have made it since this one read them.
	known, err := s.KnownLabels(ctx, title)
	if err != nil {
		return label, false, err
	}
	if label, err = s.findLabel(known, title); err != nil || label.ID != 0 {
		return label, false, err
	}
	if err := s.Write(ctx, vikunja.CreateLabel, map[string]string{"title": title}, &label); err != nil {
		return label, true, err
	}
	s.labels = append(s.labels, label) // The list was read whole, or the title would not count as new.
	return label, true, nil
}

// NamedProject finds the project that a call names in full, or says that it is missing. A call that may
// make a project gets no other one because the name is a part of its title.
func (s *Session) NamedProject(ctx context.Context, name string) (project vikunja.Project, missing bool, err error) {
	found, err := s.Project(ctx, args.Ref(name))
	if failed, ok := errors.AsType[*Error](err); ok && failed.Code() == NotFound {
		return vikunja.Project{Title: name}, true, nil
	}
	if err == nil && !strings.EqualFold(name, found.Title) && !strings.EqualFold(name, found.Identifier) {
		err = Fail(Ambiguous, "no project has exactly the name %q, but %s (id %d) contains it. No project was made: "+
			"name that one in full, or choose a name that is not part of another", name, found.Title, found.ID)
	}
	return found, false, err
}

// NewProject makes a project, unless another call made it a moment ago.
func (s *Session) NewProject(ctx context.Context, title string) (project vikunja.Project, created bool, err error) {
	done, err := s.Turn(ctx, newTitles)
	if err != nil {
		return project, false, err
	}
	defer done()
	s.projects = nil
	if found, missing, err := s.NamedProject(ctx, title); err != nil || !missing {
		return found, false, err
	}
	if err := s.Write(ctx, vikunja.CreateProject, map[string]string{"title": title}, &project); err != nil {
		return project, true, err
	}
	s.projects = append(s.projects, project)
	return project, true, nil
}

// CheckLane refuses a task that is no bug in the lane of a severity, when the policy says so. That is
// about a lane that a call names. Vikunja puts each new task into the default lane of its board, from
// the web page too, so the rule cannot protect a severity that has the default lane.
func (s *Session) CheckLane(ctx context.Context, lane Lane, isBug bool) error {
	if isBug || !s.Policy.Lanes.SeverityNeedsBug || s.LanePriority(lane) == 0 {
		return nil
	}
	board, err := s.IsBoard(ctx, lane.projectID)
	if err != nil || !board {
		return err
	}
	return Fail(Refused, "P_LANE_BUG_ONLY: the lane %s is for bugs, and this task does not have the label %q", lane.Title, s.Policy.Labels.Bug)
}

// LanePriority is the priority that a task gets in the lane of a severity, in any project. It is 0
// for every other lane.
func (s *Session) LanePriority(lane Lane) int {
	key, priority := values.LaneKey(lane.Title), 0
	for name, severity := range s.Policy.Severities {
		if key == values.LaneKey(name) || severity.Lane != "" && key == values.LaneKey(severity.Lane) {
			priority = max(priority, severity.Priority)
		}
	}
	return priority
}

// Move puts a task into a lane.
func (s *Session) Move(ctx context.Context, taskID int64, lane Lane) error {
	return s.Write(ctx, vikunja.MoveTask.With(lane.projectID, lane.ProjectViewID, lane.ID), map[string]int64{
		"task_id": taskID, "bucket_id": lane.ID, "project_view_id": lane.ProjectViewID,
	}, nil)
}

// Comment writes a comment in Markdown and returns its id.
func (s *Session) Comment(ctx context.Context, taskID int64, markdown string) (int64, error) {
	return s.CommentHTML(ctx, taskID, richtext.ToHTML(markdown))
}

// CommentHTML adds a comment that is HTML already, and returns its id.
func (s *Session) CommentHTML(ctx context.Context, taskID int64, body string) (int64, error) {
	if s.Policy.Attribution.Enabled {
		body = richtext.WithActor(body, "", s.Actor.Name)
	}
	return s.RecordCommentHTML(ctx, taskID, body)
}

// RecordCommentHTML adds a protocol comment (such as a claim or release) verbatim, without actor attribution.
func (s *Session) RecordCommentHTML(ctx context.Context, taskID int64, body string) (int64, error) {
	var made vikunja.Comment
	err := s.Write(ctx, vikunja.CreateComment.With(taskID), map[string]string{"comment": body}, &made)
	return made.ID, err
}

// People finds the accounts with these names among those who can see a project. A name is a
// username, or an actor of this server.
func (s *Session) People(ctx context.Context, projectID int64, names []string) ([]vikunja.User, error) {
	var people []vikunja.User
	for _, name := range names {
		one, err := s.person(ctx, projectID, name, nil)
		if err != nil {
			return nil, err
		}
		if one.ID == 0 {
			return nil, Fail(NotFound, "nobody with the username %q can see project %d. %s",
				one.Username, projectID, s.remedy(name, one.Username))
		}
		if !slices.ContainsFunc(people, func(other vikunja.User) bool { return other.ID == one.ID }) {
			people = append(people, one)
		}
	}
	return people, nil
}

// remedy says what to do about somebody who cannot see a project. For a name that this server knows,
// only the share is missing. An actor without a username does not resolve, so it is no name to give.
func (s *Session) remedy(name, username string) string {
	resolved := !strings.EqualFold(name, username)
	var known []string
	for _, one := range s.Actors.Active() {
		resolved = resolved || strings.EqualFold(one.Username, username)
		if one.Username != "" {
			known = append(known, one.Name)
		}
	}
	if resolved {
		return "Share the project with them first"
	}
	hint := "Give a username; vikunja_whoami shows that of the token's account in account.username, if the token may read it"
	if len(known) > 0 {
		hint = fmt.Sprintf("Give a username or the name of an actor (known actors: %s)", strings.Join(known, ", "))
	}
	return hint + ". If the person exists, share the project with them first"
}

// Assigned returns those of the people on a task that a caller means by these names. Somebody who can
// see the project and is not on the task is not taken for somebody who is.
func (s *Session) Assigned(ctx context.Context, task vikunja.Task, names []string) ([]vikunja.User, error) {
	var named []int64
	for _, name := range names {
		one, err := s.person(ctx, task.ProjectID, name, task.Assignees)
		if err != nil {
			return nil, err
		}
		named = append(named, one.ID)
	}
	return slices.DeleteFunc(slices.Clone(task.Assignees), func(one vikunja.User) bool { return !slices.Contains(named, one.ID) }), nil
}

// person returns the account that a caller means by name, among known and those who can see a project.
// When that account is none of them, it has no id, only the username that was looked for.
func (s *Session) person(ctx context.Context, projectID int64, name string, known []vikunja.User) (vikunja.User, error) {
	none := vikunja.User{}
	seen := slices.Clone(known)
	has := func(username string) int {
		return slices.IndexFunc(seen, func(one vikunja.User) bool { return one.Username == username })
	}
	search := func(text string) error {
		route := vikunja.SearchUsers.With(projectID)
		key := route.Path + " " + text
		found, known := s.people[key]
		if !known {
			var err error
			if found, err = vikunja.ReadAll[vikunja.User](ctx, s.Call, route, url.Values{"q": {text}}); err != nil {
				return err
			}
			if s.people == nil {
				s.people = map[string][]vikunja.User{}
			}
			s.people[key] = found
		}
		seen = append(seen, found...)
		return nil
	}
	if has(name) < 0 {
		if err := search(name); err != nil {
			return none, err
		}
	}
	// The search for a name of an actor does not have to find the account of that actor, and an account
	// in another case counts only when the username of the actor is not found.
	if has(name) < 0 {
		for _, username := range s.Actors.Usernames(name, nil) {
			if username != name && has(username) < 0 {
				if err := search(username); err != nil {
					return none, err
				}
			}
		}
	}
	// Vikunja's users/search omits bots, so a bot can miss its own account. Only ask GET /user
	// after search succeeded, which proves this account can see the project.
	if has(name) < 0 {
		me, err := s.self(ctx)
		if err != nil {
			return none, err
		}
		if me.ID != 0 && me.Username != "" && has(me.Username) < 0 {
			seen = append(seen, me)
		}
	}
	meant := s.Actors.Usernames(name, Usernames(seen))
	if len(meant) > 1 {
		return none, Fail(Ambiguous, "%q can mean several accounts: %s. Give the username as it is written",
			name, strings.Join(meant, ", "))
	}
	if at := has(meant[0]); at >= 0 {
		return seen[at], nil
	}
	return vikunja.User{Username: meant[0]}, nil
}

// Usernames returns the usernames of people.
func Usernames(people []vikunja.User) []string {
	names := make([]string, len(people))
	for i, one := range people {
		names[i] = one.Username
	}
	return names
}
