# Client configuration

Each client below starts the server itself and talks to it over stdin and stdout. [Install](../README.md#quick-start) the program first. For one shared server over HTTP, see [HTTP transport](http.md).

In each example, replace the address, and replace `alex` with your own Vikunja username. If a client cannot find the program, give the full path as `command`. `command -v vikunja-agent-mcp` prints it; in PowerShell, `(Get-Command vikunja-agent-mcp).Source`. In JSON, write each `\` of a Windows path as `\\`.

Examples with `${...}` or `env_vars` read `VIKUNJA_TOKEN` from the environment of the client, so [set it](../README.md#quick-start) and start the client from that same shell. An app started from the Dock or an application menu may not see it. Then use `VIKUNJA_TOKEN_FILE` with a full path instead, as in the Claude Desktop example.

The formats were checked against the documentation of each client in December 2026. The examples were not run in the clients.

## Claude Code

`.mcp.json` in the root of your project ([documentation](https://code.claude.com/docs/en/mcp)):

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
    "vikunja": {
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
    "vikunja": {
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
    "vikunja": {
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
[mcp_servers.vikunja]
command = "vikunja-agent-mcp"
env_vars = ["VIKUNJA_TOKEN"]  # passed on from your environment

[mcp_servers.vikunja.env]
VIKUNJA_URL = "https://vikunja.example.com"
VIKUNJA_USERNAME = "alex"
```

## Any other stdio client

Give the client a command and environment variables. Many clients use this shape, but the file and the way to refer to a secret differ:

```json
{
  "mcpServers": {
    "vikunja": {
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

## Skill

The server holds a skill: short texts that tell an agent how to report a bug well, and how to triage, link, pick up and close issues with these tools. An MCP client reads them as resources. It begins with `skill://vikunja-issues/SKILL.md`, which the server instructions name, and that text says which of the files in `references/` to read for which work. For a client that loads skills from a directory, copy the whole directory [vikunja-issues](../internal/plugin/skills/vikunja-issues) into its skills directory. Take the directory of your version: on GitHub, choose the tag that `vikunja-agent-mcp --version` names.
