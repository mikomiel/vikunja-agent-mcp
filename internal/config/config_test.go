package config_test

import (
	"os"
	"path/filepath"
	"reflect"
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
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v and %v, want %+v", got, err, want)
	}
}

func TestSpellingsOfSettings(t *testing.T) {
	timeout := func(s config.Settings) any { return s.Timeout }
	deadline := func(s config.Settings) any { return s.Deadline }
	http := func(s config.Settings) any { return s.HTTP }
	admin := func(s config.Settings) any { return s.AdminTools }
	address := func(s config.Settings) any { return s.URL }
	for _, one := range []struct {
		name, value string
		got         func(config.Settings) any
		want        any
	}{
		{"VIKUNJA_TIMEOUT", "1.5", timeout, 1500 * time.Millisecond},
		{"VIKUNJA_TIMEOUT", "1001ms", timeout, 1001 * time.Millisecond}, // As a number of seconds it would lose a nanosecond.
		{"VIKUNJA_DEADLINE", "1m30s", deadline, 90 * time.Second},
		{"VIKUNJA_MCP_TRANSPORT", "HTTP", http, true},
		{"VIKUNJA_MCP_TRANSPORT", "Stdio", http, false},
		{"VIKUNJA_MCP_ADMIN_TOOLS", "On", admin, true},
		{"VIKUNJA_MCP_ADMIN_TOOLS", "off", admin, false},
		{"VIKUNJA_URL", "https://example.com/vikunja/", address, "https://example.com/vikunja"},
		// A proxy can serve Vikunja below these.
		{"VIKUNJA_URL", "https://example.com/api", address, "https://example.com/api"},
		{"VIKUNJA_URL", "https://example.com/api/v1/vikunja", address, "https://example.com/api/v1/vikunja"},
		{"VIKUNJA_URL", "https://example.com/api/v1/mcp", address, "https://example.com/api/v1/mcp"},
	} {
		settings, err := config.Load(from(map[string]string{one.name: one.value}))
		if got := one.got(settings); err != nil || got != one.want {
			t.Errorf("%s=%s: got %v and %v, want %v", one.name, one.value, got, err, one.want)
		}
	}
}

func TestTheFirstOfSeveralBlankSettingsIsNamed(t *testing.T) {
	blank := func(string) (string, bool) { return "", true }
	for range 50 { // The order of a map would differ.
		if _, err := config.Load(blank); err == nil || !strings.HasPrefix(err.Error(), "VIKUNJA_MCP_PINNED_PROJECT ") {
			t.Fatalf("got %v", err)
		}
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
		{map[string]string{"VIKUNJA_URL": "https://hidden.example.com/api/v1"}, "without /api/v1"},
		{map[string]string{"VIKUNJA_URL": "https://example.com/hidden/API/v2//"}, "without /api/v1"},
		{map[string]string{"VIKUNJA_URL": "https://hidden.example.com/api/v2/mcp/"}, "without /api/v1"},
		{map[string]string{"VIKUNJA_TZ": "Mars/Base"}, "VIKUNJA_TZ"},
		{map[string]string{"VIKUNJA_TIMEOUT": "0"}, "VIKUNJA_TIMEOUT"},
		{map[string]string{"VIKUNJA_TIMEOUT": "1e-10"}, "VIKUNJA_TIMEOUT"},
		{map[string]string{"VIKUNJA_DEADLINE": "NaN"}, "VIKUNJA_DEADLINE"},
		{map[string]string{"VIKUNJA_DEADLINE": "-2m"}, "VIKUNJA_DEADLINE"},
		{map[string]string{"VIKUNJA_DEADLINE": "300h"}, "VIKUNJA_DEADLINE"},
		{map[string]string{"VIKUNJA_MCP_ADMIN_TOOLS": "maybe"}, "VIKUNJA_MCP_ADMIN_TOOLS"},
		{map[string]string{"VIKUNJA_MCP_READ_ONLY": "maybe"}, "VIKUNJA_MCP_READ_ONLY"},
		{map[string]string{"VIKUNJA_MCP_READ_ONLY": "true", "VIKUNJA_MCP_ADMIN_TOOLS": "true"}, "cannot both be true"},
		{map[string]string{"VIKUNJA_MCP_TRANSPORT": "sse"}, "VIKUNJA_MCP_TRANSPORT"},
		{map[string]string{"VIKUNJA_MCP_PORT": "70000"}, "VIKUNJA_MCP_PORT"},
		{map[string]string{"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_HOST": "0.0.0.0"}, "VIKUNJA_MCP_AUTH_TOKEN"},
		{map[string]string{"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_HOST": "0.0.0.0", "VIKUNJA_MCP_AUTH_TOKEN": " \t "},
			"VIKUNJA_MCP_AUTH_TOKEN"},
		{map[string]string{"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_ALLOWED_HOSTS": "mcp.example.com"},
			"VIKUNJA_MCP_ALLOWED_HOSTS lets others reach the server"},
		{map[string]string{"VIKUNJA_MCP_ALLOWED_HOSTS": " "}, "VIKUNJA_MCP_ALLOWED_HOSTS is set but blank"},
		{map[string]string{"VIKUNJA_MCP_PINNED_PROJECT": ""}, "VIKUNJA_MCP_PINNED_PROJECT is set but blank"},
		{map[string]string{"VIKUNJA_MCP_PINNED_ACTOR": " "}, "VIKUNJA_MCP_PINNED_ACTOR is set but blank"},
		{map[string]string{"VIKUNJA_MCP_CONFIG": " "}, "VIKUNJA_MCP_CONFIG is set but blank"},
		{map[string]string{"VIKUNJA_MCP_AUTH_TOKEN": ""}, "VIKUNJA_MCP_AUTH_TOKEN is set but blank"},
		{map[string]string{"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_AUTH_TOKEN": " ${AUTH_TOKEN:-hidden}\n"},
			"VIKUNJA_MCP_AUTH_TOKEN holds a ${...} placeholder that was not filled in"},
		{map[string]string{"VIKUNJA_MCP_AUTH_TOKEN_FILE": " "}, "VIKUNJA_MCP_AUTH_TOKEN_FILE is set but blank"},
		{map[string]string{"VIKUNJA_MCP_AUTH_TOKEN_FILE": holding(t, "${AUTH_TOKEN:-hidden}\n")},
			"VIKUNJA_MCP_AUTH_TOKEN_FILE: the file holds a ${...} placeholder"},
	} {
		_, err := config.Load(from(one.environment))
		if err == nil || !strings.Contains(err.Error(), one.contains) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%v: got %v, want an error with %q", one.environment, err, one.contains)
		}
	}
}

func TestAllowedHosts(t *testing.T) {
	load := func(hosts string) (config.Settings, error) {
		return config.Load(from(map[string]string{"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_AUTH_TOKEN": "synthetic-token",
			"VIKUNJA_MCP_ALLOWED_HOSTS": hosts}))
	}
	want := []string{"mcp.example.com", "Other_host", "192.0.2.1"}
	if got, err := load(" mcp.example.com ,Other_host,\t192.0.2.1\n"); err != nil || !slices.Equal(got.AllowedHosts, want) {
		t.Errorf("got %q and %v, want %q", got.AllowedHosts, err, want)
	}
	for _, hosts := range []string{
		",", "mcp.example.com,", "mcp.example.com,,other.example.com", "*", "*.example.com", "https://mcp.example.com",
		"mcp.example.com/mcp", "mcp.example.com:443", "mcp. example.com", "mcp.example.com other.example.com",
		"mcp.example.com\nother.example.com", "alex@example.com", ".example.com", "mcp..example.com", "[::1]",
	} {
		if _, err := load(hosts); err == nil || !strings.HasPrefix(err.Error(), "VIKUNJA_MCP_ALLOWED_HOSTS must be host names") {
			t.Errorf("%q: got %v", hosts, err)
		}
	}
}

// Without a token, the server starts only on loopback.
func TestSpellingsOfLoopback(t *testing.T) {
	for host, want := range map[string]string{
		"LOCALHOST": "LOCALHOST:8000", "[::1]": "[::1]:8000", "::1": "[::1]:8000", "127.0.0.2": "127.0.0.2:8000",
	} {
		settings, err := config.Load(from(map[string]string{"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_HOST": host}))
		if err != nil || settings.Address != want {
			t.Errorf("%s: got %q and %v, want %q", host, settings.Address, err, want)
		}
	}
	for _, host := range []string{"[::]", "[]", "localhost.example.com"} {
		if _, err := config.Load(from(map[string]string{"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_HOST": host})); err == nil {
			t.Errorf("%s was accepted without a token", host)
		}
	}
}

func TestClearTextWarning(t *testing.T) {
	for address, warned := range map[string]bool{
		"http://localhost:3456": false, "http://127.0.0.1": false, "http://[::1]:3456": false, // Loopback.
		"http://vikunja:3456":        false,                                    // A single label.
		"http://vikunja.example.com": true, "HTTP://vikunja.example.org": true, // A name with dots.
		"http://192.0.2.10:3456": true, "http://[2001:db8::1]": true, // Another address.
		"https://vikunja.example.com": false,
	} {
		settings, err := config.Load(from(map[string]string{"VIKUNJA_URL": address}))
		if got := settings.ClearTextWarning(); err != nil || (got != "") != warned {
			t.Errorf("%s: got %q and %v, want a warning: %t", address, got, err, warned)
		}
	}
}

func TestLabelVocabularyWarning(t *testing.T) {
	board := config.Settings{PinnedProject: "Demo"}
	for _, one := range []struct {
		file     string
		settings config.Settings
		keys     string // The keys that the warning names.
	}{
		{"", board, ""}, // Any label is allowed.
		{"[labels]\nallowed = ['Bug', 'ASSESSMENT', 'needs-answer']", board, ""}, // No epic or deferred label is needed.
		{"[labels]\nallowed = ['docs']", board, "labels.bug labels.assessment labels.waiting"},
		{"project = 'Demo'\n[labels]\nallowed = ['bug', 'assessment']", config.Settings{}, "labels.waiting"},
		{"[labels]\nbug = 'defect'\nallowed = ['bug', 'assessment', 'needs-answer']", board, "labels.bug"},
		{"[labels]\nallowed = ['docs']", config.Settings{}, ""}, // No board, so the list binds no write.
		{"[labels]\nallowed = ['docs']", config.Settings{PinnedProject: "Demo", ReadOnlyTools: true}, ""},
	} {
		path := filepath.Join(t.TempDir(), "board.toml")
		if err := os.WriteFile(path, []byte(one.file), 0o600); err != nil {
			t.Fatal(err)
		}
		policy, err := config.LoadPolicy(path)
		if err != nil {
			t.Fatal(err)
		}
		got := policy.LabelVocabularyWarning(one.settings)
		var keys []string
		for _, key := range []string{"labels.bug", "labels.assessment", "labels.waiting"} {
			if strings.Contains(got, key+" ") {
				keys = append(keys, key)
			}
		}
		if strings.Join(keys, " ") != one.keys || (got != "") != (one.keys != "") {
			t.Errorf("%q with %+v: got %q, want the keys %q", one.file, one.settings, got, one.keys)
		}
	}
}

func TestPolicy(t *testing.T) {
	for _, one := range []struct {
		name, file, err string
	}{
		{"a full file", "project = 'Demo'\n[lanes]\n[labels]\nallowed = ['docs']\nimmutable = []\n[severities.p1]\npriority = 4\nlane = 'Urgent'", ""},
		{"a quiet time that is too short", "[claims]\nquiet_after = '59s'", "claims.quiet_after must be a time of at least one minute"},
		{"a quiet time without a unit", "[claims]\nquiet_after = 24", "claims.quiet_after must be a time of at least one minute"},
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
		{"a bug like an epic", "[labels]\nbug = ' Epic'", "labels.bug and labels.epic must not have the same title"},
		{"a blank waiting label", "[labels]\nwaiting = ' '", "labels.waiting in the config file must not be empty"},
		{"a waiting label like a bug", "[labels]\nwaiting = 'Bug'", "labels.waiting and labels.bug must not have the same title"},
		{"a waiting label like an epic", "[labels]\nwaiting = 'Epic'", "labels.waiting and labels.epic must not have the same title"},
		{"a waiting label like deferred work", "[labels]\nwaiting = 'Backlog'", "labels.waiting and labels.deferred must not have the same title"},
		{"a waiting label like an assessment", "[labels]\nwaiting = 'Assessment'", "labels.waiting and labels.assessment must not have the same title"},
		{"a custom waiting label", "[labels]\nwaiting = 'ask-human'", ""},
		{"valid closing rules", "[lanes]\nblocking = ['Review']\n[closing]\nrequire_evidence = true\nrequire_checklist = true\nreview_lane = 'Review'", ""},
		{"a blank review lane", "[closing]\nreview_lane = ' '", "closing.review_lane in the config file must not be empty"},
		{"a review lane equal to in_progress", "[closing]\nreview_lane = 'doing'", "closing.review_lane and lanes.in_progress must not match the same lane"},
		{"a review lane matching in_progress punctuation", "[lanes]\nin_progress = 'In Progress'\n[closing]\nreview_lane = 'in-progress'", "closing.review_lane and lanes.in_progress must not match the same lane"},
		{"a review lane matching a severity name", "[closing]\nreview_lane = 'p-1'", "closing.review_lane and severities.P1 must not match the same lane"},
		{"a review lane matching a severity lane", "[severities.P1]\npriority = 3\nlane = 'Urgent Bugs'\n[closing]\nreview_lane = 'urgent-bugs'", "closing.review_lane and severities.P1.lane must not match the same lane"},
		{"empty attribution table", "[attribution]", ""},
		{"enabled attribution", "[attribution]\nenabled = true", ""},
		{"unknown attribution key", "[attribution]\nformat = 'short'", "unknown key in the config file: attribution.format"},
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
			wantWaiting := "needs-answer"
			if one.name == "a custom waiting label" {
				wantWaiting = "ask-human"
			}
			if policy.Labels.Waiting != wantWaiting {
				t.Errorf("got waiting=%q, want %q", policy.Labels.Waiting, wantWaiting)
			}
			if one.name == "a full file" && (policy.Severities["P1"].Lane != "Urgent" || len(policy.Severities) != 1 || policy.Labels.Bug != "bug") {
				t.Errorf("got %+v", policy)
			}
			if one.name == "valid closing rules" && (!policy.Closing.RequireEvidence || !policy.Closing.RequireChecklist || policy.Closing.ReviewLane != "Review") {
				t.Errorf("got closing=%+v", policy.Closing)
			}
			if one.name == "empty attribution table" && policy.Attribution.Enabled {
				t.Errorf("got attribution=%+v, want disabled", policy.Attribution)
			}
			if one.name == "enabled attribution" && !policy.Attribution.Enabled {
				t.Errorf("got attribution=%+v, want enabled", policy.Attribution)
			}
		})
	}
	if policy, err := config.LoadPolicy(""); err != nil || policy.Severities["P0"].Priority != 4 || policy.Labels.Waiting != "needs-answer" || policy.Closing != (config.Closing{}) || policy.Attribution != (config.Attribution{}) {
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
		{"an unknown one", two, "", "third", "", `unknown actor "third" (known actors: first, second)`},
		{"an unknown one and the only one", nil, "", "third", "",
			`unknown actor "third" (known actors: me). Leave actor out`},
		{"the pinned one", two, "first", "", "first", ""},
		{"another than the pinned one", two, "first", "second", "",
			`pinned to actor "first"; it cannot act as "second". Leave actor out`},
	} {
		t.Run(one.name, func(t *testing.T) {
			actors, err := config.NewActors(one.table, one.pinned, from(nil).Get)
			if err != nil {
				t.Fatal(err)
			}
			got, err := actors.Choose(one.requested)
			if one.err != "" {
				if err == nil || !strings.Contains(err.Error(), one.err) ||
					strings.Contains(err.Error(), "Leave actor out") != strings.Contains(one.err, "Leave actor out") {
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
	spaced, err := config.NewActors(map[string]config.Actor{"alex": {TokenEnv: " FIRST\n"}}, "", from(map[string]string{"FIRST": "one"}).Get)
	if token, err := tokenOf(spaced, err); err != nil || token != "one" {
		t.Errorf("white space around a variable: got %q and %v", token, err)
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

func TestActorsActive(t *testing.T) {
	t.Run("nil_receiver", func(t *testing.T) {
		var actors *config.Actors
		if got := actors.Active(); got != nil {
			t.Errorf("got %+v, want nil", got)
		}
	})

	table := map[string]config.Actor{
		"zeta":  {TokenEnv: "ZETA"},
		"alpha": {TokenEnv: "ALPHA"},
		"mid":   {TokenEnv: "MID"},
	}

	t.Run("unpinned_sorted", func(t *testing.T) {
		actors, err := config.NewActors(table, "", from(nil).Get)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, one := range actors.Active() {
			names = append(names, one.Name)
		}
		want := []string{"alpha", "mid", "zeta"}
		if !slices.Equal(names, want) {
			t.Errorf("got %v, want %v", names, want)
		}
	})

	t.Run("pinned_single", func(t *testing.T) {
		actors, err := config.NewActors(table, "mid", from(nil).Get)
		if err != nil {
			t.Fatal(err)
		}
		active := actors.Active()
		if len(active) != 1 || active[0].Name != "mid" {
			t.Errorf("got %+v, want only mid", active)
		}
	})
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
