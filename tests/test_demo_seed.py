"""The demo of examples/demo: its data fits its board rules and its files hold no token."""

import importlib.util
import json
import sys
import threading
import tomllib
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import pytest

DEMO = Path(__file__).parents[1] / "examples" / "demo"
spec = importlib.util.spec_from_file_location("demo_seed", DEMO / "seed.py")
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)
BOARD = tomllib.loads((DEMO / "board.toml").read_text(encoding="utf-8"))


def test_the_issues_fit_the_board_rules():
    titles = [issue["title"] for issue in demo.ISSUES]
    assert len(set(titles)) == len(titles)
    lanes = {"To-Do", "Doing", "Done", *demo.NEW_LANES}
    for issue in demo.ISSUES:
        assert set(issue["labels"]) <= set(BOARD["labels"]["allowed"])
        assert issue.get("lane", "To-Do") in lanes
        assert issue.get("blocked_by", titles[0]) in titles
    priorities = {name: rule["priority"] for name, rule in BOARD["severities"].items()}
    assert priorities == demo.PRIORITIES


def test_a_checklist_has_the_form_that_the_server_reads():
    assert demo.checklist_html(["a < b"]) == (
        '<ul data-type="taskList">'
        '<li data-type="taskItem" data-checked="false"><p>a &lt; b</p></li></ul>'
    )


def test_the_client_config_names_the_token_file_and_holds_no_token():
    env = demo.client_config("http://127.0.0.1:3456", "server")
    env = env["mcpServers"]["vikunja-demo"]["env"]
    assert "VIKUNJA_TOKEN" not in env
    assert Path(env["VIKUNJA_TOKEN_FILE"]).parent.name == ".generated"
    assert "/.generated/" in (DEMO / ".gitignore").read_text(encoding="utf-8").splitlines()
    assert "tk_" not in json.dumps(env)


def test_it_refuses_an_instance_on_another_machine(monkeypatch):
    monkeypatch.setattr(sys, "argv", ["seed.py", "--url", "https://vikunja.example.com"])
    with pytest.raises(SystemExit, match="not on this machine"):
        demo.main()


def test_an_old_python_stops_before_any_request(monkeypatch):
    def request(*_args, **_kwargs):
        pytest.fail("a request was made")

    for name in ("wait_until_up", "call", "request"):
        monkeypatch.setattr(demo.vikunja, name, request)
    monkeypatch.setattr(sys, "argv", ["seed.py"])
    monkeypatch.setattr(sys, "version_info", (3, 11, 9))
    with pytest.raises(SystemExit, match="Python 3.12 or later"):
        demo.main()


def test_a_redirect_is_not_followed():
    paths = []

    class Redirect(BaseHTTPRequestHandler):
        def do_GET(self):
            paths.append(self.path)
            self.send_response(302)
            self.send_header("Location", "/elsewhere")
            self.send_header("Content-Length", "0")
            self.end_headers()

        def log_message(self, *_args):
            pass

    with HTTPServer(("127.0.0.1", 0), Redirect) as server:
        threading.Thread(target=server.serve_forever, daemon=True).start()
        base = f"http://127.0.0.1:{server.server_port}"
        try:
            status, _answer = demo.vikunja.call(base, "GET", "/api/v2/projects", token="made-up")
            with pytest.raises(SystemExit, match="did not answer"):
                demo.vikunja.wait_until_up(base, -1)
        finally:
            server.shutdown()
    assert status == 302
    assert paths == ["/api/v2/projects", "/api/v1/info"]
