"""Who a call acts as, and where that person's API token comes from."""

from collections.abc import Mapping
from dataclasses import dataclass, field
from typing import Any, Protocol

from .errors import ConfigError, VikunjaError

TOKEN = "VIKUNJA_TOKEN"


@dataclass(frozen=True, slots=True)
class Actor:
    """One person with an account in Vikunja."""

    #: What a caller passes as `actor`.
    name: str
    #: The Vikunja username. Empty when it is not configured.
    username: str = ""
    display_name: str = ""


@dataclass(frozen=True, slots=True)
class Token:
    value: str = field(repr=False)
    #: The name of the secret and the kind of place it came from. Both are safe to show.
    name: str
    source: str


class Credentials(Protocol):
    """The people this server can act as. Inject your own to read tokens from a secret store."""

    @property
    def actors(self) -> Mapping[str, Actor]: ...

    def token(self, actor: Actor, *, refresh: bool = False) -> Token:
        """The token of `actor`, or a `VikunjaError` that says why there is none.

        `refresh` asks for the current value after Vikunja refused the last one.
        """
        ...


class EnvCredentials:
    """Tokens from environment variables.

    Without an `actors` table there is one actor, whose token is in `VIKUNJA_TOKEN`. With it,
    each entry names the variable that holds the token of that actor.
    """

    def __init__(self, environ: Mapping[str, str], table: Any = None) -> None:
        self._environ = environ
        self._variables: dict[str, str] = {}
        self.actors: dict[str, Actor] = {}
        if table is None:
            username = environ.get("VIKUNJA_USERNAME", "").strip()
            table = {username or "me": {"username": username, "token_env": TOKEN}}
        elif not isinstance(table, Mapping) or not table:
            raise ConfigError("actors must be a table with at least one actor")
        for name, entry in table.items():
            self._add(name, entry)

    def _add(self, name: str, entry: Any) -> None:
        texts = isinstance(entry, Mapping) and all(isinstance(one, str) for one in entry.values())
        if not texts:
            raise ConfigError(f"actors.{name} must be a table of strings")
        if unknown := sorted(entry.keys() - {"username", "display_name", "token_env"}):
            raise ConfigError(f"unknown config key: actors.{name}.{unknown[0]}")
        if not entry.get("token_env"):
            raise ConfigError(f"actors.{name}.token_env must name the variable with the API token")
        username = entry.get("username", name)
        self.actors[name] = Actor(name, username, entry.get("display_name") or username or name)
        self._variables[name] = entry["token_env"]

    def token(self, actor: Actor, *, refresh: bool = False) -> Token:
        variable = self._variables[actor.name]
        value = self._environ.get(variable, "").strip()
        if not value:
            raise VikunjaError(f"no API token for actor {actor.name!r}: set {variable}")
        return Token(value, name=variable, source="environment")


def choose_actor(credentials: Credentials, requested: str | None, pinned: str = "") -> Actor:
    """The actor of one call: the pinned one, the requested one, or the only one."""
    actors = credentials.actors
    if pinned and requested and requested != pinned:
        raise VikunjaError(
            f"this server is pinned to actor {pinned!r}; it cannot act as {requested!r}"
        )
    name = pinned or requested
    if not name:
        if len(actors) != 1:
            raise VikunjaError(f"actor is required (known actors: {', '.join(sorted(actors))})")
        return next(iter(actors.values()))
    if name not in actors:
        raise VikunjaError(f"unknown actor {name!r} (known actors: {', '.join(sorted(actors))})")
    return actors[name]
