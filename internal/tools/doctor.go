package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

var doctorSemverPattern = regexp.MustCompile(`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

// DoctorOptions configures RunDoctor.
type DoctorOptions struct {
	Actor string
}

// DoctorReport is the structured result of a read-only doctor check.
type DoctorReport struct {
	OK         bool          `json:"ok"`
	URL        string        `json:"url"`
	Headers    []string      `json:"headers,omitempty"` // The names of VIKUNJA_HEADERS, never a value.
	Mode       string        `json:"mode"`
	Server     DoctorServer  `json:"server"`
	Actors     []DoctorActor `json:"actors"`
	NotChecked []string      `json:"not_checked"`
	Warnings   []string      `json:"warnings,omitempty"` // Of the configuration. They leave OK as it is.
}

// DoctorServer describes reachability and version compatibility of the Vikunja instance.
type DoctorServer struct {
	Reachable bool   `json:"reachable"`
	Version   string `json:"version,omitempty"`
	Supported *bool  `json:"supported"`
	Error     string `json:"error,omitempty"`
	Note      string `json:"note,omitempty"`
}

// DoctorActor describes token, permission, account, project, and board checks for one actor.
type DoctorActor struct {
	Name                   string          `json:"name"`
	Username               string          `json:"username,omitempty"`
	TokenSetting           string          `json:"token_setting,omitempty"`
	TokenSource            string          `json:"token_source"`
	TokenPresent           bool            `json:"token_present"`
	TokenValid             *bool           `json:"token_valid"` // Null when Vikunja did not say.
	Account                DoctorAccount   `json:"account"`
	MissingPermissions     []string        `json:"missing_permissions"`
	UnnecessaryPermissions []string        `json:"unnecessary_permissions"`
	OptionalPermissions    []string        `json:"optional_permissions"`
	ProjectsVisible        *int            `json:"projects_visible"`
	ProjectsTruncated      bool            `json:"projects_truncated"`
	Projects               []DoctorProject `json:"projects"`
	PinnedProject          string          `json:"pinned_project,omitempty"`
	Board                  *policyBoard    `json:"board,omitempty"`
	Problems               []string        `json:"problems"`

	permissionsNotShown bool
}

// DoctorAccount identifies the Vikunja account owning a token without decoding email or full name.
type DoctorAccount struct {
	Kind     string `json:"kind"`
	ID       *int64 `json:"id"`
	Username string `json:"username,omitempty"`
	OwnerID  *int64 `json:"owner_id"`
}

// DoctorProject summarizes a visible project without exposing owner metadata.
type DoctorProject struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Identifier string `json:"identifier,omitempty"`
	IsArchived bool   `json:"is_archived"`
}

// RunDoctor performs read-only HTTP GET diagnostics against Vikunja for the active actors (or only
// opts.Actor when specified). It never writes to Vikunja and scrubs loaded tokens from diagnostic
// strings.
func RunDoctor(ctx context.Context, backend Backend, opts DoctorOptions) (DoctorReport, error) {
	hide := tokenScrubber(backend.Actors, backend.Settings)
	// An error of Vikunja can say to run doctor, which the reader of this report has just done.
	scrub := func(text string) string { return strings.ReplaceAll(hide(text), vikunja.DoctorHint, "") }

	var actors []config.Actor
	if opts.Actor != "" {
		chosen, err := backend.Actors.Choose(opts.Actor)
		if err != nil {
			return DoctorReport{}, errors.New(scrub(err.Error()))
		}
		actors = []config.Actor{chosen}
	} else {
		actors = backend.Actors.Active()
	}

	mode := "standard"
	switch {
	case backend.Settings.ReadOnlyTools:
		mode = "read_only"
	case backend.Settings.AdminTools:
		mode = "admin"
	}

	report := DoctorReport{
		URL:    backend.Settings.URL,
		Mode:   mode,
		Actors: make([]DoctorActor, 0, len(actors)),
		NotChecked: []string{
			"per-project write vs read-only share rights (cannot be verified without writing to Vikunja)",
			"bot label edit/delete ownership (cannot be verified without writing to Vikunja)",
			"write-time board rules such as labels.allowed and lanes.severity_needs_bug (cannot be verified without writing to Vikunja)",
		},
	}

	for _, header := range backend.Settings.Headers {
		report.Headers = append(report.Headers, header.Name)
	}

	skipActorAPI := checkDoctorServer(ctx, backend.Client, &report.Server, scrub)
	if warning := backend.Settings.ClearTextWarning(); warning != "" {
		report.Server.Note = strings.TrimPrefix(report.Server.Note+"; "+warning, "; ")
	}

	if warning := backend.Policy.LabelVocabularyWarning(backend.Settings); warning != "" {
		report.Warnings = []string{scrub(warning)}
	}

	log := backend.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	unusable := backend.Actors.Unusable()

	for _, actor := range actors {
		report.Actors = append(report.Actors, checkDoctorActor(ctx, backend, actor, log, unusable, skipActorAPI, scrub))
	}
	if slices.ContainsFunc(report.Actors, func(one DoctorActor) bool { return one.permissionsNotShown }) {
		report.NotChecked = append(report.NotChecked, "permissions of the API token ("+vikunja.ErrPermissionsNotShown.Error()+")")
	}

	ok := report.Server.Reachable &&
		(report.Server.Supported == nil || *report.Server.Supported) &&
		report.Server.Error == ""
	for _, one := range report.Actors {
		if len(one.Problems) > 0 {
			ok = false
			break
		}
	}
	report.OK = ok
	return report, nil
}

func checkDoctorServer(ctx context.Context, client *vikunja.Client, out *DoctorServer, scrub func(string) string) bool {
	info, err := client.Info(ctx)
	if err != nil {
		failed, ok := errors.AsType[*vikunja.Error](err)
		if ok && (failed.Kind == vikunja.Network || failed.Kind == vikunja.Timeout || failed.Kind == vikunja.Redirect) {
			out.Reachable = false
			out.Error = scrub(failed.Error())
			return true
		}
		out.Reachable = true
		out.Error = scrub(err.Error())
		return false
	}
	out.Reachable = true
	out.Version = scrub(info.Version)
	supported, ok := isSupportedVikunjaVersion(info.Version)
	if !ok {
		out.Note = scrub(fmt.Sprintf("could not parse Vikunja version %q as semver; minimum supported version is %d.%d.%d",
			info.Version, vikunja.MinMajor, vikunja.MinMinor, vikunja.MinPatch))
		return false
	}
	out.Supported = &supported
	if !supported {
		out.Error = scrub(fmt.Sprintf("Vikunja %s is older than the minimum supported version %d.%d.%d",
			info.Version, vikunja.MinMajor, vikunja.MinMinor, vikunja.MinPatch))
	}
	return false
}

func isSupportedVikunjaVersion(raw string) (supported, parsed bool) {
	match := doctorSemverPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if match == nil {
		return false, false
	}
	major, err1 := strconv.ParseUint(match[1], 10, 64)
	minor, err2 := strconv.ParseUint(match[2], 10, 64)
	patch, err3 := strconv.ParseUint(match[3], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return false, false
	}
	coreCmp := cmp.Or(
		cmp.Compare(major, vikunja.MinMajor),
		cmp.Compare(minor, vikunja.MinMinor),
		cmp.Compare(patch, vikunja.MinPatch),
	)
	if coreCmp < 0 {
		return false, true
	}
	if coreCmp == 0 && match[4] != "" {
		return false, true
	}
	return true, true
}

func matchUnusableError(actorName string, unusable []error) (setting string, err error) {
	for _, prefix := range []string{"actors." + actorName + ".token_file", "VIKUNJA_TOKEN_FILE"} {
		for _, one := range unusable {
			if strings.HasPrefix(one.Error(), prefix+": ") {
				return prefix, one
			}
		}
	}
	return "", nil
}

func checkDoctorActor(ctx context.Context, backend Backend, actor config.Actor, log *slog.Logger,
	unusable []error, skipActorAPI bool, scrub func(string) string,
) DoctorActor {
	source := "env"
	if actor.TokenFile != "" {
		source = "file"
	}
	da := DoctorActor{
		Name:                   actor.Name,
		Username:               actor.Username,
		TokenSource:            source,
		TokenValid:             new(false),
		Account:                DoctorAccount{Kind: "unknown"},
		MissingPermissions:     []string{},
		UnnecessaryPermissions: []string{},
		OptionalPermissions:    []string{},
		Projects:               []DoctorProject{},
		PinnedProject:          backend.Settings.PinnedProject,
		Problems:               []string{},
	}

	token, err := backend.Actors.Token(actor)
	if err != nil {
		if actor.TokenFile != "" {
			if setting, unusableErr := matchUnusableError(actor.Name, unusable); unusableErr != nil {
				da.TokenSetting = setting
				da.Problems = append(da.Problems, scrub(unusableErr.Error()))
				return da
			}
		}
		da.TokenSetting = actor.TokenEnv
		da.Problems = append(da.Problems, scrub(err.Error()))
		return da
	}
	da.TokenPresent = true
	da.TokenSetting = token.Name
	da.TokenValid = nil

	if skipActorAPI {
		return da
	}

	call := backend.Client.Call(token)
	held, err := call.TokenPermissions(ctx)
	da.permissionsNotShown = errors.Is(err, vikunja.ErrPermissionsNotShown)
	if err != nil && !da.permissionsNotShown {
		if failed, ok := errors.AsType[*vikunja.Error](err); ok && failed.Reason == vikunja.TokenInvalid {
			da.TokenValid = new(false)
		}
		da.Problems = append(da.Problems, scrub(err.Error()))
		return da
	}
	da.TokenValid = new(true)

	if !da.permissionsNotShown {
		da.MissingPermissions, da.UnnecessaryPermissions, da.OptionalPermissions = vikunja.DiffPermissions(
			held, backend.Settings.ReadOnlyTools, backend.Settings.AdminTools,
		)
	}
	for i, perm := range da.UnnecessaryPermissions {
		da.UnnecessaryPermissions[i] = scrub(perm)
	}
	if len(da.MissingPermissions) > 0 {
		da.Problems = append(da.Problems, "missing required permissions: "+strings.Join(da.MissingPermissions, ", "))
	}
	if len(da.UnnecessaryPermissions) > 0 {
		da.Problems = append(da.Problems, "token has unnecessary permissions: "+strings.Join(da.UnnecessaryPermissions, ", "))
	}

	da.Account, err = readDoctorAccount(ctx, call, slices.Contains(da.MissingPermissions, vikunja.ReadUser.Permission))
	da.Account.Username = scrub(da.Account.Username)
	if err != nil {
		da.Problems = append(da.Problems, "read account: "+scrub(err.Error()))
	}

	s := &board.Session{
		Call:     call,
		Settings: backend.Settings,
		Policy:   backend.Policy,
		Actors:   backend.Actors,
		Actor:    actor,
		Log:      log,
	}

	projects, projectsErr := s.Projects(ctx)
	switch {
	case errors.Is(projectsErr, board.ErrTooManyProjects) && backend.Settings.PinnedProject == "":
		da.ProjectsTruncated = true
		count, countErr := countProjectsPage(ctx, s)
		if countErr != nil {
			da.Problems = append(da.Problems, scrub(countErr.Error()))
		} else {
			da.ProjectsVisible = &count
			if count == 0 {
				da.Problems = append(da.Problems, "no projects are visible to this account; share the needed projects with it")
			}
		}
	case projectsErr != nil:
		da.Problems = append(da.Problems, scrub(projectsErr.Error()))
	default:
		sorted := slices.Clone(projects)
		slices.SortFunc(sorted, func(a, b vikunja.Project) int {
			return cmp.Compare(a.ID, b.ID)
		})
		for _, one := range sorted {
			da.Projects = append(da.Projects, DoctorProject{
				ID:         one.ID,
				Title:      scrub(one.Title),
				Identifier: scrub(one.Identifier),
				IsArchived: one.IsArchived,
			})
		}
		count := len(sorted)
		da.ProjectsVisible = &count
		if count == 0 {
			da.Problems = append(da.Problems, "no projects are visible to this account; share the needed projects with it")
		}
	}

	if backend.Policy.Project != "" && (projectsErr == nil || da.ProjectsTruncated) {
		rules, boardErr := readBoard(ctx, s)
		if boardErr != nil {
			da.Problems = append(da.Problems, scrub(boardErr.Error()))
		} else if rules != nil {
			rules.Problem = scrub(rules.Problem)
			da.Board = rules
			if rules.Problem != "" {
				da.Problems = append(da.Problems, rules.Problem)
			}
		}
	}

	return da
}

// readDoctorAccount decodes only id, username, and bot_owner_id so email and full name never enter
// memory or output.
func readDoctorAccount(ctx context.Context, call *vikunja.Call, missingPermission bool) (DoctorAccount, error) {
	unknown := DoctorAccount{Kind: "unknown"}
	if missingPermission {
		return unknown, nil
	}
	var user struct {
		ID         int64  `json:"id"`
		Username   string `json:"username"`
		BotOwnerID int64  `json:"bot_owner_id"`
	}
	if err := call.Get(ctx, vikunja.ReadUser, nil, &user); err != nil {
		if failed, ok := errors.AsType[*vikunja.Error](err); ok &&
			(failed.Status == http.StatusUnauthorized || failed.Status == http.StatusForbidden || failed.Status == http.StatusNotFound) {
			return unknown, nil
		}
		return unknown, err
	}
	out := DoctorAccount{Kind: "unknown", Username: user.Username}
	if user.ID > 0 {
		id := user.ID
		out.ID = &id
	}
	switch {
	case user.BotOwnerID > 0:
		ownerID := user.BotOwnerID
		out.Kind = "bot"
		out.OwnerID = &ownerID
	case user.ID > 0:
		out.Kind = "regular"
	default:
		return unknown, nil
	}
	return out, nil
}
