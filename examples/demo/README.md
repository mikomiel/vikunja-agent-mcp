# Demo

Try the server on a throwaway Vikunja with invented data. You get one project, "Demo", with lanes, labels and ten issues.

The demo is for your own machine only. Vikunja listens on `127.0.0.1`, its database has no password, and anyone on the machine can register an account. Put no real data into it. All data is kept in memory: it is gone when the containers stop.

## You need

- Linux or macOS, on x86-64 or arm64. We have not tried the demo on Windows
- Docker with `docker compose`, or Podman with `podman compose` (which needs `docker-compose` or `podman-compose` installed)
- Python 3.12 or later, for the seed script (standard library only)
- git and [uv](https://docs.astral.sh/uv/) (or pipx)
- an MCP client

The commands below use `docker`. With Podman, write `podman` instead.

## 1. Start

```sh
git clone https://github.com/mikomiel/vikunja-agent-mcp
cd vikunja-agent-mcp
uv tool install vikunja-agent-mcp
docker compose -f examples/demo/compose.yaml up -d
```

It starts Vikunja 2.9.1 and PostgreSQL. Go on only when `up -d` succeeded.

To use another port than 3456, run `export VIKUNJA_DEMO_PORT=4000` (with your port) before `up -d`, and use the same shell for the next steps.

## 2. Seed

```sh
python3 examples/demo/seed.py
```

If your `python3` is older than 3.12, run `uv run --no-project --python 3.12 examples/demo/seed.py` instead.

The script waits for Vikunja and then makes:

- the user `demo`, for the web interface
- the bot `bot-demo`, and an API token for it that has the [permissions the tools need](../../docs/configuration.md#token-permissions) and expires after 30 days
- the project `Demo` with the lanes To-Do, Urgent, Doing, On hold and Done
- ten issues: bugs from P0 to P3, one in progress, one that another one blocks, one with a checklist, and a few other tasks

It writes three files into `examples/demo/.generated/`, which git ignores:

| File | Holds |
|---|---|
| `token` | the API token of the bot |
| `login.txt` | the address, user name and password of the web interface |
| `mcp.json` | the client config; it names the token file and holds no token |

A second run changes nothing and says that the user `demo` exists already. If the first run stopped halfway, start over as described under [Clean up](#5-clean-up).

If the program is not on your `PATH`, give its path: `python3 examples/demo/seed.py --server /path/to/vikunja-agent-mcp`.

## 3. Connect a client

Claude Code, from the root of the repository:

```sh
claude --strict-mcp-config --mcp-config examples/demo/.generated/mcp.json
```

`--strict-mcp-config` leaves your other MCP servers out of this session.

For another client, copy the entry `vikunja-demo` from `mcp.json` into its MCP settings. It has the command and four environment variables, with full paths. The rules of this board are in [board.toml](board.toml).

To watch the board, open the address in `login.txt` (<http://127.0.0.1:3456> unless you changed the port) and log in with the user name and password from that file.

## 4. Try

Ask the agent:

1. `Which bug on the board should I work on next, and why? Which ones did you leave out?`
2. `While testing I saw that the export writes all times in UTC, also when the account uses another time zone. Look for a duplicate, then file a bug.`
3. `The typo on the save button is fixed in example/demo#12. Close that bug and record the evidence.`

For the first one, the server leaves out the bug in the lane Doing and the bug that waits for another one, and says so. For the third one, the card moves to Done.

## 5. Clean up

```sh
docker compose -f examples/demo/compose.yaml down
rm -rf examples/demo/.generated
```

To remove the server too, run `uv tool uninstall vikunja-agent-mcp` (or `pipx uninstall vikunja-agent-mcp`).

To start over, run `down`, then `up -d` and the seed script again.

## If something fails

- `Vikunja did not answer`: run `docker compose -f examples/demo/compose.yaml logs vikunja`. A few database errors right after the start are normal: Vikunja restarts until the database is up.
- The client does not connect to the server: run `unset VIKUNJA_TOKEN` in that shell and start the client again. The demo uses a token file, and the server does not start when both are set.
- The log says that the server is listening, but `127.0.0.1:3456` still does not answer: the container engine does not forward the published port. We saw this with rootful Podman on WSL 2 in mirrored networking mode.
