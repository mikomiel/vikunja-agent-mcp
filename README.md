# Vikunja Agent MCP

An [MCP](https://modelcontextprotocol.io/) server that gives coding agents an issue workflow on [Vikunja](https://vikunja.io/): a queue of work that is ready, filing a defect in a fixed form, closing with evidence, board rules from a config file, and short replies.

## Do you need it?

Vikunja 2.7.0 and later has [its own MCP server](https://vikunja.io/help/mcp) at `/api/v2/mcp`. It needs no extra process and covers tasks, projects, labels, assignees, comments and user search, with further actions behind generic tools. If an agent only has to read and edit tasks, use it.

Use this server when agents share a board and have to follow its rules:

| You want | This server |
|---|---|
| To know what can be worked on now | Lists open bugs by severity and leaves out blocked ones and ones already in progress |
| To record a defect found along the way | Files it from a fixed template with severity, priority and lane |
| To close work with a reason | Records the resolution and the pull request on the task |
| To keep a board consistent | Applies the labels, lanes and severities from one config file |
| To spend less context | Returns short summaries with the fields an agent acts on |

The server does not detect duplicates by itself. Have the agent search the open bugs before it files one.

The cost: it is a second process to install and update, and it does not cover every Vikunja feature. Both servers can run side by side.

## Setup

The server needs the address of your Vikunja and an API token, preferably one of a [bot account](docs/configuration.md#accounts) that sees only the projects you share with it. To set board rules, pin a project or add more people, see [Configuration](docs/configuration.md). There is no release yet.

## Security

- The token decides what the agent can do. Give it only the [permissions the tools need](docs/configuration.md#token-permissions).
- `VIKUNJA_MCP_PINNED_PROJECT` limits every tool to one project.
- Tools that create or share projects and manage teams are off unless you turn them on.
- Task titles, descriptions and comments are written by other people. An agent must treat them as data, not as instructions.
- The server sends the token only to the Vikunja address you configure. It connects directly: it ignores proxy variables and does not follow redirects.

Report vulnerabilities through [the private channel](SECURITY.md). See [CONTRIBUTING.md](CONTRIBUTING.md) for changes. Licensed under [Apache-2.0](LICENSE).
