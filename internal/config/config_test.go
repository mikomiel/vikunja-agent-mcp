package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

func from(environment map[string]string) config.Environment {
	return func(name string) (string, bool) {
		value, set := environment[name]
		return value, set
	}
}

func TestDefaults(t *testing.T) {
	got, err := config.Load(from(nil))
	want := config.Settings{
		URL: "http://localhost:3456", Timezone: time.UTC, Timeout: 30 * time.Second, Deadline: time.Minute, Address: "127.0.0.1:8000",
	}
	if err != nil || got != want {
		t.Errorf("got %+v and %v, want %+v", got, err, want)
	}
}

func TestSettingsThatAreRefused(t *testing.T) {
	for _, one := range []struct {
		environment map[string]string
		contains    string
	}{
		{map[string]string{"VIKUNJA_URL": "vikunja.example.com"}, "VIKUNJA_URL"},
		{map[string]string{"VIKUNJA_URL": "https://alex:hidden@vikunja.example.com"}, "without credentials"},
		{map[string]string{"VIKUNJA_URL": "https://vikunja.example.com?"}, "a query"},
		{map[string]string{"VIKUNJA_URL": "https://vikunja.example.com#"}, "a fragment"},
		{map[string]string{"VIKUNJA_TZ": "Mars/Base"}, "VIKUNJA_TZ"},
		{map[string]string{"VIKUNJA_TIMEOUT": "0"}, "VIKUNJA_TIMEOUT"},
		{map[string]string{"VIKUNJA_TIMEOUT": "1e-10"}, "VIKUNJA_TIMEOUT"},
		{map[string]string{"VIKUNJA_DEADLINE": "NaN"}, "VIKUNJA_DEADLINE"},
		{map[string]string{"VIKUNJA_MCP_ADMIN_TOOLS": "maybe"}, "VIKUNJA_MCP_ADMIN_TOOLS"},
		{map[string]string{"VIKUNJA_MCP_READ_ONLY": "maybe"}, "VIKUNJA_MCP_READ_ONLY"},
		{map[string]string{"VIKUNJA_MCP_READ_ONLY": "true", "VIKUNJA_MCP_ADMIN_TOOLS": "true"}, "cannot both be true"},
		{map[string]string{"VIKUNJA_MCP_TRANSPORT": "sse"}, "VIKUNJA_MCP_TRANSPORT"},
		{map[string]string{"VIKUNJA_MCP_PORT": "70000"}, "VIKUNJA_MCP_PORT"},
		{map[string]string{"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_HOST": "0.0.0.0"}, "VIKUNJA_MCP_AUTH_TOKEN"},
		{map[string]string{"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_HOST": "0.0.0.0", "VIKUNJA_MCP_AUTH_TOKEN": " \t "},
			"VIKUNJA_MCP_AUTH_TOKEN"},
		{map[string]string{"VIKUNJA_MCP_PINNED_PROJECT": ""}, "VIKUNJA_MCP_PINNED_PROJECT is set but blank"},
		{map[string]string{"VIKUNJA_MCP_PINNED_ACTOR": " "}, "VIKUNJA_MCP_PINNED_ACTOR is set but blank"},
		{map[string]string{"VIKUNJA_MCP_CONFIG": " "}, "VIKUNJA_MCP_CONFIG is set but blank"},
		{map[string]string{"VIKUNJA_MCP_AUTH_TOKEN": ""}, "VIKUNJA_MCP_AUTH_TOKEN is set but blank"},
		{map[string]string{"VIKUNJA_MCP_AUTH_TOKEN_FILE": " "}, "VIKUNJA_MCP_AUTH_TOKEN_FILE is set but blank"},
	} {
		_, err := config.Load(from(one.environment))
		if err == nil || !strings.Contains(err.Error(), one.contains) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%v: got %v, want an error with %q", one.environment, err, one.contains)
		}
	}
}

func TestPolicy(t *testing.T) {
	for _, one := range []struct {
		name, file, err string
	}{
		{"a full file", "project = 'Demo'\n[lanes]\n[labels]\nallowed = ['docs']\nimmutable = []\n[severities.p1]\npriority = 4\nlane = 'Urgent'", ""},
		{"an unknown key", "[labels]\nbugs = 'x'", "unknown key in the config file: labels.bugs"},
		{"another type", "project = 5", "read the config file"},
		{"no TOML", "project", "read the config file"},
		{"an empty text", "[labels]\nepic = ' '", "labels.epic in the config file must not be empty"},
		{"an empty text in a list", "[lanes]\nblocking = ['On Hold', '']", "lanes.blocking in the config file must not be empty"},
		{"no severity", "[severities]", "severities in the config file must not be empty"},
		{"no actor", "[actors]", "actors in the config file must not be empty"},
		{"one severity in two spellings", "[severities.p1]\npriority = 1\n[severities.P1]\npriority = 2", "the severity P1 is there twice"},
		{"a priority out of range", "[severities.P1]\npriority = 6", "severities.P1.priority"},
		{"two severities with one priority", "[severities.A]\npriority = 2\n[severities.B]\npriority = 2", "A and B have the same priority"},
		{"a severity named by a number", "[severities.1]\npriority = 4", "the severity 1 must not be a number"},
		{"an assessment like a bug", "[labels]\nassessment = 'Bug'", "labels.assessment and labels.bug must not have the same title"},
		{"an assessment like deferred work", "[labels]\nassessment = 'Backlog'", "labels.assessment and labels.deferred must not have the same title"},
		{"an assessment like an epic", "[labels]\nepic = 'assessment'", "labels.assessment and labels.epic must not have the same title"},
	} {
		t.Run(one.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(one.file), 0o600); err != nil {
				t.Fatal(err)
			}
			policy, err := config.LoadPolicy(path)
			if one.err != "" {
				if err == nil || !strings.Contains(err.Error(), one.err) {
					t.Errorf("got %v, want %q", err, one.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if policy.Severities["P1"].Lane != "Urgent" || len(policy.Severities) != 1 || policy.Labels.Bug != "bug" {
				t.Errorf("got %+v", policy)
			}
		})
	}
	if policy, err := config.LoadPolicy(""); err != nil || policy.Severities["P0"].Priority != 4 {
		t.Errorf("without a file: got %+v and %v", policy, err)
	}
}

func TestActors(t *testing.T) {
	two := map[string]config.Actor{
		"first":  {Username: "alex", DisplayName: "Alex", TokenEnv: "FIRST"},
		"second": {TokenEnv: "SECOND"},
	}
	for _, one := range []struct {
		name                   string
		table                  map[string]config.Actor
		pinned, requested, got string
		err                    string
	}{
		{"the only one", nil, "", "", "me", ""},
		{"one of two", two, "", "second", "second", ""},
		{"none of two", two, "", "", "", "actor is required (known actors: first, second)"},
		{"an unknown one", two, "", "third", "", `unknown actor "third"`},
		{"the pinned one", two, "first", "", "first", ""},
		{"another than the pinned one", two, "first", "second", "", "pinned"},
	} {
		t.Run(one.name, func(t *testing.T) {
			actors, err := config.NewActors(one.table, one.pinned, from(nil).Get)
			if err != nil {
				t.Fatal(err)
			}
			got, err := actors.Choose(one.requested)
			if one.err != "" {
				if err == nil || !strings.Contains(err.Error(), one.err) {
					t.Errorf("got %v, want %q", err, one.err)
				}
				return
			}
			if err != nil || got.Name != one.got {
				t.Errorf("got %+v and %v, want %s", got, err, one.got)
			}
		})
	}
	actors, err := config.NewActors(two, "", from(map[string]string{"FIRST": "one"}).Get)
	if err != nil {
		t.Fatal(err)
	}
	if got := actors.Usernames("ALEX", nil); !slices.Equal(got, []string{"alex"}) {
		t.Errorf("a display name gave %q", got)
	}
	second, err := actors.Choose("second")
	if err != nil {
		t.Fatal(err)
	}
	if second.Username != "second" || second.DisplayName != "second" {
		t.Errorf("an actor with a token only: got %+v", second)
	}
	if _, err := actors.Token(second); err == nil || !strings.Contains(err.Error(), "set SECOND and restart the server") {
		t.Errorf("an actor without a token: got %v", err)
	}
	pasted := map[string]config.Actor{"alex": {TokenEnv: " tk_synthetic"}}
	if _, err := config.NewActors(pasted, "", from(nil).Get); err == nil ||
		!strings.Contains(err.Error(), "actors.alex.token_env must be the name of a variable") || strings.Contains(err.Error(), "synthetic") {
		t.Errorf("a token in the place of its variable: got %v", err)
	}
	if _, err := config.NewActors(nil, "nobody", from(nil).Get); err == nil {
		t.Error("a pin to nobody was accepted")
	}
}

func TestUsernames(t *testing.T) {
	actors, err := config.NewActors(map[string]config.Actor{
		"first":  {Username: "alex", DisplayName: "sam", TokenEnv: "FIRST"},
		"second": {Username: "kim", DisplayName: "first", TokenEnv: "SECOND"},
	}, "", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	for _, one := range []struct {
		person   string
		accounts []string
		want     []string
	}{
		{"sam", []string{"sam"}, []string{"sam"}}, // An account before a display name.
		{"sam", nil, []string{"alex"}},
		{"alex", []string{"Alex", "alex"}, []string{"alex"}},
		{"alex", []string{"Alex"}, []string{"Alex"}}, // The only account of another case.
		{"alex", []string{"ALEX", "Alex"}, []string{"ALEX", "Alex"}},
		{"sam", []string{"ALEX"}, []string{"ALEX"}}, // Also for a display name.
		{"ALEX", []string{"Alex", "alex"}, []string{"Alex", "alex"}},
		{"first", []string{"First"}, []string{"alex"}},    // The name of an actor before a display name.
		{"SAM", []string{"sam"}, []string{"alex", "sam"}}, // Another case of two.
		{"Dana", []string{"dana", "DANA"}, []string{"DANA", "dana"}},
		{"dana", []string{"Dana", "dana"}, []string{"dana"}},
		{"Dana", []string{"dana", "bo"}, []string{"dana"}},
		{"ALEX", []string{"alex"}, []string{"alex"}},
		{"nobody", nil, []string{"nobody"}},
	} {
		if got := actors.Usernames(one.person, one.accounts); !slices.Equal(got, one.want) {
			t.Errorf("%s among %q: got %q, want %q", one.person, one.accounts, got, one.want)
		}
	}
}
