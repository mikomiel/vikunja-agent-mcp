package config_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// takers reads a token through each setting that takes a file.
var takers = map[string]func(map[string]string, string) (string, error){
	"VIKUNJA_TOKEN_FILE": func(environment map[string]string, path string) (string, error) {
		environment["VIKUNJA_TOKEN_FILE"] = path
		return tokenOf(config.NewActors(nil, "", from(environment).Get))
	},
	"actors.alex.token_file": func(environment map[string]string, path string) (string, error) {
		return tokenOf(config.NewActors(map[string]config.Actor{"alex": {TokenFile: path}}, "", from(environment).Get))
	},
	"VIKUNJA_MCP_AUTH_TOKEN_FILE": func(environment map[string]string, path string) (string, error) {
		environment["VIKUNJA_MCP_AUTH_TOKEN_FILE"] = path
		settings, err := config.Load(from(environment))
		return settings.AuthToken, err
	},
}

// tokenOf returns the token of the only actor, or what stopped the start, or else what a call for
// the actor gets.
func tokenOf(actors *config.Actors, err error) (string, error) {
	if err != nil {
		return "", err
	}
	actor, err := actors.Choose("")
	if err != nil {
		return "", err
	}
	token, err := actors.Token(actor)
	return token.Value, err
}

func holding(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestATokenComesFromAFile(t *testing.T) {
	longest := strings.Repeat("s", 4096)
	for setting, take := range takers {
		for content, want := range map[string]string{
			" synthetic-token\r\n": "synthetic-token", "\ufeffsynthetic-token\r\n": "synthetic-token", longest: longest,
		} {
			if got, err := take(map[string]string{}, holding(t, content)); err != nil || got != want {
				t.Errorf("%s: got %d bytes and %v, want %d", setting, len(got), err, len(want))
			}
		}
	}
}

// faults is the token files that give no token. No error shows the content of a file, and none its
// path: somebody can put the token there.
func faults(t *testing.T) map[string]struct{ path, reason string } {
	t.Helper()
	return map[string]struct{ path, reason string }{
		"no file":           {filepath.Join(t.TempDir(), "synthetic-none"), "cannot read the file"},
		"a directory":       {t.TempDir(), "cannot read the file"},
		"the token as path": {"synthetic-token", "cannot read the file"},
		"an empty file":     {holding(t, ""), "is empty"},
		"only white space":  {holding(t, " \n\t\n"), "is empty"},
		"only a mark":       {holding(t, "\ufeff"), "is empty"},
		"UTF-16 LE":         {holding(t, "\xff\xfe"+wide("synthetic-token")), "save it as UTF-8"},
		"UTF-16 BE":         {holding(t, "\xfe\xff\x00"+wide("synthetic-token")), "save it as UTF-8"},
		"UTF-16, no mark":   {holding(t, wide("synthetic-token")), "save it as UTF-8"},
		"another encoding":  {holding(t, "synthetic-\xe9"), "save it as UTF-8"},
		"a large file":      {holding(t, strings.Repeat("synthetic-", 410)), "larger than 4096 bytes"},
	}
}

// wide is ASCII text in UTF-16, low byte first.
func wide(text string) string {
	return strings.Join(strings.Split(text, ""), "\x00") + "\x00"
}

func shows(err error, path string) bool {
	return strings.Contains(err.Error(), "synthetic") || strings.Contains(err.Error(), path)
}

// The server must never run without the token that somebody configured, on any transport or address.
func TestAWrongAuthTokenFileStopsTheStart(t *testing.T) {
	for _, environment := range []map[string]string{
		{}, {"VIKUNJA_MCP_TRANSPORT": "http"}, {"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_HOST": "0.0.0.0"},
	} {
		for name, one := range faults(t) {
			environment["VIKUNJA_MCP_AUTH_TOKEN_FILE"] = one.path
			_, err := config.Load(from(environment))
			if err == nil || !strings.HasPrefix(err.Error(), "VIKUNJA_MCP_AUTH_TOKEN_FILE: ") || !strings.Contains(err.Error(), one.reason) {
				t.Errorf("%v, %s: got %v", environment, name, err)
			} else if shows(err, one.path) {
				t.Errorf("%s shows the file or its path: %v", name, err)
			}
		}
	}
}

// An actor whose file gives no token is like one whose variable is missing: the server starts.
func TestAWrongActorTokenFileFailsTheCalls(t *testing.T) {
	for name, one := range faults(t) {
		for setting, table := range map[string]map[string]config.Actor{
			"VIKUNJA_TOKEN_FILE":     nil,
			"actors.alex.token_file": {"alex": {TokenFile: one.path}},
		} {
			actors, err := config.NewActors(table, "", from(map[string]string{"VIKUNJA_TOKEN_FILE": one.path}).Get)
			if err != nil {
				t.Errorf("%s, %s stopped the start: %v", setting, name, err)
				continue
			}
			problems := actors.Unusable()
			if len(problems) != 1 || !strings.HasPrefix(problems[0].Error(), setting+": ") ||
				!strings.Contains(problems[0].Error(), one.reason) || shows(problems[0], one.path) {
				t.Errorf("%s, %s: got %v", setting, name, problems)
			}
			_, err = tokenOf(actors, nil)
			var refused *vikunja.Error
			if !errors.As(err, &refused) || refused.Kind != vikunja.NoToken ||
				!strings.HasPrefix(err.Error(), "no API token for actor ") || !strings.Contains(err.Error(), ": the file of "+setting+" gave no token") {
				t.Errorf("%s, %s: a call got %v", setting, name, err)
			}
		}
	}
}

func TestWhiteSpaceAroundThePathOfATokenFile(t *testing.T) {
	for setting, take := range takers {
		if got, err := take(map[string]string{}, " "+holding(t, "synthetic-token")+"\n"); err != nil || got != "synthetic-token" {
			t.Errorf("%s: got %q and %v", setting, got, err)
		}
	}
}

func TestOneSourceForEachToken(t *testing.T) {
	path := holding(t, "synthetic-token")
	for setting, variable := range map[string]string{
		"VIKUNJA_TOKEN_FILE": "VIKUNJA_TOKEN", "VIKUNJA_MCP_AUTH_TOKEN_FILE": "VIKUNJA_MCP_AUTH_TOKEN",
	} {
		_, err := takers[setting](map[string]string{variable: "synthetic-other"}, path)
		if err == nil || !strings.Contains(err.Error(), variable+" and "+setting) || strings.Contains(err.Error(), "synthetic") {
			t.Errorf("%s and %s: got %v", variable, setting, err)
		}
		if got, err := takers[setting](map[string]string{variable: " "}, path); err != nil || got != "synthetic-token" {
			t.Errorf("a blank %s is not set: got %q and %v", variable, got, err)
		}
		if got, err := takers[setting](map[string]string{variable: "synthetic-other"}, " "); err != nil || got != "synthetic-other" {
			t.Errorf("a blank %s is not set: got %q and %v", setting, got, err)
		}
	}
	both := map[string]config.Actor{"alex": {TokenEnv: "FIRST", TokenFile: path}}
	if _, err := config.NewActors(both, "", from(nil).Get); err == nil || !strings.Contains(err.Error(), "actors.alex has token_env and token_file") {
		t.Errorf("token_env and token_file: got %v", err)
	}
	for _, name := range []string{"", " "} { // A call without a wish for an actor must not find one of this name.
		if _, err := config.NewActors(map[string]config.Actor{name: {TokenEnv: "FIRST"}}, "", from(nil).Get); err == nil || !strings.Contains(err.Error(), "empty name") {
			t.Errorf("an actor named %q: got %v", name, err)
		}
	}
	neither := map[string]config.Actor{"alex": {}}
	if _, err := config.NewActors(neither, "", from(nil).Get); err == nil || !strings.Contains(err.Error(), "token_file") {
		t.Errorf("neither: got %v", err)
	}
}

// piped returns the path of a pipe that was written once and closed.
func piped(t *testing.T, content string) string {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = read.Close() }) // Nothing to lose at the end of a test.
	if _, err := write.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("/dev/fd/%d", read.Fd())
}

// A secret can come through a pipe, which has no size and can be read once.
func TestATokenCanComeThroughAPipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there is no /dev/fd")
	}
	for setting, take := range takers {
		if got, err := take(map[string]string{}, piped(t, "synthetic-token\n")); err != nil || got != "synthetic-token" {
			t.Errorf("%s: got %q and %v", setting, got, err)
		}
	}
	path := piped(t, "synthetic-shared")
	other := filepath.Join(t.TempDir(), "other") // The same pipe by another path.
	if err := os.Symlink(path, other); err != nil {
		t.Fatal(err)
	}
	actors, err := config.NewActors(map[string]config.Actor{"alex": {TokenFile: path}, "sam": {TokenFile: other}}, "", from(nil).Get)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alex", "sam"} {
		actor, err := actors.Choose(name)
		if err != nil {
			t.Fatal(err)
		}
		token, err := actors.Token(actor)
		if err != nil || token.Value != "synthetic-shared" || token.Name != "actors."+name+".token_file" {
			t.Errorf("%s: got %q of %q and %v", name, token.Value, token.Name, err)
		}
	}
}

func TestATokenFileIsReadAtTheStartOnly(t *testing.T) {
	path := holding(t, "synthetic-first")
	actors, err := config.NewActors(nil, "", from(map[string]string{"VIKUNJA_TOKEN_FILE": path}).Get)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	actor, err := actors.Choose("")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		token, err := actors.Token(actor)
		if err != nil || token.Value != "synthetic-first" || token.Name != "VIKUNJA_TOKEN_FILE" {
			t.Errorf("got %q of %q and %v", token.Value, token.Name, err)
		}
	}
	later := filepath.Join(t.TempDir(), "token")
	actors, err = config.NewActors(nil, "", from(map[string]string{"VIKUNJA_TOKEN_FILE": later}).Get)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(later, []byte("synthetic-late"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := tokenOf(actors, nil); err == nil || got != "" {
		t.Errorf("a file that came later: got %q", got)
	}
}

// A pinned server serves one actor, so the files of the others are none of its business.
func TestATokenVariableIsReadAtTheStartOnly(t *testing.T) {
	environment := map[string]string{"VIKUNJA_TOKEN": "first-token"}
	actors, err := config.NewActors(nil, "", from(environment).Get)
	environment["VIKUNJA_TOKEN"] = "second-token"
	if token, err := tokenOf(actors, err); err != nil || token != "first-token" {
		t.Errorf("got %q and %v, want the token of the start", token, err)
	}
}

func TestAPinnedServerReadsOnlyTheFileOfItsActor(t *testing.T) {
	two := map[string]config.Actor{
		"first":  {TokenFile: holding(t, "synthetic-token")},
		"second": {TokenFile: filepath.Join(t.TempDir(), "none")},
	}
	for pinned, problems := range map[string]int{"first": 0, "second": 1, "": 1} {
		actors, err := config.NewActors(two, pinned, from(nil).Get)
		if err != nil {
			t.Fatal(err)
		}
		if got := actors.Unusable(); len(got) != problems {
			t.Errorf("pinned to %q: got %v", pinned, got)
		}
	}
}

// Claude Code passes ${NAME} on as it is when NAME is not set, and such a text is no token.
func TestAPlaceholderInAVariableIsNoToken(t *testing.T) {
	for value, unfilled := range map[string]bool{
		"${VIKUNJA_TOKEN}": true, "${env:VIKUNJA_TOKEN}": true, " ${VIKUNJA_TOKEN}\n": true,
		"${VIKUNJA_TOKEN:-synthetic-default}": true, "${OUTER:-${synthetic-inner}}": true,
		"tk_synthetic": false, "$VIKUNJA_TOKEN": false, "${synthetic": false, "synthetic}": false,
		"tk_${synthetic}": false,
	} {
		actors, err := config.NewActors(nil, "", from(map[string]string{"VIKUNJA_TOKEN": value}).Get)
		got, err := tokenOf(actors, err)
		if !unfilled {
			if err != nil || got != strings.TrimSpace(value) {
				t.Errorf("%q: got %q and %v, want the token", value, got, err)
			}
			continue
		}
		var refused *vikunja.Error
		if !errors.As(err, &refused) || refused.Kind != vikunja.NoToken ||
			!strings.Contains(err.Error(), "VIKUNJA_TOKEN holds a ${...} placeholder that was not filled in") {
			t.Errorf("%q: got %q and %v", value, got, err)
		} else if strings.Contains(err.Error(), "synthetic") || strings.Contains(err.Error(), strings.TrimSpace(value)) {
			t.Errorf("%q is shown: %v", value, err)
		}
	}
}

// A placeholder is like a variable that is not set, so it does not compete with a file. Nobody fills
// in the content of a file, which is sent as it is.
func TestAPlaceholderAndATokenFile(t *testing.T) {
	environment := map[string]string{"VIKUNJA_TOKEN": "${VIKUNJA_TOKEN}"}
	for _, content := range []string{"synthetic-token", "${VIKUNJA_TOKEN}"} {
		if got, err := takers["VIKUNJA_TOKEN_FILE"](environment, holding(t, content)); err != nil || got != content {
			t.Errorf("a file with %q: got %q and %v", content, got, err)
		}
	}
	unfilled := map[string]string{"VIKUNJA_MCP_AUTH_TOKEN": "${VIKUNJA_MCP_AUTH_TOKEN}"}
	if got, err := takers["VIKUNJA_MCP_AUTH_TOKEN_FILE"](unfilled, holding(t, "synthetic-token")); err != nil || got != "synthetic-token" {
		t.Errorf("the HTTP token: got %q and %v", got, err)
	}
}
