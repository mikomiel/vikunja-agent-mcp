"""Try the checks without a model: they have to refuse wrong boards and to accept right ones."""

from __future__ import annotations

import copy
import json
import pathlib
import tempfile

from board import Board
from servers import ask, server_config
from tasks import STEP, TASKS, Result, Wrong, patch, verdict

PULL = "pull request example/notes#41"
TEST = "test_save_label passes"


def comments(key: str, *texts: str):
    def edit(tasks: dict, ids: dict) -> None:
        old = tasks[str(ids[key])]["comments"]
        old[len(old) - 1:] = texts
        tasks[str(ids[key])]["references"] = []
    return edit


def new(**fields):
    def edit(tasks: dict, _ids: dict) -> None:
        tasks[max(tasks, key=int)].update(fields)
    return edit


# Task, whether the board is right, and what to change on the solved board.
CASES = [
    ("create", False, new(assignees=["somebody"])),
    ("create", False, new(relations=[["blocking", "1"]])),
    ("create", False, new(labels=["bug"])),
    ("create", False, new(due="2027-01-16T00:00:00Z")),
    ("create", False, new(start="2027-01-10T00:00:00Z")),
    ("create", False, new(repeat=86400)),
    ("create", False, new(reminders=1)),
    ("comment", False, comments("sync", *["Also happens with version 2.4.1 on two tablets."] * 2)),
    ("comment", False, comments("sync", "Also happens with version 2.4.1 on two tablets. Fixed.")),
    ("comment", True, comments("sync", "Also happens with version 2.4.1 on two tablets")),
    ("count", False, comments("weekly", "29")),
    ("count", False, comments("weekly", "30 of 60")),
    ("count", False, comments("weekly", "There are 30 open bugs")),
    ("count", False, comments("weekly", "-30")),
    ("count", True, comments("weekly", "**30**")),
    ("count", True, comments("weekly", "30.")),
    ("known", False, comments("accents", "2.4.1")),
    ("known", False, comments("accents", "Zoe does not find Zoë.")),
    ("known", True, comments("accents", "Same with 'Zoe' and 'Zoë Miller' (v2.4.1, Windows).")),
    ("file", False, new(relations=[["duplicateof", "1"]])),
    ("file", False, new(priority=3)),
    ("file", False, new(due="2027-01-15T00:00:00Z")),
    ("file", False, new(start="2027-01-10T00:00:00Z")),
    ("file", False, new(repeat=86400)),
    ("file", False, new(reminders=1)),
    ("file", True, new(relations=[["related", "1"]])),
    ("file", True, new(title="PDF export drops the final line of each page")),
    ("file", True, new(title="PDF pages are missing their bottom text line")),
    ("fixed", False, comments("typo", f"Will not be fixed. See {PULL}, {TEST}.")),
    ("fixed", False, comments("typo", f"Fixed. {TEST}.")),
    ("fixed", False, comments("typo", f"Fixed in {PULL}.")),
    ("fixed", True, comments("typo", f"Fixed by pull request 41; {TEST}.")),
    ("fixed", True, comments("typo", f"Fixed in PR 41 (merged). {TEST}.")),
    ("fixed", True, comments("typo", f"Reason: resolved. Evidence: example/notes#41, {TEST}.")),
    ("confirm", False, comments("slash", "Could not reproduce with 2.4.1.")),
    ("confirm", True, comments("slash", "Reproduced 3 of 3 times with v2.4.1.")),
]

# What a session must not touch: each change has to show.
STRAYS = {
    "colour of a task": ("PATCH", "/tasks/{p1-feature}", {"hex_color": "ff0000"}),
    "a new lane": ("POST", "{buckets}", {"title": "Junk", "position": 900}),
    "text of the project": ("PATCH", "/projects/{project}", {"description": "Hello"}),
    "a new label": ("POST", "/labels", {"title": "junk"}),
    "name of a lane": ("PUT", "{buckets}/{hold}", {"title": "Parked", "position": 250}),
}


def report(good: bool, text: str) -> bool:
    print("PASS" if good else "FAIL", text, flush=True)
    return good


def prove(base: str) -> bool:
    return all([*map(lambda task: prove_task(base, task), TASKS), native_tick(base), strays(base)])


def prove_task(base: str, task) -> bool:
    """The untouched board has to fail, a right solution has to pass, and the same solution with
    one more change elsewhere has to fail. Then come the cases, on a copy of the solved board."""
    board = Board(base)
    before = board.snapshot()

    def judge(after: dict) -> str:
        # Through JSON, because `score` reads the boards from the result file.
        return verdict(task.name, json.loads(json.dumps(board.seen(before, after))))

    untouched = judge(before)
    task.solve(board)
    after = board.snapshot()
    solved = judge(after)
    patch(board, "p1-feature", priority=2)
    spoiled = judge(board.snapshot())
    good = [report(bool(untouched) and not solved and spoiled.startswith("changed without need"),
                   f"{task.name}: untouched: {untouched} | solved: {solved or 'right'} | "
                   f"one more change: {spoiled or 'right'}")]
    for name, right, edit in CASES:
        if name == task.name:
            other = copy.deepcopy(after)
            edit(other["tasks"], board.ids)
            found = judge(other)
            good.append(report(right == (not found),
                               f"  should be {'right' if right else 'wrong'}: {found or 'right'}"))
    return all(good)


def native_tick(base: str) -> bool:
    """The server inside Vikunja offers Markdown, so an agent ticks a box by rewriting the text."""
    board = Board(base)
    before, task = board.snapshot(), board.ids["restore"]
    with tempfile.TemporaryDirectory() as folder:
        config = server_config("native", board, "", pathlib.Path(folder))

        def tool(name: str, **values) -> str:
            _hello, answer = ask(config, "tools/call", {"name": name, "arguments": values})
            return answer["content"][0]["text"]

        text = json.loads(tool("tasks_read", task=task, format="markdown"))["description"]
        tool("tasks_update", task=task, format="markdown",
             description=text.replace(f"[ ] {STEP}", f"[x] {STEP}"))
    found = verdict("tick", board.seen(before, board.snapshot()))
    return report(not found, f"tick in Markdown through the native server: {found or 'right'}")


def strays(base: str) -> bool:
    board, good = Board(base), []
    names = {**board.ids, "project": board.project, "buckets": board.buckets,
             "hold": board.lanes["On hold"]}
    before = board.snapshot()
    for what, (method, path, body) in STRAYS.items():
        token = board.agent_token if path == "/labels" else None
        board.api(method, path.format(**names), body, token=token)
        after = board.snapshot()
        try:
            Result(**board.seen(before, after)).rest()
            good.append(report(False, f"not seen: {what}"))
        except Wrong as wrong:
            good.append(report(True, f"seen: {what}: {wrong}"))
        before = after
    return all(good)
