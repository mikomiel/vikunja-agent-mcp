// Package board finds and changes what a tool call names: projects, tasks, lanes, labels, people.
package board

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// Session is one tool call: who it serves and what it has already read. It lives as short as the
// call, so nothing in it can be out of date for the next one.
type Session struct {
	*vikunja.Call
	Settings config.Settings
	Policy   config.Policy
	Actors   *config.Actors
	Actor    config.Actor
	Turns    *Turns
	Log      *slog.Logger // The log of the server, which names the tool of this call.

	projects []vikunja.Project         // Those this call may see, once they are read.
	byID     map[int64]vikunja.Project // Those that were read by their id.
	unread   int64                     // The last id that this account could read no project with.
	labels   []vikunja.Label           // All of them, once the list was read whole.
	kanban   vikunja.View              // The last kanban view that was found, and
	kanbanOf int64                     // the id of its project.
	lanes    []vikunja.Bucket          // Those of that view, once they are read.
	people   map[string][]vikunja.User // What a search for people found, by its route and text.
	me       vikunja.User              // This token's account, once read.
	meRead   bool                      // Whether ReadUser was answered or refused in this call.
}

// ErrTooManyProjects is for a list of projects that cannot be read whole. A search of Vikunja cannot
// stand for it: it is not said to find identifiers, so another project with the name could stay unseen.
var ErrTooManyProjects = Fail(string(vikunja.Incomplete), "cannot read all projects: this account has more than one call "+
	"reads, which is 1,000, or the list changed meanwhile. A project is then found only by its id and a task only by its "+
	"numeric id, so give those, also in VIKUNJA_MCP_PINNED_PROJECT and in project of the config file")

// projectByID returns the project with this id, without the list. It reports false when this account
// can read none with it.
func (s *Session) projectByID(ctx context.Context, id int64) (vikunja.Project, bool, error) {
	none := vikunja.Project{}
	if at := slices.IndexFunc(s.projects, func(one vikunja.Project) bool { return one.ID == id }); at >= 0 {
		return s.projects[at], true, nil
	}
	if one, read := s.byID[id]; read {
		return one, true, nil
	}
	var one vikunja.Project
	err := s.Get(ctx, vikunja.ReadProject.With(id), nil, &one)
	if failed, ok := errors.AsType[*vikunja.Error](err); ok && (failed.Status == http.StatusNotFound || failed.Status == http.StatusForbidden) {
		s.unread = id
		return none, false, nil
	}
	if err == nil && one.ID != id {
		err = &vikunja.Error{Kind: vikunja.Unreadable, Message: fmt.Sprintf("Vikunja answered for project %d with another one", id)}
	}
	if err != nil {
		return none, false, err
	}
	if s.byID == nil {
		s.byID = map[int64]vikunja.Project{}
	}
	s.byID[id] = one
	return one, true, nil
}

// self returns the account of this token, read at most once per call. A missing-permission,
// forbidden, or not-found read is kept as no account, so later lookups do not ask again.
func (s *Session) self(ctx context.Context) (vikunja.User, error) {
	if s.meRead {
		return s.me, nil
	}
	var one vikunja.User
	err := s.Get(ctx, vikunja.ReadUser, nil, &one)
	if failed, ok := errors.AsType[*vikunja.Error](err); ok && (failed.Status == http.StatusForbidden ||
		failed.Status == http.StatusNotFound ||
		(failed.Status == http.StatusUnauthorized && failed.Reason == vikunja.PermissionMissing)) {
		s.meRead = true
		return vikunja.User{}, nil
	}
	if err != nil {
		return vikunja.User{}, err
	}
	s.me, s.meRead = one, true
	return one, nil
}

// tooMany is ErrTooManyProjects, which also says that the id of the call was read in vain.
func (s *Session) tooMany() error {
	if s.unread == 0 {
		return ErrTooManyProjects
	}
	return fmt.Errorf("this account can read no project with the id %d; %w", s.unread, ErrTooManyProjects)
}

// openByID is projectByID where only a project of the list counts, which has no archived ones.
func (s *Session) openByID(ctx context.Context, id int64) (vikunja.Project, bool, error) {
	one, found, err := s.projectByID(ctx, id)
	if one.IsArchived {
		return vikunja.Project{}, false, err
	}
	return one, found, err
}

// Projects returns the projects that this call may see. With a pin that is one.
func (s *Session) Projects(ctx context.Context) ([]vikunja.Project, error) {
	if s.projects != nil {
		return s.projects, nil
	}
	if id, stated := args.Ref(s.Settings.PinnedProject).ID(); stated {
		one, found, err := s.openByID(ctx, id)
		if err != nil {
			return nil, err
		}
		if found {
			s.projects = []vikunja.Project{one}
			return s.projects, nil
		}
	}
	all, whole, err := vikunja.ReadMost[vikunja.Project](ctx, s.Call, vikunja.ListProjects, nil)
	if err == nil && !whole {
		err = s.tooMany()
	}
	if err != nil {
		return nil, err
	}
	if s.Settings.PinnedProject != "" {
		pinned, err := pin(all, s.Settings.PinnedProject)
		if err != nil {
			return nil, err
		}
		all = []vikunja.Project{pinned}
	}
	s.projects = all
	return all, nil
}

// named returns the project with this id, or else those with exactly this title or identifier.
func named(all []vikunja.Project, name string) []vikunja.Project {
	if name == "" { // Not the projects without an identifier.
		return nil
	}
	id, isID := args.Ref(name).ID()
	var found []vikunja.Project
	for _, one := range all {
		if isID && one.ID == id {
			return []vikunja.Project{one}
		}
		if strings.EqualFold(one.Title, name) || strings.EqualFold(one.Identifier, name) {
			found = append(found, one)
		}
	}
	return found
}

// configured is named where a number is only an id, of any size. Anybody can share a project whose title
// is that number, and it must not take the place of the one that is meant.
func configured(all []vikunja.Project, name string) []vikunja.Project {
	found, ref := named(all, name), args.Ref(name)
	if ref.IsNumber() {
		id, stated := ref.ID()
		found = slices.DeleteFunc(found, func(one vikunja.Project) bool { return !stated || one.ID != id })
	}
	return found
}

// ProjectByWholeName finds a project by its id, identifier or whole title, for a change of access,
// which these tools cannot take back. A number is only an id: the project with that id may be one
// that this account cannot see. Titles that differ only by white space at an end count as one.
func (s *Session) ProjectByWholeName(ctx context.Context, ref args.Ref) (vikunja.Project, error) {
	none := vikunja.Project{}
	if id, stated := ref.ID(); stated && s.Settings.PinnedProject == "" {
		if one, found, err := s.openByID(ctx, id); err != nil || found {
			return one, err
		}
	}
	projects, err := s.Projects(ctx)
	if err != nil {
		return none, err
	}
	trimmed := slices.Clone(projects)
	for i, one := range trimmed {
		trimmed[i].Title = strings.TrimSpace(one.Title)
	}
	found := configured(trimmed, string(ref))
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return none, Fail(NotFound, "no project has the id, identifier or whole title %q (visible projects: %s)",
			ref, listed(projects))
	default:
		return none, Fail(Ambiguous, "the project %q is ambiguous: %s", ref, listed(found))
	}
}

// OfPolicy returns the projects that this call can see and that the config file names. That should be
// one.
func (s *Session) OfPolicy(ctx context.Context) ([]vikunja.Project, error) {
	if id, stated := args.Ref(s.Policy.Project).ID(); stated && s.Settings.PinnedProject == "" {
		one, found, err := s.openByID(ctx, id)
		if err != nil {
			return nil, err
		}
		if found {
			return []vikunja.Project{one}, nil
		}
	}
	projects, err := s.Projects(ctx)
	return configured(projects, s.Policy.Project), err
}

// pin returns the only project that every call is limited to.
func pin(all []vikunja.Project, name string) (vikunja.Project, error) {
	found := configured(all, name)
	if len(found) != 1 {
		return vikunja.Project{}, Fail(Misconfigured, "PROJECT_PIN_UNRESOLVED: VIKUNJA_MCP_PINNED_PROJECT %q names %d projects "+
			"that this account can read, and has to name one; a number is only an id", name, len(found))
	}
	return found[0], nil
}

// Pinned returns the project that every call is limited to, or nil.
func (s *Session) Pinned(ctx context.Context) (*vikunja.Project, error) {
	if s.Settings.PinnedProject == "" {
		return nil, nil
	}
	projects, err := s.Projects(ctx)
	if err != nil {
		return nil, err
	}
	return &projects[0], nil
}

// Project finds a project by id, identifier or title: an exact match, or else the only partial one.
// It says NotFound only after a lookup that was complete. An archived project is found only by its id,
// and its name is refused, so that nobody takes the project for missing or for one with a longer title.
func (s *Session) Project(ctx context.Context, ref args.Ref) (vikunja.Project, error) {
	none := vikunja.Project{}
	if ref == "" {
		return none, fmt.Errorf("project must not be empty")
	}
	id, isID := ref.ID()
	if isID && s.Settings.PinnedProject == "" {
		if one, found, err := s.projectByID(ctx, id); err != nil || found {
			return one, err
		}
	}
	projects, err := s.Projects(ctx)
	if err != nil {
		return none, err
	}
	names := func(one vikunja.Project) (int64, []string) { return one.ID, []string{one.Title, one.Identifier} }
	found := match(ref, projects, strings.ToLower, names)
	pinned := s.Settings.PinnedProject != ""
	exact := named(found, string(ref))
	// A project titled 42 does not hide the archived project with the id 42, which only the list may show.
	if !pinned && (len(exact) == 0 || isID && exact[0].ID != id) {
		all, whole, err := vikunja.ReadMost[vikunja.Project](ctx, s.Call, vikunja.ListProjects, url.Values{"is_archived": {"true"}})
		if err == nil && !whole {
			err = s.tooMany()
		}
		if err != nil {
			return none, err
		}
		archived := named(all, string(ref))
		if isID && len(archived) == 1 && archived[0].ID == id {
			return archived[0], nil
		}
		// This list has the open projects too, so another call can have made the project after the first list.
		if len(exact) == 0 && slices.ContainsFunc(archived, func(one vikunja.Project) bool { return !one.IsArchived }) {
			s.projects = nil
			if projects, err = s.Projects(ctx); err != nil {
				return none, err
			}
			found = match(ref, projects, strings.ToLower, names)
			exact = named(found, string(ref))
		}
		if len(archived) > 0 && len(exact) == 0 {
			return none, Fail(Refused, "the project %q is archived: %s. Unarchive it, or read it by its id", ref, listed(archived))
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return none, Fail(Ambiguous, "the project %q is ambiguous: %s", ref, listed(found))
	case pinned:
		return none, Fail(OutOfScope, "PROJECT_OUT_OF_SCOPE: this server is limited to the project %s; %q is outside of it",
			listed(projects), ref)
	}
	return none, Fail(NotFound, "no project named %q (visible projects: %s)", ref, listed(projects))
}

// OpenProject finds a project for a new task. Vikunja refuses every change in an archived one.
func (s *Session) OpenProject(ctx context.Context, ref args.Ref) (vikunja.Project, error) {
	project, err := s.Project(ctx, ref)
	if err == nil && project.IsArchived {
		return vikunja.Project{}, Fail(Refused, "the project %s is archived, so it can only be read. Unarchive it first", listed([]vikunja.Project{project}))
	}
	return project, err
}

// match returns the rows that a reference names: the one with its id, or else those with exactly its
// name, or else those whose title, the first of their names, contains it. A number is never part of a
// name: lane 0 is not P0, but it can be the lane "0", and 2026 can be the project "2026".
func match[T any](ref args.Ref, rows []T, key func(string) string, names func(T) (int64, []string)) []T {
	wanted, isID := ref.ID()
	word := key(string(ref))
	var exact, partial []T
	for _, row := range rows {
		id, all := names(row)
		switch {
		case isID && id == wanted:
			return []T{row}
		case word == "":
		case slices.ContainsFunc(all, func(one string) bool { return key(one) == word }):
			exact = append(exact, row)
		case !ref.IsNumber() && strings.Contains(key(all[0]), word):
			partial = append(partial, row)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return partial
}

func listed(projects []vikunja.Project) string {
	var names []string
	for _, one := range projects {
		names = append(names, fmt.Sprintf("%s (id %d)", one.Title, one.ID))
	}
	if names == nil {
		return "none"
	}
	return strings.Join(names, ", ")
}
