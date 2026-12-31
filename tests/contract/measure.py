"""Measure what one tool call costs: requests to Vikunja, time, CPU and peak memory of the server.

    python3 tests/contract/measure.py [options] -- <command that starts the server over stdio>

It needs Linux (/proc) and the standard library. The board is synthetic and lives in the fake
Vikunja, in this process. Every request waits --delay seconds before its answer. The fake answers
a repeated GET from memory, so that its own work stays out of the numbers; a list therefore does
not show what a measured write added. Each measurement starts a new server, so nothing is warm
there. `peak` is the highest resident set of that process (VmHWM), its start included. A column is
the median of the runs (counts: the lower middle one); the routes are of a run with that many
requests. A request that the fake has not logged when its server has ended is not counted.
"""

import argparse
import collections
import json
import os
import random
import re
import statistics
import sys
import tempfile
import threading
import time
from http.server import ThreadingHTTPServer
from pathlib import Path
from typing import Any

import fake_vikunja
import run

WORDS = (
    "account agent answer archive attach batch board branch buffer build cache call channel "
    "check client close comment config connect cursor daemon date delete deploy device digest "
    "disk driver editor email empty encode entry error event export field file filter flag flush "
    "folder format frame gateway handler header health import index input invoice job key label "
    "lane layout limit link list lock login lookup manifest memory merge message method metric "
    "mirror mobile model module monitor network node notify offset option order output owner "
    "packet page parser password patch path payment permission pipeline plugin policy port "
    "preview printer profile project proxy query queue quota reader record refresh release "
    "reload remote render replay report request reset resize response restore result retry role "
    "route row rule runner save schedule schema search secret section server session setting "
    "share signal socket sort source stale start state status stop storage stream string submit "
    "sync table tag task template tenant thread timeout token trace transfer trigger type "
    "unit update upload user value version view volume wait warning webhook widget window worker"
).split()


class Fake(fake_vikunja.Handler):
    delay = 0.0
    cache: dict[tuple[str, str], Any]

    def handle_request(self) -> None:
        if self.path.startswith("/_fake/"):
            return super().handle_request()
        log = self.vikunja.requests
        time.sleep(self.delay)
        if log is not self.vikunja.requests:  # An ended server sent it: not the next run's.
            self.close_connection = True
            return None
        self.key = (self.headers.get("Authorization", ""), self.path)
        if self.command == "GET" and self.key in self.cache:
            with self.vikunja.lock:
                self.vikunja.requests.append({"method": "GET", "path": self.path})
            return self.reply(200, self.cache[self.key])
        super().handle_request()

    def reply(self, status: int, body: Any, headers: dict[str, str] | None = None) -> None:
        if self.command == "GET" and status == 200 and not self.path.startswith("/_fake/"):
            self.cache[self.key] = body
        super().reply(status, body, headers)

    do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = handle_request


class FakeServer(ThreadingHTTPServer):
    request_queue_size = 128  # Or parallel connections wait a second for a retry.

    def handle_error(self, request: Any, client_address: Any) -> None:
        if not isinstance(sys.exception(), ConnectionError):  # The server gave up on a request.
            super().handle_error(request, client_address)


def text(rng: random.Random, size: int) -> str:
    """HTML paragraphs of about `size` characters."""
    paragraphs, length = [], 0
    while length < size:
        line = " ".join(rng.choices(WORDS, k=50))
        paragraphs.append(f"<p>{line}.</p>")
        length += len(paragraphs[-1])
    return "".join(paragraphs)


def board(bugs: int) -> dict[str, Any]:
    rng = random.Random(1)
    tasks: list[dict[str, Any]] = [
        {
            "title": f"{rng.choice(WORDS)}: {' '.join(rng.choices(WORDS, k=6))} {number}",
            "description": text(rng, 2000),
            "priority": rng.randint(1, 4),
            "labels": ["bug"],
        }
        for number in range(bugs)
    ]
    tasks[0]["comments"] = [text(rng, 500) for _ in range(20)]
    return {"tasks": tasks, "lanes": ["P0", "P1", "P2", "P3"]}


def arguments(tool: str, number: int) -> dict[str, Any]:
    """The arguments of the call with this number among the parallel ones."""
    title = f"importer: the upload of a large file stops with a timeout {number}"
    one = {"task_id": "DEMO-1"}
    return {
        "get_task": one,
        "list_comments": one,
        "list_tasks": {"project": "DEMO"},
        "list_bugs": {"project": "DEMO"},
        "find_duplicates": {"project": "DEMO", "title": title},
        "find_pairs": {"project": "DEMO"},
        "file_bug": {
            "project": "DEMO",
            "component": "importer",
            "summary": f"the upload of a large file stops with a timeout {number}",
            "severity": "P2",
            "evidence": "The request ends after the limit.",
            "impact": "The file is not stored.",
            "fix": "Send the file in parts.",
            "found_while": "A test of the upload.",
        },
        "comment": {**one, "comment": f"Seen again {number}"},
    }[tool]


TOOLS = (
    "get_task list_comments list_tasks list_bugs "
    "find_duplicates find_pairs file_bug comment"
).split()


def cpu_seconds(pid: int) -> float:
    fields = Path(f"/proc/{pid}/stat").read_text(encoding="utf-8").rsplit(")", 1)[1].split()
    return (int(fields[11]) + int(fields[12])) / os.sysconf("SC_CLK_TCK")


def calls(server: run.Server, tool: str, count: int) -> list[Any]:
    """Send `count` calls at once and return their results."""
    for number in range(count):
        name = "vikunja_" + tool.replace("find_pairs", "find_duplicates")  # Without a title.
        params = {"name": name, "arguments": arguments(tool, number)}
        message = {"jsonrpc": "2.0", "id": 100 + number, "method": "tools/call", "params": params}
        server.write(message)
    results: list[Any] = []
    watchdog = threading.Timer(run.CALL_SECONDS, server.process.kill)
    watchdog.start()
    try:
        while len(results) < count:
            line = server.process.stdout.readline()
            if not line:
                raise run.Failure(f"the server stopped: {server.log()}")
            reply = json.loads(line)
            if reply.get("id", 0) >= 100:
                result = reply.get("result", {"isError": True, "content": reply.get("error")})
                if result.get("isError"):
                    raise run.Failure(f"{tool} failed: {run.hide(str(result['content']))}")
                results.append(result["structuredContent"])
    finally:
        watchdog.cancel()
    return results


def measure(command: list[str], settings: dict[str, str], tool: str, count: int) -> dict[str, Any]:
    with run.Server(command, settings, False) as server:
        server.initialize()
        pid = server.process.pid
        cpu, started = cpu_seconds(pid), time.monotonic()
        results = calls(server, tool, count)
        took = time.monotonic() - started
        status = Path(f"/proc/{pid}/status").read_text(encoding="utf-8")
        return {
            "ms": took * 1000,
            "cpu": (cpu_seconds(pid) - cpu) * 1000,
            "peak": int(re.search(r"VmHWM:\s+(\d+)", status)[1]) / 1024,
            "hints": sum(
                one.get("possible_duplicates", {}).get("status") == "ok" for one in results
            ),
        }


def measure_board(options: argparse.Namespace, bugs: int, home: str) -> None:
    vikunja = fake_vikunja.Vikunja()
    handler = type("Bound", (Fake,), {"vikunja": vikunja, "cache": {}})
    fake = FakeServer(("127.0.0.1", 0), handler)
    threading.Thread(target=fake.serve_forever, args=(0.05,), daemon=True).start()
    url = f"http://127.0.0.1:{fake.server_port}"
    driver = run.Vikunja(url, "tk_alex", "alex", "sam", True)
    driver.seed(board(bugs))
    settings = {
        "PATH": os.environ.get("PATH", ""),
        "HOME": home,
        "VIKUNJA_URL": url,
        "VIKUNJA_TOKEN": driver.token({}),
        "VIKUNJA_USERNAME": "alex",
        "VIKUNJA_TZ": "UTC",
    }
    routes = []
    for tool in options.only:
        for count in (1, options.parallel):
            handler.delay = 0
            measure(options.command, settings, tool, 1)  # Fill the cache of the fake.
            handler.delay, rows = options.delay, []
            for _ in range(options.runs):
                vikunja.requests = []
                row = measure(options.command, settings, tool, count)  # Its server has ended.
                made = list(vikunja.requests)
                rows.append(row | {"requests": len(made), "made": made})
            ms, cpu, peak = (statistics.median(r[k] for r in rows) for k in ("ms", "cpu", "peak"))
            requests = statistics.median_low(r["requests"] for r in rows)
            hinted = statistics.median_low(r["hints"] for r in rows)
            if count == 1:
                made = [
                    f"{one['method']} "
                    + re.sub(r"/\d+", "/N", one["path"].split("?")[0].removeprefix("/api/v2"))
                    for one in next(r["made"] for r in rows if r["requests"] == requests)
                ]
                routes.append((tool, collections.Counter(made)))
            hints = f"{hinted}/{count}" if tool == "file_bug" else ""
            print(
                f"| {bugs} | {tool} | {count} | {requests} | {ms:.0f} | {cpu:.0f} "
                f"| {peak:.1f} | {hints} |",
                flush=True,
            )
    fake.shutdown()
    print("\nRequests of one call, in a run with the median number of requests:")
    for tool, made in routes:
        print(f"{bugs} bugs, {tool}: " + ", ".join(f"{n} x {route}" for route, n in made.items()))


def main() -> None:
    parser = argparse.ArgumentParser(description="Measure the tool calls of an MCP server.")
    parser.add_argument("--delay", type=float, default=0.02, help="seconds per request (0.02)")
    parser.add_argument("--bugs", type=int, nargs="+", default=[50, 500], help="open bugs")
    parser.add_argument("--parallel", type=int, default=12, help="calls at the same time")
    parser.add_argument("--runs", type=int, default=3, help="runs; each column is their median")
    parser.add_argument("--only", nargs="+", choices=TOOLS, default=TOOLS, help="tools")
    parser.add_argument("command", nargs="+", help="the command that starts the server")
    options = parser.parse_args()
    if sys.platform != "linux":
        parser.error("it needs Linux (/proc)")
    if min(*options.bugs, options.parallel, options.runs) < 1:
        parser.error("--bugs, --parallel and --runs need at least 1")
    with tempfile.TemporaryDirectory() as home:
        for bugs in options.bugs:
            print(f"\nDelay {options.delay * 1000:g} ms per request.\n")
            print("| bugs | tool | calls | requests | ms | CPU ms | peak MiB | hint |")
            print("|---|---|---|---|---|---|---|---|")
            measure_board(options, bugs, home)


if __name__ == "__main__":
    main()
