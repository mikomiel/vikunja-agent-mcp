#!/usr/bin/env python3
"""Report how a throwaway Vikunja answers questions that the source alone does not settle.

It registers its own two users. It prints one GitHub annotation per question, so the answers
can be read without the job log. It reports; it never fails on a refused request.
"""

from __future__ import annotations

import json
import sys

from seed_vikunja import (
    CALLS,
    call,
    create_token,
    new_project,
    open_session,
    permissions,
    probe,
    request,
)

OWNER = "report-owner"
SECOND = "report-alex"
BOT = "bot-report"


def annotate(title: str, lines: list[str]) -> None:
    print(f"::notice title={title}::" + "%0A".join(line.replace("%", "%25") for line in lines))


def sharing(base: str, session: str) -> list[str]:
    """Share with both body shapes and read the permission back. 2 means admin."""
    team = request(base, "POST", "/api/v2/teams", token=session, body={"name": "Report team"})
    cases = [
        ("user", "old body user_id/right", {"user_id": SECOND, "right": 2}),
        ("user", "2.9.1 body username/permission", {"username": SECOND, "permission": 2}),
        ("team", "old body team_id/right", {"team_id": team["id"], "right": 2}),
        ("team", "2.9.1 body team_id/permission", {"team_id": team["id"], "permission": 2}),
    ]
    lines = []
    for kind, label, body in cases:
        title = {"title": f"Share {len(lines)}"}
        project = request(base, "POST", "/api/v2/projects", token=session, body=title)["id"]
        path = f"/api/v2/projects/{project}/{kind}s"
        status, answer = call(base, "POST", path, token=session, body=body)
        held = request(base, "GET", path, token=session)["items"] or []
        wanted = SECOND if kind == "user" else "Report team"
        key = "username" if kind == "user" else "name"
        got = [row["permission"] for row in held if row.get(key) == wanted]
        line = f"{kind}, {label}: POST {status}, permission read back {got or 'none'}"
        if status >= 300:
            line += f", {json.dumps(answer)[:200]}"
        lines.append(line)
    return lines


def access(base: str, session: str, tokens: dict[str, str], project: int) -> list[str]:
    """Return the status of each identity route for each kind of token."""
    paths = [
        "/api/v2/user",
        "/api/v1/user",
        f"/api/v2/users?q={SECOND}",
        f"/api/v2/projects/{project}/users/search?q={SECOND}",
        "/api/v2/token/test",
        "/api/v1/token/test",
        "/api/v2/routes",
        "/api/v2/tokens",
        "/api/v2/user/bots",
    ]
    lines = ["GET status per token: " + ", ".join(tokens)]
    for path in paths:
        statuses = [str(call(base, "GET", path, token=token)[0]) for token in tokens.values()]
        lines.append(f"{path.replace(str(project), '{project}')}: {', '.join(statuses)}")
    for name, token in tokens.items():
        for path in ("/api/v2/user", "/api/v2/token/test"):
            status, answer = call(base, "GET", path, token=token)
            if status == 200 and isinstance(answer, dict):
                lines.append(f"{name} {path} fields: {', '.join(sorted(answer))}")
    return lines


def main() -> int:
    base = "http://127.0.0.1:3456"
    session = open_session(base, OWNER, SECOND)
    annotate("sharing", sharing(base, session))

    offered = request(base, "GET", "/api/v2/routes", token=session)
    other = sorted(offered.get("other", {}))
    annotate("permissions outside the resource groups", [f"other: {other}"])

    workflow = permissions(CALLS)
    wider = {**workflow, "other": other} if other else workflow
    project = new_project(base, session, "Report", SECOND)
    tokens = {
        "personal": create_token(base, session, workflow),
        "personal+other": create_token(base, session, wider),
    }

    status, bot = call(base, "POST", "/api/v2/user/bots", token=session, body={"username": BOT})
    if status >= 300:
        annotate("bot", [f"a script cannot create a bot: {status} {json.dumps(bot)[:300]}"])
    else:
        share = {"username": BOT, "permission": 1}
        request(base, "POST", f"/api/v2/projects/{project}/users", token=session, body=share)
        tokens["bot"] = create_token(base, session, workflow, owner_id=bot["id"])
        tokens["bot+other"] = create_token(base, session, wider, owner_id=bot["id"])
    annotate("identity routes", access(base, session, tokens, project))

    if "bot" in tokens:
        ids = {"project": project, "second": SECOND}
        try:
            probe(base, tokens["bot"], CALLS, ids)
            outcome = "every workflow call succeeded with the bot token"
        except (SystemExit, StopIteration, KeyError) as error:
            outcome = f"a workflow call failed with the bot token: {error}"
        annotate("bot workflow", [outcome[:600]])
    return 0


if __name__ == "__main__":
    sys.exit(main())
