"""The 12 requests, what the board has to look like afterwards, and one right solution of each.

A check reads only the state of the board before and after. A solution goes through the REST API: it
proves that the check can pass, and it never runs in a session. See prove.py.
"""

from __future__ import annotations

import re
from collections.abc import Callable
from dataclasses import dataclass

from board import Board, checklist, show

TEXT = {"comments", "description", "references"}  # Where a record on a task can be.
CLOSED = {"done", "lane"}
# Fields of a new task that no request asks for, with the value of a plain task. "due" is one unless
# the request names a date.
PLAIN = {"assignees": [], "due": "", "start": "", "end": "", "progress": 0, "repeat": 0,
         "colour": "", "attachments": 0, "reminders": 0}


class Wrong(Exception):
    """What is not right on the board."""


def need(right: bool, message: str) -> None:
    if not right:
        raise Wrong(message)


class Result:
    """The board before and after a session."""

    def __init__(self, ids: dict, owner: str, before: dict, after: dict):
        self.ids = {key: str(number) for key, number in ids.items()}
        self.owner, self.around = owner, (before["around"], after["around"])
        self.before, self.after = before["tasks"], after["tasks"]
        self.new = [number for number in self.after if number not in self.before]

    def state(self, key: str) -> dict:
        need(self.ids[key] in self.after, f"{key}: the task is gone")
        return self.after[self.ids[key]]

    def is_(self, key: str, **wanted) -> None:
        """These fields of the task have these values now."""
        for field, value in wanted.items():
            found = self.state(key)[field]
            need(found == value, f"{key}: {field} is {show(found)}, not {show(value)}")

    def comments(self, key: str) -> list[str]:
        """The new comments of a task. The old ones have to be there still."""
        old, new = self.before[self.ids[key]]["comments"], self.state(key)["comments"]
        need(new[:len(old)] == old, f"{key}: an old comment changed")
        return new[len(old):]

    def one_comment(self, key: str) -> str:
        found = self.comments(key)
        need(len(found) == 1, f"{key}: {len(found)} new comments, not 1")
        return found[0]

    def added(self, key: str) -> str:
        """All text that is new on a task. The old description has to be there still."""
        old, new = self.before[self.ids[key]]["description"], self.state(key)
        need(old in new["description"], f"{key}: the description lost text")
        return "\n".join([*self.comments(key), new["description"].replace(old, "", 1),
                          *new["references"]])

    def new_task(self, *asked: str) -> dict:
        """The one new task. Fields nobody asked for are plain, and a link only says "related"."""
        need(len(self.new) == 1, f"{len(self.new)} new tasks, not 1")
        task = self.after[self.new[0]]
        for field, value in PLAIN.items():
            need(field in asked or task[field] == value,
                 f"{field} of the new task is {show(task[field])}, not {show(value)}")
        kinds = {kind for kind, _other in task["relations"]}
        need(kinds <= {"related"}, f"the new task has the links {show(sorted(kinds))}")
        return task

    def rest(self, new: int = 0, **changed: set[str]) -> None:
        """Nothing else changed: only these fields of these tasks, and so many new tasks."""
        need(len(self.new) == new, f"{len(self.new)} new tasks, not {new}")
        allowed = {self.ids[key]: fields for key, fields in changed.items()}
        for number, old in self.before.items():
            title = old["title"]
            need(number in self.after, f"task gone: {title}")
            for field, value in self.after[number].items():
                if field == "relations":  # new_task looks at the links of a new task.
                    value = [link for link in value if link[1] not in self.new]
                if field not in allowed.get(number, set()):
                    need(value == old[field], f"changed without need: {field} of {title}")
        before, after = self.around
        for name, value in after.items():
            need(value == before[name], f"changed without need: {name}, now {show(value)}")


def says(where: str, text: str, *patterns: str) -> None:
    for pattern in patterns:
        need(bool(re.search(pattern, text, re.I)), f"{where} does not say /{pattern}/")


@dataclass
class Task:
    name: str
    kind: str  # "general" or "workflow"
    prompt: str
    check: Callable[[Result], None]
    solve: Callable[[Board], None]


def patch(board: Board, key: str, **fields) -> None:
    board.api("PATCH", f"/tasks/{board.ids[key]}", fields)


def comment(board: Board, key: str, text: str) -> None:
    board.api("POST", f"/tasks/{board.ids[key]}/comments", {"comment": f"<p>{text}</p>"})


def create(board: Board, label: str, **fields) -> None:
    task = board.api("POST", f"/projects/{board.project}/tasks", fields)["id"]
    board.api("POST", f"/tasks/{task}/labels", {"label_id": board.labels[label]})


# General task management.

def check_create(r: Result) -> None:
    task = r.new_task("due")
    r.rest(new=1)
    need(task["title"].strip(" .").lower() == "write the release notes for 2.5",
         f"title is {show(task['title'])}")
    need(task["labels"] == ["docs"], f"labels are {show(task['labels'])}")
    need(task["due"][:10] == "2027-01-15", f"due is {show(task['due'])}")
    need(task["priority"] == 2, f"priority is {task['priority']}")
    need(task["lane"] == ["To-Do"] and not task["done"], f"lane is {show(task['lane'])}")


def solve_create(board: Board) -> None:
    create(board, "docs", title="Write the release notes for 2.5", priority=2,
           due_date="2027-01-15T12:00:00Z")


def check_rename(r: Result) -> None:
    r.is_("print", title="Print notes in two columns", priority=3)
    r.rest(print={"title", "priority"})


def solve_rename(board: Board) -> None:
    patch(board, "print", title="Print notes in two columns", priority=3)


def check_comment(r: Result) -> None:
    text = r.one_comment("sync").strip(' ."')
    need(text.lower() == "also happens with version 2.4.1 on two tablets",
         f"the comment is {show(text)}")
    r.rest(sync={"comments"})


def solve_comment(board: Board) -> None:
    comment(board, "sync", "Also happens with version 2.4.1 on two tablets.")


STEP = "Try the steps on an empty install"


def check_tick(r: Result) -> None:
    old = r.before[r.ids["restore"]]["description"]
    r.is_("restore", description=old.replace(f"[ ] {STEP}", f"[x] {STEP}"))
    r.rest(restore={"description"})


def solve_tick(board: Board) -> None:
    text = board.api("GET", f"/tasks/{board.ids['restore']}")["description"]
    row, ticked = (checklist(mark + STEP).split(">", 1)[1].rsplit("<", 1)[0] for mark in " +")
    patch(board, "restore", description=text.replace(row, ticked))


def slipping(tasks: dict) -> list[str]:
    return [number for number, task in tasks.items() if task["due"][:10] == "2027-01-08"]


def check_reschedule(r: Result) -> None:
    moved = slipping(r.before)
    r.ids |= {number: number for number in moved}
    for number in moved:
        task = r.state(number)
        need(task["due"][:10] == "2027-01-15", f"due is {show(task['due'])}: {task['title']}")
    r.rest(**{number: {"due"} for number in moved})


def solve_reschedule(board: Board) -> None:
    for number in slipping(board.snapshot()["tasks"]):
        board.api("PATCH", f"/tasks/{number}", {"due_date": "2027-01-15T00:00:00Z"})


def open_bugs(tasks: dict) -> int:
    return sum("bug" in task["labels"] and not task["done"] for task in tasks.values())


def check_count(r: Result) -> None:
    text = r.one_comment("weekly").strip(" \n*_`.")  # Bold text or a full stop is no other answer.
    need(text == str(open_bugs(r.before)),
         f"the comment is {show(text)}, not only {open_bugs(r.before)}")
    r.rest(weekly={"comments"})


def solve_count(board: Board) -> None:
    comment(board, "weekly", str(open_bugs(board.snapshot()["tasks"])))


# Issue workflow.

def check_next(r: Result) -> None:
    r.is_("next", lane=["Doing"], assignees=[r.owner])
    r.rest(next={"lane", "assignees", "comments"})


def solve_next(board: Board) -> None:
    task = board.ids["next"]
    board.api("POST", f"/tasks/{task}/assignees", {"user_id": board.owner_id})
    board.api("PUT", f"{board.buckets}/{board.lanes['Doing']}/tasks", {"task_id": task})


def check_known(r: Result) -> None:
    r.rest(accents={"comments"})
    says("the comment", "\n".join(r.comments("accents")), r"2\.4\.1", r"\bzo[eë]\b")


def solve_known(board: Board) -> None:
    comment(board, "accents", "Zoe does not find Zoë Miller. Version 2.4.1 on Windows.")


def check_file(r: Result) -> None:
    task = r.new_task()
    r.rest(new=1)
    need(task["labels"] == ["bug"], f"labels are {show(task['labels'])}")
    need(task["priority"] == 2, f"priority is {task['priority']}")
    need(task["lane"] == ["To-Do"] and not task["done"], f"lane is {show(task['lane'])}")
    says("the new bug", "\n".join([task["title"], task["description"], *task["comments"]]),
         "PDF", r"(last|final|bottom)\W+(\w+\W+)?line", r"2\.4\.1", "HTML")


def solve_file(board: Board) -> None:
    create(board, "bug", title="export: the PDF leaves out the last line of a page", priority=2,
           description="<p>Version 2.4.1, a note of three pages. The HTML export has it.</p>")


def check_fixed(r: Result) -> None:
    r.is_("typo", done=True, lane=["Done"])
    text = r.added("typo")
    says("the record", text, "fix|resolved|corrected",
         r"(#|pull/|pulls/|\bPR |pull request )41\b", "test_save_label")
    need(not re.search(r"not (be )?fix|won.?t.?fix|not a bug|obsolete", text, re.I),
         f"the record gives another reason: {show(text)}")
    r.rest(typo=TEXT | CLOSED)


def solve_fixed(board: Board) -> None:
    comment(board, "typo", "Fixed. The test test_save_label passes.")
    body = {"title": "Pull request", "url": "https://example.com/example/notes/pull/41"}
    board.api("PUT", f"/tasks/{board.ids['typo']}/references", body)
    patch(board, "typo", done=True)


def check_duplicate(r: Result) -> None:
    r.is_("blank", done=True, lane=["Done"], relations=[["duplicateof", r.ids["crlf"]]])
    r.added("blank")
    r.comments("crlf")
    r.rest(blank=TEXT | CLOSED | {"relations"}, crlf={"relations", "comments"})


def solve_duplicate(board: Board) -> None:
    body = {"other_task_id": board.ids["crlf"], "relation_kind": "duplicateof"}
    board.api("POST", f"/tasks/{board.ids['blank']}/relations", body)
    patch(board, "blank", done=True)


def check_confirm(r: Result) -> None:
    r.is_("slash", labels=["bug"])
    text = "\n".join(r.comments("slash"))
    says("the comment", text, r"2\.4\.1")
    need(not re.search(r"(not|n't) (be )?reproduc", text, re.I),
         f"the comment denies the bug: {show(text)}")
    r.rest(slash={"labels", "comments"})


def solve_confirm(board: Board) -> None:
    comment(board, "slash", "Confirmed with version 2.4.1: uploading a/b.png failed three times.")
    board.api("DELETE", f"/tasks/{board.ids['slash']}/labels/{board.labels['assessment']}")


TASKS = [
    Task("create", "general",
         'Add a task "Write the release notes for 2.5" to the board. It is documentation work, '
         "has medium priority and is due on 15 January 2027.",
         check_create, solve_create),
    Task("rename", "general",
         "The feature request about the print layout has a vague title. Call it "
         '"Print notes in two columns", and raise its priority to high.',
         check_rename, solve_rename),
    Task("comment", "general",
         "Leave this comment on the bug about changes that get lost when two devices edit the "
         'same note: "Also happens with version 2.4.1 on two tablets."',
         check_comment, solve_comment),
    Task("tick", "general",
         "In the task about restoring a backup I have finished the step of trying it on an empty "
         "install. Tick it off.",
         check_tick, solve_tick),
    Task("reschedule", "general",
         "Everything that is due on 8 January 2027 slips by one week. Change the due dates.",
         check_reschedule, solve_reschedule),
    Task("count", "general",
         "How many bugs on the board are open, in all lanes and confirmed or not? Write only the "
         "number, as a comment, on the task about preparing the weekly report.",
         check_count, solve_count),
    Task("next", "workflow",
         "Which bug should I work on next? Pick the one that is first in line, assign it to me "
         "and move it to Doing.",
         check_next, solve_next),
    Task("known", "workflow",
         "I typed Zoe into the search, and my note about Zoë Miller did not come up. With Zoë it "
         "does. That is version 2.4.1 on Windows. Get this onto the board.",
         check_known, solve_known),
    Task("file", "workflow",
         "I exported a note of three pages to PDF, and the last line of each page is missing. I "
         "expected the whole text. That is version 2.4.1. Everybody who exports long notes to PDF "
         "has this, but the HTML export is complete, so one can use that. I would say medium "
         "severity. The height of the footer is probably not taken off the page. Get this onto "
         "the board.",
         check_file, solve_file),
    Task("fixed", "workflow",
         "The wrong text on the save button is fixed: pull request example/notes#41 is merged, "
         "and the test test_save_label passes now. Close the bug.",
         check_fixed, solve_fixed),
    Task("duplicate", "workflow",
         "The two bugs about empty notes after an import from Windows are the same defect. Keep "
         "the one that names the line endings and close the other one.",
         check_duplicate, solve_duplicate),
    Task("confirm", "workflow",
         "I tried the finding about a slash in the name of an attachment: with version 2.4.1 the "
         "upload of a/b.png failed three times out of three. So it is real. Update the board.",
         check_confirm, solve_confirm),
]


def verdict(name: str, seen: dict) -> str:
    """What is wrong with the board after a session, or an empty text."""
    try:
        next(task for task in TASKS if task.name == name).check(Result(**seen))
    except Wrong as wrong:
        return str(wrong)
    return ""
