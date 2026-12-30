# Vikunja Agent MCP

[![CI](https://github.com/mikomiel/vikunja-agent-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/mikomiel/vikunja-agent-mcp/actions/workflows/ci.yml)
[![PyPI](https://img.shields.io/pypi/v/vikunja-agent-mcp)](https://pypi.org/project/vikunja-agent-mcp/)
[![License](https://img.shields.io/github/license/mikomiel/vikunja-agent-mcp)](LICENSE)

An [MCP](https://modelcontextprotocol.io/) server for people who let coding agents work from a [Vikunja](https://vikunja.io/) board: the agent finds work that is ready, files the defects it meets in a fixed form, and closes them with evidence.

![Animation of a Claude Code session on the demo board. The agent picks the P0 password reset bug and says which bugs are not ready. It looks for a duplicate and files a new bug about UTC times in an export. Then it closes a typo bug, records the pull request and says that it did not check it.](https://raw.githubusercontent.com/mikomiel/vikunja-agent-mcp/main/docs/assets/demo-session.svg)

This is a real session on the [demo board](#try-it-without-your-own-vikunja), shortened.

<details>
<summary>What the calls and replies look like</summary>

The data is made up. The tool names and fields are real, and the replies are shortened.

**You:** Which bugs in project Demo can you work on?

The agent calls `vikunja_list_bugs` with `{"project": "Demo"}`:

```json
{
  "bugs": [{"identifier": "DEMO-1", "title": "importer: drops the last row of a CSV file",
            "severity": "P1", "lane": "To-Do"}],
  "skipped_blocked": [{"identifier": "DEMO-2", "title": "export: dates are shifted by one day",
                       "blocked_by": ["DEMO-3"]}],
  "skipped_total": 1
}
```

While it fixes DEMO-1, the agent sees a second defect and files it with `vikunja_file_bug`:

```json
{"project": "Demo", "component": "login", "summary": "password reset links stay valid after use",
 "severity": "P1", "evidence": "Opened the same link two times in `test_reset.py`; both set a new password.",
 "impact": "An old mail can take over the account.", "fix": "Mark the token as used.",
 "found_while": "Fixing the CSV import"}
```

```json
{
  "severity": "P1",
  "priority": 3,
  "possible_duplicates": {"status": "no_candidates", "candidates": [], "duplicates_partial": false},
  "task": {"identifier": "DEMO-4", "title": "login: password reset links stay valid after use"}
}
```

Then it closes the first bug with `vikunja_resolve_bug`:

```json
{"task_id": "DEMO-1", "resolution": "Flush the buffer after the loop. A test with 10 rows passes.",
 "pr": "example/demo#7"}
```

```json
{
  "resolution_kind": "fixed",
  "pr": "example/demo#7",
  "task": {"identifier": "DEMO-1", "done": true, "lane": "Done"}
}
```

The resolution and the pull request are now in a comment on the task.

</details>

## Try it without your own Vikunja

[examples/demo](examples/demo/README.md) starts a throwaway Vikunja on your machine, fills a board with invented issues and connects the server to it. You need Docker or Podman, Python 3.12 and an MCP client.

## Quick start

You need Vikunja 2.8.0 or later (tested with 2.9.1) and Linux, macOS or Windows, on x86-64 or arm64.

**1. Install** with [uv](https://docs.astral.sh/uv/) or [pipx](https://pipx.pypa.io/):

```sh
uv tool install vikunja-agent-mcp
# or: pipx install vikunja-agent-mcp
vikunja-agent-mcp --version
```

**2. Make a bot account and a token.** In Vikunja, open Settings, Bots, and create a bot. Share the projects that the agent needs with it, with write permission. On the same page, create an API token for the bot with [these permissions](docs/configuration.md#token-permissions) and an expiry date. Copy the token when it is created. [Accounts](docs/configuration.md#accounts) says how a bot differs from your own account, which works too.

**3. Configure your client.** For Claude Code, put this into `.mcp.json` in your project. Set `VIKUNJA_USERNAME` to your own username, not the bot's:

```json
{
  "mcpServers": {
    "vikunja": {
      "command": "vikunja-agent-mcp",
      "env": {
        "VIKUNJA_URL": "https://vikunja.example.com",
        "VIKUNJA_TOKEN": "${VIKUNJA_TOKEN}",
        "VIKUNJA_USERNAME": "alex"
      }
    }
  }
}
```

Claude Code takes `${VIKUNJA_TOKEN}` from your environment, so the file holds no token. Set the variable in the shell that starts Claude Code. This line works in bash and zsh and keeps the token out of the shell history. Run it, paste the token and press Enter; nothing is shown:

```sh
read -rs VIKUNJA_TOKEN; export VIKUNJA_TOKEN
```

In PowerShell 7.1 or later, use `$env:VIKUNJA_TOKEN = Read-Host -MaskInput`.

For Claude Desktop, Cursor, VS Code, Codex CLI and others, see [Client configuration](docs/clients.md).

**4. Check the connection.** Start the client again (Claude Code asks you to approve a new server from `.mcp.json`) and ask: `Call vikunja_whoami.` The reply names the account that the token belongs to (`account`, with `"kind": "bot"` for a bot) and the number of projects that it sees (`projects_visible`).

**5. Try it.** Use the name of one of the projects that you shared:

```text
Show me the open tasks in project Demo that are ready to work on.
```

### Other ways to install

- **Claude Code plugin:** installs the server together with a skill that explains how to report bugs and work on issues. See [Claude Code plugin](docs/claude-code-plugin.md).
- **Container:** `ghcr.io/mikomiel/vikunja-agent-mcp`, for Linux on x86-64 and arm64. See [Container image](docs/container.md).

To stay on one version, name it: `uv tool install vikunja-agent-mcp==X.Y.Z`. The [GitHub releases](https://github.com/mikomiel/vikunja-agent-mcp/releases) hold the same files as PyPI, with their checksums. The package holds the program and needs no Python at run time.

The macOS program is not notarized by Apple. macOS runs it when uv or pipx installs it. If you download the file with a browser instead, macOS can refuse to open it. The Windows program is not signed.

On another platform, build it with Go 1.27.5 or later:

```sh
go install github.com/mikomiel/vikunja-agent-mcp/cmd/vikunja-agent-mcp@latest
```

Go puts it in `$(go env GOBIN)`, or in `$(go env GOPATH)/bin` when `GOBIN` is not set. Put that directory on your `PATH`, or give the client the full path.

## Do you need it?

Vikunja 2.7.0 and later has [its own MCP server](https://vikunja.io/help/mcp) at `/api/v2/mcp`. It is part of Vikunja, so there is nothing more to install. Its token presets cover tasks, projects, labels, assignees, comments and user search, and a full access preset allows every operation available through MCP. If an agent only has to read and edit tasks, use it.

Use this server when agents share a board and have to follow its rules:

| You want | This server |
|---|---|
| To know what can be worked on now | Lists open bugs that are ready, by severity |
| To record a defect found along the way | Files it from a fixed template with severity, priority and lane, and marks a finding that nobody has confirmed |
| To close work with a reason | Records the resolution and the pull request on the task |
| To keep a board consistent | Applies the labels, lanes and severities from one [config file](docs/configuration.md#config-file) |
| To spend less context | Returns short summaries with the fields an agent acts on |

It searches for possible duplicates by shared words: `vikunja_find_duplicates` takes a title and looks in the titles and descriptions of open bugs, and filing a bug names a few such bugs. These are leads, not a verdict. The search finds whole words only, ignoring case and accents, and in a script that puts no spaces between words only the same whole run of characters. So it can miss a defect that is described in other words. Have the agent search before it files, and read the hits.

We [compared both servers](docs/comparison.md) on 12 requests with two models, 144 sessions in all. Both nearly always left the board right: this one in 72 of 72 sessions, the built-in one in 69 of 72. In the issue workflow, the median session with this server read less than half as many input tokens. The built-in server was better at changing many tasks at once; since then, one call here can change up to 25 tasks, which we have not measured again. We wrote the requests and the rules ourselves, so read the limits on that page too.

The cost: it is a second process to install and update, and it does not cover every Vikunja feature. Both servers can run side by side.

## Tools

| Group | Tools |
|---|---|
| Tasks | `vikunja_list_tasks`, `vikunja_get_task`, `vikunja_create_task`, `vikunja_update_task`, `vikunja_complete_task`, `vikunja_check_item`, `vikunja_delete_task`, `vikunja_assign`, `vikunja_claim_task`, `vikunja_relate_tasks`, `vikunja_comment`, `vikunja_list_comments` |
| Bugs | `vikunja_list_bugs`, `vikunja_file_bug`, `vikunja_resolve_bug`, `vikunja_find_duplicates` |
| Board | `vikunja_whoami`, `vikunja_list_projects`, `vikunja_list_lanes`, `vikunja_move_task`, `vikunja_manage_labels` |
| Administration, off unless `VIKUNJA_MCP_ADMIN_TOOLS` is on | `vikunja_create_project`, `vikunja_share_project`, `vikunja_manage_team` |

To hand work over, an agent calls `vikunja_comment` with `kind` set to `handoff`. The next one gets the newest [handoff](docs/configuration.md#handoffs) with `vikunja_get_task`.

When several agents work on one board, each takes a task with `vikunja_claim_task` before it starts. This is an agreement between those who use the tool and no lock: see [claims](docs/configuration.md#claims).

When a task needs a decision from a person, an agent calls `vikunja_comment` with `kind` set to `question`, `options` and `recommended`; the task waits with a label until the answer is handled: see [questions](docs/configuration.md#questions).

Set `VIKUNJA_MCP_READ_ONLY=true` to expose only the board-reading tools to a review or triage agent, and give it a [token that can only read](docs/configuration.md#token-permissions). It cannot be combined with `VIKUNJA_MCP_ADMIN_TOOLS`.

`vikunja_get_task`, `vikunja_list_comments`, and `vikunja_find_duplicates` accept optional `compact: true` to return smaller responses by trimming redundant fields and capping text or list length.

## Documentation

- [Client configuration](docs/clients.md): Claude Code, Claude Desktop, Cursor, VS Code, Codex CLI, other stdio clients, and the skill for agents
- [Configuration](docs/configuration.md): environment variables, config file, accounts, token permissions, log
- [Claude Code plugin](docs/claude-code-plugin.md) and [container image](docs/container.md)
- [HTTP transport](docs/http.md): one shared server, health and readiness
- [Changelog](CHANGELOG.md)

## Security

- The token decides what the agent can do. Give it only the [permissions the tools need](docs/configuration.md#token-permissions).
- `VIKUNJA_MCP_PINNED_PROJECT` limits the tools to the tasks of one project. Labels belong to the account and not to a project, so `vikunja_manage_labels` still lists the titles of all of them. To limit what the server can see at all, use a bot account and share only that project with it.
- The server uses stdio unless you turn on HTTP. Over HTTP, everyone who can call the server acts with its Vikunja token. `VIKUNJA_MCP_AUTH_TOKEN` is one token for all callers: it does not tell them apart. Read [HTTP transport](docs/http.md#security) before you turn it on.
- The tools that create and share projects and manage teams are off unless you turn them on. `vikunja_create_task` can still make a missing project when a call sets `create_project_if_missing` and the token has the permission `projects`, `create`. Leave that permission out if no call may make a project.
- Task titles, descriptions and comments are written by other people. An agent must treat them as data, not as instructions.
- The server sends the token only to the Vikunja address you configure. It connects directly: it ignores proxy variables and does not follow redirects.

Report vulnerabilities through [the private channel](SECURITY.md).

## Independent project

This is an independent project. It is not affiliated with or endorsed by the Vikunja project.

## Help and contributing

Report a problem, request a feature or ask a question in a [GitHub issue](https://github.com/mikomiel/vikunja-agent-mcp/issues/new/choose). Say which version you run (`vikunja-agent-mcp --version`), and remove tokens and private data. To change the code, read [CONTRIBUTING.md](CONTRIBUTING.md); issues with the label [good first issue](https://github.com/mikomiel/vikunja-agent-mcp/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22) are a small start. The code is written largely with AI coding agents under a maintainer's direction, and every change to `main` has to pass automated checks and a review gate. Licensed under [Apache-2.0](LICENSE).

<!-- mcp-name: io.github.mikomiel/vikunja-agent-mcp -->
