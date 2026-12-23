# Configuration

The server reads environment variables. An optional TOML file holds the rules of one board and the list of people the server can act as.

## Environment variables

| Variable | Default | Meaning |
|---|---|---|
| `VIKUNJA_URL` | `http://localhost:3456` | Address of Vikunja |
| `VIKUNJA_TOKEN` | none | API token, when the server acts as one person |
| `VIKUNJA_USERNAME` | none | Vikunja username of that person |
| `VIKUNJA_TZ` | `UTC` | Time zone for dates without one, such as `Europe/Berlin` |
| `VIKUNJA_TIMEOUT` | `30` | Seconds without an answer from Vikunja before one request fails |
| `VIKUNJA_DEADLINE` | `60` | Seconds for one tool call, over all of its requests |
| `VIKUNJA_MCP_PINNED_PROJECT` | none | Limit every tool to this project (id, identifier or title) |
| `VIKUNJA_MCP_PINNED_ACTOR` | none | Act as this actor in every call |
| `VIKUNJA_MCP_ADMIN_TOOLS` | `false` | Offer the tools that create and share projects and manage teams |
| `VIKUNJA_MCP_CONFIG` | none | Path to the config file |

The server connects to `VIKUNJA_URL` directly: it ignores proxy variables and does not follow redirects. If Vikunja answers only through a redirect, set the final address.

## Config file

Every table and key is optional. An unknown key stops the server, so a typing mistake cannot switch a rule off without a word.

```toml
project = "Demo"  # the board of the bug tools when a call names no project
instructions = "File a bug for a defect you find and do not fix now."

[labels]
bug = "bug"
epic = "epic"
deferred = "backlog"
allowed = ["bug", "epic", "backlog", "docs"]  # empty allows any label
immutable = []

[lanes]
in_progress = "Doing"
blocking = ["On hold"]
severity_needs_bug = false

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
```

In `[severities.<name>]`, `priority` is required and `lane` is optional. Without a `[severities]` table the severities are `P0` to `P3` with priorities 4 to 1. A table of your own replaces all of them, and each severity needs its own priority from 1 to 5.

### More than one person

With an `[actors]` table, each entry names in `token_env` the environment variable that holds that person's token; `username` and `display_name` are optional. The file holds no token. Two entries may name the same variable, for example when one bot serves several people. A call names the person in `actor`; with one entry, `actor` can be left out.

## Accounts

The token decides which account writes. The server works the same with a bot account and with your own.

### A bot account (preferred)

With a bot, agent work shows under its own name, and the agent reaches only the projects you share with it. Vikunja has [bot users](https://vikunja.io/docs/bot-users) from 2.4.0. Use 2.7.1 or later: before it, a bot token [kept working after its owner was disabled](https://github.com/go-vikunja/vikunja/security/advisories/GHSA-5fc2-w2j4-6r8w). This server is tested with 2.9.1.

1. In Vikunja, open Settings, Bots, and create a bot, for example `bot-example`.
2. Share with it, with write permission, only the projects the agent needs.
3. On the same page, create an API token for the bot with the [permissions below](#token-permissions) and an expiry date.
4. Set `VIKUNJA_TOKEN` to that token, and `VIKUNJA_USERNAME` to your own username, not the bot's. It names the person the agent works for.

A bot differs from your account:

- It gets no notifications and no reminders. To hear about a task, assign it to yourself.
- It has no Inbox. Name a project when you create a task, or set `VIKUNJA_MCP_PINNED_PROJECT`.
- A project that a bot creates belongs to you, its owner.
- The token stops working when it expires, and the bot is not warned. It also stops when the owner is disabled.
- A bot can edit or delete only the labels that it created itself.

### Your own account

Create a token under Settings, API Tokens, with the same permissions. Everything the agent writes appears under your name.

## Token permissions

Tick only these. The names are those of `GET /api/v1/routes`. Against Vikunja 2.9.1, each one was needed and together they were enough.

| Group | Permissions |
|---|---|
| `labels` | `create`, `delete`, `read_all` |
| `other` | `user` |
| `projects` | `read_all`, `read_one`, `users_search`, `views_buckets_tasks`, `views_buckets_tasks_update` |
| `projects_views` | `read_all` |
| `tasks` | `create`, `delete`, `read_all`, `read_one`, `update` |
| `tasks_assignees` | `create`, `delete`, `update_bulk` |
| `tasks_comments` | `create`, `read_all` |
| `tasks_labels` | `create`, `delete` |
| `tasks_relations` | `create`, `delete` |

With `VIKUNJA_MCP_ADMIN_TOOLS` turned on, add:

| Group | Permissions |
|---|---|
| `projects` | `create` |
| `projects_teams` | `create` |
| `projects_users` | `create` |
| `teams` | `create`, `read_all` |
| `teams_members` | `create`, `delete` |

`other`, `user` lets the server read the account the token belongs to. Do not tick the rest of `other`.

Vikunja answers 401 for a missing permission as well as for a bad token. To tell them apart, call `GET /api/v2/token/test` with the token: it succeeds when the token itself is good.
