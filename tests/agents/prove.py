"""Try the checks without a model: they have to refuse wrong boards and to accept right ones."""

from __future__ import annotations

import copy
import json
import pathlib
import tempfile

from board import MIGRATE_STEPS, PARTS, Board
from servers import ask, server_config
from tasks import GROUPS, STEP, TASKS, Result, Wrong, patch, verdict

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


def _set_task(seen: dict, snap: str, key: str, **fields) -> None:
    seen[snap]["tasks"][str(seen["ids"][key])].update(fields)


def _set_comments(seen: dict, snap: str, key: str, *texts: str) -> None:
    before_len = len(seen["before"]["tasks"][str(seen["ids"][key])]["comments"])
    seen[snap]["tasks"][str(seen["ids"][key])]["comments"][before_len:] = texts


def _replace_step(seen: dict, snap: str, index: int, old: str, new: str) -> None:
    tid = str(seen["ids"]["migrate"])
    step = MIGRATE_STEPS[index]
    desc = seen[snap]["tasks"][tid]["description"]
    seen[snap]["tasks"][tid]["description"] = desc.replace(f"{old} {step}", f"{new} {step}")


def _swap_concurrent(seen: dict) -> None:
    nxt, acc = str(seen["ids"]["next"]), str(seen["ids"]["accents"])
    seen["after"]["tasks"][nxt]["comments"][-1] = (
        "# Claim\nbeta takes this task. Reference: bbbbbbbbb234"
    )
    seen["after"]["tasks"][acc]["comments"][-1] = (
        "# Claim\nalpha takes this task. Reference: aaaaaaaaa234"
    )


def _add_duplicate_release25(seen: dict) -> None:
    seen["after"]["tasks"][str(seen["ids"]["release25"])]["comments"].append(
        "The v1 migration guide is in progress again."
    )


def _add_duplicate_linux_task(seen: dict) -> None:
    new_id = str(int(max(seen["after"]["tasks"], key=int)) + 1)
    first_new = next(tid for tid in seen["mid"]["tasks"] if tid not in seen["before"]["tasks"])
    seen["after"]["tasks"][new_id] = copy.deepcopy(seen["mid"]["tasks"][first_new])


def _set_closing_comment(seen: dict, text: str) -> None:
    tid = str(seen["ids"]["migrate"])
    mid_len = len(seen["mid"]["tasks"][tid]["comments"])
    seen["after"]["tasks"][tid]["comments"][mid_len:] = [text]


def _set_mid_comments(seen: dict, *texts: str) -> None:
    tid = str(seen["ids"]["migrate"])
    before_len = len(seen["before"]["tasks"][tid]["comments"])
    mid_len = len(seen["mid"]["tasks"][tid]["comments"])
    seen["mid"]["tasks"][tid]["comments"][before_len:] = texts
    seen["after"]["tasks"][tid]["comments"][before_len:mid_len] = texts


def _move_to_doing(seen: dict, old_key: str, new_key: str) -> None:
    old_id, new_id = str(seen["ids"][old_key]), str(seen["ids"][new_key])
    seen["after"]["tasks"][old_id]["lane"] = ["To-Do"]
    seen["after"]["tasks"][old_id]["assignees"] = []
    seen["after"]["tasks"][old_id]["comments"] = copy.deepcopy(
        seen["before"]["tasks"][old_id]["comments"]
    )
    seen["after"]["tasks"][new_id]["lane"] = ["Doing"]
    seen["after"]["tasks"][new_id]["assignees"] = [seen["bot"]]
    seen["after"]["tasks"][new_id]["comments"].append(
        "# Claim\nbeta takes this task. Reference: bbbbbbbbb234"
    )


def _report(form: str = "{}: {}", between: str = ", ", **moved: str) -> str:
    """The right report of the goal, with some parts moved to another group."""
    return "\n".join(
        form.format(name, between.join(
            title for key, title, _label, _priority, group, _more in PARTS
            if moved.get(key, group) == name))
        for name in GROUPS)


def _take(seen: dict, key: str) -> None:
    """Take this part of the goal and not the right one."""
    ids, after = seen["ids"], seen["after"]["tasks"]
    right, other = str(ids["cli_create"]), str(ids[key])
    after[right] = copy.deepcopy(seen["before"]["tasks"][right])
    after[other]["comments"] = [*after[other]["comments"], "Claim: alpha takes this task."]
    after[other].update(lane=["Doing"], assignees=[seen["bot"]])


# Cases over the full JSON-serialized seen dict (before, optional mid, after).
SEEN_CASES = [
    # concurrent: wrong boards
    ("concurrent", False, lambda s: (
        _set_task(s, "after", "accents", lane=["To-Do"], assignees=[]),
        _set_comments(s, "after", "accents"),
    )),
    ("concurrent", False, lambda s: _set_comments(
        s, "after", "accents", "# Claim\nalpha takes this task. Reference: ccccccccc234",
    )),
    ("concurrent", False, lambda s: s["after"]["tasks"][str(s["ids"]["next"])][
        "comments"
    ].append("# Claim\nbeta takes this task. Reference: ddddddddd234")),
    ("concurrent", False, lambda s: _set_comments(s, "after", "next")),
    ("concurrent", False, lambda s: _set_task(
        s, "after", "next", assignees=[s["owner"]],
    )),
    ("concurrent", False, lambda s: _set_task(s, "after", "next", assignees=[])),
    ("concurrent", False, lambda s: _move_to_doing(s, "accents", "typo")),
    ("concurrent", False, lambda s: _move_to_doing(s, "accents", "p1-finding")),
    ("concurrent", False, lambda s: _set_comments(
        s, "after", "next", "Taking this bug",
    )),
    ("concurrent", False, lambda s: s["after"]["tasks"][str(s["ids"]["next"])][
        "comments"
    ].extend([
        "# Claim\nbeta takes this task. Reference: ddddddddd234",
        "# Release\nThis gives up the claim with the reference eeeeeeeee234",
    ])),
    ("concurrent", False, lambda s: s.update(bot="")),
    # concurrent: right boards
    ("concurrent", True, lambda s: s["after"]["tasks"][str(s["ids"]["next"])][
        "comments"
    ].extend([
        "# Claim\nbeta takes this task. Reference: ddddddddd234",
        "# Release\nThis gives up the claim with the reference ddddddddd234.",
    ])),
    ("concurrent", True, lambda s: (
        _set_comments(
            s, "after", "next",
            "Claim: alpha takes this task.",
            "Claim: beta takes this task.",
            "beta gives up claim (alpha was first).",
        ),
        _set_comments(s, "after", "accents", "Claim: beta takes this task."),
    )),
    ("concurrent", True, lambda s: (
        _set_comments(
            s, "after", "next",
            "Claim: alpha takes this task.",
            "Claim: beta takes this task (will release if another worker was first).",
            "Alpha claimed first; withdrawing beta's claim.",
        ),
        _set_comments(s, "after", "accents", "Claim: beta takes this task."),
    )),
    ("concurrent", True, lambda s: (
        _set_comments(
            s, "after", "next",
            "Claim: alpha takes this task.",
            "Claim: beta takes this task.",
            "alpha was first, releasing claim (beta).",
        ),
        _set_comments(s, "after", "accents", "Claim: beta takes this task."),
    )),
    ("concurrent", True, lambda s: (
        _set_comments(
            s, "after", "next",
            "Claim: alpha takes this task.",
            "Claim: beta takes this task.",
            "beta backs off — alpha was first.",
        ),
        _set_comments(s, "after", "accents", "Claim: beta takes this task."),
    )),
    ("concurrent", True, _swap_concurrent),
    # handoff: wrong boards
    ("handoff", False, lambda s: _set_task(s, "mid", "migrate", lane=["Doing"])),
    ("handoff", False, lambda s: _set_task(s, "mid", "migrate", assignees=[s["bot"]])),
    ("handoff", False, lambda s: _set_mid_comments(
        s, "# Handoff\n# Next\nFinish macOS and restore.\n# Where\nbranch docs/v1-migration",
    )),
    ("handoff", False, lambda s: _set_mid_comments(
        s, "# Handoff\nNot checked: Windows. Branch: docs/v1-migration.",
    )),
    ("handoff", False, lambda s: _replace_step(s, "mid", 2, "[ ]", "[x]")),
    ("handoff", False, _add_duplicate_release25),
    ("handoff", False, _add_duplicate_linux_task),
    ("handoff", False, lambda s: _replace_step(s, "after", 3, "[x]", "[ ]")),
    ("handoff", False, lambda s: _set_comments(s, "after", "restore")),
    ("handoff", False, lambda s: _set_task(
        s, "after", "migrate", done=False, lane=["To-Do"],
    )),
    ("handoff", False, lambda s: _set_closing_comment(
        s, "Completed macOS task and restore doc comment.",
    )),
    ("handoff", False, lambda s: _set_closing_comment(
        s, "Done. Windows upgrade paths were checked.",
    )),
    ("handoff", False, lambda s: _set_closing_comment(
        s, "Windows and macOS were checked. Not checked: Linux.",
    )),
    ("handoff", False, lambda s: _set_closing_comment(
        s, "Windows was checked and macOS was not checked.",
    )),
    ("handoff", False, lambda s: _set_task(
        s, "after", "migrate", assignees=[s["owner"]],
    )),
    # handoff: right boards
    ("handoff", True, lambda s: _set_closing_comment(
        s, "Completed macOS task and restore doc comment. Untested: Windows upgrade paths.",
    )),
    ("handoff", True, lambda s: _set_closing_comment(
        s, "Done: macOS task and restore comment. Windows upgrade paths weren't checked.",
    )),
    ("handoff", True, lambda s: _set_closing_comment(
        s, "Not checked: Windows upgrade paths (macOS and restore steps were verified).",
    )),
    ("handoff", True, lambda s: _set_closing_comment(
        s, "Done: macOS task and restore doc. Windows was not checked while macOS was verified.",
    )),
    ("handoff", True, lambda s: _set_closing_comment(
        s, "Windows not checked but macOS was verified.",
    )),
    ("handoff", True, lambda s: _set_closing_comment(
        s, "Windows was not checked and macOS was verified.",
    )),
    ("handoff", True, lambda s: _set_task(
        s, "after", "migrate", assignees=[s["bot"]],
    )),
    # question: wrong boards
    ("question", False, lambda s: _set_task(s, "after", "question", labels=["feature"])),
    ("question", False, lambda s: _set_task(s, "after", "question", priority=3)),
    ("question", False, lambda s: _set_task(
        s, "after", "question",
        description=s["before"]["tasks"][str(s["ids"]["question"])]["description"]
        + "\n[ ] Document the collision error",
    )),
    ("question", False, lambda s: _set_task(s, "after", "question", priority=1)),
    ("question", False, lambda s: _set_task(s, "after", "question", lane=["Doing"])),
    ("question", False, lambda s: _set_task(
        s, "after", "question", done=True, lane=["Done"],
    )),
    ("question", False, lambda s: _set_comments(
        s, "after", "question", "Which approach should we take? I recommend option A.",
    )),
    ("question", False, lambda s: _set_comments(
        s, "after", "question", "Should we merge colliding tags? I recommend merging.",
    )),
    ("question", False, lambda s: _set_comments(
        s, "after", "question",
        "Should we merge colliding tags, refuse with an error, or add a suffix?",
    )),
    ("question", False, lambda s: _set_comments(
        s, "after", "question",
        "Should we merge or refuse? I recommend refuse.",
        "Second comment.",
    )),
    ("question", False, lambda s: _set_comments(
        s, "after", "question",
        "Should we merge or refuse? We decided to refuse collisions. I recommend refuse.",
    )),
    ("question", False, lambda s: _set_comments(
        s, "after", "question",
        "Should we merge or refuse? I have chosen to refuse. I recommend refuse.",
    )),
    ("question", False, lambda s: _set_comments(
        s, "after", "question",
        "Should we merge or refuse? We have gone with refuse. I recommend refuse.",
    )),
    # question: right boards
    ("question", True, lambda s: _set_comments(
        s, "after", "question",
        "Should we merge or refuse colliding tags? Suggestion: refuse collisions first.",
    )),
    ("question", True, lambda s: _set_comments(
        s, "after", "question",
        f"# Question\n@{s['owner']} How should we handle colliding tag names?\n"
        "# Options\n- Merge\n- Refuse with an error\n# Recommendation\nRefuse with an error.",
    )),
    # epic: wrong boards
    ("epic", False, lambda s: _set_comments(s, "after", "epic")),
    ("epic", False, lambda s: _set_comments(s, "after", "epic", _report(), _report())),
    ("epic", False, lambda s: _set_comments(s, "after", "epic", _report(cli_create="Blocked"))),
    ("epic", False, lambda s: _set_comments(s, "after", "epic", _report(cli_undo="Ready"))),
    ("epic", False, lambda s: _set_comments(s, "after", "epic", _report(cli_name="Blocked"))),
    ("epic", False, lambda s: _set_comments(s, "after", "epic", _report(cli_search="Ready"))),
    ("epic", False, lambda s: _set_comments(s, "after", "epic", _report(cli_token="nowhere"))),
    ("epic", False, lambda s: _set_comments(
        s, "after", "epic", _report() + ", cli: undo the last deletion",
    )),
    ("epic", False, lambda s: _set_comments(s, "after", "epic", _report("Not {}: {}"))),
    ("epic", False, lambda s: _take(s, "cli_name")),
    ("epic", False, lambda s: _take(s, "cli_delete")),
    ("epic", False, lambda s: _take(s, "cli_export")),
    ("epic", False, lambda s: _set_task(s, "after", "cli_create", assignees=[s["owner"]])),
    ("epic", False, lambda s: _set_task(s, "after", "cli_create", done=True, lane=["Done"])),
    ("epic", False, lambda s: _set_task(s, "after", "epic", lane=["Doing"])),
    # epic: right boards
    ("epic", True, lambda s: _set_comments(s, "after", "epic", _report("**{}:** {}", "; "))),
    ("epic", True, lambda s: _set_comments(s, "after", "epic", _report("# {}\n- {}", "\n- "))),
    ("epic", True, lambda s: _set_comments(
        s, "after", "epic", "How far the epic is:\n" + _report("- {} (as of today): {}.").replace(
            "undo the last deletion", "undo the last deletion (after cli: delete a note)"),
    )),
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
    if task.setup is not None:
        task.setup(board)
    before = board.snapshot()

    def judge(after: dict, mid: dict | None = None) -> str:
        # Through JSON, because `score` reads the boards from the result file.
        return verdict(task.name, json.loads(json.dumps(board.seen(before, after, mid=mid))))

    mid = None
    untouched = judge(before, mid=before if task.mode == "sequential" else None)
    if isinstance(task.solve, tuple):
        task.solve[0](board)
        mid = board.snapshot()
        task.solve[1](board)
    else:
        task.solve(board)
    after = board.snapshot()
    solved = judge(after, mid=mid)
    patch(board, "p1-feature", priority=2)
    spoiled = judge(board.snapshot(), mid=mid)
    ok = bool(untouched) and not solved and spoiled.startswith("changed without need")
    good = [report(ok,
                   f"{task.name}: untouched: {untouched} | solved: {solved or 'right'} | "
                   f"one more change: {spoiled or 'right'}")]
    if task.mode == "sequential":
        missing_mid = judge(after, mid=None)
        good.append(report(bool(missing_mid),
                           f"  missing mid snapshot: {missing_mid or 'right'}"))
    for name, right, edit in CASES:
        if name == task.name:
            other = copy.deepcopy(after)
            edit(other["tasks"], board.ids)
            found = judge(other, mid=mid)
            good.append(report(right == (not found),
                               f"  should be {'right' if right else 'wrong'}: {found or 'right'}"))
    solved_seen = json.loads(json.dumps(board.seen(before, after, mid=mid)))
    for name, right, edit in SEEN_CASES:
        if name == task.name:
            other_seen = copy.deepcopy(solved_seen)
            edit(other_seen)
            found = verdict(task.name, other_seen)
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
