"""What the transport does with the answers, and the silence, of a server."""

import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest

from vikunja_agent_mcp import http
from vikunja_agent_mcp.actors import EnvCredentials
from vikunja_agent_mcp.config import BoardPolicy, Settings
from vikunja_agent_mcp.errors import RequestFailed

OK = (200, {"id": 7})


class Script:
    """A server that gives the listed answers in turn and keeps the requests it saw."""

    def __init__(self) -> None:
        self.answers: list = []
        self.seen: list[tuple[str, str, dict[str, str], bytes]] = []
        script = self

        class Handler(BaseHTTPRequestHandler):
            def answer(self) -> None:
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                script.seen.append((self.command, self.path, dict(self.headers), body))
                answer = script.answers.pop(0)
                if callable(answer):
                    answer(self)
                    return
                status, content, *headers = answer
                content = content if isinstance(content, bytes) else json.dumps(content).encode()
                self.send_response(status)
                for name, value in headers:
                    self.send_header(name, value)
                self.send_header("Content-Length", str(len(content)))
                self.end_headers()
                self.wfile.write(content)

            do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = answer

            def log_message(self, *_: object) -> None: ...

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_port}"
        self.environ = {"VIKUNJA_TOKEN": "tk_old"}

    def call(self, **settings) -> http.Call:
        credentials = EnvCredentials(self.environ)
        client = http.Client(Settings(url=self.url, **settings), BoardPolicy(), credentials)
        return client.call(credentials.actors["me"])


@pytest.fixture
def script(monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(http, "RETRY_PAUSE", 0)
    script = Script()
    thread = threading.Thread(target=script.server.serve_forever, args=(0.01,), daemon=True)
    thread.start()
    yield script
    script.server.shutdown()
    script.server.server_close()


def hang_up(handler: BaseHTTPRequestHandler) -> None:
    handler.close_connection = True


def cut_short(handler: BaseHTTPRequestHandler) -> None:
    handler.send_response(200)
    handler.send_header("Content-Length", "100")
    handler.end_headers()


def drip(handler: BaseHTTPRequestHandler) -> None:
    handler.send_response(200)
    handler.end_headers()
    try:
        for _ in range(100):
            handler.wfile.write(b" ")
            time.sleep(0.02)
    except OSError:
        pass


def test_a_read_asks_for_markdown_and_a_write_sends_json(script: Script) -> None:
    script.answers = [OK, OK, OK]
    call = script.call()
    assert call.get("/tasks/7", {"q": "a b", "page": None, "expand": ["x", "y"]}) == {"id": 7}
    call.get("/tasks/7", stored=True)
    call.patch("/tasks/7", {"title": "ż"})
    paths = [path for _, path, _, _ in script.seen]
    assert paths[0] == "/api/v2/tasks/7?format=markdown&q=a+b&expand=x&expand=y"
    assert paths[1:] == ["/api/v2/tasks/7"] * 2
    _, _, headers, body = script.seen[2]
    assert json.loads(body) == {"title": "ż"}
    assert headers["Content-Type"] == "application/merge-patch+json"
    assert headers["Authorization"] == "Bearer tk_old"


@pytest.mark.parametrize("answer", [(304, b""), (204, b"")])
def test_an_empty_success_is_none(script: Script, answer: tuple) -> None:
    script.answers = [answer]
    assert script.call().patch("/tasks/7", {}) is None


@pytest.mark.parametrize("answer", [(503, b"busy"), (502, b""), hang_up, cut_short])
def test_a_read_is_tried_twice_and_a_write_once(script: Script, answer: object) -> None:
    script.answers = [answer, OK]
    assert script.call().get("/tasks/7") == {"id": 7}
    script.answers = [answer, answer, OK]
    with pytest.raises(RequestFailed):
        script.call().get("/tasks/7")
    script.answers = [answer, OK]
    with pytest.raises(RequestFailed):
        script.call().post("/tasks/7/comments", {"comment": "x"})
    assert script.answers == [OK]


def test_a_write_without_an_answer_says_that_it_may_have_happened(script: Script) -> None:
    script.answers = [hang_up]
    with pytest.raises(RequestFailed, match="may have been made") as failed:
        script.call().delete("/tasks/7")
    assert failed.value.kind == "network"


@pytest.mark.parametrize("status", [301, 302, 307, 308])
def test_a_redirect_is_refused_and_the_token_stays(script: Script, status: int) -> None:
    other = Script()  # Nothing answers there: a request to it would hang the test.
    script.answers = [(status, b"", ("Location", f"{other.url}/api/v2/tasks/7"))]
    with pytest.raises(RequestFailed, match="VIKUNJA_URL") as failed:
        script.call().get("/tasks/7")
    other.server.server_close()
    assert (failed.value.kind, failed.value.status) == ("redirect", status)
    assert other.seen == []


@pytest.mark.parametrize("method", ["get", "delete"])
def test_a_refused_token_is_read_again_once(script: Script, method: str) -> None:
    refusal = (401, {"title": "Unauthorized"})
    script.answers = [refusal]
    with pytest.raises(RequestFailed, match="VIKUNJA_TOKEN"):
        getattr(script.call(), method)("/tasks/7")

    class Rotated(EnvCredentials):
        def token(self, actor, *, refresh=False):
            if refresh:
                self._environ["VIKUNJA_TOKEN"] = "tk_new"
            return super().token(actor)

    credentials = Rotated(script.environ)
    client = http.Client(Settings(url=script.url), BoardPolicy(), credentials)
    script.answers = [refusal, OK]
    assert getattr(client.call(credentials.actors["me"]), method)("/tasks/7") == {"id": 7}
    assert script.seen[-1][2]["Authorization"] == "Bearer tk_new"


def test_a_refusal_carries_status_and_code_and_a_bounded_text(script: Script) -> None:
    problem = {
        "title": "Unprocessable Entity",
        "detail": "x" * 5000,
        "code": 4002,
        "errors": [{"location": "body.title", "message": "too short"}],
    }
    script.answers = [(422, problem), (500, b"<html>" + b"y" * 200_000)]
    with pytest.raises(RequestFailed, match=r"Unprocessable.*code 4002") as failed:
        script.call().put("/tasks/7", {})
    assert (failed.value.kind, failed.value.status, failed.value.code) == ("http", 422, 4002)
    with pytest.raises(RequestFailed) as plain:
        script.call().put("/tasks/7", {})
    assert (plain.value.status, plain.value.code) == (500, None)
    assert max(len(str(failed.value)), len(str(plain.value))) < 600


@pytest.mark.parametrize(
    ("answer", "kind"), [((200, b"<html>"), "decode"), ((200, b" " * 2000), "too_large")]
)
def test_an_unusable_body_is_an_error(
    script: Script, monkeypatch: pytest.MonkeyPatch, answer: tuple, kind: str
) -> None:
    monkeypatch.setattr(http, "MAX_BODY", 1000)
    script.answers = [answer]
    with pytest.raises(RequestFailed) as failed:
        script.call().get("/tasks/7")
    assert failed.value.kind == kind


def test_the_deadline_covers_a_slow_body_and_every_request_after_it(script: Script) -> None:
    script.answers = [drip, OK]
    call = script.call(deadline=0.2)
    started = time.monotonic()
    with pytest.raises(RequestFailed) as failed:
        call.get("/tasks/7")
    assert failed.value.kind == "timeout"
    with pytest.raises(RequestFailed, match="limit of 0.2 seconds"):
        call.post("/tasks/7/comments", {"comment": "x"})
    assert time.monotonic() - started < 1
    assert script.answers == [OK]
