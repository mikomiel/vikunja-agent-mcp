#!/usr/bin/env python3
"""Compare this server with the MCP server inside Vikunja, by what agents do to a board.

    compare.py prove                    try the checks without a model
    compare.py sizes --server PROGRAM   measure the tool definitions and the instructions
    compare.py run --server PROGRAM     run the sessions that are not in the result file yet
    compare.py score                    judge the boards in the result file again
    compare.py summary                  print the tables of the result file

It works only on a throwaway Vikunja on this machine. See README.md next to this file.
"""

from __future__ import annotations

import argparse
import collections
import concurrent.futures
import hashlib
import itertools
import json
import os
import pathlib
import re
import shutil
import statistics
import subprocess
import sys
import tempfile
import threading
import time
import urllib.parse

from board import Board, vikunja
from openai_client import NoResult, talk_openai, validate_api_base
from prove import prove
from servers import ARMS, HERE, ask, server_config, write_private
from tasks import GROUPS, TASKS, groups, misplaced, verdict

NAME = "vikunja"  # The name of the MCP server in both arms, so that it tells the model nothing.
SEARCH = "ToolSearch"  # The tool of Claude Code that loads tool definitions on demand.
RESOURCE = "ReadMcpResourceTool"  # The tool of Claude Code that reads a resource, such as a skill.
RESOURCES = ["ListMcpResourcesTool", RESOURCE]
LOADING = ["demand", "start"]
INPUT = {"fresh": "input_tokens", "cache_write": "cache_creation_input_tokens",
         "cache_read": "cache_read_input_tokens"}
TOKENS = {**INPUT, "output": "output_tokens"}
# Errors that say nothing about a server. Every other error is a result of the session.
OUTSIDE = (r"(usage|session|weekly|hour|rate).?limit|hit your|overloaded|log ?in|authenticat|"
           r"credit|connection|network|API Error: (401|403|429|5\d\d)")
SAVED = re.compile(r"\s*<persisted-output>|Error: result .* exceeds maximum allowed tokens")


def saved_answers(folder: pathlib.Path) -> pathlib.Path:
    """Where Claude Code saves large answers of a session that works in this folder."""
    config = os.environ.get("CLAUDE_CONFIG_DIR") or os.path.expanduser("~/.claude")
    return pathlib.Path(config, "projects", re.sub(r"[^A-Za-z0-9]", "-", str(folder)))


def environment(args) -> dict[str, str]:
    keep = ["HOME", "PATH", "CLAUDE_CONFIG_DIR", *args.pass_env]
    # On demand is what Claude Code does without a setting, so that way sets nothing.
    loading = {"ENABLE_TOOL_SEARCH": "false"} if args.loading == "start" else {}
    return {"LANG": "C.UTF-8", "CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1", **loading,
            **{name: os.environ[name] for name in keep if name in os.environ}}


def talk(args, home: pathlib.Path, model: str, rules: str, prompt: str,
         barrier: threading.Barrier | None = None) -> tuple[list[dict], bool]:
    """Run one session of Claude Code with the one MCP server, and with Read for the answers that
    Claude Code saves to a file. Return its events, and whether it ran out of time."""
    folder = home / "empty"
    folder.mkdir()
    saved = saved_answers(folder)
    # Without the search tool in this list, Claude Code loads all definitions at the start.
    tools = ["Read", SEARCH] if args.loading == "demand" else ["Read"]
    tools += RESOURCES if args.skill else []
    command = [
        args.claude, "-p", "--model", model,
        "--append-system-prompt", rules,
        "--setting-sources", "", "--strict-mcp-config", "--mcp-config", str(home / "mcp.json"),
        "--tools", *tools, "--allowedTools", f"mcp__{NAME}", f"Read(/{saved}/**)",
        "--disable-slash-commands",
        "--no-session-persistence", "--output-format", "stream-json", "--verbose",
    ]
    events, late = [], threading.Event()
    if barrier is not None:
        try:
            barrier.wait(timeout=30)
        except threading.BrokenBarrierError as error:
            raise NoResult("parallel agents did not start together") from error
    # A process group of its own: Ctrl-C stops the run after the present sessions, not in them.
    with subprocess.Popen(command, cwd=folder, env=environment(args), stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True,
                          start_new_session=True) as process:
        def stop() -> None:
            late.set()
            process.kill()

        watchdog = threading.Timer(args.timeout, stop)
        watchdog.start()
        try:
            process.stdin.write(prompt)
            process.stdin.close()
            for line in process.stdout:
                try:
                    events.append(json.loads(line))
                except ValueError:
                    if late.wait(1):  # The last line is cut off.
                        break
                    raise
                if events[-1].get("subtype") == "init":
                    only_our_server(events[-1], tools)
        except BaseException:
            process.kill()
            raise
        finally:
            watchdog.cancel()
            shutil.rmtree(saved, ignore_errors=True)
    return events, late.is_set()


def only_our_server(init: dict, tools: list[str]) -> None:
    """Stop a session that has other tools, plugins or memory, or that lacks the server or one of
    the tools of Claude Code that it needs."""
    ours = [tool for tool in init["tools"] if tool.startswith(f"mcp__{NAME}__")]
    strange = sorted(set(init["tools"]) - set(ours) ^ set(tools))
    strange += [s["name"] for s in init["mcp_servers"] if s["name"] != NAME]
    strange += [p["name"] for p in init.get("plugins", []) if p.get("path") != "builtin"]
    if strange or init.get("memory_paths") or not ours:
        raise NoResult(f"the session is not isolated, or lacks tools: {strange}")


def measure(events: list[dict], late: bool, seconds: float) -> dict:
    """The numbers of one session. A session that ran out of time has no totals."""
    calls, searches, resources, errors, saved, first = {}, set(), [], 0, 0, 0
    model = next((e["model"] for e in events if e.get("subtype") == "init"), "")
    for event in events:
        message = event.get("message")
        if not isinstance(message, dict):  # Some events of the type "system" have a text there.
            message = {}
        content = message.get("content")
        parts = [p for p in content if isinstance(p, dict)] if isinstance(content, list) else []
        for part in parts:
            if part["type"] == "tool_use" and part["name"] == SEARCH:
                searches.add(part["id"])
            elif part["type"] == "tool_use":
                calls[part["id"]] = part["name"]
                # Claude Code refuses a call without an address.
                if part["name"] == RESOURCE and part["input"].get("uri"):
                    resources.append(str(part["input"]["uri"]))
            elif (part["type"] == "tool_result" and part["tool_use_id"] not in searches
                  and calls.get(part["tool_use_id"]) != "Read"):
                text = part.get("content") or ""
                if isinstance(text, list):
                    text = "".join(p.get("text", "") for p in text)
                large = bool(SAVED.match(text))
                saved += large
                errors += bool(part.get("is_error")) and not large
        if event["type"] == "assistant" and not message["model"].startswith("<"):
            first = first or sum(message["usage"].get(field) or 0 for field in INPUT.values())
    result = next((e for e in reversed(events) if e["type"] == "result"), {})
    ended = "in order" if result else "out of time"
    if result.get("is_error"):
        ended = f"{result.get('subtype')}: {result.get('result') or result.get('errors')}"[:300]
        if re.search(OUTSIDE, ended, re.I):
            raise NoResult(ended)
    if not model or not (result or late):
        raise NoResult("Claude Code stopped without a result")
    usage = result.get("usage", {})
    return {
        "model": model, "ended": ended, "calls": len(calls),
        "tool_searches": len(searches), "tool_errors": errors, "large_answers": saved,
        "file_reads": list(calls.values()).count("Read"), "resource_reads": resources,
        **{name: usage.get(field) for name, field in TOKENS.items()}, "first_input": first,
        "cost_usd": result.get("total_cost_usd"), "seconds": round(seconds, 1),
        "turns": result.get("num_turns"),
    }


def calls_before_report(events: list[dict]) -> int | None:
    """The calls before the first one that writes how far a large goal is: what the agent needed to
    see the whole. None without such a call."""
    count = 0
    for event in events:
        message = event.get("message")
        if not isinstance(message, dict):
            continue
        content, inputs = message.get("content"), []
        for part in content if isinstance(content, list) else []:
            if isinstance(part, dict) and part["type"] == "tool_use" and part["name"] != SEARCH:
                inputs.append(part["input"])
        for call in message.get("tool_calls") or []:  # An OpenAI-compatible endpoint.
            try:
                inputs.append(json.loads(call["function"].get("arguments") or "{}"))
            except ValueError:
                inputs.append({})
        for values in inputs:
            text = "\n".join(map(str, values.values())) if isinstance(values, dict) else ""
            if len(groups(text)) == len(GROUPS):
                return count
            count += 1
    return None


def aggregate(runs: list[dict], wall_seconds: float) -> dict:
    """Combine per-agent metrics of a multi-session task into one top-level row."""
    summed = ("calls", "tool_searches", "tool_errors", "large_answers", "file_reads",
              "first_input", "turns", "cost_usd", *TOKENS)

    def total(field: str):
        values = [run.get(field) for run in runs]
        return None if any(v is None for v in values) else sum(values)

    ended = ("in order" if all(run["ended"] == "in order" for run in runs) else
             "; ".join(f"agent {i}: {run['ended']}"
                       for i, run in enumerate(runs, 1) if run["ended"] != "in order"))
    return {
        "model": runs[0]["model"],
        "ended": ended,
        **{field: total(field) for field in summed},
        "resource_reads": [uri for run in runs for uri in run.get("resource_reads", [])],
        "seconds": round(wall_seconds, 1),
        "agents": runs,
    }


def session(args, job: dict) -> dict:
    """Make a board, let the agent(s) work on it, and check the board."""
    task = next(one for one in TASKS if one.name == job["task"])
    board = Board(args.url)
    if task.setup is not None:
        task.setup(board)
    before = board.snapshot()
    rules = (HERE / "rules.md").read_text()
    for name, value in (("owner", board.api.name), ("owner_id", board.owner_id),
                        ("bot", board.bot), ("bot_id", board.bot_id),
                        ("project", board.project)):
        rules = rules.replace("{" + name + "}", str(value))
    raw_prompts = (task.prompt,) if isinstance(task.prompt, str) else task.prompt
    prompts = [prompt.format(**board.ids) for prompt in raw_prompts]
    client = getattr(args, "client", "claude")
    mid = None
    with tempfile.TemporaryDirectory(prefix="compare-") as folder:
        home = pathlib.Path(folder).resolve()

        def save_events(events: list[dict], suffix: str = "") -> None:
            if args.keep:
                safe = [re.sub(r"[^A-Za-z0-9._-]+", "_", str(value)) for value in job.values()]
                name = "-".join(safe) + f"{suffix}.jsonl"
                (args.keep / name).write_text("".join(json.dumps(e) + "\n" for e in events))

        if len(prompts) == 1:
            server = server_config(job["arm"], board, args.server, home)
            if client == "openai":
                events, numbers = talk_openai(args, server, job["alias"], rules, prompts[0])
                save_events(events)
            else:
                write_private(home / "mcp.json", json.dumps({"mcpServers": {NAME: server}}))
                start = time.monotonic()
                events, late = talk(args, home, job["alias"], rules, prompts[0])
                seconds = time.monotonic() - start
                save_events(events)
                numbers = measure(events, late, seconds)
            numbers["calls_before_report"] = calls_before_report(events)
        else:
            homes, servers = [], []
            for i in range(1, len(prompts) + 1):
                sub = home / f"agent-{i}"
                sub.mkdir()
                server = server_config(job["arm"], board, args.server, sub)
                if client == "claude":
                    write_private(sub / "mcp.json", json.dumps({"mcpServers": {NAME: server}}))
                homes.append(sub)
                servers.append(server)
            barrier = threading.Barrier(len(prompts)) if task.mode == "parallel" else None

            def run_one(index: int) -> tuple[list[dict], dict | bool, float]:
                started = time.monotonic()
                try:
                    if client == "openai":
                        ev, metrics = talk_openai(
                            args, servers[index], job["alias"], rules,
                            prompts[index], barrier=barrier,
                        )
                        return ev, metrics, time.monotonic() - started
                    ev, late_flag = talk(
                        args, homes[index], job["alias"], rules,
                        prompts[index], barrier=barrier,
                    )
                    return ev, late_flag, time.monotonic() - started
                except BaseException:
                    if barrier is not None:
                        barrier.abort()
                    raise

            def finish(events: list[dict], info: dict | bool, elapsed: float) -> dict:
                if client == "openai":
                    assert isinstance(info, dict)
                    return info
                return measure(events, bool(info), elapsed)

            if task.mode == "parallel":
                wall_start = time.monotonic()
                with concurrent.futures.ThreadPoolExecutor(len(prompts)) as pool:
                    outcomes = list(pool.map(run_one, range(len(prompts))))
                wall_seconds = time.monotonic() - wall_start
                runs = []
                for i, (events, info, elapsed) in enumerate(outcomes, 1):
                    save_events(events, f"-{i}")
                    runs.append(finish(events, info, elapsed))
                numbers = aggregate(runs, wall_seconds)
            else:
                runs, total_elapsed = [], 0.0
                for i in range(len(prompts)):
                    events, info, elapsed = run_one(i)
                    save_events(events, f"-{i + 1}")
                    runs.append(finish(events, info, elapsed))
                    total_elapsed += elapsed
                    if i == 0:
                        mid = board.snapshot()
                numbers = aggregate(runs, total_elapsed)
    seen = board.seen(before, board.snapshot(), mid=mid)
    failed = verdict(task.name, seen)
    return {**job, "success": not failed, "failed": failed, **numbers, "board": seen}


def read_results(path: pathlib.Path) -> list[dict]:
    rows = []
    for number, line in enumerate(path.read_text().splitlines() if path.exists() else [], 1):
        try:
            rows.append(json.loads(line))
        except ValueError:
            sys.exit(f"{path}: line {number} is broken. Remove it, and its session runs again.")
    return rows


def setups(args) -> dict[tuple[str, str], dict]:
    """What the sessions of an arm and a task depend on, besides the checks."""
    client = getattr(args, "client", "claude")
    vikunja_version = vikunja.request(args.url, "GET", "/api/v1/info")["version"]
    program = hashlib.sha256(pathlib.Path(args.server).read_bytes()).hexdigest()[:12]
    shared = [(HERE / name).read_text() for name in ("rules.md", "board.toml", "board.py")]

    def digest(prompt: str | tuple[str, ...], mode: str) -> str:
        return hashlib.sha256(json.dumps([shared, prompt, mode]).encode()).hexdigest()[:12]

    if client == "openai":
        api_base = validate_api_base(args.api_base)
        return {
            (arm, task.name): {
                "client": "openai",
                "api_base": api_base,
                "reasoning_effort": args.reasoning_effort or "",
                "max_turns": args.max_turns,
                "vikunja": vikunja_version,
                "server": program if arm == "agent" else "native",
                "request": digest(task.prompt, task.mode),
                "loading": "start",
            } for arm in ARMS for task in TASKS}

    text = subprocess.run([args.claude, "--version"], env=environment(args), text=True,
                          capture_output=True, check=True).stdout
    return {
        (arm, task.name): {
            "claude": re.search(r"([\d.]+) \(Claude Code\)", text)[1], "vikunja": vikunja_version,
            "server": program if arm == "agent" else "native",
            "request": digest(task.prompt, task.mode), "loading": args.loading,
            **({"skill": True} if args.skill else {}),
        } for arm in ARMS for task in TASKS}


def run(args) -> int:
    def key(row: dict) -> tuple:
        return row["arm"], row["alias"], row["task"], row["repeat"]

    setup, done = setups(args), set()
    for row in read_results(args.results):
        if "dropped" in row:
            continue
        if row["setup"] != setup[row["arm"], row["task"]]:
            sys.exit(f"{args.results} has a session with another setup, {key(row)}: "
                     f"{row['setup']}. Take a new file, or remove the sessions of this kind.")
        done.add(key(row))
    # The arms take turns, so that a slow hour or a warm cache meets both.
    every = itertools.product(range(1, args.repeats + 1), args.tasks, args.models, args.arms)
    jobs = [{"arm": arm, "alias": model, "task": task, "repeat": repeat}
            for repeat, task, model, arm in every]
    jobs = [job for job in jobs if key(job) not in done][:args.limit]
    print(f"{len(jobs)} sessions to run, {len(done)} are in {args.results.name}", flush=True)
    stop, lock = threading.Event(), threading.Lock()

    def write(row: dict) -> None:
        with lock, open(args.results, "a") as file:
            file.write(json.dumps(row, ensure_ascii=False) + "\n")

    def one(job: dict) -> bool:
        if stop.is_set():
            return False
        name = " ".join(str(value) for value in job.values())
        try:
            row = session(args, job)
        except (NoResult, SystemExit, OSError, ValueError) as error:
            # Not a result: the next run tries it again. Other sessions would probably meet it too.
            stop.set()
            write({**job, "dropped": str(error)})
            print(f"STOP {name}: {error}", flush=True)
            return False
        write({**row, "setup": setup[job["arm"], job["task"]]})
        print(f"{'right' if row['success'] else 'WRONG'} {name}: {row['failed']}", flush=True)
        return True

    with concurrent.futures.ThreadPoolExecutor(args.parallel) as pool:
        try:
            return 0 if all(list(pool.map(one, jobs))) else 1
        except KeyboardInterrupt:
            stop.set()
            print("The sessions that run now will end first.", flush=True)
            return 130


def sizes(args) -> int:
    """Print the size of the tool definitions and of the instructions of both servers."""
    board = Board(args.url)
    print("| Arm | Version | Tools | Definitions, characters | Instructions, characters |")
    print("|---|---|---|---|---|")
    with tempfile.TemporaryDirectory(prefix="compare-") as folder:
        for arm in ARMS:
            config = server_config(arm, board, args.server, pathlib.Path(folder))
            hello, listed = ask(config, "tools/list", {})
            # Only what a model can see of a tool, in the shortest JSON.
            tools = [{field: tool.get(field) for field in ("name", "description", "inputSchema")}
                     for tool in listed["tools"]]
            text = json.dumps(tools, ensure_ascii=False, separators=(",", ":"))
            print(f"| {arm} | {hello['serverInfo']['version']} | {len(tools)} | "
                  f"{len(text)} | {len(hello.get('instructions', ''))} |")
    return 0


def score(args) -> int:
    """Judge the saved boards with the present checks, and write the result file again."""
    rows = read_results(args.results)
    for row in rows:
        if "dropped" in row:
            continue
        failed = verdict(row["task"], row["board"])
        if failed != row["failed"]:
            print(row["arm"], row["alias"], row["task"], row["repeat"],
                  f"was: {row['failed'] or 'right'} | now: {failed or 'right'}")
        row.update(success=not failed, failed=failed)
    new = args.results.with_name(args.results.name + ".new")
    new.write_text("".join(json.dumps(row, ensure_ascii=False) + "\n" for row in rows))
    new.replace(args.results)
    return 0


def table(*head: str) -> None:
    print("\n| " + " | ".join(head) + " |\n|" + "---|" * len(head))


def short(number: float) -> str:
    """One decimal for small numbers, so that a median of 4.5 calls does not become 4."""
    return f"{number:,.0f}" if number >= 100 else f"{number:.1f}".removesuffix(".0")


def summary(args) -> int:
    """Print the results of each kind of task, then of each task."""
    rows = read_results(args.results)
    dropped = collections.Counter(row["arm"] for row in rows if "dropped" in row)
    rows = [row for row in rows if "dropped" not in row]
    kinds = {task.name: task.kind for task in TASKS}
    models = sorted({row["model"] for row in rows})

    def values(found: list[dict], *names: str) -> list[float]:
        return [sum(row[name] for name in names) for row in found if row["ended"] == "in order"]

    def spread(found: list[dict], *names: str) -> str:
        known = values(found, *names)
        if not known:
            return "-"
        return f"{short(statistics.median(known))} ({short(min(known))}-{short(max(known))})"

    print("The median, and in brackets the lowest and the highest value, of the sessions that "
          "ended in order. Dropped, not in the tables: "
          + ", ".join(f"{dropped[arm]} of {arm}" for arm in ARMS) + ".")
    table("Kind", "Model", "Arm", "Right", "Not ended in order", "Calls",
          "Tool searches", "Tool errors", "Large answers", "Input tokens",
          "of these, first request", "Output tokens", "Seconds")
    for kind, model, arm in itertools.product(dict.fromkeys(kinds.values()), models, ARMS):
        found = [r for r in rows if (kinds[r["task"]], r["model"], r["arm"]) == (kind, model, arm)]
        print(f"| {kind} | {model} | {arm} | {sum(r['success'] for r in found)} of {len(found)} | "
              f"{sum(r['ended'] != 'in order' for r in found)} | {spread(found, 'calls')} | "
              f"{spread(found, 'tool_searches')} | {sum(r['tool_errors'] for r in found)} | "
              f"{sum(r['large_answers'] for r in found)} | "
              f"{spread(found, *INPUT)} | {spread(found, 'first_input')} | "
              f"{spread(found, 'output')} | {spread(found, 'seconds')} |")
    read = [set(row["resource_reads"]) for row in rows if row.get("setup", {}).get("skill")]
    if read:
        table("Resource that the agents asked for", "Runs")
        for uri, count in collections.Counter(itertools.chain(*read)).most_common():
            print(f"| {uri} | {count} of {len(read)} |")
        print(f"| none | {read.count(set())} of {len(read)} |")
    if any(row["task"] == "epic" for row in rows):
        table("Task epic, with", "Arm", "Right", "Calls before the report",
              "Parts not in their group, in each report")
        for model, arm in itertools.product(models, ARMS):
            found = [r for r in rows if (r["task"], r["model"], r["arm"]) == ("epic", model, arm)]
            known = [r["calls_before_report"] for r in found
                     if r["calls_before_report"] is not None]
            calls = (f"{short(statistics.median(known))} ({min(known)}-{max(known)})"
                     if known else "-")
            wrong = []
            for row in found:
                number, board = str(row["board"]["ids"]["epic"]), row["board"]
                old = board["before"]["tasks"][number]["comments"]
                new = board["after"]["tasks"].get(number, {}).get("comments", [])[len(old):]
                wrong.append(str(len(misplaced(new[0]))) if new else "none written")
            print(f"| {model} | {arm} | {sum(r['success'] for r in found)} of {len(found)} | "
                  f"{calls} | {', '.join(wrong) or '-'} |")
    for model in models:
        table(f"Task, with {model}", "Kind",
              *(f"{arm}: right, calls, input tokens" for arm in ARMS))
        for task in TASKS:
            cells = []
            for arm in ARMS:
                found = [r for r in rows
                         if (r["task"], r["model"], r["arm"]) == (task.name, model, arm)]
                middle = [short(statistics.median(known)) if known else "-"
                          for known in (values(found, "calls"), values(found, *INPUT))]
                cells.append(f"{sum(r['success'] for r in found)} of {len(found)}, "
                             + ", ".join(middle))
            print(f"| {task.name} | {task.kind} | " + " | ".join(cells) + " |")
    return 0


def main() -> int:
    names = [task.name for task in TASKS]
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("command", choices=["prove", "sizes", "run", "score", "summary"])
    parser.add_argument("--url", default="http://127.0.0.1:3456", help="Vikunja on this machine")
    parser.add_argument("--server", help="path of the program vikunja-agent-mcp")
    parser.add_argument("--results", type=pathlib.Path, help="result file, one JSON line a session")
    parser.add_argument("--claude", default=shutil.which("claude"), help="path of Claude Code")
    parser.add_argument("--client", choices=["claude", "openai"], default="claude",
                        help="agent client to run")
    parser.add_argument("--api-base", default=None,
                        help="base URL of an OpenAI-compatible API (for --client openai)")
    parser.add_argument("--api-key-env", default="OPENAI_API_KEY",
                        help="environment variable holding the API key (for --client openai)")
    parser.add_argument("--reasoning-effort", default=None,
                        help="optional reasoning_effort sent with --client openai")
    parser.add_argument("--max-turns", type=int, default=30,
                        help="maximum turns per session with --client openai")
    parser.add_argument("--arms", nargs="+", choices=ARMS, default=ARMS)
    parser.add_argument("--models", nargs="+", default=None)
    parser.add_argument("--loading", choices=LOADING, default=None,
                        help="when Claude Code loads the tool definitions, in both arms")
    parser.add_argument("--skill", action="store_true",
                        help="let Claude Code read MCP resources, so also the skill of a server")
    parser.add_argument("--tasks", nargs="+", choices=names, default=names)
    parser.add_argument("--repeats", type=int, default=3)
    parser.add_argument("--limit", type=int, help="run at most so many sessions now")
    parser.add_argument("--parallel", type=int, default=3)
    parser.add_argument("--timeout", type=int, default=300, help="seconds for one session")
    parser.add_argument("--pass-env", nargs="+", default=[], metavar="NAME",
                        help="more environment variables that Claude Code gets")
    parser.add_argument("--keep", type=pathlib.Path, help="directory for the transcripts")
    args = parser.parse_args()
    if args.command in {"run", "score", "summary"} and not args.results:
        parser.error("--results is missing")
    if args.command in {"score", "summary"}:
        return (score if args.command == "score" else summary)(args)
    if args.client == "claude":
        if args.models is None:
            args.models = ["haiku", "sonnet"]
        if args.loading is None:
            args.loading = LOADING[0]
    else:
        if args.loading == "demand":
            parser.error("--loading demand is not supported with --client openai")
        if args.skill:
            parser.error("--skill is not supported with --client openai")
        args.loading = "start"
        if args.max_turns < 1:
            parser.error("--max-turns must be at least 1")
        if args.command == "run":
            if not args.api_base:
                parser.error("--api-base is missing for --client openai")
            try:
                args.api_base = validate_api_base(args.api_base)
            except ValueError as error:
                parser.error(str(error))
            if not args.models:
                parser.error("--models is missing for --client openai")
    if urllib.parse.urlsplit(args.url).hostname not in {"127.0.0.1", "::1", "localhost"}:
        parser.error("refusing to work on a Vikunja that is not on this machine")
    if "ENABLE_TOOL_SEARCH" in args.pass_env:
        parser.error("ENABLE_TOOL_SEARCH belongs to --loading")
    if args.command != "prove":
        if not args.server:
            parser.error("--server is missing")
        args.server = str(pathlib.Path(args.server).resolve(strict=True))
    if args.command == "run" and args.client == "claude" and not args.claude:
        parser.error("Claude Code is not on PATH: give --claude")
    if args.keep:
        args.keep.mkdir(parents=True, exist_ok=True)
    args.url = args.url.rstrip("/")
    vikunja.wait_until_up(args.url, 60)
    if args.command == "prove":
        return 0 if prove(args.url) else 1
    return (sizes if args.command == "sizes" else run)(args)


if __name__ == "__main__":
    sys.exit(main())
