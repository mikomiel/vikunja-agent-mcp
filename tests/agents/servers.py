"""The two MCP servers: how a client is set up for each, and a small client without a model."""

from __future__ import annotations

import json
import os
import pathlib
import select
import subprocess
import time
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


class MCPSession:
    """Persistent MCP session over Streamable HTTP or stdio."""

    def __init__(self, config: dict, timeout: float = 30):
        transport = config.get("type")
        if transport not in {"http", "stdio"}:
            raise ValueError(f"unsupported MCP transport: {transport!r}")
        self._config = config
        self._transport = transport
        self._timeout = timeout
        self._next_id = 2
        self._session_id: str | None = None
        self._protocol_version: str | None = None
        self._process: subprocess.Popen[str] | None = None
        self._buf = bytearray()
        self.hello: dict = {}

    def __enter__(self) -> MCPSession:
        if self._transport == "stdio":
            self._process = subprocess.Popen(
                [self._config["command"], *self._config.get("args", [])],
                env=self._config.get("env"),
                text=True,
                encoding="utf-8",
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.DEVNULL,
                start_new_session=True,
            )
        try:
            init_resp = self._send(START[0], timeout=self._timeout)
            if not init_resp or init_resp.get("error") is not None:
                raise RuntimeError(f"MCP initialize failed: {init_resp}")
            self.hello = init_resp.get("result") or {}
            protocol_version = self.hello.get("protocolVersion")
            if isinstance(protocol_version, str) and protocol_version:
                self._protocol_version = protocol_version
            self._send(START[1], timeout=self._timeout)
        except BaseException:
            self.__exit__(None, None, None)
            raise
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        proc = self._process
        if proc is None:
            return
        self._process = None
        if proc.stdin is not None:
            try:
                proc.stdin.close()
            except (OSError, ValueError):
                pass
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)
        if proc.stdout is not None:
            try:
                proc.stdout.close()
            except (OSError, ValueError):
                pass

    def _send(self, message: dict, timeout: float) -> dict | None:
        if self._transport == "http":
            return self._send_http(message, timeout)
        return self._send_stdio(message, timeout)

    def _send_http(self, message: dict, timeout: float) -> dict | None:
        headers = {
            "Content-Type": "application/json",
            **self._config.get("headers", {}),
            "Accept": "application/json, text/event-stream",
        }
        if self._session_id:
            headers["Mcp-Session-Id"] = self._session_id
        if self._protocol_version:
            headers["MCP-Protocol-Version"] = self._protocol_version
        request = urllib.request.Request(
            self._config["url"],
            json.dumps(message).encode("utf-8"),
            headers,
            method="POST",
        )
        with vikunja.OPENER.open(request, timeout=timeout) as response:
            session_id = response.headers.get("Mcp-Session-Id")
            if session_id:
                self._session_id = session_id
            raw = response.read()
        if "id" not in message:
            return None
        req_id = message["id"]
        text = raw.decode("utf-8")
        if text.lstrip().startswith("{"):
            data = json.loads(text)
            if isinstance(data, dict) and data.get("id") == req_id:
                return data
            raise RuntimeError(f"unexpected JSON response for request {req_id}")
        data_lines: list[str] = []

        def flush() -> dict | None:
            if not data_lines:
                return None
            payload = "\n".join(data_lines).strip()
            data_lines.clear()
            if not payload or payload == "[DONE]":
                return None
            try:
                data = json.loads(payload)
            except ValueError:
                return None
            if isinstance(data, dict) and data.get("id") == req_id:
                return data
            return None

        for line in text.splitlines():
            if not line:
                matched = flush()
                if matched is not None:
                    return matched
                continue
            if line.startswith("data:"):
                data_lines.append(line[5:].removeprefix(" "))
        matched = flush()
        if matched is not None:
            return matched
        raise RuntimeError(f"no SSE response for request {req_id}")

    def _read_stdio_line(self, deadline: float) -> str:
        proc = self._process
        if proc is None or proc.stdout is None:
            raise RuntimeError("MCP stdio session is not open")
        if os.name != "posix":
            line = proc.stdout.readline()
            if not line:
                raise RuntimeError("MCP server closed stdout unexpectedly")
            return line
        fd = proc.stdout.fileno()
        while True:
            newline = self._buf.find(b"\n")
            if newline != -1:
                line_bytes = bytes(self._buf[: newline + 1])
                del self._buf[: newline + 1]
                return line_bytes.decode("utf-8")
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise TimeoutError("MCP server timed out waiting for response")
            ready, _, _ = select.select([fd], [], [], remaining)
            if not ready:
                raise TimeoutError("MCP server timed out waiting for response")
            chunk = os.read(fd, 65536)
            if not chunk:
                raise RuntimeError("MCP server closed stdout unexpectedly")
            self._buf.extend(chunk)

    def _send_stdio(self, message: dict, timeout: float) -> dict | None:
        proc = self._process
        if proc is None or proc.stdin is None:
            raise RuntimeError("MCP stdio session is not open")
        try:
            proc.stdin.write(json.dumps(message) + "\n")
            proc.stdin.flush()
        except (BrokenPipeError, OSError) as error:
            raise RuntimeError("MCP server closed stdin unexpectedly") from error
        if "id" not in message:
            return None
        req_id = message["id"]
        deadline = time.monotonic() + timeout
        while True:
            line = self._read_stdio_line(deadline).strip()
            if not line:
                continue
            data = json.loads(line)
            if isinstance(data, dict) and data.get("id") == req_id:
                return data

    def _request(self, method: str, params: dict, timeout: float) -> dict:
        req_id = self._next_id
        self._next_id += 1
        resp = self._send(
            {"jsonrpc": "2.0", "id": req_id, "method": method, "params": params},
            timeout=timeout,
        )
        if resp is None:
            raise RuntimeError(f"no response for {method}")
        return resp

    def list_tools(self, timeout: float = 30) -> list[dict]:
        tools: list[dict] = []
        cursor: str | None = None
        seen_cursors: set[str] = set()
        while True:
            params = {"cursor": cursor} if cursor else {}
            resp = self._request("tools/list", params, timeout=timeout)
            if resp.get("error") is not None:
                raise RuntimeError(f"tools/list failed: {resp['error']}")
            result = resp.get("result") or {}
            tools.extend(result.get("tools") or [])
            next_cursor = result.get("nextCursor")
            if not next_cursor:
                break
            if next_cursor in seen_cursors:
                raise RuntimeError(f"tools/list cursor did not advance: {next_cursor!r}")
            seen_cursors.add(next_cursor)
            cursor = next_cursor
        return tools

    def call_tool(self, name: str, arguments: dict, timeout: float = 30) -> tuple[str, bool]:
        resp = self._request(
            "tools/call",
            {"name": name, "arguments": arguments},
            timeout=timeout,
        )
        if resp.get("error") is not None:
            return json.dumps(resp["error"]), True
        result = resp.get("result") or {}
        parts = []
        for block in result.get("content") or []:
            if isinstance(block, dict) and block.get("type") == "text" and isinstance(
                block.get("text"), str
            ):
                parts.append(block["text"])
            else:
                parts.append(json.dumps(block))
        return "\n".join(parts), bool(result.get("isError"))
