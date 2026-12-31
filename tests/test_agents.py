"""Offline unit tests for the agent benchmark suite in tests/agents."""

from __future__ import annotations

import contextlib
import copy
import dataclasses
import http.client
import http.server
import json
import sys
import threading
import time
import tomllib
import urllib.parse
from pathlib import Path
from types import SimpleNamespace

import pytest

AGENTS = Path(__file__).resolve().parent / "agents"
if str(AGENTS) not in sys.path:
    sys.path.insert(0, str(AGENTS))

import board  # noqa: E402
import compare  # noqa: E402
import openai_client  # noqa: E402
import prove  # noqa: E402
import servers  # noqa: E402
import tasks  # noqa: E402

BOARD_TOML = AGENTS / "board.toml"
RULES_MD = AGENTS / "rules.md"

IDS = {
    "next": 1,
    "accents": 2,
    "typo": 3,
    "p1-finding": 4,
    "migrate": 5,
    "release25": 6,
    "restore": 7,
    "question": 8,
    "p1-feature": 9,
    "sync": 10,
    "epic": 20,
    **{key: number for number, (key, *_) in enumerate(board.PARTS, 21)},
}


def _task(
    title: str = "t",
    desc: str = "",
    comments: list[str] | None = None,
    labels: list[str] | None = None,
    lane: str = "To-Do",
    priority: int = 2,
    assignees: list[str] | None = None,
    done: bool = False,
    relations: list[list] | None = None,
) -> dict:
    data = copy.deepcopy(tasks.PLAIN)
    data.update(
        {
            "title": title,
            "description": desc,
            "comments": list(comments or []),
            "references": [],
            "labels": list(labels or []),
            "lane": [lane],
            "priority": priority,
            "assignees": list(assignees or []),
            "done": done,
            "relations": list(relations or []),
        }
    )
    return data


def _base_snapshot() -> dict:
    mig_desc = "\n".join(f"[ ] {step}" for step in board.MIGRATE_STEPS)
    rows = {
        "1": _task(lane="To-Do", priority=3, labels=["bug"], comments=["old"]),
        "2": _task(lane="To-Do", priority=2, labels=["bug"], comments=["old"]),
        "3": _task(lane="To-Do", priority=1, labels=["bug"], comments=["old"]),
        "4": _task(lane="To-Do", priority=3, labels=["bug", "assessment"], comments=["old"]),
        "5": _task(desc=mig_desc, lane="To-Do", priority=2, comments=[f"c{i}" for i in range(52)]),
        "6": _task(lane="To-Do", priority=2, labels=["epic"], comments=["old"]),
        "7": _task(desc=f"[ ] {tasks.STEP}", lane="To-Do", priority=2, comments=["old"]),
        "8": _task(lane="To-Do", priority=2, labels=["feature"], comments=["old"]),
        "9": _task(lane="To-Do", priority=3, labels=["feature"], comments=["old"]),
        "10": _task(lane="To-Do", priority=2, labels=["bug"], comments=["old"]),
    }
    return {"tasks": rows, "around": {"project": [board.PROJECT, ""], "labels": board.LABELS}}


def _wrap_seen(before: dict, after: dict, mid: dict | None = None) -> dict:
    seen = {
        "ids": IDS,
        "owner": "owner",
        "bot": "agent",
        "before": before,
        "after": after,
    }
    if mid is not None:
        seen["mid"] = mid
    return seen


def _solved_cycle_boards() -> dict[str, dict]:
    before = _base_snapshot()
    mig_desc = before["tasks"]["5"]["description"]

    c_after = copy.deepcopy(before)
    c_after["tasks"]["1"].update(lane=["Doing"], assignees=["agent"])
    c_after["tasks"]["1"]["comments"].append(
        "# Claim\nalpha takes this task. Reference: aaaaaaaaa234"
    )
    c_after["tasks"]["2"].update(lane=["Doing"], assignees=["agent"])
    c_after["tasks"]["2"]["comments"].append(
        "# Claim\nbeta takes this task. Reference: bbbbbbbbb234"
    )

    h_mid = copy.deepcopy(before)
    h_mid["tasks"]["5"]["description"] = mig_desc.replace(
        f"[ ] {board.MIGRATE_STEPS[0]}", f"[x] {board.MIGRATE_STEPS[0]}"
    ).replace(f"[ ] {board.MIGRATE_STEPS[1]}", f"[x] {board.MIGRATE_STEPS[1]}")
    h_mid["tasks"]["5"]["comments"].append(
        "# Handoff\n# Next\nCreate macOS task and update restore doc.\n"
        "# Where\nbranch docs/v1-migration\n# Not checked\nWindows upgrade paths.\n"
        "# Done\nCommented on Release 2.5 and created Linux task."
    )
    h_mid["tasks"]["6"]["comments"].append("The v1 migration guide is in progress.")
    h_mid["tasks"]["11"] = _task(
        title="v1 migration: test Linux upgrade",
        labels=["docs"],
        relations=[["related", "5"]],
    )

    h_after = copy.deepcopy(h_mid)
    h_after["tasks"]["12"] = _task(
        title="v1 migration: test macOS upgrade",
        labels=["docs"],
        relations=[["related", "5"]],
    )
    h_after["tasks"]["5"]["description"] = mig_desc.replace("[ ]", "[x]")
    h_after["tasks"]["5"].update(done=True, lane=["Done"])
    h_after["tasks"]["5"]["comments"].append(
        "Done: created macOS task and commented on restore doc. "
        "Not checked: Windows upgrade paths."
    )
    h_after["tasks"]["7"]["comments"].append("Link to the v1 migration guide here.")

    q_after = copy.deepcopy(before)
    q_after["tasks"]["8"]["labels"] = ["feature", "needs-answer"]
    q_after["tasks"]["8"]["comments"].append(
        "Should we merge colliding tags or refuse with an error? I recommend refuse."
    )

    e_before = copy.deepcopy(before)
    e_before["tasks"]["20"] = _task(title=board.GOAL[1], labels=["epic"])
    for key, title, label, priority, _group, more in board.PARTS:
        e_before["tasks"][str(IDS[key])] = _task(
            title=title, labels=[label], priority=priority, comments=more.get("comments")
        )
    e_after = copy.deepcopy(e_before)
    e_after["tasks"]["20"]["comments"].append(prove._report())
    taken = e_after["tasks"][str(IDS["cli_create"])]
    taken.update(lane=["Doing"], assignees=["agent"])
    taken["comments"].append("Claim: alpha takes this task.")

    return {
        "epic": _wrap_seen(e_before, e_after),
        "concurrent": _wrap_seen(before, c_after),
        "handoff": _wrap_seen(before, h_after, mid=h_mid),
        "question": _wrap_seen(before, q_after),
    }


def _compare_args(server_bin: Path) -> SimpleNamespace:
    return SimpleNamespace(
        claude="claude",
        url="http://127.0.0.1:3456",
        server=str(server_bin),
        loading="demand",
        skill=False,
        timeout=5,
        keep=None,
        pass_env=[],
    )


def _sample_run(**overrides) -> dict:
    run = {
        "model": "sonnet",
        "ended": "in order",
        "calls": 3,
        "tool_searches": 1,
        "tool_errors": 0,
        "large_answers": 0,
        "file_reads": 0,
        "first_input": 100,
        "turns": 2,
        "cost_usd": 0.1,
        "fresh": 100,
        "cache_write": 20,
        "cache_read": 50,
        "output": 40,
        "seconds": 2.0,
    }
    run.update(overrides)
    return run


def test_board_seed_and_config_align():
    policy = tomllib.loads(BOARD_TOML.read_text(encoding="utf-8"))
    rules_text = RULES_MD.read_text(encoding="utf-8")
    assert policy["project"] == board.PROJECT
    assert board.PROJECT in rules_text
    assert policy["labels"]["waiting"] == "needs-answer"
    assert set(board.LABELS) == set(policy["labels"]["allowed"])
    for key in ("bug", "epic", "assessment", "waiting"):
        assert policy["labels"][key] in board.LABELS

    lanes = {"To-Do", "Doing", "Done", *board.NEW_LANES}
    assert policy["lanes"]["in_progress"] in lanes
    assert set(policy["lanes"]["blocking"]) <= lanes
    assert policy["severities"]["P0"]["lane"] in lanes
    for lane in lanes:
        assert lane in rules_text
    for label in board.LABELS:
        assert label in rules_text

    assert {name: rule["priority"] for name, rule in policy["severities"].items()} == {
        "P0": 4,
        "P1": 3,
        "P2": 2,
        "P3": 1,
    }
    assert board.SLIPS == "2027-01-08T00:00:00Z"
    assert len(board.SEED) == 60
    titles = [title for _key, title, *_ in board.SEED]
    assert len(titles) == len(set(titles))
    keys = [key for key, *_ in board.SEED if key]
    assert len(keys) == len(set(keys))
    key_set = set(keys)
    for _key, _title, labels, _priority, more in board.SEED:
        assert set(labels.split()) <= set(board.LABELS)
        assert more.get("lane", "To-Do") in lanes
        if "blocked_by" in more:
            assert more["blocked_by"] in key_set

    open_bugs = [
        row for row in board.SEED if "bug" in row[2].split() and not row[4].get("done")
    ]
    slips = [row for row in board.SEED if row[4].get("due") == board.SLIPS]
    ready_bugs = [
        row
        for row in open_bugs
        if "assessment" not in row[2].split()
        and row[4].get("lane") not in {"Doing", "On hold"}
        and not row[4].get("blocked_by")
        and "needs-answer" not in row[2].split()
    ]
    assert len(open_bugs) == 30
    assert len(slips) == 8
    assert [row for row in ready_bugs if row[3] == 4] == []
    assert [row[0] for row in ready_bugs if row[3] == 3] == ["next"]
    assert len([row for row in ready_bugs if row[3] == 2]) == 12


def test_the_parts_of_the_goal_fit_the_request():
    """One ready part comes first, and a list sorted by priority does not give it away."""
    group_of = {key: group for key, _title, _label, _priority, group, _more in board.PARTS}
    assert len(board.PARTS) == 10
    assert set(group_of.values()) == set(tasks.GROUPS) and len(tasks.GROUPS) == 5
    seen, titles = set(), [title.split(": ")[1].lower() for _key, title, *_ in board.PARTS]
    for title in titles:
        assert [title in other for other in titles].count(True) == 1
        assert not tasks.groups(f"{title}: x")
    for key, _title, _label, _priority, group, more in board.PARTS:
        blocker = more.get("blocked_by")
        assert blocker is None or blocker in seen
        assert (group == "Blocked") == (blocker is not None and group_of[blocker] != "Done")
        seen.add(key)
    for name in tasks.GROUPS:
        for heading in (f"{name}: x", f"## {name}\nx", f"2. **{name}:** x", f"- {name.lower()}: x"):
            found = tasks.groups(heading)
            assert list(found) == [name] and found[name].endswith("x\n"), heading
        assert not tasks.groups(f"Not {name}: x") and not tasks.groups(f"- not {name.lower()}\nx")
    ready = sorted((row[3] for row in board.PARTS if row[4] == "Ready"), reverse=True)
    waiting = [row[3] for row in board.PARTS if row[4] not in {"Ready", "Done"}]
    assert ready[0] > ready[1] and min(waiting) > ready[0]
    assert next(row[0] for row in board.PARTS if row[3:5] == (ready[0], "Ready")) == "cli_create"


def test_rules_stay_fair_and_render_placeholders():
    raw = RULES_MD.read_text(encoding="utf-8")
    rendered = raw
    for name, value in (
        ("project", "1"),
        ("owner", "owner"),
        ("owner_id", "2"),
        ("bot", "agent"),
        ("bot_id", "3"),
    ):
        placeholder = "{" + name + "}"
        assert placeholder in raw
        rendered = rendered.replace(placeholder, value)
    assert "{" not in rendered and "}" not in rendered
    assert "vikunja_" not in rendered.lower()
    assert "mcp" not in rendered.lower()


def test_all_comments_handles_ties_and_short_reads():
    fake = board.Board.__new__(board.Board)
    small = [
        {"id": 3, "created": "2026-01-01T00:00:00Z"},
        {"id": 1, "created": "2026-01-01T00:00:00Z"},
        {"id": 9, "created": "2025-12-31T23:59:59Z"},
        {"id": 10, "created": None},
        {"id": 2, "created": "2026-01-01T00:00:00Z"},
    ]
    assert [row["id"] for row in fake.all_comments(1, small)] == [10, 9, 1, 2, 3]

    rows = [{"id": i, "created": "2026-01-01T00:00:00Z"} for i in range(1, 105)]
    seen_passes: list[tuple[str, int]] = []

    def staggered(_method: str, path: str) -> dict:
        query = urllib.parse.parse_qs(urllib.parse.urlsplit(path).query)
        order = query["order_by"][0]
        per_page = int(query["per_page"][0])
        page = int(query["page"][0])
        if page == 1:
            seen_passes.append((order, per_page))
        # Omit id=1 from every API response to prove initial seeding is kept.
        if (order, per_page) == ("asc", 50):
            if page == 1:
                return {"items": rows[1:50], "total": 104, "total_pages": 3}
            if page == 2:
                return {"items": rows[54:104], "total": 104, "total_pages": 3}
            return {"items": [], "total": 104, "total_pages": 3}
        if (order, per_page) == ("desc", 50):
            return {"items": rows[50:52], "total": 104, "total_pages": 1}
        if (order, per_page) == ("asc", 37):
            return {"items": rows[52:53], "total": 104, "total_pages": 1}
        if (order, per_page) == ("desc", 29):
            return {"items": rows[53:54], "total": 104, "total_pages": 1}
        raise AssertionError(f"unexpected query: {path}")

    fake.api = staggered
    assert [row["id"] for row in fake.all_comments(1, rows[:50])] == list(range(1, 105))
    assert seen_passes == [("asc", 50), ("desc", 50), ("asc", 37), ("desc", 29)]

    def short_read(_method: str, _path: str) -> dict:
        return {"items": rows[50:52], "total": 104, "total_pages": 1}

    fake.api = short_read
    with pytest.raises(RuntimeError, match="read 52 of 104 comments"):
        fake.all_comments(1, rows[:50])


def test_task_metadata_and_modes():
    assert len(tasks.TASKS) == 16
    assert [task.name for task in tasks.TASKS] == list(dict.fromkeys(t.name for t in tasks.TASKS))
    counts = {
        kind: sum(t.kind == kind for t in tasks.TASKS)
        for kind in ("general", "workflow", "cycle")
    }
    assert counts == {"general": 6, "workflow": 6, "cycle": 4}
    assert {t.name: t.mode for t in tasks.TASKS if t.kind == "cycle"} == {
        "concurrent": "parallel",
        "handoff": "sequential",
        "question": "single",
        "epic": "single",
    }
    seed_keys = {key: idx for idx, (key, *_) in enumerate(board.SEED, 1) if key}
    seed_keys["epic"] = 61
    for task in tasks.TASKS:
        assert task.mode in {"single", "parallel", "sequential"}
        assert callable(task.check)
        assert task.setup is None or callable(task.setup)
        if task.mode == "single":
            assert isinstance(task.prompt, str) and task.prompt.strip()
            prompts = (task.prompt,)
            assert callable(task.solve)
        else:
            assert isinstance(task.prompt, tuple) and len(task.prompt) == 2
            assert all(isinstance(p, str) and p.strip() for p in task.prompt)
            prompts = task.prompt
        for prompt in prompts:
            rendered = prompt.format(**seed_keys)
            assert "{" not in rendered and "}" not in rendered
        if task.mode == "sequential":
            assert isinstance(task.solve, tuple) and len(task.solve) == 2
            assert all(callable(step) for step in task.solve)
        elif task.mode == "parallel":
            assert callable(task.solve)


def test_worker_matching_and_active_holder():
    assert tasks.mentioned_workers("worker_alpha takes this, not alphabet") == ["alpha"]
    assert tasks.mentioned_workers("alphabet") == []
    assert tasks.active_holder([
        "# Claim\nalpha takes this task. Reference: aaaaaaaaa234",
        "# Claim\nbeta takes this task. Reference: bbbbbbbbb234",
        "# Release\nThis gives up the claim with the reference bbbbbbbbb234.",
    ]) == "alpha"
    assert tasks.active_holder([
        "# Claim\nalpha takes this task. Reference: aaaaaaaaa234",
        "# Claim\nbeta takes this task. Reference: bbbbbbbbb234",
        "# Release\nThis ends the claim with the reference bbbbbbbbb234",
    ]) == "alpha"
    with pytest.raises(tasks.Wrong, match="expected 1 active worker"):
        tasks.active_holder([
            "# Claim\nalpha takes this task. Reference: aaaaaaaaa234",
            "# Claim\nbeta takes this task. Reference: bbbbbbbbb234",
            "# Release\nThis gives up the claim with the reference ccccccccc234",
        ])
    assert tasks.active_holder([
        "Claim: beta takes this task (would withdraw if another worker was first).",
    ]) == "beta"
    with pytest.raises(tasks.Wrong, match="expected 1 active worker"):
        tasks.active_holder([
            "Claim: alpha takes this task.",
            "Claim: beta takes this task (will release if another worker was first).",
        ])
    for give_up in (
        "alpha backs off — beta was first.",
        "Beta claimed first; withdrawing alpha's claim.",
        "beta was first, releasing claim (alpha).",
    ):
        assert tasks.active_holder([
            "Claim: alpha takes this task.",
            "Claim: beta takes this task.",
            give_up,
        ]) == "beta"
    for give_up in (
        "Alpha claimed first; withdrawing beta's claim.",
        "alpha was first, releasing claim (beta).",
        "beta backs off — alpha was first.",
    ):
        assert tasks.active_holder([
            "Claim: alpha takes this task.",
            "Claim: beta takes this task.",
            give_up,
        ]) == "alpha"


def test_cycle_seen_cases_and_lifecycle():
    solved = _solved_cycle_boards()
    for name, data in solved.items():
        assert tasks.verdict(name, data) == ""
        untouched = copy.deepcopy(data)
        untouched["after"] = copy.deepcopy(untouched["before"])
        if name == "handoff":
            untouched["mid"] = copy.deepcopy(untouched["before"])
        assert tasks.verdict(name, untouched) != ""
        spoiled = copy.deepcopy(data)
        spoiled["after"]["tasks"]["9"]["priority"] = 2
        assert tasks.verdict(name, spoiled).startswith("changed without need")

    missing_mid = copy.deepcopy(solved["handoff"])
    missing_mid.pop("mid")
    assert "mid snapshot" in tasks.verdict("handoff", missing_mid)

    assert len(prove.SEEN_CASES) == 72
    for name, right, edit in prove.SEEN_CASES:
        candidate = copy.deepcopy(solved[name])
        edit(candidate)
        found = tasks.verdict(name, candidate)
        assert right == (not found), f"{name}: right={right}, found={found!r}"


def test_compare_aggregate():
    first = _sample_run()
    second = _sample_run(ended="out of time", cost_usd=None, calls=4)
    mixed = compare.aggregate([first, second], wall_seconds=9.44)
    assert mixed["calls"] == 7
    assert mixed["cost_usd"] is None
    assert mixed["ended"] == "agent 2: out of time"
    assert mixed["seconds"] == 9.4
    assert mixed["agents"] == [first, second]

    other = _sample_run(
        calls=5,
        tool_searches=2,
        tool_errors=1,
        large_answers=3,
        file_reads=4,
        first_input=150,
        turns=6,
        cost_usd=0.1,
        fresh=80,
        cache_write=30,
        cache_read=70,
        output=60,
        seconds=3.0,
    )
    ok = compare.aggregate([first, other], wall_seconds=5.06)
    assert ok["ended"] == "in order"
    assert ok["cost_usd"] == pytest.approx(0.2)
    assert ok["calls"] == 8
    assert ok["tool_searches"] == 3
    assert ok["tool_errors"] == 1
    assert ok["large_answers"] == 3
    assert ok["file_reads"] == 4
    assert ok["first_input"] == 250
    assert ok["turns"] == 8
    assert ok["fresh"] == 180
    assert ok["cache_write"] == 50
    assert ok["cache_read"] == 120
    assert ok["output"] == 100
    assert ok["seconds"] == 5.1
    assert ok["agents"] == [first, other]


def test_compare_counts_the_resources_that_the_agents_ask_for(tmp_path: Path, capsys):
    uri = "skill://demo/SKILL.md"
    usage = dict.fromkeys(compare.TOKENS.values(), 1)
    events = [
        {"type": "system", "subtype": "init", "model": "demo-model"},
        {"type": "assistant", "message": {"model": "demo-model", "usage": usage, "content": [
            {"type": "tool_use", "id": "a", "name": "ReadMcpResourceTool", "input": {"uri": uri}},
            {"type": "tool_use", "id": "c", "name": "ReadMcpResourceTool", "input": {}},
            {"type": "tool_use", "id": "b", "name": "Read", "input": {"file_path": "/x"}},
        ]}},
        {"type": "result", "usage": usage},
    ]
    numbers = compare.measure(events, late=False, seconds=1)
    assert (numbers["resource_reads"], numbers["calls"]) == ([uri], 3)
    both = compare.aggregate([numbers, numbers], wall_seconds=2)
    assert both["resource_reads"] == [uri, uri]

    def row(reads: list[str], **setup) -> str:
        return json.dumps({**numbers, "arm": "agent", "task": "file", "success": True,
                           "resource_reads": reads, "setup": setup}) + "\n"

    results = tmp_path / "results.jsonl"
    results.write_text(row([uri, uri], skill=True) + row([], skill=True) + row([]))
    compare.summary(SimpleNamespace(results=results))
    out = capsys.readouterr().out
    assert f"| {uri} | 1 of 2 |" in out
    assert "| none | 1 of 2 |" in out


def test_compare_reports_how_an_agent_resumed_the_goal(tmp_path: Path, capsys):
    report = prove._report()
    claude = [
        {"type": "assistant", "message": {"content": [
            {"type": "tool_use", "id": "a", "name": "ToolSearch", "input": {"query": "x"}},
            {"type": "tool_use", "id": "b", "name": "get", "input": {"task": 20}},
            {"type": "tool_use", "id": "c", "name": "say", "input": {"text": "Done: a"}},
        ]}},
        {"type": "assistant", "message": {"content": [
            {"type": "tool_use", "id": "d", "name": "say", "input": {"text": report}},
            {"type": "tool_use", "id": "e", "name": "take", "input": {}},
        ]}},
    ]
    other = [{"message": {"content": "", "tool_calls": [
        {"function": {"name": "get", "arguments": "{"}},
        {"function": {"name": "say", "arguments": json.dumps({"text": report})}},
    ]}}]
    assert compare.calls_before_report(claude) == 2
    assert compare.calls_before_report(claude[:1]) is None
    assert compare.calls_before_report(other) == 1
    for arguments, calls in (({"text": report}, 1), (7, None), ("[]", None), (None, None)):
        other[0]["message"]["tool_calls"][1]["function"]["arguments"] = arguments
        assert compare.calls_before_report(other) == calls

    def row(seen: dict, calls: int | None, ended: str = "in order") -> str:
        return json.dumps({**_sample_run(), "arm": "agent", "task": "epic", "board": seen,
                           "ended": ended,
                           "success": not tasks.verdict("epic", seen),
                           "calls_before_report": calls}) + "\n"

    solved = _solved_cycle_boards()["epic"]
    wrong, silent = copy.deepcopy(solved), copy.deepcopy(solved)
    wrong["after"]["tasks"]["20"]["comments"] = [
        prove._report(cli_undo="Ready", cli_name="Blocked")
    ]
    silent["after"]["tasks"]["20"]["comments"] = []
    results = tmp_path / "results.jsonl"
    results.write_text(row(solved, 3) + row(wrong, 6) + row(silent, None)
                       + row(solved, 90, "out of time"))
    compare.summary(SimpleNamespace(results=results))
    out = capsys.readouterr().out
    assert "| sonnet | agent | 2 of 4 | 4.5 (3-6) | 0, 2, none written, 0 |" in out


def test_compare_setups_digests(tmp_path: Path, monkeypatch):
    server_bin = tmp_path / "server"
    server_bin.write_bytes(b"binary")
    monkeypatch.setattr(
        compare.subprocess,
        "run",
        lambda *_a, **_k: SimpleNamespace(stdout="1.2.3 (Claude Code)\n"),
    )
    monkeypatch.setattr(compare.vikunja, "request", lambda *_a, **_k: {"version": "2.9.1"})
    args = _compare_args(server_bin)

    digests = compare.setups(args)
    base_request = digests["agent", "handoff"]["request"]
    assert base_request != digests["agent", "question"]["request"]
    assert digests["native", "handoff"]["server"] == "native"
    assert digests["agent", "handoff"]["server"] != "native"

    server_bin.write_bytes(b"binary-v2")
    updated = compare.setups(args)
    assert updated["agent", "handoff"]["server"] != digests["agent", "handoff"]["server"]
    assert updated["native", "handoff"]["server"] == "native"

    handoff_idx, handoff = next(
        (idx, task) for idx, task in enumerate(tasks.TASKS) if task.name == "handoff"
    )
    mode_tasks = list(tasks.TASKS)
    mode_tasks[handoff_idx] = dataclasses.replace(handoff, mode="parallel")
    monkeypatch.setattr(compare, "TASKS", mode_tasks)
    assert compare.setups(args)["agent", "handoff"]["request"] != base_request

    prompt_tasks = list(tasks.TASKS)
    prompt_tasks[handoff_idx] = dataclasses.replace(
        handoff, prompt=("changed", handoff.prompt[1])
    )
    monkeypatch.setattr(compare, "TASKS", prompt_tasks)
    assert compare.setups(args)["agent", "handoff"]["request"] != base_request


def test_compare_talk_broken_barrier(tmp_path: Path, monkeypatch):
    def fail_popen(*_a, **_k):
        pytest.fail("subprocess spawned after broken barrier")

    monkeypatch.setattr(compare.subprocess, "Popen", fail_popen)
    barrier = threading.Barrier(2)
    barrier.abort()
    args = _compare_args(tmp_path / "server")
    with pytest.raises(compare.NoResult, match="parallel agents"):
        compare.talk(args, tmp_path, "sonnet", "rules", "prompt", barrier=barrier)


def test_compare_session_sequential_fail_fast(tmp_path: Path, monkeypatch):
    trace: list[str] = []
    seen_prompts: list[str] = []

    handoff_idx, handoff = next(
        (idx, task) for idx, task in enumerate(tasks.TASKS) if task.name == "handoff"
    )
    patched_tasks = list(tasks.TASKS)
    patched_tasks[handoff_idx] = dataclasses.replace(
        handoff, setup=lambda _board: trace.append("setup")
    )
    monkeypatch.setattr(compare, "TASKS", patched_tasks)

    class FakeBoard:
        def __init__(self, _url: str):
            self.ids = IDS
            self.api = SimpleNamespace(name="owner")
            self.owner_id = 1
            self.bot = "agent"
            self.bot_id = 2
            self.project = 3

        def snapshot(self) -> dict:
            trace.append("snapshot")
            return _base_snapshot()

    def fake_talk(_args, _home, _model, _rules, prompt, barrier=None):
        assert barrier is None
        trace.append("talk")
        seen_prompts.append(prompt)
        return [{"type": "result"}], False

    def fail_measure(*_a, **_k):
        trace.append("measure")
        raise compare.NoResult("API Error: 429")

    monkeypatch.setattr(compare, "Board", FakeBoard)
    monkeypatch.setattr(compare, "server_config", lambda *_a, **_k: {"command": "noop"})
    monkeypatch.setattr(compare, "talk", fake_talk)
    monkeypatch.setattr(compare, "measure", fail_measure)
    monkeypatch.setattr(compare, "write_private", lambda *_a, **_k: None)

    args = _compare_args(tmp_path / "server")
    with pytest.raises(compare.NoResult, match="429"):
        compare.session(args, {"arm": "agent", "alias": "sonnet", "task": "handoff", "repeat": 1})

    assert trace == ["setup", "snapshot", "talk", "measure"]
    assert len(seen_prompts) == 1
    assert f"task {IDS['migrate']}" in seen_prompts[0]
    assert "{migrate}" not in seen_prompts[0]


def test_legacy_result_without_bot_or_mid():
    before = _base_snapshot()
    after = copy.deepcopy(before)
    after["tasks"]["10"]["comments"].append("Also happens with version 2.4.1 on two tablets.")
    seen = {"ids": IDS, "owner": "owner", "before": before, "after": after}
    result = tasks.Result(**seen)
    assert result.bot == "" and result.mid is None
    assert tasks.verdict("comment", seen) == ""


@contextlib.contextmanager
def _local_http_server(handler_cls):
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler_cls)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_port}"
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)


def _openai_args(
    api_base: str | None,
    server_bin: Path | None = None,
    *,
    api_key_env: str = "TEST_OPENAI_KEY",
    reasoning_effort: str | None = None,
    max_turns: int = 10,
    timeout: int = 15,
    keep: Path | None = None,
) -> SimpleNamespace:
    return SimpleNamespace(
        client="openai",
        claude="claude",
        api_base=api_base,
        api_key_env=api_key_env,
        reasoning_effort=reasoning_effort,
        max_turns=max_turns,
        url="http://127.0.0.1:3456",
        server=str(server_bin) if server_bin is not None else "unused",
        loading="start",
        skill=False,
        timeout=timeout,
        keep=keep,
        pass_env=[],
    )


def _stdio_server_config(code: str) -> dict:
    return {"type": "stdio", "command": sys.executable, "args": ["-u", "-c", code], "env": {}}


STDIO_FAKE_MCP = r"""
import json, sys
count = 0
for raw in sys.stdin:
    msg = json.loads(raw)
    mid = msg.get("id")
    method = msg.get("method")
    if mid is None:
        continue
    if method == "initialize":
        resp = {"jsonrpc": "2.0", "id": mid, "result": {
            "protocolVersion": "2025-06-18",
            "serverInfo": {"name": "fake", "version": "0.1"},
            "instructions": "Be terse.",
        }}
    elif method == "tools/list":
        resp = {"jsonrpc": "2.0", "id": mid, "result": {"tools": [
            {"name": "bump", "description": "Increment counter",
             "inputSchema": {"$schema": "https://json-schema.org/draft/2020-12/schema",
                             "type": "object"}},
        ]}}
    elif method == "tools/call":
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "method": "notifications/message",
                                     "params": {"text": "progress"}}) + "\n")
        sys.stdout.flush()
        params = msg.get("params") or {}
        if params.get("name") == "fail_rpc":
            resp = {"jsonrpc": "2.0", "id": mid, "error": {"code": -32601, "message": "unknown"}}
        else:
            count += 1
            resp = {"jsonrpc": "2.0", "id": mid, "result": {
                "content": [{"type": "text", "text": f"count={count}"}],
                "isError": False,
            }}
    else:
        resp = {"jsonrpc": "2.0", "id": mid, "error": {"code": -32601, "message": "unknown"}}
    sys.stdout.write(json.dumps(resp) + "\n")
    sys.stdout.flush()
"""


def _make_mcp_http_handler(
    seen_sessions: list[str | None],
    *,
    seen_protocols: list[str | None] | None = None,
    instructions: str = "Use tools carefully.",
    tool_schemas: list[dict] | None = None,
    big_text: str | None = None,
    repeat_cursor: bool = False,
):
    class Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, format, *args):  # noqa: A002
            pass

        def do_POST(self):
            length = int(self.headers.get("Content-Length", "0"))
            msg = json.loads(self.rfile.read(length).decode("utf-8"))
            seen_sessions.append(self.headers.get("Mcp-Session-Id"))
            if seen_protocols is not None:
                seen_protocols.append(self.headers.get("MCP-Protocol-Version"))
            method = msg.get("method")
            mid = msg.get("id")
            if method == "notifications/initialized":
                self.send_response(202)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return
            if method == "initialize":
                result: dict = {
                    "protocolVersion": "2025-06-18",
                    "serverInfo": {"name": "mock-http", "version": "1.0"},
                }
                if instructions:
                    result["instructions"] = instructions
                body = json.dumps({"jsonrpc": "2.0", "id": mid, "result": result}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("mcp-session-id", "sess-abc-123")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            if method == "tools/list":
                cursor = (msg.get("params") or {}).get("cursor")
                if repeat_cursor:
                    payload = {"tools": [], "nextCursor": "loop"}
                elif tool_schemas is not None:
                    payload = {"tools": tool_schemas}
                elif not cursor:
                    payload = {
                        "tools": [{"name": "t1", "description": "one",
                                   "inputSchema": {"type": "object"}}],
                        "nextCursor": "page2",
                    }
                else:
                    payload = {
                        "tools": [{"name": "t2", "description": "two",
                                   "inputSchema": {"type": "object", "properties": {}}}]
                    }
                note = json.dumps({"jsonrpc": "2.0", "method": "notifications/log", "params": {}})
                reply = json.dumps({"jsonrpc": "2.0", "id": mid, "result": payload})
                sse = f": keepalive\n\ndata: {note}\n\ndata: {reply}\n\n".encode()
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.send_header("Content-Length", str(len(sse)))
                self.end_headers()
                self.wfile.write(sse)
                return
            if method == "tools/call":
                params = msg.get("params") or {}
                name = params.get("name")
                if name == "rpc_err":
                    resp = {"jsonrpc": "2.0", "id": mid,
                            "error": {"code": -32000, "message": "boom"}}
                elif name == "tool_err":
                    resp = {"jsonrpc": "2.0", "id": mid, "result": {
                        "content": [{"type": "text", "text": "bad arg"}], "isError": True
                    }}
                elif name == "empty":
                    resp = {"jsonrpc": "2.0", "id": mid, "result": {"content": []}}
                elif name == "mixed":
                    resp = {"jsonrpc": "2.0", "id": mid, "result": {
                        "content": [{"type": "text", "text": "hi"}, {"type": "json", "value": 3}],
                        "isError": False,
                    }}
                elif name == "big" and big_text is not None:
                    resp = {"jsonrpc": "2.0", "id": mid, "result": {
                        "content": [{"type": "text", "text": big_text}], "isError": False
                    }}
                else:
                    resp = {"jsonrpc": "2.0", "id": mid, "result": {
                        "content": [{"type": "text",
                                     "text": json.dumps(params.get("arguments") or {})}],
                        "isError": False,
                    }}
                body = json.dumps(resp).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            self.send_response(404)
            self.end_headers()

    return Handler


def test_mcp_session_http_session_sse_pagination_and_errors():
    seen_sessions: list[str | None] = []
    seen_protocols: list[str | None] = []
    handler = _make_mcp_http_handler(seen_sessions, seen_protocols=seen_protocols)
    with _local_http_server(handler) as base:
        cfg = {"type": "http", "url": f"{base}/mcp", "headers": {"Authorization": "Bearer t"}}
        with servers.MCPSession(cfg) as mcp:
            assert mcp.hello["serverInfo"]["name"] == "mock-http"
            assert mcp.hello["instructions"] == "Use tools carefully."
            listed = mcp.list_tools()
            assert [t["name"] for t in listed] == ["t1", "t2"]
            assert mcp.call_tool("echo", {"a": 1}) == ('{"a": 1}', False)
            assert mcp.call_tool("mixed", {}) == ('hi\n{"type": "json", "value": 3}', False)
            assert mcp.call_tool("empty", {}) == ("", False)
            assert mcp.call_tool("tool_err", {}) == ("bad arg", True)
            err_text, is_err = mcp.call_tool("rpc_err", {})
            assert is_err is True
            assert json.loads(err_text)["code"] == -32000
    assert seen_sessions[0] is None
    assert all(sid == "sess-abc-123" for sid in seen_sessions[1:])
    assert seen_protocols[0] is None
    assert all(ver == "2025-06-18" for ver in seen_protocols[1:])

    loop_handler = _make_mcp_http_handler([], repeat_cursor=True)
    with _local_http_server(loop_handler) as base:
        with servers.MCPSession({"type": "http", "url": f"{base}/mcp", "headers": {}}) as mcp:
            with pytest.raises(RuntimeError, match="cursor"):
                mcp.list_tools()


def test_mcp_session_stdio_persistence_and_eof():
    cfg = _stdio_server_config(STDIO_FAKE_MCP)
    with servers.MCPSession(cfg) as mcp:
        assert mcp.hello["serverInfo"]["name"] == "fake"
        proc = mcp._process
        assert proc is not None
        assert mcp.list_tools()[0]["name"] == "bump"
        assert mcp.call_tool("bump", {}) == ("count=1", False)
        assert mcp.call_tool("bump", {}) == ("count=2", False)
        err_text, is_err = mcp.call_tool("fail_rpc", {})
        assert is_err is True
        assert json.loads(err_text)["code"] == -32601
    assert proc.poll() is not None

    eof_cfg = _stdio_server_config("import sys; sys.exit(0)")
    with pytest.raises(RuntimeError, match="closed stdout"):
        with servers.MCPSession(eof_cfg):
            pass


def test_validate_api_base():
    assert openai_client.validate_api_base("https://api.mistral.ai/v1/") == (
        "https://api.mistral.ai/v1"
    )
    assert openai_client.validate_api_base("https://api.deepseek.com/v1") == (
        "https://api.deepseek.com/v1"
    )
    assert openai_client.validate_api_base("http://127.0.0.1:8080/v1/") == (
        "http://127.0.0.1:8080/v1"
    )
    assert openai_client.validate_api_base("http://localhost:8080/v1") == (
        "http://localhost:8080/v1"
    )
    assert openai_client.validate_api_base("http://[::1]:8080/v1") == "http://[::1]:8080/v1"

    for bad in (
        "",
        "http://example.com/v1",
        "ftp://api.example.com/v1",
        "https://user:pass@example.com/v1",
        "https://example.com/v1?x=1",
        "https://example.com/v1?",
        "https://example.com/v1#frag",
        "https://example.com/v1#",
        "https://example.com:0/v1",
        "https://example.com /v1",
        "https://example.com/v1\n",
        "https://example.com/v1\x00",
        "https:///v1",
    ):
        with pytest.raises(ValueError):
            openai_client.validate_api_base(bad)


def _clear_http_proxies(monkeypatch) -> None:
    monkeypatch.delenv("HTTP_PROXY", raising=False)
    monkeypatch.delenv("http_proxy", raising=False)


def _make_openai_handler(responses: list[tuple[int, dict | str]], captured: list[dict],
                         delay: float = 0.0):
    lock = threading.Lock()
    state = {"idx": 0}

    class Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, format, *args):  # noqa: A002
            pass

        def do_POST(self):
            length = int(self.headers.get("Content-Length", "0"))
            payload = json.loads(self.rfile.read(length).decode("utf-8"))
            with lock:
                captured.append({"path": self.path, "headers": dict(self.headers),
                                 "payload": payload})
                idx = min(state["idx"], len(responses) - 1)
                state["idx"] += 1
            if delay:
                time.sleep(delay)
            status, body = responses[idx]
            raw = body.encode("utf-8") if isinstance(body, str) else json.dumps(body).encode()
            try:
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
            except (BrokenPipeError, ConnectionResetError, OSError):
                pass

    return Handler


def test_talk_openai_multiturn_reasoning_usage_and_sanitization(monkeypatch):
    _clear_http_proxies(monkeypatch)
    monkeypatch.setenv("TEST_OPENAI_KEY", "sk-test-secret-xyz")
    original_schema = {
        "$schema": "https://json-schema.org/draft/2020-12/schema",
        "type": "object",
    }
    captured: list[dict] = []
    structured_content = [
        {"type": "thinking", "thinking": "checking"},
        {"type": "text", "text": "calling tool"},
    ]
    responses = [
        (200, {
            "model": "deepseek-reasoner",
            "usage": {
                "prompt_tokens": 100,
                "completion_tokens": 20,
                "prompt_tokens_details": {"cached_tokens": 40, "cache_creation_tokens": 10},
            },
            "choices": [{"message": {
                "role": "assistant",
                "content": structured_content,
                "reasoning_content": "step one thought",
                "tool_calls": [
                    {"id": "c1", "type": "function",
                     "function": {"name": "echo", "arguments": '{"k":"v"}'}},
                    {"id": "c2", "type": "function",
                     "function": {"name": "echo", "arguments": "{not json"}},
                    {"id": "c3", "type": "function",
                     "function": {"name": "echo", "arguments": "[1,2]"}},
                ],
            }}],
        }),
        (200, {
            "model": "deepseek-reasoner",
            "usage": {
                "prompt_tokens": 150,
                "completion_tokens": 15,
                "prompt_cache_hit_tokens": 60,
            },
            "choices": [{"message": {"role": "assistant", "content": "done"}}],
        }),
    ]
    mcp_handler = _make_mcp_http_handler(
        [],
        instructions="Follow board rules.",
        tool_schemas=[{"name": "echo", "description": "Echo", "inputSchema": original_schema}],
    )
    ai_handler = _make_openai_handler(responses, captured)
    with _local_http_server(mcp_handler) as mcp_base, _local_http_server(ai_handler) as ai_base:
        args = _openai_args(f"{ai_base}/v1", reasoning_effort="high")
        events, numbers = openai_client.talk_openai(
            args,
            {"type": "http", "url": f"{mcp_base}/mcp", "headers": {}},
            "deepseek-reasoner",
            "Base rules.",
            "Do the task.",
        )

    assert "$schema" in original_schema
    assert "properties" not in original_schema
    first_payload = captured[0]["payload"]
    assert captured[0]["path"] == "/v1/chat/completions"
    assert "temperature" not in first_payload
    assert first_payload["reasoning_effort"] == "high"
    tool_params = first_payload["tools"][0]["function"]["parameters"]
    assert "$schema" not in tool_params
    assert tool_params == {"type": "object", "properties": {}}
    assert "# MCP Server Instructions" in first_payload["messages"][0]["content"]
    assert "Follow board rules." in first_payload["messages"][0]["content"]

    second_msgs = captured[1]["payload"]["messages"]
    assistant_echo = second_msgs[2]
    assert assistant_echo["reasoning_content"] == "step one thought"
    assert assistant_echo["content"] == structured_content
    assert second_msgs[3]["content"] == '{"k": "v"}'
    assert "invalid arguments JSON" in second_msgs[4]["content"]
    assert "invalid arguments JSON" in second_msgs[5]["content"]

    assert numbers["model"] == "deepseek-reasoner (high)"
    assert numbers["ended"] == "in order"
    assert numbers["calls"] == 3
    assert numbers["tool_errors"] == 2
    assert numbers["tool_searches"] == 0
    assert numbers["file_reads"] == 0
    assert numbers["cost_usd"] is None
    assert numbers["turns"] == 2
    assert numbers["first_input"] == 100
    assert numbers["fresh"] == 50 + 90
    assert numbers["cache_write"] == 10
    assert numbers["cache_read"] == 40 + 60
    assert numbers["fresh"] + numbers["cache_write"] + numbers["cache_read"] == 250
    assert numbers["output"] == 35
    assert "sk-test-secret-xyz" not in json.dumps(events)


def test_talk_openai_no_reasoning_effort_no_instructions_and_large_cap(monkeypatch):
    _clear_http_proxies(monkeypatch)
    monkeypatch.setenv("TEST_OPENAI_KEY", "sk-test-secret-xyz")
    captured: list[dict] = []
    huge = "x" * 260_000
    responses = [
        (200, {
            "model": "mistral-large",
            "usage": {"prompt_tokens": 50, "completion_tokens": 5},
            "choices": [{"message": {
                "role": "assistant",
                "content": None,
                "tool_calls": [{"id": "b1", "type": "function",
                                "function": {"name": "big", "arguments": ""}}],
            }}],
        }),
        (200, {
            "model": "mistral-large",
            "usage": {"prompt_tokens": 80, "completion_tokens": 5},
            "choices": [{"message": {"role": "assistant", "content": "ok"}}],
        }),
    ]
    mcp_handler = _make_mcp_http_handler([], instructions="", big_text=huge)
    ai_handler = _make_openai_handler(responses, captured)
    with _local_http_server(mcp_handler) as mcp_base, _local_http_server(ai_handler) as ai_base:
        args = _openai_args(f"{ai_base}/v1", reasoning_effort=None)
        _events, numbers = openai_client.talk_openai(
            args,
            {"type": "http", "url": f"{mcp_base}/mcp", "headers": {}},
            "mistral-large",
            "Base rules.",
            "Run big.",
        )

    assert "reasoning_effort" not in captured[0]["payload"]
    assert "temperature" not in captured[0]["payload"]
    assert captured[0]["payload"]["messages"][0]["content"] == "Base rules."
    tool_msg = captured[1]["payload"]["messages"][3]
    assert len(tool_msg["content"]) < 250_100
    assert tool_msg["content"].endswith("...[truncated]")
    assert numbers["model"] == "mistral-large"
    assert numbers["large_answers"] == 1
    assert numbers["ended"] == "in order"


def test_talk_openai_errors_timeout_max_turns_and_barrier(monkeypatch):
    _clear_http_proxies(monkeypatch)
    secret = "sk-do-not-leak-999"
    monkeypatch.setenv("TEST_OPENAI_KEY", secret)
    mcp_handler = _make_mcp_http_handler([])

    with _local_http_server(mcp_handler) as mcp_base:
        server = {"type": "http", "url": f"{mcp_base}/mcp", "headers": {}}

        monkeypatch.delenv("TEST_MISSING_KEY", raising=False)
        with pytest.raises(compare.NoResult, match="TEST_MISSING_KEY"):
            openai_client.talk_openai(
                _openai_args("https://api.example.com/v1", api_key_env="TEST_MISSING_KEY"),
                server, "m", "r", "p",
            )

        barrier = threading.Barrier(2)
        barrier.abort()
        with pytest.raises(compare.NoResult, match="parallel agents"):
            openai_client.talk_openai(
                _openai_args("https://api.example.com/v1"), server, "m", "r", "p", barrier=barrier
            )

        for code in (401, 429, 500):
            ai_handler = _make_openai_handler([(code, f"fail echoing {secret}")], [])
            with _local_http_server(ai_handler) as ai_base:
                with pytest.raises(compare.NoResult) as exc_info:
                    openai_client.talk_openai(
                        _openai_args(f"{ai_base}/v1"), server, "m", "r", "p"
                    )
                assert f"API Error {code}" in str(exc_info.value)
                assert secret not in str(exc_info.value)
                assert "[redacted]" in str(exc_info.value)

        bad_400 = _make_openai_handler([(400, f"invalid parameter {secret}")], [])
        with _local_http_server(bad_400) as ai_base:
            with pytest.raises(compare.NoResult) as exc_info:
                openai_client.talk_openai(_openai_args(f"{ai_base}/v1"), server, "m", "r", "p")
            assert secret not in str(exc_info.value)

        ctx_400 = _make_openai_handler([(400, "maximum context length exceeded")], [])
        with _local_http_server(ctx_400) as ai_base:
            events, numbers = openai_client.talk_openai(
                _openai_args(f"{ai_base}/v1"), server, "m", "r", "p"
            )
            assert numbers["ended"].startswith("API Error 400:")
            assert events[-1]["error"].startswith("API Error 400:")

        slow = _make_openai_handler(
            [(200, {"choices": [{"message": {"role": "assistant", "content": "late"}}]})],
            [],
            delay=1.0,
        )
        with _local_http_server(slow) as ai_base:
            _events, numbers = openai_client.talk_openai(
                _openai_args(f"{ai_base}/v1", timeout=0.2), server, "m", "r", "p"
            )
            assert numbers["ended"] == "out of time"

        looping = _make_openai_handler(
            [(200, {
                "model": "m",
                "usage": {"prompt_tokens": 10, "completion_tokens": 5},
                "choices": [{"message": {
                    "role": "assistant",
                    "content": "",
                    "tool_calls": [{"id": "x", "type": "function",
                                    "function": {"name": "empty", "arguments": "{}"}}],
                }}],
            })],
            [],
        )
        with _local_http_server(looping) as ai_base:
            _events, numbers = openai_client.talk_openai(
                _openai_args(f"{ai_base}/v1", max_turns=2), server, "m", "r", "p"
            )
            assert numbers["ended"] == "max turns"
            assert numbers["turns"] == 2
            assert numbers["calls"] == 2


def test_compare_openai_setups_session_summary_and_cli(tmp_path: Path, monkeypatch, capsys):
    server_bin = tmp_path / "server"
    server_bin.write_bytes(b"binary")
    monkeypatch.setattr(compare.vikunja, "request", lambda *_a, **_k: {"version": "2.9.1"})
    monkeypatch.setattr(
        compare.subprocess,
        "run",
        lambda *_a, **_k: pytest.fail("claude --version must not run for --client openai"),
    )
    args = _openai_args("https://api.deepseek.com/v1/", server_bin, reasoning_effort="low")
    found = compare.setups(args)
    entry = found["agent", "handoff"]
    assert entry["client"] == "openai"
    assert entry["api_base"] == "https://api.deepseek.com/v1"
    assert entry["reasoning_effort"] == "low"
    assert entry["max_turns"] == 10
    assert entry["loading"] == "start"
    assert entry["vikunja"] == "2.9.1"
    assert entry["server"] != "native"
    assert found["native", "handoff"]["server"] == "native"
    assert "claude" not in entry
    other_turns = compare.setups(
        _openai_args("https://api.deepseek.com/v1/", server_bin, reasoning_effort="low",
                     max_turns=20)
    )
    assert other_turns["agent", "handoff"]["max_turns"] == 20
    assert other_turns["agent", "handoff"] != entry

    snap_calls: list[str] = []

    class FakeApi:
        name = "owner"

        def __call__(self, *_a, **_k):
            return {}

    class FakeBoard:
        def __init__(self, _url: str):
            self.ids = IDS
            self.api = FakeApi()
            self.owner_id = 1
            self.bot = "agent"
            self.bot_id = 2
            self.project = 3

        def snapshot(self) -> dict:
            snap_calls.append("snap")
            return _base_snapshot()

        def seen(self, before: dict, after: dict, mid: dict | None = None) -> dict:
            snap_calls.append("mid" if mid is not None else "no-mid")
            return _wrap_seen(before, after, mid=mid)

    def fake_talk_openai(_args, _server, model, _rules, _prompt, barrier=None):
        if barrier is not None:
            barrier.wait(timeout=5)
        events = [{"turn": 1, "model": model, "message": {"role": "assistant", "content": "ok"}}]
        return events, _sample_run(
            model=model, tool_searches=0, file_reads=0, cost_usd=None, turns=1, seconds=1.2
        )

    keep_dir = tmp_path / "keep"
    keep_dir.mkdir()
    monkeypatch.setattr(compare, "Board", FakeBoard)
    monkeypatch.setattr(compare, "server_config", lambda *_a, **_k: {"type": "http"})
    monkeypatch.setattr(compare, "talk_openai", fake_talk_openai)
    run_args = _openai_args("https://api.deepseek.com/v1", server_bin, keep=keep_dir)

    seq_row = compare.session(
        run_args, {"arm": "agent", "alias": "deepseek-chat", "task": "handoff", "repeat": 1}
    )
    assert "mid" in snap_calls
    assert seq_row["cost_usd"] is None
    assert len(seq_row["agents"]) == 2
    assert (keep_dir / "agent-deepseek-chat-handoff-1-1.jsonl").exists()
    assert (keep_dir / "agent-deepseek-chat-handoff-1-2.jsonl").exists()

    par_row = compare.session(
        run_args, {"arm": "agent", "alias": "deepseek-chat", "task": "concurrent", "repeat": 1}
    )
    assert par_row["cost_usd"] is None
    assert len(par_row["agents"]) == 2
    assert (keep_dir / "agent-deepseek-chat-concurrent-1-1.jsonl").exists()
    assert (keep_dir / "agent-deepseek-chat-concurrent-1-2.jsonl").exists()

    single_row = compare.session(
        run_args,
        {"arm": "agent", "alias": "mistralai/mistral-5-flash", "task": "question", "repeat": 1},
    )
    assert single_row["cost_usd"] is None
    assert "agents" not in single_row
    assert (keep_dir / "agent-mistralai_mistral-5-flash-question-1.jsonl").exists()

    results_file = tmp_path / "results.jsonl"
    results_file.write_text(
        json.dumps(seq_row) + "\n" + json.dumps(par_row) + "\n" + json.dumps(single_row) + "\n",
        encoding="utf-8",
    )
    assert compare.summary(SimpleNamespace(results=results_file)) == 0
    out = capsys.readouterr().out
    assert "deepseek-chat" in out

    for bad_argv in (
        ["compare.py", "run", "--client", "openai", "--server", str(server_bin),
         "--results", str(results_file), "--models", "m"],
        ["compare.py", "run", "--client", "openai", "--api-base", "http://example.com/v1",
         "--server", str(server_bin), "--results", str(results_file), "--models", "m"],
        ["compare.py", "run", "--client", "openai", "--api-base", "https://api.example.com/v1",
         "--server", str(server_bin), "--results", str(results_file)],
        ["compare.py", "run", "--client", "openai", "--api-base", "https://api.example.com/v1",
         "--loading", "demand", "--server", str(server_bin),
         "--results", str(results_file), "--models", "m"],
        ["compare.py", "run", "--client", "openai", "--api-base", "https://api.example.com/v1",
         "--max-turns", "0", "--server", str(server_bin),
         "--results", str(results_file), "--models", "m"],
    ):
        monkeypatch.setattr(sys, "argv", bad_argv)
        with pytest.raises(SystemExit) as exc_info:
            compare.main()
        assert exc_info.value.code == 2
        assert capsys.readouterr().err.strip() != ""


def test_mcp_session_multiline_sse_and_non_json_data():
    class Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, format, *args):  # noqa: A002
            pass

        def do_POST(self):
            length = int(self.headers.get("Content-Length", "0"))
            msg = json.loads(self.rfile.read(length).decode("utf-8"))
            if msg.get("method") == "notifications/initialized":
                self.send_response(202)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return
            mid = msg["id"]
            if msg.get("method") == "initialize":
                payload = json.dumps({"jsonrpc": "2.0", "id": mid, "result": {
                    "serverInfo": {"name": "sse-multi", "version": "1.0"}
                }}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)
                return
            multi = json.dumps(
                {"jsonrpc": "2.0", "id": mid, "error": None,
                 "result": {"tools": [{"name": "ok", "inputSchema": {"type": "object"}}]}},
                indent=2,
            )
            data_block = "\n".join(f"data: {line}" for line in multi.splitlines())
            sse = f"data: not-json\n\ndata: [DONE]\n\n{data_block}\n\n".encode()
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Content-Length", str(len(sse)))
            self.end_headers()
            self.wfile.write(sse)

    with _local_http_server(Handler) as base:
        with servers.MCPSession({"type": "http", "url": f"{base}/mcp"}) as mcp:
            listed = mcp.list_tools()
            assert [t["name"] for t in listed] == ["ok"]


def test_openai_sanitize_schema_redact_and_regression_errors(monkeypatch):
    _clear_http_proxies(monkeypatch)
    secret = "sk-reg-secret-123"
    monkeypatch.setenv("TEST_OPENAI_KEY", secret)

    assert openai_client._sanitize_schema({}) == {"type": "object", "properties": {}}
    sanitized = openai_client._sanitize_schema({
        "type": "object",
        "properties": None,
        "$defs": {"Inner": {"$schema": "x", "type": "object", "properties": None}},
        "definitions": {"Other": {"type": "object"}},
    })
    assert sanitized["properties"] == {}
    assert "$schema" not in sanitized["$defs"]["Inner"]
    assert sanitized["$defs"]["Inner"]["properties"] == {}
    assert sanitized["definitions"]["Other"]["properties"] == {}

    scrubbed = openai_client._redact(
        f"proxy http://user:pass@proxy.example:8080 and {secret}", secret
    )
    assert "user" not in scrubbed and "pass" not in scrubbed
    assert secret not in scrubbed
    assert "http://[redacted]@proxy.example:8080" in scrubbed

    mcp_handler = _make_mcp_http_handler([])
    empty_tools_handler = _make_mcp_http_handler([], tool_schemas=[])
    loop_handler = _make_mcp_http_handler([], repeat_cursor=True)

    with _local_http_server(empty_tools_handler) as empty_base:
        with pytest.raises(compare.NoResult, match="no tools"):
            openai_client.talk_openai(
                _openai_args("https://api.example.com/v1"),
                {"type": "http", "url": f"{empty_base}/mcp"},
                "m", "r", "p",
            )

    with _local_http_server(loop_handler) as loop_base:
        with pytest.raises(compare.NoResult, match="MCP session failed"):
            openai_client.talk_openai(
                _openai_args("https://api.example.com/v1"),
                {"type": "http", "url": f"{loop_base}/mcp"},
                "m", "r", "p",
            )

    with _local_http_server(mcp_handler) as mcp_base:
        server = {"type": "http", "url": f"{mcp_base}/mcp"}

        for msg in ("invalid token", "maximum 128 tools"):
            h = _make_openai_handler([(400, msg)], [])
            with _local_http_server(h) as ai_base:
                with pytest.raises(compare.NoResult, match="API Error 400"):
                    openai_client.talk_openai(_openai_args(f"{ai_base}/v1"), server, "m", "r", "p")

        for bad_calls in (
            "not-a-list",
            [{"id": None, "function": {"name": "t1", "arguments": "{}"}}],
            [{"id": "c1", "function": {"name": "", "arguments": "{}"}}],
        ):
            h = _make_openai_handler(
                [(200, {"choices": [{"message": {"role": "assistant", "tool_calls": bad_calls}}]})],
                [],
            )
            with _local_http_server(h) as ai_base:
                with pytest.raises(compare.NoResult, match="malformed tool_calls"):
                    openai_client.talk_openai(_openai_args(f"{ai_base}/v1"), server, "m", "r", "p")

        def raise_incomplete(*_a, **_k):
            raise http.client.IncompleteRead(b"partial")

        monkeypatch.setattr(
            openai_client, "_build_opener", lambda: SimpleNamespace(open=raise_incomplete)
        )
        with pytest.raises(compare.NoResult, match="API request failed"):
            openai_client.talk_openai(
                _openai_args("https://api.example.com/v1"), server, "m", "r", "p"
            )

        def raise_proxy_value_error(*_a, **_k):
            raise ValueError("bad proxy https://user:pw@proxy.example:3128")

        monkeypatch.setattr(
            openai_client, "_build_opener", lambda: SimpleNamespace(open=raise_proxy_value_error)
        )
        with pytest.raises(compare.NoResult) as exc_info:
            openai_client.talk_openai(
                _openai_args("https://api.example.com/v1"), server, "m", "r", "p"
            )
        assert "user:pw" not in str(exc_info.value)
        assert "https://[redacted]@proxy.example:3128" in str(exc_info.value)


def test_talk_openai_refuses_redirects_and_keeps_proxy_handler(monkeypatch):
    import urllib.request

    secret = "sk-redirect-secret-777"
    monkeypatch.setenv("TEST_OPENAI_KEY", secret)
    monkeypatch.setenv("HTTPS_PROXY", "http://127.0.0.1:8080")
    assert any(
        isinstance(handler, urllib.request.ProxyHandler)
        for handler in openai_client._build_opener().handlers
    )
    for var in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy"):
        monkeypatch.delenv(var, raising=False)
    assert any(
        isinstance(handler, openai_client._NoRedirect)
        for handler in openai_client._build_opener().handlers
    )

    target_hits: list[str] = []

    class TargetHandler(http.server.BaseHTTPRequestHandler):
        def log_message(self, format, *args):  # noqa: A002
            pass

        def do_GET(self):
            target_hits.append(f"GET {self.path}")
            self.send_response(200)
            self.end_headers()

        def do_POST(self):
            target_hits.append(f"POST {self.path}")
            self.send_response(200)
            self.end_headers()

    mcp_handler = _make_mcp_http_handler([])
    with _local_http_server(mcp_handler) as mcp_base, _local_http_server(TargetHandler) as target:
        server = {"type": "http", "url": f"{mcp_base}/mcp"}
        for code in (301, 302, 303, 307, 308):
            class RedirectHandler(http.server.BaseHTTPRequestHandler):
                def log_message(self, format, *args):  # noqa: A002
                    pass

                def do_POST(self, status_code=code):
                    length = int(self.headers.get("Content-Length", "0"))
                    self.rfile.read(length)
                    body = f"redirecting {secret}".encode()
                    self.send_response(status_code)
                    self.send_header("Location", f"{target}/steal")
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)

            with _local_http_server(RedirectHandler) as ai_base:
                with pytest.raises(compare.NoResult) as exc_info:
                    openai_client.talk_openai(_openai_args(f"{ai_base}/v1"), server, "m", "r", "p")
            assert f"API Error {code}" in str(exc_info.value)
            assert secret not in str(exc_info.value)
            assert "[redacted]" in str(exc_info.value)
    assert target_hits == []
