package board

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// The id 0 is that of no view that was read, so it is asked for like any other.
func TestAKanbanViewIsReadOnceForEachProject(t *testing.T) {
	s, paths := found(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"items":[{"id":7,"view_kind":"kanban"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
	})
	for _, project := range []int64{0, 3, 3, 4} {
		if view, err := s.Kanban(t.Context(), project); err != nil || view.ID != 7 {
			t.Errorf("project %d: got view %d and %v", project, view.ID, err)
		}
	}
	if want := []string{"/projects/0/views", "/projects/3/views", "/projects/4/views"}; !slices.Equal(*paths, want) {
		t.Errorf("requests %q, want %q", *paths, want)
	}
}

// What the search of a long list finds is not all labels, so the next title is looked for again.
func TestALongListOfLabelsIsNotKept(t *testing.T) {
	s, _ := found(t, func(w http.ResponseWriter, r *http.Request) {
		if title := r.URL.Query().Get("q"); title != "" {
			fmt.Fprintf(w, `{"items":[{"id":1,"title":%q}],"page":1,"per_page":50,"total":1,"total_pages":1}`, title)
			return
		}
		page := r.URL.Query().Get("page")
		rows := make([]string, 50)
		for i := range rows {
			rows[i] = fmt.Sprintf(`{"id":%s%02d,"title":"other"}`, page, i)
		}
		fmt.Fprintf(w, `{"items":[%s],"page":%s,"per_page":50,"total":1001,"total_pages":21}`, strings.Join(rows, ","), page)
	})
	for _, title := range []string{"api", "docs"} {
		known, err := s.KnownLabels(t.Context(), title)
		if err != nil || !slices.ContainsFunc(known, func(one vikunja.Label) bool { return one.Title == title }) {
			t.Errorf("%s: got %v and %v", title, known, err)
		}
	}
}

// An agent that says "me" has to learn which names count here.
func TestPeopleSaysWhichNameToGive(t *testing.T) {
	const start = `nobody with the username "me" can see project 3. `
	const share = ` If the person exists, share the project with them first`
	const known = `nobody with the username "kim" can see project 3. Share the project with them first`
	table := map[string]config.Actor{
		"sam": {TokenEnv: "A"}, "alex": {TokenEnv: "B"}, "bare": {TokenEnv: "C"},
	}
	boss := map[string]config.Actor{"sam": {TokenEnv: "A"}, "boss": {TokenEnv: "B", Username: "kim"}}
	for _, one := range []struct {
		name, pinned string
		table        map[string]config.Actor
		person, want string
	}{
		{"several actors", "", table, "me", start + "Give a username or the name of an actor (known actors: alex, bare, sam)." + share},
		{"a pinned server", "sam", table, "me", start + "Give a username or the name of an actor (known actors: sam)." + share},
		{"no actor with a username", "", nil, "me", start +
			"Give a username; vikunja_whoami shows that of the token's account in account.username, if the token may read it." + share},
		{"an unknown one in capitals", "", boss, "ME", strings.Replace(start, `"me"`, `"ME"`, 1) + "Give a username or the name of an actor (known actors: boss, sam)." + share},
		{"an actor who cannot see it", "", boss, "boss", known},
		{"the username of an actor", "", boss, "Kim", known},
		{"an actor of a server pinned to another", "sam", boss, "boss", known},
	} {
		t.Run(one.name, func(t *testing.T) {
			actors, err := config.NewActors(one.table, one.pinned, func(string) string { return "" })
			if err != nil {
				t.Fatal(err)
			}
			s, _ := found(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/user") {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			})
			s.Actors = actors
			_, err = s.People(t.Context(), 3, []string{one.person})
			if err == nil || err.Error() != one.want {
				t.Errorf("got %v, want %q", err, one.want)
			}
		})
	}
}

// Multiple missing lookups in one session ask GET /user at most once on success or permission refusal,
// while server errors and invalid tokens propagate without being cached.
func TestSelfIsReadAtMostOncePerSession(t *testing.T) {
	actors, err := config.NewActors(nil, "", func(name string) string {
		if strings.HasSuffix(name, "_FILE") {
			return ""
		}
		return "synthetic-secret"
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		userStatus  int
		userBody    string
		tokenStatus int
		wantCalls   int
		wantCode    string
	}{
		{"success", http.StatusOK, `{"id":4,"username":"bot-example","bot_owner_id":1}`, http.StatusOK, 1, NotFound},
		{"forbidden", http.StatusForbidden, `{"title":"forbidden"}`, http.StatusOK, 1, NotFound},
		{"not found", http.StatusNotFound, `{"title":"not found"}`, http.StatusOK, 1, NotFound},
		{"unauthorized missing permission", http.StatusUnauthorized, `{"message":"missing permission"}`, http.StatusOK, 1, NotFound},
		{"server error propagates uncached", http.StatusInternalServerError, `{"title":"broken"}`, http.StatusOK, 2, "http_500"},
		{"unauthorized invalid token propagates uncached", http.StatusUnauthorized, `{"message":"invalid token"}`, http.StatusUnauthorized, 2, "http_401"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, paths := found(t, func(w http.ResponseWriter, r *http.Request) {
				switch strings.TrimPrefix(r.URL.Path, "/api/v2") {
				case "/projects/3/users/search":
					fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
				case "/user":
					w.WriteHeader(tc.userStatus)
					fmt.Fprint(w, tc.userBody)
				case "/token/test":
					w.WriteHeader(tc.tokenStatus)
					fmt.Fprint(w, `{"message":"ok","permissions":{}}`)
				}
			})
			s.Actors = actors
			for _, name := range []string{"missing-one", "missing-two"} {
				_, err := s.People(t.Context(), 3, []string{name})
				var gotCode string
				if boardErr, ok := errors.AsType[*Error](err); ok {
					gotCode = boardErr.Code()
				} else if apiErr, ok := errors.AsType[*vikunja.Error](err); ok {
					gotCode = apiErr.Code()
				}
				if gotCode != tc.wantCode {
					t.Errorf("%s: got %v (code %q), want %s", name, err, gotCode, tc.wantCode)
				}
			}
			var userCalls int
			for _, p := range *paths {
				if p == "/user" {
					userCalls++
				}
			}
			if userCalls != tc.wantCalls {
				t.Errorf("GET /user called %d times, want %d (paths: %v)", userCalls, tc.wantCalls, *paths)
			}
		})
	}
}
