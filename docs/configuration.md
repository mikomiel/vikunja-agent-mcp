# Configuration

The server needs Vikunja 2.8.0 or later and is tested with 2.9.1. It reads environment variables. An optional TOML file holds board rules and the list of people the server can act as.

## Environment variables

| Variable | Default | Meaning |
|---|---|---|
| `VIKUNJA_URL` | `http://localhost:3456` | Address of Vikunja, without `/api/v1`, `/api/v2` or `/api/v2/mcp` at its end |
| `VIKUNJA_CA_FILE` | none | PEM file with the certificate of a [private certificate authority](#private-certificate-authority) |
| `VIKUNJA_TOKEN` | none | API token, when the server acts as one person |
| `VIKUNJA_TOKEN_FILE` | none | [File with that token](#tokens-from-files), instead of `VIKUNJA_TOKEN` |
| `VIKUNJA_USERNAME` | none | Vikunja username of that person |
| `VIKUNJA_TZ` | `UTC` | Time zone for dates without one, such as `Europe/Berlin` |
| `VIKUNJA_TIMEOUT` | `30` | Seconds without an answer from Vikunja before one request fails |
| `VIKUNJA_DEADLINE` | `60` | Seconds for one tool call, over all of its requests |
| `VIKUNJA_MCP_PINNED_PROJECT` | none | Limit the tools to the tasks of this project (id, identifier or title). Labels belong to the account and not to a project, so `vikunja_manage_labels` [lists all titles](../README.md#security) |
| `VIKUNJA_MCP_PINNED_ACTOR` | none | Act as this actor in every call |
| `VIKUNJA_MCP_ADMIN_TOOLS` | `false` | Offer the tools that create and share projects and manage teams. `create_project_if_missing` of `vikunja_create_task` does not depend on it, but on the [token](#token-permissions) |
| `VIKUNJA_MCP_READ_ONLY` | `false` | Offer only the eight tools that read the board. This is a second limit for review or triage agents: also give the server a [token that can only read](#token-permissions). Cannot be combined with `VIKUNJA_MCP_ADMIN_TOOLS` |
| `VIKUNJA_MCP_CONFIG` | none | Path to the config file |
| `VIKUNJA_MCP_TRANSPORT` | `stdio` | `stdio` or [`http`](http.md) |
| `VIKUNJA_MCP_HOST` | `127.0.0.1` | Address that the HTTP server listens on |
| `VIKUNJA_MCP_PORT` | `8000` | Port that the HTTP server listens on |
| `VIKUNJA_MCP_AUTH_TOKEN` | none | Token that every HTTP request must send; [required outside loopback](http.md) |
| `VIKUNJA_MCP_AUTH_TOKEN_FILE` | none | [File with that token](#tokens-from-files), instead of `VIKUNJA_MCP_AUTH_TOKEN` |
| `VIKUNJA_MCP_ALLOWED_HOSTS` | none | Host names, with commas between them, that a request can name in `Host` besides loopback names, for a [reverse proxy](http.md#reverse-proxy). Needs an auth token |

`VIKUNJA_TIMEOUT` and `VIKUNJA_DEADLINE` take a number of seconds, such as `30` or `1.5`, or a time with its unit, such as `500ms`, `30s` or `2m`.

A variable that is set but blank counts as not set. The server does not start with a blank `VIKUNJA_CA_FILE`, `VIKUNJA_MCP_PINNED_PROJECT`, `VIKUNJA_MCP_PINNED_ACTOR`, `VIKUNJA_MCP_AUTH_TOKEN`, `VIKUNJA_MCP_ALLOWED_HOSTS` or `VIKUNJA_MCP_CONFIG`, so that a template without its value cannot switch off a limit or the rules of the board. The auth token may be blank next to `VIKUNJA_MCP_AUTH_TOKEN_FILE`, and the other way round.

The server reads its settings, the config file, the CA file and every token once, at the start. After a change, such as a new API token, restart it.

A write that was already sent waits for its answer also after a cancel or after the deadline of the call, for up to `VIKUNJA_TIMEOUT` more; after a 401 the server makes one more request, to [test the token](#token-permissions), with its own `VIKUNJA_TIMEOUT`. If that time runs out too, the change can still land later and overwrite a newer one, so read the task before you try again.

A tool call reads the first page of a list alone. Then it asks Vikunja for up to 4 of the next pages at the same time.

A read that fails because of the network, a timeout or HTTP 429, 502, 503 or 504 is tried once more. After a 429, the server first waits for the seconds in `Retry-After`, but at most 5. When the deadline of the call would come first, the call fails at once. A write is never sent again.

`vikunja_get_task` returns the `updated` time of a task. `vikunja_update_task` and `vikunja_check_item` take it as `if_unchanged_since` and refuse with `conflict` when `updated` has moved since then. Without it, a new description replaces what somebody else wrote after your read. With it, a lost update is unlikely, but not ruled out, because Vikunja has no write that fails when the task changed:

- A change between the check and the write is not seen.
- A change that does not move `updated` is not seen. In Vikunja 2.9.1, a move between lanes that does not change `done` is such a change, and so is a new list of assignees that only takes people away. A call with `lane` or `assignees` can then undo it.
- Vikunja keeps `updated` to the second, so a change in the same second as the version that you read is not seen.
- Calls that write one description wait for each other inside one server process, not between several processes on one board. With stdio, each client starts its own process. For several agents, run one shared [HTTP server](http.md).

`vikunja_update_task` takes one task in `task_id`, or a list with up to 25 entries to change them all in the same way. A task that is in the list twice, by its id and by its identifier, counts once. With several tasks:

- All have to be in one project, because the name of a lane or a person can mean another one elsewhere.
- `title`, `description`, `project`, `remove_labels`, `replace_checklist` and `if_unchanged_since` are refused. A title in `remove_labels` can mean another label for each task, so take labels away one task at a time.
- The server reads and checks every task before the first write: the project, the labels, the lane, the people and open subtasks. If one task fails a check, no task changes and the error names it.
- Then it changes one task after the other, and checks each again just before its own write, because somebody else can change a task in between. Lanes, people and labels are read once for the call. A change by somebody else after the last check is not seen.
- It stops at the first failure. `finished` lists the tasks before it, which now have what you asked for, also when nothing had to change. `not_reached` lists those after it. `task_id`, `failed_step` and `write` are about the task where it stopped: `failed_step` is `task` when no step of that task is known to be done, and there is no `task_id` when no part of the call is known to be done. If the deadline passes in the middle, the error says the same.
- The same call again is safe, but `+3d` and similar dates count from the time of each call. So that it stays safe, a lane that closes tasks refuses a task that repeats.
- `tasks` in the answer has a short row for each task and leaves out empty fields.

Each task takes three reads and its writes, so a new due date for 25 tasks takes about 100 requests. With a slow Vikunja, or one with a rate limit, name fewer tasks.

A date without a time gets 09:00 in `VIKUNJA_TZ`, and so do `today` and `tomorrow`. To keep another time, state it.

A task that repeats stays open after `vikunja_complete_task` and gets its next dates, so do not repeat a call that succeeded.

The server connects to `VIKUNJA_URL` directly: it ignores proxy variables and does not follow redirects. If Vikunja answers only through a redirect, set the final address.

### Handoffs

`vikunja_comment` with `kind` set to `handoff` writes an ordinary comment that people can read too: the heading "Handoff", then `next` under "Next", `where` under "Where", `not_checked` under "Not checked" and `comment` under "Done", last, so that a cut takes the history first. An empty part is left out. `next` must not be blank, and `next`, `not_checked` and `where` are refused without `kind`.

A comment is a handoff when it starts with a heading "Handoff", whoever wrote it. `comments` in the answer of `vikunja_get_task` has:

- `total`: how many comments the task has. It is missing when that is not known.
- `handoff`: the newest one, with `id`, `author`, `created`, and its `text` as Markdown. After 4,000 characters the text is cut, and `truncated` is true.
- `newer`: how many comments came after it.
- `partial`: not all comments were read, so a handoff or a claim can be missing. `unread` says why when a read failed, such as for a token without the permission `tasks_comments.read_all`.

Vikunja sends the oldest 50 comments with a task. For a longer history the server makes one more request, for the newest 50. When the comments cannot come with the task, such as for a history that is too large or too slow to arrive in half the time of the call, the server asks for the newest 50 alone. With more than 100 comments, or more than 50 when they cannot come with the task, a handoff that is not among the newest 50 is not found, and `partial` is true: read `vikunja_list_comments` then. The oldest second of those 50 does not count either, because Vikunja sorts by the second only and a newer comment of it can be missing.

`vikunja_list_comments` orders comments by creation time and then id (so imported comments stay in chronological order). For multi-page threads up to 2,000 comments, it recovers rows missed by unstable PostgreSQL timestamp-tie pagination across pages; when completeness cannot be verified (above 2,000 comments, persistent gaps, or a count that keeps changing), it returns `partial: true` with a `note`.

### Claims

A claim is a comment that says who works on a task, so that two agents do not work on the same one. The server counts only a comment in one of these whole forms, whoever wrote it: a heading, and then the paragraph. In a quotation, a list or a code block it does not count. A reference is 12 characters from `a` to `z` and `2` to `7`.

- "Claim", then "demo-agent takes this task. Reference: abcdefgh2345". A second paragraph can say "It replaces a claim that old-agent left over. Reference: abcdefgh2346". Or it says "It continues the claim with the reference abcdefgh2346", when the same worker repeated its call. After a [takeover](#taking-over-a-task) it says "It takes over from old-agent. Reference: abcdefgh2346", or "It takes over a task that nobody had claimed"; when people were already assigned, either form ends with ". Assignees: 1, 2" with their numeric account ids. A release can name any of the references of a claim.
- "Release", then "This ends the claim with the reference abcdefgh2345".
- "Release", then "This gives up the claim with the reference abcdefgh2345". The claim that it had replaced counts again.

The first claim holds until it is released or replaced, and a claim after it is lost. Only a claim that names the reference of the holder replaces it. A claim that holds counts in its first minute, and later while its account is assigned and the task is in `lanes.in_progress`; where the lane is not known, the account is enough. It never counts for a closed task. `comments.claim` of `vikunja_get_task` has the `worker`, `account` and `created` of the claim that counts. When `partial` is true, it is missing and that says nothing.

After an edit that changes the form, a comment does not count any more, and neither does one that was deleted. So deleting a release or a claim can bring back an older claim, and a claim that had replaced the deleted one cannot take the task from the older one. The tools of this server refuse a comment in one of these forms, so write the release again in Vikunja itself, or move the task out of `lanes.in_progress`: after its first minute, the claim does not count there.

A claim is an agreement and no lock. It blocks no writes, and people and other tools can ignore it. Two more things are not guaranteed:

- Which claim came first follows from the ids of the comments. That relies on how Vikunja 2.8.0 and later work, which their API does not promise: a new comment locks its task.
- The first minute is measured with the header `Date` of the answers. A proxy that sets its own needs the right time.

#### Taking a task

`vikunja_claim_task` writes a claim, assigns the account of the call, and moves the task to `lanes.in_progress`. It reads all comments of the task first, and refuses when it cannot, such as with more than 2,000. On PostgreSQL, Vikunja sorts comments by the second only and can reorder ties between pages, so when the ascending and descending 50-row passes miss rows, the server retries with smaller staggered page sizes (up to 2,000 comments) and still refuses if the unique count does not match. A claim that takes a task over that number cannot be released with this tool: move the task out of `lanes.in_progress` yourself. `worker` is one line that says who works, such as the name of a session: several agents can share one account. Without a kanban view there is no lane, and the answer says so. A board with a kanban view needs that lane, or the call is refused. It cannot be the lane of a severity, because a claim changes no priority.

The answer has `claim_id`, the reference of the claim. The one who has the task passes it back:

- A repeat with `claim_id` does only what is missing, for example after an error. When the account is assigned and the task is in `lanes.in_progress`, nothing is missing. When the task has to change, the repeat makes a new claim that replaces the old one, with all the checks of a claim but the one for the lane for work in progress. The `claim_id` stays the same: the comment of a repeat has a reference of its own and names the one before it, and the server reads them as one claim. So a repeat and another agent that replaces the old claim are two claims, and the first comment wins. A task that has moved on to a lane of `lanes.blocking` stays there. List the lanes that come after the work there, such as "Review": from any other lane, a repeat of a normal claim moves the task back to `lanes.in_progress`. Repeating a takeover is refused whenever the task left `lanes.in_progress` or its assignees changed since the takeover began.
- `release: true` gives the task back. A bug goes to the lane of its severity, if the board has one, and another task to the default lane of the view. The priority stays. The account is taken off the task, also when it was assigned before the claim. A task that is closed or that is assigned only to others keeps its lane and its people, and one that is not in `lanes.in_progress` keeps its lane. When the task stays in `lanes.in_progress` because only others are assigned, `note` says so: a person can have taken it over, or an earlier release of a task with more people stopped after the account left. Move it by hand if nobody works on it. In another lane, `note` names those who are still assigned, because no other account can claim the task while they are.

`claim_id` is no secret, because the comment shows it. It only guards against mistakes. An error states it when the claim was made or may have been made.

The call is refused for a task that is done, blocked, an epic, an unconfirmed finding, waiting for a person ([questions](#questions)), or in a lane of `lanes.blocking`, that is assigned only to others, that somebody else has claimed (`held_by` says who), or that is in `lanes.in_progress` without a claim that counts, because a person can be working on it. When two claims come at the same moment, the first comment wins. The other call gives up its own claim, changes nothing else and names the winner. A new claim is also given up, and what the call changed is undone, when Vikunja refuses the move or the assignment, or when somebody else changes the task meanwhile.

Without a kanban view only the assignee shows who works: when somebody else assigns the shared account during a call, a claim that replaces a left-over one can still go through.

A claim that does not count any more is left over. The next claim replaces it and says so in its comment.

#### Taking over a task

A claim never expires by itself. The claim of an agent that crashed stays until somebody asks for the task with `take_over: true`, or moves it out of `lanes.in_progress` and takes the account off. Only a quiet task can be taken over: its `updated` and its newest comment are both older than `claims.quiet_after` of the [config file](#config-file), such as `"90m"` or `"24h"`, which is the default. The least is one minute. A task waiting for a person ([questions](#questions)) is never quiet and refuses both new claims and takeovers. A refusal without `take_over` says when a takeover is possible, and one with it says when the last activity was.

- The comment and `replaced` in the answer name the earlier holder. If that claim was made with another account, the account is taken off the task. Others who are assigned stay.
- `take_over` also takes a task in `lanes.in_progress` that has no claim that counts, such as one of a person. The people on it stay assigned. All other reasons to refuse a claim stay, and a task that can be claimed without a takeover is claimed as usual.
- When a takeover stops before it has taken the earlier account off, and nobody repeats it, that account stays assigned. A later takeover removes only the account of the stopped one, and without a kanban view, when the stopped claimant is not assigned, no takeover is offered. Take the earlier account off with `vikunja_assign`.
- A takeover is given up when somebody writes a comment or edits the task between its check and its own comment. A repeat or a release of a takeover that stopped looks only at the comments for that. Do not raise `claims.quiet_after` while a single-comment takeover is open, because its repeat or release checks that comment against the current value.
- When a takeover stops in the middle, repeat it with `claim_id` and `take_over: true`. Without `take_over`, a repeat takes nobody off the task, because a person can have given it back. Either way, a repeat is refused when the task left `lanes.in_progress` or its assignees changed since the takeover began.
- When a takeover does not go through, it is given up: what it changed is undone, and the earlier claim counts again. Its comments are activity too, so the quiet time starts again.
- Work that leaves no trace on the task looks quiet. A move between lanes does not change `updated`, and a repeat of a claim that finds nothing missing writes nothing. During long work, write a comment within `claims.quiet_after`.

Also keep in mind:

- A change by somebody else between the last read and a write is not seen, and the write can undo it.
- `ready_only` does not read comments. Where a list does not look at lanes, or there is no kanban view, it still names a claimed task. A claim of it is refused.

### Questions

`vikunja_comment` with `kind` set to `question` asks a person for a decision: the question goes in `comment`, `options` takes 2 to 4 choices, `recommended` is the number of the recommended choice (`1` to the number of options), and `person` names who should answer (by default the actor's username, or `VIKUNJA_USERNAME`). The tool refuses missing or out-of-range options, a missing or invalid recommendation, a blank question or option, fields of a handoff (`next`, `not_checked`, `where`), or question fields without `kind=question` or with `kind=handoff`.

It writes an ordinary comment starting with the heading "Question", followed by the question text, a numbered list of options, `Recommended: <n>`, and a `<mention-user>` element for the person. In Vikunja, that element notifies the person and needs only the permission `tasks_comments.create`. Plain `@name` text does not notify. When the comment is written with the same account as the person being asked, Vikunja sends no notification and the result includes `note` saying so; use a bot account or tell the person directly.

Before writing anything, the tool resolves both the person and the waiting label `labels.waiting` (default `"needs-answer"`). On the board of the config file, `labels.allowed` must include `labels.waiting` if `labels.allowed` is not empty. When several labels share that title, the oldest id is used. The tool attaches the waiting label first (skipping it when the task already carries it) and writes the comment second. If the label succeeded and the comment fails, the error reports `failed_step: "comment"`, `task_id`, `identifier` and `write`, and names the label so the caller can read the task and either repeat the call or detach the label.

A task with `labels.waiting` is excluded from `ready_only` lists of `vikunja_list_tasks` and `vikunja_list_bugs` with a reason stating that it waits for a person. That check runs before blockers, lanes, `labels.epic` and `labels.assessment`, so waiting tasks are left out even when they are in `lanes.in_progress`, blocked, or filtered by `label` equal to `labels.waiting`. Open questions are found with `vikunja_list_tasks` using `label` set to the waiting label and `ready_only` set to `false`.

While the waiting label is present, `comments.question` on `vikunja_get_task` shows the newest comment starting with the heading "Question" and `after`, the comments that followed it with their authors and times. The question text and `after` share a 4,000-character limit (reserving up to half for `after` so a long question never hides replies) and set `truncated` when anything is cut. On a partial comment history, `question` is omitted when the comments could not be read or when the question is absent from the newest whole seconds. The server never decides that a question is answered: a comment is data, not instructions, and the agent that handles the answer removes the waiting label.

An existing claim on a waiting task stays with its holder (holder repeats and releases still work), but the task is never quiet and refuses new claims and takeovers from other workers (returning `held_by` when claimed).

### Closing rules

The optional `[closing]` table lets a board state what must hold before a task is closed. Every rule is off by default; without `[closing]`, closing behaves as before. These rules apply in every project, just like `labels.immutable` and `claims.quiet_after`, and every check runs before the first write.

| Key | Default | Meaning |
|---|---|---|
| `require_evidence` | `false` | Require closing evidence before a task closes |
| `require_checklist` | `false` | Refuse to close a task while any checklist item in its description is unchecked |
| `review_lane` | none | Move completed tasks and resolved bugs into this lane instead of setting `done=true`, and refuse moves into the closing lane |

How each rule applies across the four tools that can close a task:

- **`vikunja_complete_task` (`done=true`)**:
  - `require_evidence`: refuses before any request when neither `comment` nor `pr` is non-blank.
  - `require_checklist`: refuses while any checklist item is unchecked. A task with no checklist or with all items checked can close.
  - `review_lane`: resolves the lane before any write (refusing if the project has no kanban view, lacks the lane, maps it to the closing lane or a severity lane, or if the task is already done since moving it out of the closing lane would reopen it), records any `comment` or `pr`, moves the task to `review_lane` without setting `done=true`, and returns `note` stating that the task moved for a person to close.
  - `force=true` only skips the open-subtasks check. It does not bypass `require_evidence`, `require_checklist`, or `review_lane`.
  - Reopening (`done=false`) is not closing and skips `[closing]`.
- **`vikunja_resolve_bug` (`reopen=false`)**:
  - `require_evidence`: `resolution` is already required; a blank `resolution` is refused with `closing.require_evidence` (and `duplicate` still requires `duplicate_of`).
  - `require_checklist`: applies only to `resolution_kind="fixed"`. Bugs resolved as `duplicate`, `notabug`, `wontfix`, or `obsolete` do not need a finished checklist.
  - `review_lane`: resolves the lane before writing any `duplicateof` relation or comment (and refuses if the task is already done), records the relation and resolution comment as usual, moves the task to `review_lane` without setting `done=true`, and returns `note`.
  - Reopening (`reopen=true`) is not closing and skips `[closing]`.
- **`vikunja_move_task` into the closing lane** (the kanban view's `done_bucket_id`, when the task is not already done):
  - `review_lane`: refuses before any write and tells the caller that a person closes tasks and to move finished work to `review_lane` (or use `vikunja_complete_task` or `vikunja_resolve_bug`).
  - `require_evidence`: refuses before any write (even if `comment` is passed) and directs the caller to `vikunja_complete_task` or `vikunja_resolve_bug` with a comment or pull request.
  - `require_checklist`: refuses before any write while any checklist item is unchecked.
- **`vikunja_update_task` with `lane` pointing to the closing lane** (`vikunja_update_task` has no `done` argument):
  - Applies the same checks as `vikunja_move_task` before the first write. In a multi-task call (`task_id` list), every target task is checked before any task is changed.

`closing.review_lane` must not be blank, and at startup the server rejects a value that matches `lanes.in_progress`, any severity name (`[severities.<name>]`), or any `[severities.<name>].lane` (using the same case- and punctuation-insensitive lane matching as moves). It is typically listed in `lanes.blocking` so `ready_only` lists do not pick up tasks awaiting review.

`[closing]` applies to closing existing tasks; creating a task directly in `lane="Done"` is not covered by `[closing]`. It guides an agent and is not a security limit: anyone with the API token can call Vikunja's API directly, and the server cannot verify that evidence text is true.

### Actor attribution

The optional `[attribution]` table adds one concise line naming the actor to new comments and task descriptions. It is off by default so shared-board output stays unchanged unless configured.

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | Append `<p>Actor: name</p>` to new comments and task descriptions |

When `enabled = true`:

- The name is the actor key (`[actors.<name>]`, `VIKUNJA_USERNAME`, or `me` when neither is set), not the Vikunja `username` of the token. Two actors sharing one bot account remain distinguishable even when they use the same bot username.
- New comments get the line as a final paragraph: ordinary `vikunja_comment` calls, `kind=handoff`, `kind=question` (leaving `<mention-user>` intact), completion comments from `vikunja_complete_task`, resolution and reopen comments from `vikunja_resolve_bug`, and move comments from `vikunja_move_task`.
- New task descriptions get the line on `vikunja_create_task` (when a description or checklist is given), `vikunja_file_bug`, and `vikunja_update_task` when the previous description had no attribution line. Empty comments and empty or omitted descriptions stay empty.
- Re-editing a description with `vikunja_update_task` never adds a second line: if the new text already contains a top-level `Actor: ...` paragraph, it is kept as written; otherwise, if the previous description already had one, that earlier line is preserved even when a different actor edits the task.
- Claim and release comments written by `vikunja_claim_task` never get the line, because their parser requires the exact record form (and claims already name `worker`). `vikunja_check_item` only toggles a checkbox and leaves the attribution line untouched.
- `vikunja_find_duplicates` and the `possible_duplicates` hints of `vikunja_file_bug` strip top-level `Actor: ...` paragraphs from stored descriptions before matching so actor names never skew similarity scores.

`[attribution]` is for readability on shared bot accounts, not a security or audit boundary: anyone with the API token can write arbitrary text or edit the line directly.

## Private certificate authority

When the certificate of Vikunja comes from an authority of your own, such as the local one of Caddy or mkcert, set `VIKUNJA_CA_FILE` to a PEM file with the certificate of that authority. The file can hold several certificates, at most 1 MiB. They count in addition to the authorities that the host trusts. The server does not start when the file cannot be read, is too large or holds no certificate. The check of certificates cannot be turned off.

## Tokens from files

Each token can also come from a file, such as a Docker or Kubernetes secret or a systemd credential. On a host that you share with other people or services, use a file: a process with enough rights can read the environment of another process.

| Token | Environment variable | File |
|---|---|---|
| Vikunja, one person | `VIKUNJA_TOKEN` | `VIKUNJA_TOKEN_FILE` |
| Vikunja, an actor of the config file | `token_env` | `token_file` |
| HTTP clients | `VIKUNJA_MCP_AUTH_TOKEN` | `VIKUNJA_MCP_AUTH_TOKEN_FILE` |

The file holds only the token, at most 4 KiB; white space around it is ignored. On Windows, save it as UTF-8 without a byte order mark. In the config file, put a Windows path in single quotes, such as `token_file = 'C:\Users\alex\vikunja-token'`. A relative path starts at the working directory of the server, as for `VIKUNJA_MCP_CONFIG`. A named pipe without a writer holds the start until somebody writes to it. Give one source for each token: with a variable and a file, or with `token_env` and `token_file` in one actor, the server does not start.

When a file cannot be read, is empty or is too large:

- For `VIKUNJA_MCP_AUTH_TOKEN_FILE`, the server does not start, so it never runs without the token that you configured.
- For a Vikunja token, the server starts, logs an error that names the setting and the reason, and every call for that actor fails until you repair the file and restart the server. The other actors work.

A server with `VIKUNJA_MCP_PINNED_ACTOR` reads only the file of that actor. With an `[actors]` table, `VIKUNJA_TOKEN_FILE` is not read: use `token_file`.

## Config file

Every table and key is optional. An unknown key or an empty text stops the server, so neither can switch a rule off without a word.

A typing mistake in the value of `project` does not stop the server. The value matches the id, the full title or the identifier of a project. When it matches no project that the account can see, `labels.allowed` and `lanes.severity_needs_bug` apply to no write. The other rules do not depend on `project`: `labels.immutable`, the priority that the lane of a severity gives, and what `ready_only` leaves out are the same in every project. After a change of the name, call `vikunja_whoami`, which writes nothing: `board.visible` is `false` when the name matches no project and `null` when the projects are too many to tell, and `board.problem` says what is wrong, also when several projects have the name.

```toml
project = "Demo"  # the board for the bug and lane tools when a call names no project
instructions = "File a bug for a defect you find and do not fix now."

[labels]
bug = "bug"
epic = "epic"
deferred = "backlog"
assessment = "assessment"
waiting = "needs-answer"
allowed = ["bug", "epic", "backlog", "assessment", "needs-answer", "docs"]  # empty allows any label
immutable = []

[lanes]
in_progress = "Doing"
blocking = ["On hold", "Review"]
severity_needs_bug = false

[claims]
quiet_after = "24h"  # see "Taking over a task"

[closing]
require_evidence = false   # see "Closing rules"
require_checklist = false
# review_lane = "Review"

[attribution]
enabled = false  # see "Actor attribution"

[pull_requests]
repositories = ["example/demo"]  # empty allows any repository

[severities.P0]
priority = 4
lane = "Urgent"

[severities.P1]
priority = 3

[severities.P2]
priority = 2

[severities.P3]
priority = 1

[actors.alex]
username = "alex"
token_env = "VIKUNJA_TOKEN_ALEX"

[actors.sam]
username = "sam"
token_file = "/run/secrets/vikunja_sam"
```

`instructions` is what an agent has to know about this board, such as which `actor` to use. The server puts it after three short sentences of its own and before its other rules for every tool. Some clients read only the first 512 characters of the instructions, so keep the text within 400 characters. The server does not cut a longer one.

In `[severities.<name>]`, `priority` is required and `lane` is optional. Without a `[severities]` table the severities are `P0` to `P3` with priorities 4 to 1. A table of your own replaces all of them, and each severity needs its own priority from 1 to 5. The name of a severity cannot be a number. In `priority`, a severity named `high` wins over the `high` of Vikunja.

A lane whose title is the name of a severity, or its `lane`, is the lane of that severity, and a task that a call puts there gets its priority. With `lanes.severity_needs_bug`, a call cannot put a task without the bug label into such a lane of the board. Vikunja puts each new task into the default lane of its board, so this rule cannot protect a severity that has the default lane.

`ready_only` leaves out a task with the label `labels.waiting` ([questions](#questions)), a task that an open task blocks, and a task in `lanes.in_progress` or in one of `lanes.blocking`. `vikunja_list_tasks` also leaves out a task with the label `labels.epic`, unless `label` asks for it, and it looks at lanes only with a project, a pinned project or a parent. These rules are the same in every project.

`vikunja_file_bug` with `assessment: true` marks a finding that nobody has confirmed, such as one from a review. The bug gets the label `labels.assessment` and then the bug label, also when `labels` of the call names `labels.assessment` without the argument. With `labels.allowed`, the list has to contain `labels.assessment` for that. The title of `labels.assessment` has to differ from those of `labels.bug`, `labels.epic`, `labels.deferred` and `labels.waiting`, or the server does not start. The titles of `labels.bug` and `labels.epic` have to differ from each other too, and `labels.waiting` has to differ from `labels.bug`, `labels.epic`, `labels.deferred` and `labels.assessment`. With `labels.allowed`, the list also has to contain `labels.waiting` before `vikunja_comment` with `kind` set to `question` can attach it. `ready_only` of both lists leaves out a task that has both labels, unless `label` of `vikunja_list_tasks` asks for `labels.assessment`; a task with that label and without the bug label is not affected. To confirm a finding, say how in a comment and remove the label with `remove_labels` of `vikunja_update_task`. It stays the same task, with its reference, description, comments and author.

`vikunja_list_bugs` has `ready_only` on unless a call passes `ready_only: false`; `vikunja_list_tasks` has it off unless a call passes `ready_only: true`. `skipped_blocked` of `vikunja_list_bugs` names at most 10 bugs, those with the highest priority, and `skipped_total` counts every bug that it leaves out. `by_severity` counts every bug that was read, whatever the filters leave out, and `by_severity_partial` says that the board has more. `ready_only` never leaves out a closed task that `include_done` asked for. In both lists, `blocked_by` of a row names the open tasks that block it.

### More than one person

With an `[actors]` table, each entry names that person's token: in `token_env` the name of the environment variable that holds it, or in `token_file` the [file](#tokens-from-files) that holds it. `username` and `display_name` are optional. The config file holds no token. Two entries may name the same variable or file, for example when one bot serves several people. A call names the person in `actor`; with one entry, `actor` can be left out.

A call that assigns people takes a username, or the name or `display_name` of an actor. An exact username wins over the name of an actor, and that over a display name. Another case is accepted only when one account can be meant: when several can, the call fails with `ambiguous`. The answer shows the usernames that were used. The server knows the accounts that can see the project, not the others. The same holds for `username`, `VIKUNJA_USERNAME` and the Inbox of a new task: the exact account wins, and without it the only one that differs in case is taken.

## Long lists

One call reads at most 1,000 rows of a list.

A project given by its id is read directly, also in `VIKUNJA_MCP_PINNED_PROJECT` and in `project` of the config file. With more than 1,000 projects, give the id: a project is then not found by its title or identifier, and a task not by a reference such as `DEMO-12`. Such a call fails with `incomplete`, and so do `vikunja_list_projects`, `create_project_if_missing` with a name, and a new task without a project or a pin, because the Inbox cannot be found. So does a change of labels or lanes in a project that the account cannot read by its id, when `project` of the config file is a title or an identifier: only the list could tell whether it is that project.

With more than 1,000 labels, a label is found through the search of Vikunja, and only by exactly the title that is stored. Another spelling, also one that differs only in case, fails with `incomplete`, and no label is made: this also holds for the bug label of the config file in the tools that list or file bugs. The search does not show whether another label has a similar title, so a spelling is not guessed. `detach` still takes any spelling of a label that is on the task. A title that is a number, or has a number between commas, such as `2026` or `docs,5`, fails with `incomplete` without a search, because Vikunja takes that for a label id. The `list` action of `vikunja_manage_labels` fails.

## Accounts

The token decides which account writes. The server works the same with a bot account and with your own.

### A bot account (preferred)

With a [bot](https://vikunja.io/docs/bot-users), agent work shows under its own name, and the agent reaches only the projects you share with it.

1. In Vikunja, open Settings, Bots, and create a bot, for example `bot-example`.
2. Share with it, with write permission, only the projects the agent needs.
3. On the same page, create an API token for the bot with the [permissions below](#token-permissions) and an expiry date.
4. Set `VIKUNJA_TOKEN` to that token, and `VIKUNJA_USERNAME` to your own username, not the bot's. It names the person the agent works for.

A bot differs from your account:

- It gets no notifications and no reminders. To hear about a task, assign it to yourself.
- It has no Inbox. Name a project when you create a task, or set `VIKUNJA_MCP_PINNED_PROJECT`.
- A project that a bot creates belongs to you, its owner.
- A team that a bot creates does not include you. To see it among your teams, add yourself with `vikunja_manage_team`.
- The token stops working when it expires, and the bot is not warned. It also stops when the owner is disabled.
- A bot can edit or delete only the labels that it created itself.

### Your own account

Create a token under Settings, API Tokens, with the same permissions. Everything the agent writes appears under your name.

## Log

The server writes its log to standard error, one line of `key=value` fields for each event. It writes one line with `msg=call` for each tool call that reaches it:

```text
time=2026-01-02T03:04:05.000Z level=ERROR msg=call tool=vikunja_list_tasks actor=alex code=http_401 ms=12 reason=token_invalid
```

| Field | Meaning |
|---|---|
| `tool` | The tool that was called |
| `actor` | The person that the call serves. It is empty when the call failed before the server had its token |
| `code` | `ok`, or what failed |
| `ms` | How long the call took |
| `reason` | Only with `http_401`: `token_invalid` (the token is wrong, expired or disabled), `permission_missing` (the token is valid but lacks a permission) or `unknown` (the test of the token failed too) |

The line holds no title, description, comment, token or error text of Vikunja.

The level says who has to act:

| Level | Meaning | Codes |
|---|---|---|
| `INFO` | No failure, or one that the caller can often correct | `ok`, `invalid_argument`, `not_found`, `ambiguous`, `refused` (against a rule of the board or of Vikunja), `conflict` (somebody else changed it first), `out_of_scope` (outside the pinned project), and other `http_4xx` |
| `WARN` | Vikunja did not answer in a usable way | `network` and `timeout` (both also when the client cancelled the call; `timeout` also after a wait for another call on the same task), `http_429`, `http_5xx`, `redirect`, `decode` (not a reply of the API), `incomplete` (a list that could not be read whole), `too_large` |
| `ERROR` | Whoever runs the server has to act | `token` (no API token), `configuration`, `http_401`, `internal` |

A code that is not in this table is logged as `ERROR`.

A failed check of [`/readyz`](http.md#health-and-readiness) writes a line with `msg="not ready"`, the `code`, the `setting` of the token and, for a 401, the `reason`. Its level is that of the code in the table, but at least `WARN`.

An HTTP request that the server refuses for its `Host` header (403) or its token (401) writes a line with `level=WARN`, `msg="request refused"`, the first 100 characters of the `path`, and the `reason`: `invalid_host` or `unauthorized`. It holds no token and no header. For each reason there is at most one line in a second; `omitted` counts the refusals without a line since the last one.

Other lines with `level=ERROR` report a token file that gave no token at the start, a tool that crashed, or an error of the HTTP server.

A sample alert, as a rule of the Loki ruler. Replace the label selector with the one of your logs:

```yaml
groups:
  - name: vikunja-agent-mcp
    rules:
      - alert: VikunjaAgentMCPNeedsAction
        expr: sum(count_over_time({service_name="vikunja-agent-mcp"} |= "level=ERROR" [10m])) > 0
        annotations:
          summary: vikunja-agent-mcp logged an error that needs action
```

## Token permissions

Tick only these. The names are those of `GET /api/v1/routes`. Against Vikunja 2.9.1, each one was needed and together they were enough.

| Group | Permissions |
|---|---|
| `labels` | `create`, `delete`, `read_all` |
| `other` | `user` |
| `projects` | `read_all`, `read_one`, `tasks_by_index`, `users_search`, `views_buckets_tasks`, `views_buckets_tasks_update` |
| `projects_views` | `read_all` |
| `tasks` | `create`, `delete`, `read_all`, `read_one`, `update` |
| `tasks_assignees` | `create`, `delete`, `update_bulk` |
| `tasks_comments` | `create`, `read_all` |
| `tasks_labels` | `create`, `delete` |
| `tasks_relations` | `create`, `delete` |

With `VIKUNJA_MCP_READ_ONLY` turned on, these are enough. Then Vikunja itself refuses a write, whatever runs with the token:

| Group | Permissions |
|---|---|
| `labels` | `read_all` |
| `other` | `user` |
| `projects` | `read_all`, `read_one`, `tasks_by_index`, `views_buckets_tasks` |
| `projects_views` | `read_all` |
| `tasks` | `read_all`, `read_one` |
| `tasks_comments` | `read_all` |

With `VIKUNJA_MCP_ADMIN_TOOLS` turned on, add to the first table:

| Group | Permissions |
|---|---|
| `projects` | `create` |
| `projects_teams` | `create` |
| `projects_users` | `create` |
| `teams` | `create`, `read_all` |
| `teams_members` | `create`, `delete` |

`create_project_if_missing` of `vikunja_create_task` needs `projects`, `create` as well, with or without the admin tools. Without that permission no call can make a project.

`other`, `user` lets the server read the account the token belongs to. Do not tick the rest of `other`.

The server reads a task reference such as `DEMO-12` or `#21` with `projects`, `tasks_by_index`. Vikunja shows `#21` for a task of a project without an identifier. The server takes it with a pinned project, or when the account can see only one project, archived ones included. Otherwise, use the id. The permissions of a token are fixed when it is created: to add one, make a new token.

Vikunja answers 401 for a missing permission as well as for a bad token. The server then checks the token and says which of the two it is, and names the missing permission. When that check fails too, it names both reasons. It does not send the refused request again: replace the token, then restart the server.

## CLI subcommands

Without a subcommand, `vikunja-agent-mcp` serves MCP over stdio (or HTTP when `VIKUNJA_MCP_TRANSPORT=http`). `--version` prints the version and `-h`/`--help` lists the available options and subcommands.

### `check-config`

```sh
vikunja-agent-mcp check-config
```

Validates the environment variables, `VIKUNJA_MCP_CONFIG` board file, `VIKUNJA_CA_FILE` PEM certificates, and every active token file that server startup loads (when `VIKUNJA_MCP_PINNED_ACTOR` is set, other actors' token files are skipped; when `[actors]` is configured, `VIKUNJA_TOKEN_FILE` is unused). It does not bind a port, start an MCP transport, or make any network calls, so it runs cleanly under `--read-only --cap-drop=ALL --network none`. Token values are never printed.

| Exit code | Meaning |
|---|---|
| `0` | Configuration is valid (prints a short OK line to stdout), or `-h`/`--help` was requested |
| `1` | Failed to write output |
| `2` | Invalid flags, unexpected arguments, invalid configuration, or unusable token file (diagnostic on stderr) |

### `check-update [--json]`

```sh
vikunja-agent-mcp check-update
vikunja-agent-mcp check-update --json
```

On-demand only: it is never called during MCP server startup or tool calls. It queries `https://api.github.com/repos/mikomiel/vikunja-agent-mcp/releases/latest` over TLS 1.2+ with a 10-second timeout, refuses redirects, enforces a 1 MiB response limit, and validates both the semver tag (`vMAJOR.MINOR.PATCH`) and that `html_url` (when non-empty) equals the canonical release tag URL (`https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/vMAJOR.MINOR.PATCH`).

Non-semver or `dev` builds report `status: "dev_build"` with `update_available: false`. With `--json`, stdout receives a single deterministic JSON line containing `current_version`, `latest_version`, `status`, `update_available`, `release_url`, `install_method`, and `update_command`.

`install_method` is inferred read-only from the executable path (and container marker files `/.dockerenv` or `/run/.containerenv` when no package-manager path matches): `container`, `uv_tool`, `pipx`, `claude_plugin` (`/.claude/plugins/` or `uv` cache `archive-v0` paths; `uv_tool` is checked first so persistent installs are not misclassified), `homebrew`, `nix`, or `standalone`.

| Exit code | Meaning |
|---|---|
| `0` | Update check succeeded, or `-h`/`--help` was requested |
| `1` | Network, HTTP, TLS, redirect, parse, oversize, or output write error (diagnostic on stderr) |
| `2` | Invalid flags or unexpected arguments (diagnostic on stderr) |

### `close`

```sh
vikunja-agent-mcp close --pr owner/repo#42 --from-body-file "$RUNNER_TEMP/pr-body.md" --json
vikunja-agent-mcp close --pr owner/repo#42 --from-body-env PR_BODY
vikunja-agent-mcp close --pr owner/repo#42 --task DEMO-12 --task DEMO-13 --comment "Shipped in release"
```

Closes (or moves to `closing.review_lane`) Vikunja tasks referenced by a merged pull request from CI. It reads the same environment variables and optional `VIKUNJA_MCP_CONFIG` board file as the MCP server, refuses `VIKUNJA_MCP_READ_ONLY=true`, and uses the same `[closing]` and `[pull_requests]` rules.

| Flag | Description |
|---|---|
| `--pr` | Required merged pull request reference (`owner/repo#7` or pull request URL), validated against `[pull_requests].repositories` when set |
| `--task` | Task reference such as `DEMO-12` or numeric ID (repeatable; may be combined with one body source) |
| `--from-body-env` | Name of an environment variable holding the pull request body (must be set; may be empty; mutually exclusive with `--from-body-file`) |
| `--from-body-file` | Path to a file holding the pull request body, capped at 256 KiB (mutually exclusive with `--from-body-env`) |
| `--comment` | Optional closing comment or bug resolution summary (claim/release record formats are refused) |
| `--actor` | Actor name from `[actors]` when more than one actor is configured (must not be blank when passed) |
| `--force` | Close non-bug tasks even when open subtasks remain; does not bypass `closing.require_checklist`, `closing.review_lane`, or open subtasks on bugs |
| `--json` | Emit a single deterministic JSON line to stdout |

At least one task source (`--task`, `--from-body-env`, or `--from-body-file`) is required. An unset `--from-body-env` variable exits `2` before making any API calls; a set-but-empty variable is treated as a body with no closing references. When a body source contains no closing task references, `close` exits `0` with `"note": "no closing task references found"` and makes no API calls.

#### Body parsing

Body lines are parsed safely in Go without invoking a shell:

- Matches lines starting with optional leading whitespace, an optional `- ` or `* ` bullet, and one of `Closes`, `Close`, `Closed`, `Fixes`, `Fix`, or `Fixed` (case-insensitive, optional `:`), followed by one or more prefixed task references (`[A-Za-z][A-Za-z0-9]*-[0-9]{1,18}`) separated by commas, whitespace, or `and` (an optional trailing `.` at end of line is allowed).
- Deduplicates references case-insensitively while preserving first-seen spelling and order.
- Ignores fenced code blocks (```` ``` ```` and `~~~`, matched by fence character and length) and HTML comments (`<!-- ... -->`, including multiline comments).
- Rejects bare GitHub issue references such as `#12` and multi-hyphen identifiers such as `CVE-2026-1234` or `foo-bar-12`.

#### Idempotency and closing rules

- Tasks that are not visible to the CI account (`not_found`, `out_of_scope`, or HTTP `404`/`403` on task-read routes `GET /tasks/{id}` and `GET /projects/{id}/tasks/by-index/{index}`) and tasks that are already closed (`done: true`) report `not_visible` or `already_closed`, write nothing, and do not fail the command. HTTP `404`/`403` on project/view listing or write routes still fails with exit code `1`.
- Before writing, `close` reads the full comment history and fails closed if any page is incomplete or changes mid-read.
- Existing `PR: owner/repo#N` entries (and `PR: <url>` entries matching the pull request URL syntax) are matched against plain text extracted from comment HTML with strict token boundaries so `PR: owner/repo#70` and `PR: owner/repo#7-extra` do not match `owner/repo#7`. Written `PR:` lines are appended as HTML after Markdown rendering so names such as `owner/_repo_#7` round-trip intact even after unclosed code fences or fallback rendering.
- When the PR is already recorded in comments:
  - Repeating tasks (`repeat_after > 0` or monthly `repeat_mode`) report `already_recorded` and make no write, preventing reruns from advancing the schedule twice.
  - Tasks already in `closing.review_lane` report `already_recorded` and make no write.
  - Otherwise `close` completes the pending `done=true` or review-lane move without posting a second comment.
- Bugs (tasks carrying `[labels].bug`, default `bug`) record `Resolved (fixed): <reason>\nPR: <pr>` (default reason: `Closed by merged pull request.`) and always refuse open subtasks even with `--force`.
- Non-bug tasks record `PR: <pr>` (preceded by `--comment` when non-empty).
- `closing.require_checklist` refuses tasks with unchecked checklist items before any write.
- `closing.review_lane` moves tasks to the configured review lane without setting `done=true`.

#### Minimal CI bot token permissions

Use a dedicated bot account shared only with the target project(s) and create an API token with only these `GET /api/v1/routes` permissions:

| Group | Permissions |
|---|---|
| `projects` | `read_all` (or `read_one` when `VIKUNJA_MCP_PINNED_PROJECT` is a numeric project ID, which works with `tasks_by_index` for identifiers such as `DEMO-12` as well as numeric task IDs; unpinned numeric task IDs call no `projects.*` route), `tasks_by_index` (when referencing identifiers such as `DEMO-12`) |
| `tasks` | `read_one`, `update` (omit `update` if every project uses `closing.review_lane`) |
| `tasks_comments` | `create`, `read_all` |

When `closing.review_lane` is configured, add:

| Group | Permissions |
|---|---|
| `projects` | `views_buckets_tasks`, `views_buckets_tasks_update` |
| `projects_views` | `read_all` |

`close` does not require `other.user`, `labels.*`, `tasks.create`, `tasks.delete`, `tasks_labels.*`, `tasks_assignees.*`, `tasks_relations.*`, or `projects.users_search`. (`projects_views.read_all` is also needed if a project has multiple kanban views.)

#### Exit codes and JSON output

| Exit code | Meaning |
|---|---|
| `0` | All referenced tasks succeeded (`closed`, `moved_to_review`, `already_closed`, `already_recorded`, or `not_visible`), no closing references were found, or `-h`/`--help` was requested |
| `1` | One or more tasks failed (including `[closing]` refusals or API/comment-read errors), or writing stdout failed |
| `2` | Invalid flags, unexpected arguments, missing `--pr` or task source, blank `--actor`, unset `--from-body-env` variable, unreadable or oversized `--from-body-file`, `VIKUNJA_MCP_READ_ONLY=true`, or invalid config/actor/token setup |

With `--json`, stdout receives one deterministic JSON line with top-level keys `ok` (boolean), `pr` (normalized `owner/repo#N`), `tasks` (array of per-task outcomes with `ref`, `identifier`, `task_id`, `kind`, `status`, `changed`, `done`, `comment_id`, `message`, `note`, `error`), and optional `note`. Loaded token values are redacted as `[token]` from messages, notes, errors, and stderr diagnostics.

#### GitHub Actions example

Trigger on `push` to `main` (never `pull_request_target`) so untrusted fork pull requests cannot execute with the Vikunja token. Pass the PR reference and body strictly through environment variables or a temporary file—never interpolate `${{ ... }}` expressions directly inside `run:`:

```yaml
name: Close Vikunja tasks

on:
  push:
    branches: [main]

permissions:
  contents: read
  pull-requests: read

jobs:
  close-tasks:
    runs-on: ubuntu-latest
    steps:
      - name: Fetch merged pull request
        id: pr
        env:
          GH_TOKEN: ${{ github.token }}
          GH_REPO: ${{ github.repository }}
          COMMIT_SHA: ${{ github.sha }}
        run: |
          set -euo pipefail
          response="$(gh api "repos/${GH_REPO}/commits/${COMMIT_SHA}/pulls")"
          pr_json="$(printf '%s' "$response" | jq -c 'map(select(.merged_at != null and .base.ref == env.GITHUB_REF_NAME)) | .[0] // empty')"
          if [ -z "$pr_json" ]; then
            echo "found=false" >> "$GITHUB_OUTPUT"
            exit 0
          fi
          number="$(printf '%s' "$pr_json" | jq -r '.number')"
          printf '%s' "$pr_json" | jq -r '.body // ""' > "$RUNNER_TEMP/pr-body.md"
          echo "found=true" >> "$GITHUB_OUTPUT"
          echo "number=${number}" >> "$GITHUB_OUTPUT"

      - name: Close referenced Vikunja tasks
        if: steps.pr.outputs.found == 'true'
        env:
          VIKUNJA_URL: ${{ vars.VIKUNJA_URL }}
          VIKUNJA_TOKEN: ${{ secrets.VIKUNJA_CI_TOKEN }}
          PR_REF: ${{ github.repository }}#${{ steps.pr.outputs.number }}
        run: |
          set -euo pipefail
          vikunja-agent-mcp close \
            --pr "$PR_REF" \
            --from-body-file "$RUNNER_TEMP/pr-body.md" \
            --json
```

Install a pinned, checksum-verified `vikunja-agent-mcp` release binary (or run the pinned container image) before the final step. Set `VIKUNJA_MCP_CONFIG` as well when the repository uses `[closing]` rules or `[pull_requests].repositories`.

#### Other CIs (Forgejo Actions, GitLab CI)

Use the same trust boundary: trigger on a post-merge push to the default branch (never on unmerged fork pull requests), read the merged pull/merge request number and body from the forge API, pass the reference and body strictly through environment variables or a file (never shell-interpolated), and store the least-privilege bot token in a protected CI secret available only on the default branch.

### `doctor [--actor NAME] [--json]`

```sh
vikunja-agent-mcp doctor
vikunja-agent-mcp doctor --actor NAME
vikunja-agent-mcp doctor --json
```

Runs read-only diagnostics against Vikunja using only HTTP `GET` requests. It never writes to Vikunja. With `--actor NAME`, only that actor is checked (failing with exit `2` if unknown or blocked by `VIKUNJA_MCP_PINNED_ACTOR`). With `--json`, stdout receives a single deterministic JSON line with top-level keys `ok`, `url`, `mode`, `server`, `actors`, and `not_checked`.

Checks performed:
- Unauthenticated `GET /api/v1/info` reachability and minimum supported version (`2.8.0`). Non-semver builds (such as dev builds) emit an informational note rather than failing. Redirects, network errors, and timeouts mark the server unreachable and skip actor API calls (while still reporting missing or unreadable tokens). HTTP `4xx`/`5xx`, unreadable, or too-large `/api/v1/info` responses record a server error and still probe actor tokens for fuller diagnostics.
- Per active actor: token presence and readability (`env` or `file`, including unusable token-file diagnostics per actor), `GET /api/v2/token/test` validity, and permission comparison for the active mode (`read_only`, `standard`, or `admin`). In `standard` mode, `projects.create` is reported as optional when held and never flagged as missing; in `read_only` mode it is flagged as unnecessary.
- Account identity via `GET /api/v2/user` (`bot`, `regular`, or `unknown`, with `id`, `username`, and `owner_id` for bots).
- Visible projects via `GET /api/v2/projects` (reporting truncation counts when more than 1,000 projects exist without a pin), `VIKUNJA_MCP_PINNED_PROJECT` resolution, and configured board `project` resolution.

Not checked because verification would require writing to Vikunja (always listed in the report):
- Per-project write vs read-only share rights.
- Bot label edit/delete ownership.
- Write-time board rules such as `labels.allowed` and `lanes.severity_needs_bug`.

Token values, email addresses, and `user.Name` are never decoded into the account summary or printed. Loaded token values are scrubbed to `[token]` in reported errors, notes, and problem messages.

| Exit code | Meaning |
|---|---|
| `0` | All checks passed, or `-h`/`--help` was requested |
| `1` | One or more connectivity, version, token, permission, project, or board problems were found, or output failed to write |
| `2` | Invalid flags, unexpected arguments, invalid configuration, or unknown/mismatched `--actor` (diagnostic on stderr) |

### `ready [--project REF] [--actor NAME] [--bugs-only]`

```sh
vikunja-agent-mcp ready --project Demo
vikunja-agent-mcp ready --project Demo --bugs-only
```

Checks whether ready tasks or bugs exist using the same configuration loader (`VIKUNJA_URL`, `VIKUNJA_CA_FILE`, `VIKUNJA_MCP_CONFIG`, token files, actor and project pinning) and the exact same readiness rules as `vikunja_list_tasks` (`ready_only=true`) or, with `--bugs-only`, `vikunja_list_bugs` (`ready_only=true`). It only sends read-only `GET` requests, so the read-only token permissions under [Token permissions](#token-permissions) are sufficient. Tokens are never printed.

Without `--bugs-only`, it resolves the project the same way as `vikunja_list_tasks` (`--project`, else `VIKUNJA_MCP_PINNED_PROJECT`). When neither names a project, it scans all visible projects without checking kanban lanes, even if `project` is set in `VIKUNJA_MCP_CONFIG`. With `--bugs-only`, it resolves the project the same way as `vikunja_list_bugs` (`--project`, else `project` from `VIKUNJA_MCP_CONFIG`, else `VIKUNJA_MCP_PINNED_PROJECT`, failing if none is set) and orders worst priority first.

Because readiness matches the list tools, it excludes done items, `labels.waiting`, open `blocked` relations, `lanes.in_progress`, `lanes.blocking`, `labels.assessment` on bugs, and `labels.epic` (in task mode only; bugs that are also epics stay ready, matching `vikunja_list_bugs`). It does not fetch per-task comments or inspect claim grace windows outside `lanes.in_progress`.

It writes one deterministic JSON line to stdout:

| Field | Type | Meaning |
|---|---|---|
| `count` | integer | Number of ready items seen |
| `first` | object | First ready item in list order (`id`, `identifier`, `title`, `priority`, and optional `lane`); omitted when `count` is `0` |
| `complete` | boolean | `true` only when every matching item was read cleanly without hitting the 1,000-item or 100 MiB response-size limit or seeing the list change mid-scan |
| `truncated` | boolean | `true` whenever `complete` is `false` |
| `scanned` | integer | Number of unique items inspected before finishing or failing |
| `total` | integer | Highest total reported by Vikunja; omitted if a request failed before finishing |
| `note` | string | Explains why the scan was incomplete; omitted when `complete` is `true` |

When `complete` is `false` (for example above 1,000 items or 100 MiB, on a mid-scan count change, or on an API failure), stdout still reports any partial `count`, `first`, and `scanned` alongside `complete: false`, `truncated: true`, and a non-empty `note` (stating it cannot confirm nothing is ready when `count` is `0`, that readiness is incomplete and more ready items may exist when `count > 0`, or the read/setup error), and the process exits `1`.

| Exit code | Meaning |
|---|---|
| `0` | Scan completed (`complete: true`), or `-h`/`--help` was requested |
| `1` | Scan failed or was incomplete (`complete: false`), or failed to write output (diagnostic on stderr) |
| `2` | Invalid flags, unexpected arguments, invalid configuration, invalid actor, or unusable token file (diagnostic on stderr) |

Example cron or scheduler guard (starts work only when the check completed cleanly and `count > 0`):

```sh
if out=$(vikunja-agent-mcp ready --project Demo); then
  if [ "$(printf '%s\n' "$out" | jq -r '.count')" -gt 0 ]; then
    run-worker "$out"
  fi
fi
```

## Older server

If you used the older server with the same tool names, read the [migration notes](migration-notes.md).
