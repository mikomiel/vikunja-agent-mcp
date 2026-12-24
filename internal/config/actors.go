package config

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// Actor is a person that a call can serve. The account that writes is the one of the token, which
// may be a bot of this person.
type Actor struct {
	Name        string `toml:"-"` // What a caller passes as `actor`.
	Username    string `toml:"username"`
	DisplayName string `toml:"display_name"`
	TokenEnv    string `toml:"token_env"`  // The environment variable that holds the API token.
	TokenFile   string `toml:"token_file"` // Or the file that holds it, read once at the start.
}

// Actors is the people that this server can serve.
type Actors struct {
	byName map[string]Actor
	pinned string
	// tokens holds, by actor, what the start read. It is kept out of Actor, so that printing an actor
	// shows no token.
	tokens   map[string]vikunja.Token
	unusable []error
}

// NewActors takes the people of the config file, whose username is their name unless it is stated.
// Without any, there is one, from the environment. A token file that gives no token does not stop
// the start, so that one person without a token does not stop the others: see Unusable.
func NewActors(table map[string]Actor, pinned string, getenv func(string) string) (*Actors, error) {
	actors := &Actors{byName: map[string]Actor{}, pinned: pinned, tokens: map[string]vikunja.Token{}}
	configured := table != nil
	if !configured {
		username := strings.TrimSpace(getenv("VIKUNJA_USERNAME"))
		name := username
		if name == "" {
			name = "me"
		}
		path, err := tokenFile(getenv, "VIKUNJA_TOKEN", "VIKUNJA_TOKEN_FILE")
		if err != nil {
			return nil, err
		}
		only := Actor{Username: username, TokenFile: path}
		if path == "" {
			only.TokenEnv = "VIKUNJA_TOKEN"
		}
		table = map[string]Actor{name: only}
	}
	// Actors can name one file, by several paths too, which is still read once: a pipe holds its
	// token once.
	type reading struct {
		file  os.FileInfo
		token string
		err   error
	}
	var readings []reading
	for _, name := range slices.Sorted(maps.Keys(table)) {
		actor := table[name]
		switch {
		case strings.TrimSpace(name) == "":
			return nil, errors.New("an entry of [actors] has an empty name")
		case actor.TokenEnv != "" && actor.TokenFile != "":
			return nil, fmt.Errorf("actors.%s has token_env and token_file: keep one of them", name)
		case actor.TokenEnv == "" && actor.TokenFile == "":
			return nil, fmt.Errorf("actors.%s needs token_env, the variable with the API token, or token_file", name)
		case strings.HasPrefix(strings.TrimSpace(actor.TokenEnv), "tk_"): // As every API token of Vikunja.
			return nil, fmt.Errorf("actors.%s.token_env must be the name of a variable, not a token", name)
		}
		if actor.Username == "" && configured {
			actor.Username = name
		}
		if actor.DisplayName == "" {
			actor.DisplayName = actor.Username
		}
		if actor.DisplayName == "" {
			actor.DisplayName = name
		}
		actor.Name = name
		actors.byName[name] = actor
		if actor.TokenEnv != "" {
			actors.tokens[name] = vikunja.Token{Name: actor.TokenEnv, Value: strings.TrimSpace(getenv(actor.TokenEnv))}
		}
		// A pinned server never acts for another actor, so it leaves their files alone.
		if actor.TokenFile != "" && (pinned == "" || pinned == name) {
			setting := "VIKUNJA_TOKEN_FILE"
			if configured {
				setting = "actors." + name + ".token_file"
			}
			file, _ := os.Stat(actor.TokenFile) // Without a file, readToken says why.
			at := slices.IndexFunc(readings, func(one reading) bool { return os.SameFile(one.file, file) })
			if at < 0 {
				at = len(readings)
				token, err := readToken(actor.TokenFile)
				readings = append(readings, reading{file, token, err})
			}
			read := readings[at]
			if read.err != nil {
				actors.unusable = append(actors.unusable, fmt.Errorf("%s: %w", setting, read.err))
			}
			actors.tokens[name] = vikunja.Token{Name: setting, Value: read.token}
		}
	}
	if _, known := actors.byName[pinned]; pinned != "" && !known {
		return nil, fmt.Errorf("VIKUNJA_MCP_PINNED_ACTOR names no actor: %q (known actors: %s)", pinned, actors.names())
	}
	return actors, nil
}

// Unusable says why token files gave no token. Every call for such an actor fails.
func (a *Actors) Unusable() []error { return a.unusable }

func (a *Actors) names() string {
	return strings.Join(slices.Sorted(maps.Keys(a.byName)), ", ")
}

// Ambiguous reports whether a call has to say which actor it serves.
func (a *Actors) Ambiguous() bool { return a.pinned == "" && len(a.byName) > 1 }

// Choose returns the actor of one call: the pinned one, the requested one, or the only one.
func (a *Actors) Choose(requested string) (Actor, error) {
	if a.pinned != "" && requested != "" && requested != a.pinned {
		return Actor{}, fmt.Errorf("this server is pinned to actor %q; it cannot act as %q", a.pinned, requested)
	}
	if a.Ambiguous() && requested == "" {
		return Actor{}, fmt.Errorf("actor is required (known actors: %s)", a.names())
	}
	wanted := cmp.Or(a.pinned, requested)
	for name, actor := range a.byName {
		if name == wanted || wanted == "" { // Without a wish there is only one, see Ambiguous.
			return actor, nil
		}
	}
	return Actor{}, fmt.Errorf("unknown actor %q (known actors: %s)", requested, a.names())
}

// Token returns the token that the file or the variable of an actor held at the start.
func (a *Actors) Token(actor Actor) (vikunja.Token, error) {
	token := a.tokens[actor.Name]
	if token.Value == "" {
		remedy := "set " + token.Name + " and restart the server"
		if actor.TokenFile != "" {
			remedy = "the file of " + token.Name + " gave no token when the server started. Repair the file and restart the server"
		}
		return vikunja.Token{}, &vikunja.Error{
			Kind: vikunja.NoToken, Message: fmt.Sprintf("no API token for actor %q: %s", actor.Name, remedy),
		}
	}
	return token, nil
}

// Tokens returns the tokens of the actors that this server can act as, each one once. One without
// a value is a token that a call would miss.
func (a *Actors) Tokens() []vikunja.Token {
	var tokens []vikunja.Token
	for _, name := range slices.Sorted(maps.Keys(a.byName)) {
		token := a.tokens[name]
		same := func(one vikunja.Token) bool {
			return one.Value == token.Value && (token.Value != "" || one.Name == token.Name)
		}
		if (a.pinned == "" || a.pinned == name) && !slices.ContainsFunc(tokens, same) {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

// Username returns the Vikunja username of a person that a caller names by actor, username or
// display name. A name that no actor has is returned as it is.
func (a *Actors) Username(person string) string {
	for _, name := range slices.Sorted(maps.Keys(a.byName)) {
		actor := a.byName[name]
		for _, one := range []string{actor.Name, actor.Username, actor.DisplayName} {
			if actor.Username != "" && strings.EqualFold(one, person) {
				return actor.Username
			}
		}
	}
	return person
}
