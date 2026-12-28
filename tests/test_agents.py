"""Offline unit tests for the agent benchmark suite in tests/agents."""

from __future__ import annotations

import copy
import dataclasses
import sys
import threading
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
import prove  # noqa: E402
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

    return {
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
    assert len(tasks.TASKS) == 15
    assert [task.name for task in tasks.TASKS] == list(dict.fromkeys(t.name for t in tasks.TASKS))
    counts = {
        kind: sum(t.kind == kind for t in tasks.TASKS)
        for kind in ("general", "workflow", "cycle")
    }
    assert counts == {"general": 6, "workflow": 6, "cycle": 3}
    assert {t.name: t.mode for t in tasks.TASKS if t.kind == "cycle"} == {
        "concurrent": "parallel",
        "handoff": "sequential",
        "question": "single",
    }
    seed_keys = {key: idx for idx, (key, *_) in enumerate(board.SEED, 1) if key}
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

    assert len(prove.SEEN_CASES) == 54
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
