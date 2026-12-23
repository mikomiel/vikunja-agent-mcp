"""Failures that a tool reports to its caller."""

from typing import Any


class VikunjaError(RuntimeError):
    """A failure with a message written for the caller.

    `details` are extra fields of the tool's error result, such as the id of a task that a
    failed call created before it stopped.
    """

    def __init__(self, message: str, *, details: dict[str, Any] | None = None) -> None:
        super().__init__(message)
        self.details = details or {}


class ConfigError(VikunjaError):
    """A setting or the config file cannot be used."""


class RequestFailed(VikunjaError):
    """One API call failed.

    `kind` is "http", "network", "timeout", "redirect", "too_large" or "decode". `status` is the
    HTTP status, and `code` is Vikunja's own error code. Decide on these, never on the message.
    """

    def __init__(
        self, message: str, *, kind: str, status: int | None = None, code: int | None = None
    ) -> None:
        super().__init__(message)
        self.kind = kind
        self.status = status
        self.code = code


class IncompleteList(VikunjaError):
    """A list could not be read to its end. `rows` are the rows read before that."""

    def __init__(self, message: str, *, rows: list[dict[str, Any]] | None = None) -> None:
        super().__init__(message)
        self.rows = rows or []
