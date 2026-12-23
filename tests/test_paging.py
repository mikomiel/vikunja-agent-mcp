"""A list is complete, or it is an error."""

from typing import Any

import pytest

from vikunja_agent_mcp.errors import IncompleteList
from vikunja_agent_mcp.paging import parse_page, read_all, read_page


def reply(ids: list[Any], **counts: Any) -> dict[str, Any]:
    body = {"items": [{"id": one} for one in ids], "page": 1, "per_page": 2, "total": len(ids)}
    body["total_pages"] = -(-body["total"] // body["per_page"])
    return {**body, **counts}


class Pages:
    """Stands in for a `Call` and gives the listed replies by page number."""

    def __init__(self, *replies: dict[str, Any]) -> None:
        self.replies = replies

    def get(self, path: str, params: dict[str, Any]) -> dict[str, Any]:
        return self.replies[params["page"] - 1]


def test_a_page_reports_what_is_missing_after_it() -> None:
    page = read_page(Pages(reply([1, 2], total=5, total_pages=3)), "/tasks", per_page=2)
    assert [row["id"] for row in page.rows] == [1, 2]
    assert page.meta() == {
        "page": 1,
        "per_page": 2,
        "total": 5,
        "total_pages": 3,
        "truncated": True,
    }


@pytest.mark.parametrize(
    "good",
    [
        reply([]),
        reply([], total_pages=1),
        reply([], per_page=0),
        reply([1, 2, -1, -4], total=2, total_pages=1),
        reply([1, 2, 3], per_page=3, total_pages=1),
    ],
    ids=["empty", "empty with a page", "no size", "pseudo projects", "unpaged search"],
)
def test_replies_that_vikunja_gives_are_pages(good: dict[str, Any]) -> None:
    assert len(parse_page(good).rows) == good["total"]


@pytest.mark.parametrize(
    "bad",
    [
        None,
        [{"id": 1}],
        {**reply([1]), "items": None},
        reply([1], total=None),
        reply([1], total_pages=None),
        reply([1], page=None),
        reply([1], per_page=True),
        reply([1], total=2, total_pages=1),
        reply([1, 2], total=2, total_pages=4),
        reply([1], per_page=0, total_pages=0),
        reply([1], page=2),
        reply([1, 1]),
        reply(["1"]),
        reply([True]),
        reply([0]),
    ],
)
def test_a_reply_that_may_be_short_is_an_error(bad: Any) -> None:
    with pytest.raises(IncompleteList):
        parse_page(bad)


def test_a_whole_list_has_every_row_once() -> None:
    pages = Pages(
        reply([1, 2], total=4, total_pages=2), reply([3, 4], page=2, total=4, total_pages=2)
    )
    assert [row["id"] for row in read_all(pages, "/labels")] == [1, 2, 3, 4]


@pytest.mark.parametrize(
    "replies",
    [
        [reply([1, 2], total=4, total_pages=2), reply([2, 3], page=2, total=4, total_pages=2)],
        [reply([1, 2], total=4, total_pages=2), reply([3], page=2, total=3, total_pages=2)],
        [reply([1, 2], total=4, total_pages=2), {"items": []}],
        [reply([1, 2], total=3, total_pages=2), reply([], page=2, per_page=1, total=1)],
        [reply([2 * n - 1, 2 * n], page=n, total=80, total_pages=40) for n in range(1, 22)],
    ],
    ids=["a row twice", "a row less", "no counts", "another size", "too many pages"],
)
def test_a_list_that_cannot_be_read_whole_is_an_error(replies: list[dict[str, Any]]) -> None:
    with pytest.raises(IncompleteList, match="/labels") as failed:
        read_all(Pages(*replies), "/labels")
    assert failed.value.rows[:2] == [{"id": 1}, {"id": 2}]
