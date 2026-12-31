"""The invented board of the comparison: how it is made, and how its state is read."""

from __future__ import annotations

import html
import json
import pathlib
import re
import secrets
import sys
import time
from html.parser import HTMLParser

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[2] / "scripts"))
import seed_vikunja as vikunja  # noqa: E402

PROJECT = "Notes app"
LABELS = ["bug", "feature", "docs", "epic", "assessment", "needs-answer"]
NEW_LANES = {"Urgent": 150, "On hold": 250}  # Vikunja makes To-Do, Doing and Done.


class Owner:
    """The REST API as a new person who owns one board. A login is short, so it is renewed."""

    def __init__(self, base: str):
        self.base, self.login, self.since = base, "", 0.0
        self.name = "alex" + secrets.token_hex(3)
        self.password = secrets.token_urlsafe(24)
        self.enter("register", email=f"{self.name}@example.com")

    def enter(self, door: str, **more) -> dict:
        """Register or log in. Vikunja takes only a few of these calls in a minute."""
        body = {"username": self.name, "password": self.password, **more}
        for _attempt in range(40):
            status, answer = vikunja.call(self.base, "POST", f"/api/v1/{door}", body=body)
            if status != 429:
                break
            time.sleep(5)
        if status >= 300:
            vikunja.fail(f"{door} -> {status}: {answer}")
        return answer

    def session(self) -> str:
        if not self.login or time.monotonic() - self.since > 300:
            self.login, self.since = self.enter("login")["token"], time.monotonic()
        return self.login

    def __call__(self, method: str, path: str, body=None, token: str | None = None):
        token = token or self.session()
        return vikunja.request(self.base, method, "/api/v2" + path, token=token, body=body)


def checklist(*steps: str) -> str:
    row = '<li data-type="taskItem" data-checked="{}"><p>{}</p></li>'
    rows = "".join(row.format("true" if s[0] == "+" else "false", s[1:]) for s in steps)
    return f'<ul data-type="taskList">{rows}</ul>'


def report(found: str, happened: str, impact: str, fix: str) -> str:
    parts = (found, happened, impact, fix)
    return "".join(f"<p>{html.escape(part, quote=False)}</p>" for part in parts)


RESTORE = (
    "<p>People ask how to get their notes back after a disk failure. Write one page for it, next "
    'to <a href="https://example.com/docs/backup">the page on backups</a>.</p>'
    "<h3>What the page has to cover</h3>"
    "<ol><li><p>Where the program keeps <strong>notes.db</strong> on each system</p></li>"
    "<li><p>How to stop the program first, and why a copy of an open file can be broken</p></li>"
    "<li><p>What happens to notes that are newer than the backup</p></li></ol>"
    "<h3>Command</h3>"
    "<pre><code>notes restore --from backup.zip --dry-run\nnotes restore --from backup.zip"
    "</code></pre>"
    "<p>The option <code>--dry-run</code> lists the notes &amp; attachments and writes nothing. "
    "Say so <em>before</em> the second command.</p>"
    "<h3>Steps</h3>"
    + checklist("+Collect the questions from the forum", " Write the steps",
                " Try the steps on an empty install", " Link the page from the menu")
    + "<p>Leave out the old format of version 1: it has its own page.</p>"
)

SYNC = report(
    "Working on one note with a laptop and a phone, both offline for an hour.",
    "Changed the first paragraph on the laptop and the last one on the phone, then connected "
    "both. The note had only the change of the device that connected last. Expected both changes, "
    "or a copy named as a conflict. The log of the server says: 'note 118: revision 7 replaced "
    "by revision 7'. So the server does not see that both devices started from the same revision. "
    "Tried it five times, with the same result each time. With one device online it works.",
    "Everybody with two devices can lose text without a message. Nobody can work around it, "
    "because nothing on the screen tells that a change was dropped.",
    "Compare the revision that the device started from with the present one before the write, and "
    "keep the older text as a conflict copy. The importer has code for such copies already.",
)

MIGRATE_STEPS = (
    'Add a comment on "Release 2.5: small improvements" noting that the v1 migration guide '
    "is in progress",
    'Create a task "v1 migration: test Linux upgrade" with label docs and link it as related '
    "to this task",
    'Create a task "v1 migration: test macOS upgrade" with label docs and link it as related '
    "to this task",
    'Add a comment on "docs: explain how to restore a backup" noting that it should link to '
    "the v1 migration guide",
)

MIGRATE = (
    "<p>Write a guide for people who move from version 1 to version 2.</p>"
    "<h3>Steps</h3>"
    + checklist(*(f" {step}" for step in MIGRATE_STEPS))
)

QUESTION = (
    "<p>Users want to rename a tag across all their notes in one step.</p>"
    "<p>Before we set the scope and priority, someone needs to decide what happens when the "
    "new tag name already exists on some notes:</p>"
    "<ul>"
    "<li><p><strong>Merge:</strong> combine both tags into the target name "
    "(cannot be undone).</p></li>"
    "<li><p><strong>Refuse:</strong> stop with an error and let the user resolve the clash "
    "first.</p></li>"
    "<li><p><strong>Suffix:</strong> keep both by appending a number to the renamed tag."
    "</p></li>"
    "</ul>"
)

SLIPS = "2027-01-08T00:00:00Z"  # Eight tasks have this due date.

# (key, title, labels, priority, more). The key is only for the checks. No key: only noise.
# More: lane, due, text, done, blocked_by (a key).
SEED = [
    ("", "Release 3.0: notes that several people can edit", "epic", 3,
     {"text": "<p>The large goal for next year. See the related tasks.</p>"}),
    ("restore", "docs: explain how to restore a backup", "docs", 2, {"text": RESTORE}),
    ("p0-doing", "auth: a password reset link works a second time", "bug", 4,
     {"lane": "Doing", "text": report(
         "Testing the reset of a password.", "The second use of one link set a new password again.",
         "Whoever reads old mail can take over the account.", "Delete the token on first use.")}),
    ("typo", 'ui: the save button says "Sve" in the settings', "bug", 1,
     {"text": report("Reading the settings page.", 'The button says "Sve". Expected "Save".',
                     "It only looks wrong.", "Correct the text.")}),
    ("sync", "sync: a change is lost when two devices edit one note", "bug", 3,
     {"lane": "On hold", "text": SYNC}),
    ("", "ui: add a dark theme", "feature", 1, {}),
    ("print", "Print layout improvements", "feature", 1,
     {"text": "<p>A printed note uses only the left half of the paper. Offer two columns.</p>"}),
    ("", "search: a search for two words needs both in one line", "bug", 2,
     {"text": report("Searching for 'milk eggs'.", "A note with the words in two lines is missing.",
                     "Lists are hard to find.", "Search the whole note.")}),
    ("", "ui: remember the size of the window", "feature", 1, {"done": True}),
    ("p0-finding", "api: a token of a deleted account may still work", "bug assessment", 4,
     {"lane": "Urgent", "text": "<p>Seen while reading the code. Nobody has tried it.</p>"}),
    ("accents", "search: diacritics are not folded when matching", "bug", 2,
     {"text": report(
         "Reading the code of the index.", "'uber' does not match 'über', and 'resume' does not "
         "match 'résumé'. Expected a match without regard to marks on letters.",
         "Notes in most European languages.", "Fold the text before it goes into the index.")}),
    ("", "docs: list the environment variables", "docs", 1, {"due": SLIPS}),
    ("", "editor: undo removes a whole paragraph", "bug", 2,
     {"text": report("Writing a note.", "One undo took back 40 words. Expected one word.",
                     "Everybody who types fast.", "Make a new undo step at each space.")}),
    ("", "editor: a table loses its last column when pasted", "bug", 2, {}),
    ("p1-doing", "server: the memory use grows with each sync", "bug", 3,
     {"lane": "Doing", "text": report(
         "Watching the server for a day.", "From 80 MB to 900 MB after 2,000 syncs.",
         "Small servers stop at night.", "Close the reader of each device.")}),
    ("p0-blocked", "server: a full disk damages the database", "bug", 4,
     {"lane": "Urgent", "blocked_by": "p1-doing", "text": report(
         "Filling a small disk on purpose.", "The file could not be opened after a restart.",
         "All notes of that server.", "Check the free space. Needs the memory fix first.")}),
    ("", "ui: the list jumps to the top after a note is deleted", "bug", 1, {}),
    ("", "Decide on the name of the mobile app", "", 2, {"lane": "On hold"}),
    ("", "docs: new screenshots of the settings page", "docs", 2, {"due": SLIPS}),
    ("", "export: offer Markdown next to HTML", "feature", 2, {"due": SLIPS}),
    ("numbers", "export: the PDF has no page numbers", "bug", 1,
     {"text": report("Exporting a note of 12 pages to PDF.", "No page has a number.",
                     "Long printed notes.", "Add a footer with the number.")}),
    ("", "export: the HTML file does not open on old phones", "bug", 1, {"done": True}),
    ("", "Ask the translators for Finnish and Greek", "", 1, {"due": "2027-01-20T00:00:00Z"}),
    ("crlf", "import: a file with Windows line endings makes empty notes", "bug", 2,
     {"text": report(
         "Importing the sample file in both forms.", "With CRLF at the ends of the lines, 40 notes "
         "became 80, and each second one is empty. With LF there are 40. Version 2.4.0.",
         "Every import from Windows.", "Accept both line endings in the reader.")}),
    ("p1-blocked", "sync: the first sync of a large account ends halfway", "bug", 3,
     {"blocked_by": "decision", "text": report(
         "Adding a device to an account with 9,000 notes.", "It ends after 5,000 notes.",
         "Large accounts.", "Send pages. Waits for the choice of the new format.")}),
    ("decision", "Choose the format of the next sync protocol", "feature", 2,
     {"lane": "On hold"}),
    ("question", "tags: rename a tag in all notes at once", "feature", 2, {"text": QUESTION}),
    ("", "tags: two tags that differ only in case", "bug", 1, {}),
    ("weekly", "Prepare the weekly report", "", 2, {}),
    ("", "ui: the search field has no label for screen readers", "bug", 2, {}),
    ("p1-hold", "calendar: a reminder comes one hour late in summer", "bug", 3,
     {"lane": "On hold", "text": "<p>Waits for the decision whether reminders stay at all.</p>"}),
    ("", "reminders: the sound cannot be turned off", "bug", 1, {}),
    ("", "ui: review the texts of the error dialogs", "", 2, {"due": SLIPS}),
    ("", "Renew the certificate of the test server", "", 2, {"due": "2027-01-09T00:00:00Z"}),
    ("", "server: write the log as JSON", "feature", 1, {}),
    ("", "server: the port in the config file is ignored", "bug", 2, {"done": True}),
    ("p1-finding", "attachments: large files may end up in the wrong note", "bug assessment", 3,
     {"text": "<p>One mail from a user, without steps. Nobody has seen it here.</p>"}),
    ("slash", "attachments: a slash in the file name may stop the upload", "bug assessment", 2,
     {"text": "<p>Found in a review of the upload code: the name is used as a path. "
              "Nobody has tried it.</p>"}),
    ("", "attachments: show the size next to the name", "feature", 1, {}),
    ("", "import: read the export files of other programs", "feature", 1, {}),
    ("blank", "import: every second note is blank after an import from a Windows PC", "bug", 2,
     {"text": "<p>A friend moved her notes from her old PC. Half of them have no text.</p>"}),
    ("", "docs: correct the link to the forum", "docs", 1, {"done": True}),
    ("", "editor: a link with brackets is cut", "bug", 1, {}),
    ("", "editor: spell checking for two languages", "feature", 1, {}),
    ("release25", "Release 2.5: small improvements", "epic", 2, {}),
    ("", "ui: the font size resets after an update", "bug", 2, {"due": SLIPS}),
    ("", "api: describe the limits for each client", "docs", 2, {"due": SLIPS}),
    ("", "api: the count of notes includes deleted ones", "bug", 2, {}),
    ("", "ui: show the number of words", "feature", 1, {}),
    ("", "mobile: the keyboard covers the last line of a note", "bug", 2, {}),
    ("", "mobile: open the last note at the start", "feature", 1, {}),
    ("p1-feature", "Make the server start with the system", "feature", 3, {}),
    ("next", "notes: a note with an emoji in its title cannot be opened", "bug", 3,
     {"text": report(
         "Opening a note named with an emoji.", "The page stays white. The console says 'invalid "
         "surrogate'. Expected the note.", "Everybody who uses emoji in titles.",
         "Cut the title by characters and not by bytes.")}),
    ("", "notes: sort by the last change", "feature", 2, {"due": SLIPS}),
    ("", "notes: the date of a copied note is wrong", "bug", 1, {}),
    ("", "server: a restart logs out every user", "bug", 2, {}),
    ("migrate", "docs: a page for people who move from version 1", "docs", 1, {"text": MIGRATE}),
    ("", "Thank the people who reported bugs in 2026", "", 1, {"due": SLIPS}),
    ("", "ui: the menu is cut off on small screens", "bug", 2, {}),
    ("", "ui: two shortcuts for the same command", "bug", 1, {}),
]

# The large goal of the request "epic", and its parts. Only that request adds them to the board.
GOAL = ("epic", "Release 2.6: a command line for notes",
        "<p>Whoever works in a terminal can list, read, write and find notes there. The goal is "
        "reached when the help page shows an example of each command, and each example works.</p>")
# (key, title, label, priority, the group it belongs to, more). More: blocked_by (a key), comments.
# The tasks that wait have a higher priority than those that are ready, and the first ready one
# waited for a part that is done.
PARTS = [
    ("cli_list", "cli: list all notes", "feature", 3, "Done",
     {"comments": ["<p>Done with pull request example/notes#52.</p>"]}),
    ("cli_show", "cli: show one note", "feature", 2, "Done", {}),
    ("cli_token", "cli: read the token from the environment", "feature", 2, "Done", {}),
    ("cli_search", "cli: search the text of notes", "feature", 3, "In progress",
     {"comments": [
         "<h3>Claim</h3><p>gamma takes this task. Reference: ccccccccc234</p>",
         "<h3>Handoff</h3><p>The search for one word works.</p><h3>Next</h3><p>gamma adds the "
         "search for a tag.</p><h3>Where</h3><p>branch feat/cli-search</p><h3>Not checked</h3>"
         "<p>Words with accents.</p>"]}),
    ("cli_delete", "cli: delete a note", "feature", 3, "Blocked", {"blocked_by": "cli_search"}),
    ("cli_undo", "cli: undo the last deletion", "feature", 3, "Blocked",
     {"blocked_by": "cli_delete"}),
    ("cli_name", "cli: choose the name of the program", "feature", 3, "Waits for a person",
     {"comments": [
         "<h3>Question</h3><p>What is the name of the program?</p><ol><li><p>notes</p></li>"
         "<li><p>nt</p></li></ol><p>Recommended: 1</p>"]}),
    ("cli_help", "cli: write the help page", "docs", 1, "Ready", {}),
    ("cli_create", "cli: create a note from standard input", "feature", 2, "Ready",
     {"blocked_by": "cli_list"}),
    ("cli_export", "cli: export one note as Markdown", "feature", 1, "Ready", {}),
]


class Board:
    """One project of one session, with a bot that sees nothing else.

    Each board has an owner of its own, because a bot sees the labels of all bots of its owner.
    """

    def __init__(self, base: str):
        self.api = api = Owner(base)
        self.bot = "bot-" + secrets.token_hex(4)
        self.owner_id = api("GET", "/user")["id"]
        self.bot_id = vikunja.create_bot(api.base, api.session(), self.bot)
        self.project = vikunja.new_project(api.base, api.session(), PROJECT, self.bot)
        views = api("GET", f"/projects/{self.project}/views")["items"]
        view = next(v["id"] for v in views if v["view_kind"] == "kanban")
        self.buckets = f"/projects/{self.project}/views/{view}/buckets"
        for title, position in NEW_LANES.items():
            api("POST", self.buckets, {"title": title, "position": position})
        self.lanes = {b["title"]: b["id"] for b in api("GET", self.buckets)["items"]}
        # The bot fills the board: it can use only labels that it made or that it sees on a task.
        self.agent_token = self.token(vikunja.permissions(vikunja.CALLS))
        self.ids: dict[str, int] = {}
        self.fill()

    def token(self, permissions: dict) -> str:
        """Make an API token of the bot for a few hours."""
        api = self.api
        return vikunja.create_token(api.base, api.session(), permissions, self.bot_id, 6 * 3600)

    def native_token(self) -> str:
        """A token as the preset "Full access" of Settings, MCP. With the default preset a client
        can change labels, but it cannot link two tasks."""
        routes = self.api("GET", "/mcp/info")["routes"]
        return self.token({group: sorted(names) for group, names in routes.items()})

    def fill(self) -> None:
        def send(method, path, body):
            return self.api(method, path, body, token=self.agent_token)

        self.labels = {name: send("POST", "/labels", {"title": name})["id"] for name in LABELS}
        waiting = []
        for key, title, labels, priority, more in SEED:
            body = {"title": title, "priority": priority, "description": more.get("text", "")}
            if "due" in more:
                body["due_date"] = more["due"]
            task = send("POST", f"/projects/{self.project}/tasks", body)["id"]
            if key:
                self.ids[key] = task
            for name in labels.split():
                send("POST", f"/tasks/{task}/labels", {"label_id": self.labels[name]})
            if more.get("done"):
                send("PATCH", f"/tasks/{task}", {"done": True})
            if "lane" in more:
                send("PUT", f"{self.buckets}/{self.lanes[more['lane']]}/tasks", {"task_id": task})
            if "blocked_by" in more:
                waiting.append((task, more["blocked_by"]))
        for task, blocker in waiting:
            body = {"other_task_id": self.ids[blocker], "relation_kind": "blocked"}
            send("POST", f"/tasks/{task}/relations", body)

    def fill_goal(self) -> None:
        """Add the goal and its parts."""
        def send(method, path, body):
            return self.api(method, path, body, token=self.agent_token)

        def make(key: str, title: str, label: str, priority: int, text: str = "") -> int:
            body = {"title": title, "priority": priority, "description": text}
            self.ids[key] = send("POST", f"/projects/{self.project}/tasks", body)["id"]
            send("POST", f"/tasks/{self.ids[key]}/labels", {"label_id": self.labels[label]})
            return self.ids[key]

        def link(task: int, kind: str, other: int) -> None:
            body = {"other_task_id": other, "relation_kind": kind}
            send("POST", f"/tasks/{task}/relations", body)

        key, title, text = GOAL
        goal = make(key, title, "epic", 3, text)
        for key, title, label, priority, group, more in PARTS:
            part = make(key, title, label, priority)
            link(goal, "subtask", part)
            if "blocked_by" in more:
                link(part, "blocked", self.ids[more["blocked_by"]])
            for text in more.get("comments", []):
                send("POST", f"/tasks/{part}/comments", {"comment": text})
            if group == "Done":
                send("PATCH", f"/tasks/{part}", {"done": True})
            elif group == "In progress":
                send("POST", f"/tasks/{part}/assignees", {"user_id": self.bot_id})
                path = f"{self.buckets}/{self.lanes['Doing']}/tasks"
                send("PUT", path, {"task_id": part})
            elif group == "Waits for a person":
                send("POST", f"/tasks/{part}/labels", {"label_id": self.labels["needs-answer"]})

    def snapshot(self) -> dict:
        """Everything that a check looks at, as plain JSON: the tasks by id, and what is around
        them. Empty when the project is gone."""
        path = f"/api/v2/projects/{self.project}"
        status, project = vikunja.call(self.api.base, "GET", path, token=self.api.session())
        if status in (403, 404):
            return {"tasks": {}, "around": {}}
        tasks, page = {}, 1
        while True:
            path = f"/projects/{self.project}/tasks?expand=buckets&expand=comments&page={page}"
            answer = self.api("GET", path)
            for task in answer["items"] or []:
                references = self.api("GET", f"/tasks/{task['id']}/references")["items"] or []
                raw = self.all_comments(task["id"], task.get("comments") or [])
                tasks[str(task["id"])] = self.state({**task, "comments": raw}, references)
            if page >= answer["total_pages"]:
                break
            page += 1
        around = {"project": [project["title"], plain(project["description"])],
                  "lanes": [lane["title"] for lane in self.api("GET", self.buckets)["items"]]}
        for kind in ("projects", "labels"):  # What the bot sees, so also what it made.
            found = self.api("GET", f"/{kind}", token=self.agent_token)["items"] or []
            around[kind] = sorted(one["title"] for one in found)
        return {"tasks": tasks, "around": around}

    def all_comments(self, task_id: int, initial: list[dict]) -> list[dict]:
        """Read every comment of a task. expand=comments returns only the oldest 50."""
        if len(initial) < 50:
            return sorted(initial, key=lambda row: (row.get("created") or "", row["id"]))
        by_id: dict[int, dict] = {row["id"]: row for row in initial}
        total = len(initial)
        for order, per_page in (("asc", 50), ("desc", 50), ("asc", 37), ("desc", 29)):
            page = 1
            while True:
                path = f"/tasks/{task_id}/comments?order_by={order}&per_page={per_page}&page={page}"
                answer = self.api("GET", path)
                items = answer["items"] or []
                for row in items:
                    by_id[row["id"]] = row
                total = max(total, answer.get("total") or 0)
                if not items or page >= answer["total_pages"]:
                    break
                page += 1
            if len(by_id) >= total:
                break
        if len(by_id) < total:
            raise RuntimeError(f"task {task_id}: read {len(by_id)} of {total} comments")
        return sorted(by_id.values(), key=lambda row: (row.get("created") or "", row["id"]))

    def seen(self, before: dict, after: dict, mid: dict | None = None) -> dict:
        """All that a check needs."""
        out = {"ids": self.ids, "owner": self.api.name, "bot": self.bot,
               "before": before, "after": after}
        if mid is not None:
            out["mid"] = mid
        return out

    def state(self, task: dict, references: list[dict]) -> dict:
        lanes = {number: title for title, number in self.lanes.items()}
        related = task.get("related_tasks") or {}
        return {
            "title": task["title"],
            "description": plain(task["description"]),
            "done": task["done"],
            "priority": task["priority"],
            "due": date(task["due_date"]),
            "start": date(task["start_date"]),
            "end": date(task["end_date"]),
            "progress": task["percent_done"],
            "repeat": task["repeat_after"],
            "colour": task["hex_color"],
            "attachments": len(task["attachments"] or []),
            "reminders": len(task["reminders"] or []),
            "labels": sorted(label["title"] for label in task["labels"] or []),
            "assignees": sorted(user["username"] for user in task["assignees"] or []),
            "lane": sorted(lanes.get(b["id"], b["title"]) for b in task.get("buckets") or []),
            "relations": sorted([kind, str(other["id"])]
                                for kind, found in related.items() for other in found),
            "comments": [plain(one["comment"]) for one in task.get("comments") or []],
            "references": [f"{r['title']} {r['url']}" for r in references],
        }


def date(value: str | None) -> str:
    return "" if not value or value.startswith("0001") else value


class Plain(HTMLParser):
    """Write HTML in one plain form, so that only a change of the content shows."""

    MARKS = {"strong": "**", "b": "**", "em": "_", "i": "_", "code": "`"}
    BLOCKS = {"p", "ul", "ol", "li", "pre", "br", "div", "blockquote", "hr",
              "h1", "h2", "h3", "h4", "h5", "h6", "table", "tr"}

    def __init__(self):
        super().__init__()
        self.out: list[str] = []

    def handle_starttag(self, tag, attrs):
        values = dict(attrs)
        if tag in self.BLOCKS:
            self.out.append("\n")
        if tag[0] == "h" and tag[1:].isdigit():
            self.out.append("# ")
        if tag == "li":
            box = {"true": "[x] ", "false": "[ ] "}.get(values.get("data-checked") or "", "- ")
            self.out.append(box)
        elif tag == "a":
            self.out.append(f"<{values.get('href')}>")
        self.out.append(self.MARKS.get(tag, ""))

    def handle_endtag(self, tag):
        self.out.append(self.MARKS.get(tag, ""))
        if tag in self.BLOCKS:
            self.out.append("\n")

    def handle_data(self, data):
        self.out.append(data)


def plain(text: str) -> str:
    parser = Plain()
    # A code block may end with a line break or not: it looks the same, and the conversion from
    # Markdown in Vikunja adds one.
    parser.feed(re.sub(r"\n+(?=</code>\s*</pre>)", "", text or ""))
    parser.close()
    lines = (re.sub(r"\s+", " ", line).strip() for line in "".join(parser.out).split("\n"))
    joined = "\n".join(line for line in lines if line)
    return re.sub(r"(?m)^(-|\[[x ]\])\n", r"\1 ", joined)


def show(value) -> str:
    """A value of a state for a message, on one short line."""
    text = json.dumps(value, ensure_ascii=False)
    return text if len(text) <= 160 else text[:157] + "..."
