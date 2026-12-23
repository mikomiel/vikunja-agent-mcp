"""The connection to the Vikunja API, version 2.

A `Client` lives as long as the server. Each tool call opens one `Call`, which acts as one actor
and has one deadline over all of its requests. The client connects directly: it follows no
redirect and uses no proxy, so a token reaches the configured address and nothing else.
"""

import http.client
import json
import socket
import ssl
import time
from typing import Any
from urllib.parse import urlencode, urlsplit

from .actors import Actor, Credentials, Token
from .config import BoardPolicy, Settings
from .errors import RequestFailed

MAX_BODY = 5 * 1024 * 1024
MAX_ERROR_BODY = 64 * 1024
MAX_ERROR_TEXT = 400
RETRY_PAUSE = 0.25


class Client:
    """What the calls of one server share."""

    def __init__(self, settings: Settings, policy: BoardPolicy, credentials: Credentials) -> None:
        self.settings = settings
        self.policy = policy
        self.credentials = credentials
        self._address = urlsplit(settings.url)
        self._tls = ssl.create_default_context() if self._address.scheme == "https" else None

    def call(self, actor: Actor) -> "Call":
        return Call(self, actor)

    def connect(self, timeout: float) -> http.client.HTTPConnection:
        host, port = self._address.hostname, self._address.port
        if self._tls is None:
            return http.client.HTTPConnection(host, port, timeout=timeout)
        return http.client.HTTPSConnection(host, port, timeout=timeout, context=self._tls)

    def target(self, path: str, params: dict[str, Any] | None) -> str:
        query = {
            name: str(value).lower() if isinstance(value, bool) else value
            for name, value in (params or {}).items()
            if value is not None
        }
        target = f"{self._address.path}/api/v2{path}"
        return f"{target}?{urlencode(query, doseq=True)}" if query else target


class Call:
    """One tool call: requests as one actor, until one deadline."""

    def __init__(self, client: Client, actor: Actor) -> None:
        self.client = client
        self.actor = actor
        self.settings = client.settings
        self.policy = client.policy
        self._ends = time.monotonic() + client.settings.deadline

    def remaining(self) -> float:
        """The seconds this call has left, or a failure when it has none."""
        left = self._ends - time.monotonic()
        if left <= 0:
            raise RequestFailed(
                f"the call reached its limit of {self.settings.deadline:g} seconds", kind="timeout"
            )
        return left

    def get(self, path: str, params: dict[str, Any] | None = None, *, stored: bool = False) -> Any:
        """Read `path`. Rich text comes as Markdown, or as the HTML in the store when `stored`."""
        if not stored:
            params = {"format": "markdown", **(params or {})}
        try:
            return self._request("GET", path, params=params)
        except RequestFailed as error:
            if not _is_transient(error) or self.remaining() <= RETRY_PAUSE:
                raise
        time.sleep(RETRY_PAUSE)
        return self._request("GET", path, params=params)

    def post(self, path: str, body: Any = None) -> Any:
        return self._request("POST", path, body=body)

    def put(self, path: str, body: Any) -> Any:
        return self._request("PUT", path, body=body)

    def patch(self, path: str, body: Any) -> Any:
        """Merge `body` into `path`. Returns None when Vikunja had nothing to change."""
        return self._request("PATCH", path, body=body, media="application/merge-patch+json")

    def delete(self, path: str) -> Any:
        return self._request("DELETE", path)

    def _request(self, method: str, path: str, **options: Any) -> Any:
        token = self.client.credentials.token(self.actor)
        try:
            return self._send(method, path, token, **options)
        except RequestFailed as error:
            if error.status != 401:
                raise
            # A refused request did nothing, so a write may be sent again too.
            fresh = self.client.credentials.token(self.actor, refresh=True)
            if fresh.value == token.value:
                raise
        return self._send(method, path, fresh, **options)

    def _send(
        self,
        method: str,
        path: str,
        token: Token,
        *,
        params: dict[str, Any] | None = None,
        body: Any = None,
        media: str = "application/json",
    ) -> Any:
        what = f"{method} {path}"
        headers = {"Authorization": f"Bearer {token.value}", "Accept": "application/json"}
        payload = None
        if body is not None:
            payload = json.dumps(body).encode()
            headers["Content-Type"] = media
        connection = self.client.connect(min(self.settings.timeout, self.remaining()))
        sent = False
        try:
            connection.connect()
            sent = True
            connection.request(method, self.client.target(path, params), payload, headers)
            stream = connection.sock
            response = connection.getresponse()
            failed = not (200 <= response.status < 300 or response.status == 304)
            content = self._read(stream, response, MAX_ERROR_BODY if failed else MAX_BODY)
        except (OSError, http.client.HTTPException) as error:
            raise self._unreachable(what, error, unknown=sent and method != "GET") from error
        finally:
            connection.close()
        if failed:
            raise _refused(what, response.status, content, token)
        if len(content) > MAX_BODY:
            raise RequestFailed(
                f"Vikunja {what} returned more than {MAX_BODY // 1024**2} MiB", kind="too_large"
            )
        if not content:
            return None
        try:
            return json.loads(content)
        except ValueError as error:
            raise RequestFailed(
                f"Vikunja returned a body that is not JSON for {what}", kind="decode"
            ) from error

    def _read(self, stream: socket.socket, response: http.client.HTTPResponse, limit: int) -> bytes:
        """The body, up to one byte past `limit`, while the deadline allows."""
        content = bytearray()
        while len(content) <= limit and not response.isclosed():
            left = self._ends - time.monotonic()
            if left <= 0:
                raise TimeoutError
            stream.settimeout(min(self.settings.timeout, left))
            chunk = response.read1(min(65536, limit + 1 - len(content)))
            if not chunk:
                break
            content += chunk
        if response.length and len(content) <= limit:
            raise http.client.IncompleteRead(bytes(content), response.length)
        return bytes(content)

    def _unreachable(self, what: str, error: Exception, *, unknown: bool) -> RequestFailed:
        late = isinstance(error, TimeoutError)
        reason = "no answer in time" if late else str(error) or type(error).__name__
        message = f"Vikunja did not answer {what} at {self.settings.url}: {reason}"
        if unknown:
            message += ". The change may have been made; read before you try again"
        return RequestFailed(message, kind="timeout" if late else "network")


def _refused(what: str, status: int, content: bytes, token: Token) -> RequestFailed:
    if 300 <= status < 400:
        return RequestFailed(
            f"Vikunja answered {what} with a redirect (HTTP {status}), which this client does not "
            "follow. Set VIKUNJA_URL to the final address",
            kind="redirect",
            status=status,
        )
    code, problem = _problem(content)
    message = f"Vikunja {what} failed (HTTP {status}): {problem}"
    if status == 401:
        message += (
            f". The API token {token.name} is not valid or does not permit this route. "
            "The permissions of a token are fixed when it is created"
        )
    return RequestFailed(message, kind="http", status=status, code=code)


def _is_transient(error: RequestFailed) -> bool:
    return error.kind in ("network", "timeout") or error.status in (502, 503, 504)


def _problem(content: bytes) -> tuple[int | None, str]:
    """The Vikunja error code and a short text from the body of a refusal."""
    text = content.decode("utf-8", "replace")
    try:
        problem = json.loads(text)
    except ValueError:
        problem = None
    if not isinstance(problem, dict):
        return None, text[:MAX_ERROR_TEXT].strip() or "no reason given"
    parts = [problem.get("title"), problem.get("detail")]
    errors = problem.get("errors")
    for one in errors if isinstance(errors, list) else []:
        if isinstance(one, dict) and one.get("message"):
            parts.append(f"{one.get('location') or 'request'}: {one['message']}")
    said = "; ".join(dict.fromkeys(str(part) for part in parts if part))
    code = problem.get("code")
    code = code if type(code) is int and code > 0 else None
    said = said[:MAX_ERROR_TEXT] or "no reason given"
    return code, f"{said} (code {code})" if code else said
