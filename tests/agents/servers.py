"""The two MCP servers: how a client is set up for each, and a small client without a model."""

from __future__ import annotations

import json
import pathlib
import subprocess
import urllib.request

from board import Board, vikunja

HERE = pathlib.Path(__file__).resolve().parent
ARMS = ["agent", "native"]
START = [
    {"jsonrpc": "2.0", "id": 1, "method": "initialize",
     "params": {"protocolVersion": "2025-06-18", "capabilities": {},
                "clientInfo": {"name": "compare", "version": "1"}}},
    {"jsonrpc": "2.0", "method": "notifications/initialized"},
]


def write_private(path: pathlib.Path, text: str) -> None:
    path.touch(mode=0o600)
    path.write_text(text)


def server_config(arm: str, board: Board, server: str, home: pathlib.Path) -> dict:
    """The MCP server of one arm, as its own documentation sets it up."""
    if arm == "native":
        return {"type": "http", "url": board.api.base + "/api/v2/mcp",
                "headers": {"Authorization": f"Bearer {board.native_token()}"}}
    write_private(home / "token", board.agent_token)
    settings = {"VIKUNJA_URL": board.api.base, "VIKUNJA_TOKEN_FILE": str(home / "token"),
                "VIKUNJA_USERNAME": board.api.name, "VIKUNJA_MCP_CONFIG": str(HERE / "board.toml")}
    return {"type": "stdio", "command": server, "args": [], "env": settings}


def ask(config: dict, method: str, params: dict) -> tuple[dict, dict]:
    """Start a session with a server and ask one thing. Return its greeting and the answer."""
    messages = [*START, {"jsonrpc": "2.0", "id": 2, "method": method, "params": params}]
    hello, answer = (ask_http if config["type"] == "http" else ask_program)(config, messages)
    return hello["result"], answer["result"]


def ask_http(config: dict, messages: list[dict]) -> list[dict]:
    answers = []
    for message in messages:
        headers = {"Content-Type": "application/json", **config["headers"],
                   "Accept": "application/json, text/event-stream"}
        request = urllib.request.Request(config["url"], json.dumps(message).encode(), headers)
        with vikunja.OPENER.open(request, timeout=30) as response:
            text = response.read().decode()
        if text.startswith("{"):
            answers.append(json.loads(text))
        else:
            answers += [json.loads(line[5:]) for line in text.splitlines() if line[:5] == "data:"]
    return answers


def ask_program(config: dict, messages: list[dict]) -> list[dict]:
    answers = []
    with subprocess.Popen([config["command"]], env=config["env"], text=True,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as process:
        for message in messages:
            process.stdin.write(json.dumps(message) + "\n")
            process.stdin.flush()
            if "id" in message:
                answers.append(json.loads(process.stdout.readline()))
    return answers
