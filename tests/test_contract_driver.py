"""Unit tests for the driver of the contract cases."""

from __future__ import annotations

import importlib.util
from pathlib import Path
from types import SimpleNamespace
from typing import Any

import pytest

RUN_PY = Path(__file__).parent / "contract" / "run.py"
SPEC = importlib.util.spec_from_file_location("contract_run", RUN_PY)
assert SPEC and SPEC.loader
contract_run = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(contract_run)


def _make_board(handler: Any) -> tuple[Any, list[dict[str, Any]]]:
    calls: list[dict[str, Any]] = []
    board = contract_run.Vikunja("http://127.0.0.1:1", "tok", "me", "other", fake=True)

    def fake_api(method: str, path: str, body: Any = None, **query: Any) -> Any:
        assert method == "GET"
        assert path == "/tasks/7/comments"
        calls.append(dict(query))
        return handler(query)

    board.api = fake_api
    return board, calls


def _page(items: list[dict[str, Any]], total: int, per_page: int) -> dict[str, Any]:
    total_pages = (total + per_page - 1) // per_page if total else 0
    return {"items": items, "total": total, "total_pages": total_pages}


def _rows(count: int) -> list[dict[str, Any]]:
    return [{"id": i, "comment": f"c{i}"} for i in range(1, count + 1)]


def test_normal_single_and_two_page_reads():
    all_rows = _rows(55)

    def single_handler(query: dict[str, Any]) -> dict[str, Any]:
        return _page(all_rows[:10], 10, query["per_page"])

    board, calls = _make_board(single_handler)
    got = board.comments(7)
    assert got == all_rows[:10]
    assert len(calls) == 1

    def two_page_handler(query: dict[str, Any]) -> dict[str, Any]:
        page = query["page"]
        per_page = query["per_page"]
        start = (page - 1) * per_page
        return _page(all_rows[start : start + per_page], len(all_rows), per_page)

    board, calls = _make_board(two_page_handler)
    got = board.comments(7)
    assert got == all_rows
    assert len(calls) == 2
    assert all(c["order_by"] == "asc" for c in calls)


def test_empty_comments():
    board, calls = _make_board(lambda query: _page([], 0, query["per_page"]))
    assert board.comments(7) == []
    assert len(calls) == 1


def test_recovers_55_comment_tie_with_opposite_order():
    all_rows = _rows(55)

    def handler(query: dict[str, Any]) -> dict[str, Any]:
        page = query["page"]
        per_page = query["per_page"]
        if query.get("order_by") == "desc":
            ordered = list(reversed(all_rows))
            start = (page - 1) * per_page
            return _page(ordered[start : start + per_page], 55, per_page)
        if page == 1:
            return _page(all_rows[:50], 55, per_page)
        # Simulate top-N heapsort vs quicksort tie drift: repeats ID 50, drops ID 51.
        return _page([all_rows[49], *all_rows[51:]], 55, per_page)

    board, calls = _make_board(handler)
    got = board.comments(7)
    assert got == all_rows
    assert any(c.get("order_by") == "desc" and c["per_page"] == 50 for c in calls)


def test_recovers_stubborn_overlap_with_staggered_per_page():
    all_rows = _rows(55)

    def handler(query: dict[str, Any]) -> dict[str, Any]:
        page = query["page"]
        per_page = query["per_page"]
        if per_page == 50:
            if query.get("order_by") == "desc":
                ordered = [all_rows[49] if r["id"] == 51 else r for r in reversed(all_rows)]
                start = (page - 1) * 50
                return _page(ordered[start : start + 50], 55, 50)
            ordered = [all_rows[49] if r["id"] == 51 else r for r in all_rows]
            start = (page - 1) * 50
            return _page(ordered[start : start + 50], 55, 50)
        start = (page - 1) * per_page
        return _page(all_rows[start : start + per_page], 55, per_page)

    board, calls = _make_board(handler)
    got = board.comments(7)
    assert got == all_rows
    assert any(c["per_page"] != 50 for c in calls)


def test_permanently_missing_comment_raises_failure():
    all_rows = _rows(55)
    without_51 = [one for one in all_rows if one["id"] != 51]

    def handler(query: dict[str, Any]) -> dict[str, Any]:
        page = query["page"]
        per_page = query["per_page"]
        ordered = list(reversed(without_51)) if query.get("order_by") == "desc" else without_51
        start = (page - 1) * per_page
        return _page(ordered[start : start + per_page], 55, per_page)

    board, _ = _make_board(handler)
    with pytest.raises(contract_run.Failure, match="found 54 of 55 comments"):
        board.comments(7)


def test_total_change_mid_read_raises_failure():
    all_rows = _rows(55)

    def handler(query: dict[str, Any]) -> dict[str, Any]:
        if query["page"] == 1:
            return _page(all_rows[:50], 55, 50)
        return _page(all_rows[50:], 56, 50)

    board, _ = _make_board(handler)
    with pytest.raises(contract_run.Failure, match="changed during the read: 55 to 56"):
        board.comments(7)


def test_a_lost_connection_fails_only_its_case(monkeypatch: pytest.MonkeyPatch):
    def lost(*_: Any) -> Any:
        raise ConnectionResetError("reset")

    monkeypatch.setattr(contract_run, "request", lost)
    server = SimpleNamespace(url="http://127.0.0.1:1/mcp", headers={})
    step = {"http": {}, "status": [403]}
    with pytest.raises(contract_run.Failure, match="step 1: got no answer: reset"):
        contract_run.Runner.step(None, server, step, {}, "step 1")
