package tools_test

import (
	json "encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/tools"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const (
	doctorWorkflowPerms = `{"permissions":{` +
		`"labels":["create","delete","read_all"],` +
		`"other":["user"],` +
		`"projects":["read_all","read_one","tasks_by_index","users_search","views_buckets_tasks","views_buckets_tasks_update"],` +
		`"projects_views":["read_all"],` +
		`"tasks":["create","delete","read_all","read_one","update"],` +
		`"tasks_assignees":["create","delete","update_bulk"],` +
		`"tasks_comments":["create","read_all"],` +
		`"tasks_labels":["create","delete"],` +
		`"tasks_relations":["create","delete"]` +
		`}}`

	doctorWorkflowWithCreatePerms = `{"permissions":{` +
		`"labels":["create","delete","read_all"],` +
		`"other":["user"],` +
		`"projects":["create","read_all","read_one","tasks_by_index","users_search","views_buckets_tasks","views_buckets_tasks_update"],` +
		`"projects_views":["read_all"],` +
		`"tasks":["create","delete","read_all","read_one","update"],` +
		`"tasks_assignees":["create","delete","update_bulk"],` +
		`"tasks_comments":["create","read_all"],` +
		`"tasks_labels":["create","delete"],` +
		`"tasks_relations":["create","delete"]` +
		`}}`

	doctorReadOnlyPerms = `{"permissions":{` +
		`"labels":["read_all"],` +
		`"other":["user"],` +
		`"projects":["read_all","read_one","tasks_by_index","views_buckets_tasks"],` +
		`"projects_views":["read_all"],` +
		`"tasks":["read_all","read_one"],` +
		`"tasks_comments":["read_all"]` +
		`}}`

	doctorAdminPerms = `{"permissions":{` +
		`"labels":["create","delete","read_all"],` +
		`"other":["user"],` +
		`"projects":["create","read_all","read_one","tasks_by_index","users_search","views_buckets_tasks","views_buckets_tasks_update"],` +
		`"projects_teams":["create"],` +
		`"projects_users":["create"],` +
		`"projects_views":["read_all"],` +
		`"tasks":["create","delete","read_all","read_one","update"],` +
		`"tasks_assignees":["create","delete","update_bulk"],` +
		`"tasks_comments":["create","read_all"],` +
		`"tasks_labels":["create","delete"],` +
		`"tasks_relations":["create","delete"],` +
		`"teams":["create","read_all"],` +
		`"teams_members":["create","delete"]` +
		`}}`
)

// said reports whether doctor knows about the token, and says want.
func said(valid *bool, want bool) bool { return valid != nil && *valid == want }

func newDoctorBackend(t *testing.T, handler http.HandlerFunc, table map[string]config.Actor, pinned string,
	env map[string]string, tweak ...func(*config.Settings, *config.Policy),
) (tools.Backend, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("doctor issued non-GET request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)

	actors, err := config.NewActors(table, pinned, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	policy, err := config.LoadPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	settings := config.Settings{
		URL:         srv.URL,
		Timezone:    time.UTC,
		Timeout:     5 * time.Second,
		Deadline:    15 * time.Second,
		PinnedActor: pinned,
	}
	for _, fn := range tweak {
		fn(&settings, &policy)
	}
	return tools.Backend{
		Settings: settings,
		Policy:   policy,
		Actors:   actors,
		Client:   vikunja.NewClient(srv.URL, settings.Timeout, nil),
		Log:      slog.New(slog.DiscardHandler),
	}, srv
}

func doctorProjectsJSON(items string, total int) string {
	pages := 0
	if total > 0 {
		pages = (total + 49) / 50
	}
	return fmt.Sprintf(`{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":%d}`, items, total, pages)
}

func TestRunDoctorModesAndAccounts(t *testing.T) {
	for _, tc := range []struct {
		name         string
		perms        string
		userJSON     string
		wantMode     string
		wantKind     string
		wantOwnerID  *int64
		wantOptional []string
		tweak        func(*config.Settings, *config.Policy)
	}{
		{
			name:     "standard_bot_with_optional_projects_create",
			perms:    doctorWorkflowWithCreatePerms,
			userJSON: `{"id":12,"username":"ops-bot","name":"Ops Bot Display","bot_owner_id":7,"email":"bot@example.com"}`,
			wantMode: "standard",
			wantKind: "bot",
			wantOwnerID: func() *int64 {
				id := int64(7)
				return &id
			}(),
			wantOptional: []string{"projects.create"},
		},
		{
			name:         "standard_regular_user",
			perms:        doctorWorkflowPerms,
			userJSON:     `{"id":9,"username":"alex","name":"Alex Person","bot_owner_id":0,"email":"alex@example.com"}`,
			wantMode:     "standard",
			wantKind:     "regular",
			wantOptional: []string{},
		},
		{
			name:         "read_only_mode",
			perms:        doctorReadOnlyPerms,
			userJSON:     `{"id":9,"username":"reader","bot_owner_id":0}`,
			wantMode:     "read_only",
			wantKind:     "regular",
			wantOptional: []string{},
			tweak:        func(s *config.Settings, _ *config.Policy) { s.ReadOnlyTools = true },
		},
		{
			name:         "admin_mode",
			perms:        doctorAdminPerms,
			userJSON:     `{"id":15,"username":"admin-bot","bot_owner_id":3}`,
			wantMode:     "admin",
			wantKind:     "bot",
			wantOptional: []string{},
			wantOwnerID: func() *int64 {
				id := int64(3)
				return &id
			}(),
			tweak: func(s *config.Settings, _ *config.Policy) { s.AdminTools = true },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tweaks []func(*config.Settings, *config.Policy)
			if tc.tweak != nil {
				tweaks = append(tweaks, tc.tweak)
			}
			backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/info":
					if _, hasAuth := r.Header["Authorization"]; hasAuth {
						t.Error("info request must not include Authorization")
					}
					fmt.Fprint(w, `{"version":"v2.9.1"}`)
				case "/api/v2/token/test":
					fmt.Fprint(w, tc.perms)
				case "/api/v2/user":
					fmt.Fprint(w, tc.userJSON)
				case "/api/v2/projects":
					fmt.Fprint(w, doctorProjectsJSON(`{"id":2,"title":"Beta","identifier":"BETA"},{"id":1,"title":"Alpha","identifier":"ALPHA"}`, 2))
				default:
					http.NotFound(w, r)
				}
			}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"}, tweaks...)

			report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
			if err != nil {
				t.Fatalf("RunDoctor returned error: %v", err)
			}
			if !report.OK {
				t.Fatalf("expected OK report, got server=%+v actors=%+v", report.Server, report.Actors)
			}
			if report.Mode != tc.wantMode || !report.Server.Reachable || report.Server.Supported == nil || !*report.Server.Supported {
				t.Errorf("unexpected header: mode=%q server=%+v", report.Mode, report.Server)
			}
			if len(report.NotChecked) != 3 {
				t.Errorf("expected 3 not_checked items, got %v", report.NotChecked)
			}
			if len(report.Actors) != 1 {
				t.Fatalf("expected 1 actor, got %d", len(report.Actors))
			}
			a := report.Actors[0]
			if !a.TokenPresent || !said(a.TokenValid, true) || a.Account.Kind != tc.wantKind {
				t.Errorf("unexpected actor: %+v", a)
			}
			if (a.Account.OwnerID == nil) != (tc.wantOwnerID == nil) ||
				(tc.wantOwnerID != nil && *a.Account.OwnerID != *tc.wantOwnerID) {
				t.Errorf("got OwnerID=%v want %v", a.Account.OwnerID, tc.wantOwnerID)
			}
			if !slices.Equal(a.OptionalPermissions, tc.wantOptional) {
				t.Errorf("optional=%v want %v", a.OptionalPermissions, tc.wantOptional)
			}
			if a.ProjectsVisible == nil || *a.ProjectsVisible != 2 || len(a.Projects) != 2 || a.Projects[0].ID != 1 || a.Projects[1].ID != 2 {
				t.Errorf("projects=%+v visible=%v", a.Projects, a.ProjectsVisible)
			}
		})
	}
}

func TestRunDoctorPermissionsAndTokenFailures(t *testing.T) {
	t.Run("missing_and_unnecessary_in_read_only", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.8.0"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, `{"permissions":{"labels":["read_all"],"projects":["create","read_all","read_one","tasks_by_index","views_buckets_tasks"],"projects_views":["read_all"],"tasks":["create","read_all","read_one"],"tasks_comments":["read_all"]}}`)
			case "/api/v2/user":
				t.Error("should skip /api/v2/user when other.user is missing")
				w.WriteHeader(http.StatusUnauthorized)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Alpha","identifier":"A"}`, 1))
			default:
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"}, func(s *config.Settings, _ *config.Policy) {
			s.ReadOnlyTools = true
		})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if report.OK {
			t.Fatal("expected report.OK=false")
		}
		a := report.Actors[0]
		if !slices.Equal(a.MissingPermissions, []string{"other.user"}) {
			t.Errorf("missing=%v", a.MissingPermissions)
		}
		if !slices.Equal(a.UnnecessaryPermissions, []string{"projects.create", "tasks.create"}) {
			t.Errorf("unnecessary=%v", a.UnnecessaryPermissions)
		}
		if a.Account.Kind != "unknown" {
			t.Errorf("account.kind=%q, want unknown", a.Account.Kind)
		}
	})

	for name, answer := range map[string]struct {
		status int
		body   string
	}{"proxy_401": {401, `{}`}, "proxy_403": {403, "<html>Forbidden"}, "login_page": {200, "<html>Sign in"}} {
		t.Run(name+"_does_not_judge_the_token", func(t *testing.T) {
			backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(answer.status)
				fmt.Fprint(w, answer.body)
			}, nil, "", map[string]string{"VIKUNJA_TOKEN": "tok-synthetic"})
			report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
			if err != nil {
				t.Fatal(err)
			}
			a := report.Actors[0]
			if report.OK || a.TokenValid != nil || len(a.Problems) != 1 || strings.Contains(a.Problems[0], "is not valid") {
				t.Errorf("unexpected report: %+v", report)
			}
			for _, text := range []string{report.Server.Error, a.Problems[0]} {
				if !strings.Contains(text, "VIKUNJA_HEADERS_FILE") {
					t.Errorf("no hint about a proxy: %q", text)
				}
			}
		})
	}

	t.Run("invalid_token_401", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.9.0"}`)
			case "/api/v2/token/test":
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"code":11,"message":"invalid token"}`)
			default:
				t.Errorf("unexpected request after invalid token: %s", r.URL.Path)
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if report.OK || !report.Actors[0].TokenPresent || !said(report.Actors[0].TokenValid, false) || len(report.Actors[0].Problems) == 0 {
			t.Errorf("unexpected report: %+v", report)
		}
	})

	t.Run("sam_and_sam2_unusable_file_no_collision", func(t *testing.T) {
		emptyFile := filepath.Join(t.TempDir(), "sam-empty-token")
		if err := os.WriteFile(emptyFile, []byte("  \n"), 0o600); err != nil {
			t.Fatal(err)
		}
		missingFile := filepath.Join(t.TempDir(), "sam2-missing-token")
		infoOnly := func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/info" {
				fmt.Fprint(w, `{"version":"2.9.0"}`)
				return
			}
			http.NotFound(w, r)
		}

		t.Run("empty_file_and_missing_file", func(t *testing.T) {
			table := map[string]config.Actor{
				"sam":  {Username: "sam", TokenFile: emptyFile},
				"sam2": {Username: "sam2", TokenFile: missingFile},
			}
			backend, _ := newDoctorBackend(t, infoOnly, table, "", nil)
			report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if report.OK || len(report.Actors) != 2 {
				t.Fatalf("unexpected report: ok=%t actors=%+v", report.OK, report.Actors)
			}
			sam, sam2 := report.Actors[0], report.Actors[1]
			samProblems := strings.Join(sam.Problems, "\n")
			sam2Problems := strings.Join(sam2.Problems, "\n")
			if sam.Name != "sam" || sam.TokenSource != "file" || sam.TokenSetting != "actors.sam.token_file" || sam.TokenPresent ||
				!strings.Contains(samProblems, "is empty") || strings.Contains(samProblems, "sam2") || strings.Contains(samProblems, "cannot read the file") {
				t.Errorf("unexpected sam: %+v", sam)
			}
			if sam2.Name != "sam2" || sam2.TokenSource != "file" || sam2.TokenSetting != "actors.sam2.token_file" || sam2.TokenPresent ||
				!strings.Contains(sam2Problems, "cannot read the file") || strings.Contains(sam2Problems, "is empty") || strings.Contains(sam2Problems, "actors.sam.token_file") {
				t.Errorf("unexpected sam2: %+v", sam2)
			}
		})

		t.Run("unset_env_and_missing_file", func(t *testing.T) {
			table := map[string]config.Actor{
				"sam":  {Username: "sam", TokenEnv: "TOK_SAM"},
				"sam2": {Username: "sam2", TokenFile: missingFile},
			}
			backend, _ := newDoctorBackend(t, infoOnly, table, "", nil)
			report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if report.OK || len(report.Actors) != 2 {
				t.Fatalf("unexpected report: ok=%t actors=%+v", report.OK, report.Actors)
			}
			sam, sam2 := report.Actors[0], report.Actors[1]
			samProblems := strings.Join(sam.Problems, "\n")
			sam2Problems := strings.Join(sam2.Problems, "\n")
			if sam.Name != "sam" || sam.TokenSource != "env" || sam.TokenSetting != "TOK_SAM" || sam.TokenPresent ||
				!strings.Contains(samProblems, "TOK_SAM") || strings.Contains(samProblems, "sam2") {
				t.Errorf("unexpected sam: %+v", sam)
			}
			if sam2.Name != "sam2" || sam2.TokenSource != "file" || sam2.TokenSetting != "actors.sam2.token_file" || sam2.TokenPresent ||
				!strings.Contains(sam2Problems, "cannot read the file") {
				t.Errorf("unexpected sam2: %+v", sam2)
			}
		})
	})

	t.Run("multi_actor_one_unreadable_file_still_checks_other", func(t *testing.T) {
		validFile := filepath.Join(t.TempDir(), "good-token")
		if err := os.WriteFile(validFile, []byte("synthetic-doctor-good-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		missingFile := filepath.Join(t.TempDir(), "missing-token")
		table := map[string]config.Actor{
			"alex": {Username: "alex", TokenFile: missingFile},
			"sam":  {Username: "sam", TokenFile: validFile},
		}
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.9.0"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, doctorWorkflowPerms)
			case "/api/v2/user":
				fmt.Fprint(w, `{"id":5,"username":"sam"}`)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
			default:
				http.NotFound(w, r)
			}
		}, table, "", nil)

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if report.OK || len(report.Actors) != 2 {
			t.Fatalf("unexpected report: ok=%t actors=%+v", report.OK, report.Actors)
		}
		alex, sam := report.Actors[0], report.Actors[1]
		if alex.Name != "alex" || alex.TokenSource != "file" || alex.TokenSetting != "actors.alex.token_file" || alex.TokenPresent || len(alex.Problems) == 0 {
			t.Errorf("unexpected alex: %+v", alex)
		}
		if sam.Name != "sam" || sam.TokenSource != "file" || !sam.TokenPresent || !said(sam.TokenValid, true) || len(sam.Problems) != 0 {
			t.Errorf("unexpected sam: %+v", sam)
		}
	})
}

func TestRunDoctorServerStates(t *testing.T) {
	t.Run("unreachable_skips_actor_api_but_reports_missing_token", func(t *testing.T) {
		backend, srv := newDoctorBackend(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}, nil, "", nil)
		srv.Close()

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if report.OK || report.Server.Reachable || report.Server.Error == "" {
			t.Errorf("unexpected server: ok=%t server=%+v", report.OK, report.Server)
		}
		if report.Actors[0].TokenPresent || len(report.Actors[0].Problems) == 0 {
			t.Errorf("expected missing token diagnostic: %+v", report.Actors[0])
		}
	})

	t.Run("redirect_sets_unreachable_and_skips_actor_api", func(t *testing.T) {
		var tokenCalls atomic.Int32
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/info" {
				w.Header().Set("Location", "/other")
				w.WriteHeader(http.StatusFound)
				return
			}
			tokenCalls.Add(1)
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if report.OK || report.Server.Reachable || tokenCalls.Load() != 0 {
			t.Errorf("ok=%t server=%+v tokenCalls=%d", report.OK, report.Server, tokenCalls.Load())
		}
	})

	for _, ver := range []string{"2.7.9", "2.8.0-rc.1"} {
		t.Run("old_version_"+ver, func(t *testing.T) {
			backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/info":
					fmt.Fprintf(w, `{"version":%q}`, ver)
				case "/api/v2/token/test":
					fmt.Fprint(w, doctorWorkflowPerms)
				case "/api/v2/user":
					fmt.Fprint(w, `{"id":1,"username":"alex"}`)
				case "/api/v2/projects":
					fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
				default:
					http.NotFound(w, r)
				}
			}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

			report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if report.OK || report.Server.Supported == nil || *report.Server.Supported || !strings.Contains(report.Server.Error, "2.8.0") {
				t.Errorf("unexpected server: ok=%t server=%+v", report.OK, report.Server)
			}
		})
	}

	t.Run("non_semver_dev_version_is_warning_only", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"dev-build-abc"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, doctorWorkflowPerms)
			case "/api/v2/user":
				fmt.Fprint(w, `{"id":1,"username":"alex"}`)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
			default:
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !report.OK || report.Server.Supported != nil || report.Server.Note == "" || report.Server.Error != "" {
			t.Errorf("unexpected server: ok=%t server=%+v", report.OK, report.Server)
		}
	})

	t.Run("clear_text_address_is_a_note_only", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"dev-build-abc"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, doctorWorkflowPerms)
			case "/api/v2/user":
				fmt.Fprint(w, `{"id":1,"username":"alex"}`)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
			default:
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})
		backend.Settings.URL = "http://vikunja.example.com" // The client still asks the fake.

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		note := report.Server.Note
		if !report.OK || !strings.Contains(note, "as semver") || !strings.Contains(note, "; VIKUNJA_URL uses http") ||
			strings.Contains(note, "synthetic-doctor-token-value") {
			t.Errorf("ok=%t note=%q", report.OK, note)
		}
	})

	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(fmt.Sprintf("info_http_%d_still_probes_token", status), func(t *testing.T) {
			var tokenCalls atomic.Int32
			backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/info":
					w.WriteHeader(status)
					fmt.Fprint(w, `{"message":"info unavailable"}`)
				case "/api/v2/token/test":
					tokenCalls.Add(1)
					fmt.Fprint(w, doctorWorkflowPerms)
				case "/api/v2/user":
					fmt.Fprint(w, `{"id":1,"username":"alex"}`)
				case "/api/v2/projects":
					fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
				default:
					http.NotFound(w, r)
				}
			}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

			report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if report.OK || report.Server.Error == "" || tokenCalls.Load() != 1 || !said(report.Actors[0].TokenValid, true) {
				t.Errorf("ok=%t server=%+v tokenCalls=%d actor=%+v", report.OK, report.Server, tokenCalls.Load(), report.Actors[0])
			}
		})
	}
}

func TestRunDoctorProjectsBoardAndUserErrors(t *testing.T) {
	t.Run("zero_visible_projects", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.9.0"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, doctorWorkflowPerms)
			case "/api/v2/user":
				fmt.Fprint(w, `{"id":1,"username":"alex"}`)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON("", 0))
			default:
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if report.OK || report.Actors[0].ProjectsVisible == nil || *report.Actors[0].ProjectsVisible != 0 {
			t.Errorf("unexpected report: %+v", report)
		}
	})

	t.Run("broken_pinned_project", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.9.0"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, doctorWorkflowPerms)
			case "/api/v2/user":
				fmt.Fprint(w, `{"id":1,"username":"alex"}`)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
			default:
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"}, func(s *config.Settings, p *config.Policy) {
			s.PinnedProject = "MISSING"
			p.Project = "MISSING"
		})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if report.OK || !strings.Contains(strings.Join(report.Actors[0].Problems, "\n"), "PROJECT_PIN_UNRESOLVED") {
			t.Errorf("unexpected report: %+v", report)
		}
	})

	t.Run("ambiguous_policy_project", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.9.0"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, doctorWorkflowPerms)
			case "/api/v2/user":
				fmt.Fprint(w, `{"id":1,"username":"alex"}`)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"A"},{"id":2,"title":"Demo","identifier":"B"}`, 2))
			default:
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"}, func(_ *config.Settings, p *config.Policy) {
			p.Project = "Demo"
		})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if report.OK || report.Actors[0].Board == nil || !strings.Contains(report.Actors[0].Board.Problem, "2 projects have this name") {
			t.Errorf("unexpected report: %+v", report)
		}
	})

	t.Run("permissions_not_shown", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.8.0"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, `{"$schema":"http://vikunja.example/api/v2/schemas/TokenTestBodyBody.json","message":"ok"}`)
			case "/api/v2/user":
				fmt.Fprint(w, `{"id":1,"username":"alex"}`)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
			default:
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		actor := report.Actors[0]
		if !report.OK || actor.TokenValid == nil || !*actor.TokenValid || len(actor.MissingPermissions) != 0 || actor.Account.Username != "alex" {
			t.Errorf("unexpected report: %+v", report)
		}
		if last := report.NotChecked[len(report.NotChecked)-1]; !strings.Contains(last, "permissions of the API token") {
			t.Errorf("the report does not say what it left out: %q", report.NotChecked)
		}
	})

	t.Run("invisible_policy_project", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.9.0"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, doctorWorkflowPerms)
			case "/api/v2/user":
				fmt.Fprint(w, `{"id":1,"username":"alex"}`)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
			default:
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"}, func(_ *config.Settings, p *config.Policy) {
			p.Project = "Other"
		})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if report.OK || report.Actors[0].Board == nil || report.Actors[0].Board.Visible == nil || *report.Actors[0].Board.Visible {
			t.Errorf("unexpected report: %+v", report)
		}
	})

	t.Run("user_500_keeps_unknown_and_records_problem", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.9.0"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, doctorWorkflowPerms)
			case "/api/v2/user":
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `{"message":"user error"}`)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
			default:
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if report.OK || report.Actors[0].Account.Kind != "unknown" || len(report.Actors[0].Problems) == 0 {
			t.Errorf("unexpected report: %+v", report)
		}
	})

	t.Run("user_403_keeps_unknown_without_extra_problem", func(t *testing.T) {
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.9.0"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, doctorWorkflowPerms)
			case "/api/v2/user":
				w.WriteHeader(http.StatusForbidden)
			case "/api/v2/projects":
				fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
			default:
				http.NotFound(w, r)
			}
		}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !report.OK || report.Actors[0].Account.Kind != "unknown" {
			t.Errorf("unexpected report: %+v", report)
		}
	})

	t.Run("truncated_projects_uses_count_and_checks_numeric_or_named_board", func(t *testing.T) {
		const total = 1001
		handler := func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/info":
				fmt.Fprint(w, `{"version":"2.9.0"}`)
			case "/api/v2/token/test":
				fmt.Fprint(w, doctorWorkflowPerms)
			case "/api/v2/user":
				fmt.Fprint(w, `{"id":1,"username":"alex"}`)
			case "/api/v2/projects":
				q := r.URL.Query()
				page, perPage := 1, 50
				fmt.Sscanf(q.Get("page"), "%d", &page)
				fmt.Sscanf(q.Get("per_page"), "%d", &perPage)
				start := (page - 1) * perPage
				end := min(start+perPage, total)
				var items []string
				for id := start + 1; id <= end; id++ {
					items = append(items, fmt.Sprintf(`{"id":%d,"title":"P%d"}`, id, id))
				}
				pages := (total + perPage - 1) / perPage
				fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`,
					strings.Join(items, ","), page, perPage, total, pages)
			case "/api/v2/projects/42":
				fmt.Fprint(w, `{"id":42,"title":"P42","identifier":"P42"}`)
			default:
				http.NotFound(w, r)
			}
		}

		backend, _ := newDoctorBackend(t, handler, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})
		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		a := report.Actors[0]
		if !report.OK || !a.ProjectsTruncated || a.ProjectsVisible == nil || *a.ProjectsVisible != total || len(a.Projects) != 0 {
			t.Errorf("unexpected truncated report: ok=%t actor=%+v", report.OK, a)
		}

		backendNamed, _ := newDoctorBackend(t, handler, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"},
			func(_ *config.Settings, p *config.Policy) { p.Project = "Demo" })
		reportNamed, err := tools.RunDoctor(t.Context(), backendNamed, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if reportNamed.OK || reportNamed.Actors[0].Board == nil || reportNamed.Actors[0].Board.Visible != nil {
			t.Errorf("unexpected named truncated report: ok=%t actor=%+v", reportNamed.OK, reportNamed.Actors[0])
		}

		backendNumeric, _ := newDoctorBackend(t, handler, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"},
			func(_ *config.Settings, p *config.Policy) { p.Project = "42" })
		reportNumeric, err := tools.RunDoctor(t.Context(), backendNumeric, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !reportNumeric.OK || reportNumeric.Actors[0].Board == nil ||
			reportNumeric.Actors[0].Board.Visible == nil || !*reportNumeric.Actors[0].Board.Visible ||
			reportNumeric.Actors[0].Board.Problem != "" {
			t.Errorf("unexpected numeric truncated report: ok=%t actor=%+v", reportNumeric.OK, reportNumeric.Actors[0])
		}
	})

	t.Run("env_token_file_unusable_reports_setting", func(t *testing.T) {
		missingFile := filepath.Join(t.TempDir(), "missing-env-token")
		backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/info" {
				fmt.Fprint(w, `{"version":"2.9.0"}`)
				return
			}
			http.NotFound(w, r)
		}, nil, "", map[string]string{"VIKUNJA_TOKEN_FILE": missingFile})

		report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		a := report.Actors[0]
		if report.OK || a.TokenSource != "file" || a.TokenSetting != "VIKUNJA_TOKEN_FILE" || a.TokenPresent || len(a.Problems) == 0 {
			t.Errorf("unexpected report: %+v", report)
		}
	})
}

func TestRunDoctorDoesNotSayToRunDoctor(t *testing.T) {
	backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "<!doctype html>")
	}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})

	report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, said := range append([]string{report.Server.Error}, report.Actors[0].Problems...) {
		if !strings.Contains(said, "or later at VIKUNJA_URL") || strings.Contains(said, vikunja.DoctorHint) {
			t.Errorf("got %q", said)
		}
	}
	if report.OK || len(report.Actors[0].Problems) == 0 {
		t.Errorf("unexpected report: %+v", report)
	}
}

func TestRunDoctorNoTokenOrEmailLeak(t *testing.T) {
	const (
		tok       = "synthetic-doctor-token-value"
		authTok   = "synthetic-doctor-auth-token"
		userEmail = "alice@example.com"
		ownEmail  = "owner@example.com"
	)
	backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/info":
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintf(w, `{"message":"leaked %s and %s"}`, tok, authTok)
		case "/api/v2/token/test":
			fmt.Fprintf(w, `{"permissions":{"other":["user"],"extra":[%q]}}`, tok)
		case "/api/v2/user":
			fmt.Fprintf(w, `{"id":4,"username":"alice-%s","name":%q,"email":%q,"bot_owner_id":0}`, tok, userEmail, userEmail)
		case "/api/v2/projects":
			fmt.Fprintf(w, `{"items":[{"id":1,"title":"Demo %s","identifier":"ID-%s","owner":{"id":2,"username":"owner","email":%q}}],"page":1,"per_page":50,"total":1,"total_pages":1}`, tok, tok, ownEmail)
		default:
			http.NotFound(w, r)
		}
	}, nil, "", map[string]string{"VIKUNJA_TOKEN": tok}, func(s *config.Settings, _ *config.Policy) {
		s.AuthToken = authTok
	})

	report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(report, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	raw := string(encoded)
	for _, forbidden := range []string{tok, authTok, userEmail, ownEmail, "@example.com"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("report leaked %q: %s", forbidden, raw)
		}
	}
	if !strings.Contains(raw, "[token]") {
		t.Errorf("expected scrubbed placeholder in report: %s", raw)
	}
}

func TestRunDoctorWarnsAboutAMissingAllowedLabelAndStaysOK(t *testing.T) {
	backend, _ := newDoctorBackend(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/info":
			fmt.Fprint(w, `{"version":"2.9.1"}`)
		case "/api/v2/token/test":
			fmt.Fprint(w, doctorWorkflowPerms)
		case "/api/v2/user":
			fmt.Fprint(w, `{"id":1,"username":"alex"}`)
		case "/api/v2/projects":
			fmt.Fprint(w, doctorProjectsJSON(`{"id":1,"title":"Demo","identifier":"DEMO"}`, 1))
		default:
			http.NotFound(w, r)
		}
	}, nil, "", map[string]string{"VIKUNJA_TOKEN": "synthetic-doctor-token-value"})
	backend.Policy.Project, backend.Policy.Labels.Allowed = "Demo", []string{"bug", "assessment"}

	report, err := tools.RunDoctor(t.Context(), backend, tools.DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK || len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "labels.waiting") {
		t.Errorf("ok=%t warnings=%q actors=%+v", report.OK, report.Warnings, report.Actors)
	}
}
