"""OpenAI-compatible /chat/completions agent runner for tests/agents/compare.py."""

from __future__ import annotations

import copy
import http.client
import json
import os
import re
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

from servers import MCPSession

LOOPBACK_HOSTS = {"127.0.0.1", "localhost", "::1"}
CONTEXT_LIMIT = re.compile(
    r"context[_ -]?length|maximum context|too (?:long|many tokens)|"
    r"token limit|exceeds .* (?:context|maximum|limit)",
    re.I,
)
URL_USERINFO = re.compile(r"([a-zA-Z][a-zA-Z0-9+.-]{0,31}://)([^/\s@]+)@")
LARGE_ANSWER_CHARS = 50_000
MAX_TOOL_RESULT_CHARS = 250_000
MAX_REQUEST_TIMEOUT = 120.0
MAX_TOOL_TIMEOUT = 30.0
ERROR_BODY_BYTES = 1024
ERROR_EXCERPT_CHARS = 300


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def _build_opener() -> urllib.request.OpenerDirector:
    # Build per request so runtime proxy env changes (HTTPS_PROXY/NO_PROXY) take effect.
    return urllib.request.build_opener(_NoRedirect())


class NoResult(Exception):
    """The session says nothing about the servers: a limit, no network, a wrong setup."""


def validate_api_base(url: str) -> str:
    """Validate an OpenAI-compatible API base URL and strip any trailing slash."""
    if not isinstance(url, str) or not url.strip():
        raise ValueError("API base URL is empty")
    if any(ord(ch) < 0x20 or ord(ch) == 0x7F for ch in url):
        raise ValueError("API base URL must not contain control characters")
    cleaned = url.strip()
    if any(ch.isspace() for ch in cleaned):
        raise ValueError("API base URL must not contain whitespace")
    if "?" in cleaned or "#" in cleaned:
        raise ValueError("API base URL must not contain a query or fragment")
    parsed = urllib.parse.urlsplit(cleaned)
    if parsed.username is not None or parsed.password is not None:
        raise ValueError("API base URL must not contain credentials")
    if parsed.query or parsed.fragment:
        raise ValueError("API base URL must not contain a query or fragment")
    host = parsed.hostname
    if not host:
        raise ValueError("API base URL has no host")
    # Accessing parsed.port rejects non-numeric or out-of-range ports.
    if parsed.port == 0:
        raise ValueError("API base URL port must be non-zero")
    scheme = parsed.scheme.lower()
    if scheme != "https" and not (scheme == "http" and host in LOOPBACK_HOSTS):
        raise ValueError("API base URL must use https:// (or http:// for loopback hosts only)")
    return cleaned.rstrip("/")


def _sanitize_schema(schema: dict | None) -> dict:
    """Copy an MCP inputSchema without $schema and ensure object nodes declare properties."""
    if not isinstance(schema, dict):
        return {"type": "object", "properties": {}}

    def clean(node):
        if not isinstance(node, dict):
            return node
        node.pop("$schema", None)
        if node.get("type") == "object" and not isinstance(node.get("properties"), dict):
            node["properties"] = {}
        if isinstance(node.get("properties"), dict):
            for key, value in node["properties"].items():
                node["properties"][key] = clean(value)
        if isinstance(node.get("items"), dict):
            node["items"] = clean(node["items"])
        if isinstance(node.get("additionalProperties"), dict):
            node["additionalProperties"] = clean(node["additionalProperties"])
        for defs_key in ("$defs", "definitions"):
            if isinstance(node.get(defs_key), dict):
                for key, value in node[defs_key].items():
                    node[defs_key][key] = clean(value)
        for key in ("anyOf", "oneOf", "allOf"):
            if isinstance(node.get(key), list):
                node[key] = [clean(item) for item in node[key]]
        return node

    root = clean(copy.deepcopy(schema))
    if root.get("type") is None:
        root["type"] = "object"
    if root.get("type") == "object" and not isinstance(root.get("properties"), dict):
        root["properties"] = {}
    return root


def _redact(text: str, secret: str) -> str:
    scrubbed = text.replace(secret, "[redacted]") if secret else text
    if "://" not in scrubbed:
        return scrubbed
    return URL_USERINFO.sub(r"\1[redacted]@", scrubbed)


def _error_excerpt(raw: bytes, secret: str) -> str:
    decoded = raw[:ERROR_BODY_BYTES].decode("utf-8", errors="replace")
    collapsed = " ".join(_redact(decoded, secret).split())
    return collapsed[:ERROR_EXCERPT_CHARS]


def _post_chat_completions(
    api_base: str, api_key: str, payload: dict, timeout: float
) -> dict:
    request = urllib.request.Request(
        f"{api_base}/chat/completions",
        data=json.dumps(payload).encode("utf-8"),
        headers={
            "Content-Type": "application/json",
            "Authorization": f"Bearer {api_key}",
        },
        method="POST",
    )
    # Custom opener refuses redirects so Authorization never leaves the configured API base;
    # default ProxyHandler and HTTPSHandler stay intact for HTTPS_PROXY, NO_PROXY, SSL_CERT_FILE.
    with _build_opener().open(request, timeout=timeout) as response:
        body = response.read()
    try:
        data = json.loads(body.decode("utf-8"))
    except (UnicodeDecodeError, ValueError) as error:
        raise NoResult(f"invalid JSON from API: {_redact(str(error), api_key)[:300]}") from error
    if not isinstance(data, dict):
        raise NoResult("API response is not a JSON object")
    return data


def _parse_usage(usage: dict) -> tuple[int, int, int, int, int]:
    prompt_tokens = usage.get("prompt_tokens") or 0
    details = usage.get("prompt_tokens_details")
    if not isinstance(details, dict):
        details = {}
    cached = details.get("cached_tokens")
    if cached is None:
        cached = usage.get("prompt_cache_hit_tokens") or 0
    cache_write = details.get("cache_creation_tokens") or 0
    fresh = max(0, prompt_tokens - cached - cache_write)
    output = usage.get("completion_tokens") or 0
    return prompt_tokens, fresh, cache_write, cached, output


def _parse_tool_args(raw_args) -> tuple[dict, bool]:
    if raw_args is None or raw_args == "":
        return {}, False
    if isinstance(raw_args, dict):
        return raw_args, False
    try:
        parsed = json.loads(raw_args)
    except (TypeError, ValueError):
        return {}, True
    if not isinstance(parsed, dict):
        return {}, True
    return parsed, False


def _validate_tool_calls(tool_calls) -> list[dict]:
    if tool_calls is None:
        return []
    if not isinstance(tool_calls, list):
        raise NoResult("API response has malformed tool_calls")
    for call in tool_calls:
        if not isinstance(call, dict):
            raise NoResult("API response has malformed tool_calls")
        call_id = call.get("id")
        fn = call.get("function")
        fn_name = fn.get("name") if isinstance(fn, dict) else None
        if (
            not isinstance(call_id, str)
            or not call_id.strip()
            or not isinstance(fn_name, str)
            or not fn_name.strip()
        ):
            raise NoResult("API response has malformed tool_calls")
    return tool_calls


def talk_openai(
    args,
    server: dict,
    model: str,
    rules: str,
    prompt: str,
    barrier: threading.Barrier | None = None,
) -> tuple[list[dict], dict]:
    """Run one OpenAI-compatible chat/completions session against one MCP server."""
    api_key = os.environ.get(args.api_key_env, "").strip()
    if not api_key:
        raise NoResult(f"environment variable {args.api_key_env} is not set")
    try:
        api_base = validate_api_base(args.api_base)
    except ValueError as error:
        raise NoResult(f"invalid API base URL: {error}") from error

    mcp_timeout = min(max(1.0, float(args.timeout)), MAX_TOOL_TIMEOUT)
    try:
        with MCPSession(server, timeout=mcp_timeout) as mcp:
            tools = mcp.list_tools(timeout=mcp_timeout)
            if not tools:
                raise NoResult("MCP server returned no tools")
            openai_tools = [
                {
                    "type": "function",
                    "function": {
                        "name": tool["name"],
                        "description": tool.get("description") or "",
                        "parameters": _sanitize_schema(tool.get("inputSchema")),
                    },
                }
                for tool in tools
            ]
            instructions = mcp.hello.get("instructions")
            system_prompt = (
                f"{rules}\n\n# MCP Server Instructions\n\n{instructions}"
                if isinstance(instructions, str) and instructions.strip()
                else rules
            )
            messages: list[dict] = [
                {"role": "system", "content": system_prompt},
                {"role": "user", "content": prompt},
            ]
            if barrier is not None:
                try:
                    barrier.wait(timeout=30)
                except threading.BrokenBarrierError as error:
                    raise NoResult("parallel agents did not start together") from error

            started = time.monotonic()
            deadline = started + args.timeout
            calls = tool_errors = large_answers = 0
            fresh = cache_write = cache_read = output = first_input = turns = 0
            returned_model = model
            ended = "max turns"
            events: list[dict] = []

            for _ in range(args.max_turns):
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    ended = "out of time"
                    break
                payload: dict = {"model": model, "messages": messages, "tools": openai_tools}
                if args.reasoning_effort:
                    payload["reasoning_effort"] = args.reasoning_effort

                try:
                    resp = _post_chat_completions(
                        api_base, api_key, payload, min(remaining, MAX_REQUEST_TIMEOUT)
                    )
                except urllib.error.HTTPError as error:
                    try:
                        raw_body = error.read(ERROR_BODY_BYTES)
                    except OSError:
                        raw_body = b""
                    finally:
                        error.close()
                    excerpt = _error_excerpt(raw_body, api_key)
                    if error.code == 400 and CONTEXT_LIMIT.search(excerpt):
                        ended = f"API Error 400: {excerpt}"
                        events.append({"turn": turns + 1, "model": returned_model, "error": ended})
                        break
                    raise NoResult(f"API Error {error.code}: {excerpt}") from error
                except (
                    urllib.error.URLError,
                    http.client.HTTPException,
                    TimeoutError,
                    OSError,
                    ValueError,
                ) as error:
                    is_timeout = isinstance(error, TimeoutError) or isinstance(
                        getattr(error, "reason", None), TimeoutError
                    )
                    if time.monotonic() >= deadline or (
                        is_timeout and remaining <= MAX_REQUEST_TIMEOUT
                    ):
                        ended = "out of time"
                        break
                    raise NoResult(
                        f"API request failed: {_redact(str(error), api_key)[:ERROR_EXCERPT_CHARS]}"
                    ) from error

                choices = resp.get("choices")
                if not isinstance(choices, list) or not choices or not isinstance(choices[0], dict):
                    raise NoResult("API response missing choices[0].message")
                msg = choices[0].get("message")
                if not isinstance(msg, dict):
                    raise NoResult("API response missing choices[0].message")

                tool_calls = _validate_tool_calls(msg.get("tool_calls"))
                returned_model = resp.get("model") or returned_model
                turns += 1
                usage = resp.get("usage") if isinstance(resp.get("usage"), dict) else {}
                prompt_tokens, turn_fresh, turn_cw, turn_cr, turn_out = _parse_usage(usage)
                fresh += turn_fresh
                cache_write += turn_cw
                cache_read += turn_cr
                output += turn_out
                if turns == 1:
                    first_input = prompt_tokens

                assistant_msg: dict = {
                    "role": "assistant",
                    "content": (
                        msg["content"] if "content" in msg and msg["content"] is not None else ""
                    ),
                }
                if tool_calls:
                    assistant_msg["tool_calls"] = tool_calls
                if "reasoning_content" in msg and msg["reasoning_content"] is not None:
                    assistant_msg["reasoning_content"] = msg["reasoning_content"]
                messages.append(assistant_msg)

                tool_results: list[dict] = []
                events.append(
                    {
                        "turn": turns,
                        "model": returned_model,
                        "usage": usage,
                        "message": assistant_msg,
                        "tool_results": tool_results,
                    }
                )
                if not tool_calls:
                    ended = "in order"
                    break

                for call in tool_calls:
                    call_id = call["id"]
                    fn_name = call["function"]["name"]
                    parsed_args, invalid = _parse_tool_args(call["function"].get("arguments"))
                    if invalid:
                        calls += 1
                        tool_errors += 1
                        text = f"Error: invalid arguments JSON for tool {fn_name}"
                        is_error = True
                    else:
                        tool_remaining = deadline - time.monotonic()
                        if tool_remaining <= 0:
                            ended = "out of time"
                            break
                        try:
                            text, is_error = mcp.call_tool(
                                fn_name,
                                parsed_args,
                                timeout=min(max(1.0, tool_remaining), MAX_TOOL_TIMEOUT),
                            )
                        except TimeoutError:
                            if time.monotonic() >= deadline or tool_remaining <= MAX_TOOL_TIMEOUT:
                                ended = "out of time"
                                break
                            raise
                        calls += 1
                        tool_errors += int(is_error)
                        large_answers += int(len(text) > LARGE_ANSWER_CHARS)
                        if len(text) > MAX_TOOL_RESULT_CHARS:
                            text = text[:MAX_TOOL_RESULT_CHARS] + "...[truncated]"

                    messages.append(
                        {
                            "role": "tool",
                            "tool_call_id": call_id,
                            "name": fn_name,
                            "content": text,
                        }
                    )
                    tool_results.append(
                        {
                            "tool_call_id": call_id,
                            "name": fn_name,
                            "is_error": is_error,
                            "chars": len(text),
                            "content": _redact(text, api_key),
                        }
                    )
                if ended == "out of time":
                    break
    except (
        RuntimeError,
        json.JSONDecodeError,
        urllib.error.URLError,
        http.client.HTTPException,
    ) as error:
        raise NoResult(
            f"MCP session failed: {_redact(str(error), api_key)[:ERROR_EXCERPT_CHARS]}"
        ) from error

    elapsed = time.monotonic() - started
    model_label = (
        f"{returned_model} ({args.reasoning_effort})"
        if args.reasoning_effort
        else returned_model
    )
    numbers = {
        "model": model_label,
        "ended": ended,
        "calls": calls,
        "tool_searches": 0,
        "tool_errors": tool_errors,
        "large_answers": large_answers,
        "file_reads": 0,
        "fresh": fresh,
        "cache_write": cache_write,
        "cache_read": cache_read,
        "output": output,
        "first_input": first_input,
        "cost_usd": None,
        "seconds": round(elapsed, 1),
        "turns": turns,
    }
    return events, numbers
