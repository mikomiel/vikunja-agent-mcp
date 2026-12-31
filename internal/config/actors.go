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
	unfilled map[string]bool // The token variables that held a placeholder.
	unusable []error
}

// NewActors takes the people of the config file, whose username is their name unless it is stated.
// Without any, there is one, from the environment. A token file that gives no token does not stop
// the start, so that one person without a token does not stop the others: see Unusable.
func NewActors(table map[string]Actor, pinned string, getenv func(string) string) (*Actors, error) {
	actors := &Actors{byName: map[string]Actor{}, pinned: pinned, tokens: map[string]vikunja.Token{}, unfilled: map[string]bool{}}
	configured := table != nil
	if !configured {
		username := strings.TrimSpace(getenv("VIKUNJA_USERNAME"))
		name := username
		if name == "" {
			name = "me"
		}
		path, err := tokenFile(func(variable string) string {
			if variable == "VIKUNJA_TOKEN" && placeholder(getenv(variable)) {
				return "" // It is no second source beside the file.
			}
			return getenv(variable)
		}, "VIKUNJA_TOKEN", "VIKUNJA_TOKEN_FILE")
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
		actor.TokenEnv, actor.TokenFile = strings.TrimSpace(actor.TokenEnv), strings.TrimSpace(actor.TokenFile)
		switch {
		case strings.TrimSpace(name) == "":
			return nil, errors.New("an entry of [actors] has an empty name")
		case actor.TokenEnv != "" && actor.TokenFile != "":
			return nil, fmt.Errorf("actors.%s has token_env and token_file: keep one of them", name)
		case actor.TokenEnv == "" && actor.TokenFile == "":
			return nil, fmt.Errorf("actors.%s needs token_env, the variable with the API token, or token_file", name)
		case strings.HasPrefix(actor.TokenEnv, "tk_"): // As every API token of Vikunja.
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
			value := strings.TrimSpace(getenv(actor.TokenEnv))
			if placeholder(value) {
				actors.unfilled[actor.TokenEnv], value = true, ""
			}
			actors.tokens[name] = vikunja.Token{Name: actor.TokenEnv, Value: value}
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

// placeholder reports whether a value is a ${NAME} that a client passed on as it is, because it had
// nothing to put there. No API token looks like this. It can hold a default with a secret, so it is
// never shown.
func placeholder(value string) bool {
	value = strings.TrimSpace(value)
	return strings.HasPrefix(value, "${") && strings.HasSuffix(value, "}")
}

// Unusable says why token files gave no token. Every call for such an actor fails.
func (a *Actors) Unusable() []error { return a.unusable }

func (a *Actors) names() string {
	return strings.Join(slices.Sorted(maps.Keys(a.byName)), ", ")
}

// Ambiguous reports whether a call has to say which actor it serves.
func (a *Actors) Ambiguous() bool { return a.pinned == "" && len(a.byName) > 1 }

// Active returns the actors allowed by pinned (only that actor when pinned, otherwise all
// configured actors) in deterministic sorted order by Name.
func (a *Actors) Active() []Actor {
	if a == nil {
		return nil
	}
	if a.pinned != "" {
		if actor, ok := a.byName[a.pinned]; ok {
			return []Actor{actor}
		}
		return nil
	}
	actors := make([]Actor, 0, len(a.byName))
	for _, name := range slices.Sorted(maps.Keys(a.byName)) {
		actors = append(actors, a.byName[name])
	}
	return actors
}

// Choose returns the actor of one call: the pinned one, the requested one, or the only one.
func (a *Actors) Choose(requested string) (Actor, error) {
	if a.pinned != "" && requested != "" && requested != a.pinned {
		return Actor{}, fmt.Errorf("this server is pinned to actor %q; it cannot act as %q. Leave actor out", a.pinned, requested)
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
	if !a.Ambiguous() {
		return Actor{}, fmt.Errorf("unknown actor %q (known actors: %s). Leave actor out", requested, a.names())
	}
	return Actor{}, fmt.Errorf("unknown actor %q (known actors: %s)", requested, a.names())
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

// Token returns the token that the file or the variable of an actor held at the start.
func (a *Actors) Token(actor Actor) (vikunja.Token, error) {
	token := a.tokens[actor.Name]
	if token.Value == "" {
		remedy := "set " + token.Name + " and restart the server"
		if a.unfilled[token.Name] {
			remedy = token.Name + " holds a ${...} placeholder that was not filled in: what it names is not set where " +
				"this server is started. Set it there, then restart the client or the service that starts the server"
		}
		if actor.TokenFile != "" {
			remedy = "the file of " + token.Name + " gave no token when the server started. Repair the file and restart the server"
		}
		return vikunja.Token{}, &vikunja.Error{
			Kind: vikunja.NoToken, Message: fmt.Sprintf("no API token for actor %q: %s", actor.Name, remedy),
		}
	}
	return token, nil
}

// Spelled returns the account with this username, or else those whose username differs only in case. A
// username that no account has in any case is returned as it is.
func Spelled(username string, accounts []string) []string {
	if slices.Contains(accounts, username) {
		return []string{username}
	}
	found := slices.DeleteFunc(slices.Clone(accounts), func(one string) bool { return !strings.EqualFold(one, username) })
	if len(found) == 0 {
		return []string{username}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// Usernames returns the usernames that a caller can mean by person: a username, or the name or display
// name of an actor. accounts are the usernames that the call has found. An exact username wins over the
// name of an actor, and that over a display name. Only then does another case of any of them count.
// The username of an actor is Spelled as the accounts have it. More than one username means that the
// name is ambiguous. A name that nobody has is returned as it is.
func (a *Actors) Usernames(person string, accounts []string) []string {
	var actors []Actor // Those with a username.
	for _, name := range slices.Sorted(maps.Keys(a.byName)) {
		if actor := a.byName[name]; actor.Username != "" {
			actors = append(actors, actor)
		}
	}
	if slices.Contains(accounts, person) || slices.ContainsFunc(actors, func(one Actor) bool { return one.Username == person }) {
		return Spelled(person, accounts)
	}
	var found []string
	add := func(username string) { found = append(found, Spelled(username, accounts)...) }
	once := func() []string {
		slices.Sort(found)
		return slices.Compact(found)
	}
	for _, alias := range []func(Actor) string{
		func(one Actor) string { return one.Name },
		func(one Actor) string { return one.DisplayName },
	} {
		for _, one := range actors {
			if alias(one) == person {
				add(one.Username)
			}
		}
		if found != nil {
			return once()
		}
	}
	same := func(one string) bool { return strings.EqualFold(one, person) }
	found = slices.DeleteFunc(slices.Clone(accounts), func(one string) bool { return !same(one) })
	for _, one := range actors {
		if slices.ContainsFunc([]string{one.Name, one.Username, one.DisplayName}, same) {
			add(one.Username)
		}
	}
	if len(found) == 0 {
		return []string{person}
	}
	return once()
}
