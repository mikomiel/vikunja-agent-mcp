#!/usr/bin/env python3
"""Seed a throwaway Vikunja and create a scoped API token for it.

Run it only against an instance you are going to delete: it registers users with random
passwords. It needs Python 3.12 and nothing outside the standard library, so a server written
in any language can be tested with its output:

    VIKUNJA_URL, VIKUNJA_TOKEN, VIKUNJA_SETUP_TOKEN, VIKUNJA_USERNAME, VIKUNJA_SECOND_USERNAME

CALLS lists the REST calls the server makes and the token permission each one needs;
ADMIN_CALLS lists those of the opt-in tools. VIKUNJA_TOKEN, for the server under test, gets the
permissions of CALLS only. VIKUNJA_SETUP_TOKEN, for a test driver, can also create, share and
delete projects. Neither account holds a project besides its Inbox. --probe proves with tokens
of two other accounts that both sets of permissions are enough.
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import secrets
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

OWNER = "contract-owner"
SECOND = "alex"

# (method, path, permission group, permission, body), in an order in which each call can run.
# {name} in a path, or "{name}" as a body value, is an id saved by the setup or an earlier call.
CALLS = [
    ("GET", "/projects", "projects", "read_all", None),
    ("GET", "/projects/{project}", "projects", "read_one", None),
    ("GET", "/projects/{project}/users/search?q={second}", "projects", "users_search", None),
    ("GET", "/projects/{project}/views", "projects_views", "read_all", None),
    ("GET", "/labels", "labels", "read_all", None),
    ("POST", "/labels", "labels", "create", {"title": "demo"}),
    ("GET", "/projects/{project}/tasks", "tasks", "read_all", None),
    ("POST", "/projects/{project}/tasks", "tasks", "create", {"title": "First"}),
    ("POST", "/projects/{project}/tasks", "tasks", "create", {"title": "Second"}),
    ("GET", "/tasks/{task}", "tasks", "read_one", None),
    ("PUT", "/tasks/{task}", "tasks", "update", {"title": "First", "done": True}),
    ("PATCH", "/tasks/{task}", "tasks", "update", {"done": False}),
    ("GET", "/projects/{project}/views/{view}/buckets/tasks",
     "projects", "views_buckets_tasks", None),
    ("PUT", "/projects/{project}/views/{view}/buckets/{bucket}/tasks",
     "projects", "views_buckets_tasks_update", {"task_id": "{task}"}),
    ("GET", "/tasks/{task}/comments", "tasks_comments", "read_all", None),
    ("POST", "/tasks/{task}/comments", "tasks_comments", "create", {"comment": "Note"}),
    ("POST", "/tasks/{task}/labels", "tasks_labels", "create", {"label_id": "{label}"}),
    ("DELETE", "/tasks/{task}/labels/{label}", "tasks_labels", "delete", None),
    ("POST", "/tasks/{task}/assignees", "tasks_assignees", "create", {"user_id": "{user}"}),
    ("DELETE", "/tasks/{task}/assignees/{user}", "tasks_assignees", "delete", None),
    ("PUT", "/tasks/{task}/assignees/bulk", "tasks_assignees", "update_bulk",
     {"assignees": [{"id": "{user}"}]}),
    ("POST", "/tasks/{task}/relations", "tasks_relations", "create",
     {"other_task_id": "{other}", "relation_kind": "related"}),
    ("DELETE", "/tasks/{task}/relations/related/{other}", "tasks_relations", "delete", None),
    ("DELETE", "/tasks/{other}", "tasks", "delete", None),
    ("DELETE", "/labels/{label}", "labels", "delete", None),
]

ADMIN_CALLS = [
    ("POST", "/projects", "projects", "create", {"title": "Demo admin"}),
    ("GET", "/teams", "teams", "read_all", None),
    ("POST", "/teams", "teams", "create", {"name": "Demo team"}),
    ("POST", "/teams/{team}/members", "teams_members", "create", {"username": "{second}"}),
    ("DELETE", "/teams/{team}/members/{second}", "teams_members", "delete", None),
    ("POST", "/projects/{project}/teams", "projects_teams", "create",
     {"team_id": "{team}", "permission": 1}),
    ("POST", "/projects/{project}/users", "projects_users", "create",
     {"username": "{second}", "permission": 1}),
]

# What a test driver needs on top, to remove the projects it made.
SETUP_CALLS = [("DELETE", "/projects/{project}", "projects", "delete", None)]

# No proxy: the instance is on this machine, and the requests carry credentials.
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def permissions(calls) -> dict[str, list[str]]:
    """Return the token permissions that the calls need, in the shape Vikunja takes."""
    wanted: dict[str, set[str]] = {}
    for _method, _path, group, permission, _body in calls:
        wanted.setdefault(group, set()).add(permission)
    return {group: sorted(names) for group, names in sorted(wanted.items())}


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


def create_token(base: str, session: str, wanted: dict, owner_id: int | None = None) -> str:
    """Create a token that lives for a day, for the session's user or for a bot they own."""
    expires = datetime.datetime.now(datetime.UTC) + datetime.timedelta(days=1)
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
    for method, path, group, permission, body in calls:
        url = "/api/v2" + path.format(**ids)
        result = request(base, method, url, token=token, body=fill(body, ids))
        remember(method, path, result, ids)
        print(f"ok {method} {path} ({group}.{permission})")


def new_project(base: str, session: str, title: str, member: str) -> int:
    """Create a project with the session and let member write in it."""
    created = request(base, "POST", "/api/v2/projects", token=session, body={"title": title})
    share = {"username": member, "permission": 1}
    request(base, "POST", f"/api/v2/projects/{created['id']}/users", token=session, body=share)
    return created["id"]


def check_calls(base: str) -> None:
    """Make every listed call with tokens that hold the listed permissions and no more."""
    second = "probe-alex"
    session = open_session(base, "probe-owner", second)
    ids = {"project": new_project(base, session, "Demo", second), "second": second}
    probe(base, create_token(base, session, permissions(CALLS)), CALLS, ids)
    everything = permissions(CALLS + ADMIN_CALLS + SETUP_CALLS)
    token = create_token(base, session, everything)
    probe(base, token, ADMIN_CALLS + SETUP_CALLS, {"second": second})


def seed(base: str) -> dict[str, str]:
    """Register the two accounts for the tests and return the variables that describe them."""
    session = open_session(base, OWNER, SECOND)
    everything = permissions(CALLS + ADMIN_CALLS + SETUP_CALLS)
    check_offered(base, session, everything)
    return {
        "VIKUNJA_URL": base,
        "VIKUNJA_TOKEN": create_token(base, session, permissions(CALLS)),
        "VIKUNJA_SETUP_TOKEN": create_token(base, session, everything),
        "VIKUNJA_USERNAME": OWNER,
        "VIKUNJA_SECOND_USERNAME": SECOND,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--url", default="http://127.0.0.1:3456", help="instance on this machine")
    parser.add_argument("--env-file", help="append the variables to this file")
    parser.add_argument("--probe", action="store_true", help="make every call with the token")
    parser.add_argument("--print-permissions", action="store_true", help="print them and exit")
    args = parser.parse_args()

    if args.print_permissions:
        both = {"workflow": permissions(CALLS), "admin": permissions(ADMIN_CALLS)}
        print(json.dumps(both, indent=2))
        return 0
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
