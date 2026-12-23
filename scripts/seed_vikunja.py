#!/usr/bin/env python3
"""Seed a throwaway Vikunja and create a scoped API token for it.

Run it only against an instance you are going to delete: it registers two users with random
passwords. It needs Python 3.12 and nothing outside the standard library, so a server written
in any language can be tested with its output:

    VIKUNJA_URL, VIKUNJA_TOKEN, VIKUNJA_USERNAME, VIKUNJA_SECOND_USERNAME

CALLS lists every REST call the server makes and the token permission each one needs. The token
gets exactly those permissions, and --probe proves with the token that they are enough.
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
# {name} in a path, or "{name}" as a body value, is an id saved by an earlier step.
CALLS = [
    ("GET", "/projects", "projects", "read_all", None),
    ("POST", "/projects", "projects", "create", {"title": "Demo"}),
    ("GET", "/projects/{project}", "projects", "read_one", None),
    ("GET", "/teams", "teams", "read_all", None),
    ("POST", "/teams", "teams", "create", {"name": "Demo team"}),
    ("POST", "/teams/{team}/members", "teams_members", "create", {"username": SECOND}),
    ("DELETE", f"/teams/{{team}}/members/{SECOND}", "teams_members", "delete", None),
    ("POST", "/projects/{project}/teams", "projects_teams", "create",
     {"team_id": "{team}", "permission": 1}),
    ("POST", "/projects/{project}/users", "projects_users", "create",
     {"username": SECOND, "permission": 1}),
    ("GET", f"/projects/{{project}}/users/search?q={SECOND}", "projects", "users_search", None),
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

# No proxy: the instance is on this machine, and the requests carry credentials.
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def permissions() -> dict[str, list[str]]:
    """Return the token permissions that CALLS needs, in the shape Vikunja takes."""
    wanted: dict[str, set[str]] = {}
    for _method, _path, group, permission, _body in CALLS:
        wanted.setdefault(group, set()).add(permission)
    return {group: sorted(names) for group, names in sorted(wanted.items())}


def request(base: str, method: str, path: str, *, token: str | None = None, body=None):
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
            raw = response.read()
    except urllib.error.HTTPError as error:
        detail = error.read().decode(errors="replace")[:500]
        raise SystemExit(f"{method} {path} -> {error.code}: {detail}") from None
    return json.loads(raw) if raw else None


def wait_until_up(base: str, seconds: int) -> None:
    deadline = time.monotonic() + seconds
    while True:
        try:
            with OPENER.open(base + "/api/v1/info", timeout=5):
                return
        except OSError as error:
            if time.monotonic() > deadline:
                raise SystemExit(f"Vikunja did not answer within {seconds}s: {error}") from None
            time.sleep(1)


def register(base: str, username: str) -> str:
    password = secrets.token_urlsafe(24)
    body = {"username": username, "email": f"{username}@example.com", "password": password}
    request(base, "POST", "/api/v1/register", body=body)
    return password


def seed(base: str) -> str:
    """Register both users and return a scoped API token of the first one."""
    password = register(base, OWNER)
    register(base, SECOND)
    login = {"username": OWNER, "password": password}
    session = request(base, "POST", "/api/v1/login", body=login)["token"]
    expires = datetime.datetime.now(datetime.UTC) + datetime.timedelta(days=1)
    wanted = permissions()
    offered = request(base, "GET", "/api/v1/routes", token=session)
    unknown = [
        f"{group}.{name}"
        for group, names in wanted.items()
        for name in names
        if name not in offered.get(group, {})
    ]
    if unknown:
        listing = {group: sorted(names) for group, names in sorted(offered.items())}
        raise SystemExit(f"Vikunja does not offer {unknown}; it offers {json.dumps(listing)}")
    token = {
        "title": "contract",
        "permissions": wanted,
        "expires_at": expires.strftime("%Y-%m-%dT%H:%M:%SZ"),
    }
    return request(base, "POST", "/api/v2/tokens", token=session, body=token)["token"]


def fill(value, ids: dict[str, int]):
    """Replace a "{name}" body value with the saved id, keeping its type."""
    if isinstance(value, dict):
        return {key: fill(item, ids) for key, item in value.items()}
    if isinstance(value, list):
        return [fill(item, ids) for item in value]
    if isinstance(value, str) and value.startswith("{") and value.endswith("}"):
        return ids[value[1:-1]]
    return value


def remember(method: str, path: str, result, ids: dict[str, int]) -> None:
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
        ids["user"] = next(user["id"] for user in found if user["username"] == SECOND)
    elif path == "/projects/{project}/views":
        ids["view"] = next(v["id"] for v in result["items"] if v["view_kind"] == "kanban")
    elif path == "/projects/{project}/views/{view}/buckets/tasks":
        ids["bucket"] = result["items"][-1]["id"]


def probe(base: str, token: str) -> None:
    ids: dict[str, int] = {}
    for method, path, group, permission, body in CALLS:
        url = "/api/v2" + path.format(**ids)
        result = request(base, method, url, token=token, body=fill(body, ids))
        remember(method, path, result, ids)
        print(f"ok {method} {path} ({group}.{permission})")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--url", default="http://127.0.0.1:3456", help="instance on this machine")
    parser.add_argument("--env-file", help="append the variables to this file")
    parser.add_argument("--probe", action="store_true", help="make every call with the token")
    parser.add_argument("--print-permissions", action="store_true", help="print them and exit")
    args = parser.parse_args()

    if args.print_permissions:
        print(json.dumps(permissions(), indent=2))
        return 0
    base = args.url.rstrip("/")
    if urllib.parse.urlsplit(base).hostname not in {"127.0.0.1", "::1", "localhost"}:
        raise SystemExit("refusing to seed an instance that is not on this machine")

    wait_until_up(base, 60)
    token = seed(base)
    if os.environ.get("GITHUB_ACTIONS") == "true":
        print(f"::add-mask::{token}")
    if args.probe:
        probe(base, token)
    if args.env_file:
        with open(args.env_file, "a", encoding="utf-8") as env_file:
            env_file.write(
                f"VIKUNJA_URL={base}\nVIKUNJA_TOKEN={token}\n"
                f"VIKUNJA_USERNAME={OWNER}\nVIKUNJA_SECOND_USERNAME={SECOND}\n"
            )
    print("seeded")
    return 0


if __name__ == "__main__":
    sys.exit(main())
