// Package board finds and changes what a tool call names: projects, tasks, lanes, labels, people.
package board

import (
	"context"
	"fmt"
	"log/slog"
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

	projects []vikunja.Project // Those this call may see, once they are read.
}

// Projects returns the projects that this call may see. With a pin that is one.
func (s *Session) Projects(ctx context.Context) ([]vikunja.Project, error) {
	if s.projects != nil {
		return s.projects, nil
	}
	all, err := vikunja.ReadAll[vikunja.Project](ctx, s.Call, vikunja.ListProjects, nil)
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

// named returns the project with this id, or else those with exactly this title or identifier. The
// settings name projects, and a guess there would apply to every call.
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

// ProjectByWholeName finds a project by its id, identifier or whole title, for a change of access,
// which these tools cannot take back. A number is only an id: the project with that id may be one
// that this account cannot see. Titles that differ only by white space at an end count as one.
func (s *Session) ProjectByWholeName(ctx context.Context, ref args.Ref) (vikunja.Project, error) {
	none := vikunja.Project{}
	projects, err := s.Projects(ctx)
	if err != nil {
		return none, err
	}
	trimmed := slices.Clone(projects)
	for i, one := range trimmed {
		trimmed[i].Title = strings.TrimSpace(one.Title)
	}
	found := named(trimmed, string(ref))
	if ref.IsNumber() {
		id, stated := ref.ID()
		found = slices.DeleteFunc(found, func(one vikunja.Project) bool { return !stated || one.ID != id })
	}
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
	projects, err := s.Projects(ctx)
	return named(projects, s.Policy.Project), err
}

// pin returns the only project that every call is limited to.
func pin(all []vikunja.Project, name string) (vikunja.Project, error) {
	found := named(all, name)
	if len(found) != 1 {
		return vikunja.Project{}, Fail(Misconfigured, "PROJECT_PIN_UNRESOLVED: VIKUNJA_MCP_PINNED_PROJECT %q names %d projects "+
			"that this account can read, and has to name one", name, len(found))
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
	projects, err := s.Projects(ctx)
	if err != nil {
		return none, err
	}
	found := match(ref, projects, strings.ToLower, func(one vikunja.Project) (int64, []string) {
		return one.ID, []string{one.Title, one.Identifier}
	})
	pinned := s.Settings.PinnedProject != ""
	id, isID := ref.ID()
	exact := named(found, string(ref))
	// A project titled 42 does not hide the archived project with the id 42.
	if !pinned && (len(exact) == 0 || isID && exact[0].ID != id) {
		all, err := vikunja.ReadAll[vikunja.Project](ctx, s.Call, vikunja.ListProjects, url.Values{"is_archived": {"true"}})
		if err != nil {
			return none, err
		}
		archived := named(all, string(ref))
		if isID && len(archived) == 1 && archived[0].ID == id {
			return archived[0], nil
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
