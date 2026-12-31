"""The driver itself: what it must refuse, and what it must not let pass."""

import json
import os
import shutil
import subprocess
import sys
from pathlib import Path
from typing import Any

import fake_vikunja
import pytest
import run

HERE = Path(__file__).parent
REFUSED = {"name": "refused", "transport": "http", "start": "refused"}
#: Servers under test. The second one adds a label before it stops.
STOPS = "raise SystemExit(1)"
WRITES = """
import json, os, urllib.request
headers = {"Authorization": "Bearer " + os.environ["VIKUNJA_TOKEN"]}
url = os.environ["VIKUNJA_URL"] + "/api/v2/labels"
urllib.request.urlopen(urllib.request.Request(url, b'{"title": "left"}', headers)).close()
raise SystemExit(1)
"""
TELLS = """
import os, sys
token = os.environ["VIKUNJA_TOKEN"]
sys.exit(token + "x" * 1985 + token)
"""
FAILS = """
import json
print(json.dumps({"jsonrpc": "2.0", "id": json.loads(input())["id"], "error": {"message": "no"}}))
input()
"""

@pytest.fixture
def kit(tmp_path: Path) -> Path:
    """A copy of the driver with its own small tables, so that it needs no other file."""
    for name in ("run.py", "fake_vikunja.py"):
        shutil.copy(HERE / name, tmp_path)
    (tmp_path / "tools.json").write_text('{"tools": {}, "shapes": {}}', encoding="utf-8")
    (tmp_path / "permissions.json").write_text(
        '{"workflow": {"labels": ["create"]}, "admin": {}}', encoding="utf-8"
    )
    (tmp_path / "cases").mkdir()
    return tmp_path


def drive(kit: Path, case: dict[str, Any], *options: str, env: dict[str, str] | None = None):
    (kit / "cases" / "one.json").write_text(json.dumps({"cases": [case]}), encoding="utf-8")
    command = [sys.executable, str(kit / "run.py"), *options]
    env = os.environ | (env or {})  # Windows needs more than the variables of a test.
    return subprocess.run(
        command, env=env, capture_output=True, encoding="utf-8", timeout=60, check=False
    )


def serve(source: str) -> tuple[str, ...]:
    return ("--account", "user", "--", sys.executable, "-c", source)


class Real:
    """A second fake that stands for the Vikunja of `--real`."""

    def __init__(self, kit: Path) -> None:
        self.process, self.vikunja, _ = run.start_fake()
        tokens = {name: f"tk_{name}" for name in ("alex", "bot-example")}
        self.env = {
            "VIKUNJA_URL": self.vikunja.url,
            "VIKUNJA_TOKEN": tokens["alex"],
            "VIKUNJA_SETUP_TOKEN": tokens["alex"],
            "VIKUNJA_USERNAME": "alex",
            "VIKUNJA_SECOND_USERNAME": "sam",
            "VIKUNJA_BOT_USERNAME": "bot-example",
            "VIKUNJA_BOT_TOKEN": tokens["bot-example"],
            "VIKUNJA_BOT_ADMIN_TOKEN": tokens["bot-example"],
        }
        self.api = self.vikunja.api
        self.inbox = f"/projects/{self.vikunja.projects(inbox=True)[0]['id']}"

    def writes(self) -> list[str]:
        log = self.vikunja.control("GET", "requests")
        return [f"{one['method']} {one['path']}" for one in log if one["method"] != "GET"]


@pytest.fixture
def real(kit: Path):
    made = Real(kit)
    yield made
    made.process.stdin.close()
    made.process.wait()


def second_inbox(real: Real) -> None:
    number = real.api("POST", "/projects", {"title": "Inbox"})["id"]
    real.api("POST", f"/projects/{number}/tasks", {"title": "Keep"})


def trashed_project(real: Real) -> None:
    number = real.api("POST", "/projects", {"title": "Old"})["id"]
    real.api("DELETE", f"/projects/{number}")


def shared_with_a_team(real: Real) -> None:
    team = real.api("POST", "/teams", {"name": "Crew"})["id"]
    real.api("POST", f"{real.inbox}/teams", {"team_id": team})


IN_USE = {
    "a second Inbox": second_inbox,
    "a task in the Inbox": lambda real: real.api("POST", f"{real.inbox}/tasks", {"title": "Keep"}),
    "an archived project": lambda real: real.api(
        "POST", "/projects", {"title": "Old", "is_archived": True}
    ),
    "a project in the trash": trashed_project,
    "a label": lambda real: real.api("POST", "/labels", {"title": "docs"}),
    "an Inbox shared with a person": lambda real: real.api(
        "POST", f"{real.inbox}/users", {"username": "sam"}
    ),
    "an Inbox shared with a team": shared_with_a_team,
    "an Inbox shared by link": lambda real: real.api("POST", f"{real.inbox}/shares", {}),
}


@pytest.mark.parametrize("name", IN_USE)
def test_real_refuses_an_account_in_use_and_changes_nothing(
    kit: Path, real: Real, name: str
) -> None:
    IN_USE[name](real)
    real.vikunja.control("POST", "faults", [])  # Starts a new log.
    done = drive(kit, {"name": "empty"}, "--real", "--check-boards", env=real.env)
    assert done.returncode != 0
    assert "Refused: the cases would delete" in done.stderr
    assert real.writes() == []


def test_real_refuses_when_it_cannot_look_everywhere(kit: Path, real: Real) -> None:
    fault = {"method": "GET", "path": "/projects/deleted", "status": 401}
    real.vikunja.control("POST", "faults", [fault])
    done = drive(kit, {"name": "empty"}, "--real", "--check-boards", env=real.env)
    assert done.returncode != 0
    assert "Refused: cannot tell" in done.stderr
    assert real.writes() == []


def test_real_builds_the_boards_in_an_empty_account(kit: Path, real: Real) -> None:
    case = {"name": "board", "board": {"tasks": [{"title": "Work", "labels": ["docs"]}]}}
    done = drive(kit, case, "--real", "--check-boards", env=real.env)
    assert (done.returncode, done.stderr) == (0, "")
    assert "2 passed, 0 failed, 0 skipped" in done.stdout
    assert real.vikunja.in_use() == []


def test_clear_leaves_nothing_of_a_case(real: Real) -> None:
    """Also what a case has put in the trash itself, where it would keep its identifier."""
    top = real.api("POST", "/projects", {"title": "Top", "identifier": "TOP"})["id"]
    real.api("POST", "/projects", {"title": "Below", "parent_project_id": top})
    second_inbox(real)
    trashed_project(real)
    real.api("POST", f"{real.inbox}/tasks", {"title": "Left"})
    real.api("POST", f"{real.inbox}/users", {"username": "sam"})
    shared_with_a_team(real)
    real.api("POST", f"{real.inbox}/shares", {})
    run.Vikunja(real.vikunja.url, "tk_alex", "alex", "sam", False).clear()
    assert real.vikunja.in_use() == []


def test_an_excerpt_hides_a_token_before_it_cuts(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(run, "SECRETS", {"tk_synthetic"})
    shown = run.excerpt(b"x" * 295 + b"tk_synthetic")
    assert "tk_" not in shown


def test_a_run_that_skips_every_case_fails(kit: Path, real: Real) -> None:
    done = drive(kit, {**REFUSED, "max_requests": 0}, "--real", *serve(STOPS), env=real.env)
    assert "0 passed, 0 failed, 1 skipped" in done.stdout
    assert done.returncode == 1


@pytest.mark.parametrize("limit", [{}, {"after": "unchanged"}, {"max_requests": 0}])
def test_a_refused_start_may_not_touch_the_board(kit: Path, limit: dict[str, Any]) -> None:
    assert drive(kit, {**REFUSED, **limit}, *serve(STOPS)).returncode == 0
    assert drive(kit, {**REFUSED, **limit}, *serve(WRITES)).returncode == bool(limit)


def test_a_refused_start_needs_http(kit: Path) -> None:
    done = drive(kit, {"name": "refused", "start": "refused"}, *serve(STOPS))
    assert done.returncode == 1
    assert '"start": "refused" needs "transport": "http"' in done.stdout


def test_an_error_reply_to_initialize_fails_the_case(kit: Path) -> None:
    done = drive(kit, {"name": "starts", "steps": []}, *serve(FAILS))
    assert done.returncode == 1
    assert "initialize answered an error" in done.stdout


def test_a_token_in_the_server_log_is_not_printed(kit: Path) -> None:
    done = drive(kit, {"name": "starts", "steps": []}, *serve(TELLS))
    assert done.returncode == 1
    assert "<token>" in done.stdout
    assert "alex_" not in done.stdout + done.stderr


def test_the_fake_takes_a_number_between_commas_for_a_label_id() -> None:
    vikunja = fake_vikunja.Vikunja()
    alex = vikunja.users[0]
    number = vikunja.create_label(alex, {}, {"title": "docs"})["id"]
    vikunja.create_label(alex, {}, {"title": f"x,{number}"})  # The text that is searched for.
    found = vikunja.list_labels(alex, {"q": [f"x,{number}"]}, {})
    assert [one["title"] for one in found["items"]] == ["docs"]


def test_the_fake_does_not_wait_for_an_acknowledgement() -> None:
    assert fake_vikunja.Handler.disable_nagle_algorithm


def test_the_fake_shows_only_the_projects_of_the_page(monkeypatch: pytest.MonkeyPatch) -> None:
    vikunja = fake_vikunja.Vikunja()
    alex = vikunja.users[0]
    for number in range(4):
        vikunja.create_project(alex, {}, {"title": f"Board {number}"})
    shown = []
    show = vikunja.show_project
    monkeypatch.setattr(
        vikunja, "show_project", lambda user, one: shown.append(one["title"]) or show(user, one)
    )
    query = {"q": ["board"], "per_page": ["3"], "page": ["2"]}
    reply = vikunja.list_projects(alex, query, {})
    assert shown == ["Board 3"]
    assert [one["title"] for one in reply["items"]] == ["Board 3", "Favorites"]
    assert (reply["total"], reply["total_pages"]) == (4, 2)
