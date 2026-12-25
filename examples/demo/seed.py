#!/usr/bin/env python3
"""Fill the Vikunja of this demo and write what an MCP client needs.

It makes the user "demo", the bot "bot-demo", an API token of the bot with the permissions of
docs/configuration.md, the project "Demo" and ten invented issues. It works only on a Vikunja
on this machine and only once: to start over, remove the containers and start them again.
It needs Python 3.12 and nothing outside the standard library.
"""

from __future__ import annotations

import argparse
import html
import json
import os
import pathlib
import secrets
import shutil
import sys
import urllib.parse

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[1] / "scripts"))
# The contract job seeds its own Vikunja with this module, so the calls are tried on every change.
import seed_vikunja as vikunja  # noqa: E402

OUT = HERE / ".generated"
USER, BOT = "demo", "bot-demo"
TOKEN_DAYS = 30
# Vikunja makes "To-Do", "Doing" and "Done". The positions put the new lanes between them.
NEW_LANES = {"Urgent": 150, "On hold": 250}
PRIORITIES = {"P0": 4, "P1": 3, "P2": 2, "P3": 1}
NAME_TAKEN = 1001  # Vikunja's error code for a username that exists.


def bug(title, severity, found, evidence, impact, fix, **more):
    return {"title": title, "severity": severity, "labels": ["bug"],
            "sections": {"Found while": found, "Evidence": evidence, "Impact": impact, "Fix": fix},
            **more}


ISSUES = [
    bug("auth: a password reset link still works after it was used", "P0",
        "Testing the reset flow.",
        "Used one reset link twice. The second use set a new password again. Expected an error.",
        "Somebody who reads an old mail can take over the account.",
        "Delete the reset token in the same transaction that sets the password.",
        lane="Urgent"),
    bug("export: a line break in a note splits the CSV row", "P1",
        "Exporting the sample notes.",
        "Exported one note with two lines. The file has two rows. Expected one quoted field.",
        "Every export with such a note is wrong. There is no way around it.",
        "Write the rows with a CSV library that quotes fields.",
        done_when=["A test exports a note with a line break",
                   "The export can be imported again without changes",
                   "The changelog names the fix"]),
    bug("api: the last page of a list is returned twice", "P1",
        "Paging through all notes with a script.",
        "With 45 notes and 20 per page, page 3 and page 4 hold the same 5 notes.",
        "Scripts that read all pages count notes twice.",
        "Return an empty page after the last one.",
        lane="Doing"),
    bug("search: an imported note is not found until a restart", "P1",
        "Searching for a note right after an import.",
        "Imported 3 notes. A search for a word of one of them found nothing until a restart.",
        "People think that the import failed.",
        "Add the imported notes to the index."),
    bug("search: results from an import are ranked last", "P2",
        "Looking at the order of search results.",
        "An imported note with three matches is below a typed note with one match.",
        "Good results are hard to find.",
        "Give imported notes the same rank fields. Needs the index fix first.",
        blocked_by="search: an imported note is not found until a restart"),
    bug("importer: an empty file ends the import without a message", "P2",
        "Testing the import of a file with no rows.",
        "Ran the import on an empty file. It ended with status 0 and printed nothing.",
        "People think that the import worked.",
        "Refuse a file without rows before the import starts."),
    bug("ui: the save button says \"Sve\" in the settings page", "P3",
        "Reading the settings page.",
        "The button text is \"Sve\". Expected \"Save\".",
        "It only looks wrong.",
        "Correct the text."),
    {"title": "docs: explain how to restore a backup", "severity": "P2", "labels": ["docs"],
     "checklist": ["Write the steps", "Try the steps on an empty install"]},
    {"title": "export: offer JSON next to CSV", "severity": "P3", "labels": ["feature"]},
    {"title": "ui: add a dark theme", "severity": "P3", "labels": ["feature", "backlog"],
     "lane": "On hold"},
]


def checklist_html(items) -> str:
    """The HTML that the server writes and reads for a checklist."""
    box = '<li data-type="taskItem" data-checked="false"><p>{}</p></li>'
    rows = "".join(box.format(html.escape(item, quote=False)) for item in items)
    return f'<ul data-type="taskList">{rows}</ul>'


def description(issue) -> str:
    """The text of an issue, a bug in the form that vikunja_file_bug writes."""
    text = "".join(
        f"<h3>{heading}</h3><p>{html.escape(body, quote=False)}</p>"
        for heading, body in issue.get("sections", {}).items()
    )
    if "done_when" in issue:
        text += "<h3>Done when</h3>" + checklist_html(issue["done_when"])
    if "checklist" in issue:
        text += checklist_html(issue["checklist"])
    return text


def client_config(url: str, server: str) -> dict:
    """An MCP client config. It names the token file, so it holds no token."""
    env = {
        "VIKUNJA_URL": url,
        "VIKUNJA_TOKEN_FILE": str(OUT / "token"),
        "VIKUNJA_USERNAME": USER,
        "VIKUNJA_MCP_CONFIG": str(HERE / "board.toml"),
    }
    return {"mcpServers": {"vikunja-demo": {"command": server, "env": env}}}


def write_private(path: pathlib.Path, text: str) -> None:
    """Write a file that only this account can read."""
    path.unlink(missing_ok=True)
    with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as file:
        file.write(text)


def register(base: str) -> str:
    """Register the demo user and return its password. Refuse a Vikunja that has it."""
    password = secrets.token_urlsafe(12)
    body = {"username": USER, "email": f"{USER}@example.com", "password": password}
    status, answer = vikunja.call(base, "POST", "/api/v1/register", body=body)
    if isinstance(answer, dict) and answer.get("code") == NAME_TAKEN:
        vikunja.fail(
            f"{base} has the user {USER} already: it was seeded before, or an earlier run "
            "stopped halfway. This run changed nothing. "
            "To start over, run \"docker compose -f examples/demo/compose.yaml down\" (with "
            "Podman, \"podman\" for \"docker\"), then the same with \"up -d\", then this script."
        )
    if status >= 300:
        vikunja.fail(f"register {USER} -> {status}: {json.dumps(answer)[:500]}")
    return password


def seed(base: str) -> tuple[str, str]:
    """Make the board and return the bot token and the password of the demo user."""
    password = register(base)
    login = {"username": USER, "password": password}
    session = vikunja.request(base, "POST", "/api/v1/login", body=login)["token"]

    def send(method, path, token, body=None):
        return vikunja.request(base, method, "/api/v2" + path, token=token, body=body)

    wanted = vikunja.permissions(vikunja.CALLS)
    vikunja.check_offered(base, session, wanted)
    bot_id = vikunja.create_bot(base, session, BOT)
    project = send("POST", "/projects", session, {"title": "Demo", "identifier": "DEMO"})["id"]
    vikunja.share(base, session, project, BOT)
    views = send("GET", f"/projects/{project}/views", session)["items"]
    view = next(one["id"] for one in views if one["view_kind"] == "kanban")
    buckets = f"/projects/{project}/views/{view}/buckets"
    for title, position in NEW_LANES.items():
        send("POST", buckets, session, {"title": title, "position": position})
    listed = send("GET", buckets + "/tasks", session)["items"]
    lanes = {one["title"]: one["id"] for one in listed}

    # The bot writes the issues with the token that the server gets, so it can use these labels.
    token = vikunja.create_token(base, session, wanted, bot_id, TOKEN_DAYS * 86400)
    labels, tasks = {}, {}
    for issue in ISSUES:
        body = {"title": issue["title"], "description": description(issue),
                "priority": PRIORITIES[issue["severity"]]}
        task = send("POST", f"/projects/{project}/tasks", token, body)["id"]
        tasks[issue["title"]] = task
        for title in issue["labels"]:
            if title not in labels:
                labels[title] = send("POST", "/labels", token, {"title": title})["id"]
            send("POST", f"/tasks/{task}/labels", token, {"label_id": labels[title]})
        if lane := issue.get("lane"):
            send("PUT", f"{buckets}/{lanes[lane]}/tasks", token, {"task_id": task})
    for issue in ISSUES:
        if blocker := issue.get("blocked_by"):
            body = {"other_task_id": tasks[blocker], "relation_kind": "blocked"}
            send("POST", f"/tasks/{tasks[issue['title']]}/relations", token, body)
    return token, password


def main() -> int:
    # Before any request: an older Python would stop halfway through the seed.
    if sys.version_info < (3, 12):  # noqa: UP036 - readers start it with any python3
        raise SystemExit("seed.py needs Python 3.12 or later. Nothing was changed.")
    port = os.environ.get("VIKUNJA_DEMO_PORT") or "3456"
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--url", default=f"http://127.0.0.1:{port}", help="Vikunja on this machine")
    parser.add_argument("--server", help="path of vikunja-agent-mcp, when it is not on PATH")
    args = parser.parse_args()

    base = args.url.rstrip("/")
    if urllib.parse.urlsplit(base).hostname not in {"127.0.0.1", "::1", "localhost"}:
        raise SystemExit("refusing to seed an instance that is not on this machine")
    server = args.server or shutil.which("vikunja-agent-mcp")
    if args.server:
        server = str(pathlib.Path(args.server).resolve())
    vikunja.wait_until_up(base, 120)
    token, password = seed(base)

    OUT.mkdir(mode=0o700, exist_ok=True)
    write_private(OUT / "token", token + "\n")
    write_private(OUT / "login.txt", f"address: {base}\nusername: {USER}\npassword: {password}\n")
    config = json.dumps(client_config(base, server or "vikunja-agent-mcp"), indent=2)
    write_private(OUT / "mcp.json", config + "\n")
    print(f"Seeded {len(ISSUES)} issues in the project Demo.")
    print(f"Web login:     {OUT / 'login.txt'}")
    print(f"Client config: {OUT / 'mcp.json'}")
    if not server:
        print("vikunja-agent-mcp is not on PATH. Install it, or put its full path in mcp.json.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
