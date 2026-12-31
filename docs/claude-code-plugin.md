# Claude Code plugin

The plugin adds two things to Claude Code: the MCP server and the skill `vikunja-issues`.

You need [uv](https://docs.astral.sh/uv/) on your `PATH`, on Linux, macOS or Windows (Windows from version 0.4.0). The plugin starts the server with `uvx`, which downloads it from PyPI. You also need your Vikunja address and an API token, preferably of a [bot account](configuration.md#accounts).

## Install

```sh
claude plugin marketplace add mikomiel/vikunja-agent-mcp
claude plugin install vikunja-agent-mcp@vikunja-agent-mcp
```

## Configure

Without these settings the plugin adds no server, and `claude mcp list` does not say why. Start `claude` and run:

```text
/plugin configure vikunja-agent-mcp@vikunja-agent-mcp
```

| Field | What to enter |
|---|---|
| Vikunja URL | The address of your Vikunja, such as `https://vikunja.example.com` |
| API token | A Vikunja API token |
| Your username | The Vikunja username of the person the agent works for. You can leave it empty |

Claude Code keeps the token in its credential store, not in `settings.json`. On Linux that store is a file in your Claude Code configuration folder, and it is not encrypted. Enter it in this dialog, not on a command line.

Restart Claude Code, then check the server with `/mcp`.

## Update

```sh
claude plugin marketplace update vikunja-agent-mcp
claude plugin update vikunja-agent-mcp@vikunja-agent-mcp
```

Each version of the plugin has the skill and runs the server of the same release. A new version reaches PyPI some minutes after its release. If the server does not start right after an install or an update, wait a little and restart Claude Code. If it still fails, check that the version is on [PyPI](https://pypi.org/project/vikunja-agent-mcp/#history).

## Remove

```sh
claude plugin uninstall vikunja-agent-mcp@vikunja-agent-mcp
claude plugin marketplace remove vikunja-agent-mcp
```
