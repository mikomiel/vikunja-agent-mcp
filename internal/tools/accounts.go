package tools

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/richtext"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

type whoamiResult struct {
	Username        string       `json:"vikunja_username"`
	DisplayName     string       `json:"display_name"`
	SecretKey       string       `json:"secret_key"`
	TokenSource     string       `json:"token_source"`
	TokenLength     int          `json:"token_length"`
	ProjectsVisible int          `json:"projects_visible"`
	URL             string       `json:"vikunja_url"`
	Account         account      `json:"account"`
	Board           *policyBoard `json:"board,omitempty"`
}

// policyBoard is the project that the config file names. Its labels.allowed and
// lanes.severity_needs_bug apply to this project only.
type policyBoard struct {
	Name    string `json:"name"`
	Visible *bool  `json:"visible"` // Null when the projects are too many to tell.
	Problem string `json:"problem,omitempty"`
}

// account is the one that the token belongs to: the person, or a bot that writes for them.
type account struct {
	ID       *int64  `json:"id"`
	Username *string `json:"username"`
	Kind     string  `json:"kind"`
	OwnerID  *int64  `json:"owner_id"`
}

var whoami = tool[struct{}, whoamiResult]{
	name: "vikunja_whoami",
	description: "Show the person that an actor stands for, the account that writes for them, and whether the token works.\n\n" +
		"Call it first when you are not sure that the access is set up, and after a token was changed and the server restarted. " +
		"account.kind is bot when the token belongs to a bot of the person. " +
		"board is the project of the config file; its problem says why the rules of that file do not work as meant.",
	readOnly: true,
	run: func(ctx context.Context, s *board.Session, _ struct{}) (whoamiResult, error) {
		token, err := s.Actors.Token(s.Actor)
		if err != nil {
			return whoamiResult{}, err
		}
		visible, err := countProjects(ctx, s)
		if err != nil {
			return whoamiResult{}, err
		}
		rules, err := readBoard(ctx, s)
		if err != nil {
			return whoamiResult{}, err
		}
		source := "environment"
		if s.Actor.TokenFile != "" {
			source = "file"
		}
		return whoamiResult{
			Username:        s.Actor.Username,
			DisplayName:     s.Actor.DisplayName,
			SecretKey:       token.Name,
			TokenSource:     source,
			TokenLength:     len(token.Value),
			ProjectsVisible: visible,
			URL:             s.Settings.URL,
			Account:         readAccount(ctx, s),
			Board:           rules,
		}, nil
	},
}

// countProjects also counts the projects that are too many to read, so that this tool still works.
func countProjects(ctx context.Context, s *board.Session) (int, error) {
	projects, err := s.Projects(ctx)
	if errors.Is(err, board.ErrTooManyProjects) && s.Settings.PinnedProject == "" {
		page, err := vikunja.ReadPage[vikunja.Project](ctx, s.Call, vikunja.ListProjects, nil, 1, 1)
		return page.Total, err
	}
	return len(projects), err
}

func readBoard(ctx context.Context, s *board.Session) (*policyBoard, error) {
	if s.Policy.Project == "" {
		return nil, nil
	}
	found, err := s.OfPolicy(ctx)
	if errors.Is(err, board.ErrTooManyProjects) {
		return &policyBoard{Name: s.Policy.Project, Problem: err.Error()}, nil
	}
	visible := len(found) > 0
	shown := &policyBoard{Name: s.Policy.Project, Visible: &visible}
	switch {
	case len(found) == 0 && s.Settings.PinnedProject != "":
		shown.Problem = "VIKUNJA_MCP_PINNED_PROJECT limits this server to another project, or the config file has a wrong name, " +
			"so its labels.allowed and lanes.severity_needs_bug apply to no write."
	case len(found) == 0:
		shown.Problem = "This account can use no project with exactly this id, title or identifier, so labels.allowed and " +
			"lanes.severity_needs_bug apply to no write. Check the name and the access of the account."
	case len(found) > 1:
		shown.Problem = fmt.Sprintf("%d projects have this name. labels.allowed and lanes.severity_needs_bug apply to each of them, "+
			"and a tool that uses the board by default needs the project in the call.", len(found))
	}
	return shown, err
}

// readAccount never fails: a token that may not read its own account can still do all the work.
func readAccount(ctx context.Context, s *board.Session) account {
	var user vikunja.User
	if err := s.Get(ctx, vikunja.ReadUser, nil, &user); err != nil || user.ID == 0 {
		return account{Kind: "unknown"}
	}
	found := account{ID: &user.ID, Username: &user.Username, Kind: "user"}
	if user.BotOwnerID > 0 {
		found.Kind, found.OwnerID = "bot", &user.BotOwnerID
	}
	return found
}

type listProjectsArgs struct {
	IncludeArchived args.Bool `json:"include_archived"`
}

type listProjectsResult struct {
	Count int `json:"count"`
	vikunja.Meta
	Projects []project `json:"projects"`
}

type project struct {
	ID              int64  `json:"id"`
	Title           string `json:"title"`
	Identifier      string `json:"identifier"`
	Description     string `json:"description,omitempty"`
	Owner           string `json:"owner,omitempty"`
	ParentProjectID int64  `json:"parent_project_id,omitzero"`
	IsArchived      bool   `json:"is_archived"`
	IsFavorite      bool   `json:"is_favorite"`
}

func showProject(from vikunja.Project) project {
	shown := project{
		ID: from.ID, Title: from.Title, Identifier: from.Identifier, Description: richtext.ToMarkdown(from.Description),
		ParentProjectID: from.ParentProjectID, IsArchived: from.IsArchived, IsFavorite: from.IsFavorite,
	}
	if from.Owner != nil {
		shown.Owner = from.Owner.Username
	}
	return shown
}

var listProjects = tool[listProjectsArgs, listProjectsResult]{
	name:        "vikunja_list_projects",
	description: "List the projects that this account can see. Archived ones are left out unless include_archived is true.",
	readOnly:    true,
	run: func(ctx context.Context, s *board.Session, in listProjectsArgs) (listProjectsResult, error) {
		var projects []vikunja.Project
		var err error
		if in.IncludeArchived && s.Settings.PinnedProject == "" {
			projects, err = vikunja.ReadAll[vikunja.Project](ctx, s.Call, vikunja.ListProjects, url.Values{"is_archived": {"true"}})
		} else {
			projects, err = s.Projects(ctx)
		}
		result := listProjectsResult{Count: len(projects), Projects: []project{}}
		for _, one := range projects {
			result.Projects = append(result.Projects, showProject(one))
		}
		result.Meta = vikunja.Meta{Page: 1, PerPage: max(vikunja.PerPage, len(projects)), Total: len(projects), TotalPages: 1}
		return result, err
	},
}
