"""Lists of the Vikunja API, read so that a missing row is an error and not a short list."""

from dataclasses import dataclass
from typing import Any

from .errors import IncompleteList
from .http import Call

#: The default page limit of Vikunja. A server may be configured to allow fewer rows.
PER_PAGE = 50
#: One tool call reads at most this many pages of one list.
MAX_PAGES = 20


def is_id(value: Any) -> bool:
    """Whether `value` can be the id of a stored row. `True`, "7" and 0 cannot."""
    return type(value) is int and value > 0


@dataclass(frozen=True, slots=True)
class Page:
    rows: list[dict[str, Any]]
    page: int
    per_page: int
    total: int
    total_pages: int

    def meta(self) -> dict[str, Any]:
        """The page facts that a list tool returns, so that a caller can see what is missing."""
        return {
            "page": self.page,
            "per_page": self.per_page,
            "total": self.total,
            "total_pages": self.total_pages,
            "truncated": self.page < self.total_pages,
        }


def parse_page(reply: Any, *, page: int = 1, per_page: int | None = None) -> Page:
    """The page that `reply` states, or an `IncompleteList` that says what is wrong with it.

    `per_page` is the size that was asked for; Vikunja may give smaller pages but not larger ones.
    """
    body = reply if isinstance(reply, dict) else {}
    rows = body.get("items")
    if not isinstance(rows, list):
        raise IncompleteList("the reply holds no list of rows")
    counts = {name: body.get(name) for name in ("page", "per_page", "total", "total_pages")}
    for name, count in counts.items():
        if type(count) is not int or count < 0:
            raise IncompleteList(f"the reply states no usable {name}")
    # Vikunja adds pseudo projects (favorites, saved filters) to a page and does not count them.
    rows = [row for row in rows if not _is_pseudo(row)]
    ids = [row.get("id") if isinstance(row, dict) else None for row in rows]
    if not all(is_id(one) for one in ids):
        raise IncompleteList("the reply holds a row without an id")
    size, total = counts["per_page"], counts["total"]
    pages = -(-total // size) if size else 0
    if counts["page"] != page or (per_page is not None and size > per_page):
        raise IncompleteList(f"the reply is not the page that was asked for (page {page})")
    if total and not size:
        raise IncompleteList("the reply states rows but no page size")
    due = min(size, max(0, total - size * (page - 1)))
    # An empty list may state no page or one.
    pages_agree = max(counts["total_pages"], 1) == max(pages, 1)
    if len(set(ids)) != len(ids) or len(ids) != due or not pages_agree:
        raise IncompleteList("the rows of the reply do not match its counts")
    return Page(rows, page, size, total, pages)


def _is_pseudo(row: Any) -> bool:
    return isinstance(row, dict) and type(row.get("id")) is int and row["id"] < 0


def read_page(
    call: Call,
    path: str,
    params: dict[str, Any] | None = None,
    *,
    page: int = 1,
    per_page: int = PER_PAGE,
) -> Page:
    """One page of the list at `path`."""
    reply = call.get(path, {**(params or {}), "page": page, "per_page": per_page})
    try:
        return parse_page(reply, page=page, per_page=per_page)
    except IncompleteList as error:
        raise IncompleteList(f"cannot read the list {path}: {error}") from None


def read_all(call: Call, path: str, params: dict[str, Any] | None = None) -> list[dict[str, Any]]:
    """Every row of the list at `path`, once each. Anything less is an `IncompleteList`."""
    rows: dict[int, dict[str, Any]] = {}
    total, last, size, number = 0, 1, PER_PAGE, 1

    def incomplete(reason: str) -> IncompleteList:
        return IncompleteList(
            f"cannot read the whole list {path}: {reason}", rows=list(rows.values())
        )

    while number <= last:
        if number > MAX_PAGES:
            raise incomplete(f"it has more than {MAX_PAGES} pages")
        try:
            page = read_page(call, path, params, page=number, per_page=size)
        except IncompleteList as error:
            raise IncompleteList(str(error), rows=list(rows.values())) from None
        if number > 1 and page.per_page != size:
            raise incomplete("the page size changed")
        size = page.per_page or size
        total, last = max(total, page.total), max(last, page.total_pages)
        for row in page.rows:
            rows.setdefault(row["id"], row)
        number += 1
    if len(rows) < total:
        raise incomplete(f"it has {total} rows and {len(rows)} were read. Try again")
    return list(rows.values())
