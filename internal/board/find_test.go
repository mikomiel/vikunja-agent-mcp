package board

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// found is a session on a Vikunja that keeps the paths of the requests.
func found(t *testing.T, handler http.HandlerFunc) (*Session, *[]string) {
	t.Helper()
	paths := &[]string{}
	var mu sync.Mutex // The pages of a long list are asked for at the same time.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*paths = append(*paths, strings.TrimPrefix(r.URL.Path, "/api/v2"))
		mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(upstream.Close)
	return &Session{Call: vikunja.NewClient(upstream.URL, 5*time.Second, nil).Call(vikunja.Token{})}, paths
}

// Only "not found" and "not allowed" let the list decide what a number means.
func TestAProjectByIDIsReadWithoutTheList(t *testing.T) {
	const list = `{"items":[{"id":8,"title":"3"}],"page":1,"per_page":50,"total":1,"total_pages":1}`
	for _, one := range []struct {
		name, answer string
		status       int
		want         int64 // 0 is an error.
		paths        []string
	}{
		{"read", `{"id":3,"title":"Demo"}`, 200, 3, []string{"/projects/3"}},
		{"not found", `{}`, 404, 8, []string{"/projects/3", "/projects"}},
		{"not allowed", `{}`, 403, 8, []string{"/projects/3", "/projects"}},
		{"broken", `{}`, 500, 0, []string{"/projects/3"}},
		{"another one", `{"id":8,"title":"3"}`, 200, 0, []string{"/projects/3"}},
	} {
		s, paths := found(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v2/projects" {
				fmt.Fprint(w, list)
				return
			}
			w.WriteHeader(one.status)
			fmt.Fprint(w, one.answer)
		})
		got, err := s.Project(t.Context(), "3")
		if got.ID != one.want || (err == nil) != (one.want != 0) {
			t.Errorf("%s: got project %d and %v, want %d", one.name, got.ID, err, one.want)
		}
		if !slices.Equal(slices.Compact(*paths), one.paths) { // A broken answer can be asked again.
			t.Errorf("%s: requests %q, want %q", one.name, *paths, one.paths)
		}
	}
}

// A pin by id reads that project and nothing else, whatever the call asks for.
func TestAPinnedIDReadsNoOtherProject(t *testing.T) {
	s, paths := found(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"id":3,"title":"Demo"}`) })
	s.Settings.PinnedProject = "3"
	for _, find := range []func(args.Ref) (vikunja.Project, error){
		func(ref args.Ref) (vikunja.Project, error) { return s.Project(t.Context(), ref) },
		func(ref args.Ref) (vikunja.Project, error) { return s.ProjectByWholeName(t.Context(), ref) },
	} {
		if got, err := find("4"); err == nil {
			t.Errorf("another project was found: %d", got.ID)
		}
		if got, err := find("3"); err != nil || got.ID != 3 {
			t.Errorf("the pinned project: got %d and %v", got.ID, err)
		}
	}
	if !slices.Equal(*paths, []string{"/projects/3"}) {
		t.Errorf("requests %q", *paths)
	}
}

// Anybody can share a project whose title or identifier is a number. A lookup that fails says nothing about the id.
func TestANumberInTheSettingsIsOnlyAnID(t *testing.T) {
	const others = `{"id":8,"title":"42"},{"id":9,"title":"Garden","identifier":"42"},{"id":10,"title":"0"}`
	for _, one := range []struct {
		name, setting, rows string
		status, listStatus  int
		want                int64 // 0 is no project.
		refused             string
	}{
		{"not found", "42", others, 404, 200, 0, "PROJECT_PIN_UNRESOLVED"},
		{"not allowed", "42", others, 403, 200, 0, "PROJECT_PIN_UNRESOLVED"},
		{"only a title", "42", `{"id":8,"title":"42"}`, 404, 200, 0, "PROJECT_PIN_UNRESOLVED"},
		{"only an identifier", "42", `{"id":9,"title":"Garden","identifier":"42"}`, 404, 200, 0, "PROJECT_PIN_UNRESOLVED"},
		{"no id", "0", others, 404, 200, 0, "PROJECT_PIN_UNRESOLVED"},
		{"only in the list", "42", others + `,{"id":42,"title":"Demo"}`, 403, 200, 42, ""},
		{"a broken read", "42", others, 500, 200, 0, "500"},
		{"a broken list", "42", others, 404, 500, 0, "500"},
	} {
		session := func() *Session {
			s, _ := found(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v2/projects":
					w.WriteHeader(one.listStatus)
					fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, one.rows, strings.Count(one.rows, `"id"`))
				case "/api/v2/projects/10":
					fmt.Fprint(w, `{"id":10,"title":"0"}`)
				default:
					w.WriteHeader(one.status)
				}
			})
			return s
		}
		s := session()
		s.Settings.PinnedProject = one.setting
		pinned, err := s.Pinned(t.Context())
		if one.want != 0 && (err != nil || pinned.ID != one.want) {
			t.Errorf("%s: the pin is %v and %v, want %d", one.name, pinned, err, one.want)
		}
		if one.want == 0 && (err == nil || !strings.Contains(err.Error(), one.refused) ||
			one.refused == "500" && strings.Contains(err.Error(), "UNRESOLVED")) {
			t.Errorf("%s: the pin is %v and %v, want the error %s", one.name, pinned, err, one.refused)
		}
		s = session()
		s.Policy.Project = one.setting
		policy, err := s.OfPolicy(t.Context())
		if (err != nil) != (one.refused == "500") || one.want == 0 && len(policy) > 0 || one.want != 0 && !slices.Equal(ids(policy), []int64{one.want}) {
			t.Errorf("%s: the config file names %v and %v, want %d", one.name, ids(policy), err, one.want)
		}
		if is, err := s.IsBoard(t.Context(), 10); one.refused != "500" && (is || err != nil) {
			t.Errorf("%s: another project is the board: %t and %v", one.name, is, err)
		}
	}
}

// The exact owner of an Inbox wins, and another case counts only when one account can be meant.
func TestTheInboxOfAUsername(t *testing.T) {
	inbox := func(id int, owner string) string {
		return fmt.Sprintf(`{"id":%d,"title":"Inbox","owner":{"username":%q}}`, id, owner)
	}
	for _, one := range []struct {
		rows    []string
		want    int64 // 0 is an error.
		refused string
	}{
		{[]string{inbox(1, "Alex"), inbox(2, "alex")}, 2, ""},
		{[]string{inbox(1, "Alex"), inbox(2, "sam")}, 1, ""},
		{[]string{inbox(1, "Alex"), inbox(2, "ALEX")}, 0, "ALEX, Alex"},
		{[]string{inbox(2, "sam")}, 0, "no Inbox"},
	} {
		s, _ := found(t, func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"items":[%s],"page":1,"per_page":50,"total":%d,"total_pages":1}`, strings.Join(one.rows, ","), len(one.rows))
		})
		s.Actor = config.Actor{Username: "alex", DisplayName: "alex"}
		got, err := s.HomeProject(t.Context())
		if got.ID != one.want || (err == nil) != (one.want != 0) || err != nil && !strings.Contains(err.Error(), one.refused) {
			t.Errorf("%s: got project %d and %v, want %d", one.rows, got.ID, err, one.want)
		}
	}
}

// A list that is too long cannot say that no project has an id, but the direct read has been refused.
func TestAnIDThatCannotBeReadOnALongList(t *testing.T) {
	s, _ := found(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/projects" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		number, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var rows []string
		for id := 50*(number-1) + 1; id <= 50*number; id++ {
			rows = append(rows, fmt.Sprintf(`{"id":%d,"title":"other"}`, id))
		}
		fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":50,"total":1001,"total_pages":21}`, strings.Join(rows, ","), number)
	})
	_, err := s.Project(t.Context(), "9999")
	if !errors.Is(err, ErrTooManyProjects) || !strings.Contains(err.Error(), "no project with the id 9999") {
		t.Errorf("got %v", err)
	}
}

// A project that cannot be read by its id can still be the board, whose labels are limited.
func TestTheBoardThatCannotBeReadByItsID(t *testing.T) {
	for _, total := range []int{1, 1001} {
		s, _ := found(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/projects/3":
				w.WriteHeader(http.StatusForbidden)
			case "/api/v2/projects": // The board is in the first page.
				number, _ := strconv.Atoi(r.URL.Query().Get("page"))
				rows := []string{`{"id":3,"title":"Demo"}`}
				for id := 2; total > 1 && id <= 50; id++ {
					rows = append(rows, fmt.Sprintf(`{"id":%d,"title":"other"}`, 50*number+id))
				}
				fmt.Fprintf(w, `{"items":[%s],"page":%d,"per_page":50,"total":%d,"total_pages":%d}`,
					strings.Join(rows, ","), number, total, (total+49)/50)
			default:
				fmt.Fprint(w, `{"items":[],"page":1,"per_page":50,"total":0,"total_pages":0}`)
			}
		})
		s.Policy.Project, s.Policy.Labels.Allowed = "Demo", []string{"docs"}
		labels, err := s.Labels(t.Context(), 3, []string{"other"})
		failed, _ := errors.AsType[*Error](err)
		if total == 1 && (failed == nil || failed.Code() != Refused) || total > 1 && !errors.Is(err, ErrTooManyProjects) {
			t.Errorf("%d projects: got %v and %v", total, labels, err)
		}
	}
}
