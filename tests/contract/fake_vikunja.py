"""A small Vikunja for contract tests: the parts of API v2 that the tools use, over local HTTP.

    python3 fake_vikunja.py

It prints one line of JSON with its address and, per user, an API token that may do everything.
It serves until its standard input closes. It needs only the standard library, so a server in any
language can be tested against it. alex owns the bot account
bot-example. The shapes follow Vikunja 2.9.1. State is in memory.

A test controls it through these extra routes:

    DELETE /_fake/state      forget everything but the users
    POST   /_fake/faults     misbehave on later requests (see `Fault`); restarts the log
    GET    /_fake/requests   the API requests in the log
    POST   /_fake/clock      let the clock run ahead by `seconds` more
    POST   /_fake/tokens     make a token: `username`, and `permissions` as in permissions.json
"""

import datetime
import json
import re
import sys
import threading
import time
from dataclasses import dataclass
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any
from urllib.parse import parse_qs, urlsplit

PREFIX = "/api/v2"
VERSION = "v2.9.1"  # The Vikunja whose shapes these are.
USERS = ("alex", "sam", "kim")
BOT = "bot-example"  # It belongs to alex.
MAX_PER_PAGE = 50
NO_DATE = "0001-01-01T00:00:00Z"
INVERSE = {
    "subtask": "parenttask",
    "related": "related",
    "duplicateof": "duplicates",
    "blocking": "blocked",
    "precedes": "follows",
    "copiedfrom": "copiedto",
}
INVERSE |= {other: kind for kind, other in INVERSE.items()}
#: The fields of a task that a client may write, with the value of an absent one.
TASK_FIELDS: dict[str, Any] = {
    "title": "",
    "description": "",
    "done": False,
    "due_date": NO_DATE,
    "start_date": NO_DATE,
    "end_date": NO_DATE,
    "reminders": None,
    "repeat_after": 0,
    "repeat_mode": 0,
    "priority": 0,
    "percent_done": 0,
    "hex_color": "",
}


class Refusal(Exception):
    headers: dict[str, str] | None = None

    def __init__(self, status: int, detail: str, code: int = 0, where: str = "") -> None:
        super().__init__(detail)
        self.status = status
        self.body: dict[str, Any] = {"title": "Refused", "status": status, "detail": detail}
        if code:
            self.body["code"] = code
        if where:
            self.body["errors"] = [{"location": where, "message": detail}]


class Unauthorized(Refusal):
    """The answer to a bad token, and in the same words to one that lacks a permission."""

    def __init__(self) -> None:
        super().__init__(401, "")
        self.body = {
            "code": 11,
            "message": "missing, malformed, expired or otherwise invalid token provided",
        }


class Moved(Refusal):
    def __init__(self, location: str) -> None:
        super().__init__(307, "")
        self.headers = {"Location": location}


@dataclass
class Fault:
    """What to do to the requests that match `method` and `path` (a regular expression).

    It leaves the first `skip` matches alone and then applies to `times` of them. In order:
    `meanwhile` makes another request first, as another client would; `delay` waits; `status`
    with `body` and `headers` answers instead of handling the request; `merge` and `remove`
    change the reply; `drop` hangs up without a reply, after the request took effect;
    `unstable_ties` treats all comments as having equal timestamps and reshuffles them across
    pages and page sizes.
    """

    method: str
    path: str
    times: int = 1
    skip: int = 0
    meanwhile: dict[str, Any] | None = None
    delay: float = 0
    status: int = 0
    body: Any = None
    headers: dict[str, str] | None = None
    merge: dict[str, Any] | None = None
    remove: list[str] | None = None
    drop: bool = False
    unstable_ties: bool = False


ROUTES: list[tuple[str, re.Pattern[str], str, str]] = []
#: The permission that a value of `expand` needs on top of the one of the route.
EXPAND = {"comments": "tasks_comments.read_all", "comment_count": "tasks_comments.read_all"}


def route(method: str, path: str, permission: str) -> Any:
    """Register a handler. An API token needs `permission`; with an empty one any token will do."""
    pattern = re.compile(re.sub(r"\{(\w+)\}", r"(?P<\1>[^/]+)", path))

    def register(function: Any) -> Any:
        ROUTES.append((method, pattern, permission, function.__name__))
        return function

    return register


@dataclass
class Token:
    user: dict[str, Any]
    #: Names such as `tasks.read_all`, or None for a token that may do everything.
    permissions: set[str] | None = None

    def allows(self, needed: set[str]) -> bool:
        return self.permissions is None or needed <= self.permissions


class Vikunja:
    def __init__(self) -> None:
        self.lock = threading.RLock()
        self.users = [{"id": n, "username": u, "name": u.title()} for n, u in enumerate(USERS, 1)]
        owner = self.users[0]
        self.users.append(
            {"id": len(USERS) + 1, "username": BOT, "name": "Bot", "bot_owner_id": owner["id"]}
        )
        self.tokens = {f"tk_{one['username']}": Token(one) for one in self.users}
        self.last_id = 100
        self.reset()

    def reset(self) -> None:
        self.projects: dict[int, dict[str, Any]] = {}
        self.trash: dict[int, dict[str, Any]] = {}
        self.views: dict[int, dict[str, Any]] = {}
        self.buckets: dict[int, dict[str, Any]] = {}
        self.tasks: dict[int, dict[str, Any]] = {}
        self.labels: dict[int, dict[str, Any]] = {}
        self.teams: dict[int, dict[str, Any]] = {}
        self.comments: dict[int, dict[str, Any]] = {}
        self.relations: list[tuple[int, str, int]] = []
        self.in_bucket: dict[tuple[int, int], int] = {}
        #: The project and index that a task had before it moved to another project.
        self.moved: dict[tuple[int, int], int] = {}
        self.faults: list[Fault] = []
        self.active_fault: Fault | None = None
        #: How many seconds the clock is ahead of the one of this host.
        self.ahead = 0
        self.requests: list[dict[str, Any]] = []
        for user in self.users:
            if "bot_owner_id" not in user:
                self.add_project(user, {"title": "Inbox"})

    # Helpers

    def add_token(self, username: str, permissions: dict[str, list[str]]) -> str:
        """A token with these permissions only, in the shape that Vikunja takes."""
        user = next(one for one in self.users if one["username"] == username)
        name = f"tk_{username}_{self.new_id()}"
        allowed = {f"{group}.{one}" for group, names in permissions.items() for one in names}
        self.tokens[name] = Token(user, allowed)
        return name

    def new_id(self) -> int:
        self.last_id += 1
        return self.last_id

    def now(self) -> str:
        """The time in seconds, so two changes can have the same one."""
        ahead = datetime.timedelta(seconds=self.ahead)
        return stamp(datetime.datetime.now(datetime.UTC) + ahead)

    def permission(self, user: dict[str, Any], project_id: int) -> int:
        """-1 for no access, 0 to read, 1 to write, 2 to administrate."""
        project = self.projects.get(project_id)
        return -1 if project is None else self.access(user, project)

    def access(self, user: dict[str, Any], project: dict[str, Any]) -> int:
        if project["owner"]["id"] == user["id"]:
            return 2
        shares = [project["users"].get(user["id"], -1)]
        for team_id, permission in project["teams"].items():
            if user["id"] in self.teams[team_id]["members"]:
                shares.append(permission)
        return max(shares)

    def project(self, user: dict[str, Any], project_id: Any, need: int = 0) -> dict[str, Any]:
        number = whole(project_id, "path.project")
        if number not in self.projects:
            raise Refusal(404, "This project does not exist.", 3001)
        if self.permission(user, number) < need:
            raise Refusal(403, "You're not allowed to do this.", 1)
        self.check_open(number, need)
        return self.projects[number]

    def check_open(self, project_id: int, need: int) -> None:
        """Nothing in an archived project can change. Only its administrators can change itself."""
        if need == 1 and self.projects[project_id]["is_archived"]:
            raise Refusal(412, "This project is archived.", 3008)

    def task(self, user: dict[str, Any], task_id: Any, need: int = 0) -> dict[str, Any]:
        task = self.tasks.get(whole(task_id, "path.task"))
        if task is None:
            raise Refusal(404, "This task does not exist", 4002)
        if self.permission(user, task["project_id"]) < need:
            raise Refusal(403, "You're not allowed to do this.", 1)
        self.check_open(task["project_id"], need)
        return task

    def kanban(self, user: dict[str, Any], project: Any, view: Any, need: int = 0) -> int:
        view_id = whole(view, "path.view")
        self.project(user, project, need)
        if self.views.get(view_id, {}).get("project_id") != int(project):
            raise Refusal(404, "This project view does not exist.", 13001)
        return view_id

    def add_project(self, user: dict[str, Any], body: dict[str, Any]) -> dict[str, Any]:
        """Add a project. What a bot adds belongs to its owner, and the bot administrates it."""
        owner = next((one for one in self.users if one["id"] == user.get("bot_owner_id")), user)
        project = {
            "id": self.new_id(),
            "title": body["title"],
            "description": body.get("description", ""),
            "identifier": body.get("identifier", ""),
            "parent_project_id": body.get("parent_project_id") or 0,
            "is_archived": bool(body.get("is_archived")),
            "owner": owner,
            "users": {} if owner is user else {user["id"]: 2},
            "teams": {},
            "links": [],
            "created": self.now(),
        }
        self.projects[project["id"]] = project
        for number, (title, kind) in enumerate(
            [("List", "list"), ("Gantt", "gantt"), ("Table", "table"), ("Kanban", "kanban")], 1
        ):
            view = {
                "id": self.new_id(),
                "title": title,
                "project_id": project["id"],
                "view_kind": kind,
                "position": number * 100,
                "bucket_configuration_mode": "manual" if kind == "kanban" else "none",
                "default_bucket_id": 0,
                "done_bucket_id": 0,
            }
            self.views[view["id"]] = view
            if kind == "kanban":
                ids = [self.add_bucket(view["id"], one) for one in ("To-Do", "Doing", "Done")]
                view["default_bucket_id"], _, view["done_bucket_id"] = ids
        return project

    def add_bucket(self, view_id: int, title: str) -> int:
        bucket_id = self.new_id()
        self.buckets[bucket_id] = {
            "id": bucket_id,
            "title": title,
            "project_view_id": view_id,
            "limit": 0,
            "position": bucket_id * 100,
        }
        return bucket_id

    def boards(self, project_id: int) -> list[dict[str, Any]]:
        return [
            view
            for view in self.views.values()
            if view["project_id"] == project_id and view["view_kind"] == "kanban"
        ]

    def set_done(self, task: dict[str, Any], done: bool) -> None:
        """Change the state, and move the task into or out of the done bucket of each board."""
        if task["done"] == done:
            return
        if done and repeats(task):
            task["done_at"] = self.now()
            self.start_over(task)
            return
        task["done"] = done
        task["done_at"] = self.now() if done else NO_DATE
        for view in self.boards(task["project_id"]):
            key = (task["id"], view["id"])
            if done or self.in_bucket[key] == view["done_bucket_id"]:
                self.in_bucket[key] = view["done_bucket_id" if done else "default_bucket_id"]

    def start_over(self, task: dict[str, Any]) -> None:
        """What Vikunja 2.9.1 does instead of closing a task that repeats: each date moves on by the
        interval until it is after now, and the task goes to the default bucket of each board."""
        step = datetime.timedelta(seconds=task["repeat_after"])
        now = datetime.datetime.now(datetime.UTC)

        def later(text: str) -> str:
            if text == NO_DATE:
                return text
            at = datetime.datetime.fromisoformat(text) + step
            return stamp(at + step * max(0, (now - at) // step + 1))

        for name in ("due_date", "start_date"):
            task[name] = later(task[name])
        if task["reminders"]:
            task["reminders"] = [
                one | {"reminder": later(one["reminder"])} for one in task["reminders"]
            ]
        for view in self.boards(task["project_id"]):
            self.in_bucket[task["id"], view["id"]] = view["default_bucket_id"]

    def place(self, task: dict[str, Any]) -> None:
        """Put a new or moved task on the boards of its project."""
        self.in_bucket = {key: at for key, at in self.in_bucket.items() if key[0] != task["id"]}
        number = task["project_id"]
        used = [one["index"] for one in self.tasks.values() if one["project_id"] == number]
        used += [index for project_id, index in self.moved if project_id == number]
        task["index"] = 1 + max(used, default=0)
        for view in self.boards(task["project_id"]):
            if view["bucket_configuration_mode"] == "filter":  # It stores no bucket then.
                continue
            bucket = view["done_bucket_id" if task["done"] else "default_bucket_id"]
            self.in_bucket[task["id"], view["id"]] = bucket

    def put(self, task: dict[str, Any], bucket_id: int) -> None:
        """Move a task to a bucket of its project. The done bucket marks it done."""
        view = self.views.get(self.buckets.get(bucket_id, {}).get("project_view_id", 0), {})
        if view.get("project_id") != task["project_id"]:
            raise Refusal(404, "This bucket does not exist.", 10001)
        key = (task["id"], view["id"])
        if bucket_id == view["done_bucket_id"]:
            if not task["done"] and repeats(task):
                self.start_over(task)  # Unlike a write of done, this leaves done_at.
                return
            self.set_done(task, True)
        elif self.in_bucket.get(key) == view["done_bucket_id"]:
            self.set_done(task, False)
        self.in_bucket[key] = bucket_id

    # What a client sees

    def show_project(self, user: dict[str, Any], project: dict[str, Any]) -> dict[str, Any]:
        apart = ("users", "teams", "links")
        shown = {key: value for key, value in project.items() if key not in apart}
        shown["views"] = [v for v in self.views.values() if v["project_id"] == project["id"]]
        shown["max_permission"] = self.permission(user, project["id"])
        shown["updated"] = project["created"]
        return shown

    def show_task(
        self,
        user: dict[str, Any],
        task: dict[str, Any],
        query: dict[str, list[str]],
        deep: bool = True,
    ) -> dict[str, Any]:
        shown = {key: value for key, value in task.items() if key not in ("labels", "assignees")}
        if not deep:  # A task inside `related_tasks` has no identifier and no relations.
            return {**shown, "identifier": "", "related_tasks": None, "labels": None}
        prefix = self.projects[task["project_id"]]["identifier"]
        shown["identifier"] = f"{prefix}-{task['index']}" if prefix else f"#{task['index']}"
        shown["labels"] = [self.labels[one] for one in task["labels"]] or None
        shown["assignees"] = [one for one in self.users if one["id"] in task["assignees"]] or None
        shown["bucket_id"] = 0
        related: dict[str, list[Any]] = {}
        for left, kind, right in self.relations:
            other = self.tasks.get(right)
            if left == task["id"] and other and self.permission(user, other["project_id"]) >= 0:
                related.setdefault(kind, []).append(self.show_task(user, other, query, False))
        shown["related_tasks"] = related
        if "buckets" in query.get("expand", []):
            shown["buckets"] = [
                self.show_bucket(bucket)
                for (task_id, _), bucket in self.in_bucket.items()
                if task_id == task["id"]
            ]
        if "comments" in query.get("expand", []):  # The oldest 50 only, never the newest.
            if rows := self.comments_of(task["id"])[:MAX_PER_PAGE]:
                shown["comments"] = rows
        if "comment_count" in query.get("expand", []):
            shown["comment_count"] = len(self.comments_of(task["id"]))
        return shown

    def comments_of(self, task_id: int) -> list[dict[str, Any]]:
        """Oldest first, by the time in seconds."""
        rows = [dict(one) for one in self.comments.values() if one["task_id"] == task_id]
        rows.sort(key=lambda one: one["id"], reverse=True)
        rows.sort(key=lambda one: one["created"])  # Vikunja promises no order within a second.
        for row in rows:
            del row["task_id"]
        return rows

    def show_bucket(self, bucket_id: int) -> dict[str, Any]:
        count = sum(at == bucket_id for at in self.in_bucket.values())
        return {**self.buckets[bucket_id], "count": count}

    # Accounts

    @route("GET", "/user", "other.user")
    def read_user(self, user: Any, query: Any, body: Any) -> Any:
        private = {"settings": {"timezone": "UTC"}, "is_admin": False, "auth_provider": "local"}
        if "bot_owner_id" not in user:
            private["email"] = f"{user['username']}@example.com"
        return {**user, **private}

    # Projects

    @route("GET", "/projects", "projects.read_all")
    def list_projects(self, user: Any, query: Any, body: Any) -> Any:
        archived = query.get("is_archived") == ["true"]
        wanted = query.get("q", [""])[0].casefold()
        rows = [
            one
            for one in self.projects.values()
            if self.permission(user, one["id"]) >= 0
            and (archived or not one["is_archived"])
            and wanted in one["title"].casefold()
        ]
        reply = page_of(rows, query)
        reply["items"] = [self.show_project(user, one) for one in reply["items"]]
        # Pseudo projects come with every page and no count includes them.
        reply["items"].append({"id": -1, "title": "Favorites", "identifier": "", "owner": None})
        return reply

    @route("POST", "/projects", "projects.create")
    def create_project(self, user: Any, query: Any, body: Any) -> Any:
        need_text(body, "title", 250)
        project = self.add_project(user, body)
        # A project that the user or the owner can read blocks its identifier, in the trash too.
        for one in [*self.projects.values(), *self.trash.values()]:
            same = one["identifier"].upper() == project["identifier"].upper() != ""
            seen = max(self.access(user, one), self.access(project["owner"], one)) >= 0
            if same and seen and one is not project:
                del self.projects[project["id"]]
                raise Refusal(400, "A project with this identifier already exists", 3007)
        return self.show_project(user, project)

    @route("GET", "/projects/deleted", "projects.deleted")
    def list_trash(self, user: Any, query: Any, body: Any) -> Any:
        """The trashed projects that the user administrates, each without those below it."""
        rows = [
            {"id": key, "title": one["title"]}
            for key, one in self.trash.items()
            if self.access(user, one) == 2 and one["parent_project_id"] not in self.trash
        ]
        return page_of(rows, query)

    @route("GET", "/projects/{project}", "projects.read_one")
    def read_project(self, user: Any, query: Any, body: Any, project: str) -> Any:
        return self.show_project(user, self.project(user, project))

    @route("DELETE", "/projects/{project}", "projects.delete")
    def delete_project(self, user: Any, query: Any, body: Any, project: str) -> Any:
        """Move the project and those below it to the trash, where they keep their identifiers."""
        number = self.project(user, project, 2)["id"]
        below = [key for key, one in self.projects.items() if one["parent_project_id"] == number]
        for child in below:
            self.delete_project(user, query, body, str(child))
        self.trash[number] = self.projects.pop(number)
        for task in [one for one in self.tasks.values() if one["project_id"] == number]:
            self.drop_task(task["id"])

    @route("DELETE", "/projects/{project}/permanent", "projects.permanent")
    def purge_project(self, user: Any, query: Any, body: Any, project: str) -> Any:
        number = whole(project, "path.project")
        if self.trash.get(number, {}).get("owner") != user:
            raise Refusal(404, "This project does not exist.", 3001)
        for key, one in list(self.trash.items()):
            if one["parent_project_id"] == number:
                self.purge_project(user, query, body, str(key))
        del self.trash[number]

    @route("GET", "/projects/{project}/users", "projects_users.read_all")
    def list_shares(self, user: Any, query: Any, body: Any, project: str) -> Any:
        shares = self.project(user, project)["users"]
        rows = [{**u, "permission": shares[u["id"]]} for u in self.users if u["id"] in shares]
        return page_of(rows, query)

    @route("POST", "/projects/{project}/users", "projects_users.create")
    def share_with_user(self, user: Any, query: Any, body: Any, project: str) -> Any:
        other = next((one for one in self.users if one["username"] == body.get("username")), None)
        if other is None:
            raise Refusal(404, "The user does not exist.", 1005)
        self.project(user, project, 2)["users"][other["id"]] = body.get("permission", 0)
        return {"id": self.new_id(), **body}

    @route("DELETE", "/projects/{project}/users/{username}", "projects_users.delete")
    def unshare(self, user: Any, query: Any, body: Any, project: str, username: str) -> Any:
        shares = self.project(user, project, 2)["users"]
        other = next((one for one in self.users if one["username"] == username), {"id": 0})
        if shares.pop(other["id"], None) is None:
            raise Refusal(404, "This user does not have access to the project.", 7003)

    @route("GET", "/projects/{project}/users/search", "projects.users_search")
    def search_users(self, user: Any, query: Any, body: Any, project: str) -> Any:
        number = self.project(user, project)["id"]
        wanted = query.get("q", [""])[0].casefold()
        rows = [
            one
            for one in self.users
            if self.permission(one, number) >= 0
            and not one.get("bot_owner_id")
            and (wanted in one["username"].casefold() or wanted in one["name"].casefold())
        ]
        pages = 1 if rows else 0
        return {
            "items": rows,
            "page": 1,
            "per_page": len(rows),
            "total": len(rows),
            "total_pages": pages,
        }

    @route("GET", "/projects/{project}/teams", "projects_teams.read_all")
    def list_team_shares(self, user: Any, query: Any, body: Any, project: str) -> Any:
        shares = self.project(user, project)["teams"]
        rows = [{**self.show_team(one), "permission": at} for one, at in shares.items()]
        return page_of(rows, query)

    @route("POST", "/projects/{project}/teams", "projects_teams.create")
    def share_with_team(self, user: Any, query: Any, body: Any, project: str) -> Any:
        if body.get("team_id") not in self.teams:
            raise Refusal(404, "This team does not exist.", 6002)
        self.project(user, project, 2)["teams"][body["team_id"]] = body.get("permission", 0)
        return {"id": self.new_id(), **body}

    @route("DELETE", "/projects/{project}/teams/{team}", "projects_teams.delete")
    def unshare_with_team(self, user: Any, query: Any, body: Any, project: str, team: str) -> Any:
        if self.project(user, project, 2)["teams"].pop(whole(team, "path.team"), None) is None:
            raise Refusal(404, "This team does not have access to the project.", 6007)

    @route("GET", "/projects/{project}/shares", "projects_shares.read_all")
    def list_links(self, user: Any, query: Any, body: Any, project: str) -> Any:
        return page_of(self.project(user, project, 2)["links"], query)

    @route("POST", "/projects/{project}/shares", "projects_shares.create")
    def share_with_link(self, user: Any, query: Any, body: Any, project: str) -> Any:
        link = {"id": self.new_id(), "permission": body.get("permission", 0)}
        self.project(user, project, 2)["links"].append(link)
        return link

    @route("DELETE", "/projects/{project}/shares/{share}", "projects_shares.delete")
    def delete_link(self, user: Any, query: Any, body: Any, project: str, share: str) -> Any:
        row = self.project(user, project, 2)
        row["links"] = [one for one in row["links"] if one["id"] != whole(share, "path.share")]

    # Teams

    def show_team(self, team_id: int) -> dict[str, Any]:
        team = self.teams[team_id]
        members = [one for one in self.users if one["id"] in team["members"]]
        return {"id": team_id, "name": team["name"], "members": members}

    @route("GET", "/teams", "teams.read_all")
    def list_teams(self, user: Any, query: Any, body: Any) -> Any:
        mine = [key for key, one in self.teams.items() if user["id"] in one["members"]]
        return page_of([self.show_team(one) for one in mine], query)

    @route("POST", "/teams", "teams.create")
    def create_team(self, user: Any, query: Any, body: Any) -> Any:
        need_text(body, "name", 250)
        team_id = self.new_id()
        self.teams[team_id] = {"name": body["name"], "members": {user["id"]}}
        return self.show_team(team_id)

    @route("POST", "/teams/{team}/members", "teams_members.create")
    def add_member(self, user: Any, query: Any, body: Any, team: str) -> Any:
        other = next((one for one in self.users if one["username"] == body.get("username")), None)
        if other is None or int(team) not in self.teams:
            raise Refusal(404, "The user does not exist.", 1005)
        self.teams[int(team)]["members"].add(other["id"])
        return body

    @route("DELETE", "/teams/{team}/members/{username}", "teams_members.delete")
    def remove_member(self, user: Any, query: Any, body: Any, team: str, username: str) -> Any:
        other = next((one for one in self.users if one["username"] == username), None)
        if other is None:
            raise Refusal(404, "The user does not exist.", 1005)
        if int(team) not in self.teams or other["id"] not in self.teams[int(team)]["members"]:
            raise Refusal(404, "The user is not a member of the team.", 6005)
        self.teams[int(team)]["members"].remove(other["id"])

    # Boards

    @route("GET", "/projects/{project}/views", "projects_views.read_all")
    def list_views(self, user: Any, query: Any, body: Any, project: str) -> Any:
        number = self.project(user, project)["id"]
        return page_of([v for v in self.views.values() if v["project_id"] == number], query)

    @route("PUT", "/projects/{project}/views/{view}", "projects_views.update")
    def update_view(self, user: Any, query: Any, body: Any, project: str, view: str) -> Any:
        shown = self.views[self.kanban(user, project, view, 2)]
        shown["bucket_configuration_mode"] = body["bucket_configuration_mode"]
        return shown

    @route("DELETE", "/projects/{project}/views/{view}", "projects_views.delete")
    def delete_view(self, user: Any, query: Any, body: Any, project: str, view: str) -> Any:
        del self.views[self.kanban(user, project, view, 2)]

    @route("GET", "/projects/{project}/views/{view}/buckets", "projects.views_buckets")
    def list_buckets(self, user: Any, query: Any, body: Any, project: str, view: str) -> Any:
        at = self.kanban(user, project, view)
        rows = [dict(one) for one in self.buckets.values() if one["project_view_id"] == at]
        for row in rows:
            counted = query.get("expand") == ["count"]
            row["count"] = self.show_bucket(row["id"])["count"] if counted else 0
        return page_of(rows, query)

    @route("POST", "/projects/{project}/views/{view}/buckets", "projects.views_buckets_create")
    def create_bucket(self, user: Any, query: Any, body: Any, project: str, view: str) -> Any:
        need_text(body, "title", 250)
        return self.buckets[self.add_bucket(self.kanban(user, project, view, 1), body["title"])]

    @route("GET", "/projects/{project}/views/{view}/buckets/tasks", "projects.views_buckets_tasks")
    def list_bucket_tasks(self, user: Any, query: Any, body: Any, project: str, view: str) -> Any:
        at = self.kanban(user, project, view)
        if self.views[at]["view_kind"] != "kanban":
            raise Refusal(400, "this view has no buckets")
        size, rows = page_size(query), []
        for bucket_id, bucket in self.buckets.items():
            if bucket["project_view_id"] == at:
                inside = [self.tasks[t] for (t, v), b in self.in_bucket.items() if b == bucket_id]
                shown = [self.show_task(user, one, query) for one in inside[:size]]
                rows.append({**self.show_bucket(bucket_id), "tasks": shown})
        return {"items": rows, "total": len(rows)}

    @route(
        "PUT",
        "/projects/{project}/views/{view}/buckets/{bucket}/tasks",
        "projects.views_buckets_tasks_update",
    )
    def move_task(
        self, user: Any, query: Any, body: Any, project: str, view: str, bucket: str
    ) -> Any:
        at = self.kanban(user, project, view, 1)
        task = self.task(user, body.get("task_id"), 1)
        if self.buckets.get(int(bucket), {}).get("project_view_id") != at:
            raise Refusal(400, "The bucket does not belong to this project view.", 10002)
        self.put(task, int(bucket))
        shown = self.show_task(user, task, query)
        return {"task_id": task["id"], "bucket_id": int(bucket), "project_view_id": at} | {
            "bucket": self.show_bucket(int(bucket)),
            "task": shown,
        }

    # Tasks

    @route("GET", "/tasks", "tasks.read_all")
    def list_all_tasks(self, user: Any, query: Any, body: Any) -> Any:
        return self.find_tasks(user, query, None)

    @route("GET", "/projects/{project}/tasks", "tasks.read_all")
    def list_tasks(self, user: Any, query: Any, body: Any, project: str) -> Any:
        return self.find_tasks(user, query, self.project(user, project)["id"])

    def find_tasks(self, user: Any, query: Any, project_id: int | None) -> Any:
        keep = Filter(query.get("filter", [""])[0], self).test
        wanted = query.get("q", [""])[0].casefold()
        found = [
            one
            for one in self.tasks.values()
            if (one["project_id"] == project_id if project_id else True)
            and self.permission(user, one["project_id"]) >= 0
            and (wanted in one["title"].casefold() or wanted in one["description"].casefold())
            and keep(one)
        ]
        orders = query.get("order_by", [])
        for number, name in reversed(list(enumerate(query.get("sort_by", ["id"])))):
            if name not in TASK_FIELDS and name not in ("id", "created", "updated", "index"):
                raise Refusal(400, f"The task sort param '{name}' is invalid.", 4013)
            falling = number < len(orders) and orders[number] == "desc"
            found.sort(key=lambda one: one[name], reverse=falling)  # noqa: B023
        return page_of([self.show_task(user, one, query) for one in found], query)

    @route("POST", "/projects/{project}/tasks", "tasks.create")
    def create_task(self, user: Any, query: Any, body: Any, project: str) -> Any:
        number = self.project(user, project, 1)["id"]
        need_text(body, "title")
        task = {
            "id": self.new_id(),
            "project_id": number,
            "labels": [],
            "assignees": set(),
            "index": 0,
            "done_at": NO_DATE,
            "created_by": user,
            "created": self.now(),
        }
        self.write_task(task, body)
        people = {self.assignable(task, one["id"]) for one in body.get("assignees") or []}
        self.place(task)
        if body.get("bucket_id"):
            # Vikunja 2.9.1 closes also a task that repeats when it is made in the done bucket.
            self.put(once := task | {"repeat_after": 0}, body["bucket_id"])
            task = once | {"repeat_after": task["repeat_after"]}
        self.tasks[task["id"]] = task | {"assignees": people}
        return self.show_task(user, self.tasks[task["id"]], query)

    def write_task(self, task: dict[str, Any], body: dict[str, Any]) -> None:
        for name in ("reminders", "due_date", "start_date"):
            for value in as_dates(body.get(name)):
                if not isinstance(value, str) or not DATE.fullmatch(value):
                    raise Refusal(
                        422, "expected string to be RFC 3339 date-time", 0, f"body.{name}"
                    )
        if not 0 <= body.get("percent_done", 0) <= 1:
            raise Refusal(422, "expected number <= 1", 0, "body.percent_done")
        for name, default in TASK_FIELDS.items():
            if name != "done":
                value = body.get(name, default)
                task[name] = default if value is None else in_utc(value)
        task.setdefault("done", False)
        task["updated"] = self.now()

    @route("GET", "/tasks/{task}", "tasks.read_one")
    def read_task(self, user: Any, query: Any, body: Any, task: str) -> Any:
        return self.show_task(user, self.task(user, task), query)

    @route("GET", "/projects/{project}/tasks/by-index/{index}", "projects.tasks_by_index")
    def read_task_by_index(self, user: Any, query: Any, body: Any, project: str, index: str) -> Any:
        """`project` is an id or an identifier. A task that moved away is a redirect."""
        named = [key for key, one in self.projects.items() if one["identifier"] == project.upper()]
        number = self.project(user, project if project.isdecimal() else [*named, 0][0])["id"]
        at = (number, whole(index, "path.index"))
        for one in self.tasks.values():
            if (one["project_id"], one["index"]) == at:
                return self.show_task(user, one, query)
        task = self.task(user, self.moved.get(at, 0))
        raise Moved(f"{PREFIX}/projects/{task['project_id']}/tasks/by-index/{task['index']}")

    @route("PUT", "/tasks/{task}", "tasks.update")
    def replace_task(self, user: Any, query: Any, body: Any, task: str) -> Any:
        """Replace the task: a writable field that `body` leaves out loses its value."""
        row = self.task(user, task, 1)
        need_text(body, "title")
        target = body.get("project_id") or row["project_id"]
        self.project(user, target, 1)
        self.write_task(row, body)
        self.set_done(row, bool(body.get("done")))
        if target != row["project_id"]:
            self.moved[row["project_id"], row["index"]] = row["id"]
            row["project_id"], row["index"] = target, 0
            self.place(row)
        return self.show_task(user, row, query)

    @route("PATCH", "/tasks/{task}", "tasks.update")
    def patch_task(self, user: Any, query: Any, body: Any, task: str) -> Any:
        """A merge patch: read, merge, replace. A patch that changes nothing is a 304."""
        before = self.show_task(user, self.task(user, task, 1), {})
        merged = {**before, **{key: value for key, value in body.items() if value is not None}}
        merged = {key: value for key, value in merged.items() if body.get(key, 0) is not None}
        if merged == before:
            raise Refusal(304, "")
        return self.replace_task(user, query, merged, task)

    @route("DELETE", "/tasks/{task}", "tasks.delete")
    def delete_task(self, user: Any, query: Any, body: Any, task: str) -> Any:
        self.drop_task(self.task(user, task, 1)["id"])

    def drop_task(self, task_id: int) -> None:
        del self.tasks[task_id]
        self.in_bucket = {key: at for key, at in self.in_bucket.items() if key[0] != task_id}
        self.relations = [one for one in self.relations if task_id not in (one[0], one[2])]
        self.moved = {key: one for key, one in self.moved.items() if one != task_id}

    # Labels

    @route("GET", "/labels", "labels.read_all")
    def list_labels(self, user: Any, query: Any, body: Any) -> Any:
        used = {
            label
            for task in self.tasks.values()
            if self.permission(user, task["project_id"]) >= 0
            for label in task["labels"]
        }
        root = user.get("bot_owner_id", user["id"])  # A person and their bots share labels.
        mine = [
            one
            for one in self.labels.values()
            if one["id"] in used
            or one["created_by"].get("bot_owner_id", one["created_by"]["id"]) == root
        ]
        wanted = query.get("q", [""])[0].casefold()
        # A whole number between commas makes Vikunja select by id, and no longer by title.
        ids = {int(part) for part in wanted.split(",") if re.fullmatch(r"[+-]?[0-9]+", part)}
        rows = [o for o in mine if (o["id"] in ids if ids else wanted in o["title"].casefold())]
        return page_of(rows, query)

    @route("POST", "/labels", "labels.create")
    def create_label(self, user: Any, query: Any, body: Any) -> Any:
        need_text(body, "title", 250)
        label = {
            "id": self.new_id(),
            "title": body["title"],
            "hex_color": body.get("hex_color", ""),
            "created_by": user,
            "created": self.now(),
        }
        self.labels[label["id"]] = label
        return label

    @route("DELETE", "/labels/{label}", "labels.delete")
    def delete_label(self, user: Any, query: Any, body: Any, label: str) -> Any:
        number = whole(label, "path.id")
        if number not in self.labels:
            raise Refusal(404, "This label does not exist.", 8002)
        creator = self.labels[number]["created_by"]
        if user["id"] not in (creator["id"], creator.get("bot_owner_id")):
            raise Refusal(403, "You're not allowed to do this.", 1)
        del self.labels[number]
        for task in self.tasks.values():
            task["labels"] = [one for one in task["labels"] if one != number]

    @route("POST", "/tasks/{task}/labels", "tasks_labels.create")
    def attach_label(self, user: Any, query: Any, body: Any, task: str) -> Any:
        row = self.task(user, task, 1)
        if body.get("label_id") not in self.labels:
            raise Refusal(404, "This label does not exist.", 8002)
        if body["label_id"] in row["labels"]:
            raise Refusal(400, "This label already exists on the task.", 8001)
        row["labels"].append(body["label_id"])
        row["updated"] = self.now()
        return {"label_id": body["label_id"], "created": row["updated"]}

    @route("DELETE", "/tasks/{task}/labels/{label}", "tasks_labels.delete")
    def detach_label(self, user: Any, query: Any, body: Any, task: str, label: str) -> Any:
        row = self.task(user, task, 1)
        if int(label) not in row["labels"]:
            raise Refusal(403, "You're not allowed to do this.", 1)
        row["labels"].remove(int(label))
        row["updated"] = self.now()

    # Comments, relations, assignees

    @route("GET", "/tasks/{task}/comments", "tasks_comments.read_all")
    def list_comments(self, user: Any, query: Any, body: Any, task: str) -> Any:
        rows = self.comments_of(self.task(user, task)["id"])
        desc = query.get("order_by") == ["desc"]
        if self.active_fault and self.active_fault.unstable_ties:
            page = int(query.get("page", ["1"])[0])
            per_page = int(query.get("per_page", [str(MAX_PER_PAGE)])[0])
            for row in rows:  # The case can take more than a second.
                row["created"] = rows[0]["created"]
            rows.sort(
                key=lambda row: (
                    (row["id"] * 2654435761)
                    ^ (page * 0x9E3779B1)
                    ^ (per_page * 0x85EBCA77)
                )
                & 0xFFFFFFFF
            )
        elif desc:
            rows.reverse()
        return page_of(rows, query)

    @route("POST", "/tasks/{task}/comments", "tasks_comments.create")
    def create_comment(self, user: Any, query: Any, body: Any, task: str) -> Any:
        row = self.task(user, task, 1)
        need_text(body, "comment")
        now = self.now()
        comment = {"id": self.new_id(), "task_id": row["id"], "comment": body["comment"]}
        comment |= {"author": user, "created": now, "updated": now}
        self.comments[comment["id"]] = comment
        row["updated"] = now
        return {key: value for key, value in comment.items() if key != "task_id"}

    @route("POST", "/tasks/{task}/relations", "tasks_relations.create")
    def create_relation(self, user: Any, query: Any, body: Any, task: str) -> Any:
        kind = body.get("relation_kind")
        if kind not in INVERSE:
            raise Refusal(422, "expected value to be one of the relation kinds", 0, "body")
        left = self.task(user, task, 1)["id"]
        right = self.task(user, body.get("other_task_id"))["id"]
        if left == right:
            raise Refusal(400, "The task cannot have a relation to itself.", 4010)
        if (left, kind, right) in self.relations:
            raise Refusal(409, "The task relation already exists.", 4008)
        self.relations += [(left, kind, right), (right, INVERSE[kind], left)]
        return {"task_id": left, "other_task_id": right, "relation_kind": kind}

    @route("DELETE", "/tasks/{task}/relations/{kind}/{other}", "tasks_relations.delete")
    def delete_relation(
        self, user: Any, query: Any, body: Any, task: str, kind: str, other: str
    ) -> Any:
        edge = (self.task(user, task, 1)["id"], kind, whole(other, "path.otherTask"))
        if edge not in self.relations:
            raise Refusal(404, "The task relation does not exist.", 4009)
        self.relations.remove(edge)
        self.relations.remove((edge[2], INVERSE[kind], edge[0]))

    def assignable(self, task: dict[str, Any], user_id: Any) -> int:
        person = next((one for one in self.users if one["id"] == user_id), None)
        if person is None:
            raise Refusal(404, "The user does not exist.", 1005)
        if self.permission(person, task["project_id"]) < 0:
            raise Refusal(403, "This user does not have access to the project.", 7003)
        return person["id"]

    @route("PUT", "/tasks/{task}/assignees/bulk", "tasks_assignees.update_bulk")
    def set_assignees(self, user: Any, query: Any, body: Any, task: str) -> Any:
        row = self.task(user, task, 1)
        people = {self.assignable(row, one["id"]) for one in body["assignees"] or []}
        if people - row["assignees"]:
            row["updated"] = self.now()
        row["assignees"] = people
        return body

    @route("POST", "/tasks/{task}/assignees", "tasks_assignees.create")
    def add_assignee(self, user: Any, query: Any, body: Any, task: str) -> Any:
        row = self.task(user, task, 1)
        person = self.assignable(row, body.get("user_id"))
        if person in row["assignees"]:
            raise Refusal(400, "This user is already assigned to that task.", 4021)
        row["assignees"].add(person)
        row["updated"] = self.now()
        return body

    @route("DELETE", "/tasks/{task}/assignees/{person}", "tasks_assignees.delete")
    def remove_assignee(self, user: Any, query: Any, body: Any, task: str, person: str) -> Any:
        row = self.task(user, task, 1)
        row["assignees"].discard(int(person))
        row["updated"] = self.now()


# Values


def stamp(moment: datetime.datetime) -> str:
    return moment.isoformat(timespec="seconds").replace("+00:00", "Z")


DATE = re.compile(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)")


def repeats(task: dict[str, Any]) -> bool:
    """Only the default repeat mode is modelled."""
    return bool(task["repeat_after"]) and not task["repeat_mode"]


def as_dates(value: Any) -> list[Any]:
    if isinstance(value, list):
        return [one.get("reminder") for one in value if one.get("reminder")]
    return [] if value is None else [value]


def in_utc(value: Any) -> Any:
    """`value` with each date in it as Vikunja returns it, which is in UTC."""
    if isinstance(value, list):
        return [{**one, "reminder": in_utc(one.get("reminder"))} for one in value]
    if isinstance(value, str) and DATE.fullmatch(value):
        return stamp(datetime.datetime.fromisoformat(value).astimezone(datetime.UTC))
    return value


def whole(value: Any, where: str) -> int:
    if type(value) is int:
        return value
    if isinstance(value, str) and value.isdecimal():
        return int(value)
    raise Refusal(422, "expected integer", 0, where)


def need_text(body: dict[str, Any], name: str, limit: int = 100_000) -> None:
    value = body.get(name)
    if not isinstance(value, str) or not 1 <= len(value) <= limit:
        raise Refusal(422, f"expected length from 1 to {limit}", 0, f"body.{name}")


def page_size(query: dict[str, list[str]]) -> int:
    return min(max(int(query.get("per_page", ["0"])[0]), 0) or MAX_PER_PAGE, MAX_PER_PAGE)


def page_of(rows: list[Any], query: dict[str, list[str]]) -> dict[str, Any]:
    size, page = page_size(query), max(int(query.get("page", ["1"])[0]), 1)
    return {
        "items": rows[(page - 1) * size : page * size],
        "page": page,
        "per_page": size,
        "total": len(rows),
        "total_pages": -(-len(rows) // size),
    }


class Filter:
    """The filter language of Vikunja: `field op value`, `&&`, `||` and parentheses."""

    WORD = re.compile(
        r"\s*(&&|\|\||[()]|'(?:[^'\\]|\\.)*'|\"(?:[^\"\\]|\\.)*\""
        r"|!=|>=|<=|[=<>]|not in\b|[^\s()=<>!&|]+)"
    )

    def __init__(self, text: str, vikunja: Vikunja) -> None:
        self.vikunja = vikunja
        self.words, at = [], 0
        while text[at:].strip():
            match = self.WORD.match(text, at)
            if match is None:
                raise self.invalid(text)
            self.words.append(match.group(1))
            at = match.end()
        self.test = self.either() if self.words else lambda task: True
        if self.words:
            raise self.invalid(text)

    @staticmethod
    def invalid(text: str) -> Refusal:
        return Refusal(400, f"The filter expression '{text}' is invalid.", 4024)

    def next(self) -> str:
        if not self.words:
            raise self.invalid("")
        return self.words.pop(0)

    def either(self) -> Any:
        tests = [self.both()]
        while self.words and self.words[0] == "||":
            self.next()
            tests.append(self.both())
        return lambda task: any(one(task) for one in tests)

    def both(self) -> Any:
        tests = [self.one()]
        while self.words and self.words[0] == "&&":
            self.next()
            tests.append(self.one())
        return lambda task: all(one(task) for one in tests)

    def one(self) -> Any:
        name = self.next()
        if name == "(":
            test = self.either()
            if self.next() != ")":
                raise self.invalid(name)
            return test
        operator, value = self.next(), self.next()
        values = [value]
        if operator in ("in", "not in"):
            while self.words and self.words[0] not in ("&&", "||", ")"):
                values.append(self.next())
            values = " ".join(values).split(",")
        values = [one.strip().strip("'\"") for one in values]
        return lambda task: self.compare(self.held(task, name), operator, values)

    def held(self, task: dict[str, Any], name: str) -> list[Any]:
        if name == "labels":
            return list(task["labels"])
        if name == "assignees":
            return [one["username"] for one in self.vikunja.users if one["id"] in task["assignees"]]
        if name == "bucket_id":
            return [at for (one, _), at in self.vikunja.in_bucket.items() if one == task["id"]]
        if name not in task or name in ("related_tasks", "created_by"):
            raise Refusal(400, f"The task field '{name}' is invalid.", 4016)
        return [task[name]]

    @staticmethod
    def compare(held: list[Any], operator: str, values: list[str]) -> bool:
        def read(one: Any, like: Any) -> Any:
            if isinstance(like, bool):
                return one == "true"
            if isinstance(like, int | float):
                return float(one)
            return moment(one) if DATE.fullmatch(str(like)) else one

        if operator in ("in", "not in", "=", "!="):
            same = any(have == read(want, have) for have in held for want in values)
            return same is (operator in ("in", "="))
        have = held[0]
        want = read(values[0], have)
        have = moment(have) if isinstance(want, datetime.datetime) else have
        if isinstance(want, datetime.datetime) and have == moment(NO_DATE):
            return False  # A task without the date does not match.
        return {
            "<": have < want,
            "<=": have <= want,
            ">": have > want,
            ">=": have >= want,
        }[operator]


def moment(text: str) -> datetime.datetime:
    try:
        read = datetime.datetime.fromisoformat(text)
    except ValueError:
        raise Refusal(400, f"The date '{text}' is invalid.", 4019) from None
    return read if read.tzinfo else read.replace(tzinfo=datetime.UTC)


# HTTP


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    disable_nagle_algorithm = True  # Or a reply can wait 40 ms for the client to acknowledge.
    vikunja: Vikunja

    def handle_request(self) -> None:
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length)
        target = urlsplit(self.path)
        if target.path.startswith("/_fake/"):
            self.control(target.path, json.loads(raw or b"null"))
            return
        path = target.path.removeprefix(PREFIX)
        with self.vikunja.lock:
            self.vikunja.requests.append(
                {"method": self.command, "path": path, "query": target.query}
            )
            fault = self.pick_fault(path)
            if fault and fault.meanwhile:
                self.meanwhile(**fault.meanwhile)
        if fault and fault.delay:
            time.sleep(fault.delay)
        if fault and fault.status:
            self.reply(fault.status, fault.body, fault.headers)
            return
        try:
            with self.vikunja.lock:
                token = self.vikunja.tokens.get(self.headers.get("Authorization", "")[7:])
                public = self.command == "GET" and target.path == "/api/v1/info"
                if not public and not target.path.startswith(PREFIX):
                    raise Refusal(404, "Not Found")
                query, body = parse_qs(target.query), json.loads(raw) if raw else {}
                self.vikunja.active_fault = fault
                try:
                    if public:  # It needs no token.
                        result = {"version": VERSION}
                    else:
                        result = self.dispatch(token, self.command, path, query, body)
                finally:
                    self.vikunja.active_fault = None
                content = json.loads(json.dumps(result, default=sorted))
        except Refusal as refusal:
            body = None if refusal.status == 304 else refusal.body
            self.reply(refusal.status, body, refusal.headers)
            return
        if fault and fault.drop:
            self.close_connection = True
            return
        if fault and isinstance(content, dict):
            content |= fault.merge or {}
            content = {k: v for k, v in content.items() if k not in (fault.remove or [])}
        self.reply({"POST": 201, "DELETE": 204}.get(self.command, 200), content)

    do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = handle_request

    def dispatch(self, token: Any, method: str, path: str, query: Any, body: Any) -> Any:
        if token is None:
            raise Unauthorized
        if path == "/token/test":
            groups: dict[str, list[str]] = {}
            for one in sorted(token.permissions or ()):
                group, _, name = one.partition(".")
                groups.setdefault(group, []).append(name)
            return {"message": "ok", "permissions": groups}
        for wanted, pattern, permission, name in ROUTES:
            match = pattern.fullmatch(path)
            if match and wanted == method:
                needed = {permission} | {EXPAND[v] for v in query.get("expand", []) if v in EXPAND}
                if not token.allows(needed):
                    raise Unauthorized
                return getattr(self.vikunja, name)(token.user, query, body, **match.groupdict())
        raise Refusal(404, f"The fake has no route {method} {path}")

    def pick_fault(self, path: str) -> Fault | None:
        for fault in self.vikunja.faults:
            if fault.times and fault.method == self.command and re.fullmatch(fault.path, path):
                if fault.skip:
                    fault.skip -= 1
                    continue
                fault.times -= 1
                return fault
        return None

    def meanwhile(self, method: str, path: str, body: Any = None, user: str = "sam") -> None:
        self.dispatch(self.vikunja.tokens[f"tk_{user}"], method, path, {}, body or {})

    def control(self, path: str, body: Any) -> None:
        answer: Any = {}
        with self.vikunja.lock:
            if path == "/_fake/state":
                self.vikunja.reset()
            elif path == "/_fake/projects":  # More than a case can seed by its names.
                bot = self.vikunja.users[-1]  # Both accounts see what the bot adds.
                for number in range(body["count"]):
                    self.vikunja.add_project(bot, {"title": f"More {number}"})
            elif path == "/_fake/labels":  # The same for labels.
                bot = self.vikunja.users[-1]
                for number in range(body["count"]):
                    self.vikunja.create_label(bot, {}, {"title": f"More {number}"})
            elif path == "/_fake/faults":
                self.vikunja.faults = [Fault(**one) for one in body]
                self.vikunja.requests = []
            elif path == "/_fake/clock":
                self.vikunja.ahead += body["seconds"]
            elif path == "/_fake/tokens":
                answer = {"token": self.vikunja.add_token(**body)}
            else:
                answer = self.vikunja.requests
        self.reply(200, answer)

    def reply(self, status: int, body: Any, headers: dict[str, str] | None = None) -> None:
        content = b"" if body is None or status in (204, 304) else json.dumps(body).encode()
        self.send_response(status)
        for name, value in (headers or {}).items():
            self.send_header(name, value)
        self.send_header("Content-Type", "application/json")
        if status not in (204, 304):
            self.send_header("Content-Length", str(len(content)))
        self.end_headers()
        self.wfile.write(content)

    def date_time_string(self, timestamp: float | None = None) -> str:
        """The header Date, by the clock that the comments and tasks have too."""
        return super().date_time_string((timestamp or time.time()) + self.vikunja.ahead)

    def log_message(self, *_: object) -> None: ...


class FakeServer(ThreadingHTTPServer):
    daemon_threads = True
    request_queue_size = 128  # Windows refuses, and macOS delays, what does not fit.


def main() -> None:
    vikunja = Vikunja()
    handler = type("BoundHandler", (Handler,), {"vikunja": vikunja})
    server = FakeServer(("127.0.0.1", 0), handler)
    threading.Thread(target=server.serve_forever, args=(0.05,), daemon=True).start()
    tokens = {one.user["username"]: token for token, one in vikunja.tokens.items()}
    address = f"http://127.0.0.1:{server.server_port}"
    print(json.dumps({"url": address, "tokens": tokens}), flush=True)
    sys.stdin.read()


if __name__ == "__main__":
    main()
