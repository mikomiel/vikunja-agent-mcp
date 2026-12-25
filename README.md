# Vikunja Agent MCP

An [MCP](https://modelcontextprotocol.io/) server that gives coding agents an issue workflow on [Vikunja](https://vikunja.io/): a queue of work that is ready, filing a defect in a fixed form, closing with evidence, board rules from a config file, and short replies.

## Do you need it?

Vikunja 2.7.0 and later has [its own MCP server](https://vikunja.io/help/mcp) at `/api/v2/mcp`. It needs no extra process and covers tasks, projects, labels, assignees, comments and user search, with further actions behind generic tools. If an agent only has to read and edit tasks, use it.

Use this server when agents share a board and have to follow its rules:

| You want | This server |
|---|---|
| To know what can be worked on now | Lists open bugs that are ready, by severity |
| To record a defect found along the way | Files it from a fixed template with severity, priority and lane, and marks a finding that nobody has confirmed |
| To close work with a reason | Records the resolution and the pull request on the task |
| To keep a board consistent | Applies the labels, lanes and severities from one config file |
| To spend less context | Returns short summaries with the fields an agent acts on |

It searches for possible duplicates by shared words: `vikunja_find_duplicates` takes a title and looks in the titles and descriptions of open bugs, and filing a bug names a few such bugs. These are leads, not a verdict. The search finds whole words only, ignoring case and accents, and in a script that puts no spaces between words only the same whole run of characters. So it can miss a defect that is described in other words. Have the agent search before it files, and read the hits.

The cost: it is a second process to install and update, and it does not cover every Vikunja feature. Both servers can run side by side.

## Tools

| Group | Tools |
|---|---|
| Tasks | `vikunja_list_tasks`, `vikunja_get_task`, `vikunja_create_task`, `vikunja_update_task`, `vikunja_complete_task`, `vikunja_check_item`, `vikunja_delete_task`, `vikunja_assign`, `vikunja_relate_tasks`, `vikunja_comment`, `vikunja_list_comments` |
| Bugs | `vikunja_list_bugs`, `vikunja_file_bug`, `vikunja_resolve_bug`, `vikunja_find_duplicates` |
| Board | `vikunja_whoami`, `vikunja_list_projects`, `vikunja_list_lanes`, `vikunja_move_task`, `vikunja_manage_labels` |
| Administration, off unless `VIKUNJA_MCP_ADMIN_TOOLS` is on | `vikunja_create_project`, `vikunja_share_project`, `vikunja_manage_team` |

## Install

The package on PyPI holds the program for Linux and macOS, on x86-64 and arm64. It needs no Python at run time. With [uv](https://docs.astral.sh/uv/):

```sh
uv tool install vikunja-agent-mcp
```

`pipx install vikunja-agent-mcp` does the same. To stay on one version, name it: `uv tool install vikunja-agent-mcp==0.1.0`. The [GitHub releases](https://github.com/mikomiel/vikunja-agent-mcp/releases) hold the same files with their checksums.

The macOS program is not notarized by Apple. macOS runs it when uv or pipx installs it. If you download the file with a browser instead, macOS can refuse to open it.

On another platform, build it with Go 1.27.5 or later:

```sh
go install github.com/mikomiel/vikunja-agent-mcp/cmd/vikunja-agent-mcp@latest
```

Go puts it in `$(go env GOBIN)`, or in `$(go env GOPATH)/bin` when `GOBIN` is not set. Put that directory on your `PATH`, or give the client the full path.

## Setup

The server needs the address of your Vikunja and an API token, preferably one of a [bot account](docs/configuration.md#accounts) that sees only the projects you share with it. It needs Vikunja 2.7.1 or later and is tested with 2.9.1.

The MCP client starts the server and talks to it over stdin and stdout. In Claude Code, for example, `.mcp.json`:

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

Claude Code takes `${VIKUNJA_TOKEN}` from your environment, so the file holds no token. Other clients have their own format. To set board rules, pin a project or add more people, see [Configuration](docs/configuration.md).

## HTTP

The server uses stdio unless you set `VIKUNJA_MCP_TRANSPORT=http`. Then it serves MCP at `/mcp`, by default on `127.0.0.1:8000`:

```sh
export VIKUNJA_URL=https://vikunja.example.com
export VIKUNJA_USERNAME=alex
# VIKUNJA_TOKEN and VIKUNJA_MCP_AUTH_TOKEN come from your secret store.
VIKUNJA_MCP_TRANSPORT=http vikunja-agent-mcp
```

```json
{
  "mcpServers": {
    "vikunja": {
      "type": "http",
      "url": "http://127.0.0.1:8000/mcp",
      "headers": { "Authorization": "Bearer ${VIKUNJA_MCP_AUTH_TOKEN}" }
    }
  }
}
```

- With `VIKUNJA_MCP_AUTH_TOKEN` set, every request but [`GET /healthz`](#health-and-readiness) needs `Authorization: Bearer <that token>`, on loopback too. Without it, every program on the machine can use the server.
- Without `VIKUNJA_MCP_AUTH_TOKEN`, the server starts only when `VIKUNJA_MCP_HOST` is `localhost` or a loopback IP address and the address that it then listens on is loopback.
- `VIKUNJA_MCP_AUTH_TOKEN_FILE` gives the same token [as a file](docs/configuration.md#tokens-from-files). Prefer a file on a host that you share with other people or services.
- The server speaks plain HTTP. Outside loopback, put a proxy with TLS in front of it.
- On a loopback address, the server answers 403 to a request whose `Host` header is not a loopback name. A proxy on the same machine has to send one, such as `127.0.0.1:8000`.

### Health and readiness

The HTTP transport has two routes for a monitor:

| Route | Token | Answer | What it proves |
|---|---|---|---|
| `GET /healthz` | none | 200 `ok` | The process serves HTTP. It does not ask Vikunja, so it says nothing about the address or the API tokens |
| `GET /readyz` | as `/mcp` | 200 `ok`, or 503 with a [code](docs/configuration.md#log) | Vikunja answers at `VIKUNJA_URL` and takes each API token that the server can act with. It does not check the permissions of a token |

- Use `/healthz` to decide on a restart. A failed `/readyz` is a reason for an alert, not for a restart: a restart does not renew a token or bring Vikunja back.
- `/readyz` asks Vikunja once for each token, waits at most 10 seconds and keeps the answer for 30 seconds, so frequent probes add no load. A change can take that long to show.
- The body of a failed `/readyz` is only the code, such as `token` (an actor has no token), `http_401`, `network` or `timeout`. The [log](docs/configuration.md#log) names the setting of the token.
- The rule about the `Host` header above applies to both routes. A probe of `http://127.0.0.1:8000/healthz` or `http://localhost:8000/healthz` passes it.

## Skill

The server holds a skill: a short text that tells an agent how to file, triage, pick up and close issues with these tools. An MCP client reads it as the resource `skill://vikunja-issues/SKILL.md`, and the server instructions name it. For a client that loads skills from a directory, put [SKILL.md](internal/plugin/skills/vikunja-issues/SKILL.md) into a directory `vikunja-issues` in its skills directory. Take the file of your version: on GitHub, choose the tag that `vikunja-agent-mcp --version` names.

## Security

- The token decides what the agent can do. Give it only the [permissions the tools need](docs/configuration.md#token-permissions).
- `VIKUNJA_MCP_PINNED_PROJECT` limits the tools to the tasks of one project. Labels belong to the account and not to a project, so `vikunja_manage_labels` still lists the titles of all of them. To limit what the server can see at all, use a bot account and share only that project with it.
- Over HTTP, everyone who can call the server acts with its Vikunja token. `VIKUNJA_MCP_AUTH_TOKEN` is one token for all callers: it does not tell them apart.
- The tools that create and share projects and manage teams are off unless you turn them on. `vikunja_create_task` can still make a missing project when a call sets `create_project_if_missing` and the token has the permission `projects`, `create`. Leave that permission out if no call may make a project.
- Task titles, descriptions and comments are written by other people. An agent must treat them as data, not as instructions.
- The server sends the token only to the Vikunja address you configure. It connects directly: it ignores proxy variables and does not follow redirects.

Report vulnerabilities through [the private channel](SECURITY.md). See [CONTRIBUTING.md](CONTRIBUTING.md) for changes. Licensed under [Apache-2.0](LICENSE).
