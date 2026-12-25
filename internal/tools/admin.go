package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// rights are the names of the permissions of Vikunja, whose numbers are their places here.
var rights = []string{"read", "write", "admin"}

type share struct {
	Team     string `json:"team,omitempty"`
	TeamID   int64  `json:"team_id,omitzero"`
	Username string `json:"username,omitempty"`
	Right    string `json:"right"`
}

type createProjectArgs struct {
	Title           string    `json:"title" arg:"required"`
	Description     *string   `json:"description"`
	ParentProjectID *args.Int `json:"parent_project_id"`
	ShareWithTeam   *string   `json:"share_with_team"`
}

type createProjectResult struct {
	Project project `json:"project"`
	Shared  *share  `json:"shared,omitempty"`
}

var createProject = tool[createProjectArgs, createProjectResult]{
	name: "vikunja_create_project",
	description: `Create a project, shared with nobody unless you pass share_with_team.

share_with_team gives a team all rights on it. A team that is unknown, or a name that two teams have, stops the call before anything is made. An error with project_id means that the project exists: share it with vikunja_share_project, and do not create it again.`,
	effect: adds,
	run:    runCreateProject,
}

func runCreateProject(ctx context.Context, s *board.Session, in createProjectArgs) (createProjectResult, error) {
	var result createProjectResult
	if err := refusePinned(s); err != nil {
		return result, err
	}
	if strings.TrimSpace(in.Title) == "" {
		return result, errNoTitle
	}
	var with *vikunja.Team
	if name := strings.TrimSpace(text(in.ShareWithTeam)); name != "" {
		team, err := findTeam(ctx, s, name)
		if err != nil {
			return result, err
		}
		with = &team
	}
	body := map[string]any{"title": in.Title}
	if in.Description != nil {
		body["description"] = richtext.ToHTML(*in.Description)
	}
	if in.ParentProjectID != nil {
		body["parent_project_id"] = int(*in.ParentProjectID)
	}
	made, err := writeProject(ctx, s, body)
	if err != nil {
		return result, err
	}
	result.Project = showProject(made)
	if with == nil {
		return result, nil
	}
	s.Step()
	shared, err := shareWithTeam(ctx, s, made.ID, *with, "admin")
	if err != nil {
		state := "it is not shared"
		if failed, ok := errors.AsType[*vikunja.Error](err); ok && failed.Unsure() {
			state = "it may or may not be shared"
		}
		return result, &partialError{
			cause: fmt.Errorf("the project %s (id %d) exists, and %s: %w. Do not create it again: call "+
				"vikunja_share_project, which Vikunja refuses if the team has access already", made.Title, made.ID, state, err),
			fields: map[string]any{"project_id": made.ID, "failed_step": "share"},
		}
	}
	result.Shared = &shared
	return result, nil
}

// writeProject creates a project in the turn for new names, so that a call that creates a missing
// project by its title sees this one.
func writeProject(ctx context.Context, s *board.Session, body map[string]any) (made vikunja.Project, err error) {
	done, err := s.Turn(ctx, 0) // The turn of new labels and projects: no task has this id.
	if err != nil {
		return made, err
	}
	defer done()
	return made, s.Write(ctx, vikunja.CreateProject, body, &made)
}

type shareProjectArgs struct {
	Project  args.Ref `json:"project" arg:"required"`
	Team     *string  `json:"team"`
	Username *string  `json:"username"`
	Right    string   `json:"right"`
}

type shareProjectResult struct {
	ProjectID int64 `json:"project_id"`
	Shared    share `json:"shared"`
}

var shareProject = tool[shareProjectArgs, shareProjectResult]{
	name: "vikunja_share_project",
	description: `Give a team or one person access to a project. Pass either team or username. right is read, write or admin.

project is an id, an identifier or a whole title, and a number is always an id. username is the Vikunja username of the person, not an actor or a display name. With a team, everybody who joins it later has access too.`,
	effect:   addsOnce,
	defaults: shareProjectArgs{Right: "admin"},
	run:      runShareProject,
}

func runShareProject(ctx context.Context, s *board.Session, in shareProjectArgs) (shareProjectResult, error) {
	var none shareProjectResult
	if err := refusePinned(s); err != nil {
		return none, err
	}
	team, person := strings.TrimSpace(text(in.Team)), strings.TrimSpace(text(in.Username))
	if (team == "") == (person == "") {
		return none, errors.New("pass either team or username")
	}
	if !slices.Contains(rights, in.Right) {
		return none, fmt.Errorf("unknown right %q: use one of %s", in.Right, strings.Join(rights, ", "))
	}
	project, err := s.ProjectByWholeName(ctx, in.Project)
	if err != nil {
		return none, err
	}
	if team != "" {
		found, err := findTeam(ctx, s, team)
		if err != nil {
			return none, err
		}
		shared, err := shareWithTeam(ctx, s, project.ID, found, in.Right)
		return shareProjectResult{project.ID, shared}, err
	}
	// As written: a display name of an actor can be the username of another person.
	return shareProjectResult{project.ID, share{Username: person, Right: in.Right}}, aboutUsername(s.Write(ctx,
		vikunja.ShareWithUser.With(project.ID), map[string]any{"username": person, "permission": slices.Index(rights, in.Right)}, nil))
}

func shareWithTeam(ctx context.Context, s *board.Session, projectID int64, team vikunja.Team, right string) (share, error) {
	return share{Team: team.Name, TeamID: team.ID, Right: right}, s.Write(ctx, vikunja.ShareWithTeam.With(projectID),
		map[string]any{"team_id": team.ID, "permission": slices.Index(rights, right)}, nil)
}

type manageTeamArgs struct {
	Action      string  `json:"action"`
	Team        *string `json:"team"`
	Username    *string `json:"username"`
	Description *string `json:"description"`
}

type manageTeamResult struct {
	Teams   []team   `json:"teams,omitzero"`
	Created *teamRef `json:"created,omitempty"`
	Team    string   `json:"team,omitempty"`
	Added   string   `json:"added,omitempty"`
	Removed string   `json:"removed,omitempty"`
}

type teamRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type team struct {
	teamRef
	Members []string `json:"members"`
}

var manageTeam = tool[manageTeamArgs, manageTeamResult]{
	name: "vikunja_manage_team",
	description: `List the teams of this account, create one, or change its members.

action is list, create, add_member or remove_member. All but list need team, and the last two need username: the Vikunja username of the person, not an actor or a display name.`,
	effect:   replaces,
	defaults: manageTeamArgs{Action: "list"},
	run:      runManageTeam,
}

func runManageTeam(ctx context.Context, s *board.Session, in manageTeamArgs) (manageTeamResult, error) {
	var none manageTeamResult
	if err := refusePinned(s); err != nil {
		return none, err
	}
	name, person := strings.TrimSpace(text(in.Team)), strings.TrimSpace(text(in.Username))
	member := in.Action == "add_member" || in.Action == "remove_member"
	switch {
	case in.Action == "list":
		teams, err := vikunja.ReadAll[vikunja.Team](ctx, s.Call, vikunja.ListTeams, nil)
		result := manageTeamResult{Teams: []team{}}
		for _, one := range teams {
			result.Teams = append(result.Teams, team{teamRef{one.ID, one.Name}, board.Usernames(one.Members)})
		}
		return result, err
	case in.Action != "create" && !member:
		return none, fmt.Errorf("unknown action %q: use list, create, add_member or remove_member", in.Action)
	case name == "":
		return none, fmt.Errorf("the action %s needs team", in.Action)
	case member && person == "":
		return none, fmt.Errorf("the action %s needs username", in.Action)
	}
	if !member {
		body := map[string]string{"name": name}
		if in.Description != nil {
			body["description"] = richtext.ToHTML(*in.Description)
		}
		var made vikunja.Team
		err := s.Write(ctx, vikunja.CreateTeam, body, &made)
		return manageTeamResult{Created: &teamRef{made.ID, made.Name}}, err
	}
	found, err := findTeam(ctx, s, name)
	if err != nil {
		return none, err
	}
	if in.Action == "add_member" {
		return manageTeamResult{Team: name, Added: person},
			aboutUsername(s.Write(ctx, vikunja.AddMember.With(found.ID), map[string]string{"username": person}, nil))
	}
	return manageTeamResult{Team: name, Removed: person},
		aboutUsername(s.Write(ctx, vikunja.RemoveMember.ForMember(found.ID, person), nil, nil))
}

// noSuchUser is the number of Vikunja for a username that no account has.
const noSuchUser = 1005

// aboutUsername says what a username is, when Vikunja knows no account by the one of a call.
func aboutUsername(err error) error {
	if failed, ok := errors.AsType[*vikunja.Error](err); ok && failed.Number == noSuchUser {
		return fmt.Errorf("%w. username is the Vikunja username of the person, not an actor or a display name", err)
	}
	return err
}

// findTeam returns the only team with this name, in any case of letters. Vikunja lets two teams
// have one name, also with white space at an end that a call cannot pass, and a guess between them
// could give access to the wrong people.
func findTeam(ctx context.Context, s *board.Session, name string) (vikunja.Team, error) {
	teams, err := vikunja.ReadAll[vikunja.Team](ctx, s.Call, vikunja.ListTeams, nil)
	if err != nil {
		return vikunja.Team{}, err
	}
	var found []vikunja.Team
	var names, ids []string
	for _, one := range teams {
		names = append(names, one.Name)
		if strings.EqualFold(strings.TrimSpace(one.Name), name) {
			found, ids = append(found, one), append(ids, strconv.FormatInt(one.ID, 10))
		}
	}
	switch len(found) {
	case 0:
		return vikunja.Team{}, board.Fail(board.NotFound, "no team %q (teams of this account: %s)",
			name, cmp.Or(strings.Join(names, ", "), "none"))
	case 1:
		return found[0], nil
	}
	return vikunja.Team{}, board.Fail(board.Ambiguous, "%d teams have the name %q, with the ids %s, so none of them was used. "+
		"Rename all but one in Vikunja", len(found), name, strings.Join(ids, ", "))
}

// refusePinned keeps a server for one project from changing who can reach which project.
func refusePinned(s *board.Session) error {
	if s.Settings.PinnedProject == "" {
		return nil
	}
	return board.Fail(board.OutOfScope, "PROJECT_OUT_OF_SCOPE: this server is limited to one project, "+
		"so it does not create or share projects and does not change teams")
}
