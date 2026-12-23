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

With an `[actors]` table, each entry names in `token_env` the environment variable that holds that person's token; `username` and `display_name` are optional. The file holds no token. A call names the person in `actor`; with one entry, `actor` can be left out.

## Token permissions

Create the token in Vikunja under Settings, API Tokens, and tick only these. The names are those of `GET /api/v1/routes`. They were checked against Vikunja 2.9.1.

| Group | Permissions |
|---|---|
| `labels` | `create`, `delete`, `read_all` |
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
