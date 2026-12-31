# Client configuration

Each client below starts the server itself and talks to it over stdin and stdout. [Install](../README.md#quick-start) the program first. For one shared server over HTTP, see [HTTP transport](http.md).

In each example, replace the address, and replace `alex` with your own Vikunja username. If a client cannot find the program, give the full path as `command`. `command -v vikunja-agent-mcp` prints it; in PowerShell, `(Get-Command vikunja-agent-mcp).Source`. In JSON, write each `\` of a Windows path as `\\`.

Examples with `${...}`, `{env:...}` or `env_vars` read `VIKUNJA_TOKEN` from the environment of the client, so [set it](../README.md#quick-start) and start the client from that same shell. An app started from the Dock or an application menu may not see it. Then use `VIKUNJA_TOKEN_FILE` with a full path instead, as in the Claude Desktop example.

`vikunja-ticket` is the name of the server in the client. If you already have it as `vikunja`, you can keep that. Then write `vikunja` in the approval rules and in `mcpServers:` below too. A new name changes the names under which permission rules know the tools, such as `mcp__vikunja__vikunja_comment` in Claude Code.

Checked in December 2026:

| Client | How |
|---|---|
| [Claude Code](#claude-code) | Run on Linux, 2.1.358 |
| [Codex CLI](#codex-cli) | Run on Linux, 0.180.0 |
| [OpenCode](#opencode) | Run on Linux, 2.7.0 |
| [Mistral Vibe](#mistral-vibe) | Run on Linux, 3.2.10 |
| [Pi](#pi) | Run on Linux, 1.12.0 |
| [Google Antigravity](#google-antigravity) | CLI 1.6.7 run on Linux, with a scripted model in place of Gemini. Desktop app and IDE: documentation only |
| [Claude Desktop](#claude-desktop), [Cursor](#cursor), [VS Code](#vs-code) | Not run, format compared with the documentation |
| [Gemini CLI, Windsurf (Devin)](#any-other-stdio-client) | Not run, format compared with the documentation |
| Zed, Goose, JetBrains | Not run. They use another shape: follow the documentation of [Zed](https://zed.dev/docs/ai/mcp), [Goose](https://goose-docs.ai/docs/getting-started/using-extensions/) or [JetBrains](https://www.jetbrains.com/help/ai-assistant/mcp.html) |

No client was run on macOS or Windows.

## Claude Code

`.mcp.json` in the root of your project ([documentation](https://code.claude.com/docs/en/mcp)):

```json
{
  "mcpServers": {
    "vikunja-ticket": {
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

`${VIKUNJA_TOKEN}` comes from the environment of Claude Code, so the file holds no token. Claude Code asks you to approve a server from this file before it uses it.

The [plugin](claude-code-plugin.md) is another way: it installs the server and the skill in one step.

## Claude Desktop

`claude_desktop_config.json` ([documentation](https://modelcontextprotocol.io/docs/develop/connect-local-servers)):

- macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`
- Linux: `~/.config/Claude/claude_desktop_config.json`
- Windows: `%APPDATA%\Claude\claude_desktop_config.json`

```json
{
  "mcpServers": {
    "vikunja-ticket": {
      "command": "/full/path/to/vikunja-agent-mcp",
      "env": {
        "VIKUNJA_URL": "https://vikunja.example.com",
        "VIKUNJA_TOKEN_FILE": "/full/path/to/vikunja-token",
        "VIKUNJA_USERNAME": "alex"
      }
    }
  }
}
```

This example reads the token from a [file](configuration.md#tokens-from-files), so that the configuration file holds no token. Put only the token into that file, and let only your user read it. Restart Claude Desktop after a change.

## Cursor

`.cursor/mcp.json` in your project, or `~/.cursor/mcp.json` for every project ([documentation](https://cursor.com/docs/mcp)). The link redirects to the Grok Build documentation, which describes the same `.cursor/mcp.json` file.

```json
{
  "mcpServers": {
    "vikunja-ticket": {
      "type": "stdio",
      "command": "vikunja-agent-mcp",
      "env": {
        "VIKUNJA_URL": "https://vikunja.example.com",
        "VIKUNJA_TOKEN": "${env:VIKUNJA_TOKEN}",
        "VIKUNJA_USERNAME": "alex"
      }
    }
  }
}
```

## VS Code

`.mcp.json` in the root of your workspace, or `~/.copilot/mcp-config.json` for every workspace ([documentation](https://code.visualstudio.com/docs/agents/reference/mcp-configuration)):

```json
{
  "mcpServers": {
    "vikunja-ticket": {
      "type": "stdio",
      "command": "vikunja-agent-mcp",
      "env": {
        "VIKUNJA_URL": "https://vikunja.example.com",
        "VIKUNJA_TOKEN": "${VIKUNJA_TOKEN}",
        "VIKUNJA_USERNAME": "alex"
      },
      "tools": ["*"]
    }
  }
}
```

This is the format of the Copilot harness of VS Code. The older `.vscode/mcp.json`, with a `servers` key, belongs to the Local harness, which the VS Code documentation marks as deprecated.

## Codex CLI

`~/.codex/config.toml`, or `.codex/config.toml` in a trusted project ([documentation](https://developers.openai.com/codex/mcp)):

```toml
[mcp_servers.vikunja-ticket]
command = "vikunja-agent-mcp"
env_vars = ["VIKUNJA_TOKEN"]  # passed on from your environment

[mcp_servers.vikunja-ticket.env]
VIKUNJA_URL = "https://vikunja.example.com"
VIKUNJA_USERNAME = "alex"
```

Codex asks before a tool that writes. `codex exec` cannot ask, so it cancels the call: `interactive approval is unavailable in exec mode`. To let it add comments, tasks and bugs, approve these tools by name:

```toml
[mcp_servers.vikunja-ticket.tools.vikunja_comment]
approval_mode = "approve"

[mcp_servers.vikunja-ticket.tools.vikunja_create_task]
approval_mode = "approve"

[mcp_servers.vikunja-ticket.tools.vikunja_file_bug]
approval_mode = "approve"
```

Tools that change or delete something still need your approval. Add a table for each one that `codex exec` may run. Check the names: Codex ignores a table for a tool that does not exist. `default_tools_approval_mode = "approve"` under `[mcp_servers.vikunja-ticket]` approves every tool of the server, `vikunja_delete_task` too.

## OpenCode

`opencode.json` in your project, or `~/.config/opencode/opencode.json` for every project ([documentation](https://opencode.ai/docs/mcp-servers/)):

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "vikunja-ticket": {
        "type": "local",
        "command": ["vikunja-agent-mcp"],
        "environment": {
          "VIKUNJA_URL": "https://vikunja.example.com",
          "VIKUNJA_TOKEN": "{env:VIKUNJA_TOKEN}",
          "VIKUNJA_USERNAME": "alex"
        }
      }
    }
  }
}
```

- This is the format of OpenCode 2. In version 1, the name of the server is directly under `mcp`, without `servers`.
- OpenCode reads `{env:VIKUNJA_TOKEN}` in its background service. Set the variable before that service starts, or use `VIKUNJA_TOKEN_FILE` with a full path instead.
- OpenCode ignores an entry in the `mcpServers` shape of other clients, without a message.

## Mistral Vibe

`~/.vibe/config.toml`, or `.vibe/config.toml` in a trusted folder ([documentation](https://docs.mistral.ai/vibe/code/cli/mcp-servers)):

```toml
[[mcp_servers]]
name = "vikunja-ticket"
transport = "stdio"
command = "vikunja-agent-mcp"
env = { VIKUNJA_URL = "https://vikunja.example.com", VIKUNJA_TOKEN_FILE = "/full/path/to/vikunja-token", VIKUNJA_USERNAME = "alex" }
```

- Vibe does not pass on the environment of your shell and does not fill in `${VIKUNJA_TOKEN}`. So the example reads the token from a [file](configuration.md#tokens-from-files).
- Over stdio, Vibe does not show the model the instructions of the server or its [skill](#skill).

## Pi

`~/.pi/agent/mcp.json`, or `.pi/mcp.json` in a trusted folder ([documentation](https://pi.dev/docs/latest/mcp)). The content is the same as for [Claude Code](#claude-code), with `${VIKUNJA_TOKEN}`. `pi mcp list` checks it.

## Google Antigravity

`~/.gemini/config/mcp_config.json` for every project, or `.agents/mcp_config.json` in one project ([documentation](https://antigravity.google/docs/mcp)). The CLI (`agy`), the desktop app and the IDE all read the first file:

```json
{
  "mcpServers": {
    "vikunja-ticket": {
      "command": "/full/path/to/vikunja-agent-mcp",
      "env": {
        "VIKUNJA_URL": "https://vikunja.example.com",
        "VIKUNJA_TOKEN_FILE": "/full/path/to/vikunja-token",
        "VIKUNJA_USERNAME": "alex"
      }
    }
  }
}
```

**Token.** Antigravity does not fill in `${VIKUNJA_TOKEN}`: the server would get that text as its token. So the example uses a [file](configuration.md#tokens-from-files). If `VIKUNJA_TOKEN` is also set in your shell, the server does not start, because it takes only one of the two. Then unset it, or add `"VIKUNJA_TOKEN": ""` to `env`.

**Approval.** Antigravity asks before it calls a tool. `agy -p` cannot ask: it refuses the call, also for a tool that only reads, and still exits with 0. Allow the tools that such a run needs in `~/.gemini/antigravity-cli/settings.json`:

```json
{
  "permissions": {
    "allow": [
      "mcp(vikunja-ticket/vikunja_list_tasks)",
      "mcp(vikunja-ticket/vikunja_get_task)",
      "mcp(vikunja-ticket/vikunja_comment)"
    ]
  }
}
```

The desktop app does not read these rules. It has its own under **Settings** > **Permissions**.

**HTTP.** For a [shared server](http.md), use `serverUrl` in place of `command` and `env`. Write the token itself into the header, because Antigravity does not fill in variables there either:

```json
{
  "mcpServers": {
    "vikunja-ticket": {
      "serverUrl": "http://127.0.0.1:8000/mcp",
      "headers": { "Authorization": "Bearer <VIKUNJA_MCP_AUTH_TOKEN>" }
    }
  }
}
```

**Skill.** The agent can read the [skill](#skill) from the server. To install it as a skill, copy its directory to `~/.gemini/config/skills/`.

## Any other stdio client

Give the client a command and environment variables. Many clients use this shape, Gemini CLI and Windsurf (Devin) among them, but the file and the way to refer to a secret differ:

```json
{
  "mcpServers": {
    "vikunja-ticket": {
      "command": "/full/path/to/vikunja-agent-mcp",
      "args": [],
      "env": {
        "VIKUNJA_URL": "https://vikunja.example.com",
        "VIKUNJA_TOKEN_FILE": "/full/path/to/vikunja-token",
        "VIKUNJA_USERNAME": "alex"
      }
    }
  }
}
```

To set board rules, pin a project or add more people, see [Configuration](configuration.md).

## Subagents

In Claude Code, Codex CLI, OpenCode and Antigravity CLI, a subagent uses the server process of its session and starts no other one. Mistral Vibe and Pi were not measured.

The exception is a Claude Code subagent with a full server entry in its `mcpServers` field: it starts its own process. Leave the field out, or write only the name:

```yaml
mcpServers: [vikunja-ticket]
```

Two separate sessions each start their own process. To share one, use [HTTP](http.md).

## Next to Vikunja's own MCP server

Vikunja has [its own MCP server](https://vikunja.io/help/mcp); [Do you need it?](../README.md#do-you-need-it) compares the two. Both can run at once, and the tool names do not clash: the ones here begin with `vikunja_`, and those of Vikunja have no such prefix. So that an agent does not mix them up:

- Give each server its own name in the client and its own token.
- Use only one of them for writes.
- Say which one in the instructions of the agent, for example: `Use vikunja-ticket for every change on the board, and the other Vikunja server only to read.`

## Skill

The server holds a skill: short texts that tell an agent how to report a bug well, and how to triage, link, pick up and close issues, and carry a large goal, with these tools. An MCP client reads them as resources. It begins with `skill://vikunja-issues/SKILL.md`, which the server instructions name, and that text says which of the files in `references/` to read for which work. For a client that loads skills from a directory, copy the whole directory [vikunja-issues](../internal/plugin/skills/vikunja-issues) into its skills directory. Take the directory of your version: on GitHub, choose the tag that `vikunja-agent-mcp --version` names.
