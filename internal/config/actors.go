package config

import (
	"fmt"
	"maps"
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
	TokenEnv    string `toml:"token_env"` // The environment variable that holds the API token.
}

// Actors is the people that this server can serve.
type Actors struct {
	byName map[string]Actor
	pinned string
	getenv func(string) string
}

// NewActors takes the people of the config file, whose username is their name unless it is stated.
// Without any, there is one, from the environment.
func NewActors(table map[string]Actor, pinned string, getenv func(string) string) (*Actors, error) {
	actors := &Actors{byName: map[string]Actor{}, pinned: pinned, getenv: getenv}
	configured := table != nil
	if !configured {
		username := strings.TrimSpace(getenv("VIKUNJA_USERNAME"))
		name := username
		if name == "" {
			name = "me"
		}
		table = map[string]Actor{name: {Username: username, TokenEnv: "VIKUNJA_TOKEN"}}
	}
	for name, actor := range table {
		if actor.TokenEnv == "" {
			return nil, fmt.Errorf("actors.%s.token_env must name the variable with the API token", name)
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
	}
	if _, known := actors.byName[pinned]; pinned != "" && !known {
		return nil, fmt.Errorf("VIKUNJA_MCP_PINNED_ACTOR names no actor: %q (known actors: %s)", pinned, actors.names())
	}
	return actors, nil
}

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
	for name, actor := range a.byName {
		if name == requested || name == a.pinned || requested == "" && len(a.byName) == 1 {
			return actor, nil
		}
	}
	return Actor{}, fmt.Errorf("unknown actor %q (known actors: %s)", requested, a.names())
}

// Token reads the token of an actor from the environment.
func (a *Actors) Token(actor Actor) (vikunja.Token, error) {
	value := strings.TrimSpace(a.getenv(actor.TokenEnv))
	if value == "" {
		return vikunja.Token{}, &vikunja.Error{
			Kind: vikunja.NoToken, Message: fmt.Sprintf("no API token for actor %q: set %s", actor.Name, actor.TokenEnv),
		}
	}
	return vikunja.Token{Name: actor.TokenEnv, Value: value}, nil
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
