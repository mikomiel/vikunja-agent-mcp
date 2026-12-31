"""Run the contract cases against an MCP server written in any language.

    python3 tests/contract/run.py [options] -- <command that starts the server>

It needs only the standard library. By default it starts `fake_vikunja.py`; with `--real` it uses
a throwaway Vikunja that these variables describe:

    VIKUNJA_URL, VIKUNJA_TOKEN, VIKUNJA_USERNAME    given to the server under test
    VIKUNJA_SETUP_TOKEN        the same account with more rights: the driver builds the boards
                               with it, and the server gets it in the cases for admin tools;
                               the check for an empty account needs `projects.deleted`,
                               `projects_teams.read_all` and `projects_shares.read_all`
    VIKUNJA_SECOND_USERNAME    another account, to share with and to assign
    VIKUNJA_BOT_USERNAME, VIKUNJA_BOT_TOKEN, VIKUNJA_BOT_ADMIN_TOKEN
                               a bot of the first account, with the two sets of permissions of
                               permissions.json; without them the cases run for a person only

With `--check-boards` it starts no server: it builds the board of each case on that Vikunja and on
the fake, and fails when the two do not read back the same.

README.md describes the format of the cases.
"""

import argparse
import contextlib
import itertools
import json
import os
import random
import re
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from operator import itemgetter
from pathlib import Path
from typing import Any
from urllib.parse import urlencode

HERE = Path(__file__).parent
DEMO = {"title": "Demo", "identifier": "DEMO"}
START_SECONDS = 30
CALL_SECONDS = 90
#: What a program needs from the environment of Windows. The profile folders are not passed on.
WINDOWS = ("SystemRoot", "SystemDrive", "ComSpec", "PATHEXT", "TEMP", "TMP")
FAKE_ONLY = ("fake_only", "faults", "max_requests", "more_labels", "more_projects", "not_requested")
#: The tokens in use. `hide` keeps them out of everything that the driver prints.
SECRETS: set[str] = set()


class Failure(Exception):
    """The server, or the Vikunja under it, did not do what the case expects."""


def hide(text: str) -> str:
    """The text without the known tokens. Do this before a cut, which could leave half a token."""
    for secret in sorted(SECRETS, key=len, reverse=True):
        text = text.replace(secret, "<token>")
    return text


def excerpt(content: bytes) -> str:
    return repr(hide(content.decode(errors="replace"))[:300])


def request(
    method: str, url: str, headers: dict[str, str], body: Any = None
) -> tuple[int, dict[str, str], bytes]:
    data = None if body is None else json.dumps(body).encode()
    call = urllib.request.Request(url, data, {**headers}, method=method)
    try:
        with urllib.request.urlopen(call, timeout=CALL_SECONDS) as reply:
            return reply.status, {k.lower(): v for k, v in reply.headers.items()}, reply.read()
    except urllib.error.HTTPError as error:
        return error.code, {k.lower(): v for k, v in error.headers.items()}, error.read()


@dataclass
class Account:
    """The account that the server writes with. The calls serve the person `Vikunja.me`."""

    kind: str
    username: str
    #: For a real Vikunja. The fake makes the tokens that a case needs.
    token: str = ""
    admin_token: str = ""


class Vikunja:
    """The board that the server works on, read and written directly."""

    def __init__(self, url: str, setup_token: str, me: str, other: str, fake: bool) -> None:
        self.url, self.setup_token = url, setup_token
        self.me, self.other, self.fake = me, other, fake
        self.account = Account("user", me)
        SECRETS.add(setup_token)

    def token(self, case: dict[str, Any]) -> str:
        """The token for the server: the documented permissions, changed as the case says."""
        change = case.get("permissions", {})
        account = self.account
        if not self.fake:
            return account.admin_token if case.get("admin") or change else account.token
        documented = json.loads((HERE / "permissions.json").read_text(encoding="utf-8"))
        sets = ["workflow", "admin"] if case.get("admin") else ["workflow"]
        if case.get("env", {}).get("VIKUNJA_MCP_READ_ONLY") == "true":
            sets = ["read_only"]
        names = {
            f"{group}.{one}"
            for key in sets
            for group, all_ in documented[key].items()
            for one in all_
        }
        names = (names | set(change.get("add", []))) - set(change.get("remove", []))
        groups: dict[str, list[str]] = {}
        for name in sorted(names):
            group, _, one = name.partition(".")
            groups.setdefault(group, []).append(one)
        body = {"username": account.username, "permissions": groups}
        return self.control("POST", "tokens", body)["token"]

    def api(self, method: str, path: str, body: Any = None, **query: Any) -> Any:
        target = f"{self.url}/api/v2{path}" + (f"?{urlencode(query)}" if query else "")
        headers = {"Authorization": f"Bearer {self.setup_token}"}
        headers["Content-Type"] = "application/json"
        status, _, content = request(method, target, headers, body)
        if status >= 400:
            raise Failure(f"the driver's {method} {path} answered {status}: {excerpt(content)}")
        return json.loads(content) if content else None

    def control(self, method: str, name: str, body: Any = None) -> Any:
        return json.loads(request(method, f"{self.url}/_fake/{name}", {}, body)[2])

    def rows(self, path: str, **query: Any) -> list[Any]:
        rows, page = [], 1
        while True:
            reply = self.api("GET", path, page=page, per_page=50, **query)
            rows += reply["items"] or []
            if page >= reply["total_pages"]:
                return rows
            page += 1

    def comments(self, task_id: int) -> list[Any]:
        """Every comment of a task, by id.

        Vikunja orders comments only by their time in seconds. With several in one second, a page
        can repeat one of them and leave out another. Then the other order or size finds it.
        """
        path = f"/tasks/{task_id}/comments"
        found: dict[int, Any] = {}
        total = None
        for size, order in itertools.product((50, 37, 29, 23), ("asc", "desc")):
            pages = page = 1
            while page <= pages:
                reply = self.api("GET", path, page=page, per_page=size, order_by=order)
                if total not in (None, reply["total"]):
                    raise Failure(f"{path} changed during the read: {total} to {reply['total']}")
                total, pages = reply["total"], reply["total_pages"]
                found |= {one["id"]: one for one in reply["items"] or []}
                page += 1
            if len(found) == total:
                return sorted(found.values(), key=itemgetter("id"))
        raise Failure(f"{path}: found {len(found)} of {total} comments")

    def projects(self, inbox: bool = False) -> list[Any]:
        """Every project but the Inbox, or only the Inbox: the oldest one with that title."""
        rows = self.rows("/projects", is_archived="true")
        found = {one["id"]: one for one in rows if one["id"] > 0}
        first = min((key for key, one in found.items() if one["title"] == "Inbox"), default=0)
        return [one for key, one in found.items() if (key == first) == inbox]

    def in_use(self) -> list[str]:
        """What the account holds besides an empty Inbox. `clear` would delete it."""
        others = len(self.projects())
        inboxes = self.projects(inbox=True)
        if others or not inboxes:
            return [f"{others} projects besides the Inbox" if inboxes else "no Inbox"]
        path = f"/projects/{inboxes[0]['id']}"
        places = {
            "tasks in the Inbox": f"{path}/tasks",
            "people who share the Inbox": f"{path}/users",
            "teams that share the Inbox": f"{path}/teams",
            "links that share the Inbox": f"{path}/shares",
            "labels": "/labels",
            "projects in the trash": "/projects/deleted",
        }
        return [name for name, place in places.items() if self.rows(place)]

    def clear(self) -> None:
        if self.fake:
            self.control("DELETE", "state")
            return
        # A project goes to the trash with those below it, so the newest one goes first.
        for number in sorted((one["id"] for one in self.projects()), reverse=True):
            self.api("DELETE", f"/projects/{number}")
        # A project in the trash keeps its identifier, so the next case could not use it. The
        # trash was empty at the start: what it holds comes from the cases.
        for project in self.rows("/projects/deleted"):
            self.api("DELETE", f"/projects/{project['id']}/permanent")
        for label in self.rows("/labels"):
            self.api("DELETE", f"/labels/{label['id']}")
        for inbox in self.projects(inbox=True):
            path = f"/projects/{inbox['id']}"
            for task in self.rows(f"{path}/tasks"):
                self.api("DELETE", f"/tasks/{task['id']}")
            for user in self.rows(f"{path}/users"):
                self.api("DELETE", f"{path}/users/{user['username']}")
            for kind in ("teams", "shares"):
                for share in self.rows(f"{path}/{kind}"):
                    self.api("DELETE", f"{path}/{kind}/{share['id']}")

    # Seed

    def seed(self, board: dict[str, Any]) -> dict[str, Any]:
        """Build the board of a case and return the names that the case may use."""
        names: dict[str, Any] = {"me": self.me, "other": self.other, "vikunja": self.url}
        names |= {"account": self.account.username, "Inbox": self.projects(inbox=True)[0]["id"]}
        self.labels: dict[str, int] = {}
        for title in board.get("labels", []):
            self.label(title, names)
        demo = {**DEMO, "tasks": board.get("tasks", []), "lanes": board.get("lanes", [])}
        for project in [demo, *board.get("projects", [])]:
            self.seed_project(project, names)
        return names

    def label(self, title: str, names: dict[str, Any]) -> int:
        if title not in self.labels:
            self.labels[title] = self.api("POST", "/labels", {"title": title})["id"]
            names[f"label {title}"] = self.labels[title]
        return self.labels[title]

    def seed_project(self, project: dict[str, Any], names: dict[str, Any]) -> None:
        apart = ("tasks", "lanes", "shared")
        fields = {key: value for key, value in project.items() if key not in apart}
        made = self.api("POST", "/projects", fields)
        number = names[project["title"]] = made["id"]
        if project.get("shared", True):
            for username in {self.other, self.account.username} - {self.me}:
                body = {"username": username, "permission": 1}
                self.api("POST", f"/projects/{number}/users", body)
        view = next(one["id"] for one in made["views"] if one["view_kind"] == "kanban")
        lanes_path = f"/projects/{number}/views/{view}/buckets"
        for lane in project.get("lanes", []):
            self.api("POST", lanes_path, {"title": lane})
        lanes = {one["title"]: one["id"] for one in self.rows(lanes_path)}
        ids: dict[str, int] = {}
        for task in project.get("tasks", []):
            row = self.seed_task(number, task, names)
            ids[task["title"]] = names[row["identifier"]] = row["id"]
            lane = task.get("lane") or ("Done" if task.get("done") else None)
            if lane:
                path = f"{lanes_path}/{lanes[lane]}/tasks"
                self.api("PUT", path, {"task_id": row["id"]})
        for task in project.get("tasks", []):
            for kind, titles in task.get("relations", {}).items():
                for title in titles:
                    body = {"relation_kind": kind, "other_task_id": ids[title]}
                    self.api("POST", f"/tasks/{ids[task['title']]}/relations", body)

    def seed_task(self, project_id: int, task: dict[str, Any], names: dict[str, Any]) -> Any:
        apart = ("lane", "labels", "assignees", "comments", "relations", "done")
        fields = {key: value for key, value in task.items() if key not in apart}
        row = self.api("POST", f"/projects/{project_id}/tasks", fields)
        path = f"/tasks/{row['id']}"
        for title in task.get("labels", []):
            self.api("POST", f"{path}/labels", {"label_id": self.label(title, names)})
        if task.get("assignees"):
            found = self.rows(f"/projects/{project_id}/users/search", q="")
            ids = {one["username"]: one["id"] for one in found}
            people = [{"id": ids[fill(one, names)]} for one in task["assignees"]]
            self.api("PUT", f"{path}/assignees/bulk", {"assignees": people})
        for comment in task.get("comments", []):
            self.api("POST", f"{path}/comments", {"comment": comment})
        return row

    # Read back

    def state(self) -> dict[str, Any]:
        """The board in the words of the cases: tasks by identifier, the rest by name."""
        state: dict[str, Any] = {"projects": {}, "tasks": {}}
        state["labels"] = sorted(one["title"] for one in self.rows("/labels"))
        inbox = self.projects(inbox=True)[0]["id"]
        state["inbox"] = [one["title"] for one in self.rows(f"/projects/{inbox}/tasks")]
        rows = []
        for project in self.projects():
            path = f"/projects/{project['id']}"
            users = {one["username"]: one["permission"] for one in self.rows(f"{path}/users")}
            users.pop(self.account.username, None)
            state["projects"][project["title"]] = {
                "identifier": project["identifier"],
                "users": users,
                "teams": {one["name"]: one["permission"] for one in self.rows(f"{path}/teams")},
            }
            found = self.rows(f"{path}/tasks", expand="buckets")
            rows += [(project["title"], one) for one in found]
        identifiers = {one["id"]: one["identifier"] for _, one in rows}
        for title, row in rows:
            comments = self.comments(row["id"])
            state["tasks"][row["identifier"]] = {
                "project": title,
                "title": row["title"],
                "description": row["description"],
                "done": row["done"],
                "priority": row["priority"],
                "percent_done": row["percent_done"],
                "due_date": date(row["due_date"]),
                "start_date": date(row["start_date"]),
                "repeat_after": row["repeat_after"],
                "reminders": [date(one["reminder"]) for one in row["reminders"] or []],
                "lane": next((one["title"] for one in row.get("buckets") or []), None),
                "labels": sorted(one["title"] for one in row["labels"] or []),
                "assignees": sorted(one["username"] for one in row["assignees"] or []),
                "comments": [one["comment"] for one in comments],
                "relations": {
                    kind: sorted(identifiers.get(one["id"], "elsewhere") for one in others)
                    for kind, others in (row["related_tasks"] or {}).items()
                    if others
                },
            }
        return state


def date(text: str | None) -> str | None:
    return None if not text or text.startswith("0001-") else text


def free_port() -> int:
    """A free port below those that Linux gives to outgoing connections, so that none has it."""
    while True:
        port = random.randrange(20000, 32000)
        with contextlib.suppress(OSError), socket.socket() as probe:
            probe.bind(("127.0.0.1", port))
            return port


def environment(home: str) -> dict[str, str]:
    """The variables that any program gets. Nothing of the person who runs the driver is in them."""
    settings = {"PATH": os.environ.get("PATH", ""), "HOME": home}
    if os.name == "nt":
        settings |= {name: os.environ[name] for name in WINDOWS if name in os.environ}
        settings |= dict.fromkeys(("USERPROFILE", "APPDATA", "LOCALAPPDATA"), home)
    return settings


class Server:
    """One run of the server under test."""

    def __init__(self, command: list[str], settings: dict[str, str], http: bool) -> None:
        self.command = command
        self.sent = 0
        self.errors = tempfile.TemporaryFile()  # noqa: SIM115
        self.url = ""
        if http:
            port = str(free_port())
            settings = {"VIKUNJA_MCP_TRANSPORT": "http", "VIKUNJA_MCP_PORT": port} | settings
            self.url = f"http://127.0.0.1:{port}/mcp"
        SECRETS.update(one for name, one in settings.items() if name.endswith("TOKEN") and one)
        self.settings = settings
        token = settings.get("VIKUNJA_MCP_AUTH_TOKEN")
        self.headers = {"Authorization": f"Bearer {token}"} if token else {}
        pipe = subprocess.DEVNULL if http else subprocess.PIPE
        self.process = subprocess.Popen(
            command, stdin=pipe, stdout=pipe, stderr=self.errors, env=settings
        )

    def __enter__(self) -> "Server":
        return self

    def __exit__(self, *_: object) -> None:
        if self.process.stdin:
            with contextlib.suppress(OSError):
                self.process.stdin.close()
        if self.url:
            self.process.terminate()
        try:
            self.process.wait(5)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.wait()

    def log(self) -> str:
        self.errors.seek(0)
        return hide(self.errors.read().decode(errors="replace"))[-2000:]

    def wait_for_port(self) -> bool:
        """Whether the server listens. False when it stopped instead."""
        limit = time.monotonic() + START_SECONDS
        port = int(self.url.split(":")[2].split("/")[0])
        while time.monotonic() < limit:
            if self.process.poll() is not None:
                return False
            with contextlib.suppress(OSError), socket.create_connection(("127.0.0.1", port), 1):
                return True
            time.sleep(0.05)
        raise Failure(f"the server neither listened nor stopped in {START_SECONDS} s")

    def initialize(self) -> None:
        if self.url and not self.wait_for_port():
            raise Failure(f"the server stopped at start: {self.log()}")
        self.send(HELLO["method"], HELLO["params"])
        self.send("notifications/initialized", None)

    def doctor(self) -> tuple[int, Any]:
        """The exit code and the JSON report of `doctor`, with the settings of the server."""
        try:
            done = subprocess.run(
                [*self.command, "doctor", "--json"],
                env=self.settings,
                stdin=subprocess.DEVNULL,
                capture_output=True,
                timeout=CALL_SECONDS,
                check=False,
            )
        except subprocess.TimeoutExpired:
            raise Failure(f"doctor did not end in {CALL_SECONDS} s") from None
        try:
            return done.returncode, json.loads(done.stdout)
        except ValueError:
            said = excerpt(done.stderr or done.stdout)
            raise Failure(f"doctor gave no report, exit {done.returncode}: {said}") from None

    def tools(self) -> list[Any]:
        return self.send("tools/list", {})["tools"]

    def call(self, tool: str, args: dict[str, Any] | None) -> tuple[Any, bool]:
        """What the tool answered, and whether it is an error."""
        result = self.send("tools/call", {"name": tool, "arguments": args})
        failed = bool(result.get("isError"))
        if result.get("structuredContent") is not None:
            return result["structuredContent"], failed
        text = "".join(one.get("text", "") for one in result["content"])
        try:
            answer = json.loads(text)
        except ValueError:
            answer = None
        return (answer if isinstance(answer, dict) else {"error": text}), failed

    def send(self, method: str, params: Any) -> Any:
        message: dict[str, Any] = {"jsonrpc": "2.0", "method": method}
        if params is None:
            self.post(message) if self.url else self.write(message)
            return None
        self.sent += 1
        message |= {"id": self.sent, "params": params}
        reply = self.post(message) if self.url else self.exchange(message)
        if "error" in reply:
            if method != "tools/call":
                raise Failure(f"{method} answered an error: {show(reply['error'])}")
            return {"isError": True, "content": [{"text": str(reply["error"].get("message"))}]}
        return reply["result"]

    def write(self, message: Any) -> None:
        try:
            self.process.stdin.write(json.dumps(message).encode() + b"\n")
            self.process.stdin.flush()
        except OSError:
            raise Failure(f"the server stopped: {self.log()}") from None

    def exchange(self, message: Any) -> Any:
        self.write(message)
        # A server that hangs must fail the case and not stop the run.
        watchdog = threading.Timer(CALL_SECONDS, self.process.kill)
        watchdog.start()
        try:
            while line := self.process.stdout.readline():
                reply = json.loads(line)
                if reply.get("id") == message["id"]:
                    return reply
        finally:
            watchdog.cancel()
        raise Failure(f"the server stopped or did not answer: {self.log()}")

    def post(self, message: Any) -> Any:
        try:
            status, headers, content = request(
                "POST", self.url, MCP_HEADERS | self.headers, message
            )
        except OSError as error:
            raise Failure(f"{message['method']} got no answer: {error}") from error
        if status >= 400:
            raise Failure(f"{message['method']} answered {status}: {excerpt(content)}")
        if "mcp-session-id" in headers:
            self.headers["Mcp-Session-Id"] = headers["mcp-session-id"]
        if "id" not in message:
            return None
        if "text/event-stream" not in headers.get("content-type", ""):
            return json.loads(content)
        for line in content.decode().splitlines():
            if line.startswith("data:") and '"id"' in line:
                reply = json.loads(line[5:])
                if reply.get("id") == message["id"]:
                    return reply
        raise Failure(f"no reply in the event stream: {excerpt(content)}")


MCP_HEADERS = {
    "Content-Type": "application/json",
    "Accept": "application/json, text/event-stream",
    "MCP-Protocol-Version": "2025-06-18",
}
HELLO = {
    "jsonrpc": "2.0",
    "id": 0,
    "method": "initialize",
    "params": {
        "protocolVersion": "2025-06-18",
        "capabilities": {},
        "clientInfo": {"name": "contract", "version": "0"},
    },
}


# Values in the cases


def fill(value: Any, names: dict[str, Any]) -> Any:
    """Replace `${name.field}`. A string that is nothing else keeps the type of the value."""
    if isinstance(value, dict):
        return {fill(key, names): fill(one, names) for key, one in value.items()}
    if isinstance(value, list):
        return [fill(one, names) for one in value]
    if not isinstance(value, str):
        return value

    def look_up(match: re.Match[str]) -> Any:
        if match[1] in names:
            return names[match[1]]
        name, *fields = match[1].split(".")
        found = names[name]
        for field in fields:
            found = found[int(field) if isinstance(found, list) else field]
        return found

    whole = re.fullmatch(r"\$\{([^}]+)\}", value)
    if whole:
        return look_up(whole)
    return re.sub(r"\$\{([^}]+)\}", lambda match: str(look_up(match)), value)


ABSENT = object()


def check(want: Any, have: Any, at: str) -> None:
    """Fail unless `have` contains `want`. README.md lists the matchers."""
    if isinstance(want, dict) and (special := [key for key in want if key.startswith("$")]):
        for matcher in special:
            if not match_special(matcher, want[matcher], have, at):
                raise Failure(f"{at}: expected {json.dumps(want)}, got {show(have)}")
        want = {key: one for key, one in want.items() if key not in special}
        if not want:
            return
    if isinstance(want, dict) and isinstance(have, dict):
        for key, one in want.items():
            check(one, have.get(key, ABSENT), f"{at}.{key}")
    elif isinstance(want, list) and isinstance(have, list):
        for number, one in enumerate(want):
            if not any(matches(one, other) for other in have):
                raise Failure(f"{at}[{number}]: no item like {json.dumps(one)} in {show(have)}")
        if not want and have:
            raise Failure(f"{at}: expected nothing, got {show(have)}")
    elif isinstance(want, bool) != isinstance(have, bool) or want != have:
        raise Failure(f"{at}: expected {json.dumps(want)}, got {show(have)}")


def match_special(matcher: str, value: Any, have: Any, at: str) -> bool:
    if matcher == "$absent":
        return have is ABSENT
    if matcher == "$any":
        return have is not ABSENT and have is not None
    if matcher == "$contains":
        texts = [str(one).casefold() for one in (value if isinstance(value, list) else [value])]
        return isinstance(have, str) and all(one in have.casefold() for one in texts)
    if matcher == "$length":
        return isinstance(have, list | dict) and len(have) == value
    if matcher != "$exact":
        raise ValueError(f"unknown matcher {matcher}")
    if not isinstance(have, type(value)) or len(have) != len(value):
        return False
    if isinstance(value, dict):
        for key, one in value.items():
            check({"$exact": one} if isinstance(one, dict | list) else one,
                  have.get(key, ABSENT), f"{at}.{key}")  # fmt: skip
    else:
        for number, (one, other) in enumerate(zip(value, have, strict=True)):
            check(one, other, f"{at}[{number}]")
    return True


def matches(want: Any, have: Any) -> bool:
    try:
        check(want, have, "")
    except Failure:
        return False
    return True


def show(value: Any) -> str:
    return "nothing" if value is ABSENT else hide(json.dumps(value, ensure_ascii=False))[:600]


class Snapshot:
    """`tools.json`: the tools, their arguments and the fields of their results."""

    def __init__(self) -> None:
        content = json.loads((HERE / "tools.json").read_text(encoding="utf-8"))
        self.tools, self.shapes = content["tools"], content["shapes"]
        self.seen: dict[str, set[str]] = {name: set() for name in self.tools}

    def check_tools(self, listed: list[Any], admin: bool) -> None:
        have = {one["name"]: one for one in listed}
        want = {name for name, one in self.tools.items() if admin or not one.get("admin")}
        if set(have) != want:
            missing, extra = sorted(want - set(have)), sorted(set(have) - want)
            raise Failure(f"tools: missing {missing}, unexpected {extra}")
        for name in sorted(want):
            arguments = describe_arguments(have[name]["inputSchema"])
            check({"$exact": self.tools[name]["arguments"]}, arguments, f"{name}.arguments")
            hints = have[name].get("annotations") or {}
            wanted = [("read_only", "readOnlyHint", False)]
            if not self.tools[name]["read_only"]:  # The others mean nothing for a tool that reads.
                wanted += [("destructive", "destructiveHint", True)]
                wanted += [("idempotent", "idempotentHint", False)]
            for key, hint, default in wanted:
                check(self.tools[name][key], hints.get(hint, default), f"{name}: {hint}")

    def check_result(self, tool: str, result: dict[str, Any]) -> None:
        fields = self.tools[tool]["result"]
        unknown = sorted(set(result) - set(fields))
        if unknown:
            raise Failure(f"{tool} returned fields that tools.json does not list: {unknown}")
        for name, value in result.items():
            self.seen[tool].add(name)
            shape = set(self.shapes.get(fields[name], ()))
            for row in value if isinstance(value, list) else [value]:
                if shape and isinstance(row, dict) and set(row) - shape:
                    raise Failure(f"{tool}.{name} has unlisted fields: {sorted(set(row) - shape)}")

    def unseen(self) -> list[str]:
        """The result fields that no case has produced."""
        return [
            f"{tool}.{name}"
            for tool, seen in self.seen.items()
            for name in self.tools[tool]["result"]
            if name not in seen
        ]


def describe_arguments(schema: dict[str, Any]) -> dict[str, Any]:
    described = {}
    for name, one in schema["properties"].items():
        described[name] = {"types": types(one, schema)}
        if name in schema.get("required", []):
            described[name]["required"] = True
        else:
            described[name]["default"] = one.get("default")
    return described


def types(schema: dict[str, Any], root: dict[str, Any]) -> list[str]:
    """The JSON types that an argument accepts, for example `["array", "null", "string"]`."""
    if "$ref" in schema:
        schema = root["$defs"][schema["$ref"].rpartition("/")[2]]
    if "anyOf" in schema:
        return sorted({kind for one in schema["anyOf"] for kind in types(one, root)})
    kind = schema.get("type", "any")
    return sorted(kind) if isinstance(kind, list) else [kind]


class Runner:
    def __init__(self, options: argparse.Namespace, vikunja: Vikunja) -> None:
        self.options, self.vikunja, self.snapshot = options, vikunja, Snapshot()
        self.home = tempfile.TemporaryDirectory()

    def server(self, case: dict[str, Any], names: dict[str, Any]) -> Server:
        """Start the server with only the variables named here, those of the case and `--env`."""
        vikunja = self.vikunja
        settings = environment(self.home.name) | {
            "VIKUNJA_URL": vikunja.url,
            "VIKUNJA_TOKEN": vikunja.token(case),
            "VIKUNJA_USERNAME": vikunja.me,
            "VIKUNJA_TZ": "UTC",
        }
        if case.get("admin"):
            settings["VIKUNJA_MCP_ADMIN_TOOLS"] = "true"
        if "config" in case:
            path = Path(self.home.name) / "config.toml"
            path.write_text("\n".join(fill(case["config"], names)), encoding="utf-8")
            settings["VIKUNJA_MCP_CONFIG"] = str(path)
        if case.get("token_file"):
            path = Path(self.home.name) / "token"
            token = settings.pop("VIKUNJA_TOKEN")
            SECRETS.add(token)
            path.write_text(token + "\n", encoding="utf-8")
            settings["VIKUNJA_TOKEN_FILE"] = str(path)
        settings |= dict(one.split("=", 1) for one in self.options.env)
        settings |= {name: str(value) for name, value in fill(case.get("env", {}), names).items()}
        http = case.get("transport", "http" if self.options.http else "stdio") == "http"
        return Server(self.options.command, settings, http)

    def run(self, case: dict[str, Any]) -> None:
        refused = case.get("start") == "refused"
        if refused and case.get("transport") != "http":
            raise Failure('"start": "refused" needs "transport": "http" in the case')
        self.vikunja.clear()
        names = self.vikunja.seed(case.get("board", {}))
        if self.vikunja.fake:
            self.vikunja.control("POST", "projects", {"count": case.get("more_projects", 0)})
            self.vikunja.control("POST", "labels", {"count": case.get("more_labels", 0)})
        before = self.vikunja.state() if case.get("after") == "unchanged" else None
        if self.vikunja.fake:
            self.vikunja.control("POST", "faults", fill(case.get("faults", []), names))
        with self.server(case, names) as server:
            if refused:
                if server.wait_for_port():
                    raise Failure("the server started")
            else:
                server.initialize()
                for number, step in enumerate(case["steps"], 1):
                    if "at_once" in step:
                        self.at_once(case, step, names, f"step {number}: {step['tool']}")
                    else:
                        self.step(server, step, names, f"step {number}")
        if self.vikunja.fake:
            self.check_requests(case, self.vikunja.control("GET", "requests"))
            self.vikunja.control("POST", "faults", [])
        if before is not None:
            check({"$exact": before}, self.vikunja.state(), "the board changed: after")
        elif "after" in case:
            check(fill(case["after"], names), self.vikunja.state(), "after")

    def at_once(
        self, case: dict[str, Any], step: dict[str, Any], names: dict[str, Any], at: str
    ) -> None:
        """Call a tool at the same moment, each time through a server process of its own."""
        with contextlib.ExitStack() as stack, ThreadPoolExecutor() as pool:
            calls = []
            for args in fill(step["at_once"], names):
                server = stack.enter_context(self.server(case, names))
                server.initialize()
                actor = {"actor": self.options.actor} if self.options.actor else {}
                calls.append((server, actor | args))
            results = list(pool.map(lambda one: one[0].call(step["tool"], one[1]), calls))
        for result, failed in results:
            if not failed:
                self.snapshot.check_result(step["tool"], result)
        check(fill(step["expect"], names), [result for result, _ in results], at)

    def step(self, server: Server, step: dict[str, Any], names: dict[str, Any], at: str) -> None:
        if "wait" in step:  # Vikunja orders comments by the time in seconds.
            time.sleep(step["wait"])
            return
        if "later" in step:
            self.vikunja.control("POST", "clock", {"seconds": step["later"]})
            return
        if "api" in step:
            for _ in range(step.get("times", 1)):
                names[step.get("save", "_")] = self.vikunja.api(*fill(step["api"], names))
        elif "http" in step:
            given = fill(step["http"], names)
            headers = {k: v for k, v in (MCP_HEADERS | server.headers | given).items() if v}
            try:
                status = request("POST", server.url, headers, HELLO)[0]
            except OSError as error:
                raise Failure(f"{at}: got no answer: {error}") from error
            if status not in step["status"]:
                raise Failure(f"{at}: answered {status}, expected one of {step['status']}")
        elif "doctor" in step:
            status, report = server.doctor()
            if status:
                raise Failure(f"{at}: doctor exit {status}: {show(report)}")
            check(fill(step["expect"], names), report, f"{at}: doctor")
        elif "mcp" in step:
            answer = server.send(step["mcp"], step.get("params", {}))
            check(fill(step["expect"], names), answer, f"{at}: {step['mcp']}")
        elif "tools" in step:
            self.snapshot.check_tools(server.tools(), step["tools"] == "with admin")
        else:
            self.call(server, step, names, f"{at}: {step['tool']}")

    def call(self, server: Server, step: dict[str, Any], names: dict[str, Any], at: str) -> None:
        args = fill(step.get("args", {}), names)
        if self.options.actor:
            args = {"actor": self.options.actor} | (args or {})
        started = time.monotonic()
        result, failed = server.call(step["tool"], args)
        took = time.monotonic() - started
        if failed != ("error" in step):
            raise Failure(f"{at} {'failed' if failed else 'did not fail'}: {show(result)}")
        if failed:
            for text in step["error"]:
                check({"$contains": fill(text, names)}, result.get("error"), f"{at}: error")
        else:
            self.snapshot.check_result(step["tool"], result)
        check(fill(step.get("expect", {}), names), result, at)
        if took > step.get("within", CALL_SECONDS):
            raise Failure(f"{at} took {took:.1f} s, the limit is {step['within']} s")
        names[step.get("save", "_")] = result

    def check_board(self, case: dict[str, Any], fake: Vikunja) -> None:
        """Compare what this Vikunja and the fake make of the same board."""
        bot = self.vikunja.account.kind == "bot"
        fake.account = Account("bot", "bot-example") if bot else Account("user", fake.me)
        states = []
        for vikunja in (fake, self.vikunja):
            vikunja.clear()
            vikunja.seed(case.get("board", {}))
            state = json.dumps(vikunja.state())
            for name, username in (("me", vikunja.me), ("other", vikunja.other)):
                state = state.replace(json.dumps(username), json.dumps(name))
            states.append(json.loads(state))
            for task in states[-1]["tasks"].values():
                task["assignees"].sort()  # The real usernames can have another order.
        check({"$exact": states[0]}, states[1], "the board differs from the fake")

    @staticmethod
    def check_requests(case: dict[str, Any], log: list[Any]) -> None:
        made = [f"{one['method']} {one['path']}" for one in log]
        if len(made) > case.get("max_requests", len(made)):
            raise Failure(f"{len(made)} requests, the limit is {case['max_requests']}: {made}")
        for path in case.get("not_requested", []):
            if any(one["path"] == path for one in log):
                raise Failure(f"{path} was requested")


def start_fake() -> tuple[subprocess.Popen[str], Vikunja, list[Account]]:
    process = subprocess.Popen(
        [sys.executable, str(HERE / "fake_vikunja.py")],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        encoding="utf-8",
    )
    facts = json.loads(process.stdout.readline())
    vikunja = Vikunja(facts["url"], facts["tokens"]["alex"], "alex", "sam", True)
    return process, vikunja, [Account("user", "alex"), Account("bot", "bot-example")]


def real() -> tuple[Vikunja, list[Account]]:
    given = os.environ
    vikunja = Vikunja(
        given["VIKUNJA_URL"].rstrip("/"),
        given["VIKUNJA_SETUP_TOKEN"],
        given["VIKUNJA_USERNAME"],
        given["VIKUNJA_SECOND_USERNAME"],
        False,
    )
    try:
        found = vikunja.in_use()
        # Only this key tells the server that a reply about its token comes from Vikunja.
        if "permissions" not in vikunja.api("GET", "/token/test"):
            raise SystemExit("Vikunja answers /token/test without the permissions of the token")
    except Failure as failure:
        raise SystemExit(f"Refused: cannot tell whether the account is empty: {failure}") from None
    if found:
        raise SystemExit(f"Refused: the cases would delete what the account has: {found}")
    accounts = [Account("user", vikunja.me, given["VIKUNJA_TOKEN"], vikunja.setup_token)]
    if given.get("VIKUNJA_BOT_TOKEN"):
        names = ("VIKUNJA_BOT_USERNAME", "VIKUNJA_BOT_TOKEN", "VIKUNJA_BOT_ADMIN_TOKEN")
        accounts.append(Account("bot", *(given[one] for one in names)))
    SECRETS.update(token for one in accounts for token in (one.token, one.admin_token) if token)
    return vikunja, accounts


def needs_fake(case: dict[str, Any]) -> bool:
    if any("later" in step for step in case.get("steps", [])):
        return True
    return any(key in case for key in FAKE_ONLY) or "remove" in case.get("permissions", {})


def load(pattern: str) -> list[dict[str, Any]]:
    cases = []
    for path in sorted((HERE / "cases").glob("*.json")):
        for case in json.loads(path.read_text(encoding="utf-8"))["cases"]:
            cases.append({**case, "name": f"{path.stem}: {case['name']}"})
    return [case for case in cases if re.search(pattern, case["name"])]


def main() -> int:
    parser = argparse.ArgumentParser(description="Run the contract cases against an MCP server.")
    parser.add_argument("--real", action="store_true", help="use the Vikunja of the environment")
    parser.add_argument("--http", action="store_true", help="talk to the server over HTTP")
    parser.add_argument("--account", choices=["user", "bot"], help="run for this kind only")
    parser.add_argument("--only", default="", help="run the cases whose name matches this regex")
    parser.add_argument("--actor", help="add this actor to every call that names none")
    parser.add_argument("--env", action="append", default=[], help="NAME=VALUE for the server")
    parser.add_argument("--check-boards", action="store_true", help="compare --real and the fake")
    parser.add_argument("command", nargs="*", help="the command that starts the server")
    options = parser.parse_args()
    for stream in (sys.stdout, sys.stderr):  # A pipe on Windows has a small character set.
        stream.reconfigure(encoding="utf-8", errors="backslashreplace")
    if options.check_boards != (not options.command) or options.check_boards > options.real:
        parser.error("give the command of a server, or --real --check-boards")
    # Nothing is written before `real` has found the account empty.
    given = real() if options.real else None
    process, fake, accounts = start_fake()
    vikunja, accounts = given or (fake, accounts)
    runner, failed, skipped = Runner(options, vikunja), 0, 0
    runs = [
        (account, case)
        for account in accounts
        for case in load(options.only)
        if options.account in (None, account.kind)
        and case.get("account", account.kind) == account.kind
    ]
    try:
        for vikunja.account, case in runs:
            name = f"{vikunja.account.kind}: {case['name']}"
            if not vikunja.fake and not options.check_boards and needs_fake(case):
                skipped += 1
                continue
            try:
                if options.check_boards:
                    runner.check_board(case, fake)
                else:
                    runner.run(case)
            except Failure as failure:
                failed += 1
                print(f"FAIL {name}\n     {hide(str(failure))}", flush=True)
            else:
                print(f"PASS {name}", flush=True)
        vikunja.clear()
    finally:
        process.stdin.close()
        process.wait()
    unseen = runner.snapshot.unseen()
    if unseen and options.command and not options.only and not skipped:
        print(f"No case has produced these result fields: {', '.join(unseen)}")
    print(f"{len(runs) - failed - skipped} passed, {failed} failed, {skipped} skipped")
    return 1 if failed or skipped == len(runs) else 0


if __name__ == "__main__":
    sys.exit(main())
