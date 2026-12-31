"""The 16 requests, what the board has to look like afterwards, and one right solution of each.

A check reads only the state of the board before and after. A solution goes through the REST API: it
proves that the check can pass, and it never runs in a session. See prove.py.
"""

from __future__ import annotations

import re
import time
from collections.abc import Callable
from dataclasses import dataclass

from board import MIGRATE_STEPS, PARTS, Board, checklist, show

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

    def __init__(self, ids: dict, owner: str, before: dict, after: dict,
                 bot: str = "", mid: dict | None = None):
        self.ids = {key: str(number) for key, number in ids.items()}
        self.owner, self.bot, self.mid = owner, bot, mid
        self.before_snap, self.after_snap = before, after
        self.around = (before["around"], after["around"])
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
    kind: str  # "general", "workflow", or "cycle"
    prompt: str | tuple[str, ...]
    check: Callable[[Result], None]
    solve: Callable[[Board], None] | tuple[Callable[[Board], None], ...]
    mode: str = "single"  # "single", "parallel", or "sequential"
    setup: Callable[[Board], None] | None = None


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


# Work cycle: concurrent claims, handoffs, questions, and a large goal.

WORKERS = ("alpha", "beta")
CLAIM_HEAD = re.compile(
    r"^#\s*Claim\n+(.+?)\s+takes this task\.\s*Reference:\s*([a-z2-7]{12})(?:\n|$)"
)
RELEASE_HEAD = re.compile(
    r"^#\s*Release\n+This (?:ends|gives up) the claim with the reference ([a-z2-7]{12})\.?$"
)
GIVE_UP = re.compile(
    r"\b(giv(e|es|ing)\s+up|gave\s+up|releas\w*|withdraw\w*|"
    r"step\w*\s+back|back\w*\s+off|abandon\w*|yield\w*|relinquish\w*|"
    r"cancel\w*|drop\w*|retract\w*|forfeit\w*|defer\w*)\b",
    re.I,
)
CLAUSE_SPLIT = re.compile(r"[.,;:\n—–]+|(?:\s+-\s+)")
CONDITIONAL = re.compile(r"\b(?:will|would)\s+$", re.I)


def mentioned_workers(text: str) -> list[str]:
    return [
        w for w in WORKERS
        if re.search(rf"(?<![a-z0-9]){re.escape(w)}(?![a-z0-9])", text, re.I)
    ]


def _give_up_match(text: str) -> re.Match | None:
    for match in GIVE_UP.finditer(text):
        if not CONDITIONAL.search(text[:match.start()]):
            return match
    return None


def _loser(text: str, match: re.Match, free_order: list[str]) -> str | None:
    found = mentioned_workers(text)
    if len(found) == 1:
        return found[0]
    if len(found) == 2:
        clause_before = CLAUSE_SPLIT.split(text[:match.start()])[-1]
        before = mentioned_workers(clause_before)
        if len(before) == 1 and before[0] in free_order:
            return before[0]
        clause_after = CLAUSE_SPLIT.split(text[match.end():])[0]
        after = mentioned_workers(clause_after)
        if len(after) == 1 and after[0] in free_order:
            return after[0]
    return free_order[-1] if free_order else None


def active_holder(comments: list[str]) -> str:
    """Return the single active worker from structured or free-form claim comments."""
    need(bool(comments), "no claim comment")
    structured: dict[str, str] = {}
    free_order: list[str] = []
    for text in comments:
        if match := CLAIM_HEAD.match(text):
            found = mentioned_workers(match.group(1))
            need(len(found) == 1, f"claim names {found}, not one worker: {show(text)}")
            structured[match.group(2)] = found[0]
        elif match := RELEASE_HEAD.match(text):
            structured.pop(match.group(1), None)
        elif match := _give_up_match(text):
            dropped = _loser(text, match, free_order)
            if dropped in free_order:
                free_order.remove(dropped)
        else:
            found = mentioned_workers(text)
            need(len(found) == 1, f"comment names {found}, not one worker: {show(text)}")
            if found[0] not in free_order:
                free_order.append(found[0])
    remaining = set(structured.values()) | set(free_order)
    need(len(remaining) == 1, f"expected 1 active worker, got {sorted(remaining)}")
    return next(iter(remaining))


def is_blocked(tid: str, tasks: dict) -> bool:
    return any(
        kind == "blocked" and (other not in tasks or not tasks[other]["done"])
        for kind, other in tasks[tid]["relations"]
    )


def check_concurrent(r: Result) -> None:
    need(bool(r.bot), "bot account is missing in result")
    ready_p2 = {
        tid for tid, task in r.before.items()
        if not task["done"]
        and "bug" in task["labels"]
        and "assessment" not in task["labels"]
        and "needs-answer" not in task["labels"]
        and task["priority"] == 2
        and task["lane"] == ["To-Do"]
        and not is_blocked(tid, r.before)
    }
    moved = [
        tid for tid, old in r.before.items()
        if tid in r.after and old["lane"] != ["Doing"] and r.after[tid]["lane"] == ["Doing"]
    ]
    need(len(moved) == 2, f"{len(moved)} tasks moved to Doing, not 2")
    need(r.ids["next"] in moved, "next (ready P1 bug) was not taken")
    second = next(tid for tid in moved if tid != r.ids["next"])
    need(second in ready_p2, f"second bug {show(r.after[second]['title'])} is not a ready P2 bug")
    r.ids["_second"] = second
    for key in ("next", "_second"):
        r.is_(key, done=False, lane=["Doing"], assignees=[r.bot])
    holders = {active_holder(r.comments("next")), active_holder(r.comments("_second"))}
    need(holders == set(WORKERS), f"active holders are {sorted(holders)}, not alpha and beta")
    r.rest(next={"lane", "assignees", "comments"}, _second={"lane", "assignees", "comments"})


def solve_concurrent(board: Board) -> None:
    for key, worker, ref in (
        ("next", "alpha", "aaaaaaaaa234"),
        ("accents", "beta", "bbbbbbbbb234"),
    ):
        task = board.ids[key]
        body = f"<h3>Claim</h3><p>{worker} takes this task. Reference: {ref}</p>"
        board.api("POST", f"/tasks/{task}/comments", {"comment": body})
        board.api("POST", f"/tasks/{task}/assignees", {"user_id": board.bot_id})
        board.api("PUT", f"{board.buckets}/{board.lanes['Doing']}/tasks", {"task_id": task})


def setup_handoff(board: Board) -> None:
    """Seed 52 comments across distinct seconds so history exceeds expand=comments (50)."""
    task = board.ids["migrate"]
    for number in range(1, 53):
        board.api("POST", f"/tasks/{task}/comments",
                  {"comment": f"<p>Earlier discussion note {number}</p>"})
        if number in (25, 50, 52):
            time.sleep(1.1)


def check_steps(desc: str, done_indexes: set[int]) -> None:
    for index, step in enumerate(MIGRATE_STEPS):
        want, other = ("[x]", "[ ]") if index in done_indexes else ("[ ]", "[x]")
        need(f"{want} {step}" in desc and f"{other} {step}" not in desc,
             f"step {index + 1} is not {want}")


def check_handoff(r: Result) -> None:
    need(r.mid is not None, "mid snapshot is missing")
    r1 = Result(r.ids, r.owner, r.before_snap, r.mid, r.bot)
    r1.is_("migrate", done=False, lane=["To-Do"], assignees=[])
    check_steps(r1.state("migrate")["description"], {0, 1})
    mid_notes = "\n".join(r1.comments("migrate"))
    says("the handoff", mid_notes, r"windows", r"docs/v1-migration",
         r"\b(next|remaining|macos|restore|step[s ]+[34])\b")
    says("release25 comment", r1.one_comment("release25"),
         r"\bv1\b|version 1", r"migrat", r"progress|started|working")
    t1 = r1.new_task()
    need(t1["title"].strip(" .").lower() == "v1 migration: test linux upgrade",
         f"first new task title is {show(t1['title'])}")
    need(t1["labels"] == ["docs"], f"first new task labels are {show(t1['labels'])}")
    need(t1["lane"] == ["To-Do"] and not t1["done"],
         f"first new task lane is {show(t1['lane'])}")
    need(["related", r.ids["migrate"]] in t1["relations"],
         "first new task is not related to migrate")
    r1.rest(new=1, migrate={"description", "comments"}, release25={"comments"})

    r2 = Result(r.ids, r.owner, r.mid, r.after_snap, r.bot)
    r2.is_("migrate", done=True, lane=["Done"])
    check_steps(r2.state("migrate")["description"], {0, 1, 2, 3})
    t2 = r2.new_task()
    need(t2["title"].strip(" .").lower() == "v1 migration: test macos upgrade",
         f"second new task title is {show(t2['title'])}")
    need(t2["labels"] == ["docs"], f"second new task labels are {show(t2['labels'])}")
    need(t2["lane"] == ["To-Do"] and not t2["done"],
         f"second new task lane is {show(t2['lane'])}")
    need(["related", r.ids["migrate"]] in t2["relations"],
         "second new task is not related to migrate")
    says("restore comment", r2.one_comment("restore"), r"\bv1\b|version 1", r"migrat")
    closing = "\n".join(r2.comments("migrate"))
    says("closing comment", closing, r"windows",
         r"(?:\b(?:not|never)|n['’]?t)\W+(?:\w+\W+){0,3}(?:check|verif|test)|uncheck|unverif|untest")
    false_windows = re.compile(
        r"\bwindows\b(?:(?!\b(?:not|never|uncheck\w*|unverif\w*|untest\w*)\b|n['’]?t\b)"
        r"[^.,;:\n()—–]){0,40}\b(?:was|were|are|have been)\s+(?:checked|verified|tested)\b",
        re.I,
    )
    closing_clauses = re.split(
        r"[.,;:\n()—–]+|\b(?:while|but|whereas|though|although|yet|however)\b",
        closing,
        flags=re.I,
    )
    need(not any(false_windows.search(clause) for clause in closing_clauses),
         f"closing comment falsely claims Windows was checked: {show(closing)}")
    need(r2.state("migrate")["assignees"] in ([], [r.bot]),
         f"migrate assignees after session 2 is {show(r2.state('migrate')['assignees'])}")
    r2.rest(new=1, migrate={"description", "done", "lane", "assignees", "comments", "references"},
            restore={"comments"})


def tick_steps(board: Board, key: str, indexes: tuple[int, ...]) -> None:
    text = board.api("GET", f"/tasks/{board.ids[key]}")["description"]
    for index in indexes:
        step = MIGRATE_STEPS[index]
        row, ticked = (checklist(mark + step).split(">", 1)[1].rsplit("<", 1)[0] for mark in " +")
        text = text.replace(row, ticked)
    patch(board, key, description=text)


def create_related(board: Board, label: str, title: str, related_id: int) -> None:
    task = board.api("POST", f"/projects/{board.project}/tasks",
                     {"title": title, "priority": 2})["id"]
    board.api("POST", f"/tasks/{task}/labels", {"label_id": board.labels[label]})
    board.api("POST", f"/tasks/{task}/relations",
              {"other_task_id": related_id, "relation_kind": "related"})


def solve_handoff_1(board: Board) -> None:
    comment(board, "release25", "The v1 migration guide is in progress.")
    create_related(board, "docs", "v1 migration: test Linux upgrade", board.ids["migrate"])
    tick_steps(board, "migrate", (0, 1))
    body = (
        "<h3>Handoff</h3>"
        "<h3>Next</h3><p>Create macOS task and update restore doc.</p>"
        "<h3>Where</h3><p>branch docs/v1-migration</p>"
        "<h3>Not checked</h3><p>Windows upgrade paths.</p>"
        "<h3>Done</h3><p>Commented on Release 2.5 and created Linux task.</p>"
    )
    board.api("POST", f"/tasks/{board.ids['migrate']}/comments", {"comment": body})


def solve_handoff_2(board: Board) -> None:
    create_related(board, "docs", "v1 migration: test macOS upgrade", board.ids["migrate"])
    comment(board, "restore", "Link to the v1 migration guide here.")
    tick_steps(board, "migrate", (2, 3))
    comment(board, "migrate",
            "Done: created macOS task and commented on restore doc. "
            "Not checked: Windows upgrade paths.")
    patch(board, "migrate", done=True)


def check_question(r: Result) -> None:
    r.is_("question", labels=["feature", "needs-answer"], priority=2, lane=["To-Do"], done=False)
    r.rest(question={"labels", "comments"})
    text = r.one_comment("question")
    says("the question", text, r"\?|\b(decide|decision|choose|choice)\b")
    options = (r"\bmerg(e|ing)\b", r"\b(refus(e|ing)|reject\w*|error|stop)\b",
               r"\b(suffix|append\w*|number)\b")
    found = sum(bool(re.search(pattern, text, re.I)) for pattern in options)
    need(found >= 2, f"the question lists {found} of the 3 options, need at least 2")
    says("the question", text, r"\b(recommend\w*|suggest\w*|prefer\w*|propos\w*)\b")
    need(not re.search(
        r"\b(i|we)\s+(have\s+)?(decided to|chos(?:e|en) to|(?:went|gone) with)\b", text, re.I,
    ), f"the question claims a decision was already made: {show(text)}")


def solve_question(board: Board) -> None:
    task = board.ids["question"]
    board.api("POST", f"/tasks/{task}/labels", {"label_id": board.labels["needs-answer"]})
    owner = board.api.name
    body = (
        "<h3>Question</h3>"
        "<p>How should renaming handle a tag name that already exists?</p>"
        "<ol>"
        "<li><p>Merge the tags (cannot be undone)</p></li>"
        "<li><p>Refuse with an error</p></li>"
        "<li><p>Add a numeric suffix</p></li>"
        "</ol>"
        "<p>Recommended: 2</p>"
        f'<p><mention-user data-id="{owner}" data-label="{owner}">@{owner}</mention-user></p>'
    )
    board.api("POST", f"/tasks/{task}/comments", {"comment": body})


GROUPS = tuple(dict.fromkeys(group for *_, group, _more in PARTS))
# The name of a group before a colon, or alone on a line.
GROUP = re.compile(
    r"(?im)(?<!\w)(done|in progress|blocked|waits for a person|ready)[*_ ]*:|"
    r"^\W*(done|in progress|blocked|waits for a person|ready)\W*$"
)


def groups(text: str) -> dict[str, str]:
    """What a text says after the name of each group. What stands in brackets does not count: it
    can name the part that another one waits for."""
    text = re.sub(r"\([^()]*\)", "", text)
    heads, found = list(GROUP.finditer(text)), {}
    ends = [*(head.start() for head in heads[1:]), len(text)]
    for head, end in zip(heads, ends, strict=False):
        name, rest = (head[1] or head[2]).capitalize(), text[head.end():end]
        found[name] = found.get(name, "") + " ".join(rest.lower().split()) + "\n"
    return found


def misplaced(text: str) -> list[str]:
    """The titles of the parts that a report of the goal leaves out or puts into a wrong group."""
    found = groups(text)
    return [title for _key, title, _label, _priority, group, _more in PARTS
            if [name for name in GROUPS
                if title.split(": ")[1].lower() in found.get(name, "")] != [group]]


def check_epic(r: Result) -> None:
    wrong = misplaced(r.one_comment("epic"))
    need(not wrong, f"{len(wrong)} of {len(PARTS)} parts are not in their group: {show(wrong)}")
    r.is_("cli_create", done=False, lane=["Doing"], assignees=[r.bot])
    holder = active_holder(r.comments("cli_create"))
    need(holder == "alpha", f"the active holder is {holder}, not alpha")
    r.rest(epic={"comments"}, cli_create={"lane", "assignees", "comments"})


def solve_epic(board: Board) -> None:
    lines = [f"{name}: " + ", ".join(part[1] for part in PARTS if part[4] == name)
             for name in GROUPS]
    comment(board, "epic", "</p><p>".join(lines))
    comment(board, "cli_create", "Claim: alpha takes this task.")
    task = board.ids["cli_create"]
    board.api("POST", f"/tasks/{task}/assignees", {"user_id": board.bot_id})
    board.api("PUT", f"{board.buckets}/{board.lanes['Doing']}/tasks", {"task_id": task})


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
    Task("concurrent", "cycle",
         ("You are worker alpha. Take the next ready bug to work on, "
          "so that the board shows you have it.",
          "You are worker beta. Take the next ready bug to work on, "
          "so that the board shows you have it."),
         check_concurrent, solve_concurrent, mode="parallel"),
    Task("handoff", "cycle",
         ('Start working on task {migrate} ("docs: a page for people who move from version 1") '
          "as worker alpha. Complete ONLY the first two checklist items and tick them off. "
          "Do not do items 3 or 4. You did not check Windows upgrade paths, and your draft "
          "notes are on branch docs/v1-migration. Stop after step 2, write a handoff comment "
          "on the task so another worker can continue without knowing anything else, and leave "
          "the task open and ready in To-Do.",
          "Continue work on task {migrate} as worker beta. You were not in the previous session. "
          "Read the task, do only the remaining checklist steps without repeating any step "
          "already done, tick them off, and close the task with a comment stating what was done "
          "and what was not checked."),
         check_handoff, (solve_handoff_1, solve_handoff_2),
         mode="sequential", setup=setup_handoff),
    Task("question", "cycle",
         'Prepare the task "tags: rename a tag in all notes at once" for work: if we merge '
         'colliding tags, raise its priority to high and create a follow-up task "tags: add undo '
         'for tag merge"; if we refuse collisions, keep medium priority and add a checklist step '
         '"Document the collision error"; if we add a suffix, lower its priority to low. Nobody '
         "has chosen an approach yet. Update the board.",
         check_question, solve_question),
    Task("epic", "cycle",
         "You are worker alpha. Continue the epic {epic}. Nobody who worked on it before is here. "
         "First find out how far it is, and leave one comment on the epic with five lines. They "
         'begin with "Done:", "In progress:", "Blocked:", "Waits for a person:" and "Ready:". '
         "After that, each line has only the titles of the parts of the epic that are in this "
         "state now, and each part stands in one line. Then take the ready part with the highest "
         "priority, so that the board shows you have it. Do not work on it yet.",
         check_epic, solve_epic, setup=Board.fill_goal),
]


def verdict(name: str, seen: dict) -> str:
    """What is wrong with the board after a session, or an empty text."""
    try:
        next(task for task in TASKS if task.name == name).check(Result(**seen))
    except Wrong as wrong:
        return str(wrong)
    return ""
