#!/usr/bin/env python3
"""Seed a throwaway Vikunja and create a scoped API token for it.

Run it only against an instance you are going to delete: it registers users with random
passwords. It needs Python 3.12 and nothing outside the standard library, so a server written
in any language can be tested with its output:

    VIKUNJA_URL, VIKUNJA_TOKEN, VIKUNJA_SETUP_TOKEN, VIKUNJA_USERNAME, VIKUNJA_SECOND_USERNAME,
    VIKUNJA_BOT_USERNAME, VIKUNJA_BOT_TOKEN, VIKUNJA_BOT_ADMIN_TOKEN

tests/contract/permissions.json owns the permissions of the server's token: "workflow", and what
"admin", the opt-in tools, needs on top. CALLS and ADMIN_CALLS try each of them with the REST
calls the server makes, and the script stops when the calls and the file name different sets.
VIKUNJA_TOKEN, for the server under test, gets "workflow" only. VIKUNJA_SETUP_TOKEN, for a test
driver, also holds "admin" and what SETUP_CALLS needs. VIKUNJA_BOT_TOKEN and
VIKUNJA_BOT_ADMIN_TOKEN belong to a bot of the first account. Neither person holds a project
besides their Inbox, and the bot holds none.

--probe uses other accounts to check that each listed permission is needed by exactly the calls
that name it, for a personal token and for a bot token, and how refusals and bots behave.
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import pathlib
import secrets
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

TABLE = pathlib.Path(__file__).parent.parent / "tests" / "contract" / "permissions.json"
OWNER = "contract-owner"
SECOND = "alex"
BOT = "bot-contract"

# (method, path, permissions, body), in an order in which each call can run.
# {name} in a path, or "{name}" as a body value, is an id saved by the setup or an earlier call.
CALLS = [
    ("GET", "/user", "other.user", None),
    ("GET", "/projects", "projects.read_all", None),
    ("GET", "/projects/{project}", "projects.read_one", None),
    ("GET", "/projects/{project}/users/search?q={second}", "projects.users_search", None),
    ("GET", "/projects/{project}/views", "projects_views.read_all", None),
    ("GET", "/labels", "labels.read_all", None),
    ("POST", "/labels", "labels.create", {"title": "demo"}),
    ("GET", "/tasks", "tasks.read_all", None),
    ("GET", "/projects/{project}/tasks", "tasks.read_all", None),
    ("GET", "/projects/{project}/tasks?expand=buckets", "tasks.read_all", None),
    ("POST", "/projects/{project}/tasks", "tasks.create", {"title": "First"}),
    ("POST", "/projects/{project}/tasks", "tasks.create", {"title": "Second"}),
    ("GET", "/projects/{project}/tasks/by-index/1", "projects.tasks_by_index", None),
    ("GET", "/tasks/{task}", "tasks.read_one", None),
    ("GET", "/tasks/{task}?expand=buckets", "tasks.read_one", None),
    ("GET", "/tasks/{task}?expand=comments", "tasks.read_one tasks_comments.read_all", None),
    ("GET", "/tasks/{task}?expand=comment_count", "tasks.read_one tasks_comments.read_all", None),
    ("PUT", "/tasks/{task}", "tasks.update", {"title": "First", "done": True}),
    ("PATCH", "/tasks/{task}", "tasks.update", {"done": False}),
    ("GET", "/projects/{project}/views/{view}/buckets/tasks", "projects.views_buckets_tasks", None),
    ("PUT", "/projects/{project}/views/{view}/buckets/{bucket}/tasks",
     "projects.views_buckets_tasks_update", {"task_id": "{task}"}),
    ("GET", "/tasks/{task}/comments", "tasks_comments.read_all", None),
    ("POST", "/tasks/{task}/comments", "tasks_comments.create", {"comment": "Note"}),
    ("POST", "/tasks/{task}/labels", "tasks_labels.create", {"label_id": "{label}"}),
    ("DELETE", "/tasks/{task}/labels/{label}", "tasks_labels.delete", None),
    ("POST", "/tasks/{task}/assignees", "tasks_assignees.create", {"user_id": "{user}"}),
    ("DELETE", "/tasks/{task}/assignees/{user}", "tasks_assignees.delete", None),
    ("PUT", "/tasks/{task}/assignees/bulk", "tasks_assignees.update_bulk",
     {"assignees": [{"id": "{user}"}]}),
    ("POST", "/tasks/{task}/relations", "tasks_relations.create",
     {"other_task_id": "{other}", "relation_kind": "related"}),
    ("DELETE", "/tasks/{task}/relations/related/{other}", "tasks_relations.delete", None),
    ("DELETE", "/tasks/{other}", "tasks.delete", None),
    ("DELETE", "/labels/{label}", "labels.delete", None),
]

ADMIN_CALLS = [
    ("POST", "/projects", "projects.create", {"title": "Demo admin"}),
    ("GET", "/teams", "teams.read_all", None),
    ("POST", "/teams", "teams.create", {"name": "Demo team"}),
    ("POST", "/teams/{team}/members", "teams_members.create", {"username": "{second}"}),
    ("DELETE", "/teams/{team}/members/{second}", "teams_members.delete", None),
    ("POST", "/projects/{project}/teams", "projects_teams.create",
     {"team_id": "{team}", "permission": 1}),
    ("POST", "/projects/{project}/users", "projects_users.create",
     {"username": "{second}", "permission": 1}),
]

# What a test driver needs on top, to prepare a board and to remove the projects it made.
SETUP_CALLS = [
    ("GET", "/projects/{project}/users", "projects_users.read_all", None),
    ("DELETE", "/projects/{project}/users/{second}", "projects_users.delete", None),
    ("GET", "/projects/{project}/teams", "projects_teams.read_all", None),
    ("DELETE", "/projects/{project}/teams/{team}", "projects_teams.delete", None),
    ("GET", "/projects/{project}/views", "projects_views.read_all", None),
    ("GET", "/projects/{project}/views/{view}/buckets", "projects.views_buckets", None),
    ("POST", "/projects/{project}/views/{view}/buckets", "projects.views_buckets_create",
     {"title": "Demo"}),
    # The driver refuses an account that has something in the trash or a shared Inbox.
    ("GET", "/projects/deleted", "projects.deleted", None),
    ("GET", "/projects/{project}/shares", "projects_shares.read_all", None),
    ("DELETE", "/projects/{project}/shares/{share}", "projects_shares.delete", None),
    ("DELETE", "/projects/{project}/views/{view}", "projects_views.delete", None),
    ("DELETE", "/projects/{project}", "projects.delete", None),
    # A deleted project goes to the trash and keeps its identifier there.
    ("DELETE", "/projects/{project}/permanent", "projects.permanent", None),
]


class NoRedirect(urllib.request.HTTPRedirectHandler):
    """Report a redirect as an error, so that no request leaves the given address."""

    def redirect_request(self, *_args):
        return None


# No proxy and no redirect: the instance is on this machine, and the requests carry credentials.
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect)


def permissions(calls) -> dict[str, list[str]]:
    """Return the token permissions that the calls need, in the shape Vikunja takes."""
    wanted: dict[str, set[str]] = {}
    for _method, _path, needs, _body in calls:
        for need in needs.split():
            group, name = need.split(".")
            wanted.setdefault(group, set()).add(name)
    return {group: sorted(names) for group, names in sorted(wanted.items())}


def check_documented() -> None:
    """Fail unless the calls need exactly the permissions of the file."""
    table = json.loads(TABLE.read_text(encoding="utf-8"))
    for name, calls in (("workflow", CALLS), ("admin", ADMIN_CALLS)):
        listed = {group: sorted(names) for group, names in sorted(table[name].items())}
        if listed != permissions(calls):
            fail(f"{TABLE.name} {name} differs: the calls need {json.dumps(permissions(calls))}")


def call(base: str, method: str, path: str, *, token: str | None = None, body=None):
    """Return the status and the decoded answer, also for a refused request."""
    headers = {"Accept": "application/json"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = (
            "application/merge-patch+json" if method == "PATCH" else "application/json"
        )
    req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
    try:
        with OPENER.open(req, timeout=30) as response:
            status, raw = response.status, response.read()
    except urllib.error.HTTPError as error:
        status, raw = error.code, error.read()
    try:
        return status, json.loads(raw) if raw else None
    except ValueError:
        return status, raw.decode(errors="replace")


def request(base: str, method: str, path: str, *, token: str | None = None, body=None):
    status, answer = call(base, method, path, token=token, body=body)
    if status >= 300:
        fail(f"{method} {path} -> {status}: {json.dumps(answer)[:500]}")
    return answer


def fail(message: str) -> None:
    """Stop, and show the reason as an annotation that needs no job log."""
    if os.environ.get("GITHUB_ACTIONS") == "true":
        print(f"::error title=seed Vikunja::{message}")
    raise SystemExit(message)


def wait_until_up(base: str, seconds: int) -> None:
    deadline = time.monotonic() + seconds
    while True:
        try:
            with OPENER.open(base + "/api/v1/info", timeout=5):
                return
        except OSError as error:
            if time.monotonic() > deadline:
                fail(f"Vikunja did not answer within {seconds}s: {error}")
            time.sleep(1)


def register(base: str, username: str) -> str:
    password = secrets.token_urlsafe(24)
    body = {"username": username, "email": f"{username}@example.com", "password": password}
    for attempt in range(1, 6):
        status, answer = call(base, "POST", "/api/v1/register", body=body)
        if status != 500:
            break
        print(f"::warning title=register::{username} got 500 on attempt {attempt}")
        time.sleep(1)
    if status >= 300:
        fail(f"register {username} -> {status}: {json.dumps(answer)[:500]}")
    return password


def open_session(base: str, owner: str, second: str) -> str:
    """Register both users and return a login session of the first one."""
    password = register(base, owner)
    register(base, second)
    login = {"username": owner, "password": password}
    return request(base, "POST", "/api/v1/login", body=login)["token"]


def create_token(
    base: str, session: str, wanted: dict, owner_id: int | None = None, seconds: int = 86400
) -> str:
    """Create a token for the session's user, or for a bot that they own."""
    expires = datetime.datetime.now(datetime.UTC) + datetime.timedelta(seconds=seconds)
    body = {
        "title": "contract",
        "permissions": wanted,
        "expires_at": expires.strftime("%Y-%m-%dT%H:%M:%SZ"),
    }
    if owner_id:
        body["owner_id"] = owner_id
    token = request(base, "POST", "/api/v2/tokens", token=session, body=body)["token"]
    if os.environ.get("GITHUB_ACTIONS") == "true":
        print(f"::add-mask::{token}")
    return token


def check_offered(base: str, session: str, wanted: dict) -> None:
    """Fail with the whole list when Vikunja does not know a permission."""
    offered = request(base, "GET", "/api/v1/routes", token=session)
    unknown = [
        f"{group}.{name}"
        for group, names in wanted.items()
        for name in names
        if name not in offered.get(group, {})
    ]
    if unknown:
        listing = {group: sorted(names) for group, names in sorted(offered.items())}
        fail(f"Vikunja does not offer {unknown}; it offers {json.dumps(listing)}")


def fill(value, ids: dict):
    """Replace a "{name}" body value with the saved value, keeping its type."""
    if isinstance(value, dict):
        return {key: fill(item, ids) for key, item in value.items()}
    if isinstance(value, list):
        return [fill(item, ids) for item in value]
    if isinstance(value, str) and value.startswith("{") and value.endswith("}"):
        return ids[value[1:-1]]
    return value


def remember(method: str, path: str, result, ids: dict) -> None:
    """Save the ids that later calls need from one answer."""
    if method == "POST" and path == "/projects":
        ids["project"] = result["id"]
    elif method == "POST" and path == "/teams":
        ids["team"] = result["id"]
    elif method == "POST" and path == "/labels":
        ids["label"] = result["id"]
    elif method == "POST" and path == "/projects/{project}/tasks":
        ids["other" if "task" in ids else "task"] = result["id"]
    elif path.startswith("/projects/{project}/users/search"):
        found = result["items"] if isinstance(result, dict) else result
        ids["user"] = next(user["id"] for user in found if user["username"] == ids["second"])
    elif path == "/projects/{project}/views":
        ids["view"] = next(v["id"] for v in result["items"] if v["view_kind"] == "kanban")
    elif path == "/projects/{project}/views/{view}/buckets/tasks":
        ids["bucket"] = result["items"][-1]["id"]


def probe(base: str, token: str, calls, ids: dict) -> None:
    for method, path, needs, body in calls:
        url = "/api/v2" + path.format(**ids)
        result = request(base, method, url, token=token, body=fill(body, ids))
        remember(method, path, result, ids)
        print(f"ok {method} {path} ({needs})")


def share(base: str, session: str, project: int, username: str) -> None:
    body = {"username": username, "permission": 1}
    request(base, "POST", f"/api/v2/projects/{project}/users", token=session, body=body)


def new_project(base: str, session: str, title: str, member: str) -> int:
    """Create a project with the session and let member write in it."""
    created = request(base, "POST", "/api/v2/projects", token=session, body={"title": title})
    share(base, session, created["id"], member)
    return created["id"]


def refused(base: str, token: str, calls, ids: dict) -> list[str]:
    """Return the calls that answer 401. The permission check comes before the lookup."""
    found = []
    for method, path, _needs, body in calls:
        url = "/api/v2" + path.format(**ids)
        if call(base, method, url, token=token, body=fill(body, ids))[0] == 401:
            found.append(f"{method} {path}")
    return found


def check_table(base: str, session: str, calls, ids: dict, owner_id: int | None = None) -> None:
    """Remove one permission at a time: exactly the calls that name it must be refused."""
    wanted = permissions(calls)
    wrong = {}
    for removed in [None, *(f"{group}.{name}" for group in wanted for name in wanted[group])]:
        kept = {g: [n for n in names if f"{g}.{n}" != removed] for g, names in wanted.items()}
        kept = {group: names for group, names in kept.items() if names}
        got = refused(base, create_token(base, session, kept, owner_id), calls, ids)
        expected = [f"{m} {p}" for m, p, needs, _ in calls if removed in needs.split()]
        if got != expected:
            wrong[removed or "nothing removed"] = got
    if wrong:
        fail(f"refused calls differ from the table: {json.dumps(wrong)}")


def check_refusals(base: str, session: str) -> list[str]:
    """A 401 does not say why. /token/test succeeds only when the token itself is good."""
    wanted = {"labels": ["read_all"]}
    expired = create_token(base, session, wanted, seconds=2)
    time.sleep(3)
    cases = [
        ("permission missing", create_token(base, session, wanted), 200),
        ("unknown token", "tk_" + "0" * 40, 401),
        ("expired token", expired, 401),
    ]
    lines, answers = [], set()
    for label, token, test_status in cases:
        status, answer = call(base, "GET", "/api/v2/projects", token=token)
        tested = call(base, "GET", "/api/v2/token/test", token=token)[0]
        if (status, tested) != (401, test_status):
            fail(f"{label}: call {status}, token/test {tested}")
        answers.add(json.dumps(answer, sort_keys=True))
        lines.append(f"{label}: 401, token/test {tested}, body {json.dumps(answer)}")
    if len(answers) != 1:
        fail(f"the 401 answers differ: {sorted(answers)}")
    return lines


def check_bot(base: str, session: str, bot_id: int, owner: str) -> None:
    """Check what the documentation says about a bot account."""
    wanted = {"other": ["user"], "projects": ["create", "read_all", "read_one"]}
    bot = create_token(base, session, wanted, bot_id)
    person = create_token(base, session, wanted)
    account = request(base, "GET", "/api/v2/user", token=person)
    if account.get("bot_owner_id"):
        fail("GET /user names a bot owner for a regular account")
    if request(base, "GET", "/api/v2/user", token=bot).get("bot_owner_id") != account["id"]:
        fail("GET /user does not name the owner of a bot")
    projects = request(base, "GET", "/api/v2/projects", token=bot)["items"] or []
    if "Inbox" in [project["title"] for project in projects]:
        fail("the bot sees an Inbox")
    made = request(base, "POST", "/api/v2/projects", token=bot, body={"title": "Bot made"})
    made = request(base, "GET", f"/api/v2/projects/{made['id']}", token=bot)
    if made["owner"]["username"] != owner:
        fail(f"a project that a bot creates belongs to {made['owner']['username']}")


def create_bot(base: str, session: str, username: str) -> int:
    body = {"username": username}
    return request(base, "POST", "/api/v2/user/bots", token=session, body=body)["id"]


def check_calls(base: str) -> None:
    """Check the listed permissions with tokens of a personal account and of its bot."""
    owner, second, bot = "probe-owner", "probe-alex", "bot-probe"
    session = open_session(base, owner, second)
    bot_id = create_bot(base, session, bot)
    for owner_id in (None, bot_id):
        project = new_project(base, session, "Demo", second)
        if owner_id:
            share(base, session, project, bot)
        ids = {"project": project, "second": second}
        probe(base, create_token(base, session, permissions(CALLS), owner_id), CALLS, ids)
        check_table(base, session, CALLS, ids, owner_id)
    for setup, owner_id in ((SETUP_CALLS, None), ([], bot_id)):
        calls, ids = ADMIN_CALLS + setup, {"second": second}
        token = create_token(base, session, permissions(calls), owner_id)
        probe(base, token, ADMIN_CALLS, ids)
        if setup:  # The driver makes no link share, so the login session makes the one to remove.
            path = f"/api/v2/projects/{ids['project']}/shares"
            ids["share"] = request(base, "POST", path, token=session, body={"permission": 0})["id"]
            probe(base, token, setup, ids)
        check_table(base, session, calls, ids, owner_id)
    check_bot(base, session, bot_id, owner)
    lines = check_refusals(base, session)
    if os.environ.get("GITHUB_ACTIONS") == "true":
        print("::notice title=401 answers::" + "%0A".join(lines))
    print("\n".join(lines))


def seed(base: str) -> dict[str, str]:
    """Create the accounts for the tests and return the variables that describe them."""
    session = open_session(base, OWNER, SECOND)
    everything = permissions(CALLS + ADMIN_CALLS + SETUP_CALLS)
    check_offered(base, session, everything)
    bot_id = create_bot(base, session, BOT)
    return {
        "VIKUNJA_URL": base,
        "VIKUNJA_TOKEN": create_token(base, session, permissions(CALLS)),
        "VIKUNJA_SETUP_TOKEN": create_token(base, session, everything),
        "VIKUNJA_USERNAME": OWNER,
        "VIKUNJA_SECOND_USERNAME": SECOND,
        "VIKUNJA_BOT_USERNAME": BOT,
        "VIKUNJA_BOT_TOKEN": create_token(base, session, permissions(CALLS), bot_id),
        "VIKUNJA_BOT_ADMIN_TOKEN": create_token(
            base, session, permissions(CALLS + ADMIN_CALLS), bot_id
        ),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--url", default="http://127.0.0.1:3456", help="instance on this machine")
    parser.add_argument("--env-file", help="append the variables to this file")
    parser.add_argument("--probe", action="store_true", help="make every call with the token")
    args = parser.parse_args()

    check_documented()
    base = args.url.rstrip("/")
    if urllib.parse.urlsplit(base).hostname not in {"127.0.0.1", "::1", "localhost"}:
        raise SystemExit("refusing to seed an instance that is not on this machine")

    wait_until_up(base, 60)
    variables = seed(base)
    if args.probe:
        check_calls(base)
    if args.env_file:
        with open(args.env_file, "a", encoding="utf-8") as env_file:
            env_file.writelines(f"{name}={value}\n" for name, value in variables.items())
    print("seeded")
    return 0


if __name__ == "__main__":
    sys.exit(main())
