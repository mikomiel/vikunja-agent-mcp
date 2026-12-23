"""Settings from the environment, and board rules from an optional TOML file.

The defaults fit an unmodified Vikunja: any label is allowed, a severity sets only the priority,
and the lanes are the ones that Vikunja gives a new project.
"""

import datetime
import math
import re
import tomllib
from collections.abc import Mapping
from dataclasses import dataclass, field, fields
from pathlib import Path
from typing import Any
from urllib.parse import urlsplit
from zoneinfo import ZoneInfo

from .errors import ConfigError, VikunjaError

DEFAULT_URL = "http://localhost:3456"


@dataclass(frozen=True, slots=True)
class Settings:
    """How this process reaches Vikunja, and the limits it keeps."""

    url: str = DEFAULT_URL
    timezone: datetime.tzinfo = datetime.UTC
    #: Seconds without an answer from Vikunja before one request fails.
    timeout: float = 30
    #: Seconds for one tool call, over all of its requests.
    deadline: float = 60
    #: When set, every tool is limited to this project (id, identifier or title).
    pinned_project: str = ""
    #: When set, every tool acts as this actor.
    pinned_actor: str = ""
    #: Offer the tools that create and share projects and manage teams.
    admin_tools: bool = False

    @classmethod
    def from_env(cls, environ: Mapping[str, str]) -> "Settings":
        def text(name: str, default: str = "") -> str:
            return environ.get(name, "").strip() or default

        return cls(
            url=_base_url(text("VIKUNJA_URL", DEFAULT_URL)),
            timezone=_timezone(text("VIKUNJA_TZ", "UTC")),
            timeout=_seconds("VIKUNJA_TIMEOUT", text("VIKUNJA_TIMEOUT", "30")),
            deadline=_seconds("VIKUNJA_DEADLINE", text("VIKUNJA_DEADLINE", "60")),
            pinned_project=text("VIKUNJA_MCP_PINNED_PROJECT"),
            pinned_actor=text("VIKUNJA_MCP_PINNED_ACTOR"),
            admin_tools=_flag("VIKUNJA_MCP_ADMIN_TOOLS", text("VIKUNJA_MCP_ADMIN_TOOLS", "false")),
        )


def _base_url(value: str) -> str:
    try:
        parts = urlsplit(value)
        usable = parts.scheme in ("http", "https") and parts.hostname and parts.port != 0
    except ValueError:
        usable = False
    if not usable or parts.username is not None or parts.query or parts.fragment:
        raise ConfigError(
            "VIKUNJA_URL must be the address of Vikunja, such as https://vikunja.example.com, "
            "without credentials, a query or a fragment"
        )
    return value.rstrip("/")


def _timezone(name: str) -> datetime.tzinfo:
    if name == "UTC":  # Needs no time zone database, which Windows does not have.
        return datetime.UTC
    try:
        return ZoneInfo(name)
    except (KeyError, ValueError, OSError) as error:
        raise ConfigError(f"VIKUNJA_TZ names no known time zone: {name!r}") from error


def _seconds(name: str, value: str) -> float:
    try:
        seconds = float(value)
    except ValueError:
        seconds = math.nan
    if not 0 < seconds < math.inf:
        raise ConfigError(f"{name} must be a number of seconds above zero, not {value!r}")
    return seconds


def _flag(name: str, value: str) -> bool:
    known = {"1": True, "true": True, "yes": True, "0": False, "false": False, "no": False}
    if value.lower() not in known:
        raise ConfigError(f"{name} must be true or false, not {value!r}")
    return known[value.lower()]


@dataclass(frozen=True, slots=True)
class Labels:
    #: Marks a defect. `file_bug` attaches it and `list_bugs` selects on it.
    bug: str = "bug"
    #: Marks a container of other tasks, which is never ready work itself.
    epic: str = "epic"
    #: Marks work that someone decided to defer. A new bug cannot carry it.
    deferred: str = "backlog"
    #: The closed vocabulary of the board. Empty allows any label.
    allowed: tuple[str, ...] = ()
    #: A task with one of these labels keeps its description, so its checklist is read-only.
    immutable: tuple[str, ...] = ()


@dataclass(frozen=True, slots=True)
class Lanes:
    #: Where work happens. A task in it is not ready to be taken.
    in_progress: str = "Doing"
    #: Other lanes whose tasks are not ready to be taken.
    blocking: tuple[str, ...] = ()
    #: Refuse a task without the bug label in the lane of a severity.
    severity_needs_bug: bool = False

    @property
    def not_ready(self) -> tuple[str, ...]:
        return (self.in_progress, *self.blocking)


@dataclass(frozen=True, slots=True)
class Severity:
    #: Vikunja's own priority, 1 to 5.
    priority: int
    #: The lane for a bug of this severity. Without one, the bug stays where Vikunja puts it.
    lane: str | None = None


@dataclass(frozen=True, slots=True)
class PullRequests:
    #: Repositories that evidence may come from. Empty allows any repository.
    repositories: tuple[str, ...] = ()

    def normalize(self, reference: str) -> str:
        """`owner/repo#N` for that form or for the URL of a GitHub, Forgejo or GitLab request."""
        text = str(reference).strip()
        match = _PR_SHORT.fullmatch(text) or _PR_URL.fullmatch(text)
        if match is None:
            raise VikunjaError(
                "PR_REF_INVALID: pr must be 'owner/repo#N' or the URL of a pull or merge "
                f"request, not {reference!r}"
            )
        repository, number = match.groups()
        allowed = {name.casefold() for name in self.repositories}
        if allowed and repository.casefold() not in allowed:
            raise VikunjaError(
                f"PR_REF_INVALID: {repository} is not one of the configured repositories: "
                f"{', '.join(self.repositories)}"
            )
        return f"{repository}#{number}"


_PR_REPOSITORY = r"((?:[\w.-]+/)+[\w.-]+)"
_PR_SHORT = re.compile(_PR_REPOSITORY + r"#([0-9]+)", re.ASCII)
_PR_URL = re.compile(
    r"https?://[^/\s]+/" + _PR_REPOSITORY + r"/(?:pulls?|-/merge_requests)/([0-9]+)(?:[/?#]\S*)?",
    re.ASCII,
)


@dataclass(frozen=True, slots=True)
class BoardPolicy:
    """The rules of one issue board. They apply to `project` and to no other project."""

    #: The project of the board and bug tools when a call names none. Without it, the pinned
    #: project is the board.
    project: str = ""
    #: Added to the instructions that the server gives to clients.
    instructions: str = ""
    labels: Labels = field(default_factory=Labels)
    lanes: Lanes = field(default_factory=Lanes)
    pull_requests: PullRequests = field(default_factory=PullRequests)
    #: From the most to the least severe.
    severities: Mapping[str, Severity] = field(
        default_factory=lambda: {f"P{rank}": Severity(priority=4 - rank) for rank in range(4)}
    )

    @classmethod
    def from_mapping(cls, raw: Mapping[str, Any]) -> "BoardPolicy":
        """The policy that a parsed config file states."""
        values = dict(raw)
        for name, section in (
            ("labels", Labels),
            ("lanes", Lanes),
            ("pull_requests", PullRequests),
        ):
            if name in values:
                values[name] = _build(section, values[name], name)
        if "severities" in values:
            table = values["severities"]
            if not isinstance(table, Mapping) or not table:
                raise ConfigError("severities must be a table with at least one severity")
            values["severities"] = {
                name.upper(): _build(Severity, entry, f"severities.{name}")
                for name, entry in table.items()
            }
        policy = _build(cls, values, "")
        for name, severity in policy.severities.items():
            if not 1 <= severity.priority <= 5:
                raise ConfigError(f"severities.{name}.priority must be a number from 1 to 5")
        priorities = [severity.priority for severity in policy.severities.values()]
        if len(set(priorities)) < len(priorities):
            raise ConfigError("severities must each have their own priority")
        return policy


def _build(section: type, raw: Any, path: str) -> Any:
    """A `section` from a TOML table. An unknown key or a value of another type is refused."""
    if not isinstance(raw, Mapping):
        raise ConfigError(f"{path} must be a table")
    known = {item.name: item.type for item in fields(section)}
    prefix = f"{path}." if path else ""
    if unknown := sorted(raw.keys() - known.keys()):
        raise ConfigError(f"unknown config key: {prefix}{unknown[0]}")
    values: dict[str, Any] = {}
    for name, value in raw.items():
        kind = known[name]
        if kind == tuple[str, ...]:
            if not isinstance(value, list) or not all(_is_text(one) for one in value):
                raise ConfigError(f"{prefix}{name} must be a list of non-empty strings")
            value = tuple(value)
        elif kind in (str, str | None):
            if not _is_text(value):
                raise ConfigError(f"{prefix}{name} must be a non-empty string")
        elif kind in (int, bool) and type(value) is not kind:
            wanted = "true or false" if kind is bool else "a whole number"
            raise ConfigError(f"{prefix}{name} must be {wanted}")
        values[name] = value
    try:
        return section(**values)
    except TypeError as error:
        raise ConfigError(f"{path} is incomplete: {error}") from error


def _is_text(value: Any) -> bool:
    return isinstance(value, str) and bool(value.strip())


def read_config(path: str) -> dict[str, Any]:
    """The parsed config file at `path`, or nothing when no path is given."""
    if not path:
        return {}
    try:
        return tomllib.loads(Path(path).read_text(encoding="utf-8"))
    except OSError as error:
        raise ConfigError(f"cannot read the config file {path}: {error.strerror}") from error
    except ValueError as error:
        raise ConfigError(f"the config file {path} is not valid TOML: {error}") from error
